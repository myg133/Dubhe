package bridge

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type remoteError struct {
	Status  int
	Code    string
	Reason  string
	Message string
}

func (e *remoteError) Error() string {
	return fmt.Sprintf("bridge remote error status=%d code=%s message=%s", e.Status, e.Code, e.Message)
}

func newPeerHTTPClient(timeout time.Duration, caFile string) (*http.Client, error) {
	client := &http.Client{Timeout: timeout}
	caFile = strings.TrimSpace(caFile)
	if caFile == "" {
		return client, nil
	}
	raw, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read peer ca_file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		return nil, fmt.Errorf("peer ca_file %s contains no certificate", caFile)
	}
	client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	return client, nil
}

func (b *Bridge) issuePeerToken(pr *peerRuntime) (string, error) {
	claims := NewTokenClaims(b.bc.BridgeID, b.cfg.CoreID, pr.config().PeerID, b.nowMs())
	return IssueToken(b.keyPair(), claims)
}

func (b *Bridge) doPeerJSON(ctx context.Context, pr *peerRuntime, method, path string, body any, out any) error {
	token, err := b.issuePeerToken(pr)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		raw, merr := json.Marshal(body)
		if merr != nil {
			return merr
		}
		reader = bytes.NewReader(raw)
	}
	base := strings.TrimRight(strings.TrimSpace(pr.config().Endpoint), "/")
	req, err := http.NewRequestWithContext(ctx, method, base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := pr.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var be BridgeError
		_ = json.Unmarshal(raw, &be)
		if be.Code == "" {
			be.Code = ErrInternal
		}
		if be.Message == "" {
			be.Message = strings.TrimSpace(string(raw))
		}
		return &remoteError{Status: resp.StatusCode, Code: be.Code, Reason: be.Reason, Message: truncate(be.Message, 240)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("bridge: decode %s response: %w", path, err)
	}
	return nil
}

func classifyRemoteErr(err error) string {
	if err == nil {
		return ""
	}
	var re *remoteError
	if errors.As(err, &re) {
		switch {
		case re.Code == ErrQuarantined:
			return "quarantined"
		case re.Status == http.StatusUnauthorized || re.Status == http.StatusForbidden || re.Code == ErrAuth || re.Code == ErrPeerUnknown:
			return "auth_rejected"
		default:
			return "rejected:" + re.Code
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") || strings.Contains(strings.ToLower(err.Error()), "deadline exceeded") {
		return "timeout"
	}
	return "unreachable"
}

func (b *Bridge) decodeEndpointHost(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}
