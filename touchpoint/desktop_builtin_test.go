package touchpoint

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/desktop"
	"agentos/shared/sign"
	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type tpFakeDesktop struct {
	windows        []desktop.RawWindow
	procs          []desktop.ProcessBasic
	details        map[int]desktop.ProcessDetail
	fg             uint64
	secure         bool
	clicks         int
	typed          []string
	listCalls      int
	mutateListCall int
	mutated        bool
}

func (f *tpFakeDesktop) ListWindows() ([]desktop.RawWindow, error) {
	f.listCalls++
	if f.mutateListCall > 0 && f.listCalls >= f.mutateListCall && !f.mutated && len(f.windows) > 0 {
		f.mutated = true
		f.windows[0].Title = f.windows[0].Title + " changed"
	}
	out := make([]desktop.RawWindow, len(f.windows))
	copy(out, f.windows)
	return out, nil
}
func (f *tpFakeDesktop) Processes() ([]desktop.ProcessBasic, error) { return f.procs, nil }
func (f *tpFakeDesktop) ProcessDetail(pid int) (desktop.ProcessDetail, error) {
	d, ok := f.details[pid]
	if !ok {
		return desktop.ProcessDetail{}, errors.New("no detail")
	}
	return d, nil
}
func (f *tpFakeDesktop) ForegroundWindow() (uint64, error) { return f.fg, nil }
func (f *tpFakeDesktop) WindowAtRoot(x, y int) (uint64, error) {
	if x >= 20 && x < 100 && y >= 40 && y < 80 {
		return 0x1234, nil
	}
	return 0x9999, nil
}
func (f *tpFakeDesktop) CaptureScreen() (*image.RGBA, desktop.Rect, error) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 120))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(i % 251)
		img.Pix[i+1] = uint8((i / 4) % 251)
		img.Pix[i+2] = 80
		img.Pix[i+3] = 255
	}
	return img, desktop.Rect{X: 0, Y: 0, W: 200, H: 120}, nil
}
func (f *tpFakeDesktop) SecureDesktop() bool { return f.secure }
func (f *tpFakeDesktop) Click(int, int, string, int) error {
	f.clicks++
	return nil
}
func (f *tpFakeDesktop) TypeText(text string) error {
	f.typed = append(f.typed, text)
	return nil
}
func (f *tpFakeDesktop) DisplayIndex(desktop.Rect) int { return 1 }
func (f *tpFakeDesktop) VirtualScreen() desktop.Rect {
	return desktop.Rect{X: 0, Y: 0, W: 200, H: 120}
}

type desktopBuiltinFixture struct {
	tp     *Touchpoint
	plat   *tpFakeDesktop
	coreKP *sign.KeyPair
	dir    string
	exe    string
	hash   string
	latch  string
	audit  string
}

func newDesktopBuiltinFixture(t *testing.T, shadowStage string, perMinute int) *desktopBuiltinFixture {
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
	dcfg := desktop.Config{
		Enabled: true,
		AllowedProcesses: []desktop.AllowedProcess{{
			ID: "notepad", Name: "Notepad", ExePath: exe, SHA256: hash,
		}},
		RegionLock:     desktop.RegionLockConfig{Mode: "window"},
		Screenshot:     desktop.ScreenshotConfig{OutsidePolicy: "mosaic", MaskStrength: 16, TempTTLMs: 60000, MaxPixels: 1920, OutputDir: filepath.Join(dir, "shots")},
		LocalRateLimit: desktop.LocalRateLimitConfig{PerMinute: perMinute, MaxConcurrent: 1},
		DesktopEstop:   desktop.DesktopEstopConfig{LatchFile: filepath.Join(dir, "estop.latch")},
		AuditFile:      filepath.Join(dir, "desktop-audit.jsonl"),
	}
	shadow := map[string]ShadowConfig{}
	if shadowStage != "" {
		shadow["desktop_input"] = ShadowConfig{Stage: shadowStage}
	}
	cfg := &Config{
		TouchpointID: "tp-desktop-builtin", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: dir, MCPTimeoutMs: 3000,
		Sources: []SourceConfig{{
			Source: "win10-window", Kind: SourceKindDesktopPresence, SchemaID: "desktop.window.state",
			SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1", QuotaPerMin: 20, IntervalMs: 5000,
		}},
		Transport:    TransportConfig{Mode: "dev_plaintext"},
		Desktop:      dcfg,
		Skills:       SkillConfig{Shadow: shadow},
		BuiltinTools: BuiltinToolsConfig{"desktop": {Enabled: true, ReadOnly: boolPointer(false), WriteTools: []string{"desktop.mouse_click", "desktop.type_text"}}},
		ToolContracts: map[string]ToolContractConfig{
			"desktop.window_list": {
				Permissions: []string{"desktop.window.read"}, Sensitivity: "S1", Rollback: "none", SideEffect: "read_only",
				Idempotent: boolPointer(true), ToolVersion: "1.0.0", Tags: []string{"desktop", "window", "read"},
			},
			"desktop.process_list": {
				Permissions: []string{"desktop.process.read"}, Sensitivity: "S1", Rollback: "none", SideEffect: "read_only",
				Idempotent: boolPointer(true), ToolVersion: "1.0.0", Tags: []string{"desktop", "process", "read"},
			},
			"desktop.screenshot": {
				Permissions: []string{"desktop.screen.read"}, Sensitivity: "S1", Rollback: "none", SideEffect: "read_only",
				Idempotent: boolPointer(true), ToolVersion: "1.0.0", Tags: []string{"desktop", "screen", "read"},
			},
			"desktop.mouse_click": {
				Permissions: []string{"desktop.input.click"}, Sensitivity: "S2", Rollback: "reversible via follow-up action",
				SideEffect: "reversible_write", Idempotent: boolPointer(false), ToolVersion: "1.0.0", Tags: []string{"desktop", "input", "write"},
			},
			"desktop.type_text": {
				Permissions: []string{"desktop.input.type"}, Sensitivity: "S2", Rollback: "reversible via follow-up action",
				SideEffect: "reversible_write", Idempotent: boolPointer(false), ToolVersion: "1.0.0", Tags: []string{"desktop", "input", "write"},
			},
		},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("desktop builtin config validate: %v", err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatalf("new desktop builtin touchpoint: %v", err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	fp := &tpFakeDesktop{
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
			400: {ExePath: filepath.Join(dir, "msedge.exe"), StartTimeMs: 1700000001000, SessionID: 1},
		},
		fg: 0x1234,
	}
	norm, err := cfg.Desktop.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := desktop.NewService(norm, desktop.Options{
		Platform: fp, Audit: desktop.NewAuditLog(norm.AuditFile),
		Now: func() time.Time { return time.Now() },
	})
	if err != nil {
		t.Fatal(err)
	}
	gate := newDesktopGateWithTerritory(norm, svc, cfg.TouchpointID, cfg.Skills.Shadow, time.Now, desktop.NewAuditLog(norm.AuditFile))
	gate.svc = svc
	tp.desktopGate = gate
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("desktop builtin manifest: %v", err)
	}
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tp.setCorePublicKey(coreKP.Public)
	return &desktopBuiltinFixture{tp: tp, plat: fp, coreKP: coreKP, dir: dir, exe: exe, hash: hash, latch: norm.DesktopEstop.LatchFile, audit: norm.AuditFile}
}

func desktopCommand(tpID, tool, action, skillRef, idem string, params map[string]any, approval *pb.ApprovalCredential, tok *pb.RequesterToken) *pb.Command {
	raw, _ := json.Marshal(params)
	return &pb.Command{
		CommandId: "cmd-" + tool + "-" + idem, TaskId: "task-x", RunId: "run-1", StepId: "step-3",
		Action: action, ToolName: tool, Params: raw, IdempotencyKey: idem, SkillRef: skillRef,
		Requester: tok, Approval: approval, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
}

func TestDesktopBuiltinManifestAndPEPReadOnlyGate(t *testing.T) {
	f := newDesktopBuiltinFixture(t, desktop.ShadowStageActive, 30)
	manifest := f.tp.ManifestSnapshot()
	if manifest == nil || len(manifest.Tools) != 5 {
		t.Fatalf("desktop builtin manifest tools mismatch: %+v", manifest)
	}
	for _, c := range manifest.Tools {
		if c.McpServer != "desktop" || c.McpToolName != c.Name || !strings.HasPrefix(c.Name, "desktop.") {
			t.Fatalf("desktop builtin contract source mismatch: %+v", c)
		}
		entry, ok := f.tp.registryEntry(c.Name)
		if !ok || entry.Source.Kind != tool.SourceBuiltin || entry.Source.Name != tool.SourceNameDesktop || entry.Handler == nil {
			t.Fatalf("desktop builtin registry entry mismatch: %+v", entry)
		}
	}
	tok := makeToken(t, f.coreKP, "tp-desktop-builtin", []string{"desktop.window.read"}, "S1", time.Minute)
	cmd := desktopCommand("tp-desktop-builtin", "desktop.window_list", "read", "", "", map[string]any{}, nil, tok)
	r := f.tp.pepExecute(context.Background(), cmd)
	verifyReceipt(t, f.tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || !strings.Contains(r.ResultJson, `"count":1`) {
		t.Fatalf("desktop window_list read receipt mismatch: %+v", r)
	}
	raw, err := os.ReadFile(f.audit)
	if err != nil {
		t.Fatal(err)
	}
	auditText := string(raw)
	if !strings.Contains(auditText, `"component":"touchpointd"`) || !strings.Contains(auditText, `"component":"desktop-mcp"`) {
		t.Fatalf("desktop gate and service audit records missing: %s", auditText)
	}

	tokClick := makeToken(t, f.coreKP, "tp-desktop-builtin", []string{"desktop.input.click"}, "S2", time.Minute)
	edgeParams := map[string]any{"window_id": "win-0000000000009999", "x": 1, "y": 1}
	edgeRaw, _ := json.Marshal(edgeParams)
	approval := makeApproval(t, f.coreKP, "desktop.mouse_click", "idem-edge", edgeRaw, []string{"approver-a"}, time.Minute)
	edgeCmd := desktopCommand("tp-desktop-builtin", "desktop.mouse_click", "write", "tp-desktop-builtin/desktop_input@1.0.0#sha256:abc", "idem-edge", edgeParams, approval, tokClick)
	r = f.tp.pepExecute(context.Background(), edgeCmd)
	verifyReceipt(t, f.tp, r)
	if r.Decision != "denied" || r.Reason != desktop.ReasonProcessNotAllowed {
		t.Fatalf("territory denial mismatch: %+v", r)
	}
	if f.plat.clicks != 0 {
		t.Fatal("territory denied click must not reach platform input")
	}
}

func TestDesktopBuiltinPEPShadowEstopRateLimit(t *testing.T) {
	f := newDesktopBuiltinFixture(t, desktop.ShadowStageShadowRead, 30)
	tokWrite := makeToken(t, f.coreKP, "tp-desktop-builtin", []string{"desktop.input.type"}, "S2", time.Minute)
	params := map[string]any{"window_id": "win-0000000000001234", "text": "blocked"}
	raw, _ := json.Marshal(params)
	approval := makeApproval(t, f.coreKP, "desktop.type_text", "idem-shadow", raw, []string{"approver-a"}, time.Minute)
	cmd := desktopCommand("tp-desktop-builtin", "desktop.type_text", "write", "tp-desktop-builtin/desktop_input@1.0.0#sha256:abc", "idem-shadow", params, approval, tokWrite)
	r := f.tp.pepExecute(context.Background(), cmd)
	verifyReceipt(t, f.tp, r)
	if r.Decision != "denied" || r.Reason != desktop.ReasonShadowModeReadOnly || len(f.plat.typed) != 0 {
		t.Fatalf("shadow_read must deny writes before execution: %+v typed=%+v", r, f.plat.typed)
	}
	tokRead := makeToken(t, f.coreKP, "tp-desktop-builtin", []string{"desktop.window.read"}, "S1", time.Minute)
	if r2 := f.tp.pepExecute(context.Background(), desktopCommand("tp-desktop-builtin", "desktop.window_list", "read", "", "", map[string]any{}, nil, tokRead)); r2.Decision != "allowed" || r2.Outcome != "succeeded" {
		t.Fatalf("shadow_read must allow read-only tools: %+v", r2)
	}
	f2 := newDesktopBuiltinFixture(t, desktop.ShadowStageActive, 30)
	if err := os.WriteFile(f2.latch, []byte("engaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	tokRead2 := makeToken(t, f2.coreKP, "tp-desktop-builtin", []string{"desktop.window.read"}, "S1", time.Minute)
	r = f2.tp.pepExecute(context.Background(), desktopCommand("tp-desktop-builtin", "desktop.window_list", "read", "", "", map[string]any{}, nil, tokRead2))
	if r.Decision != "denied" || r.Reason != desktop.ReasonLocalEstop {
		t.Fatalf("estop must deny desktop tools: %+v", r)
	}
	_ = os.Remove(f2.latch)
	r = f2.tp.pepExecute(context.Background(), desktopCommand("tp-desktop-builtin", "desktop.window_list", "read", "", "", map[string]any{}, nil, tokRead2))
	if r.Decision != "allowed" || r.Outcome != "succeeded" {
		t.Fatalf("desktop call after estop release must pass: %+v", r)
	}
	f3 := newDesktopBuiltinFixture(t, desktop.ShadowStageActive, 1)
	tokRead3 := makeToken(t, f3.coreKP, "tp-desktop-builtin", []string{"desktop.window.read"}, "S1", time.Minute)
	r = f3.tp.pepExecute(context.Background(), desktopCommand("tp-desktop-builtin", "desktop.window_list", "read", "", "", map[string]any{}, nil, tokRead3))
	if r.Decision != "allowed" || r.Outcome != "succeeded" {
		t.Fatalf("first desktop call must pass: %+v", r)
	}
	r = f3.tp.pepExecute(context.Background(), desktopCommand("tp-desktop-builtin", "desktop.window_list", "read", "", "", map[string]any{}, nil, tokRead3))
	if r.Decision != "denied" || r.Reason != desktop.ReasonLocalRateLimited {
		t.Fatalf("desktop rate limit must deny second call: %+v", r)
	}
}

func TestDesktopBuiltinPEPTOCTOUAndWriteApprovalIdempotencyAudit(t *testing.T) {
	f := newDesktopBuiltinFixture(t, desktop.ShadowStageActive, 30)
	winID := "win-0000000000001234"
	title := "无标题 - 记事本"
	rect := desktop.Rect{X: 20, Y: 20, W: 80, H: 60}
	client := desktop.Rect{X: 20, Y: 40, W: 80, H: 40}
	digest := desktop.WindowSnapshotDigest(winID, 100, 1700000000000, strings.ToLower(f.hash), title, rect, client)
	f.plat.mutateListCall = 2
	params := map[string]any{"window_id": winID, "x": 1, "y": 1, "snapshot_digest": digest}
	raw, _ := json.Marshal(params)
	tokClick := makeToken(t, f.coreKP, "tp-desktop-builtin", []string{"desktop.input.click"}, "S2", time.Minute)
	approval := makeApproval(t, f.coreKP, "desktop.mouse_click", "idem-toctou", raw, []string{"approver-a"}, time.Minute)
	cmd := desktopCommand("tp-desktop-builtin", "desktop.mouse_click", "write", "tp-desktop-builtin/desktop_input@1.0.0#sha256:abc", "idem-toctou", params, approval, tokClick)
	r := f.tp.pepExecute(context.Background(), cmd)
	verifyReceipt(t, f.tp, r)
	if r.Outcome != "failed" || !strings.Contains(r.Reason, desktop.ReasonWindowChanged) {
		t.Fatalf("TOCTOU window change must fail after gate precheck: %+v", r)
	}
	if f.plat.clicks != 0 {
		t.Fatal("TOCTOU denied click must not inject input")
	}

	f2 := newDesktopBuiltinFixture(t, desktop.ShadowStageActive, 30)
	typeParams := map[string]any{"window_id": winID, "text": "Hello Dubhe"}
	typeRaw, _ := json.Marshal(typeParams)
	tokType := makeToken(t, f2.coreKP, "tp-desktop-builtin", []string{"desktop.input.type"}, "S2", time.Minute)
	noApproval := desktopCommand("tp-desktop-builtin", "desktop.type_text", "write", "tp-desktop-builtin/desktop_input@1.0.0#sha256:abc", "idem-type-0", typeParams, nil, tokType)
	r = f2.tp.pepExecute(context.Background(), noApproval)
	if r.Decision != "needs_approval" || r.Reason != "approval_required" || len(f2.plat.typed) != 0 {
		t.Fatalf("write without approval must not execute: %+v typed=%+v", r, f2.plat.typed)
	}
	typeApproval := makeApproval(t, f2.coreKP, "desktop.type_text", "idem-type-1", typeRaw, []string{"approver-a"}, time.Minute)
	typeCmd := desktopCommand("tp-desktop-builtin", "desktop.type_text", "write", "tp-desktop-builtin/desktop_input@1.0.0#sha256:abc", "idem-type-1", typeParams, typeApproval, tokType)
	r = f2.tp.pepExecute(context.Background(), typeCmd)
	verifyReceipt(t, f2.tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || !r.SideEffect || len(f2.plat.typed) != 1 || f2.plat.typed[0] != "Hello Dubhe" {
		t.Fatalf("approved type_text must execute once on fake platform: %+v typed=%+v", r, f2.plat.typed)
	}
	if strings.Contains(r.ResultJson, "Hello Dubhe") {
		t.Fatalf("receipt must not include raw input text: %s", r.ResultJson)
	}
	r2 := f2.tp.pepExecute(context.Background(), typeCmd)
	if r2.ReceiptId != r.ReceiptId || len(f2.plat.typed) != 1 {
		t.Fatalf("idempotent replay must return stored receipt without re-execution: %+v typed=%+v", r2, f2.plat.typed)
	}
	auditRaw, err := os.ReadFile(f2.audit)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(auditRaw), "Hello Dubhe") || !strings.Contains(string(auditRaw), `"tool":"desktop.type_text"`) {
		t.Fatalf("desktop audit must be redacted and recorded: %s", string(auditRaw))
	}
}
