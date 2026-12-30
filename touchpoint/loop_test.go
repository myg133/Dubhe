package touchpoint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/desktop"
	"agentos/shared/anchorloop"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type loopFakePlatform struct {
	windows []desktop.RawWindow
	procs   []desktop.ProcessBasic
	details map[int]desktop.ProcessDetail
	fg      uint64
	topAt   func(x, y int) uint64
	screen  *image.RGBA
	origin  desktop.Rect
	secure  bool
	clicks  int
	typed   []string
}

func (f *loopFakePlatform) ListWindows() ([]desktop.RawWindow, error)  { return f.windows, nil }
func (f *loopFakePlatform) Processes() ([]desktop.ProcessBasic, error) { return f.procs, nil }
func (f *loopFakePlatform) ProcessDetail(pid int) (desktop.ProcessDetail, error) {
	d, ok := f.details[pid]
	if !ok {
		return desktop.ProcessDetail{}, errors.New("no detail")
	}
	return d, nil
}
func (f *loopFakePlatform) ForegroundWindow() (uint64, error) { return f.fg, nil }
func (f *loopFakePlatform) WindowAtRoot(x, y int) (uint64, error) {
	if f.topAt != nil {
		return f.topAt(x, y), nil
	}
	return 0, errors.New("no window")
}
func (f *loopFakePlatform) CaptureScreen() (*image.RGBA, desktop.Rect, error) {
	return f.screen, f.origin, nil
}
func (f *loopFakePlatform) SecureDesktop() bool { return f.secure }
func (f *loopFakePlatform) Click(x, y int, button string, count int) error {
	f.clicks++
	return nil
}
func (f *loopFakePlatform) TypeText(text string) error {
	f.typed = append(f.typed, text)
	return nil
}
func (f *loopFakePlatform) DisplayIndex(r desktop.Rect) int { return 1 }
func (f *loopFakePlatform) VirtualScreen() desktop.Rect {
	return desktop.Rect{X: 0, Y: 0, W: 200, H: 120}
}

func loopScreen(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 5) % 251), G: uint8((y * 7) % 251), B: uint8((x ^ y) % 251), A: 255})
		}
	}
	return img
}

type loopFixture struct {
	t      *Touchpoint
	plat   *loopFakePlatform
	coreKP *sign.KeyPair
	dir    string
	now    time.Time
	winID  string
}

func newLoopFixture(t *testing.T) *loopFixture {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "notepad.exe")
	if err := os.WriteFile(exe, []byte("notepad-loop-test-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("notepad-loop-test-binary"))
	dcfg := desktop.Config{
		Enabled: true,
		AllowedProcesses: []desktop.AllowedProcess{{
			ID: "notepad", Name: "Notepad", ExePath: exe, SHA256: "sha256:" + hex.EncodeToString(sum[:]),
		}},
		RegionLock:     desktop.RegionLockConfig{Mode: "window"},
		Screenshot:     desktop.ScreenshotConfig{OutsidePolicy: "mosaic", MaskStrength: 16, TempTTLMs: 5000, MaxPixels: 1920, OutputDir: filepath.Join(dir, "shots")},
		LocalRateLimit: desktop.LocalRateLimitConfig{PerMinute: 100, MaxConcurrent: 1},
		DesktopEstop:   desktop.DesktopEstopConfig{LatchFile: filepath.Join(dir, "estop.latch")},
		AuditFile:      filepath.Join(dir, "desktop-audit.jsonl"),
	}
	modelRef := "ui-navigator@1.0.0#sha256:" + strings.Repeat("a", 64)
	cfg := &Config{
		TouchpointID: "tp-loop", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: dir, KeyFile: filepath.Join(dir, "tp.key"),
		MCPServerURL: "http://127.0.0.1:1/mcp", Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources: []SourceConfig{{Source: "win", Kind: SourceKindDesktopPresence}},
		Desktop: dcfg,
		Skills:  SkillConfig{Shadow: map[string]ShadowConfig{"ui_input_text": {Stage: desktop.ShadowStageActive}}},
		Perception: PerceptionConfig{ExecutionLoop: ExecutionLoopConfig{
			Enabled: true, Mode: anchorloop.ExecutionModeBoundedLoop, ModelRef: modelRef,
			MaxSteps: 6, MaxActions: 4, MaxChars: 2000, MaxRetries: 2, TimeBudgetMs: 20000, StepTimeoutMs: 1500,
			LowConfidenceThreshold: 0.75, MaxConcurrent: 1, MemoryLimitMB: 512,
		}},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validate: %v", err)
	}
	now := time.UnixMilli(1700000100000)
	nowFn := func() time.Time { return now }
	plat := &loopFakePlatform{
		windows: []desktop.RawWindow{{Handle: 0x1234, PID: 100, Title: "Notepad", Rect: desktop.Rect{X: 20, Y: 20, W: 80, H: 60}, ClientRect: desktop.Rect{X: 20, Y: 40, W: 80, H: 40}, Visible: true}},
		procs:   []desktop.ProcessBasic{{PID: 100, ParentPID: 0, Name: "notepad.exe"}},
		details: map[int]desktop.ProcessDetail{100: {ExePath: exe, StartTimeMs: 1700000000000, SessionID: 1}},
		fg:      0x1234,
		origin:  desktop.Rect{X: 0, Y: 0, W: 200, H: 120},
		screen:  loopScreen(200, 120),
	}
	plat.topAt = func(x, y int) uint64 {
		if x >= 20 && x < 100 && y >= 40 && y < 80 {
			return 0x1234
		}
		return 0
	}
	svc, err := desktop.NewService(dcfg, desktop.Options{Platform: plat, Now: nowFn, Audit: desktop.NewAuditLog(dcfg.AuditFile)})
	if err != nil {
		t.Fatalf("desktop service: %v", err)
	}
	gate := newDesktopGateWithTerritory(dcfg, svc, cfg.TouchpointID, cfg.Skills.Shadow, nowFn, desktop.NewAuditLog(dcfg.AuditFile))
	gate.svc = svc
	kp, _ := sign.GenerateKeyPair()
	coreKP, _ := sign.GenerateKeyPair()
	st, err := OpenStore(filepath.Join(dir, "tp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tp := &Touchpoint{
		cfg: cfg, kp: kp, store: st, skills: NewSkillManager(kp, filepath.Join(dir, "store-skills")),
		now: nowFn, desktopGate: gate, loopBusy: map[string]bool{},
		internalTools: map[string]bool{},
	}
	tp.setCorePublicKey(coreKP.Public)
	return &loopFixture{t: tp, plat: plat, coreKP: coreKP, dir: dir, now: now, winID: desktop.FormatWindowID(0x1234)}
}

type scriptedLoopModel struct {
	replies []*desktop.LoopModelReply
	idx     int
	err     error
}

func (m *scriptedLoopModel) Propose(ctx context.Context, req desktop.LoopStepRequest) (*desktop.LoopModelReply, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.idx >= len(m.replies) {
		return m.replies[len(m.replies)-1], nil
	}
	r := m.replies[m.idx]
	m.idx++
	return r, nil
}

func loopReply(action, winID string, bbox [4]int, text string, conf float64) *desktop.LoopModelReply {
	return &desktop.LoopModelReply{
		RequestID: "lr-1", Kind: "proposal",
		UIUnderstanding: desktop.LoopUIUnderstanding{Known: true, Confidence: conf},
		Proposal: &desktop.LoopProposalAction{
			Action: action, Target: desktop.LoopProposalTarget{WindowID: winID, BBox: bbox},
			Text: text, ReasonCode: "model_step", Confidence: conf,
		},
		ModelID: "ui-navigator", ModelVersion: "1.0.0", ModelDigest: "sha256:" + strings.Repeat("b", 64),
	}
}

func fakeBoundedTool() *pb.ToolContract {
	return &pb.ToolContract{
		Name: "ui.input_text", Description: "input text into whitelisted window",
		InputSchema: `{"type":"object","required":["target_process","text"],"properties":{"target_process":{"type":"string"},"text":{"type":"string"}}}`, OutputSchema: "agentos.ui.input_text.result.v1",
		SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"desktop.input.click", "desktop.input.type"},
		Sensitivity: "S2", Idempotent: false, Rollback: "manual",
		ExecutionPolicy: &pb.ExecutionPolicy{
			ExecutionMode:  anchorloop.ExecutionModeBoundedLoop,
			EvidenceTypes:  []string{"masked_screenshot_sequence", "action_log", "selfcheck"},
			Postconditions: []string{"field_value_equals_text_digest"},
			AllowedActions: []string{"click", "type_text", "wait", "noop", "done"},
			ModelRef:       "ui-navigator@1.0.0#sha256:" + strings.Repeat("a", 64),
			Bounds:         anchorloop.BoundsToProto(anchorloop.DefaultBounds()),
			SamplingRate:   anchorloop.DefaultSamplingRateS2, S3Excluded: true,
		},
	}
}

func loopCommand(t *testing.T, text string) (*pb.Command, map[string]any, string) {
	t.Helper()
	args := map[string]any{"target_process": "notepad", "text": text}
	raw, _ := json.Marshal(args)
	digest, err := sign.DigestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	cmd := &pb.Command{
		CommandId: "cmd-1", TaskId: "task-1", RunId: "run-1", StepId: "step-2",
		Action: "write", Params: raw, IdempotencyKey: "idem-1", ToolName: "ui.input_text",
		SkillRef: "tp-loop/ui_input_text@1.0.0#sha256:" + strings.Repeat("c", 64),
		Approval: &pb.ApprovalCredential{ApprovalId: "apr-1"},
	}
	return cmd, args, digest
}

func (f *loopFixture) grantFor(t *testing.T, cmd *pb.Command, digest string, mut func(*pb.BoundedExecutionGrant)) *pb.BoundedExecutionGrant {
	t.Helper()
	nowMs := f.now.UnixMilli()
	g := &pb.BoundedExecutionGrant{
		GrantId: "bge-" + strings.Repeat("1", 12), TaskId: cmd.TaskId, RunId: cmd.RunId, StepId: cmd.StepId,
		ApprovalId: "apr-1", SkillRef: cmd.SkillRef, FunctionTool: cmd.ToolName,
		ParamsDigest: digest, IdempotencyKey: cmd.IdempotencyKey,
		AllowedProcesses: []*pb.BoundedProcess{{Id: "notepad"}},
		AllowedActions:   []string{"click", "type_text", "wait", "noop", "done"},
		MaxSteps:         6, MaxActions: 4, MaxChars: 2000, MaxRetries: 2,
		TimeBudgetMs: 20000, StepTimeoutMs: 1500, TtlMs: 120000,
		IssuedAtMs: nowMs, ExpiresAtMs: nowMs + 120000,
		EvidencePolicy: anchorloop.EvidencePolicyDefault, SamplingRate: 0.15,
		PolicyVersion: anchorloop.PolicyVersion, ExecutionMode: anchorloop.ExecutionModeBoundedLoop,
	}
	if mut != nil {
		mut(g)
	}
	if g.IssuedAtMs != 0 && g.ExpiresAtMs == nowMs {
		g.ExpiresAtMs = g.IssuedAtMs + g.TtlMs
	}
	if err := anchorloop.SignGrant(f.coreKP, g); err != nil {
		t.Fatal(err)
	}
	return g
}

func (f *loopFixture) runWithModel(model desktop.LoopModel, cmd *pb.Command, tool *pb.ToolContract, args map[string]any, digest string, grant *pb.BoundedExecutionGrant) loopRunResult {
	f.t.SetLoopModel(model)
	cmd.BoundedGrant = grant
	return f.t.executeBoundedLoop(context.Background(), cmd, tool, args, digest)
}

func TestBoundedLoopSuccessEvidenceAndGrantConsumed(t *testing.T) {
	f := newLoopFixture(t)
	cmd, args, digest := loopCommand(t, "Hello Dubhe Loop")
	grant := f.grantFor(t, cmd, digest, nil)
	text := "Hello Dubhe Loop"
	model := &scriptedLoopModel{replies: []*desktop.LoopModelReply{
		loopReply("click", f.winID, [4]int{5, 5, 20, 10}, "", 0.95),
		loopReply("type_text", f.winID, [4]int{5, 5, 20, 10}, text, 0.95),
		loopReply("done", f.winID, [4]int{0, 0, 1, 1}, "", 0.95),
	}}
	res := f.runWithModel(model, cmd, fakeBoundedTool(), args, digest, grant)
	if res.Decision != "allowed" || res.Outcome != "succeeded" || res.StopReason != anchorloop.StopDone {
		t.Fatalf("unexpected loop result: %+v", res)
	}
	if res.EvidenceID == "" || res.EvidenceDigest == "" || len(res.EvidenceSig) == 0 {
		t.Fatalf("missing evidence fields: %+v", res)
	}
	bundle, err := anchorloop.DecodeBundle(res.EvidenceJSON)
	if err != nil {
		t.Fatal(err)
	}
	if err := anchorloop.VerifyBundle(f.t.kp.Public, bundle); err != nil {
		t.Fatalf("evidence verify: %v", err)
	}
	if bundle.StopReason != anchorloop.StopDone || !bundle.SelfCheck.Passed || len(bundle.Actions) != 2 {
		t.Fatalf("bundle content unexpected: %+v", bundle)
	}
	if len(bundle.MaskedFrames) == 0 || len(bundle.MaskedFrames) > 12 {
		t.Fatalf("frames unexpected: %d", len(bundle.MaskedFrames))
	}
	if strings.Contains(res.EvidenceJSON, "Hello Dubhe Loop") || strings.Contains(res.ResultJSON, "Hello Dubhe Loop") {
		t.Fatalf("evidence leaked plaintext")
	}
	if len(f.plat.typed) != 1 || f.plat.typed[0] != "Hello Dubhe Loop" || f.plat.clicks != 1 {
		t.Fatalf("actions not injected correctly clicks=%d typed=%v", f.plat.clicks, f.plat.typed)
	}
	st, found, err := f.t.store.GetGrantState(grant.GrantId)
	if err != nil || !found || !st.Consumed || st.StopReason != anchorloop.StopDone || st.StepsUsed != 3 {
		t.Fatalf("grant state unexpected: found=%v err=%v st=%+v", found, err, st)
	}
	cmd2, args2, digest2 := loopCommand(t, "second")
	cmd2.IdempotencyKey = "idem-2"
	grant2 := f.grantFor(t, cmd2, digest2, func(g *pb.BoundedExecutionGrant) { g.GrantId = grant.GrantId })
	res2 := f.runWithModel(model, cmd2, fakeBoundedTool(), args2, digest2, grant2)
	if res2.Decision != "denied" || res2.Reason != anchorloop.ReasonGrantConsumed {
		t.Fatalf("consumed grant must be rejected: %+v", res2)
	}
}

func TestBoundedLoopFailClosedStops(t *testing.T) {
	cases := []struct {
		name   string
		model  func(f *loopFixture) desktop.LoopModel
		mutCfg func(f *loopFixture)
		mut    func(f *loopFixture, g *pb.BoundedExecutionGrant)
		args   func(f *loopFixture) (*pb.Command, map[string]any, string)
		want   string
		denied bool
	}{
		{name: "low_confidence", model: func(f *loopFixture) desktop.LoopModel {
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{loopReply("click", f.winID, [4]int{5, 5, 20, 10}, "", 0.4)}}
		}, want: anchorloop.StopLowConfidence},
		{name: "unknown_ui", model: func(f *loopFixture) desktop.LoopModel {
			r := loopReply("click", f.winID, [4]int{5, 5, 20, 10}, "", 0.95)
			r.UIUnderstanding.Known = false
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{r}}
		}, want: anchorloop.StopUnknownUI},
		{name: "invalid_action", model: func(f *loopFixture) desktop.LoopModel {
			r := loopReply("shell_exec", f.winID, [4]int{5, 5, 20, 10}, "", 0.95)
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{r}}
		}, want: anchorloop.StopInvalidProposal},
		{name: "invented_text", model: func(f *loopFixture) desktop.LoopModel {
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{loopReply("type_text", f.winID, [4]int{5, 5, 20, 10}, "other text", 0.95)}}
		}, want: anchorloop.StopTextForbidden},
		{name: "region_violation", model: func(f *loopFixture) desktop.LoopModel {
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{loopReply("click", f.winID, [4]int{70, 5, 20, 10}, "", 0.95)}}
		}, want: anchorloop.StopRegionViolation},
		{name: "model_error", model: func(f *loopFixture) desktop.LoopModel {
			return &scriptedLoopModel{err: errors.New("model crash")}
		}, want: anchorloop.StopModelError},
		{name: "local_estop", model: func(f *loopFixture) desktop.LoopModel {
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{loopReply("done", f.winID, [4]int{0, 0, 1, 1}, "", 0.95)}}
		}, mutCfg: func(f *loopFixture) {
			_ = os.WriteFile(f.t.cfg.Desktop.DesktopEstop.LatchFile, []byte("1"), 0o600)
		}, want: anchorloop.StopLocalEstop},
		{name: "max_steps", model: func(f *loopFixture) desktop.LoopModel {
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{loopReply("wait", f.winID, [4]int{0, 0, 1, 1}, "", 0.95)}}
		}, mut: func(f *loopFixture, g *pb.BoundedExecutionGrant) { g.MaxSteps = 2 }, want: anchorloop.StopMaxSteps},
		{name: "grant_expired", model: func(f *loopFixture) desktop.LoopModel {
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{loopReply("done", f.winID, [4]int{0, 0, 1, 1}, "", 0.95)}}
		}, mut: func(f *loopFixture, g *pb.BoundedExecutionGrant) {
			g.IssuedAtMs -= 200000
			g.ExpiresAtMs = g.IssuedAtMs + g.TtlMs
		}, want: anchorloop.ReasonGrantExpired, denied: true},
		{name: "grant_binding", model: func(f *loopFixture) desktop.LoopModel {
			return &scriptedLoopModel{replies: []*desktop.LoopModelReply{loopReply("done", f.winID, [4]int{0, 0, 1, 1}, "", 0.95)}}
		}, mut: func(f *loopFixture, g *pb.BoundedExecutionGrant) {
			g.ParamsDigest = "sha256:" + strings.Repeat("0", 64)
		},
			want: anchorloop.ReasonGrantBinding, denied: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoopFixture(t)
			if tc.mutCfg != nil {
				tc.mutCfg(f)
			}
			cmd, args, digest := loopCommand(t, "Hello Dubhe Loop")
			grant := f.grantFor(t, cmd, digest, func(g *pb.BoundedExecutionGrant) {
				if tc.mut != nil {
					tc.mut(f, g)
				}
			})
			if tc.mut != nil && tc.name == "grant_binding" {
				_ = anchorloop.SignGrant(f.coreKP, grant)
			}
			res := f.runWithModel(tc.model(f), cmd, fakeBoundedTool(), args, digest, grant)
			if tc.denied {
				if res.Decision != "denied" || res.Reason != tc.want {
					t.Fatalf("want denied %s got %+v", tc.want, res)
				}
				return
			}
			if res.Outcome != "failed" || res.Reason != tc.want || res.StopReason != tc.want {
				t.Fatalf("want stop %s got %+v", tc.want, res)
			}
			bundle, err := anchorloop.DecodeBundle(res.EvidenceJSON)
			if err != nil {
				t.Fatal(err)
			}
			if err := anchorloop.VerifyBundle(f.t.kp.Public, bundle); err != nil {
				t.Fatalf("evidence verify: %v", err)
			}
			if bundle.StopReason != tc.want {
				t.Fatalf("bundle stop %s want %s", bundle.StopReason, tc.want)
			}
		})
	}
}

func TestBoundedLoopS3ForbiddenAndBudgetPersistence(t *testing.T) {
	f := newLoopFixture(t)
	cmd, args, digest := loopCommand(t, "Hello")
	grant := f.grantFor(t, cmd, digest, nil)
	tool := fakeBoundedTool()
	tool.SideEffect = pb.ToolContract_IRREVERSIBLE_WRITE
	res := f.runWithModel(&scriptedLoopModel{}, cmd, tool, args, digest, grant)
	if res.Decision != "denied" || res.Reason != anchorloop.ReasonBoundedForbidden {
		t.Fatalf("S3 bounded must be forbidden: %+v", res)
	}
	f2 := newLoopFixture(t)
	cmd2, args2, digest2 := loopCommand(t, "Hello")
	grant2 := f2.grantFor(t, cmd2, digest2, func(g *pb.BoundedExecutionGrant) {
		g.GrantId = "bge-persisted"
		g.MaxSteps = 2
	})
	if err := f2.t.store.SaveGrantState(GrantState{GrantID: grant2.GrantId, TaskID: "task-1", StepID: "step-2", StepsUsed: 2}); err != nil {
		t.Fatal(err)
	}
	model := &scriptedLoopModel{replies: []*desktop.LoopModelReply{loopReply("wait", f2.winID, [4]int{0, 0, 1, 1}, "", 0.95)}}
	res2 := f2.runWithModel(model, cmd2, fakeBoundedTool(), args2, digest2, grant2)
	if res2.Outcome != "failed" || res2.StopReason != anchorloop.StopMaxSteps {
		t.Fatalf("persisted budget must not reset: %+v", res2)
	}
	st, _, _ := f2.t.store.GetGrantState(grant2.GrantId)
	if st.StepsUsed != 2 || !st.Consumed {
		t.Fatalf("persisted state unexpected: %+v", st)
	}
}

func TestBoundedLoopInternalPrimitiveNotExposed(t *testing.T) {
	f := newLoopFixture(t)
	f.t.manifestMu.Lock()
	f.t.tools = map[string]*pb.ToolContract{}
	f.t.internalTools = map[string]bool{"desktop.mouse_click": true}
	f.t.manifestMu.Unlock()
	nowMs := f.now.UnixMilli()
	tok := &pb.RequesterToken{
		TokenId: "tok-1", Sub: "requester", Act: CoreActor, DeptId: "it-ops",
		Scope: []string{"desktop.input.click"}, Audience: "tp-loop", IssuedAtMs: nowMs,
		ExpiresAtMs: nowMs + 60000, TaskId: "task-1", RunId: "run-1", MaxSensitivity: "S2",
	}
	if err := sign.SignToken(f.coreKP, tok); err != nil {
		t.Fatal(err)
	}
	cmd := &pb.Command{
		CommandId: "cmd-x", TaskId: "task-1", RunId: "run-1", StepId: "step-1", Action: "write",
		ToolName: "desktop.mouse_click", Params: []byte(`{"window_id":"win-0000000000001234","x":1,"y":1}`),
		IdempotencyKey: "idem-x", Requester: tok, SkillRef: "tp-loop/ui_input_text@1.0.0#sha256:abc",
	}
	r := f.t.pepExecute(context.Background(), cmd)
	if r.Decision != "denied" || r.Reason != anchorloop.ReasonToolNotExposed {
		t.Fatalf("direct primitive call must be tool_not_exposed: %+v", r)
	}
}

func TestLoopConfigDefaultsAndHardLimits(t *testing.T) {
	c := ExecutionLoopConfig{}
	c.applyDefaults()
	if c.Mode != anchorloop.ExecutionModeVerifyOnly || c.MaxSteps != 12 || c.MaxActions != 10 ||
		c.MaxChars != 2000 || c.MaxRetries != 2 || c.TimeBudgetMs != 20000 || c.StepTimeoutMs != 1500 ||
		c.Evidence.FramesMax != 12 || c.Evidence.FrameTTLMs != 5000 || c.LowConfidenceThreshold != 0.75 {
		t.Fatalf("defaults unexpected: %+v", c)
	}
	bad := c
	bad.Enabled = true
	bad.Mode = anchorloop.ExecutionModeBoundedLoop
	bad.ModelRef = "ui-navigator@1.0.0#sha256:" + strings.Repeat("a", 64)
	bad.MaxSteps = 31
	if err := bad.validate(); err == nil {
		t.Fatal("max_steps above hard cap must be rejected")
	}
}
