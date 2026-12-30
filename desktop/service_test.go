package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type clickRec struct {
	x, y   int
	button string
	count  int
}

type fakePlatform struct {
	windows []RawWindow
	procs   []ProcessBasic
	details map[int]ProcessDetail
	fg      uint64
	topAt   func(x, y int) uint64
	screen  *image.RGBA
	origin  Rect
	secure  bool
	clicks  []clickRec
	typed   []string
}

func (f *fakePlatform) ListWindows() ([]RawWindow, error)  { return f.windows, nil }
func (f *fakePlatform) Processes() ([]ProcessBasic, error) { return f.procs, nil }
func (f *fakePlatform) ProcessDetail(pid int) (ProcessDetail, error) {
	d, ok := f.details[pid]
	if !ok {
		return ProcessDetail{}, errors.New("no detail")
	}
	return d, nil
}
func (f *fakePlatform) ForegroundWindow() (uint64, error) { return f.fg, nil }
func (f *fakePlatform) WindowAtRoot(x, y int) (uint64, error) {
	if f.topAt != nil {
		return f.topAt(x, y), nil
	}
	return 0, errors.New("no window")
}
func (f *fakePlatform) CaptureScreen() (*image.RGBA, Rect, error) { return f.screen, f.origin, nil }
func (f *fakePlatform) SecureDesktop() bool                       { return f.secure }
func (f *fakePlatform) Click(x, y int, button string, count int) error {
	f.clicks = append(f.clicks, clickRec{x: x, y: y, button: button, count: count})
	return nil
}
func (f *fakePlatform) TypeText(text string) error {
	f.typed = append(f.typed, text)
	return nil
}
func (f *fakePlatform) DisplayIndex(r Rect) int { return 1 }
func (f *fakePlatform) VirtualScreen() Rect {
	if !f.origin.Empty() {
		return f.origin
	}
	return Rect{0, 0, 1920, 1080}
}

type serviceFixture struct {
	svc     *Service
	plat    *fakePlatform
	cfg     Config
	dir     string
	exe     string
	winID   string
	minID   string
	edgeID  string
	audit   string
	latch   string
	allowed []AllowedProcess
}

func newServiceFixture(t *testing.T, mut func(*Config)) *serviceFixture {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "notepad.exe")
	if err := os.WriteFile(exe, []byte("notepad-test-binary-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash := testHashFor(t, exe)
	cfg := validConfig(exe, hash, dir)
	cfg.Screenshot.OutputDir = filepath.Join(dir, "shots")
	cfg.DesktopEstop.LatchFile = filepath.Join(dir, "estop.latch")
	cfg.AuditFile = filepath.Join(dir, "audit.jsonl")
	if mut != nil {
		mut(&cfg)
	}
	plat := &fakePlatform{
		windows: []RawWindow{
			{Handle: 0x1234, PID: 100, Title: "无标题 - 记事本", Rect: Rect{20, 20, 80, 60}, ClientRect: Rect{20, 40, 80, 40}, Visible: true},
			{Handle: 0x5555, PID: 101, Title: "最小化的记事本", Rect: Rect{0, 0, 80, 60}, ClientRect: Rect{0, 20, 80, 40}, Visible: true, Minimized: true},
			{Handle: 0x9999, PID: 400, Title: "天枢 · Dubhe 运行控制台", Rect: Rect{120, 10, 70, 100}, ClientRect: Rect{120, 10, 70, 100}, Visible: true},
		},
		procs: []ProcessBasic{
			{PID: 100, ParentPID: 0, Name: "notepad.exe"},
			{PID: 101, ParentPID: 0, Name: "notepad.exe"},
			{PID: 400, ParentPID: 0, Name: "msedge.exe"},
		},
		details: map[int]ProcessDetail{
			100: {ExePath: exe, StartTimeMs: 1700000000000, SessionID: 1},
			101: {ExePath: exe, StartTimeMs: 1700000001000, SessionID: 1},
			400: {ExePath: `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, StartTimeMs: 1700000002000, SessionID: 1},
		},
		fg:     0x1234,
		origin: Rect{0, 0, 200, 120},
		screen: makeTestScreen(200, 120),
	}
	plat.topAt = func(x, y int) uint64 {
		if x >= 20 && x < 100 && y >= 40 && y < 80 {
			return 0x1234
		}
		if x >= 120 && x < 190 && y >= 10 && y < 110 {
			return 0x9999
		}
		return 0
	}
	audit := NewAuditLog(cfg.AuditFile)
	svc, err := NewService(cfg, Options{Platform: plat, Audit: audit, Now: func() time.Time { return time.UnixMilli(1700000100000) }})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return &serviceFixture{
		svc: svc, plat: plat, cfg: cfg, dir: dir, exe: exe,
		winID: FormatWindowID(0x1234), minID: FormatWindowID(0x5555), edgeID: FormatWindowID(0x9999),
		audit: cfg.AuditFile, latch: cfg.DesktopEstop.LatchFile,
		allowed: cfg.AllowedProcesses,
	}
}

func makeTestScreen(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 5) % 251), G: uint8((y * 7) % 251), B: uint8((x ^ y) % 251), A: 255})
		}
	}
	return img
}

func TestServiceWindowListAndProcessList(t *testing.T) {
	f := newServiceFixture(t, nil)
	wl, err := f.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if wl.Count != 2 || len(wl.Windows) != 2 {
		t.Fatalf("expected two whitelist windows, got %+v", wl)
	}
	for _, w := range wl.Windows {
		if w.PID == 400 || strings.Contains(w.Title, "控制台") {
			t.Fatalf("non-whitelist window leaked: %+v", w)
		}
		if !strings.EqualFold(w.ExePath, f.exe) {
			t.Fatalf("exe path not returned: %+v", w)
		}
	}
	pl, err := f.svc.ProcessList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Count != 2 {
		t.Fatalf("process list count=%d", pl.Count)
	}
	for _, p := range pl.Processes {
		if p.PID == 400 || p.OwnerID != "notepad" || p.Role != "root" {
			t.Fatalf("unexpected process entry: %+v", p)
		}
	}
	if _, err := f.svc.WindowList(map[string]any{"bogus": 1}); ReasonCode(err) != ReasonInvalidParams {
		t.Fatalf("unknown arg must be rejected: %v", err)
	}
}

func TestServiceScreenshotMasksOutsideWindows(t *testing.T) {
	f := newServiceFixture(t, nil)
	res, err := f.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.VisibleWindowIDs) != 1 || res.VisibleWindowIDs[0] != f.winID {
		t.Fatalf("visible ids wrong: %+v", res.VisibleWindowIDs)
	}
	if res.MaskedRatio <= 0 || res.MaskedRatio >= 1 {
		t.Fatalf("masked ratio wrong: %v", res.MaskedRatio)
	}
	raw, err := os.ReadFile(res.ImageRef)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if res.SHA256 != "sha256:"+hex.EncodeToString(sum[:]) || res.Bytes != len(raw) {
		t.Fatalf("digest/size mismatch")
	}
	decoded, err := png.Decode(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	rgba, ok := decoded.(*image.RGBA)
	if !ok {
		t.Fatalf("decoded type %T", decoded)
	}
	origin := f.plat.origin
	zw := []ZWindow{
		{Handle: 0x1234, Allowed: true, Rect: Rect{20, 20, 80, 60}},
		{Handle: 0x9999, Allowed: false, Rect: Rect{120, 10, 70, 100}},
	}
	allowed := AllowedMask(200, 120, origin, zw)
	block := f.cfg.Screenshot.MaskStrength
	for by := 0; by < 120; by += block {
		for bx := 0; bx < 200; bx += block {
			first := [3]byte{}
			seen := false
			for y := by; y < by+block && y < 120; y++ {
				for x := bx; x < bx+block && x < 200; x++ {
					if allowed[y*200+x] {
						continue
					}
					o := rgba.PixOffset(x, y)
					cur := [3]byte{rgba.Pix[o], rgba.Pix[o+1], rgba.Pix[o+2]}
					if !seen {
						first = cur
						seen = true
					} else if cur != first {
						t.Fatalf("masked block (%d,%d) not uniform", bx, by)
					}
				}
			}
		}
	}
	for y := 20; y < 80; y++ {
		for x := 20; x < 100; x++ {
			so := f.plat.screen.PixOffset(x, y)
			do := rgba.PixOffset(x, y)
			if rgba.Pix[do] != f.plat.screen.Pix[so] || rgba.Pix[do+1] != f.plat.screen.Pix[so+1] || rgba.Pix[do+2] != f.plat.screen.Pix[so+2] {
				t.Fatalf("allowed pixel changed at %d,%d", x, y)
			}
		}
	}
}

func TestServiceMouseClickFlowAndFailClosed(t *testing.T) {
	f := newServiceFixture(t, nil)
	out, err := f.svc.MouseClick(map[string]any{"window_id": f.winID, "x": 10, "y": 8})
	if err != nil {
		t.Fatalf("click failed: %v", err)
	}
	if len(f.plat.clicks) != 1 || f.plat.clicks[0] != (clickRec{x: 30, y: 48, button: "left", count: 1}) {
		t.Fatalf("click not injected correctly: %+v out=%+v", f.plat.clicks, out)
	}
	cases := []struct {
		name string
		args map[string]any
		want string
		mut  func()
	}{
		{"non_whitelist", map[string]any{"window_id": f.edgeID, "x": 1, "y": 1}, ReasonProcessNotAllowed, nil},
		{"minimized", map[string]any{"window_id": f.minID, "x": 1, "y": 1}, ReasonWindowNotVisible, nil},
		{"region_violation", map[string]any{"window_id": f.winID, "x": 999, "y": 1}, ReasonRegionViolation, nil},
		{"unknown_window", map[string]any{"window_id": FormatWindowID(0x7777), "x": 1, "y": 1}, ReasonWindowUnowned, nil},
		{"wrong_snapshot", map[string]any{"window_id": f.winID, "x": 1, "y": 1, "snapshot_digest": "sha256:" + strings.Repeat("0", 64)}, ReasonWindowChanged, nil},
		{"covered_by_overlay", map[string]any{"window_id": f.winID, "x": 1, "y": 1}, ReasonTargetNotAllowed, func() {
			f.plat.topAt = func(x, y int) uint64 { return 0x9999 }
		}},
		{"secure_desktop", map[string]any{"window_id": f.winID, "x": 1, "y": 1}, ReasonSecureDesktopActive, func() {
			f.plat.secure = true
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(f.plat.clicks)
			if tc.mut != nil {
				tc.mut()
			}
			_, err := f.svc.MouseClick(tc.args)
			if ReasonCode(err) != tc.want {
				t.Fatalf("got %v want %s", err, tc.want)
			}
			if len(f.plat.clicks) != before {
				t.Fatal("denied click must not inject input")
			}
			if tc.mut != nil {
				f.plat.secure = false
				f.plat.topAt = func(x, y int) uint64 {
					if x >= 20 && x < 100 && y >= 40 && y < 80 {
						return 0x1234
					}
					return 0
				}
			}
		})
	}
	if _, err := f.svc.MouseClick(map[string]any{"window_id": f.winID, "x": 1, "y": 1, "button": "warp"}); ReasonCode(err) != ReasonInvalidParams {
		t.Fatalf("bad button must be invalid_params: %v", err)
	}
}

func TestServiceTypeTextFlowAndFailClosed(t *testing.T) {
	f := newServiceFixture(t, nil)
	out, err := f.svc.TypeText(map[string]any{"window_id": f.winID, "text": "Hello Dubhe"})
	if err != nil {
		t.Fatalf("type failed: %v", err)
	}
	if len(f.plat.typed) != 1 || f.plat.typed[0] != "Hello Dubhe" || out.Chars != 11 {
		t.Fatalf("typed wrong: %+v out=%+v", f.plat.typed, out)
	}
	f.plat.fg = 0x9999
	if _, err := f.svc.TypeText(map[string]any{"window_id": f.winID, "text": "abc"}); ReasonCode(err) != ReasonWindowNotForeground {
		t.Fatalf("foreground mismatch must deny: %v", err)
	}
	f.plat.fg = 0x1234
	if _, err := f.svc.TypeText(map[string]any{"window_id": f.winID, "text": "password=abc"}); ReasonCode(err) != ReasonTextRejected {
		t.Fatalf("credential text must be rejected: %v", err)
	}
	if _, err := f.svc.TypeText(map[string]any{"window_id": f.edgeID, "text": "hi"}); ReasonCode(err) != ReasonProcessNotAllowed {
		t.Fatalf("non whitelist type must deny: %v", err)
	}
	if len(f.plat.typed) != 1 {
		t.Fatalf("denied calls must not type: %+v", f.plat.typed)
	}
	raw, err := os.ReadFile(f.audit)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "Hello Dubhe") || strings.Contains(string(raw), "password=abc") {
		t.Fatalf("audit must not contain raw input text: %s", string(raw))
	}
	if !strings.Contains(string(raw), `"tool":"desktop.type_text"`) {
		t.Fatalf("audit missing type_text record: %s", string(raw))
	}
}

func TestServicePrecheckNoSideEffectsAndEstopAndRateLimit(t *testing.T) {
	f := newServiceFixture(t, nil)
	if err := f.svc.Precheck("desktop.mouse_click", map[string]any{"window_id": f.winID, "x": 5, "y": 5}); err != nil {
		t.Fatal(err)
	}
	if ReasonCode(f.svc.Precheck("desktop.mouse_click", map[string]any{"window_id": f.edgeID, "x": 5, "y": 5})) != ReasonProcessNotAllowed {
		t.Fatal("precheck must deny non whitelist")
	}
	if len(f.plat.clicks) != 0 || len(f.plat.typed) != 0 {
		t.Fatal("precheck must not have side effects")
	}
	if err := os.WriteFile(f.latch, []byte("engage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.WindowList(nil); ReasonCode(err) != ReasonLocalEstop {
		t.Fatalf("estop must deny window list: %v", err)
	}
	if _, err := f.svc.MouseClick(map[string]any{"window_id": f.winID, "x": 1, "y": 1}); ReasonCode(err) != ReasonLocalEstop {
		t.Fatalf("estop must deny click: %v", err)
	}
	_ = os.Remove(f.latch)
	f2 := newServiceFixture(t, func(c *Config) { c.LocalRateLimit.PerMinute = 2 })
	args := map[string]any{"window_id": f2.winID, "x": 5, "y": 5}
	if _, err := f2.svc.MouseClick(args); err != nil {
		t.Fatal(err)
	}
	if _, err := f2.svc.MouseClick(args); err != nil {
		t.Fatal(err)
	}
	if _, err := f2.svc.MouseClick(args); ReasonCode(err) != ReasonLocalRateLimited {
		t.Fatalf("third click must be rate limited: %v", err)
	}
}

func TestServiceWhitelistTamperFailClosed(t *testing.T) {
	f := newServiceFixture(t, nil)
	if err := os.WriteFile(f.exe, []byte("notepad-test-binary-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.WindowList(nil); ReasonCode(err) != ReasonProcessNotAllowed {
		t.Fatalf("tampered exe hash must fail closed: %v", err)
	}
	if _, err := f.svc.MouseClick(map[string]any{"window_id": f.winID, "x": 1, "y": 1}); ReasonCode(err) != ReasonProcessNotAllowed {
		t.Fatalf("tampered exe click must fail closed: %v", err)
	}
	raw, _ := os.ReadFile(f.audit)
	if len(raw) > 0 {
		var rec map[string]any
		line := strings.Split(strings.TrimSpace(string(raw)), "\n")[0]
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("audit line not json: %v", err)
		}
	}
}

func TestCheckLeastPrivilege(t *testing.T) {
	if err := CheckLeastPrivilege(true); err == nil {
		t.Fatal("elevated must be refused")
	}
	if err := CheckLeastPrivilege(false); err != nil {
		t.Fatalf("non elevated must pass: %v", err)
	}
}
