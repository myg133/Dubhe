package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentos/desktop"
	desktopmcpserver "agentos/desktop/mcpserver"
	"agentos/tool"
)

type fakeDesktopPlatform struct {
	windows []desktop.RawWindow
	procs   []desktop.ProcessBasic
	details map[int]desktop.ProcessDetail
	fg      uint64
	secure  bool
	clicks  int
	typed   []string
}

func (f *fakeDesktopPlatform) ListWindows() ([]desktop.RawWindow, error)  { return f.windows, nil }
func (f *fakeDesktopPlatform) Processes() ([]desktop.ProcessBasic, error) { return f.procs, nil }
func (f *fakeDesktopPlatform) ProcessDetail(pid int) (desktop.ProcessDetail, error) {
	d, ok := f.details[pid]
	if !ok {
		return desktop.ProcessDetail{}, errors.New("no detail")
	}
	return d, nil
}
func (f *fakeDesktopPlatform) ForegroundWindow() (uint64, error) { return f.fg, nil }
func (f *fakeDesktopPlatform) WindowAtRoot(x, y int) (uint64, error) {
	if f.fg == 0x1234 && x >= 20 && x < 100 && y >= 40 && y < 80 {
		return 0x1234, nil
	}
	return 0x9999, nil
}
func (f *fakeDesktopPlatform) CaptureScreen() (*image.RGBA, desktop.Rect, error) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 120))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(i % 251)
		img.Pix[i+1] = uint8((i / 4) % 251)
		img.Pix[i+2] = 90
		img.Pix[i+3] = 255
	}
	return img, desktop.Rect{X: 0, Y: 0, W: 200, H: 120}, nil
}
func (f *fakeDesktopPlatform) SecureDesktop() bool { return f.secure }
func (f *fakeDesktopPlatform) Click(int, int, string, int) error {
	f.clicks++
	return nil
}
func (f *fakeDesktopPlatform) TypeText(text string) error {
	f.typed = append(f.typed, text)
	return nil
}
func (f *fakeDesktopPlatform) DisplayIndex(desktop.Rect) int { return 1 }
func (f *fakeDesktopPlatform) VirtualScreen() desktop.Rect {
	return desktop.Rect{X: 0, Y: 0, W: 200, H: 120}
}

func desktopFixture(t *testing.T) (*desktop.Service, *fakeDesktopPlatform, string) {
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
	fp := &fakeDesktopPlatform{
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
			400: {ExePath: `/nonexistent/msedge.exe`, StartTimeMs: 1700000001000, SessionID: 1},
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
	return svc, fp, cfg.AuditFile
}

func TestDesktopBuiltinValidationAndSelection(t *testing.T) {
	svc, _, _ := desktopFixture(t)
	if _, err := buildDesktopWith(GroupConfig{ReadOnly: true, WriteTools: []string{"desktop.mouse_click"}}, svc); err == nil {
		t.Fatal("read_only=true with write_tools must fail")
	}
	if _, err := buildDesktopWith(GroupConfig{ReadOnly: false}, svc); err == nil {
		t.Fatal("read_only=false without write_tools must fail")
	}
	if _, err := buildDesktopWith(GroupConfig{ReadOnly: false, WriteTools: []string{"desktop.window_list"}}, svc); err == nil {
		t.Fatal("read-only tool in write_tools must fail")
	}
	if _, err := buildDesktopWith(GroupConfig{ReadOnly: false, WriteTools: []string{"desktop.mouse_click", "mouse_click"}}, svc); err == nil {
		t.Fatal("duplicate normalized write tool must fail")
	}
	readOnly, err := buildDesktopWith(GroupConfig{ReadOnly: true}, svc)
	if err != nil {
		t.Fatal(err)
	}
	if len(readOnly) != 3 {
		t.Fatalf("read-only desktop group must expose 3 tools, got %d", len(readOnly))
	}
	writes, err := buildDesktopWith(GroupConfig{ReadOnly: false, WriteTools: []string{"mouse_click", "desktop.type_text"}}, svc)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) != 5 {
		t.Fatalf("write-enabled desktop group must expose 5 tools, got %d", len(writes))
	}
	legacy := desktopmcpserver.New(svc).Tools()
	if len(legacy) != 5 {
		t.Fatalf("legacy desktop tool count unexpected: %d", len(legacy))
	}
	legacyByName := map[string]desktopmcpserver.Tool{}
	for _, lt := range legacy {
		legacyByName[lt.Name] = lt
	}
	for _, e := range writes {
		lt, ok := legacyByName[e.Name]
		if !ok || e.Description != lt.Description || e.Source.Kind != tool.SourceBuiltin || e.Source.Name != tool.SourceNameDesktop || e.Source.MCPServer() != "desktop" {
			t.Fatalf("desktop builtin tool %s metadata mismatch: %+v", e.Name, e)
		}
		var got, want any
		if err := json.Unmarshal([]byte(e.InputSchema), &got); err != nil {
			t.Fatal(err)
		}
		want = normalizedJSON(t, lt.InputSchema)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("desktop builtin tool %s schema differs from legacy MCP", e.Name)
		}
	}
	readNames := map[string]bool{}
	for _, e := range readOnly {
		readNames[e.Name] = true
		if e.SideEffect != tool.SideEffectReadOnly || e.Sensitivity != "S1" || !e.Idempotent {
			t.Fatalf("read-only desktop tool metadata mismatch: %+v", e)
		}
	}
	if readNames["desktop.mouse_click"] || !readNames["desktop.window_list"] {
		t.Fatalf("read-only selection mismatch: %+v", readNames)
	}
}

func TestDesktopBuiltinHandlersUseService(t *testing.T) {
	svc, fp, _ := desktopFixture(t)
	entries, err := buildDesktopWith(GroupConfig{ReadOnly: false, WriteTools: []string{"desktop.mouse_click", "desktop.type_text"}}, svc)
	if err != nil {
		t.Fatal(err)
	}
	wl := entryByName(t, entries, "desktop.window_list")
	res, isErr, text := invokeEntry(t, wl, map[string]any{})
	if isErr {
		t.Fatalf("window_list failed: %s", text)
	}
	if res["count"] != float64(1) {
		t.Fatalf("window_list must only expose whitelisted windows: %+v", res)
	}
	pl := entryByName(t, entries, "desktop.process_list")
	res, isErr, text = invokeEntry(t, pl, map[string]any{"limit": 10})
	if isErr || res["count"] != float64(1) {
		t.Fatalf("process_list mismatch: isErr=%v text=%s res=%+v", isErr, text, res)
	}
	shot := entryByName(t, entries, "desktop.screenshot")
	res, isErr, text = invokeEntry(t, shot, map[string]any{})
	if isErr || res["format"] != "png" {
		t.Fatalf("screenshot mismatch: isErr=%v text=%s res=%+v", isErr, text, res)
	}
	click := entryByName(t, entries, "desktop.mouse_click")
	_, isErr, text = invokeEntry(t, click, map[string]any{"window_id": "win-0000000000001234", "x": 5, "y": 5, "button": "left", "count": float64(1)})
	if isErr {
		t.Fatalf("mouse_click failed: %s", text)
	}
	if fp.clicks != 1 {
		t.Fatalf("mouse_click must call fake platform once: %d", fp.clicks)
	}
	_, isErr, text = invokeEntry(t, click, map[string]any{"window_id": "win-0000000000009999", "x": 5, "y": 5})
	if !isErr || !strings.Contains(text, desktop.ReasonProcessNotAllowed) {
		t.Fatalf("territory denial must surface: isErr=%v text=%s", isErr, text)
	}
	if fp.clicks != 1 {
		t.Fatal("denied click must not inject input")
	}
	typ := entryByName(t, entries, "desktop.type_text")
	_, isErr, text = invokeEntry(t, typ, map[string]any{"window_id": "win-0000000000001234", "text": "Hello Dubhe"})
	if isErr || len(fp.typed) != 1 || fp.typed[0] != "Hello Dubhe" {
		t.Fatalf("type_text mismatch: isErr=%v text=%s typed=%+v", isErr, text, fp.typed)
	}
	tr, err := typ.Handler(context.Background(), tool.Request{ToolName: typ.Name, Args: map[string]any{"window_id": "win-0000000000009999", "text": "hi"}})
	if err != nil || tr == nil || !tr.IsError {
		t.Fatalf("non-whitelist type_text must return tool error: res=%+v err=%v", tr, err)
	}
}
