package callback

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agentos/core/config"
)

var errRedirectBlocked = errors.New("callback redirect blocked")
var errDialBlocked = errors.New("callback dial blocked")

type callbackHTTPError struct {
	Class        string
	Retryable    bool
	Status       int
	RetryAfterMs int64
	ElapsedMs    int64
	Body         []byte
	Err          error
}

type pinnedDialer struct {
	cfg     config.CallbackPushConfig
	host    string
	port    int
	lookup  lookupFunc
	timeout time.Duration
}

func (d *pinnedDialer) resolve(ctx context.Context) ([]net.IP, error) {
	if ip := net.ParseIP(d.host); ip != nil {
		return []net.IP{ip}, nil
	}
	if d.lookup == nil {
		return nil, errDialBlocked
	}
	return d.lookup(ctx, d.host)
}

func (d *pinnedDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	ips, err := d.resolve(ctx)
	if err != nil {
		return nil, err
	}
	ip, ok := validateDialIPs(d.cfg, d.host, d.port, ips)
	if !ok {
		return nil, errDialBlocked
	}
	nd := &net.Dialer{Timeout: d.timeout}
	return nd.DialContext(ctx, network, net.JoinHostPort(ip.String(), strconv.Itoa(d.port)))
}

func buildCallbackClient(cfg config.CallbackPushConfig, res urlPolicyResult, caPool *x509.CertPool, lookup lookupFunc) *http.Client {
	connect := time.Duration(cfg.ConnectTimeoutMs) * time.Millisecond
	request := time.Duration(cfg.RequestTimeoutMs) * time.Millisecond
	dialer := &pinnedDialer{cfg: cfg, host: res.Host, port: res.Port, lookup: lookup, timeout: connect}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.dial,
		TLSHandshakeTimeout:   connect,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
		ExpectContinueTimeout: 0,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: res.Host,
			RootCAs:    caPool,
		},
	}
	return &http.Client{
		Transport: tr,
		Timeout:   request,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errRedirectBlocked
		},
	}
}

func msSince(start time.Time) int64 {
	d := time.Since(start).Milliseconds()
	if d < 0 {
		return 0
	}
	return d
}

func doPost(ctx context.Context, client *http.Client, rawURL string, body []byte, headers http.Header) callbackHTTPError {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return callbackHTTPError{Class: "request", Retryable: false, ElapsedMs: msSince(start), Err: err}
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		class, retry := classifyTransportError(err)
		return callbackHTTPError{Class: class, Retryable: retry, ElapsedMs: msSince(start), Err: err}
	}
	defer resp.Body.Close()
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = rerr
	res := callbackHTTPError{Status: resp.StatusCode, Body: data, ElapsedMs: msSince(start)}
	classifyHTTPStatus(&res, resp.Header)
	return res
}

func classifyTransportError(err error) (string, bool) {
	if errors.Is(err, errRedirectBlocked) {
		return "redirect", false
	}
	if errors.Is(err, errDialBlocked) {
		return "dial_blocked", false
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return "tls_verify", false
	}
	var unknownAuth x509.UnknownAuthorityError
	if errors.As(err, &unknownAuth) {
		return "tls_verify", false
	}
	var hostErr x509.HostnameError
	if errors.As(err, &hostErr) {
		return "tls_verify", false
	}
	var invalidCert x509.CertificateInvalidError
	if errors.As(err, &invalidCert) {
		return "tls_verify", false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout", true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", true
	}
	if strings.Contains(strings.ToLower(err.Error()), "certificate") {
		return "tls_verify", false
	}
	return "network", true
}

func classifyHTTPStatus(res *callbackHTTPError, hdr http.Header) {
	st := res.Status
	switch {
	case st >= 200 && st < 300:
		res.Class = ""
		res.Retryable = false
	case st == 401 || st == 403:
		res.Class = "unauthorized"
		res.Retryable = false
	case st == 408 || st == 425 || st == 429 || st >= 500:
		res.Class = "http_retryable"
		res.Retryable = true
		if st == 429 || st == 503 {
			res.RetryAfterMs = parseRetryAfter(hdr.Get("Retry-After"))
		}
	case st >= 300 && st < 400:
		res.Class = "redirect_status"
		res.Retryable = false
	default:
		res.Class = "http_client"
		res.Retryable = false
	}
}

func parseRetryAfter(v string) int64 {
	raw := strings.TrimSpace(v)
	if raw == "" {
		return 0
	}
	if n, err := strconv.Atoi(raw); err == nil {
		if n < 0 {
			return 0
		}
		return int64(n) * 1000
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := time.Until(t).Milliseconds()
		if d > 0 {
			return d
		}
	}
	return 0
}
