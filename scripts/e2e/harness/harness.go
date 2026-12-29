package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/google/uuid"

	"agentos/shared/identity"
)

type Target struct {
	Name string
	Pkg  string
}

func Targets() []Target {
	return []Target{
		{Name: "demo-system", Pkg: "./cmd/demo-system"},
		{Name: "mcp-server", Pkg: "./cmd/demo-mcp-server"},
		{Name: "agentd", Pkg: "./cmd/agentd"},
		{Name: "touchpointd", Pkg: "./cmd/touchpointd"},
	}
}

func Build(root, binDir string, targets []Target) error {
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	for _, t := range targets {
		cmd := exec.Command("go", "build", "-o", filepath.Join(binDir, BinaryName(t.Name)), t.Pkg)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("build %s: %v\n%s", t.Pkg, err, string(out))
		}
	}
	return nil
}

func BinaryName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func FreeAddr() (string, int, error) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", 0, err
	}
	defer lis.Close()
	addr := lis.Addr().String()
	_, portStr, _ := net.SplitHostPort(addr)
	port := 0
	_, _ = fmt.Sscanf(portStr, "%d", &port)
	return addr, port, nil
}

func PortOf(addr string) int {
	_, p, _ := net.SplitHostPort(addr)
	n := 0
	_, _ = fmt.Sscanf(p, "%d", &n)
	return n
}

func WaitHTTP(url string, timeout, interval time.Duration) error {
	hc := &http.Client{Timeout: 1 * time.Second}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := hc.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(interval)
	}
	return fmt.Errorf("timeout waiting for %s", url)
}

func WaitTCP(addr string, timeout, interval time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(interval)
	}
	return fmt.Errorf("timeout waiting for tcp %s", addr)
}

func WaitFor(timeout, interval time.Duration, desc string, fn func() (bool, error)) error {
	deadline := time.Now().Add(timeout)
	for {
		ok, err := fn()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout waiting for: %s", desc)
		}
		time.Sleep(interval)
	}
}

func DoJSON(hc *http.Client, method, url string, body any, headers map[string]string, shortLen int) (map[string]any, int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("decode %s %s: %w (body=%s)", method, url, err, Short(string(raw), shortLen))
	}
	return m, resp.StatusCode, nil
}

func API(hc *http.Client, controlAddr, adminToken, method, path string, body any, shortLen int) (map[string]any, int, error) {
	return DoJSON(hc, method, "http://"+controlAddr+path, body, map[string]string{"X-Admin-Token": adminToken}, shortLen)
}

func APIAs(hc *http.Client, controlAddr, adminToken string, signer *identity.Signer, subject string, roles []string, method, path string, body any, shortLen int) (map[string]any, int, error) {
	headers := map[string]string{"X-Admin-Token": adminToken}
	if signer != nil {
		tok, err := signer.Sign(identity.Claims{
			Issuer:    "agentos-local-idp",
			Subject:   subject,
			Audience:  []string{"agentos-control"},
			ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
			DeptID:    "it-ops",
			Roles:     roles,
			JTI:       "jti-" + subject + "-" + uuid.NewString()[:8],
		})
		if err != nil {
			return nil, 0, err
		}
		headers["Authorization"] = "Bearer " + tok
	}
	return DoJSON(hc, method, "http://"+controlAddr+path, body, headers, shortLen)
}

func DemoAPI(hc *http.Client, demoAddr, method, path string, body any, shortLen int) (map[string]any, int, error) {
	return DoJSON(hc, method, "http://"+demoAddr+path, body, nil, shortLen)
}

func Status(hc *http.Client, controlAddr, adminToken string, shortLen int) (map[string]any, error) {
	m, code, err := API(hc, controlAddr, adminToken, "GET", "/api/status", nil, shortLen)
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("status HTTP %d: %v", code, m)
	}
	return m, nil
}

func AsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func AsList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
}

func AsStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func AsNum(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

func AsBool(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func Short(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func StatNum(st map[string]any, key string) int64 {
	gw := AsMap(st["gateway"])
	stats := AsMap(gw["stats"])
	return int64(AsNum(stats[key]))
}

func AckedCursorOf(st map[string]any, source string) int64 {
	gw := AsMap(st["gateway"])
	for _, c := range AsList(gw["connections"]) {
		cm := AsMap(c)
		acked := AsMap(cm["acked_cursors"])
		if v, ok := acked[source]; ok {
			return int64(AsNum(v))
		}
	}
	return 0
}
