package ir

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type execError struct {
	code string
	msg  string
}

func (e *execError) Error() string {
	if e.msg == "" {
		return e.code
	}
	return e.code + ": " + e.msg
}

func fail(code, format string, args ...any) error {
	return &execError{code: code, msg: fmt.Sprintf(format, args...)}
}

var errRedirectNotAllowed = errors.New("redirect_not_allowed")

func newHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errRedirectNotAllowed
		},
	}
}

type httpCallSpec struct {
	Method     HttpMethod
	Path       string
	PathParams map[string]any
	Query      map[string]any
	Headers    map[string]any
	Body       any
}

type httpCallResult struct {
	Status  int
	Body    any
	HasBody bool
}

func (h *httpExec) call(ctx context.Context, spec httpCallSpec, resolve CredentialResolver) (*httpCallResult, error) {
	method := string(spec.Method)
	urlStr, err := h.buildURL(spec.Path, spec.PathParams, spec.Query)
	if err != nil {
		return nil, err
	}
	bodyReader, contentType, err := encodeRequestBody(method, spec.Body)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(h.timeoutMs) * time.Millisecond
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, method, urlStr, bodyReader)
	if err != nil {
		return nil, fail("ir_error", "build request failed")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if err := applyRequestHeaders(req, spec.Headers); err != nil {
		return nil, err
	}
	if err := h.applyCredential(callCtx, req, resolve); err != nil {
		return nil, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, classifyHTTPError(err)
	}
	defer resp.Body.Close()
	return readHTTPResponse(resp, h.maxResponse, method)
}

func (h *httpExec) buildURL(path string, pathParams, query map[string]any) (string, error) {
	substituted, err := substitutePath(path, pathParams)
	if err != nil {
		return "", err
	}
	baseCopy := *h.baseURL
	baseCopy.RawQuery = ""
	baseCopy.Fragment = ""
	baseStr := strings.TrimRight(baseCopy.String(), "/")
	raw := baseStr + substituted
	if q := encodeQuery(query); q != "" {
		raw += "?" + q
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fail("ir_error", "invalid request url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fail("ir_error", "unsupported scheme")
	}
	if !strings.EqualFold(u.Host, h.baseURL.Host) {
		return "", fail("host_not_allowed", "request host changed")
	}
	if err := checkHostLists(u.Hostname(), h.hostLists...); err != nil {
		return "", fail("host_not_allowed", "%s", err.Error())
	}
	return u.String(), nil
}

func substitutePath(path string, params map[string]any) (string, error) {
	matches := placeholderRegex.FindAllStringSubmatchIndex(path, -1)
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(path[last:m[0]])
		name := path[m[2]:m[3]]
		val, ok := params[name]
		if !ok {
			return "", fail("ir_error", "missing path parameter %q", name)
		}
		s, err := scalarString(val)
		if err != nil {
			return "", fail("ir_error", "invalid path parameter %q", name)
		}
		b.WriteString(url.PathEscape(s))
		last = m[1]
	}
	b.WriteString(path[last:])
	out := b.String()
	if strings.ContainsAny(out, "{}") {
		return "", fail("ir_error", "unresolved path parameter")
	}
	return out, nil
}

func scalarString(v any) (string, error) {
	switch t := v.(type) {
	case string:
		return t, nil
	case json.Number:
		return t.String(), nil
	case float64:
		return jsonNumberString(t), nil
	case bool:
		return jsonNumberString(t), nil
	case nil:
		return "", fmt.Errorf("nil value")
	default:
		return "", fmt.Errorf("non-scalar value")
	}
}

func encodeQuery(query map[string]any) string {
	if len(query) == 0 {
		return ""
	}
	values := url.Values{}
	for k, v := range query {
		values.Set(k, jsonNumberString(v))
	}
	return values.Encode()
}

func encodeRequestBody(method string, body any) (io.Reader, string, error) {
	if body == nil {
		return nil, "", nil
	}
	switch method {
	case "GET", "HEAD", "OPTIONS":
		return nil, "", nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, "", fail("ir_error", "encode request body failed")
	}
	return bytes.NewReader(raw), "application/json", nil
}

var reservedHeaders = map[string]bool{
	"authorization": true, "proxy-authorization": true, "cookie": true, "set-cookie": true,
	"host": true, "content-length": true, "connection": true, "upgrade": true,
	"transfer-encoding": true, "x-api-key": true, "api-key": true,
}

func applyRequestHeaders(req *http.Request, headers map[string]any) error {
	for k, v := range headers {
		if !validHeaderName(k) {
			return fail("ir_error", "invalid header name")
		}
		if reservedHeaders[strings.ToLower(k)] {
			return fail("ir_error", "reserved header %q not allowed", k)
		}
		s, err := scalarString(v)
		if err != nil || strings.ContainsAny(s, "\r\n") {
			return fail("ir_error", "invalid header value")
		}
		req.Header.Set(k, s)
	}
	return nil
}

func (h *httpExec) applyCredential(ctx context.Context, req *http.Request, resolve CredentialResolver) error {
	if h.credential == nil {
		return nil
	}
	if resolve == nil {
		return fail("credential_missing", "credential provider not configured")
	}
	value, err := resolve(ctx, h.credential.Connection, h.credential.Name)
	if err != nil || strings.TrimSpace(value) == "" {
		return fail("credential_missing", "credential unavailable")
	}
	req.Header.Set(h.credential.Header, h.credential.Prefix+value)
	return nil
}

func classifyHTTPError(err error) error {
	if errors.Is(err, errRedirectNotAllowed) {
		return fail("redirect_not_allowed", "redirect blocked")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fail("tool_timeout", "http request timed out")
	}
	if errors.Is(err, context.Canceled) {
		return fail("tool_timeout", "http request canceled")
	}
	var uerr *url.Error
	if errors.As(err, &uerr) && uerr.Timeout() {
		return fail("tool_timeout", "http request timed out")
	}
	return fail("ir_error", "http request failed")
}

func readHTTPResponse(resp *http.Response, maxBytes int, method string) (*httpCallResult, error) {
	if responseHasNoBody(method, resp.StatusCode) {
		return &httpCallResult{Status: resp.StatusCode, Body: nil, HasBody: false}, nil
	}
	if resp.StatusCode >= 300 {
		return &httpCallResult{Status: resp.StatusCode, Body: nil, HasBody: false}, nil
	}
	limited := io.LimitReader(resp.Body, int64(maxBytes)+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, fail("ir_error", "read response failed")
	}
	if len(raw) > maxBytes {
		return nil, fail("response_too_large", "response exceeds limit")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fail("ir_error", "empty_response_body")
	}
	var body any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fail("ir_error", "invalid_json_response")
	}
	return &httpCallResult{Status: resp.StatusCode, Body: body, HasBody: true}, nil
}

func responseHasNoBody(method string, status int) bool {
	if method == string(MethodHead) {
		return true
	}
	switch status {
	case http.StatusNoContent, http.StatusResetContent, http.StatusNotModified:
		return true
	default:
		return false
	}
}
