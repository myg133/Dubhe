package scaffold

const uiDesktopTestGo = `package anchor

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

type fakeUIDesktopPlatform struct {
	windows      []DesktopRawWindow
	procs        []DesktopProcessBasic
	details      map[int]DesktopProcessDetail
	fg           uint64
	screen       *image.RGBA
	origin       DesktopRect
	secure       bool
	displayIndex func(DesktopRect) int
}

func (f *fakeUIDesktopPlatform) ListWindows() ([]DesktopRawWindow, error) {
	return f.windows, nil
}

func (f *fakeUIDesktopPlatform) Processes() ([]DesktopProcessBasic, error) {
	return f.procs, nil
}

func (f *fakeUIDesktopPlatform) ProcessDetail(pid int) (DesktopProcessDetail, error) {
	d, ok := f.details[pid]
	if !ok {
		return DesktopProcessDetail{}, errors.New("no detail")
	}
	return d, nil
}

func (f *fakeUIDesktopPlatform) ForegroundWindow() (uint64, error) { return f.fg, nil }

func (f *fakeUIDesktopPlatform) CaptureScreen() (*image.RGBA, DesktopRect, error) {
	return f.screen, f.origin, nil
}

func (f *fakeUIDesktopPlatform) SecureDesktop() bool { return f.secure }

func (f *fakeUIDesktopPlatform) DisplayIndex(r DesktopRect) int {
	if f.displayIndex != nil {
		return f.displayIndex(r)
	}
	return 1
}

func (f *fakeUIDesktopPlatform) VirtualScreen() DesktopRect {
	if !f.origin.Empty() {
		return f.origin
	}
	return DesktopRect{0, 0, 200, 120}
}

func makeUIDesktopTestScreen(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 5) % 251), G: uint8((y * 7) % 251), B: uint8((x ^ y) % 251), A: 255})
		}
	}
	return img
}

type uidFixture struct {
	svc      *DesktopService
	plat     *fakeUIDesktopPlatform
	cfg      DesktopConfig
	dir      string
	exe      string
	childExe string
	audit    string
	latch    string
	rootWin  string
	childWin string
	minWin   string
	otherWin string
	evilWin  string
}

func newUIDesktopFixture(t *testing.T, mut func(*DesktopConfig), mutPlat func(*fakeUIDesktopPlatform)) *uidFixture {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "client.exe")
	childExe := filepath.Join(dir, "renderer.exe")
	if err := os.WriteFile(exe, []byte("client-test-binary-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childExe, []byte("renderer-test-binary-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	exeHash, err := DesktopHashFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	childHash, err := DesktopHashFile(childExe)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DesktopConfig{
		Enabled: true,
		AllowedProcesses: []DesktopAllowedProcess{{
			ID: "erp-client", Name: "ERP 客户端", ExePath: exe, SHA256: exeHash,
			MatchChildren: true,
			ChildExeAllowlist: []DesktopChildProcess{{ExePath: childExe, SHA256: childHash}},
		}},
		RegionLock:   DesktopRegionLockConfig{Mode: "window"},
		Screenshot:   DesktopScreenshotConfig{OutsidePolicy: "mosaic", MaskStrength: 24, TempTTLMs: 5000, MaxPixels: 1920, OutputDir: filepath.Join(dir, "shots")},
		LocalRateLimit: DesktopLocalRateLimitConfig{PerMinute: 30, MaxConcurrent: 1},
		DesktopEstop: DesktopEstopConfig{LatchFile: filepath.Join(dir, "estop.latch")},
		AuditFile:    filepath.Join(dir, "audit.jsonl"),
	}
	if mut != nil {
		mut(&cfg)
	}
	plat := &fakeUIDesktopPlatform{
		windows: []DesktopRawWindow{
			{Handle: 0x9999, PID: 400, Title: "其他应用窗口", Rect: DesktopRect{60, 10, 80, 90}, ClientRect: DesktopRect{60, 10, 80, 90}, Visible: true},
			{Handle: 0x1234, PID: 100, Title: "客户订单窗口", Rect: DesktopRect{20, 20, 80, 60}, ClientRect: DesktopRect{20, 40, 80, 40}, Visible: true},
			{Handle: 0x7777, PID: 200, Title: "内嵌渲染子窗口", Rect: DesktopRect{150, 20, 40, 30}, ClientRect: DesktopRect{150, 20, 40, 30}, Visible: true},
			{Handle: 0x5555, PID: 101, Title: "最小化客户端", Rect: DesktopRect{0, 0, 80, 60}, ClientRect: DesktopRect{0, 20, 80, 40}, Visible: true, Minimized: true},
			{Handle: 0x8888, PID: 300, Title: "伪造子进程窗口", Rect: DesktopRect{10, 90, 40, 20}, ClientRect: DesktopRect{10, 90, 40, 20}, Visible: true},
		},
		procs: []DesktopProcessBasic{
			{PID: 100, ParentPID: 0, Name: "client.exe"},
			{PID: 101, ParentPID: 0, Name: "client.exe"},
			{PID: 200, ParentPID: 100, Name: "renderer.exe"},
			{PID: 300, ParentPID: 100, Name: "rogue.exe"},
			{PID: 400, ParentPID: 0, Name: "other.exe"},
		},
		details: map[int]DesktopProcessDetail{
			100: {ExePath: exe, StartTimeMs: 1700000000000, SessionID: 1},
			101: {ExePath: exe, StartTimeMs: 1700000001000, SessionID: 1},
			200: {ExePath: childExe, StartTimeMs: 1700000002000, SessionID: 1},
			300: {ExePath: filepath.Join(dir, "rogue.exe"), StartTimeMs: 1700000003000, SessionID: 1},
			400: {ExePath: ` + "`" + `C:\Program Files\Other\other.exe` + "`" + `, StartTimeMs: 1700000004000, SessionID: 1},
		},
		fg:     0x1234,
		origin: DesktopRect{0, 0, 200, 120},
		screen: makeUIDesktopTestScreen(200, 120),
	}
	if mutPlat != nil {
		mutPlat(plat)
	}
	svc, err := NewDesktopService(cfg, DesktopOptions{
		Platform: plat, Audit: NewDesktopAuditLog(cfg.AuditFile),
		Now: func() time.Time { return time.UnixMilli(1700000100000) },
	})
	if err != nil {
		t.Fatalf("new desktop service: %v", err)
	}
	return &uidFixture{
		svc: svc, plat: plat, cfg: cfg, dir: dir, exe: exe, childExe: childExe,
		audit: cfg.AuditFile, latch: cfg.DesktopEstop.LatchFile,
		rootWin: DesktopFormatWindowID(0x1234), childWin: DesktopFormatWindowID(0x7777),
		minWin: DesktopFormatWindowID(0x5555), otherWin: DesktopFormatWindowID(0x9999),
		evilWin: DesktopFormatWindowID(0x8888),
	}
}

func TestUIDesktopWindowAndProcessListWhitelist(t *testing.T) {
	f := newUIDesktopFixture(t, nil, nil)
	wl, err := f.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if wl.Count != 3 || len(wl.Windows) != 3 {
		t.Fatalf("expected 3 whitelist windows, got %+v", wl)
	}
	for _, w := range wl.Windows {
		if w.PID == 400 || w.PID == 300 || strings.Contains(w.Title, "其他") || strings.Contains(w.Title, "伪造") {
			t.Fatalf("non-whitelist window leaked: %+v", w)
		}
		if !strings.HasPrefix(w.SnapshotDigest, "sha256:") {
			t.Fatalf("missing snapshot digest: %+v", w)
		}
	}
	pl, err := f.svc.ProcessList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Count != 3 || len(pl.Processes) != 3 {
		t.Fatalf("expected 3 whitelist processes, got %+v", pl)
	}
	roles := map[int]string{}
	for _, p := range pl.Processes {
		if p.PID == 300 || p.PID == 400 || p.OwnerID != "erp-client" {
			t.Fatalf("non-whitelist process leaked: %+v", p)
		}
		roles[p.PID] = p.Role
	}
	if roles[100] != "root" || roles[200] != "child" || roles[101] != "root" {
		t.Fatalf("unexpected process roles: %+v", roles)
	}
	if _, err := f.svc.WindowList(map[string]any{"bogus": 1}); desktopReasonCode(err) != DesktopReasonInvalidParams {
		t.Fatalf("unknown arg must be rejected: %v", err)
	}
	limited, err := f.svc.WindowList(map[string]any{"limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(limited.Windows) != 1 || !limited.Truncated || limited.Count != 3 {
		t.Fatalf("limit handling wrong: %+v", limited)
	}
}

func verifyUIDesktopMosaic(t *testing.T, f *uidFixture, res DesktopScreenshotResult, allowed []bool) *image.RGBA {
	t.Helper()
	raw, err := os.ReadFile(res.ImageRef)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if res.SHA256 != "sha256:"+hex.EncodeToString(sum[:]) || res.Bytes != len(raw) {
		t.Fatalf("digest or size mismatch")
	}
	decoded, err := png.Decode(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	rgba, ok := decoded.(*image.RGBA)
	if !ok {
		t.Fatalf("decoded type %T", decoded)
	}
	if rgba.Bounds().Dx() != 200 || rgba.Bounds().Dy() != 120 {
		t.Fatalf("unexpected screenshot size: %v", rgba.Bounds())
	}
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
	for y := 0; y < 120; y++ {
		for x := 0; x < 200; x++ {
			if !allowed[y*200+x] {
				continue
			}
			so := f.plat.screen.PixOffset(x, y)
			do := rgba.PixOffset(x, y)
			if rgba.Pix[do] != f.plat.screen.Pix[so] || rgba.Pix[do+1] != f.plat.screen.Pix[so+1] || rgba.Pix[do+2] != f.plat.screen.Pix[so+2] {
				t.Fatalf("allowed pixel changed at %d,%d", x, y)
			}
		}
	}
	return rgba
}

func TestUIDesktopScreenshotMasksOutsideAndFailsClosed(t *testing.T) {
	f := newUIDesktopFixture(t, nil, nil)
	res, err := f.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.VisibleWindowIDs) != 2 {
		t.Fatalf("expected root and child visible: %+v", res.VisibleWindowIDs)
	}
	for _, id := range res.VisibleWindowIDs {
		if id == f.otherWin || id == f.minWin || id == f.evilWin {
			t.Fatalf("non-whitelist window visible: %+v", res.VisibleWindowIDs)
		}
	}
	if res.MaskedRatio <= 0 || res.MaskedRatio >= 1 || len(res.MaskedRegions) == 0 {
		t.Fatalf("mask metadata wrong: %+v", res)
	}
	zw := []DesktopZWindow{
		{Handle: 0x9999, Allowed: false, Rect: DesktopRect{60, 10, 80, 90}},
		{Handle: 0x1234, Allowed: true, Rect: DesktopRect{20, 20, 80, 60}},
		{Handle: 0x7777, Allowed: true, Rect: DesktopRect{150, 20, 40, 30}},
	}
	allowed := desktopAllowedMask(200, 120, f.plat.origin, zw)
	rgba := verifyUIDesktopMosaic(t, f, res, allowed)
	changed := false
	for y := 0; y < 120 && !changed; y++ {
		for x := 0; x < 200; x++ {
			if allowed[y*200+x] {
				continue
			}
			so := f.plat.screen.PixOffset(x, y)
			do := rgba.PixOffset(x, y)
			if rgba.Pix[do] != f.plat.screen.Pix[so] || rgba.Pix[do+1] != f.plat.screen.Pix[so+1] || rgba.Pix[do+2] != f.plat.screen.Pix[so+2] {
				changed = true
				break
			}
		}
	}
	if !changed {
		t.Fatal("masked region kept original pixels")
	}
	_, err = f.svc.Screenshot(map[string]any{"window_id": f.otherWin})
	if desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("non-whitelist screenshot must fail closed: %v", err)
	}
	_, err = f.svc.Screenshot(map[string]any{"window_id": f.evilWin})
	if desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("forged child screenshot must fail closed: %v", err)
	}
	_, err = f.svc.Screenshot(map[string]any{"window_id": f.minWin})
	if desktopReasonCode(err) != DesktopReasonWindowNotVisible {
		t.Fatalf("minimized screenshot must be rejected: %v", err)
	}
	_, err = f.svc.Screenshot(map[string]any{"window_id": "bad-id"})
	if desktopReasonCode(err) != DesktopReasonInvalidParams {
		t.Fatalf("invalid window id must be rejected: %v", err)
	}
	_, err = f.svc.Screenshot(map[string]any{"window_id": DesktopFormatWindowID(0x4242)})
	if desktopReasonCode(err) != DesktopReasonWindowUnowned {
		t.Fatalf("unknown window must be rejected: %v", err)
	}
	onlyRoot, err := f.svc.Screenshot(map[string]any{"window_id": f.rootWin})
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyRoot.VisibleWindowIDs) != 1 || onlyRoot.VisibleWindowIDs[0] != f.rootWin {
		t.Fatalf("window_id screenshot must keep only target window: %+v", onlyRoot.VisibleWindowIDs)
	}
	cropFixture := newUIDesktopFixture(t, func(c *DesktopConfig) { c.Screenshot.OutsidePolicy = "crop" }, nil)
	cropRes, err := cropFixture.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cropRes.Width != 170 || cropRes.Height != 60 {
		t.Fatalf("crop bounds wrong: %dx%d", cropRes.Width, cropRes.Height)
	}
	noAllowed := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		p.windows = []DesktopRawWindow{{Handle: 0x9999, PID: 400, Title: "其他应用窗口", Rect: DesktopRect{60, 10, 80, 90}, Visible: true}}
	})
	if _, err := noAllowed.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonWindowNotVisible {
		t.Fatalf("no allowed window must fail closed: %v", err)
	}
	secureFixture := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) { p.secure = true })
	if _, err := secureFixture.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonSecureDesktopActive {
		t.Fatalf("secure desktop must fail closed: %v", err)
	}
}

func TestUIDesktopWhitelistIntegrityEstopAndAudit(t *testing.T) {
	f := newUIDesktopFixture(t, nil, nil)
	if err := os.WriteFile(f.exe, []byte("client-test-binary-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("tampered hash must fail closed: %v", err)
	}
	if _, err := f.svc.ProcessList(nil); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("tampered hash process list must fail closed: %v", err)
	}
	if _, err := f.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("tampered hash screenshot must fail closed: %v", err)
	}
	if _, err := os.Stat(f.cfg.Screenshot.OutputDir); err == nil {
		entries, _ := os.ReadDir(f.cfg.Screenshot.OutputDir)
		if len(entries) != 0 {
			t.Fatalf("denied screenshot must not store files: %v", entries)
		}
	}
	bad := f.cfg
	bad.AllowedProcesses = nil
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("empty whitelist must be rejected")
	}
	bad = f.cfg
	bad.AllowedProcesses = []DesktopAllowedProcess{{ID: "x", ExePath: ` + "`" + `relative\x.exe` + "`" + `, SHA256: f.cfg.AllowedProcesses[0].SHA256}}
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("relative exe path must be rejected")
	}
	bad = f.cfg
	bad.AllowedProcesses = []DesktopAllowedProcess{{ID: "x", ExePath: f.exe, SHA256: "sha256:abc"}}
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("bad hash must be rejected")
	}
	bad = f.cfg
	bad.AuditFile = ""
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("missing audit file must be rejected")
	}
	if _, err := NewDesktopService(f.cfg, DesktopOptions{
		Platform: f.plat, HashFile: func(string) (string, error) { return "sha256:" + strings.Repeat("0", 64), nil },
	}); err == nil {
		t.Fatal("whitelist mismatch at startup must fail closed")
	}
	okFixture := newUIDesktopFixture(t, nil, nil)
	if err := os.WriteFile(okFixture.latch, []byte("engage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := okFixture.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonLocalEstop {
		t.Fatalf("estop must deny window list: %v", err)
	}
	if _, err := okFixture.svc.ProcessList(nil); desktopReasonCode(err) != DesktopReasonLocalEstop {
		t.Fatalf("estop must deny process list: %v", err)
	}
	if _, err := okFixture.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonLocalEstop {
		t.Fatalf("estop must deny screenshot: %v", err)
	}
	if err := os.Remove(okFixture.latch); err != nil {
		t.Fatal(err)
	}
	if _, err := okFixture.svc.Screenshot(nil); err != nil {
		t.Fatalf("screenshot after estop release failed: %v", err)
	}
	raw, err := os.ReadFile(okFixture.audit)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 1 {
		t.Fatal("audit log empty")
	}
	sawScreenshot := false
	for _, line := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("audit line not json: %v", err)
		}
		if rec["tool"] == "desktop.screenshot" && rec["outcome"] == "succeeded" {
			sawScreenshot = true
			if rec["sha256"] == nil || rec["masked_ratio"] == nil {
				t.Fatalf("screenshot audit missing metadata: %v", rec)
			}
		}
	}
	if !sawScreenshot {
		t.Fatal("audit missing screenshot success record")
	}
}

func TestUIDesktopRegionLockProcessTreeAndSnapshot(t *testing.T) {
	locked := newUIDesktopFixture(t, func(c *DesktopConfig) { c.RegionLock.AllowDisplays = []int{1} }, func(p *fakeUIDesktopPlatform) {
		p.displayIndex = func(r DesktopRect) int {
			if r.X >= 150 {
				return 2
			}
			return 1
		}
	})
	res, err := locked.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.VisibleWindowIDs) != 1 || res.VisibleWindowIDs[0] != locked.rootWin {
		t.Fatalf("display lock must mask disallowed display: %+v", res.VisibleWindowIDs)
	}
	crossSession := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		d := p.details[200]
		d.SessionID = 2
		p.details[200] = d
	})
	wl, err := crossSession.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range wl.Windows {
		if w.PID == 200 {
			t.Fatalf("cross-session child window must be excluded: %+v", w)
		}
	}
	pl, err := crossSession.svc.ProcessList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pl.Processes {
		if p.PID == 200 {
			t.Fatalf("cross-session child process must be excluded: %+v", p)
		}
	}
	if _, err := DesktopParseWindowID("win-0000000000001234"); err != nil {
		t.Fatalf("valid window id rejected: %v", err)
	}
	if _, err := DesktopParseWindowID("win-000000000000ABCD"); err == nil {
		t.Fatal("uppercase window id must be rejected")
	}
	if err := DesktopCheckLeastPrivilege(true); err == nil {
		t.Fatal("elevated process must be refused")
	}
	if err := DesktopCheckLeastPrivilege(false); err != nil {
		t.Fatalf("non-elevated process must pass: %v", err)
	}
	a := DesktopWindowSnapshotDigest("win-0000000000001234", 100, 1, "sha256:"+strings.Repeat("a", 64), "t", DesktopRect{0, 0, 10, 10}, DesktopRect{0, 0, 10, 10})
	b := DesktopWindowSnapshotDigest("win-0000000000001234", 100, 1, "sha256:"+strings.Repeat("a", 64), "t", DesktopRect{0, 0, 11, 10}, DesktopRect{0, 0, 10, 10})
	if !strings.HasPrefix(a, "sha256:") || a == b {
		t.Fatalf("snapshot digest must bind geometry: %s %s", a, b)
	}
}
`
