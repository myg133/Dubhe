package touchpoint

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "agentos/builtin/simcloudgroup"
	"agentos/shared/sign"
	"agentos/simcloud"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type simcloudBuiltinFixture struct {
	tp        *Touchpoint
	coreKP    *sign.KeyPair
	statePath string
	dataDir   string
	state     []simcloud.Instance
}

func newSimcloudBuiltinTouchpoint(t *testing.T, dataDir, statePath string) (*Touchpoint, *sign.KeyPair) {
	t.Helper()
	cfg := &Config{
		TouchpointID: "simcloud", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: dataDir, MCPTimeoutMs: 3000,
		Sources: []SourceConfig{{
			Source: "simcloud.inventory", Kind: SourceKindSimcloudInventory,
			SchemaID: "simcloud.inventory", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1", QuotaPerMin: 60,
		}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
		BuiltinTools: BuiltinToolsConfig{
			"simcloud": {
				Enabled: true, ReadOnly: boolPointer(false), WriteTools: []string{"instance_create", "instance_terminate"}, StateFile: statePath,
			},
		},
		ToolContracts: map[string]ToolContractConfig{
			"simcloud.instance_create": {
				Permissions: []string{"simcloud.instance.create"}, Sensitivity: "S1",
				Rollback: "terminate instance via instance.terminate or restore state snapshot", SideEffect: "reversible_write",
			},
			"simcloud.instance_list": {
				Permissions: []string{"simcloud.instance.read"}, Sensitivity: "S0", Rollback: "none", SideEffect: "read_only",
			},
			"simcloud.instance_terminate": {
				Permissions: []string{"simcloud.instance.terminate"}, Sensitivity: "S2",
				Rollback: "none (irreversible for simulated instance state)", SideEffect: "irreversible_write",
			},
		},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("simcloud builtin config validate: %v", err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatalf("new simcloud builtin touchpoint: %v", err)
	}
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tp.setCorePublicKey(coreKP.Public)
	if err := tp.BuildManifest(context.Background()); err != nil {
		_ = tp.Close()
		t.Fatalf("simcloud builtin manifest: %v", err)
	}
	return tp, coreKP
}

func newSimcloudBuiltinFixture(t *testing.T) *simcloudBuiltinFixture {
	t.Helper()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "simcloud-state.json")
	legacy, err := simcloud.New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	first, err := legacy.Create(simcloud.Spec{CPU: 2, MemoryGB: 4, Purpose: "migrated", Environment: "prod"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "anchor-data")
	tp, coreKP := newSimcloudBuiltinTouchpoint(t, dataDir, statePath)
	t.Cleanup(func() { _ = tp.Close() })
	return &simcloudBuiltinFixture{tp: tp, coreKP: coreKP, statePath: statePath, dataDir: dataDir, state: []simcloud.Instance{first}}
}

func (f *simcloudBuiltinFixture) stateInstances(t *testing.T) []simcloud.Instance {
	t.Helper()
	cloud, err := simcloud.New(f.statePath)
	if err != nil {
		t.Fatal(err)
	}
	list, err := cloud.List("")
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func simcloudWriteCommand(tool, idem string, raw []byte, approval *pb.ApprovalCredential, tok *pb.RequesterToken) *pb.Command {
	return &pb.Command{
		CommandId: "cmd-" + tool + "-" + idem, TaskId: "task-x", RunId: "run-1", StepId: "step-3",
		Action: "write", ToolName: tool, Params: raw, IdempotencyKey: idem,
		Requester: tok, Approval: approval, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
}

func simcloudReadCommand(tool string, raw []byte, tok *pb.RequesterToken) *pb.Command {
	return &pb.Command{
		CommandId: "cmd-read-" + tool, TaskId: "task-x", RunId: "run-1", StepId: "step-3",
		Action: "read", ToolName: tool, Params: raw, Requester: tok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
}

func simcloudReconcileCommand(idem string, tok *pb.RequesterToken) *pb.Command {
	raw, _ := json.Marshal(map[string]any{"idempotency_key": idem})
	return &pb.Command{
		CommandId: "cmd-rec-" + idem, TaskId: "task-x", RunId: "run-1", StepId: "step-3",
		Action: "reconcile", Params: raw, Requester: tok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
}

func TestSimcloudBuiltinManifestReadyzAndMigrationContinuity(t *testing.T) {
	f := newSimcloudBuiltinFixture(t)
	manifest := f.tp.ManifestSnapshot()
	if manifest == nil || len(manifest.Tools) != 3 {
		t.Fatalf("simcloud builtin manifest tools mismatch: %+v", manifest)
	}
	for _, c := range manifest.Tools {
		if c.McpServer != "simcloud" || c.McpToolName != c.Name || !strings.HasPrefix(c.Name, "simcloud.") {
			t.Fatalf("simcloud builtin contract source mismatch: %+v", c)
		}
	}
	if len(manifest.Events) != 1 || manifest.Events[0].Source != "simcloud.inventory" {
		t.Fatalf("simcloud in-anchor event source missing from manifest: %+v", manifest.Events)
	}
	f.tp.ch.mu.Lock()
	f.tp.ch.state = "active"
	f.tp.ch.mu.Unlock()
	code, checks := readyzCall(t, f.tp)
	if code != http.StatusOK || checks["mcp"] != "disabled" || checks["tools"] != "ok" || checks["storage"] != "ok" || checks["channel"] != "ok" {
		t.Fatalf("simcloud builtin readyz mismatch: code=%d checks=%v", code, checks)
	}

	listTok := makeToken(t, f.coreKP, "simcloud", []string{"simcloud.instance.read"}, "S0", time.Minute)
	r := f.tp.pepExecute(context.Background(), simcloudReadCommand("simcloud.instance_list", []byte(`{"status":""}`), listTok))
	verifyReceipt(t, f.tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || r.SideEffect {
		t.Fatalf("migrated list receipt mismatch: %+v", r)
	}
	var listRes map[string]any
	if err := json.Unmarshal([]byte(r.ResultJson), &listRes); err != nil {
		t.Fatalf("decode list result: %v (%s)", err, r.ResultJson)
	}
	if listRes["count"] != float64(1) || listRes["backend"] != simcloud.BackendStateFile {
		t.Fatalf("migrated list result mismatch: %+v", listRes)
	}
	items, _ := listRes["instances"].([]any)
	first := items[0].(map[string]any)
	if first["id"] != "simcloud-i-0001" || first["status"] != simcloud.StatusRunning || first["purpose"] != "migrated" || first["created_by"] != "alice" {
		t.Fatalf("migrated instance changed before anchor migration: %+v", first)
	}

	createParams := map[string]any{"cpu": float64(1), "memory_gb": float64(2), "purpose": "builtin", "environment": "dev", "actor": "anchor"}
	createRaw, _ := json.Marshal(createParams)
	createTok := makeToken(t, f.coreKP, "simcloud", []string{"simcloud.instance.create"}, "S1", time.Minute)
	noApproval := simcloudWriteCommand("simcloud.instance_create", "idem-create-1", createRaw, nil, createTok)
	r = f.tp.pepExecute(context.Background(), noApproval)
	if r.Decision != "needs_approval" || r.Reason != "approval_required" {
		t.Fatalf("simcloud create without approval must pause: %+v", r)
	}
	if got := f.stateInstances(t); len(got) != 1 {
		t.Fatalf("unapproved create must not change state: %+v", got)
	}
	createApproval := makeApproval(t, f.coreKP, "simcloud.instance_create", "idem-create-1", createRaw, []string{"approver-a"}, time.Minute)
	createCmd := simcloudWriteCommand("simcloud.instance_create", "idem-create-1", createRaw, createApproval, createTok)
	r = f.tp.pepExecute(context.Background(), createCmd)
	verifyReceipt(t, f.tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || !r.SideEffect || !strings.Contains(r.ResultJson, "simcloud-i-0002") {
		t.Fatalf("approved simcloud create mismatch: %+v", r)
	}
	if got := f.stateInstances(t); len(got) != 2 || got[1].ID != "simcloud-i-0002" || got[1].Status != simcloud.StatusRunning {
		t.Fatalf("created instance state/sequence mismatch: %+v", got)
	}
	replay := f.tp.pepExecute(context.Background(), createCmd)
	if replay.ReceiptId != r.ReceiptId || len(f.stateInstances(t)) != 2 {
		t.Fatalf("simcloud create retry must replay stored receipt: %+v", replay)
	}
	rec := f.tp.handleCommand(context.Background(), simcloudReconcileCommand("idem-create-1", createTok))
	if rec.Kind != "reconcile" || rec.ReconcileStatus != "executed" || rec.Outcome != "succeeded" {
		t.Fatalf("simcloud create reconcile mismatch: %+v", rec)
	}
	verifyReceipt(t, f.tp, rec)

	termTok := makeToken(t, f.coreKP, "simcloud", []string{"simcloud.instance.terminate"}, "S2", time.Minute)
	termParams := map[string]any{"instance_id": "simcloud-i-0001", "confirm": true, "reason": "migration drill", "actor": "anchor"}
	termRaw, _ := json.Marshal(termParams)
	oneApproval := makeApproval(t, f.coreKP, "simcloud.instance_terminate", "idem-term-1", termRaw, []string{"approver-a"}, time.Minute)
	r = f.tp.pepExecute(context.Background(), simcloudWriteCommand("simcloud.instance_terminate", "idem-term-1", termRaw, oneApproval, termTok))
	if r.Decision != "denied" || r.Reason != "approval_insufficient_approvers" {
		t.Fatalf("irreversible terminate must require two approvers: %+v", r)
	}
	twoApproval := makeApproval(t, f.coreKP, "simcloud.instance_terminate", "idem-term-1", termRaw, []string{"approver-a", "approver-b"}, time.Minute)
	termCmd := simcloudWriteCommand("simcloud.instance_terminate", "idem-term-1", termRaw, twoApproval, termTok)
	r = f.tp.pepExecute(context.Background(), termCmd)
	verifyReceipt(t, f.tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || !r.SideEffect {
		t.Fatalf("approved simcloud terminate mismatch: %+v", r)
	}
	gotState := f.stateInstances(t)
	if len(gotState) != 2 || gotState[0].ID != "simcloud-i-0001" || gotState[0].Status != simcloud.StatusTerminated || gotState[1].Status != simcloud.StatusRunning {
		t.Fatalf("terminated state mismatch: %+v", gotState)
	}
	rec = f.tp.handleCommand(context.Background(), simcloudReconcileCommand("idem-term-1", termTok))
	if rec.Kind != "reconcile" || rec.ReconcileStatus != "executed" || rec.Outcome != "succeeded" {
		t.Fatalf("simcloud terminate reconcile mismatch: %+v", rec)
	}

	falseParams := map[string]any{"instance_id": "simcloud-i-0002", "confirm": false}
	falseRaw, _ := json.Marshal(falseParams)
	falseApproval := makeApproval(t, f.coreKP, "simcloud.instance_terminate", "idem-term-false", falseRaw, []string{"approver-a", "approver-b"}, time.Minute)
	r = f.tp.pepExecute(context.Background(), simcloudWriteCommand("simcloud.instance_terminate", "idem-term-false", falseRaw, falseApproval, termTok))
	if r.Outcome != "failed" || !strings.Contains(r.Reason, "strong_confirmation_required") {
		t.Fatalf("confirm=false must fail with strong confirmation error: %+v", r)
	}
	if got := f.stateInstances(t); got[1].Status != simcloud.StatusRunning {
		t.Fatalf("confirm=false must not terminate instance: %+v", got)
	}

	_ = f.tp.Close()
	tp2, coreKP2 := newSimcloudBuiltinTouchpoint(t, f.dataDir, f.statePath)
	t.Cleanup(func() { _ = tp2.Close() })
	listTok2 := makeToken(t, coreKP2, "simcloud", []string{"simcloud.instance.read"}, "S0", time.Minute)
	r = tp2.pepExecute(context.Background(), simcloudReadCommand("simcloud.instance_list", []byte(`{"status":""}`), listTok2))
	verifyReceipt(t, tp2, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" {
		t.Fatalf("list after restart must succeed: %+v", r)
	}
	var restarted map[string]any
	if err := json.Unmarshal([]byte(r.ResultJson), &restarted); err != nil {
		t.Fatal(err)
	}
	if restarted["count"] != float64(2) {
		t.Fatalf("state continuity across restart broken: %+v", restarted)
	}
	items, _ = restarted["instances"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["status"] != simcloud.StatusTerminated || items[1].(map[string]any)["status"] != simcloud.StatusRunning {
		t.Fatalf("instance statuses changed across restart: %+v", items)
	}
}

func TestSimcloudInventoryEventSourceAndCrashReplay(t *testing.T) {
	f := newSimcloudBuiltinFixture(t)
	src := SourceConfig{
		Source: "simcloud.inventory", Kind: SourceKindSimcloudInventory,
		SchemaID: "simcloud.inventory", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1", QuotaPerMin: 60,
	}
	f.tp.pollSimcloudInventorySource(context.Background(), src)
	events, err := f.tp.store.UnackedEvents()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Source != "simcloud.inventory" || events[0].EventType != EventTypeSimcloudInventoryChanged {
		t.Fatalf("simcloud inventory event missing: %+v", events)
	}
	var payload map[string]any
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["instance_count"] != float64(1) || payload["running"] != float64(1) || payload["terminated"] != float64(0) || !strings.HasPrefix(payload["inventory_digest"].(string), "sha256:") {
		t.Fatalf("simcloud inventory event payload mismatch: %+v", payload)
	}
	f.tp.pollSimcloudInventorySource(context.Background(), src)
	events, _ = f.tp.store.UnackedEvents()
	if len(events) != 1 {
		t.Fatalf("unchanged inventory must not emit duplicate event: %d", len(events))
	}
	createRaw, _ := json.Marshal(map[string]any{"cpu": float64(1), "memory_gb": float64(1), "purpose": "event", "environment": "test"})
	tok := makeToken(t, f.coreKP, "simcloud", []string{"simcloud.instance.create"}, "S1", time.Minute)
	approval := makeApproval(t, f.coreKP, "simcloud.instance_create", "idem-evt", createRaw, []string{"approver-a"}, time.Minute)
	r := f.tp.pepExecute(context.Background(), simcloudWriteCommand("simcloud.instance_create", "idem-evt", createRaw, approval, tok))
	if r.Outcome != "succeeded" {
		t.Fatalf("create for event test failed: %+v", r)
	}
	f.tp.pollSimcloudInventorySource(context.Background(), src)
	events, _ = f.tp.store.UnackedEvents()
	if len(events) != 2 {
		t.Fatalf("inventory change must emit second event: %d", len(events))
	}
	var payload2 map[string]any
	_ = json.Unmarshal(events[1].Payload, &payload2)
	if payload2["instance_count"] != float64(2) || payload2["inventory_digest"] == payload["inventory_digest"] {
		t.Fatalf("second inventory event payload mismatch: %+v", payload2)
	}

	crashParams := map[string]any{"cpu": float64(1), "memory_gb": float64(1), "purpose": "crash", "environment": "test"}
	crashRaw, _ := json.Marshal(crashParams)
	digest, err := sign.DigestJSON(crashRaw)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tp.store.SaveIdem("idem-crash", &IdemRecord{ArgsDigest: digest, Outcome: "in_progress", CreatedAtMs: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	crashed := simcloudWriteCommand("simcloud.instance_create", "idem-crash", crashRaw, nil, tok)
	r = f.tp.pepExecute(context.Background(), crashed)
	if r.Decision != "allowed" || r.Outcome != "unknown" || r.Reason != "in_progress" {
		t.Fatalf("in_progress placeholder must block duplicate execution: %+v", r)
	}
	if got := f.stateInstances(t); len(got) != 2 {
		t.Fatalf("in_progress replay must not execute write: %+v", got)
	}
	rec := f.tp.handleCommand(context.Background(), simcloudReconcileCommand("idem-crash", tok))
	if rec.Kind != "reconcile" || rec.ReconcileStatus != "in_progress" || rec.Outcome != "unknown" {
		t.Fatalf("reconcile must report in_progress for crash placeholder: %+v", rec)
	}
	verifyReceipt(t, f.tp, rec)
}

func TestSimcloudBuiltinConfigValidation(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	cfg := &Config{
		TouchpointID: "simcloud", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: t.TempDir(),
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "simcloud.inventory", Kind: SourceKindSimcloudInventory}},
		BuiltinTools: BuiltinToolsConfig{
			"simcloud": {Enabled: true, ReadOnly: boolPointer(false), WriteTools: []string{"instance_create"}, StateFile: statePath},
		},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid simcloud builtin config rejected: %v", err)
	}
	noWriteList := &Config{
		TouchpointID: "simcloud", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: t.TempDir(),
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "simcloud.inventory", Kind: SourceKindSimcloudInventory}},
		BuiltinTools: BuiltinToolsConfig{
			"simcloud": {Enabled: true, ReadOnly: boolPointer(false), StateFile: statePath},
		},
	}
	noWriteList.ApplyDefaults()
	if err := noWriteList.Validate(); err == nil || !strings.Contains(err.Error(), "requires write_tools") {
		t.Fatalf("read_only=false without write_tools must fail: %v", err)
	}
	disabledSource := &Config{
		TouchpointID: "simcloud", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "simcloud.inventory", Kind: SourceKindSimcloudInventory}},
	}
	disabledSource.ApplyDefaults()
	if err := disabledSource.Validate(); err == nil || !strings.Contains(err.Error(), "builtin_tools.simcloud.enabled") {
		t.Fatalf("simcloud-inventory-poll requires enabled simcloud group: %v", err)
	}
	corruptPath := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(corruptPath, []byte(`{"seq":`), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := &Config{
		TouchpointID: "simcloud", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: t.TempDir(),
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "simcloud.inventory", Kind: SourceKindSimcloudInventory}},
		BuiltinTools: BuiltinToolsConfig{
			"simcloud": {Enabled: true, StateFile: corruptPath},
		},
	}
	corrupt.ApplyDefaults()
	if err := corrupt.Validate(); err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") {
		t.Fatalf("corrupt simcloud state file must fail startup validation: %v", err)
	}
}
