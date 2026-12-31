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
	windows           []DesktopRawWindow
	procs             []DesktopProcessBasic
	details           map[int]DesktopProcessDetail
	fg                uint64
	screen            *image.RGBA
	origin            DesktopRect
	displays          []DesktopRect
	secure            bool
	currentSession    int
	currentSessionErr error
	anchorSecurity    DesktopProcessSecurity
	currentSecurityErr error
	listHook          func(call int, base []DesktopRawWindow) []DesktopRawWindow
	listCalls         int
	processesHook     func(call int) []DesktopProcessBasic
	processesCalls    int
	displaysHook      func(call int) []DesktopRect
	displaysCalls     int
	captureCalls      int
	captureHook       func(*fakeUIDesktopPlatform)
}

func (f *fakeUIDesktopPlatform) ListWindows() ([]DesktopRawWindow, error) {
	f.listCalls++
	if f.listHook != nil {
		base := append([]DesktopRawWindow(nil), f.windows...)
		return f.listHook(f.listCalls, base), nil
	}
	return f.windows, nil
}

func (f *fakeUIDesktopPlatform) Processes() ([]DesktopProcessBasic, error) {
	f.processesCalls++
	if f.processesHook != nil {
		return f.processesHook(f.processesCalls), nil
	}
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
	f.captureCalls++
	if f.captureHook != nil {
		f.captureHook(f)
	}
	return f.screen, f.origin, nil
}

func (f *fakeUIDesktopPlatform) SecureDesktop() bool { return f.secure }

func (f *fakeUIDesktopPlatform) Displays() []DesktopRect {
	f.displaysCalls++
	if f.displaysHook != nil {
		return f.displaysHook(f.displaysCalls)
	}
	return f.displays
}

func (f *fakeUIDesktopPlatform) CurrentSessionID() (int, error) {
	if f.currentSessionErr != nil {
		return 0, f.currentSessionErr
	}
	return f.currentSession, nil
}

func (f *fakeUIDesktopPlatform) CurrentSecurity() (DesktopProcessSecurity, error) {
	if f.currentSecurityErr != nil {
		return DesktopProcessSecurity{}, f.currentSecurityErr
	}
	return f.anchorSecurity, nil
}

func (f *fakeUIDesktopPlatform) VirtualScreen() DesktopRect {
	if !f.origin.Empty() {
		return f.origin
	}
	return DesktopRect{0, 0, 240, 120}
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
	svc         *DesktopService
	plat        *fakeUIDesktopPlatform
	cfg         DesktopConfig
	dir         string
	exe         string
	childExe    string
	audit       string
	latch       string
	rootWin     string
	childWin    string
	minWin      string
	otherWin    string
	evilWin     string
	cloakedWin  string
	verifyCalls []string
	verifyErr   error
	nowMs       int64
}

func uidTestSignature() *DesktopSignature {
	return &DesktopSignature{Required: true, Type: "authenticode", Subject: "O=Test Publisher"}
}

func buildUIDesktopFixtureEnv(t *testing.T, mut func(*DesktopConfig), mutPlat func(*fakeUIDesktopPlatform)) *uidFixture {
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
			Signature:     uidTestSignature(),
			MatchChildren: true,
			ChildExeAllowlist: []DesktopChildProcess{{ExePath: childExe, SHA256: childHash, Signature: uidTestSignature()}},
			MaxInstances:      2,
		}},
		RegionLock:     DesktopRegionLockConfig{Mode: "window", AllowDisplays: []int{1, 2}},
		Screenshot:     DesktopScreenshotConfig{OutsidePolicy: "mosaic", MaskStrength: 24, TempTTLMs: 5000, MaxPixels: 1920, OutputDir: filepath.Join(dir, "shots")},
		LocalRateLimit: DesktopLocalRateLimitConfig{PerMinute: 30, MaxConcurrent: 1},
		DesktopEstop:   DesktopEstopConfig{LatchFile: filepath.Join(dir, "estop.latch")},
		AuditFile:      filepath.Join(dir, "audit.jsonl"),
	}
	if mut != nil {
		mut(&cfg)
	}
	plat := &fakeUIDesktopPlatform{
		windows: []DesktopRawWindow{
			{Handle: 0x9999, PID: 400, Title: "其他应用窗口", Rect: DesktopRect{160, 70, 60, 40}, ClientRect: DesktopRect{160, 70, 60, 40}, Visible: true},
			{Handle: 0x1234, PID: 100, Title: strings.Repeat("A", 60) + "客户订单窗口", Rect: DesktopRect{20, 20, 120, 60}, ClientRect: DesktopRect{20, 40, 120, 40}, Visible: true},
			{Handle: 0x7777, PID: 200, Title: "内嵌渲染子窗口", Rect: DesktopRect{150, 20, 40, 30}, ClientRect: DesktopRect{150, 20, 40, 30}, Visible: true},
			{Handle: 0x5555, PID: 101, Title: "最小化客户端", Rect: DesktopRect{0, 0, 80, 60}, ClientRect: DesktopRect{0, 20, 80, 40}, Visible: true, Minimized: true},
			{Handle: 0x8888, PID: 300, Title: "伪造子进程窗口", Rect: DesktopRect{10, 90, 40, 20}, ClientRect: DesktopRect{10, 90, 40, 20}, Visible: true},
			{Handle: 0x6666, PID: 101, Title: "其他虚拟桌面隐藏窗口", Rect: DesktopRect{0, 0, 80, 60}, ClientRect: DesktopRect{0, 20, 80, 40}, Visible: true, Cloaked: true},
		},
		procs: []DesktopProcessBasic{
			{PID: 100, ParentPID: 0, Name: "client.exe"},
			{PID: 101, ParentPID: 0, Name: "client.exe"},
			{PID: 200, ParentPID: 100, Name: "renderer.exe"},
			{PID: 300, ParentPID: 100, Name: "rogue.exe"},
			{PID: 400, ParentPID: 0, Name: "other.exe"},
		},
		details: map[int]DesktopProcessDetail{
			100: {ExePath: exe, StartTimeMs: 1700000000000, SessionID: 1, UserSID: "S-1-5-21-1000-1001", IntegrityLevel: "medium"},
			101: {ExePath: exe, StartTimeMs: 1700000001000, SessionID: 1, UserSID: "S-1-5-21-1000-1001", IntegrityLevel: "medium"},
			200: {ExePath: childExe, StartTimeMs: 1700000002000, SessionID: 1, UserSID: "S-1-5-21-1000-1001", IntegrityLevel: "medium"},
			300: {ExePath: filepath.Join(dir, "rogue.exe"), StartTimeMs: 1700000003000, SessionID: 1, UserSID: "S-1-5-21-9999-4001", IntegrityLevel: "medium"},
			400: {ExePath: "C:\\Program Files\\Other\\other.exe", StartTimeMs: 1700000004000, SessionID: 1, UserSID: "S-1-5-21-9999-4001", IntegrityLevel: "medium"},
		},
		fg:             0x1234,
		origin:         DesktopRect{0, 0, 240, 120},
		displays:       []DesktopRect{{0, 0, 120, 120}, {120, 0, 120, 120}},
		screen:         makeUIDesktopTestScreen(240, 120),
		currentSession: 1,
		anchorSecurity: DesktopProcessSecurity{UserSID: "S-1-5-21-1000-1001", IntegrityLevel: "medium"},
	}
	if mutPlat != nil {
		mutPlat(plat)
	}
	f := &uidFixture{
		plat: plat, cfg: cfg, dir: dir, exe: exe, childExe: childExe,
		audit: cfg.AuditFile, latch: cfg.DesktopEstop.LatchFile,
		rootWin: DesktopFormatWindowID(0x1234), childWin: DesktopFormatWindowID(0x7777),
		minWin: DesktopFormatWindowID(0x5555), otherWin: DesktopFormatWindowID(0x9999),
		evilWin: DesktopFormatWindowID(0x8888), cloakedWin: DesktopFormatWindowID(0x6666),
		nowMs: 1700000100000,
	}
	return f
}

func uidServiceForFixture(f *uidFixture, plat DesktopPlatform) (*DesktopService, error) {
	return NewDesktopService(f.cfg, DesktopOptions{
		Platform: plat, Audit: NewDesktopAuditLog(f.cfg.AuditFile),
		Now: func() time.Time { return time.UnixMilli(f.nowMs) },
		VerifySignature: func(path, subject string) error {
			f.verifyCalls = append(f.verifyCalls, path+"|"+subject)
			if f.verifyErr != nil {
				return f.verifyErr
			}
			return nil
		},
	})
}

func newUIDesktopFixture(t *testing.T, mut func(*DesktopConfig), mutPlat func(*fakeUIDesktopPlatform)) *uidFixture {
	t.Helper()
	f := buildUIDesktopFixtureEnv(t, mut, mutPlat)
	svc, err := uidServiceForFixture(f, f.plat)
	if err != nil {
		t.Fatalf("new desktop service: %v", err)
	}
	f.svc = svc
	return f
}

func readUIDesktopAudit(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("audit line not json: %v", err)
		}
		out = append(out, rec)
	}
	return out
}

func uidHasAudit(recs []map[string]any, tool, decision, reason string) bool {
	for _, rec := range recs {
		if rec["tool"] == tool && rec["decision"] == decision {
			if reason == "" || rec["reason"] == reason {
				return true
			}
		}
	}
	return false
}

func uidDefaultAllowed(f *uidFixture, displays []DesktopRect) []bool {
	zw := []DesktopZWindow{
		{Handle: 0x9999, Allowed: false, Rect: DesktopRect{160, 70, 60, 40}},
		{Handle: 0x1234, Allowed: true, Rect: DesktopRect{20, 20, 120, 60}},
		{Handle: 0x7777, Allowed: true, Rect: DesktopRect{150, 20, 40, 30}},
		{Handle: 0x8888, Allowed: false, Rect: DesktopRect{10, 90, 40, 20}},
	}
	wm := desktopAllowedMask(240, 120, f.plat.origin, zw)
	dm := desktopDisplayMask(240, 120, f.plat.origin, displays)
	return desktopAndMask(wm, dm)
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
	width, height := f.plat.screen.Bounds().Dx(), f.plat.screen.Bounds().Dy()
	if rgba.Bounds().Dx() != width || rgba.Bounds().Dy() != height {
		t.Fatalf("unexpected screenshot size: %v", rgba.Bounds())
	}
	block := f.cfg.Screenshot.MaskStrength
	for by := 0; by < height; by += block {
		for bx := 0; bx < width; bx += block {
			first := [3]byte{}
			seen := false
			for y := by; y < by+block && y < height; y++ {
				for x := bx; x < bx+block && x < width; x++ {
					if allowed[y*width+x] {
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
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if !allowed[y*width+x] {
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

func TestUIDesktopWindowAndProcessListWhitelist(t *testing.T) {
	f := newUIDesktopFixture(t, nil, nil)
	wl, err := f.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if wl.Count != 3 || len(wl.Windows) != 3 {
		t.Fatalf("expected 3 whitelist windows, got %+v", wl)
	}
	raw, err := json.Marshal(wl)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), f.dir) {
		t.Fatalf("window list leaked full exe path: %s", string(raw))
	}
	for _, w := range wl.Windows {
		if w.PID == 400 || w.PID == 300 || strings.Contains(w.TitleSummary, "伪造") {
			t.Fatalf("non-whitelist window leaked: %+v", w)
		}
		if w.WindowID == f.cloakedWin {
			t.Fatalf("cloaked window must not be listed: %+v", w)
		}
		if !strings.HasPrefix(w.SnapshotDigest, "sha256:") || !strings.HasPrefix(w.ExePathDigest, "sha256:") {
			t.Fatalf("missing digest fields: %+v", w)
		}
		if len([]rune(w.TitleSummary)) > 48 || w.TitleDigest == "" {
			t.Fatalf("title summary not bounded: %+v", w)
		}
		if w.PID == 100 && (w.ExeName != "client.exe" || w.Display != 1) {
			t.Fatalf("unexpected root window summary: %+v", w)
		}
	}
	pl, err := f.svc.ProcessList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Count != 3 || len(pl.Processes) != 3 {
		t.Fatalf("expected 3 whitelist processes, got %+v", pl)
	}
	praw, err := json.Marshal(pl)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(praw), f.dir) {
		t.Fatalf("process list leaked full exe path: %s", string(praw))
	}
	roles := map[int]string{}
	for _, p := range pl.Processes {
		if p.PID == 300 || p.PID == 400 || p.OwnerID != "erp-client" {
			t.Fatalf("non-whitelist process leaked: %+v", p)
		}
		if !strings.HasPrefix(p.ExePathDigest, "sha256:") || p.ExeName == "" {
			t.Fatalf("process path summary missing: %+v", p)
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

func TestUIDesktopScreenshotMasksOutsideAndFailsClosed(t *testing.T) {
	f := newUIDesktopFixture(t, nil, nil)
	res, err := f.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.VisibleWindowIDs) != 2 || f.plat.listCalls < 2 {
		t.Fatalf("expected root and child visible with revalidation: ids=%+v calls=%d", res.VisibleWindowIDs, f.plat.listCalls)
	}
	for _, id := range res.VisibleWindowIDs {
		if id == f.otherWin || id == f.minWin || id == f.evilWin {
			t.Fatalf("non-whitelist window visible: %+v", res.VisibleWindowIDs)
		}
	}
	if res.MaskedRatio <= 0 || res.MaskedRatio >= 1 || len(res.MaskedRegions) == 0 {
		t.Fatalf("mask metadata wrong: %+v", res)
	}
	for _, id := range res.VisibleWindowIDs {
		if id == f.cloakedWin {
			t.Fatalf("cloaked window must not be visible: %+v", res.VisibleWindowIDs)
		}
	}
	shotAudit := readUIDesktopAudit(t, f.audit)
	sawFields := false
	for _, rec := range shotAudit {
		if rec["tool"] == "desktop.screenshot" && rec["outcome"] == "succeeded" {
			if rec["bytes"] == nil || rec["region"] == nil || rec["visible_window_ids"] == nil || rec["masked_regions"] == nil || rec["sha256"] == nil {
				t.Fatalf("screenshot audit missing required fields: %v", rec)
			}
			sawFields = true
		}
	}
	if !sawFields {
		t.Fatal("screenshot audit success record missing")
	}
	allowed := uidDefaultAllowed(f, []DesktopRect{{0, 0, 120, 120}, {120, 0, 120, 120}})
	rgba := verifyUIDesktopMosaic(t, f, res, allowed)
	changed := false
	for y := 0; y < 120 && !changed; y++ {
		for x := 0; x < 240; x++ {
			if allowed[y*240+x] {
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
		p.windows = []DesktopRawWindow{{Handle: 0x9999, PID: 400, Title: "其他应用窗口", Rect: DesktopRect{160, 70, 60, 40}, Visible: true}}
	})
	if _, err := noAllowed.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonWindowNotVisible {
		t.Fatalf("no allowed window must fail closed: %v", err)
	}
	secureFixture := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) { p.secure = true })
	if _, err := secureFixture.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonSecureDesktopActive {
		t.Fatalf("secure desktop screenshot must fail closed: %v", err)
	}
	if _, err := secureFixture.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonSecureDesktopActive {
		t.Fatalf("secure desktop window list must fail closed: %v", err)
	}
	if _, err := secureFixture.svc.ProcessList(nil); desktopReasonCode(err) != DesktopReasonSecureDesktopActive {
		t.Fatalf("secure desktop process list must fail closed: %v", err)
	}
}

func TestUIDesktopScreenshotTOCTOU(t *testing.T) {
	changing := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		p.listHook = func(call int, base []DesktopRawWindow) []DesktopRawWindow {
			out := append([]DesktopRawWindow(nil), base...)
			out[1].Rect.X = 20 + call
			return out
		}
	})
	_, err := changing.svc.Screenshot(nil)
	if desktopReasonCode(err) != DesktopReasonWindowChanged {
		t.Fatalf("changing window layout must fail closed: %v", err)
	}
	if changing.plat.listCalls < 4 || changing.plat.captureCalls != 2 {
		t.Fatalf("expected revalidation and retry: list=%d capture=%d", changing.plat.listCalls, changing.plat.captureCalls)
	}
	if entries, rerr := os.ReadDir(changing.cfg.Screenshot.OutputDir); rerr == nil && len(entries) != 0 {
		t.Fatalf("changed capture must not store files: %v", entries)
	}
	if !uidHasAudit(readUIDesktopAudit(t, changing.audit), "desktop.screenshot", "denied", DesktopReasonWindowChanged) {
		t.Fatal("window_changed denial missing from audit")
	}
	overlay := DesktopRawWindow{Handle: 0x4242, PID: 400, Title: "临时覆盖层", Rect: DesktopRect{20, 20, 120, 60}, ClientRect: DesktopRect{20, 20, 120, 60}, Visible: true}
	retry := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		p.listHook = func(call int, base []DesktopRawWindow) []DesktopRawWindow {
			if call == 1 {
				return base
			}
			out := []DesktopRawWindow{overlay}
			return append(out, base...)
		}
	})
	res, err := retry.svc.Screenshot(nil)
	if err != nil {
		t.Fatalf("stable retry screenshot failed: %v", err)
	}
	if retry.plat.listCalls < 4 || retry.plat.captureCalls != 2 {
		t.Fatalf("expected TOCTOU retry: list=%d capture=%d", retry.plat.listCalls, retry.plat.captureCalls)
	}
	zw := []DesktopZWindow{
		{Handle: 0x4242, Allowed: false, Rect: DesktopRect{20, 20, 120, 60}},
		{Handle: 0x9999, Allowed: false, Rect: DesktopRect{160, 70, 60, 40}},
		{Handle: 0x1234, Allowed: true, Rect: DesktopRect{20, 20, 120, 60}},
		{Handle: 0x7777, Allowed: true, Rect: DesktopRect{150, 20, 40, 30}},
		{Handle: 0x8888, Allowed: false, Rect: DesktopRect{10, 90, 40, 20}},
	}
	wm := desktopAllowedMask(240, 120, retry.plat.origin, zw)
	dm := desktopDisplayMask(240, 120, retry.plat.origin, []DesktopRect{{0, 0, 120, 120}, {120, 0, 120, 120}})
	allowed := desktopAndMask(wm, dm)
	rgba := verifyUIDesktopMosaic(t, retry, res, allowed)
	if allowed[30*240+30] {
		t.Fatal("overlay-covered pixel must not be allowed after retry")
	}
	for y := 20; y < 80; y++ {
		for x := 20; x < 140; x++ {
			so := retry.plat.screen.PixOffset(x, y)
			do := rgba.PixOffset(x, y)
			if rgba.Pix[do] == retry.plat.screen.Pix[so] && rgba.Pix[do+1] == retry.plat.screen.Pix[so+1] && rgba.Pix[do+2] == retry.plat.screen.Pix[so+2] {
				t.Fatalf("stale pixel leaked through overlay at %d,%d", x, y)
			}
		}
	}
}

func TestUIDesktopCrossDisplayRegionLockAndPrecheck(t *testing.T) {
	d1Only := newUIDesktopFixture(t, func(c *DesktopConfig) { c.RegionLock.AllowDisplays = []int{1} }, nil)
	wl, err := d1Only.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range wl.Windows {
		if w.PID == 200 {
			t.Fatalf("window on disallowed display must not be listed: %+v", w)
		}
	}
	if wl.Count != 2 {
		t.Fatalf("expected root and minimized on display 1, got %+v", wl)
	}
	res, err := d1Only.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.VisibleWindowIDs) != 1 || res.VisibleWindowIDs[0] != d1Only.rootWin {
		t.Fatalf("cross-display lock visible ids wrong: %+v", res.VisibleWindowIDs)
	}
	allowedD1 := uidDefaultAllowed(d1Only, []DesktopRect{{0, 0, 120, 120}})
	if allowedD1[30*240+130] {
		t.Fatal("pixel on display 2 must be masked")
	}
	verifyUIDesktopMosaic(t, d1Only, res, allowedD1)
	emptyDisplays := newUIDesktopFixture(t, func(c *DesktopConfig) { c.RegionLock.AllowDisplays = nil }, nil)
	emptyRes, err := emptyDisplays.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(emptyRes.VisibleWindowIDs) != 1 || emptyRes.VisibleWindowIDs[0] != emptyDisplays.rootWin {
		t.Fatalf("empty allow_displays must default to display 1: %+v", emptyRes.VisibleWindowIDs)
	}
	verifyUIDesktopMosaic(t, emptyDisplays, emptyRes, uidDefaultAllowed(emptyDisplays, []DesktopRect{{0, 0, 120, 120}}))
	allowD2 := newUIDesktopFixture(t, func(c *DesktopConfig) { c.RegionLock.AllowDisplays = []int{2} }, nil)
	wl2, err := allowD2.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if wl2.Count != 2 {
		t.Fatalf("expected root and child intersecting display 2, got %+v", wl2)
	}
	resD2, err := allowD2.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	allowedD2 := uidDefaultAllowed(allowD2, []DesktopRect{{120, 0, 120, 120}})
	if allowedD2[30*240+40] || !allowedD2[30*240+160] {
		t.Fatalf("display 2 mask wrong: d1=%v d2=%v", allowedD2[30*240+40], allowedD2[30*240+160])
	}
	verifyUIDesktopMosaic(t, allowD2, resD2, allowedD2)
	beforeCalls := d1Only.plat.captureCalls
	_, err = d1Only.svc.Screenshot(map[string]any{"window_id": d1Only.childWin})
	if desktopReasonCode(err) != DesktopReasonRegionViolation {
		t.Fatalf("out-of-region target must be rejected: %v", err)
	}
	if d1Only.plat.captureCalls != beforeCalls {
		t.Fatal("out-of-region target must be rejected before screen capture")
	}
	_, err = d1Only.svc.Screenshot(map[string]any{"display": 2})
	if desktopReasonCode(err) != DesktopReasonRegionViolation {
		t.Fatalf("disallowed display arg must be rejected: %v", err)
	}
	if d1Only.plat.captureCalls != beforeCalls {
		t.Fatal("disallowed display arg must be rejected before screen capture")
	}
	if !uidHasAudit(readUIDesktopAudit(t, d1Only.audit), "desktop.screenshot", "denied", DesktopReasonRegionViolation) {
		t.Fatal("region_violation denial missing from audit")
	}
	displayArg := newUIDesktopFixture(t, nil, nil)
	resDisplay, err := displayArg.svc.Screenshot(map[string]any{"display": 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(resDisplay.VisibleWindowIDs) != 2 {
		t.Fatalf("display arg screenshot visible ids wrong: %+v", resDisplay.VisibleWindowIDs)
	}
	verifyUIDesktopMosaic(t, displayArg, resDisplay, uidDefaultAllowed(displayArg, []DesktopRect{{120, 0, 120, 120}}))
	scaled := newUIDesktopFixture(t, func(c *DesktopConfig) { c.Screenshot.MaxPixels = 240 }, nil)
	scaleRes, err := scaled.svc.Screenshot(map[string]any{"scale": 2})
	if err != nil {
		t.Fatal(err)
	}
	if scaleRes.Width != 120 || scaleRes.Height != 60 {
		t.Fatalf("scale result wrong: %dx%d", scaleRes.Width, scaleRes.Height)
	}
	if _, err := scaled.svc.Screenshot(map[string]any{"scale": 5}); desktopReasonCode(err) != DesktopReasonInvalidParams {
		t.Fatalf("invalid scale must be rejected: %v", err)
	}
	if _, err := scaled.svc.Screenshot(map[string]any{"display": 17}); desktopReasonCode(err) != DesktopReasonInvalidParams {
		t.Fatalf("invalid display must be rejected: %v", err)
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

func TestUIDesktopSignatureSessionEstopAudit(t *testing.T) {
	f := newUIDesktopFixture(t, nil, nil)
	if len(f.verifyCalls) < 2 || !strings.Contains(strings.Join(f.verifyCalls, "\n"), "O=Test Publisher") {
		t.Fatalf("signature verification not performed: %+v", f.verifyCalls)
	}
	bad := f.cfg
	entry := f.cfg.AllowedProcesses[0]
	entry.Signature = nil
	bad.AllowedProcesses = []DesktopAllowedProcess{entry}
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("missing signature must be rejected")
	}
	entry = f.cfg.AllowedProcesses[0]
	entry.Signature = &DesktopSignature{Required: false, Type: "authenticode", Subject: "O=Test Publisher"}
	bad.AllowedProcesses = []DesktopAllowedProcess{entry}
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("signature.required=false must be rejected")
	}
	entry = f.cfg.AllowedProcesses[0]
	entry.Signature = &DesktopSignature{Required: true, Type: "md5", Subject: "O=Test Publisher"}
	bad.AllowedProcesses = []DesktopAllowedProcess{entry}
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("non-authenticode signature type must be rejected")
	}
	for _, subject := range []string{"", "Microsoft", "CN=", "CN=Only,CN=Two", "OU=Example", "O=Example,"} {
		entry = f.cfg.AllowedProcesses[0]
		entry.Signature = &DesktopSignature{Required: true, Type: "authenticode", Subject: subject}
		bad.AllowedProcesses = []DesktopAllowedProcess{entry}
		if _, err := bad.Normalize(); err == nil {
			t.Fatalf("invalid signature subject %q must be rejected", subject)
		}
	}
	for _, subject := range []string{"CN=Example Client", "O=Example ERP Co., Ltd.", "CN=Example Client,O=Example ERP Co., Ltd.", "O=Microsoft Corporation"} {
		entry = f.cfg.AllowedProcesses[0]
		entry.Signature = &DesktopSignature{Required: true, Type: "authenticode", Subject: subject}
		bad.AllowedProcesses = []DesktopAllowedProcess{entry}
		if _, err := bad.Normalize(); err != nil {
			t.Fatalf("valid signature subject %q rejected: %v", subject, err)
		}
	}
	entry = f.cfg.AllowedProcesses[0]
	entry.ChildExeAllowlist = []DesktopChildProcess{{ExePath: f.childExe, SHA256: entry.ChildExeAllowlist[0].SHA256}}
	bad.AllowedProcesses = []DesktopAllowedProcess{entry}
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("missing child signature must be rejected")
	}
	if _, err := NewDesktopService(f.cfg, DesktopOptions{
		Platform: f.plat, Audit: NewDesktopAuditLog(f.audit),
		VerifySignature: func(string, string) error { return errors.New("bad signature") },
	}); err == nil {
		t.Fatal("signature verification failure at startup must fail closed")
	}
	if !uidHasAudit(readUIDesktopAudit(t, f.audit), "desktop.init", "denied", DesktopReasonProcessNotAllowed) {
		t.Fatal("init signature failure missing from audit")
	}
	f.verifyErr = errors.New("signature revoked")
	if _, err := f.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("runtime signature failure must fail closed: %v", err)
	}
	f.verifyErr = nil
	tamper := newUIDesktopFixture(t, nil, nil)
	if err := os.WriteFile(tamper.exe, []byte("client-test-binary-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := tamper.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("tampered hash must fail closed: %v", err)
	}
	if _, err := tamper.svc.ProcessList(nil); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("tampered hash process list must fail closed: %v", err)
	}
	if _, err := tamper.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("tampered hash screenshot must fail closed: %v", err)
	}
	if !uidHasAudit(readUIDesktopAudit(t, tamper.audit), "desktop.window_list", "denied", DesktopReasonProcessNotAllowed) {
		t.Fatal("hash denial missing from audit")
	}
	sessionBad := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		d := p.details[100]
		d.SessionID = 999
		p.details[100] = d
	})
	swl, err := sessionBad.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range swl.Windows {
		if w.PID == 100 || w.PID == 200 {
			t.Fatalf("root session mismatch must reject window: %+v", w)
		}
	}
	startBad := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		d := p.details[100]
		d.StartTimeMs = 0
		p.details[100] = d
	})
	if _, err := startBad.svc.WindowList(nil); err != nil {
		t.Fatal(err)
	}
	startList, _ := startBad.svc.WindowList(nil)
	for _, w := range startList.Windows {
		if w.PID == 100 || w.PID == 200 {
			t.Fatalf("root start time zero must reject window: %+v", w)
		}
	}
	pinned := newUIDesktopFixture(t, nil, nil)
	if _, err := pinned.svc.WindowList(nil); err != nil {
		t.Fatal(err)
	}
	rd := pinned.plat.details[100]
	rd.StartTimeMs = 1700000009999
	pinned.plat.details[100] = rd
	pinnedList, err := pinned.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	seenNewInstance := false
	for _, w := range pinnedList.Windows {
		if w.PID == 100 && w.ProcessStartTimeMs == 1700000009999 {
			seenNewInstance = true
		}
	}
	if !seenNewInstance {
		t.Fatalf("restarted root instance with new start time must recover after reclaim: %+v", pinnedList)
	}
	detailBad := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		delete(p.details, 100)
	})
	detailList, err := detailBad.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range detailList.Windows {
		if w.PID == 100 || w.PID == 200 {
			t.Fatalf("missing process detail must reject window: %+v", w)
		}
	}
	sessionErr := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) { p.currentSessionErr = errors.New("no session") })
	if _, err := sessionErr.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonDesktopUnavailable {
		t.Fatalf("session query failure must fail closed: %v", err)
	}
	deny := newUIDesktopFixture(t, nil, nil)
	if err := os.WriteFile(deny.latch, []byte("engage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := deny.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonLocalEstop {
		t.Fatalf("estop must deny window list: %v", err)
	}
	if _, err := deny.svc.ProcessList(nil); desktopReasonCode(err) != DesktopReasonLocalEstop {
		t.Fatalf("estop must deny process list: %v", err)
	}
	if _, err := deny.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonLocalEstop {
		t.Fatalf("estop must deny screenshot: %v", err)
	}
	recs := readUIDesktopAudit(t, deny.audit)
	if !uidHasAudit(recs, "desktop.window_list", "denied", DesktopReasonLocalEstop) ||
		!uidHasAudit(recs, "desktop.process_list", "denied", DesktopReasonLocalEstop) ||
		!uidHasAudit(recs, "desktop.screenshot", "denied", DesktopReasonLocalEstop) {
		t.Fatalf("estop denials missing from audit: %+v", recs)
	}
	if err := os.Remove(deny.latch); err != nil {
		t.Fatal(err)
	}
	if _, err := deny.svc.WindowList(nil); err != nil {
		t.Fatalf("window list after estop release failed: %v", err)
	}
	if _, err := deny.svc.WindowList(map[string]any{"bogus": 1}); desktopReasonCode(err) != DesktopReasonInvalidParams {
		t.Fatalf("invalid params must be rejected: %v", err)
	}
	if !uidHasAudit(readUIDesktopAudit(t, deny.audit), "desktop.window_list", "denied", DesktopReasonInvalidParams) {
		t.Fatal("invalid_params denial missing from audit")
	}
	secureDeny := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) { p.secure = true })
	if _, err := secureDeny.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonSecureDesktopActive {
		t.Fatalf("secure desktop must deny enumeration: %v", err)
	}
	if !uidHasAudit(readUIDesktopAudit(t, secureDeny.audit), "desktop.window_list", "denied", DesktopReasonSecureDesktopActive) {
		t.Fatal("secure_desktop denial missing from audit")
	}
	auditFail := newUIDesktopFixture(t, nil, nil)
	if err := os.MkdirAll(auditFail.audit, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := auditFail.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonLocalAuditFailed {
		t.Fatalf("audit write failure must fail closed: %v", err)
	}
	unsupported := newUIDesktopFixture(t, nil, nil)
	unsupSvc, err := NewDesktopService(unsupported.cfg, DesktopOptions{
		Platform: desktopUnsupportedPlatform{}, Audit: NewDesktopAuditLog(filepath.Join(unsupported.dir, "unsup-audit.jsonl")),
		Now: func() time.Time { return time.UnixMilli(1700000100000) },
		VerifySignature: func(string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unsupSvc.WindowList(nil); desktopReasonCode(err) != DesktopReasonDesktopUnavailable {
		t.Fatalf("unsupported platform window list must be desktop_unavailable: %v", err)
	}
	if _, err := unsupSvc.ProcessList(nil); desktopReasonCode(err) != DesktopReasonDesktopUnavailable {
		t.Fatalf("unsupported platform process list must be desktop_unavailable: %v", err)
	}
	if _, err := unsupSvc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonDesktopUnavailable {
		t.Fatalf("unsupported platform screenshot must be desktop_unavailable: %v", err)
	}
	SetDesktopConfig(filepath.Join(unsupported.dir, "secret-local-path", "touchpoint.json"))
	b := &Backend{}
	_, gerr := b.CallDesktopWindowList(nil)
	if desktopReasonCode(gerr) != DesktopReasonDesktopUnavailable || strings.Contains(gerr.Error(), "secret-local-path") {
		t.Fatalf("glue init failure must be normalized without path: %v", gerr)
	}
	SetDesktopConfig("deploy/touchpoint.json")
	if !uidHasAudit(readUIDesktopAudit(t, deny.audit), "desktop.window_list", "allowed", "") {
		t.Fatal("successful call missing allowed audit record")
	}
	if !uidHasAudit(readUIDesktopAudit(t, deny.audit), "desktop.window_list", "denied", DesktopReasonInvalidParams) {
		t.Fatal("denied audit missing after success")
	}
}

func TestUIDesktopRateLimitAndTempTTL(t *testing.T) {
	limited := newUIDesktopFixture(t, func(c *DesktopConfig) { c.LocalRateLimit.PerMinute = 2 }, nil)
	if _, err := limited.svc.WindowList(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := limited.svc.WindowList(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := limited.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonLocalRateLimited {
		t.Fatalf("third call must be rate limited: %v", err)
	}
	if !uidHasAudit(readUIDesktopAudit(t, limited.audit), "desktop.window_list", "denied", DesktopReasonLocalRateLimited) {
		t.Fatal("rate limit denial missing from audit")
	}
	ttl := newUIDesktopFixture(t, func(c *DesktopConfig) { c.Screenshot.TempTTLMs = 20 }, nil)
	res, err := ttl.svc.Screenshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(res.ImageRef); err != nil {
		t.Fatalf("screenshot file should exist before TTL: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(res.ImageRef); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("screenshot temp file was not removed after TTL without another call")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUIDesktopReadOnlyRateLimitAdmissionOrder(t *testing.T) {
	f := newUIDesktopFixture(t, func(c *DesktopConfig) { c.LocalRateLimit.PerMinute = 1 }, nil)
	if _, err := f.svc.WindowList(map[string]any{"bogus": 1}); desktopReasonCode(err) != DesktopReasonInvalidParams {
		t.Fatalf("read-only invalid params expected: %v", err)
	}
	if _, err := f.svc.WindowList(nil); err != nil {
		t.Fatalf("read-only invalid params must not consume rate budget: %v", err)
	}
	if _, err := f.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonLocalRateLimited {
		t.Fatalf("read-only call after parsed attempts must be rate limited: %v", err)
	}
}

func TestUIDesktopTargetSecurityAndCloakedAndInitAudit(t *testing.T) {
	userBad := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		d := p.details[100]
		d.UserSID = "S-1-5-21-9999-1"
		p.details[100] = d
	})
	uwl, err := userBad.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range uwl.Windows {
		if w.PID == 100 || w.PID == 200 {
			t.Fatalf("root user mismatch must reject window: %+v", w)
		}
	}
	if _, err := userBad.svc.Screenshot(map[string]any{"window_id": userBad.rootWin}); desktopReasonCode(err) != DesktopReasonTargetUserMismatch {
		t.Fatalf("root user mismatch reason wrong: %v", err)
	}
	elevated := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		d := p.details[100]
		d.Elevated = true
		p.details[100] = d
	})
	if _, err := elevated.svc.Screenshot(map[string]any{"window_id": elevated.rootWin}); desktopReasonCode(err) != DesktopReasonTargetElevated {
		t.Fatalf("elevated target reason wrong: %v", err)
	}
	highIntegrity := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		d := p.details[100]
		d.IntegrityLevel = "high"
		p.details[100] = d
	})
	if _, err := highIntegrity.svc.Screenshot(map[string]any{"window_id": highIntegrity.rootWin}); desktopReasonCode(err) != DesktopReasonTargetElevated {
		t.Fatalf("high integrity target reason wrong: %v", err)
	}
	lowIntegrity := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		d := p.details[100]
		d.IntegrityLevel = "low"
		p.details[100] = d
	})
	if _, err := lowIntegrity.svc.Screenshot(map[string]any{"window_id": lowIntegrity.rootWin}); desktopReasonCode(err) != DesktopReasonTargetIntegrity {
		t.Fatalf("low integrity target reason wrong: %v", err)
	}
	childBad := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		d := p.details[200]
		d.UserSID = "S-1-5-21-9999-1"
		p.details[200] = d
	})
	cwl, err := childBad.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range cwl.Windows {
		if w.PID == 200 {
			t.Fatalf("child user mismatch must reject window: %+v", w)
		}
	}
	if _, err := childBad.svc.Screenshot(map[string]any{"window_id": childBad.childWin}); desktopReasonCode(err) != DesktopReasonTargetUserMismatch {
		t.Fatalf("child user mismatch reason wrong: %v", err)
	}
	secErr := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) { p.currentSecurityErr = errors.New("no token") })
	if _, err := secErr.svc.WindowList(nil); desktopReasonCode(err) != DesktopReasonDesktopUnavailable {
		t.Fatalf("security query failure must fail closed: %v", err)
	}
	if _, err := secErr.svc.Screenshot(nil); desktopReasonCode(err) != DesktopReasonDesktopUnavailable {
		t.Fatalf("security query failure screenshot must fail closed: %v", err)
	}
	cfgFail := newUIDesktopFixture(t, nil, nil)
	badCfg := cfgFail.cfg
	entry := cfgFail.cfg.AllowedProcesses[0]
	entry.Signature = nil
	badCfg.AllowedProcesses = []DesktopAllowedProcess{entry}
	if _, err := NewDesktopService(badCfg, DesktopOptions{Platform: cfgFail.plat}); desktopReasonCode(err) != DesktopReasonDesktopUnavailable {
		t.Fatalf("config init failure must fail closed: %v", err)
	}
	if !uidHasAudit(readUIDesktopAudit(t, cfgFail.audit), "desktop.init", "denied", DesktopReasonDesktopUnavailable) {
		t.Fatal("config init failure missing from audit")
	}
	auditInitFail := newUIDesktopFixture(t, nil, nil)
	if err := os.MkdirAll(auditInitFail.audit, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewDesktopService(badCfg, DesktopOptions{Platform: auditInitFail.plat, Audit: NewDesktopAuditLog(auditInitFail.audit)}); desktopReasonCode(err) != DesktopReasonLocalAuditFailed {
		t.Fatalf("init audit write failure must fail closed: %v", err)
	}
	glueFixture := newUIDesktopFixture(t, nil, nil)
	glueAudit := filepath.Join(glueFixture.dir, "glue-init-audit.jsonl")
	glueCfg := filepath.Join(glueFixture.dir, "bad-touchpoint.json")
	rawCfg, err := json.Marshal(map[string]any{"desktop": map[string]any{"enabled": true, "audit_file": glueAudit}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(glueCfg, rawCfg, 0o644); err != nil {
		t.Fatal(err)
	}
	SetDesktopConfig(glueCfg)
	b := &Backend{}
	if _, err := b.CallDesktopWindowList(nil); desktopReasonCode(err) != DesktopReasonDesktopUnavailable {
		t.Fatalf("glue config failure must be normalized: %v", err)
	}
	if !uidHasAudit(readUIDesktopAudit(t, glueAudit), "desktop.init", "denied", DesktopReasonDesktopUnavailable) {
		t.Fatal("glue config init failure missing from audit")
	}
	sigAudit := filepath.Join(glueFixture.dir, "glue-signature-audit.jsonl")
	sigCfg := glueFixture.cfg
	sigCfg.AuditFile = sigAudit
	sigCfgPath := filepath.Join(glueFixture.dir, "signature-touchpoint.json")
	sigRaw, err := json.Marshal(map[string]any{"desktop": sigCfg})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigCfgPath, sigRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	SetDesktopConfig(sigCfgPath)
	if _, err := b.CallDesktopWindowList(nil); err == nil {
		t.Fatal("glue signature failure must fail closed")
	}
	if !uidHasAudit(readUIDesktopAudit(t, sigAudit), "desktop.init", "denied", DesktopReasonProcessNotAllowed) {
		t.Fatal("glue signature init failure missing from audit")
	}
	SetDesktopConfig("deploy/touchpoint.json")
	cloakedList, err := glueFixture.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range cloakedList.Windows {
		if w.WindowID == glueFixture.cloakedWin {
			t.Fatalf("cloaked window leaked: %+v", w)
		}
	}
}

func TestUIDesktopScreenshotRevalidatesDisplaysAndProcesses(t *testing.T) {
	wide := []DesktopRect{{0, 0, 120, 120}, {120, 0, 120, 120}}
	narrow := []DesktopRect{{0, 0, 120, 120}, {120, 0, 60, 120}}
	disp := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		p.displaysHook = func(call int) []DesktopRect {
			if call == 1 {
				return wide
			}
			return narrow
		}
	})
	res, err := disp.svc.Screenshot(nil)
	if err != nil {
		t.Fatalf("display change retry screenshot failed: %v", err)
	}
	if disp.plat.displaysCalls < 4 || disp.plat.listCalls < 4 || disp.plat.captureCalls != 2 {
		t.Fatalf("display layout must be re-resolved: displays=%d list=%d capture=%d", disp.plat.displaysCalls, disp.plat.listCalls, disp.plat.captureCalls)
	}
	allowed := uidDefaultAllowed(disp, narrow)
	if allowed[30*240+185] {
		t.Fatal("pixel outside narrowed display must be masked")
	}
	verifyUIDesktopMosaic(t, disp, res, allowed)
	proc := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		base := append([]DesktopProcessBasic(nil), p.procs...)
		changed := append(append([]DesktopProcessBasic(nil), base...), DesktopProcessBasic{PID: 500, ParentPID: 0, Name: "late.exe"})
		p.processesHook = func(call int) []DesktopProcessBasic {
			if call == 1 {
				return base
			}
			return changed
		}
	})
	pres, err := proc.svc.Screenshot(nil)
	if err != nil {
		t.Fatalf("process change retry screenshot failed: %v", err)
	}
	if proc.plat.processesCalls < 4 || proc.plat.listCalls < 4 || proc.plat.captureCalls != 2 {
		t.Fatalf("process snapshot must be re-resolved: processes=%d list=%d capture=%d", proc.plat.processesCalls, proc.plat.listCalls, proc.plat.captureCalls)
	}
	verifyUIDesktopMosaic(t, proc, pres, uidDefaultAllowed(proc, wide))
}

func TestUIDesktopInstanceLimitPruneLegacyAndRecovery(t *testing.T) {
	legacy := newUIDesktopFixture(t, func(c *DesktopConfig) { c.AllowedProcesses[0].MaxInstances = 0 }, nil)
	lwl, err := legacy.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if lwl.Count != 3 || len(lwl.Windows) != 3 {
		t.Fatalf("legacy config without max_instances must keep baseline multi-instance behavior: %+v", lwl)
	}
	lpl, err := legacy.svc.ProcessList(nil)
	if err != nil || lpl.Count != 3 {
		t.Fatalf("legacy config process list wrong: %+v %v", lpl, err)
	}
	tight := newUIDesktopFixture(t, func(c *DesktopConfig) { c.AllowedProcesses[0].MaxInstances = 1 }, nil)
	twl, err := tight.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if twl.Count != 2 || len(twl.Windows) != 2 {
		t.Fatalf("max_instances=1 must allow a single live root instance chain: %+v", twl)
	}
	for _, w := range twl.Windows {
		if w.PID == 101 {
			t.Fatalf("second concurrently live root instance must be denied: %+v", w)
		}
	}
	tpl, err := tight.svc.ProcessList(nil)
	if err != nil || tpl.Count != 2 {
		t.Fatalf("max_instances=1 process list wrong: %+v %v", tpl, err)
	}
	baseDetail := tight.plat.details[100]
	replace := func(pid int, handle uint64, title string, start int64) {
		tight.plat.windows = []DesktopRawWindow{{Handle: handle, PID: pid, Title: title, Rect: DesktopRect{20, 20, 120, 60}, ClientRect: DesktopRect{20, 40, 120, 40}, Visible: true}}
		tight.plat.procs = []DesktopProcessBasic{{PID: pid, ParentPID: 0, Name: "client.exe"}}
		d := baseDetail
		d.StartTimeMs = start
		tight.plat.details = map[int]DesktopProcessDetail{pid: d}
	}
	replace(500, 0x2222, "重启后窗口", 1700000200000)
	rwl, err := tight.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if rwl.Count != 1 || len(rwl.Windows) != 1 || rwl.Windows[0].PID != 500 {
		t.Fatalf("restarted target must recover and release old instance slot: %+v", rwl)
	}
	if len(tight.svc.rootPinned["erp-client"]) != 1 {
		t.Fatalf("stale pinned instance must be reclaimed: %+v", tight.svc.rootPinned)
	}
	replace(600, 0x3333, "新实例窗口", 1700000300000)
	nwl, err := tight.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if nwl.Count != 1 || len(nwl.Windows) != 1 || nwl.Windows[0].PID != 600 {
		t.Fatalf("exited instance slot must be released for new root: %+v", nwl)
	}
	if len(tight.svc.rootPinned["erp-client"]) != 1 {
		t.Fatalf("pinned instance map must not grow across restarts: %+v", tight.svc.rootPinned)
	}
	d600 := tight.plat.details[600]
	d600.StartTimeMs = 1700000399999
	tight.plat.details[600] = d600
	uwl, err := tight.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, w := range uwl.Windows {
		if w.PID == 600 && w.ProcessStartTimeMs == 1700000399999 {
			seen = true
		}
	}
	if !seen || len(tight.svc.rootPinned["erp-client"]) != 1 {
		t.Fatalf("PID reuse with new start time must reclaim and repin: %+v %+v", uwl, tight.svc.rootPinned)
	}
	invalid := tight.cfg
	entry := invalid.AllowedProcesses[0]
	entry.MaxInstances = 17
	invalid.AllowedProcesses = []DesktopAllowedProcess{entry}
	if _, err := invalid.Normalize(); err == nil {
		t.Fatal("max_instances above limit must be rejected")
	}
	negative := tight.cfg
	entry = negative.AllowedProcesses[0]
	entry.MaxInstances = -1
	negative.AllowedProcesses = []DesktopAllowedProcess{entry}
	if _, err := negative.Normalize(); err == nil {
		t.Fatal("negative max_instances must be rejected")
	}
}

func TestUIDesktopMaskedRegionsTruncationMarker(t *testing.T) {
	overlays := make([]DesktopRawWindow, 0, 30)
	for i := 0; i < 30; i++ {
		x := 200 + (i%5)*8
		y := 100 + (i/5)*4
		overlays = append(overlays, DesktopRawWindow{
			Handle: uint64(0x9000 + i), PID: 400, Title: "masked", Rect: DesktopRect{x, y, 6, 3}, ClientRect: DesktopRect{x, y, 6, 3}, Visible: true,
		})
	}
	f := newUIDesktopFixture(t, nil, func(p *fakeUIDesktopPlatform) {
		base := []DesktopRawWindow{
			{Handle: 0x1234, PID: 100, Title: "root", Rect: DesktopRect{20, 20, 120, 60}, ClientRect: DesktopRect{20, 40, 120, 40}, Visible: true},
		}
		p.windows = append(base, overlays...)
		p.displays = []DesktopRect{{0, 0, 120, 120}, {120, 0, 120, 120}}
	})
	res, err := f.svc.Screenshot(map[string]any{"display": 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.MaskedRegions) != DesktopMaxMaskedRegions || !res.MaskedRegionsTruncated {
		t.Fatalf("masked region truncation marker missing: len=%d truncated=%v omitted=%d", len(res.MaskedRegions), res.MaskedRegionsTruncated, res.MaskedRegionsOmitted)
	}
	if res.MaskedRegionsOmitted <= 0 {
		t.Fatalf("masked regions omitted count must be positive: %+v", res)
	}
	found := false
	for _, rec := range readUIDesktopAudit(t, f.audit) {
		if rec["tool"] == "desktop.screenshot" && rec["decision"] == "allowed" {
			if rec["masked_regions_truncated"] != true || rec["masked_regions_omitted"] == nil {
				t.Fatalf("audit truncation marker missing: %v", rec)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("screenshot success audit record missing")
	}
}
`
