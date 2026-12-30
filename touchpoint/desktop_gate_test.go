package touchpoint

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/desktop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type fakeTerritory struct {
	err   error
	calls int
	tool  string
	args  map[string]any
}

func (f *fakeTerritory) Precheck(tool string, rawArgs map[string]any) error {
	f.calls++
	f.tool = tool
	f.args = rawArgs
	return f.err
}

func gateFixture(t *testing.T, shadow map[string]ShadowConfig, perMinute int) (*desktopGate, *fakeTerritory, string, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := desktop.Config{
		Enabled: true,
		AllowedProcesses: []desktop.AllowedProcess{{
			ID: "notepad", ExePath: `C:\Windows\System32\notepad.exe`, SHA256: "sha256:" + strings.Repeat("a", 64),
		}},
		RegionLock:     desktop.RegionLockConfig{Mode: "window"},
		Screenshot:     desktop.ScreenshotConfig{OutsidePolicy: "mosaic", MaskStrength: 16, TempTTLMs: 5000, MaxPixels: 1920, OutputDir: filepath.Join(dir, "shots")},
		LocalRateLimit: desktop.LocalRateLimitConfig{PerMinute: perMinute, MaxConcurrent: 1},
		DesktopEstop:   desktop.DesktopEstopConfig{LatchFile: filepath.Join(dir, "estop.latch")},
		AuditFile:      filepath.Join(dir, "desktop-audit.jsonl"),
	}
	ft := &fakeTerritory{}
	now := func() time.Time { return time.UnixMilli(1700000100000) }
	g := newDesktopGateWithTerritory(cfg, ft, "win10-host", shadow, now, desktop.NewAuditLog(cfg.AuditFile))
	return g, ft, cfg.DesktopEstop.LatchFile, cfg.AuditFile
}

func testCommand(tool, skillRef string, params string) (*pb.Command, *pb.ToolContract) {
	se := pb.ToolContract_READ_ONLY
	if tool == "desktop.mouse_click" || tool == "desktop.type_text" {
		se = pb.ToolContract_REVERSIBLE_WRITE
	}
	return &pb.Command{
		CommandId: "cmd-1", TaskId: "task-1", RunId: "run-1", StepId: "step-2",
		ToolName: tool, Params: []byte(params), SkillRef: skillRef, IdempotencyKey: "idem-1",
	}, &pb.ToolContract{Name: tool, SideEffect: se}
}

func TestDesktopGateShadowMode(t *testing.T) {
	g, ft, _, audit := gateFixture(t, map[string]ShadowConfig{"desktop_input": {Stage: desktop.ShadowStageShadowRead}}, 30)
	cmd, tool := testCommand("desktop.mouse_click", "win10-host/desktop_input@1.0.0#sha256:abc", `{"window_id":"win-0000000000001234","x":5,"y":5}`)
	reason, ok := g.Check(cmd, tool, "sha256:args")
	if ok || reason != desktop.ReasonShadowModeReadOnly {
		t.Fatalf("shadow_read must deny write: ok=%v reason=%s", ok, reason)
	}
	if ft.calls != 0 {
		t.Fatal("shadow denial must not reach territory precheck")
	}
	readCmd, readTool := testCommand("desktop.window_list", "win10-host/desktop_sense@1.0.0#sha256:abc", `{}`)
	if _, ok := g.Check(readCmd, readTool, "sha256:args"); !ok {
		t.Fatal("read-only tool must pass in shadow_read")
	}
	raw, err := os.ReadFile(audit)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 audit lines, got %d: %s", len(lines), string(raw))
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["tool"] != "desktop.mouse_click" || rec["decision"] != "denied" || rec["reason"] != desktop.ReasonShadowModeReadOnly {
		t.Fatalf("audit record wrong: %v", rec)
	}
}

func TestDesktopGateApprovalGatedTerritoryAndAudit(t *testing.T) {
	g, ft, _, audit := gateFixture(t, map[string]ShadowConfig{"desktop_input": {Stage: desktop.ShadowStageApprovalGated}}, 30)
	cmd, tool := testCommand("desktop.type_text", "win10-host/desktop_input@1.0.0#sha256:abc", `{"window_id":"win-0000000000001234","text":"Hello Dubhe"}`)
	if reason, ok := g.Check(cmd, tool, "sha256:args"); !ok {
		t.Fatalf("approval_gated write must pass precheck: %s", reason)
	}
	if ft.calls != 1 || ft.tool != "desktop.type_text" || ft.args["text"] != "Hello Dubhe" {
		t.Fatalf("territory precheck not called with args: %+v", ft)
	}
	ft.err = desktop.Err(desktop.ReasonProcessNotAllowed, "")
	edge := `{"window_id":"win-0000000000009999","x":1,"y":1}`
	cmd2, tool2 := testCommand("desktop.mouse_click", "win10-host/desktop_input@1.0.0#sha256:abc", edge)
	reason, ok := g.Check(cmd2, tool2, "sha256:args2")
	if ok || reason != desktop.ReasonProcessNotAllowed {
		t.Fatalf("territory denial not propagated: ok=%v reason=%s", ok, reason)
	}
	raw, _ := os.ReadFile(audit)
	if strings.Contains(string(raw), "Hello Dubhe") {
		t.Fatalf("audit leaked raw text: %s", string(raw))
	}
	if !strings.Contains(string(raw), `"window_id":"win-0000000000009999"`) {
		t.Fatalf("audit missing window id: %s", string(raw))
	}
}

func TestDesktopGateEstopAndRateLimitAndAuditFailClosed(t *testing.T) {
	g, ft, latch, _ := gateFixture(t, map[string]ShadowConfig{"desktop_input": {Stage: desktop.ShadowStageActive}}, 1)
	if err := os.WriteFile(latch, []byte("engaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, tool := testCommand("desktop.window_list", "win10-host/desktop_sense@1.0.0#sha256:abc", `{}`)
	if reason, ok := g.Check(cmd, tool, "sha256:a"); ok || reason != desktop.ReasonLocalEstop {
		t.Fatalf("estop must deny: ok=%v reason=%s", ok, reason)
	}
	if ft.calls != 0 {
		t.Fatal("estop must short-circuit before territory")
	}
	_ = os.Remove(latch)
	if _, ok := g.Check(cmd, tool, "sha256:a"); !ok {
		t.Fatal("first call after release must pass")
	}
	if reason, ok := g.Check(cmd, tool, "sha256:a"); ok || reason != desktop.ReasonLocalRateLimited {
		t.Fatalf("second call must hit local rate limit: ok=%v reason=%s", ok, reason)
	}
	if ft.calls != 1 {
		t.Fatalf("rate limited call must not reach territory: %d", ft.calls)
	}
	g.audit = desktop.NewAuditLog(filepath.Join(t.TempDir(), "missing-dir-as-file"))
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.audit = desktop.NewAuditLog(filepath.Join(blocker, "audit.jsonl"))
	g.limiter = desktop.NewRateLimiter(10)
	if reason, ok := g.Check(cmd, tool, "sha256:a"); ok || reason != desktop.ReasonLocalAuditFailed {
		t.Fatalf("audit write failure must fail closed: ok=%v reason=%s", ok, reason)
	}
}

func TestDesktopGateInvalidArgsAndUnknownSkill(t *testing.T) {
	g, ft, _, _ := gateFixture(t, nil, 30)
	cmd, tool := testCommand("desktop.mouse_click", "win10-host/desktop_input@1.0.0#sha256:abc", `{"window_id":"win-0000000000001234"}`)
	if reason, ok := g.Check(cmd, tool, "sha256:a"); ok || reason != desktop.ReasonShadowModeReadOnly {
		t.Fatalf("write without shadow entry must fail closed: ok=%v reason=%s", ok, reason)
	}
	ft.err = errors.New("boom")
	g2, _, _, _ := gateFixture(t, map[string]ShadowConfig{"desktop_input": {Stage: desktop.ShadowStageActive}}, 30)
	bad, bt := testCommand("desktop.mouse_click", "win10-host/desktop_input@1.0.0#sha256:abc", `not-json`)
	if reason, ok := g2.Check(bad, bt, "sha256:a"); ok || reason != desktop.ReasonInvalidParams {
		t.Fatalf("invalid params must deny: ok=%v reason=%s", ok, reason)
	}
}

func TestSkillIDFromRef(t *testing.T) {
	cases := map[string]string{
		"win10-host/desktop_input@1.0.0#sha256:abc": "desktop_input",
		"desktop_input":                    "desktop_input",
		"win10-host/instance.create@1.0.0": "instance.create",
		"":                                 "",
	}
	for in, want := range cases {
		if got := skillIDFromRef(in); got != want {
			t.Fatalf("skillIDFromRef(%q)=%q want %q", in, got, want)
		}
	}
}
