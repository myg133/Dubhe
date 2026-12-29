package tests

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/northbound"
)

func newTestHubServer(t *testing.T, configure func(*northbound.Options)) (*httptest.Server, *northbound.Server, *stubBackend, *tls.Config, string) {
	t.Helper()
	stub := newStubBackend()
	opts := northbound.Options{
		Backend: stub, MaxMessageBytes: 4096, MaxUploadBytes: 512, MaxSubscriptions: 2,
		PollInterval: 15 * time.Millisecond, SessionTTL: 5 * time.Minute, UploadDir: t.TempDir(),
	}
	if configure != nil {
		configure(&opts)
	}
	hubSrv := northbound.NewServer(opts)
	ts := httptest.NewTLSServer(hubSrv)
	hubSrv.SetBaseURL(ts.URL)
	pool := x509.NewCertPool()
	pool.AddCert(ts.Certificate())
	tlsCfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	u, _ := url.Parse(ts.URL)
	tlsCfg.ServerName = u.Hostname()
	t.Cleanup(func() {
		ts.Close()
		hubSrv.Stop()
	})
	return ts, hubSrv, stub, tlsCfg, ts.URL
}

func restCall(t *testing.T, base string, tlsCfg *tls.Config, method, path, token string, body any) (map[string]any, int) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case []byte:
			rd = bytes.NewReader(b)
		case string:
			rd = strings.NewReader(b)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rd = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out, resp.StatusCode
}

func rawWSCall(t *testing.T, base string, tlsCfg *tls.Config, token string) *northbound.WSConn {
	t.Helper()
	wsURL := strings.Replace(base, "https://", "wss://", 1) + "/hub/v1/ws"
	conn, _, err := northbound.DialWS(context.Background(), wsURL, tlsCfg, nil)
	if err != nil {
		t.Fatalf("raw ws dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func rawSendEnv(t *testing.T, conn *northbound.WSConn, typ, id string, payload any) {
	t.Helper()
	rawPayload, _ := json.Marshal(payload)
	env := map[string]any{
		"v": "hub.v1", "id": id, "type": typ, "ts_ms": time.Now().UnixMilli(),
		"payload": json.RawMessage(rawPayload),
	}
	raw, _ := json.Marshal(env)
	if err := conn.WriteText(raw); err != nil {
		t.Fatalf("raw ws write: %v", err)
	}
}

func rawReadEnv(t *testing.T, conn *northbound.WSConn, timeout time.Duration) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	raw, err := conn.ReadText()
	if err != nil {
		t.Fatalf("raw ws read: %v", err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("raw ws decode: %v", err)
	}
	return out
}

func dialTestClient(t *testing.T, base string, tlsCfg *tls.Config, token string, caps *northbound.HelloCapabilities) (*northbound.Client, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return northbound.Dial(ctx, base, northbound.ClientOptions{
		Token: token, ClientID: "test-client", ClientType: "web", Capabilities: caps, TLSConfig: tlsCfg,
	})
}

func mustDialClient(t *testing.T, base string, tlsCfg *tls.Config, token string, caps *northbound.HelloCapabilities) *northbound.Client {
	t.Helper()
	c, err := dialTestClient(t, base, tlsCfg, token, caps)
	if err != nil {
		t.Fatalf("dial hub client: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func boolPtr(v bool) *bool { return &v }

func fullCaps() *northbound.HelloCapabilities {
	return &northbound.HelloCapabilities{
		Streaming: boolPtr(true), ApprovalUI: boolPtr(true), RichMedia: boolPtr(true), Push: boolPtr(true),
		Async: boolPtr(true), MaxMessageBytes: 65536,
	}
}

func waitForEnvelope(t *testing.T, c *northbound.Client, timeout time.Duration, pred func(northbound.Envelope) bool) northbound.Envelope {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case <-deadline:
			t.Fatalf("timeout waiting for matching envelope")
		case env, ok := <-c.Events():
			if !ok {
				t.Fatalf("client events closed while waiting")
			}
			if pred(env) {
				return env
			}
		}
	}
}

func waitForEnvelopeType(t *testing.T, c *northbound.Client, timeout time.Duration, typ string, pred func(map[string]any) bool) (northbound.Envelope, map[string]any) {
	t.Helper()
	var outEnv northbound.Envelope
	var outData map[string]any
	waitForEnvelope(t, c, timeout, func(env northbound.Envelope) bool {
		if env.Type != typ {
			return false
		}
		data := map[string]any{}
		_ = json.Unmarshal(env.Payload, &data)
		if pred != nil && !pred(data) {
			return false
		}
		outEnv = env
		outData = data
		return true
	})
	return outEnv, outData
}

func asList(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}
	if list, ok := v.([]map[string]any); ok {
		out := make([]any, len(list))
		for i := range list {
			out[i] = list[i]
		}
		return out
	}
	return []any{}
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func asStr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

func findStubDegradations(list []hub.DegradationRecord, capability string) *hub.DegradationRecord {
	for i := range list {
		if list[i].Capability == capability {
			return &list[i]
		}
	}
	return nil
}
