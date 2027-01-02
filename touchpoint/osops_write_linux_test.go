package touchpoint

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/osops"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func newOSOpsWriteTouchpoint(t *testing.T, dataDir string, readOnly bool, writeTools []string, runner osops.Runner) (*Touchpoint, *fakeOSSystem, *sign.KeyPair, *Config) {
	t.Helper()
	group := BuiltinToolGroupConfig{
		Enabled: true, ReadOnly: boolPointer(readOnly), WriteTools: writeTools,
		AllowedUnits: []string{"cron.service"}, AllowedRestartUnits: []string{"cron.service"},
	}
	cfg := &Config{
		TouchpointID: "tp-osops-write", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: dataDir, MCPTimeoutMs: 3000,
		Sources:      []SourceConfig{{Source: "cron", Kind: "none"}},
		Transport:    TransportConfig{Mode: "dev_plaintext"},
		BuiltinTools: BuiltinToolsConfig{"osops": group},
		ToolContracts: map[string]ToolContractConfig{
			"osops.restart_unit": {
				Permissions: []string{"osops.restart"}, Sensitivity: "S1", Rollback: "none",
				SideEffect: "reversible_write", Idempotent: boolPointer(true), ToolVersion: "1.0.0", Tags: []string{"os", "systemd", "write"},
			},
		},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("osops write config validate: %v", err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatalf("new osops write touchpoint: %v", err)
	}
	sys := newFakeOSSystem()
	sys.setUnit("cron.service", "loaded", "active", "running")
	tp.osSystem = sys
	if runner != nil {
		tp.SetOSRunner(runner)
	} else {
		tp.SetOSRunner(func(ctx context.Context, name string, args ...string) osops.CommandResult {
			return osops.CommandResult{ExitCode: 1, Stderr: "unexpected subprocess invocation in test"}
		})
	}
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tp.setCorePublicKey(coreKP.Public)
	if err := tp.BuildManifest(context.Background()); err != nil {
		_ = tp.Close()
		t.Fatalf("osops write manifest: %v", err)
	}
	return tp, sys, coreKP, cfg
}

func TestOSOpsWritePEPApprovalIdempotencyAuditReconcile(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "anchor-data")
	var calls [][]string
	runner := func(ctx context.Context, name string, args ...string) osops.CommandResult {
		calls = append(calls, append([]string{name}, args...))
		return osops.CommandResult{}
	}
	tp, _, coreKP, cfg := newOSOpsWriteTouchpoint(t, dataDir, false, []string{"osops.restart_unit"}, runner)
	manifest := tp.ManifestSnapshot()
	if manifest == nil || len(manifest.Tools) != 8 {
		t.Fatalf("osops write manifest must include 7 read-only + restart_unit: %+v", manifest)
	}
	foundRestart := false
	for _, c := range manifest.Tools {
		if c.Name == "osops.restart_unit" {
			foundRestart = true
			if c.McpServer != "osops" || c.SideEffect != pb.ToolContract_REVERSIBLE_WRITE || c.Sensitivity != "S1" || !c.Idempotent {
				t.Fatalf("osops.restart_unit contract mismatch: %+v", c)
			}
		}
	}
	if !foundRestart {
		t.Fatal("osops.restart_unit missing from manifest")
	}
	params := map[string]any{"unit": "cron.service", "idempotency_key": "tool-idem-1"}
	raw, _ := json.Marshal(params)
	tok := makeToken(t, coreKP, "tp-osops-write", []string{"osops.restart"}, "S1", time.Minute)
	noApproval := &pb.Command{
		CommandId: "cmd-restart-0", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
		ToolName: "osops.restart_unit", Params: raw, IdempotencyKey: "pep-idem-1",
		Requester: tok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	r := tp.pepExecute(context.Background(), noApproval)
	if r.Decision != "needs_approval" || r.Reason != "approval_required" || len(calls) != 0 {
		t.Fatalf("osops write without approval must not run subprocess: %+v calls=%d", r, len(calls))
	}
	approval := makeApproval(t, coreKP, "osops.restart_unit", "pep-idem-1", raw, []string{"approver-a"}, time.Minute)
	cmd := &pb.Command{
		CommandId: "cmd-restart-1", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
		ToolName: "osops.restart_unit", Params: raw, IdempotencyKey: "pep-idem-1",
		Requester: tok, Approval: approval, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	r = tp.pepExecute(context.Background(), cmd)
	verifyReceipt(t, tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || !r.SideEffect || len(calls) != 1 {
		t.Fatalf("approved osops restart mismatch: %+v calls=%d", r, len(calls))
	}
	wantArgv := strings.Join([]string{osops.PathSudo, "-n", osops.PathSystemctl, "restart", "cron.service"}, " ")
	if strings.Join(calls[0], " ") != wantArgv {
		t.Fatalf("restart argv mismatch: %v want %s", calls[0], wantArgv)
	}
	if !strings.Contains(r.ResultJson, `"restarted":true`) || !strings.Contains(r.ResultJson, `"replayed":false`) {
		t.Fatalf("restart result mismatch: %s", r.ResultJson)
	}
	replay := tp.pepExecute(context.Background(), cmd)
	if replay.ReceiptId != r.ReceiptId || len(calls) != 1 {
		t.Fatalf("PEP idempotent replay must not rerun: %+v calls=%d", replay, len(calls))
	}
	rec := tp.handleCommand(context.Background(), &pb.Command{
		CommandId: "cmd-restart-rec", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "reconcile",
		Params: []byte(`{"idempotency_key":"pep-idem-1"}`), Requester: tok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	})
	if rec.Kind != "reconcile" || rec.ReconcileStatus != "executed" || rec.Outcome != "succeeded" {
		t.Fatalf("osops restart reconcile mismatch: %+v", rec)
	}
	_ = tp.Close()

	var calls2 [][]string
	runner2 := func(ctx context.Context, name string, args ...string) osops.CommandResult {
		calls2 = append(calls2, append([]string{name}, args...))
		return osops.CommandResult{}
	}
	tp2, _, coreKP2, _ := newOSOpsWriteTouchpoint(t, dataDir, false, []string{"osops.restart_unit"}, runner2)
	t.Cleanup(func() { _ = tp2.Close() })
	tok2 := makeToken(t, coreKP2, "tp-osops-write", []string{"osops.restart"}, "S1", time.Minute)
	approval2 := makeApproval(t, coreKP2, "osops.restart_unit", "pep-idem-2", raw, []string{"approver-a"}, time.Minute)
	cmd2 := &pb.Command{
		CommandId: "cmd-restart-2", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
		ToolName: "osops.restart_unit", Params: raw, IdempotencyKey: "pep-idem-2",
		Requester: tok2, Approval: approval2, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	r2 := tp2.pepExecute(context.Background(), cmd2)
	verifyReceipt(t, tp2, r2)
	if r2.Decision != "allowed" || r2.Outcome != "succeeded" || len(calls2) != 0 || !strings.Contains(r2.ResultJson, `"replayed":true`) {
		t.Fatalf("persistent tool idempotency must replay across anchor restart: %+v calls=%d", r2, len(calls2))
	}
	_ = cfg
}

func TestOSOpsReadOnlyManifestHidesRestartUnit(t *testing.T) {
	tp, _, coreKP, _ := newOSOpsWriteTouchpoint(t, filepath.Join(t.TempDir(), "ro"), true, nil, nil)
	t.Cleanup(func() { _ = tp.Close() })
	manifest := tp.ManifestSnapshot()
	if manifest == nil || len(manifest.Tools) != 7 {
		t.Fatalf("read-only osops manifest must contain 7 tools: %+v", manifest)
	}
	for _, c := range manifest.Tools {
		if c.Name == "osops.restart_unit" {
			t.Fatal("restart_unit must not appear in read-only manifest")
		}
	}
	tok := makeToken(t, coreKP, "tp-osops-write", []string{"osops.restart"}, "S1", time.Minute)
	cmd := &pb.Command{
		CommandId: "cmd-hidden", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
		ToolName: "osops.restart_unit", Params: []byte(`{"unit":"cron.service"}`), IdempotencyKey: "pep-hidden",
		Requester: tok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	r := tp.pepExecute(context.Background(), cmd)
	if r.Decision != "denied" || r.Reason != "unknown_tool" {
		t.Fatalf("hidden restart_unit must return unknown_tool: %+v", r)
	}
}
