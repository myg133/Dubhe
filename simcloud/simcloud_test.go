package simcloud

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var instanceIDPattern = regexp.MustCompile(`^simcloud-i-[0-9a-f]{4}$`)

func TestCreateListTerminateAndGetLifecycle(t *testing.T) {
	cloud, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	if cloud.Backend() != BackendMemory || cloud.StatePath() != "" {
		t.Fatalf("memory backend unexpected: %s %q", cloud.Backend(), cloud.StatePath())
	}
	inst, err := cloud.Create(Spec{CPU: 2, MemoryGB: 4, Purpose: " api staging ", Environment: " TEST "}, "alice")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !instanceIDPattern.MatchString(inst.ID) || inst.Status != StatusRunning || inst.CPU != 2 || inst.MemoryGB != 4 ||
		inst.Purpose != "api staging" || inst.Environment != "test" || inst.CreatedAtMs <= 0 || inst.CreatedBy != "alice" {
		t.Fatalf("created instance unexpected: %+v", inst)
	}
	running, err := cloud.List(StatusRunning)
	if err != nil || len(running) != 1 || running[0].ID != inst.ID {
		t.Fatalf("list running unexpected: %+v err=%v", running, err)
	}
	if empty, err := cloud.List(StatusTerminated); err != nil || len(empty) != 0 {
		t.Fatalf("list terminated before termination unexpected: %+v err=%v", empty, err)
	}
	if _, err := cloud.List("unknown"); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("invalid status filter should fail: %v", err)
	}
	got, err := cloud.Get(inst.ID)
	if err != nil || got.ID != inst.ID {
		t.Fatalf("get unexpected: %+v err=%v", got, err)
	}
	if _, err := cloud.Get("simcloud-i-ffff"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing should fail not found: %v", err)
	}
	term, err := cloud.Terminate(inst.ID, "bob", "cleanup drill")
	if err != nil {
		t.Fatalf("terminate: %v", err)
	}
	if term.Status != StatusTerminated || term.TerminatedAtMs <= 0 || term.TerminatedBy != "bob" || term.TerminateReason != "cleanup drill" {
		t.Fatalf("terminated instance unexpected: %+v", term)
	}
	if _, err := cloud.Terminate(inst.ID, "bob", "again"); !errors.Is(err, ErrAlreadyTerminated) {
		t.Fatalf("second terminate should fail already terminated: %v", err)
	}
	all, err := cloud.List("")
	if err != nil || len(all) != 1 || all[0].Status != StatusTerminated {
		t.Fatalf("list all after terminate unexpected: %+v err=%v", all, err)
	}
	if running, err := cloud.List(StatusRunning); err != nil || len(running) != 0 {
		t.Fatalf("list running after terminate unexpected: %+v err=%v", running, err)
	}
}

func TestCreateRejectsInvalidSpecAndSanitizesActor(t *testing.T) {
	cloud, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	base := Spec{CPU: 1, MemoryGB: 1, Purpose: "batch job", Environment: "dev"}
	cases := []struct {
		name string
		mut  func(*Spec)
	}{
		{"cpu_zero", func(s *Spec) { s.CPU = 0 }},
		{"cpu_too_large", func(s *Spec) { s.CPU = MaxCPU + 1 }},
		{"memory_zero", func(s *Spec) { s.MemoryGB = 0 }},
		{"memory_too_large", func(s *Spec) { s.MemoryGB = MaxMemoryGB + 1 }},
		{"purpose_empty", func(s *Spec) { s.Purpose = "   " }},
		{"purpose_too_long", func(s *Spec) { s.Purpose = strings.Repeat("p", MaxPurposeRunes+1) }},
		{"purpose_control", func(s *Spec) { s.Purpose = "bad\x01purpose" }},
		{"environment_invalid", func(s *Spec) { s.Environment = "qa" }},
	}
	for _, tc := range cases {
		spec := base
		tc.mut(&spec)
		if _, err := cloud.Create(spec, "alice"); !errors.Is(err, ErrInvalidSpec) {
			t.Fatalf("%s: expected invalid spec error, got %v", tc.name, err)
		}
	}
	inst, err := cloud.Create(base, "bad\x02actor")
	if err != nil {
		t.Fatal(err)
	}
	if inst.CreatedBy != "" {
		t.Fatalf("control actor should be dropped: %q", inst.CreatedBy)
	}
	if _, err := cloud.Terminate("", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty terminate id should fail not found: %v", err)
	}
}

func TestStateFilePersistenceReloadAndRollback(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state", "simcloud.json")
	cloud, err := New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if cloud.Backend() != BackendStateFile {
		t.Fatalf("backend=%s want state file", cloud.Backend())
	}
	first, err := cloud.Create(Spec{CPU: 4, MemoryGB: 8, Purpose: "mq broker", Environment: "staging"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	second, err := cloud.Create(Spec{CPU: 2, MemoryGB: 2, Purpose: "worker", Environment: "prod"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("state file missing: %v", err)
	}
	var persisted persistedState
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted.Seq != 2 || len(persisted.Instances) != 2 {
		t.Fatalf("state file content unexpected: %+v err=%v", persisted, err)
	}
	reloaded, err := New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	list, err := reloaded.List("")
	if err != nil || len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("reloaded list unexpected: %+v err=%v", list, err)
	}
	if _, err := reloaded.Terminate(first.ID, "bob", "scale down"); err != nil {
		t.Fatal(err)
	}
	again, err := New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	got, err := again.Get(first.ID)
	if err != nil || got.Status != StatusTerminated || got.TerminatedBy != "bob" || got.TerminatedAtMs <= 0 {
		t.Fatalf("reloaded terminated instance unexpected: %+v err=%v", got, err)
	}
	third, err := again.Create(Spec{CPU: 1, MemoryGB: 1, Purpose: "probe", Environment: "dev"}, "")
	if err != nil || third.ID == first.ID || third.ID == second.ID || !instanceIDPattern.MatchString(third.ID) {
		t.Fatalf("reloaded create should continue id sequence: %+v err=%v", third, err)
	}
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rollback, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	rollback.statePath = filepath.Join(blocker, "state.json")
	if _, err := rollback.Create(Spec{CPU: 1, MemoryGB: 1, Purpose: "will fail", Environment: "dev"}, ""); err == nil {
		t.Fatal("create with unwritable state path should fail")
	}
	if list, err := rollback.List(""); err != nil || len(list) != 0 {
		t.Fatalf("failed create must roll back memory state: %+v err=%v", list, err)
	}
	rollback.statePath = ""
	okInst, err := rollback.Create(Spec{CPU: 1, MemoryGB: 1, Purpose: "retry ok", Environment: "dev"}, "")
	if err != nil || okInst.ID != "simcloud-i-0001" {
		t.Fatalf("failed create must roll back sequence: %+v err=%v", okInst, err)
	}
}

func TestLoadRejectsCorruptStateAndAcceptsEmptyFile(t *testing.T) {
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{bad json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(corrupt); err == nil {
		t.Fatal("corrupt state file must fail closed")
	}
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte("  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cloud, err := New(empty)
	if err != nil {
		t.Fatalf("empty state file should be accepted: %v", err)
	}
	if list, err := cloud.List(""); err != nil || len(list) != 0 {
		t.Fatalf("empty state list unexpected: %+v err=%v", list, err)
	}
}
