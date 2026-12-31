package scaffold

const uiDesktopInputTestGo = `package anchor

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f *fakeUIDesktopPlatform) FocusWindow(uint64) error { return errors.New("input platform not configured") }
func (f *fakeUIDesktopPlatform) MouseClick(int, int, string, int) error {
	return errors.New("input platform not configured")
}
func (f *fakeUIDesktopPlatform) MouseDrag(int, int, int, int, string, int) error {
	return errors.New("input platform not configured")
}
func (f *fakeUIDesktopPlatform) MouseScroll(int, int, int, int) error {
	return errors.New("input platform not configured")
}
func (f *fakeUIDesktopPlatform) KeyPress([]string) error { return errors.New("input platform not configured") }
func (f *fakeUIDesktopPlatform) TypeText(string) error   { return errors.New("input platform not configured") }

type fakeUIInputPlatform struct {
	*fakeUIDesktopPlatform
	focusCalls  []uint64
	clickCalls  []string
	dragCalls   []string
	scrollCalls []string
	keyCalls    [][]string
	typeCalls   []string
	focusHook   func(handle uint64) error
	clickHook   func(x, y int, button string, count int) error
	dragHook    func(x1, y1, x2, y2 int, button string, durationMs int) error
	scrollHook  func(x, y int, deltaX, deltaY int) error
	keyHook     func(keys []string) error
	typeHook    func(text string) error
}

func desktopTestItoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	buf := make([]byte, 0, 12)
	for v > 0 {
		buf = append([]byte{byte('0' + v%10)}, buf...)
		v /= 10
	}
	if neg {
		return "-" + string(buf)
	}
	return string(buf)
}

func (p *fakeUIInputPlatform) FocusWindow(handle uint64) error {
	p.focusCalls = append(p.focusCalls, handle)
	if p.focusHook != nil {
		if err := p.focusHook(handle); err != nil {
			return err
		}
	}
	p.fg = handle
	return nil
}

func (p *fakeUIInputPlatform) MouseClick(x, y int, button string, count int) error {
	p.clickCalls = append(p.clickCalls, button+":"+string(rune('0'+count))+":"+desktopTestItoa(x)+","+desktopTestItoa(y))
	if p.clickHook != nil {
		return p.clickHook(x, y, button, count)
	}
	return nil
}

func (p *fakeUIInputPlatform) MouseDrag(x1, y1, x2, y2 int, button string, durationMs int) error {
	p.dragCalls = append(p.dragCalls, button+":"+desktopTestItoa(x1)+","+desktopTestItoa(y1)+"->"+desktopTestItoa(x2)+","+desktopTestItoa(y2)+":"+desktopTestItoa(durationMs))
	if p.dragHook != nil {
		return p.dragHook(x1, y1, x2, y2, button, durationMs)
	}
	return nil
}

func (p *fakeUIInputPlatform) MouseScroll(x, y int, deltaX, deltaY int) error {
	p.scrollCalls = append(p.scrollCalls, desktopTestItoa(x)+","+desktopTestItoa(y)+":"+desktopTestItoa(deltaX)+","+desktopTestItoa(deltaY))
	if p.scrollHook != nil {
		return p.scrollHook(x, y, deltaX, deltaY)
	}
	return nil
}

func (p *fakeUIInputPlatform) KeyPress(keys []string) error {
	p.keyCalls = append(p.keyCalls, append([]string(nil), keys...))
	if p.keyHook != nil {
		return p.keyHook(keys)
	}
	return nil
}

func (p *fakeUIInputPlatform) TypeText(text string) error {
	p.typeCalls = append(p.typeCalls, text)
	if p.typeHook != nil {
		return p.typeHook(text)
	}
	return nil
}

type uiInputFixture struct {
	*uidFixture
	in   *fakeUIInputPlatform
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

func newUIInputFixture(t *testing.T, mut func(*DesktopConfig), mutPlat func(*fakeUIInputPlatform)) *uiInputFixture {
	t.Helper()
	seed := sha256.Sum256([]byte("agentos-desktop-session-test-key"))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)
	f := buildUIDesktopFixtureEnv(t, func(c *DesktopConfig) {
		c.Input = DesktopInputConfig{Enabled: true}
		c.SessionApproval = DesktopSessionApprovalConfig{
			Enabled: true, CorePublicKey: base64.StdEncoding.EncodeToString(pub),
			MaxSteps: 8, TTLMs: 300000, MaxChars: 4000, AllowedTools: desktopInputToolNames,
			StateFile: filepath.Join(filepath.Dir(c.AuditFile), "session-state.json"),
		}
		if mut != nil {
			mut(c)
		}
	}, nil)
	in := &fakeUIInputPlatform{fakeUIDesktopPlatform: f.plat}
	if mutPlat != nil {
		mutPlat(in)
	}
	svc, err := uidServiceForFixture(f, in)
	if err != nil {
		t.Fatalf("new desktop service: %v", err)
	}
	f.svc = svc
	return &uiInputFixture{uidFixture: f, in: in, priv: priv, pub: pub}
}

func uidGrantMeta(f *uiInputFixture, mut func(*DesktopSessionGrant)) AuditMeta {
	g := DesktopSessionGrant{
		SessionID: "dses-test-0001", AnchorID: AnchorID, ApprovalID: "apr-test-0001", Nonce: "ns-test-0001",
		AllowedTools: append([]string(nil), desktopInputToolNames...),
		MaxSteps:     8, MaxChars: 4000,
		IssuedAtMs:  f.nowMs - 1000, ExpiresAtMs: f.nowMs + 60000,
		PolicyVersion: DesktopSessionPolicyVersion,
	}
	if mut != nil {
		mut(&g)
	}
	payload, err := DesktopSessionGrantPayload(g)
	if err != nil {
		panic(err)
	}
	g.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, payload))
	raw, err := json.Marshal(g)
	if err != nil {
		panic(err)
	}
	return AuditMeta{ApprovalRef: g.ApprovalID, SessionRef: g.SessionID, SessionGrant: base64.StdEncoding.EncodeToString(raw)}
}

func uidRootClickArgs(extra map[string]any) map[string]any {
	args := map[string]any{"window_id": "win-0000000000001234", "x": 10, "y": 5}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

func uidWindowScopeFor(t *testing.T, f *uiInputFixture, windowID string) DesktopWindowScope {
	t.Helper()
	wl, err := f.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range wl.Windows {
		if w.WindowID == windowID {
			return DesktopWindowScope{WindowID: w.WindowID, PID: w.PID, ProcessStartTimeMs: w.ProcessStartTimeMs, SnapshotDigest: w.SnapshotDigest}
		}
	}
	t.Fatalf("window scope target not found: %s", windowID)
	return DesktopWindowScope{}
}

func uidFindWindowIndex(f *uiInputFixture, handle uint64) int {
	for i := range f.plat.windows {
		if f.plat.windows[i].Handle == handle {
			return i
		}
	}
	return -1
}

func TestUIDesktopSessionGrantMetaParsing(t *testing.T) {
	meta := auditMetaFromRPC(map[string]any{"agentos": map[string]any{
		"command_ref": "cmd-1", "approval_ref": "apr-1", "session_ref": "dses-1", "session_grant": "QUJD+/==",
	}})
	if meta.SessionGrant != "QUJD+/==" || meta.ApprovalRef != "apr-1" || meta.SessionRef != "dses-1" {
		t.Fatalf("session_grant meta parsing wrong: %+v", meta)
	}
	bad := auditMetaFromRPC(map[string]any{"agentos": map[string]any{"session_grant": "bad token"}})
	if bad.SessionGrant != "" {
		t.Fatalf("invalid session_grant must be dropped: %+v", bad)
	}
}

func TestUIDesktopDeployConfigLoads(t *testing.T) {
	cfg, err := DesktopLoadConfig(filepath.Join("..", "..", "deploy", "touchpoint.json"))
	if err != nil {
		t.Fatalf("deploy desktop config must normalize: %v", err)
	}
	if err := DesktopCheckLeastPrivilege(false); err != nil {
		t.Fatal(err)
	}
	if cfg.Input.Enabled {
		if !cfg.SessionApproval.Enabled || cfg.SessionApproval.StateFile == "" || len(cfg.SessionApproval.AllowedTools) == 0 {
			t.Fatalf("enabled input config incomplete: %+v", cfg.SessionApproval)
		}
		if _, err := desktopParseCorePublicKey(cfg.SessionApproval.CorePublicKey); err != nil {
			t.Fatalf("placeholder core public key must be well-formed base64 ed25519 key: %v", err)
		}
		if _, err := desktopNormalizeToolList(cfg.LocalConfirm.Tools, desktopInputToolNames); err != nil {
			t.Fatalf("local confirm tools invalid: %v", err)
		}
	}
	bad := cfg
	bad.Input = DesktopInputConfig{Enabled: true}
	bad.SessionApproval = DesktopSessionApprovalConfig{Enabled: false}
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("input without session_approval must be rejected")
	}
	bad = cfg
	bad.Input = DesktopInputConfig{Enabled: true}
	bad.SessionApproval = DesktopSessionApprovalConfig{Enabled: true, CorePublicKey: "bad", MaxSteps: 8, TTLMs: 300000, MaxChars: 4000, StateFile: "state.json"}
	if _, err := bad.Normalize(); err == nil {
		t.Fatal("invalid core public key must be rejected")
	}
}

func TestUIDesktopInputDefaultsDisabledAndApprovalRequired(t *testing.T) {
	disabled := newUIInputFixture(t, func(c *DesktopConfig) {
		c.Input = DesktopInputConfig{Enabled: false}
	}, nil)
	meta := uidGrantMeta(disabled, nil)
	if _, err := disabled.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonInputDisabled {
		t.Fatalf("disabled input must fail closed: %v", err)
	}
	if len(disabled.in.clickCalls) != 0 {
		t.Fatalf("disabled input must not inject: %+v", disabled.in.clickCalls)
	}
	f := newUIInputFixture(t, nil, nil)
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), AuditMeta{}); desktopReasonCode(err) != DesktopReasonApprovalRequired {
		t.Fatalf("missing approval must be rejected: %v", err)
	}
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), AuditMeta{ApprovalRef: "apr-test-0001"}); desktopReasonCode(err) != DesktopReasonApprovalRequired {
		t.Fatalf("missing session grant must be rejected: %v", err)
	}
	meta = uidGrantMeta(f, nil)
	meta.ApprovalRef = ""
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonApprovalRequired {
		t.Fatalf("missing approval_ref must be rejected: %v", err)
	}
	if len(f.in.clickCalls) != 0 {
		t.Fatalf("approval failures must not inject: %+v", f.in.clickCalls)
	}
	if !uidHasAudit(readUIDesktopAudit(t, f.audit), "desktop.mouse_click", "denied", DesktopReasonApprovalRequired) {
		t.Fatal("approval_required denial missing from audit")
	}
}

func TestUIDesktopInputAllSixToolsPositive(t *testing.T) {
	f := newUIInputFixture(t, nil, nil)
	meta := uidGrantMeta(f, nil)
	focus, err := f.svc.WindowFocus(map[string]any{"window_id": f.rootWin}, meta)
	if err != nil || focus.Action != "focus" || f.plat.fg != 0x1234 {
		t.Fatalf("focus failed: %+v %v fg=%x", focus, err, f.plat.fg)
	}
	click, err := f.svc.MouseClick(uidRootClickArgs(nil), meta)
	if err != nil {
		t.Fatal(err)
	}
	if click.ScreenX != 30 || click.ScreenY != 45 || click.StepsUsed != 2 || click.StepsMax != 8 {
		t.Fatalf("click result wrong: %+v", click)
	}
	if len(f.in.clickCalls) != 1 || f.in.clickCalls[0] != "left:1:30,45" {
		t.Fatalf("click injection wrong: %+v", f.in.clickCalls)
	}
	drag, err := f.svc.MouseDrag(map[string]any{"window_id": f.rootWin, "x1": 1, "y1": 2, "x2": 11, "y2": 12, "duration_ms": 100}, meta)
	if err != nil {
		t.Fatal(err)
	}
	if drag.ScreenX != 21 || drag.ScreenY != 42 || drag.EndScreenX != 31 || drag.EndScreenY != 52 || drag.DurationMs != 100 {
		t.Fatalf("drag result wrong: %+v", drag)
	}
	if len(f.in.dragCalls) != 1 {
		t.Fatalf("drag injection wrong: %+v", f.in.dragCalls)
	}
	if _, err := f.svc.MouseScroll(map[string]any{"window_id": f.rootWin, "x": 5, "y": 6, "delta_x": -1, "delta_y": 2}, meta); err != nil {
		t.Fatal(err)
	}
	if len(f.in.scrollCalls) != 1 {
		t.Fatalf("scroll injection wrong: %+v", f.in.scrollCalls)
	}
	key, err := f.svc.KeyPress(map[string]any{"window_id": f.rootWin, "keys": []string{"CTRL", "c"}}, meta)
	if err != nil {
		t.Fatal(err)
	}
	if len(key.Keys) != 2 || key.Keys[0] != "ctrl" || key.Keys[1] != "c" || len(f.in.keyCalls) != 1 {
		t.Fatalf("key press wrong: %+v %+v", key, f.in.keyCalls)
	}
	txt, err := f.svc.TypeText(map[string]any{"window_id": f.rootWin, "text": "hello订单"}, meta)
	if err != nil {
		t.Fatal(err)
	}
	if txt.TextLen != 7 || !strings.HasPrefix(txt.TextSHA256, "sha256:") || txt.CharsUsed != 7 || len(f.in.typeCalls) != 1 {
		t.Fatalf("type text wrong: %+v", txt)
	}
	if f.in.typeCalls[0] != "hello订单" {
		t.Fatalf("typed text mismatch: %+v", f.in.typeCalls)
	}
	auditRaw, err := os.ReadFile(f.audit)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(auditRaw), "hello订单") {
		t.Fatal("audit must not contain raw typed text")
	}
	if !strings.Contains(string(auditRaw), "text_sha256") || !strings.Contains(string(auditRaw), "steps_used") {
		t.Fatalf("input audit fields missing: %s", string(auditRaw))
	}
	recs := readUIDesktopAudit(t, f.audit)
	foundInput := false
	for _, rec := range recs {
		if rec["tool"] == "desktop.type_text" && rec["decision"] == "allowed" {
			if rec["text_len"] != float64(7) || rec["window_id"] != f.rootWin || rec["session_ref"] != "dses-test-0001" || rec["approval_ref"] != "apr-test-0001" {
				t.Fatalf("type_text audit record wrong: %v", rec)
			}
			foundInput = true
		}
	}
	if !foundInput {
		t.Fatal("type_text allowed audit record missing")
	}
}

func TestUIDesktopInputWhitelistWindowScopeAndHandleReuse(t *testing.T) {
	f := newUIInputFixture(t, nil, nil)
	meta := uidGrantMeta(f, nil)
	cases := []struct {
		name string
		win  string
	}{
		{"other_process", f.otherWin},
		{"forged_child", f.evilWin},
		{"minimized", f.minWin},
	}
	for _, tc := range cases {
		_, err := f.svc.MouseClick(map[string]any{"window_id": tc.win, "x": 1, "y": 1}, meta)
		if desktopReasonCode(err) != DesktopReasonProcessNotAllowed && desktopReasonCode(err) != DesktopReasonWindowNotVisible {
			t.Fatalf("%s must fail closed: %v", tc.name, err)
		}
	}
	if len(f.in.clickCalls) != 0 {
		t.Fatalf("denied targets must not inject: %+v", f.in.clickCalls)
	}
	forged := newUIInputFixture(t, nil, nil)
	if err := os.WriteFile(forged.exe, []byte("client-test-binary-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := forged.svc.MouseClick(uidRootClickArgs(nil), uidGrantMeta(forged, nil)); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("forged process binary must fail closed: %v", err)
	}
	if len(forged.in.clickCalls) != 0 {
		t.Fatal("forged process must not inject")
	}
	scoped := newUIInputFixture(t, nil, nil)
	rootScope := uidWindowScopeFor(t, scoped, scoped.rootWin)
	meta = uidGrantMeta(scoped, func(g *DesktopSessionGrant) { g.WindowScope = []DesktopWindowScope{rootScope} })
	if _, err := scoped.svc.MouseClick(uidRootClickArgs(nil), meta); err != nil {
		t.Fatalf("scope-bound root click failed: %v", err)
	}
	if _, err := scoped.svc.MouseClick(map[string]any{"window_id": scoped.childWin, "x": 1, "y": 1}, meta); desktopReasonCode(err) != DesktopReasonSessionWindowDenied {
		t.Fatalf("window outside grant scope must fail closed: %v", err)
	}
	idx := uidFindWindowIndex(scoped, 0x1234)
	scoped.plat.windows[idx].Title = "改名后的同句柄窗口"
	scoped.plat.windows[idx].ClientRect = DesktopRect{20, 40, 100, 30}
	scoped.plat.windows[idx].Rect = DesktopRect{20, 20, 100, 50}
	if _, err := scoped.svc.MouseClick(map[string]any{"window_id": scoped.rootWin, "x": 5, "y": 5}, uidGrantMeta(scoped, func(g *DesktopSessionGrant) { g.WindowScope = []DesktopWindowScope{rootScope} })); desktopReasonCode(err) != DesktopReasonSessionWindowDenied {
		t.Fatalf("handle reuse with changed title/geometry must fail closed: %v", err)
	}
	if len(scoped.in.clickCalls) != 1 {
		t.Fatalf("handle reuse bypass must not inject: %+v", scoped.in.clickCalls)
	}
	procScoped := newUIInputFixture(t, nil, nil)
	meta = uidGrantMeta(procScoped, func(g *DesktopSessionGrant) {
		g.AllowedProcesses = []string{"another-process"}
	})
	if _, err := procScoped.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonProcessNotAllowed {
		t.Fatalf("process outside grant scope must fail closed: %v", err)
	}
	if len(procScoped.in.clickCalls) != 0 {
		t.Fatal("scoped denials must not inject")
	}
	recovery := newUIInputFixture(t, func(c *DesktopConfig) { c.AllowedProcesses[0].MaxInstances = 1 }, nil)
	rmeta := uidGrantMeta(recovery, nil)
	if _, err := recovery.svc.MouseClick(uidRootClickArgs(nil), rmeta); err != nil {
		t.Fatalf("click before target restart failed: %v", err)
	}
	baseDetail := recovery.plat.details[100]
	recovery.plat.windows = []DesktopRawWindow{{Handle: 0x2222, PID: 500, Title: "重启后窗口", Rect: DesktopRect{20, 20, 120, 60}, ClientRect: DesktopRect{20, 40, 120, 40}, Visible: true}}
	recovery.plat.procs = []DesktopProcessBasic{{PID: 500, ParentPID: 0, Name: "client.exe"}}
	d := baseDetail
	d.StartTimeMs = 1700000200000
	recovery.plat.details = map[int]DesktopProcessDetail{500: d}
	recovery.plat.fg = 0x2222
	if _, err := recovery.svc.MouseClick(map[string]any{"window_id": DesktopFormatWindowID(0x2222), "x": 10, "y": 5}, rmeta); err != nil {
		t.Fatalf("input must recover after target restart without anchor restart: %v", err)
	}
	if len(recovery.in.clickCalls) != 2 {
		t.Fatalf("restart recovery click missing: %+v", recovery.in.clickCalls)
	}
}

func TestUIDesktopInputGrantValidationBudgetAndStateLedger(t *testing.T) {
	f := newUIInputFixture(t, nil, nil)
	bad := uidGrantMeta(f, nil)
	raw, _ := base64.StdEncoding.DecodeString(bad.SessionGrant)
	var g DesktopSessionGrant
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	g.Signature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	tamperedRaw, _ := json.Marshal(g)
	bad.SessionGrant = base64.StdEncoding.EncodeToString(tamperedRaw)
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), bad); desktopReasonCode(err) != DesktopReasonSessionInvalid {
		t.Fatalf("tampered grant must fail closed: %v", err)
	}
	meta := uidGrantMeta(f, nil)
	meta.ApprovalRef = "apr-other"
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonSessionInvalid {
		t.Fatalf("approval mismatch must fail closed: %v", err)
	}
	meta = uidGrantMeta(f, func(g *DesktopSessionGrant) { g.PolicyVersion = "other.v1" })
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonSessionInvalid {
		t.Fatalf("policy version mismatch must fail closed: %v", err)
	}
	meta = uidGrantMeta(f, func(g *DesktopSessionGrant) { g.AnchorID = "other-anchor" })
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonSessionInvalid {
		t.Fatalf("grant bound to another anchor must fail closed: %v", err)
	}
	meta = uidGrantMeta(f, func(g *DesktopSessionGrant) { g.AllowedTools = []string{"desktop.window_focus"} })
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonSessionToolForbidden {
		t.Fatalf("tool outside grant must fail closed: %v", err)
	}
	meta = uidGrantMeta(f, func(g *DesktopSessionGrant) { g.ExpiresAtMs = g.IssuedAtMs + 400000 })
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonSessionInvalid {
		t.Fatalf("grant ttl exceeding anchor policy must fail closed: %v", err)
	}
	expiredMeta := uidGrantMeta(f, nil)
	f.nowMs += 61000
	if _, err := f.svc.MouseClick(uidRootClickArgs(nil), expiredMeta); desktopReasonCode(err) != DesktopReasonSessionExpired {
		t.Fatalf("expired grant must fail closed: %v", err)
	}
	if len(f.in.clickCalls) != 0 {
		t.Fatal("invalid or expired grants must not inject")
	}
	replay := newUIInputFixture(t, nil, nil)
	first := uidGrantMeta(replay, nil)
	if _, err := replay.svc.MouseClick(uidRootClickArgs(nil), first); err != nil {
		t.Fatal(err)
	}
	second := uidGrantMeta(replay, func(g *DesktopSessionGrant) {
		g.SessionID = "dses-test-0002"
		g.ApprovalID = "apr-test-0002"
	})
	replayMeta := AuditMeta{ApprovalRef: second.ApprovalRef, SessionRef: second.SessionRef, SessionGrant: second.SessionGrant}
	if _, err := replay.svc.MouseClick(uidRootClickArgs(nil), replayMeta); desktopReasonCode(err) != DesktopReasonSessionInvalid {
		t.Fatalf("nonce replay across sessions must fail closed: %v", err)
	}
	if len(replay.in.clickCalls) != 1 {
		t.Fatal("nonce replay must not inject")
	}
	corrupt := newUIInputFixture(t, nil, nil)
	cmeta := uidGrantMeta(corrupt, nil)
	if _, err := corrupt.svc.MouseClick(uidRootClickArgs(nil), cmeta); err != nil {
		t.Fatal(err)
	}
	statePath := corrupt.cfg.SessionApproval.StateFile
	if err := os.WriteFile(statePath, []byte("{bad-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := corrupt.svc.MouseClick(uidRootClickArgs(nil), cmeta); desktopReasonCode(err) != DesktopReasonSessionStateFailed {
		t.Fatalf("corrupt session state must fail closed: %v", err)
	}
	if err := os.WriteFile(statePath, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := corrupt.svc.MouseClick(uidRootClickArgs(nil), cmeta); desktopReasonCode(err) != DesktopReasonSessionStateFailed {
		t.Fatalf("truncated session state must fail closed: %v", err)
	}
	if len(corrupt.in.clickCalls) != 1 {
		t.Fatal("state failures must not inject")
	}
	limited := newUIInputFixture(t, nil, nil)
	meta = uidGrantMeta(limited, func(g *DesktopSessionGrant) { g.MaxSteps = 1 })
	if _, err := limited.svc.MouseClick(uidRootClickArgs(nil), meta); err != nil {
		t.Fatal(err)
	}
	if _, err := limited.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonSessionStepLimit {
		t.Fatalf("step budget must fail closed: %v", err)
	}
	if len(limited.in.clickCalls) != 1 {
		t.Fatalf("step budget must stop second injection: %+v", limited.in.clickCalls)
	}
	restarted, rerr := NewDesktopService(limited.cfg, DesktopOptions{
		Platform: limited.in, Audit: NewDesktopAuditLog(limited.audit),
		Now: func() time.Time { return time.UnixMilli(limited.nowMs) },
		VerifySignature: func(string, string) error { return nil },
	})
	if rerr != nil {
		t.Fatal(rerr)
	}
	if _, err := restarted.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonSessionStepLimit {
		t.Fatalf("step budget must persist across restart: %v", err)
	}
	charLimited := newUIInputFixture(t, nil, nil)
	meta = uidGrantMeta(charLimited, func(g *DesktopSessionGrant) { g.MaxChars = 3 })
	if _, err := charLimited.svc.TypeText(map[string]any{"window_id": charLimited.rootWin, "text": "hello"}, meta); desktopReasonCode(err) != DesktopReasonSessionCharLimit {
		t.Fatalf("char budget must fail closed: %v", err)
	}
	if _, err := charLimited.svc.TypeText(map[string]any{"window_id": charLimited.rootWin, "text": "abc"}, meta); err != nil {
		t.Fatal(err)
	}
	if _, err := charLimited.svc.TypeText(map[string]any{"window_id": charLimited.rootWin, "text": "a"}, meta); desktopReasonCode(err) != DesktopReasonSessionCharLimit {
		t.Fatalf("char budget cumulative check failed: %v", err)
	}
	cfgTight := newUIInputFixture(t, func(c *DesktopConfig) { c.SessionApproval.MaxSteps = 1 }, nil)
	meta = uidGrantMeta(cfgTight, func(g *DesktopSessionGrant) { g.MaxSteps = 8 })
	if _, err := cfgTight.svc.MouseClick(uidRootClickArgs(nil), meta); err != nil {
		t.Fatal(err)
	}
	if _, err := cfgTight.svc.MouseClick(uidRootClickArgs(nil), meta); desktopReasonCode(err) != DesktopReasonSessionStepLimit {
		t.Fatalf("anchor max_steps must cap grant: %v", err)
	}
}

func TestUIDesktopInputTOCTOUAndOcclusion(t *testing.T) {
	changing := newUIInputFixture(t, nil, func(p *fakeUIInputPlatform) {
		p.listHook = func(call int, base []DesktopRawWindow) []DesktopRawWindow {
			out := append([]DesktopRawWindow(nil), base...)
			if call >= 2 {
				out[1].Rect.X = 21
				out[1].ClientRect.X = 21
			}
			return out
		}
	})
	if _, err := changing.svc.MouseClick(uidRootClickArgs(nil), uidGrantMeta(changing, nil)); desktopReasonCode(err) != DesktopReasonWindowChanged {
		t.Fatalf("pre-action layout change must fail closed: %v", err)
	}
	if len(changing.in.clickCalls) != 0 {
		t.Fatal("pre-action layout change must not inject")
	}
	snap := newUIInputFixture(t, nil, nil)
	wl, err := snap.svc.WindowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	var rootDigest string
	for _, w := range wl.Windows {
		if w.WindowID == snap.rootWin {
			rootDigest = w.SnapshotDigest
		}
	}
	snap.plat.windows[1].Rect.X = 22
	snap.plat.windows[1].ClientRect.X = 22
	if _, err := snap.svc.MouseClick(uidRootClickArgs(map[string]any{"snapshot_digest": rootDigest}), uidGrantMeta(snap, nil)); desktopReasonCode(err) != DesktopReasonWindowChanged {
		t.Fatalf("stale snapshot digest must fail closed: %v", err)
	}
	if len(snap.in.clickCalls) != 0 {
		t.Fatal("stale snapshot must not inject")
	}
	post := newUIInputFixture(t, nil, func(p *fakeUIInputPlatform) {
		p.clickHook = func(x, y int, button string, count int) error {
			d := p.details[100]
			d.StartTimeMs = 1700000099999
			p.details[100] = d
			return nil
		}
	})
	if _, err := post.svc.MouseClick(uidRootClickArgs(nil), uidGrantMeta(post, nil)); desktopReasonCode(err) != DesktopReasonWindowChanged {
		t.Fatalf("post-action identity change must fail closed: %v", err)
	}
	if len(post.in.clickCalls) != 1 {
		t.Fatal("post-action check should detect executed action")
	}
	postAudit := readUIDesktopAudit(t, post.audit)
	sawPost := false
	for _, rec := range postAudit {
		if rec["tool"] == "desktop.mouse_click" && rec["reason"] == DesktopReasonWindowChanged {
			if rec["action_executed"] != true {
				t.Fatalf("postcheck denial must record action_executed: %v", rec)
			}
			sawPost = true
		}
	}
	if !sawPost {
		t.Fatal("postcheck window_changed audit missing")
	}
	occluded := newUIInputFixture(t, nil, func(p *fakeUIInputPlatform) {
		overlay := DesktopRawWindow{Handle: 0xaaaa, PID: 400, Title: "覆盖层", Rect: DesktopRect{20, 40, 100, 30}, ClientRect: DesktopRect{20, 40, 100, 30}, Visible: true}
		p.windows = append([]DesktopRawWindow{overlay}, p.windows...)
	})
	if _, err := occluded.svc.MouseClick(uidRootClickArgs(nil), uidGrantMeta(occluded, nil)); desktopReasonCode(err) != DesktopReasonTargetNotAllowed {
		t.Fatalf("occluded click must fail closed: %v", err)
	}
	if _, err := occluded.svc.MouseDrag(map[string]any{"window_id": occluded.rootWin, "x1": 10, "y1": 5, "x2": 20, "y2": 15}, uidGrantMeta(occluded, nil)); desktopReasonCode(err) != DesktopReasonTargetNotAllowed {
		t.Fatalf("occluded drag must fail closed: %v", err)
	}
	if _, err := occluded.svc.MouseScroll(map[string]any{"window_id": occluded.rootWin, "x": 10, "y": 5, "delta_y": 1}, uidGrantMeta(occluded, nil)); desktopReasonCode(err) != DesktopReasonTargetNotAllowed {
		t.Fatalf("occluded scroll must fail closed: %v", err)
	}
	if _, err := occluded.svc.WindowFocus(map[string]any{"window_id": occluded.rootWin}, uidGrantMeta(occluded, nil)); desktopReasonCode(err) != DesktopReasonTargetNotAllowed {
		t.Fatalf("occluded focus must fail closed: %v", err)
	}
	if len(occluded.in.clickCalls) != 0 || len(occluded.in.dragCalls) != 0 || len(occluded.in.scrollCalls) != 0 || len(occluded.in.focusCalls) != 0 {
		t.Fatal("occluded actions must not inject")
	}
	coveredAllowed := newUIInputFixture(t, nil, func(p *fakeUIInputPlatform) {
		overlay := DesktopRawWindow{Handle: 0x7778, PID: 200, Title: "白名单覆盖层", Rect: DesktopRect{20, 40, 100, 30}, ClientRect: DesktopRect{20, 40, 100, 30}, Visible: true}
		p.windows = append([]DesktopRawWindow{overlay}, p.windows...)
	})
	if _, err := coveredAllowed.svc.WindowFocus(map[string]any{"window_id": coveredAllowed.rootWin}, uidGrantMeta(coveredAllowed, nil)); err != nil {
		t.Fatalf("focus covered by another whitelisted window must be allowed: %v", err)
	}
	if len(coveredAllowed.in.focusCalls) != 1 || coveredAllowed.plat.fg != 0x1234 {
		t.Fatalf("focus over whitelisted coverage wrong: calls=%+v fg=%x", coveredAllowed.in.focusCalls, coveredAllowed.plat.fg)
	}
}

func TestUIDesktopInputCrossDisplayAndForeground(t *testing.T) {
	d1Only := newUIInputFixture(t, func(c *DesktopConfig) { c.RegionLock.AllowDisplays = []int{1} }, nil)
	meta := uidGrantMeta(d1Only, nil)
	if _, err := d1Only.svc.MouseClick(uidRootClickArgs(map[string]any{"x": 110, "y": 5}), meta); desktopReasonCode(err) != DesktopReasonRegionViolation {
		t.Fatalf("click on disallowed display must fail closed: %v", err)
	}
	if _, err := d1Only.svc.MouseClick(uidRootClickArgs(nil), meta); err != nil {
		t.Fatalf("click on allowed display failed: %v", err)
	}
	if _, err := d1Only.svc.MouseClick(map[string]any{"window_id": d1Only.childWin, "x": 1, "y": 1}, uidGrantMeta(d1Only, nil)); desktopReasonCode(err) != DesktopReasonRegionViolation {
		t.Fatalf("window on disallowed display must fail closed: %v", err)
	}
	both := newUIInputFixture(t, nil, nil)
	if _, err := both.svc.MouseClick(map[string]any{"window_id": both.childWin, "x": 1, "y": 2}, uidGrantMeta(both, nil)); err != nil {
		t.Fatalf("click on second allowed display failed: %v", err)
	}
	if len(both.in.clickCalls) != 1 || !strings.Contains(both.in.clickCalls[0], "151,22") {
		t.Fatalf("cross-display screen coords wrong: %+v", both.in.clickCalls)
	}
	fg := newUIInputFixture(t, nil, func(p *fakeUIInputPlatform) { p.fg = 0x9999 })
	meta = uidGrantMeta(fg, nil)
	if _, err := fg.svc.TypeText(map[string]any{"window_id": fg.rootWin, "text": "abc"}, meta); desktopReasonCode(err) != DesktopReasonWindowNotForeground {
		t.Fatalf("type_text requires foreground: %v", err)
	}
	if _, err := fg.svc.KeyPress(map[string]any{"window_id": fg.rootWin, "keys": []string{"Enter"}}, meta); desktopReasonCode(err) != DesktopReasonWindowNotForeground {
		t.Fatalf("key_press requires foreground: %v", err)
	}
	if len(fg.in.typeCalls) != 0 || len(fg.in.keyCalls) != 0 {
		t.Fatal("non-foreground input must not inject")
	}
	if _, err := fg.svc.WindowFocus(map[string]any{"window_id": fg.rootWin}, meta); err != nil {
		t.Fatal(err)
	}
	if _, err := fg.svc.TypeText(map[string]any{"window_id": fg.rootWin, "text": "abc"}, meta); err != nil {
		t.Fatalf("type_text after focus failed: %v", err)
	}
	if _, err := fg.svc.KeyPress(map[string]any{"window_id": fg.rootWin, "keys": []string{"Ctrl", "Alt", "Delete"}}, uidGrantMeta(fg, nil)); desktopReasonCode(err) != DesktopReasonKeyNotAllowed {
		t.Fatalf("secure attention sequence must be rejected: %v", err)
	}
	if _, err := fg.svc.TypeText(map[string]any{"window_id": fg.rootWin, "text": "password=abc123"}, uidGrantMeta(fg, nil)); desktopReasonCode(err) != DesktopReasonTextRejected {
		t.Fatalf("credential text must be rejected: %v", err)
	}
	auditRaw, aerr := os.ReadFile(fg.audit)
	if aerr != nil {
		t.Fatal(aerr)
	}
	if strings.Contains(string(auditRaw), "abc123") || strings.Contains(string(auditRaw), "password=") {
		t.Fatal("rejected credential text must not appear in audit")
	}
	if !strings.Contains(string(auditRaw), "text_sha256") || !strings.Contains(string(auditRaw), DesktopReasonTextRejected) {
		t.Fatal("rejected text audit must record digest and reason")
	}
}

type fakeUIInputFileInfo struct {
	name string
	mode os.FileMode
}

func (f fakeUIInputFileInfo) Name() string       { return f.name }
func (f fakeUIInputFileInfo) Size() int64        { return 0 }
func (f fakeUIInputFileInfo) Mode() os.FileMode  { return f.mode }
func (f fakeUIInputFileInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (f fakeUIInputFileInfo) IsDir() bool        { return false }
func (f fakeUIInputFileInfo) Sys() any           { return nil }

func TestUIDesktopInputRateLimitEstopLocalConfirmAndAuditArgs(t *testing.T) {
	rate := newUIInputFixture(t, func(c *DesktopConfig) { c.LocalRateLimit.PerMinute = 2 }, nil)
	if _, err := rate.svc.MouseClick(uidRootClickArgs(nil), AuditMeta{}); desktopReasonCode(err) != DesktopReasonApprovalRequired {
		t.Fatalf("first denied attempt expected: %v", err)
	}
	if _, err := rate.svc.MouseClick(uidRootClickArgs(nil), AuditMeta{}); desktopReasonCode(err) != DesktopReasonApprovalRequired {
		t.Fatalf("second denied attempt expected: %v", err)
	}
	if _, err := rate.svc.MouseClick(uidRootClickArgs(nil), uidGrantMeta(rate, nil)); desktopReasonCode(err) != DesktopReasonLocalRateLimited {
		t.Fatalf("rejected attempts must consume rate budget: %v", err)
	}
	if len(rate.in.clickCalls) != 0 {
		t.Fatal("rate limited input must not inject")
	}
	rateBad := newUIInputFixture(t, func(c *DesktopConfig) { c.LocalRateLimit.PerMinute = 1 }, nil)
	if _, err := rateBad.svc.MouseClick(map[string]any{"window_id": rateBad.rootWin, "x": 1, "y": 1, "bogus": 1}, uidGrantMeta(rateBad, nil)); desktopReasonCode(err) != DesktopReasonInvalidParams {
		t.Fatalf("invalid params expected: %v", err)
	}
	if _, err := rateBad.svc.MouseClick(uidRootClickArgs(nil), uidGrantMeta(rateBad, nil)); err != nil {
		t.Fatalf("malformed params must not consume rate budget: %v", err)
	}
	estop := newUIInputFixture(t, nil, nil)
	if err := os.WriteFile(estop.latch, []byte("engage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := estop.svc.MouseClick(uidRootClickArgs(nil), uidGrantMeta(estop, nil)); desktopReasonCode(err) != DesktopReasonLocalEstop {
		t.Fatalf("estop must deny input: %v", err)
	}
	if len(estop.in.clickCalls) != 0 {
		t.Fatal("estop must block injection")
	}
	confirmDir := filepath.Join(t.TempDir(), "confirm")
	confirm := newUIInputFixture(t, func(c *DesktopConfig) {
		c.LocalConfirm = DesktopLocalConfirmConfig{Enabled: true, Tools: []string{"desktop.type_text"}, ConfirmDir: confirmDir, TTLMs: 60000}
	}, nil)
	if err := os.MkdirAll(confirmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"window_id": confirm.rootWin, "text": "ok"}
	meta := uidGrantMeta(confirm, nil)
	if _, err := confirm.svc.TypeText(args, meta); desktopReasonCode(err) != DesktopReasonLocalConfirmRequired {
		t.Fatalf("local confirm missing must fail closed: %v", err)
	}
	path, err := confirm.svc.localConfirmPath("desktop.type_text", args)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := time.UnixMilli(confirm.nowMs)
	if err := os.Chtimes(path, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := confirm.svc.TypeText(args, meta); err != nil {
		t.Fatalf("local confirm present should succeed: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("local confirm file must be consumed")
	}
	if _, err := confirm.svc.TypeText(args, meta); desktopReasonCode(err) != DesktopReasonLocalConfirmRequired {
		t.Fatalf("local confirm must be one-time: %v", err)
	}
	if err := os.WriteFile(path, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.UnixMilli(confirm.nowMs - 120000)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := confirm.svc.TypeText(args, uidGrantMeta(confirm, nil)); desktopReasonCode(err) != DesktopReasonLocalConfirmExpired {
		t.Fatalf("stale local confirm must fail closed: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := confirm.svc.TypeText(args, uidGrantMeta(confirm, nil)); desktopReasonCode(err) != DesktopReasonLocalConfirmInvalid {
		t.Fatalf("non-regular local confirm must fail closed: %v", err)
	}
	origLstat := desktopLstat
	desktopLstat = func(name string) (os.FileInfo, error) {
		if name == path {
			return fakeUIInputFileInfo{name: filepath.Base(name), mode: os.ModeSymlink | 0o644}, nil
		}
		return origLstat(name)
	}
	if _, err := confirm.svc.TypeText(args, uidGrantMeta(confirm, nil)); desktopReasonCode(err) != DesktopReasonLocalConfirmInvalid {
		desktopLstat = origLstat
		t.Fatalf("symlink local confirm must fail closed: %v", err)
	}
	desktopLstat = origLstat
	audit := newUIInputFixture(t, nil, nil)
	if _, err := audit.svc.Screenshot(map[string]any{"display": 17, "secret_field": "topsecret"}); desktopReasonCode(err) != DesktopReasonInvalidParams {
		t.Fatalf("invalid display expected: %v", err)
	}
	if _, err := audit.svc.Screenshot(map[string]any{"display": 2, "scale": 2, "format": "png"}); err != nil {
		t.Fatal(err)
	}
	rawAudit, err := os.ReadFile(audit.audit)
	if err != nil {
		t.Fatal(err)
	}
	text := string(rawAudit)
	if strings.Contains(text, "topsecret") || strings.Contains(text, "secret_field") {
		t.Fatal("audit must not record unknown sensitive arguments")
	}
	sawDisplay := false
	omittedCount := 0
	for _, rec := range readUIDesktopAudit(t, audit.audit) {
		if rec["tool"] == "desktop.screenshot" {
			if rec["display"] == float64(17) && rec["reason"] == DesktopReasonInvalidParams {
				sawDisplay = true
			}
			if rec["decision"] == "allowed" && rec["display"] == float64(2) && rec["scale"] == float64(2) && rec["format"] == "png" {
				omittedCount++
			}
		}
	}
	if !sawDisplay || omittedCount == 0 {
		t.Fatalf("screenshot audit request args missing: saw_display=%v allowed=%d", sawDisplay, omittedCount)
	}
}
`
