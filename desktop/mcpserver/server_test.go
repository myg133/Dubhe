package mcpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/desktop"
)

type fakePlat struct {
	windows []desktop.RawWindow
	procs   []desktop.ProcessBasic
	details map[int]desktop.ProcessDetail
	fg      uint64
	secure  bool
	clicks  int
	typed   []string
}

func (f *fakePlat) ListWindows() ([]desktop.RawWindow, error)  { return f.windows, nil }
func (f *fakePlat) Processes() ([]desktop.ProcessBasic, error) { return f.procs, nil }
func (f *fakePlat) ProcessDetail(pid int) (desktop.ProcessDetail, error) {
	d, ok := f.details[pid]
	if !ok {
		return desktop.ProcessDetail{}, errors.New("no detail")
	}
	return d, nil
}
func (f *fakePlat) ForegroundWindow() (uint64, error) { return f.fg, nil }
func (f *fakePlat) WindowAtRoot(x, y int) (uint64, error) {
	if f.fg == 0x1234 && x >= 20 && x < 100 && y >= 40 && y < 80 {
		return 0x1234, nil
	}
	return 0x9999, nil
}
func (f *fakePlat) CaptureScreen() (*image.RGBA, desktop.Rect, error) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 120))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(i % 251)
		img.Pix[i+1] = uint8((i / 4) % 251)
		img.Pix[i+2] = 90
		img.Pix[i+3] = 255
	}
	return img, desktop.Rect{X: 0, Y: 0, W: 200, H: 120}, nil
}
func (f *fakePlat) SecureDesktop() bool { return f.secure }
func (f *fakePlat) Click(x, y int, button string, count int) error {
	f.clicks++
	return nil
}
func (f *fakePlat) TypeText(text string) error {
	f.typed = append(f.typed, text)
	return nil
}
func (f *fakePlat) DisplayIndex(r desktop.Rect) int { return 1 }
func (f *fakePlat) VirtualScreen() desktop.Rect     { return desktop.Rect{X: 0, Y: 0, W: 200, H: 120} }

func newTestServer(t *testing.T) (*Server, *fakePlat, string) {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "notepad.exe")
	if err := os.WriteFile(exe, []byte("notepad-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := desktop.DefaultHashFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	cfg := desktop.Config{
		Enabled: true,
		AllowedProcesses: []desktop.AllowedProcess{{
			ID: "notepad", Name: "Notepad", ExePath: exe, SHA256: hash,
		}},
		RegionLock:     desktop.RegionLockConfig{Mode: "window"},
		Screenshot:     desktop.ScreenshotConfig{OutsidePolicy: "mosaic", MaskStrength: 16, TempTTLMs: 60000, MaxPixels: 1920, OutputDir: filepath.Join(dir, "shots")},
		LocalRateLimit: desktop.LocalRateLimitConfig{PerMinute: 30, MaxConcurrent: 1},
		DesktopEstop:   desktop.DesktopEstopConfig{LatchFile: filepath.Join(dir, "estop.latch")},
		AuditFile:      filepath.Join(dir, "audit.jsonl"),
	}
	fp := &fakePlat{
		windows: []desktop.RawWindow{
			{Handle: 0x1234, PID: 100, Title: "无标题 - 记事本", Rect: desktop.Rect{X: 20, Y: 20, W: 80, H: 60}, ClientRect: desktop.Rect{X: 20, Y: 40, W: 80, H: 40}, Visible: true},
			{Handle: 0x9999, PID: 400, Title: "控制台浏览器", Rect: desktop.Rect{X: 120, Y: 10, W: 70, H: 100}, ClientRect: desktop.Rect{X: 120, Y: 10, W: 70, H: 100}, Visible: true},
		},
		procs: []desktop.ProcessBasic{
			{PID: 100, ParentPID: 0, Name: "notepad.exe"},
			{PID: 400, ParentPID: 0, Name: "msedge.exe"},
		},
		details: map[int]desktop.ProcessDetail{
			100: {ExePath: exe, StartTimeMs: 1700000000000, SessionID: 1},
			400: {ExePath: `C:\Program Files\msedge.exe`, StartTimeMs: 1700000001000, SessionID: 1},
		},
		fg: 0x1234,
	}
	svc, err := desktop.NewService(cfg, desktop.Options{
		Platform: fp, Audit: desktop.NewAuditLog(cfg.AuditFile),
		Now: func() time.Time { return time.UnixMilli(1700000100000) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return New(svc), fp, cfg.AuditFile
}

func rpcCall(t *testing.T, handler http.Handler, method string, params any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body)))
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("rpc response not json: %v %s", err, rec.Body.String())
	}
	return out
}

func toolCall(t *testing.T, handler http.Handler, name string, args map[string]any) map[string]any {
	t.Helper()
	out := rpcCall(t, handler, "tools/call", map[string]any{"name": name, "arguments": args})
	raw, _ := json.Marshal(out)
	var resp struct {
		Result struct {
			Content           []map[string]any `json:"content"`
			StructuredContent map[string]any   `json:"structuredContent"`
			IsError           bool             `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode rpc: %v", err)
	}
	if resp.Error != nil {
		return map[string]any{"rpc_error": resp.Error.Message, "rpc_code": resp.Error.Code}
	}
	text := ""
	if len(resp.Result.Content) > 0 {
		if s, ok := resp.Result.Content[0]["text"].(string); ok {
			text = s
		}
	}
	return map[string]any{"is_error": resp.Result.IsError, "text": text, "structured": resp.Result.StructuredContent}
}

func TestToolsListAndDiscover(t *testing.T) {
	srv, _, _ := newTestServer(t)
	h := srv.Handler()
	disc := rpcCall(t, h, "server/discover", map[string]any{})
	res := disc["result"].(map[string]any)
	if res["protocolVersion"] != ProtocolVersion {
		t.Fatalf("protocol version: %v", res["protocolVersion"])
	}
	list := rpcCall(t, h, "tools/list", map[string]any{})
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 5 {
		t.Fatalf("want 5 tools, got %d", len(tools))
	}
	want := map[string]bool{"desktop.window_list": true, "desktop.process_list": true, "desktop.screenshot": true, "desktop.mouse_click": true, "desktop.type_text": true}
	for _, raw := range tools {
		tm := raw.(map[string]any)
		name := tm["name"].(string)
		if !want[name] {
			t.Fatalf("unexpected tool %s", name)
		}
		schema := tm["inputSchema"].(map[string]any)
		if schema["additionalProperties"] != false {
			t.Fatalf("tool %s must reject unknown fields", name)
		}
		ann := tm["annotations"].(map[string]any)
		isWrite := name == "desktop.mouse_click" || name == "desktop.type_text"
		if ann["readOnlyHint"].(bool) == isWrite {
			t.Fatalf("tool %s readOnlyHint wrong", name)
		}
	}
}

func TestToolCallsWhitelistAndFailClosed(t *testing.T) {
	srv, fp, audit := newTestServer(t)
	h := srv.Handler()
	wl := toolCall(t, h, "desktop.window_list", map[string]any{})
	if wl["is_error"].(bool) {
		t.Fatalf("window_list failed: %v", wl["text"])
	}
	winID := "win-0000000000001234"
	edgeID := "win-0000000000009999"
	pl := toolCall(t, h, "desktop.process_list", map[string]any{"limit": 10})
	if pl["is_error"].(bool) {
		t.Fatalf("process_list failed: %v", pl["text"])
	}
	shot := toolCall(t, h, "desktop.screenshot", map[string]any{})
	if shot["is_error"].(bool) {
		t.Fatalf("screenshot failed: %v", shot["text"])
	}
	sc := shot["structured"].(map[string]any)
	ids := sc["visible_window_ids"].([]any)
	if len(ids) != 1 || ids[0].(string) != winID {
		t.Fatalf("visible ids wrong: %v", ids)
	}
	if _, ok := sc["image_ref"].(string); !ok {
		t.Fatalf("screenshot missing image_ref: %v", sc)
	}
	click := toolCall(t, h, "desktop.mouse_click", map[string]any{"window_id": winID, "x": 5, "y": 5})
	if click["is_error"].(bool) || fp.clicks != 1 {
		t.Fatalf("click failed: %v clicks=%d", click, fp.clicks)
	}
	denied := toolCall(t, h, "desktop.mouse_click", map[string]any{"window_id": edgeID, "x": 5, "y": 5})
	if !denied["is_error"].(bool) || !strings.Contains(denied["text"].(string), desktop.ReasonProcessNotAllowed) || fp.clicks != 1 {
		t.Fatalf("non-whitelist click must fail closed: %v", denied)
	}
	typed := toolCall(t, h, "desktop.type_text", map[string]any{"window_id": winID, "text": "Hello Dubhe"})
	if typed["is_error"].(bool) || len(fp.typed) != 1 || fp.typed[0] != "Hello Dubhe" {
		t.Fatalf("type_text failed: %v typed=%v", typed, fp.typed)
	}
	cred := toolCall(t, h, "desktop.type_text", map[string]any{"window_id": winID, "text": "password=123"})
	if !cred["is_error"].(bool) || !strings.Contains(cred["text"].(string), desktop.ReasonTextRejected) {
		t.Fatalf("credential text must be rejected: %v", cred)
	}
	badArgs := toolCall(t, h, "desktop.mouse_click", map[string]any{"window_id": winID, "x": 1, "y": 1, "extra": true})
	if !badArgs["is_error"].(bool) || !strings.Contains(badArgs["text"].(string), desktop.ReasonInvalidParams) {
		t.Fatalf("unknown args must be rejected: %v", badArgs)
	}
	unknown := toolCall(t, h, "desktop.shell_exec", map[string]any{})
	if unknown["rpc_code"] != float64(-32602) && unknown["rpc_code"] != -32602 {
		t.Fatalf("unknown tool must be rpc error: %v", unknown)
	}
	raw, err := os.ReadFile(audit)
	if err != nil || len(raw) == 0 {
		t.Fatalf("audit file missing: %v", err)
	}
	if strings.Contains(string(raw), "Hello Dubhe") || strings.Contains(string(raw), "password=123") {
		t.Fatalf("audit leaked raw text: %s", string(raw))
	}
}

func TestReadyzEstop(t *testing.T) {
	srv, _, _ := newTestServer(t)
	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz: %d %s", rec.Code, rec.Body.String())
	}
	latch := srv.svc.Config().DesktopEstop.LatchFile
	if err := os.WriteFile(latch, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec2.Code != http.StatusServiceUnavailable || !strings.Contains(rec2.Body.String(), "estop") {
		t.Fatalf("readyz estop: %d %s", rec2.Code, rec2.Body.String())
	}
	denied := toolCall(t, h, "desktop.window_list", map[string]any{})
	if !denied["is_error"].(bool) || !strings.Contains(denied["text"].(string), desktop.ReasonLocalEstop) {
		t.Fatalf("estop must deny calls: %v", denied)
	}
}
