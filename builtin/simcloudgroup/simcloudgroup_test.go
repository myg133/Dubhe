package simcloudgroup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentos/builtin"
	"agentos/simcloud"
	simcloudmcpserver "agentos/simcloud/mcpserver"
	"agentos/tool"
)

func TestSimcloudGroupValidationAndSelection(t *testing.T) {
	cfg := builtin.GroupConfig{Enabled: true, ReadOnly: true}
	if err := validate(cfg); err != nil {
		t.Fatalf("read-only simcloud group must validate: %v", err)
	}
	if err := validate(builtin.GroupConfig{Enabled: true, ReadOnly: false}); err == nil {
		t.Fatal("read_only=false without write_tools must fail")
	}
	if err := validate(builtin.GroupConfig{Enabled: true, ReadOnly: true, WriteTools: []string{"instance_create"}}); err == nil {
		t.Fatal("write_tools with read_only=true must fail")
	}
	if err := validate(builtin.GroupConfig{Enabled: true, ReadOnly: false, WriteTools: []string{"instance_delete"}}); err == nil {
		t.Fatal("unknown simcloud write tool must fail")
	}
	if err := validate(builtin.GroupConfig{Enabled: true, ReadOnly: false, WriteTools: []string{"instance_create", "simcloud.instance_create"}}); err == nil {
		t.Fatal("duplicate normalized write tool must fail")
	}
	statePath := filepath.Join(t.TempDir(), "bad-state.json")
	if err := os.WriteFile(statePath, []byte(`{"seq":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validate(builtin.GroupConfig{Enabled: true, ReadOnly: true, StateFile: statePath}); err == nil {
		t.Fatal("corrupt state file must fail validation explicitly")
	}
	entries, err := build(builtin.GroupConfig{Enabled: true, ReadOnly: true, RuntimeKey: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "simcloud.instance_list" {
		t.Fatalf("default read-only simcloud group must expose only instance_list: %+v", entries)
	}
	entries, err = build(builtin.GroupConfig{
		Enabled: true, ReadOnly: false, WriteTools: []string{"instance_create"}, RuntimeKey: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("instance_create selection must expose 2 tools, got %d", len(entries))
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name] = true
		if e.Source.Kind != tool.SourceBuiltin || e.Source.Name != tool.SourceNameSimcloud || e.Source.MCPServer() != "simcloud" {
			t.Fatalf("simcloud source mismatch: %+v", e)
		}
	}
	if !names["simcloud.instance_create"] || !names["simcloud.instance_list"] || names["simcloud.instance_terminate"] {
		t.Fatalf("simcloud write selection mismatch: %+v", names)
	}
	all, err := build(builtin.GroupConfig{
		Enabled: true, ReadOnly: false, WriteTools: []string{"instance_create", "instance_terminate"}, RuntimeKey: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("full simcloud group must expose 3 tools, got %d", len(all))
	}
	legacy := simcloudmcpserver.New(nil).Tools()
	legacyByName := map[string]simcloudmcpserver.Tool{}
	for _, lt := range legacy {
		legacyByName[lt.Name] = lt
	}
	for _, e := range all {
		lt, ok := legacyByName[e.Name]
		if !ok || e.Description != lt.Description {
			t.Fatalf("simcloud builtin tool %s mismatch legacy description/source", e.Name)
		}
		var got any
		if err := json.Unmarshal([]byte(e.InputSchema), &got); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(lt.InputSchema)
		var want any
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("simcloud builtin tool %s schema differs from legacy MCP: %s", e.Name, e.InputSchema)
		}
		switch e.Name {
		case "simcloud.instance_create":
			if e.SideEffect != tool.SideEffectReversibleWrite || e.Sensitivity != "S1" || !e.Idempotent {
				t.Fatalf("instance_create contract mismatch: %+v", e)
			}
		case "simcloud.instance_list":
			if e.SideEffect != tool.SideEffectReadOnly || e.Sensitivity != "S0" || !e.Idempotent {
				t.Fatalf("instance_list contract mismatch: %+v", e)
			}
		case "simcloud.instance_terminate":
			if e.SideEffect != tool.SideEffectIrreversibleWrite || e.Sensitivity != "S2" || !e.Idempotent {
				t.Fatalf("instance_terminate contract mismatch: %+v", e)
			}
		}
	}
}

func invokeMap(t *testing.T, e tool.Entry, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	res, err := e.Handler(context.Background(), tool.Request{ToolName: e.Name, Args: args})
	if err != nil {
		t.Fatalf("handler %s error: %v", e.Name, err)
	}
	sc, _ := res.StructuredContent.(map[string]any)
	return sc, res.IsError, res.RawText()
}

func TestSimcloudBuiltinStateContinuityAndInventorySnapshot(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	legacy, err := simcloud.New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	first, err := legacy.Create(simcloud.Spec{CPU: 2, MemoryGB: 4, Purpose: "migrated", Environment: "prod"}, "legacy-actor")
	if err != nil {
		t.Fatal(err)
	}
	runtimeKey := filepath.Join(dir, "anchor-data")
	entries, err := build(builtin.GroupConfig{
		Enabled: true, ReadOnly: false, WriteTools: []string{"instance_create", "instance_terminate"},
		StateFile: statePath, RuntimeKey: runtimeKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]tool.Entry{}
	for _, e := range entries {
		byName[e.Name] = e
	}
	listRes, isErr, text := invokeMap(t, byName["simcloud.instance_list"], map[string]any{})
	if isErr || listRes["count"] != float64(1) {
		t.Fatalf("builtin list must preserve migrated state: isErr=%v text=%s res=%+v", isErr, text, listRes)
	}
	instances, _ := listRes["instances"].([]any)
	if len(instances) != 1 {
		t.Fatalf("migrated instance missing: %+v", listRes)
	}
	got := instances[0].(map[string]any)
	if got["id"] != first.ID || got["status"] != simcloud.StatusRunning || got["purpose"] != "migrated" || got["created_by"] != "legacy-actor" {
		t.Fatalf("migrated instance fields changed: %+v want %+v", got, first)
	}
	createRes, isErr, text := invokeMap(t, byName["simcloud.instance_create"], map[string]any{
		"cpu": float64(1), "memory_gb": float64(2), "purpose": "builtin", "environment": "dev", "actor": "anchor",
	})
	if isErr {
		t.Fatalf("builtin create failed: %s", text)
	}
	created, _ := createRes["instance"].(map[string]any)
	if created["id"] != "simcloud-i-0002" || createRes["backend"] != simcloud.BackendStateFile {
		t.Fatalf("builtin create must continue sequence without duplicate IDs: %+v", createRes)
	}
	snap, err := inventorySnapshot(cloudForMust(t, runtimeKey, statePath))
	if err != nil {
		t.Fatal(err)
	}
	if snap.InstanceCount != 2 || snap.Running != 2 || snap.Terminated != 0 || !strings.HasPrefix(snap.Digest, "sha256:") {
		t.Fatalf("inventory snapshot mismatch: %+v", snap)
	}
	if _, err := builtin.SnapshotInventory(runtimeKey); err != nil {
		t.Fatalf("registered inventory provider missing: %v", err)
	}
	if _, err := builtin.SnapshotInventory("unknown-key"); err == nil {
		t.Fatal("unknown inventory provider must return explicit error")
	}
	termRes, isErr, text := invokeMap(t, byName["simcloud.instance_terminate"], map[string]any{
		"instance_id": first.ID, "confirm": true, "reason": "migration drill", "actor": "anchor",
	})
	if isErr || termRes["terminated"] != true {
		t.Fatalf("builtin terminate failed: isErr=%v text=%s res=%+v", isErr, text, termRes)
	}
	snap2, err := inventorySnapshot(cloudForMust(t, runtimeKey, statePath))
	if err != nil {
		t.Fatal(err)
	}
	if snap2.InstanceCount != 2 || snap2.Running != 1 || snap2.Terminated != 1 || snap2.Digest == snap.Digest {
		t.Fatalf("inventory snapshot must change after terminate: %+v", snap2)
	}
	reloaded, err := simcloud.New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	list, err := reloaded.List("")
	if err != nil || len(list) != 2 {
		t.Fatalf("state file continuity broken: %+v err=%v", list, err)
	}
	foundFirst := false
	for _, inst := range list {
		if inst.ID == first.ID && inst.Status == simcloud.StatusTerminated && inst.CreatedAtMs == first.CreatedAtMs {
			foundFirst = true
		}
	}
	if !foundFirst {
		t.Fatalf("terminated migrated instance not preserved in state file: %+v", list)
	}
	cloudMu.Lock()
	delete(clouds, runtimeKey)
	cloudMu.Unlock()
	restarted, err := build(builtin.GroupConfig{
		Enabled: true, ReadOnly: false, WriteTools: []string{"instance_create", "instance_terminate"},
		StateFile: statePath, RuntimeKey: runtimeKey,
	})
	if err != nil {
		t.Fatalf("rebuild simcloud group after simulated process restart: %v", err)
	}
	restartedByName := map[string]tool.Entry{}
	for _, e := range restarted {
		restartedByName[e.Name] = e
	}
	restartedList, isErr, text := invokeMap(t, restartedByName["simcloud.instance_list"], map[string]any{})
	if isErr || restartedList["count"] != float64(2) {
		t.Fatalf("state file continuity across simulated process restart broken: isErr=%v text=%s res=%+v", isErr, text, restartedList)
	}
	restartedCreate, isErr, text := invokeMap(t, restartedByName["simcloud.instance_create"], map[string]any{
		"cpu": float64(1), "memory_gb": float64(1), "purpose": "post-restart", "environment": "dev",
	})
	if isErr || restartedCreate["instance"].(map[string]any)["id"] != "simcloud-i-0003" {
		t.Fatalf("sequence must continue after simulated process restart: isErr=%v text=%s res=%+v", isErr, text, restartedCreate)
	}
}

func cloudForMust(t *testing.T, key, statePath string) *simcloud.Cloud {
	t.Helper()
	c, err := cloudFor(builtin.GroupConfig{RuntimeKey: key, StateFile: statePath})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
