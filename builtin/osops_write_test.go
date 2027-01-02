package builtin

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentos/osops"
)

type fakeKV struct {
	data map[string]string
}

func (f *fakeKV) GetKV(key string) (string, bool) {
	v, ok := f.data[key]
	return v, ok
}

func (f *fakeKV) PutKV(key, value string) error {
	if f.data == nil {
		f.data = map[string]string{}
	}
	f.data[key] = value
	return nil
}

type restartCall struct {
	name string
	args []string
}

func TestOSOpsWriteValidationAndSelection(t *testing.T) {
	sys := testFakeSys()
	if _, err := buildOSOpsFullWith(GroupConfig{ReadOnly: false}, sys, nil, nil, time.Now); err == nil {
		t.Fatal("read_only=false without write_tools must fail")
	}
	if _, err := buildOSOpsFullWith(GroupConfig{ReadOnly: true, WriteTools: []string{"restart_unit"}, AllowedRestartUnits: []string{"cron.service"}}, sys, nil, nil, time.Now); err == nil {
		t.Fatal("read_only=true with write_tools must fail")
	}
	if _, err := buildOSOpsFullWith(GroupConfig{ReadOnly: false, WriteTools: []string{"osops.restart_unit"}}, sys, nil, nil, time.Now); err == nil || !strings.Contains(err.Error(), "allowed_restart_units") {
		t.Fatalf("empty allowed_restart_units must fail: %v", err)
	}
	if _, err := buildOSOpsFullWith(GroupConfig{ReadOnly: false, WriteTools: []string{"osops.restart_unit"}, AllowedRestartUnits: []string{"bad unit"}}, sys, nil, nil, time.Now); err == nil {
		t.Fatalf("invalid allowed unit must fail: %v", err)
	}
	if _, err := buildOSOpsFullWith(GroupConfig{ReadOnly: false, WriteTools: []string{"osops.exec"}, AllowedRestartUnits: []string{"cron.service"}}, sys, nil, nil, time.Now); err == nil {
		t.Fatal("unknown write tool must fail")
	}
	if _, err := buildOSOpsFullWith(GroupConfig{ReadOnly: false, WriteTools: []string{"osops.restart_unit"}, AllowedRestartUnits: []string{"cron.service", "cron.service"}}, sys, nil, nil, time.Now); err == nil {
		t.Fatal("duplicate allowed unit must fail")
	}
	entries, err := buildOSOpsFullWith(GroupConfig{ReadOnly: true, AllowedUnits: []string{"cron.service"}}, sys, nil, nil, time.Now)
	if err != nil || len(entries) != 7 {
		t.Fatalf("read-only build mismatch: len=%d err=%v", len(entries), err)
	}
	for _, e := range entries {
		if e.Name == "osops.restart_unit" {
			t.Fatal("restart_unit must not be exposed when read_only=true")
		}
	}
	entries, err = buildOSOpsFullWith(GroupConfig{
		ReadOnly: false, WriteTools: []string{"restart_unit"}, AllowedRestartUnits: []string{"cron.service"},
	}, sys, nil, nil, time.Now)
	if err != nil || len(entries) != 8 {
		t.Fatalf("write-enabled build mismatch: len=%d err=%v", len(entries), err)
	}
	restart := entryByName(t, entries, "osops.restart_unit")
	if restart.Source.Name != "osops" || restart.SideEffect != "reversible_write" || restart.Sensitivity != "S1" || !restart.Idempotent {
		t.Fatalf("restart entry metadata mismatch: %+v", restart)
	}
	if !strings.Contains(restart.InputSchema, `"enum":["cron.service"]`) {
		t.Fatalf("restart schema whitelist mismatch: %s", restart.InputSchema)
	}
}

func TestOSOpsRestartUnitSubprocessWhitelistAndPersistentIdempotency(t *testing.T) {
	sys := testFakeSys()
	kv := &fakeKV{data: map[string]string{}}
	var calls []restartCall
	runner := func(ctx context.Context, name string, args ...string) osops.CommandResult {
		calls = append(calls, restartCall{name: name, args: append([]string(nil), args...)})
		return osops.CommandResult{Stdout: "ok"}
	}
	now := time.UnixMilli(1_800_000_100_000)
	entries, err := buildOSOpsFullWith(GroupConfig{
		ReadOnly: false, WriteTools: []string{"osops.restart_unit"},
		AllowedRestartUnits: []string{"cron.service", "rsyslog.service"},
	}, sys, runner, kv, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	restart := entryByName(t, entries, "osops.restart_unit")
	res, isErr, text := invokeEntry(t, restart, map[string]any{"unit": "cron.service", "idempotency_key": "idem-1"})
	if isErr || res["restarted"] != true || res["replayed"] != false || res["active"] != true {
		t.Fatalf("restart result mismatch: isErr=%v text=%s res=%+v", isErr, text, res)
	}
	if len(calls) != 1 || calls[0].name != osops.PathSudo || strings.Join(calls[0].args, " ") != "-n "+osops.PathSystemctl+" restart cron.service" {
		t.Fatalf("restart must use fixed sudo argv: %+v", calls)
	}
	res, isErr, text = invokeEntry(t, restart, map[string]any{"unit": "cron.service", "idempotency_key": "idem-1"})
	if isErr || res["replayed"] != true {
		t.Fatalf("repeated idempotency key must replay: isErr=%v text=%s res=%+v", isErr, text, res)
	}
	if len(calls) != 1 {
		t.Fatalf("replay must not execute subprocess again: %d calls", len(calls))
	}
	_, isErr, text = invokeEntry(t, restart, map[string]any{"unit": "cron.service", "idempotency_key": "idem-1"})
	if isErr {
		t.Fatalf("replay second time failed: %s", text)
	}
	_, isErr, text = invokeEntry(t, restart, map[string]any{"unit": "rsyslog.service", "idempotency_key": "idem-1"})
	if !isErr || !strings.Contains(text, "different unit") {
		t.Fatalf("idempotency key reuse for different unit must fail: isErr=%v text=%s", isErr, text)
	}
	_, isErr, text = invokeEntry(t, restart, map[string]any{"unit": "ssh.service", "idempotency_key": "idem-2"})
	if !isErr || !strings.Contains(text, "allowed_restart_units") {
		t.Fatalf("non-whitelisted unit must be rejected: isErr=%v text=%s", isErr, text)
	}
	_, isErr, text = invokeEntry(t, restart, map[string]any{"unit": "cron.service", "idempotency_key": "bad key"})
	if !isErr || !strings.Contains(text, "idempotency_key") {
		t.Fatalf("invalid idempotency key must be rejected: isErr=%v text=%s", isErr, text)
	}
	entries2, err := buildOSOpsFullWith(GroupConfig{
		ReadOnly: false, WriteTools: []string{"osops.restart_unit"},
		AllowedRestartUnits: []string{"cron.service", "rsyslog.service"},
	}, sys, runner, kv, func() time.Time { return now.Add(time.Second) })
	if err != nil {
		t.Fatal(err)
	}
	res, isErr, text = invokeEntry(t, entryByName(t, entries2, "osops.restart_unit"), map[string]any{"unit": "cron.service", "idempotency_key": "idem-1"})
	if isErr || res["replayed"] != true || len(calls) != 1 {
		t.Fatalf("persistent idempotency must survive rebuild: isErr=%v text=%s res=%+v calls=%d", isErr, text, res, len(calls))
	}
	entries3, err := buildOSOpsFullWith(GroupConfig{
		ReadOnly: false, WriteTools: []string{"osops.restart_unit"},
		AllowedRestartUnits: []string{"cron.service", "rsyslog.service"},
	}, sys, runner, kv, func() time.Time { return now.Add(time.Duration(osops.RestartIdempotencyTTLMs+1) * time.Millisecond) })
	if err != nil {
		t.Fatal(err)
	}
	res, isErr, text = invokeEntry(t, entryByName(t, entries3, "osops.restart_unit"), map[string]any{"unit": "cron.service", "idempotency_key": "idem-1"})
	if isErr || res["replayed"] != false || len(calls) != 2 {
		t.Fatalf("expired idempotency record must allow re-execution: isErr=%v text=%s res=%+v calls=%d", isErr, text, res, len(calls))
	}
	kv.data["builtin:osops:restart_unit:idem:corrupt"] = "{not-json"
	_, isErr, text = invokeEntry(t, restart, map[string]any{"unit": "cron.service", "idempotency_key": "corrupt"})
	if !isErr || !strings.Contains(text, "corrupt") {
		t.Fatalf("corrupt persisted idempotency must fail explicitly: isErr=%v text=%s", isErr, text)
	}
}

func TestOSOpsRestartUnitFailures(t *testing.T) {
	sys := testFakeSys()
	kv := &fakeKV{data: map[string]string{}}
	failRunner := func(ctx context.Context, name string, args ...string) osops.CommandResult {
		return osops.CommandResult{ExitCode: 1, Stderr: "permission denied"}
	}
	entries, err := buildOSOpsFullWith(GroupConfig{
		ReadOnly: false, WriteTools: []string{"osops.restart_unit"}, AllowedRestartUnits: []string{"cron.service"},
	}, sys, failRunner, kv, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	restart := entryByName(t, entries, "osops.restart_unit")
	_, isErr, text := invokeEntry(t, restart, map[string]any{"unit": "cron.service", "idempotency_key": "k-fail"})
	if !isErr || !strings.Contains(text, "permission denied") {
		t.Fatalf("subprocess failure must surface error: isErr=%v text=%s", isErr, text)
	}
	if _, ok := kv.GetKV("builtin:osops:restart_unit:idem:k-fail"); ok {
		t.Fatal("failed restart must not persist idempotency result")
	}
	sys.denyErr = context.DeadlineExceeded
	_, isErr, text = invokeEntry(t, restart, map[string]any{"unit": "cron.service"})
	if !isErr || !strings.Contains(text, "read unit state") {
		t.Fatalf("pre-read failure must fail closed: isErr=%v text=%s", isErr, text)
	}
	entriesNoKV, err := buildOSOpsFullWith(GroupConfig{
		ReadOnly: false, WriteTools: []string{"osops.restart_unit"}, AllowedRestartUnits: []string{"cron.service"},
	}, testFakeSys(), func(ctx context.Context, name string, args ...string) osops.CommandResult {
		return osops.CommandResult{}
	}, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	_, isErr, text = invokeEntry(t, entryByName(t, entriesNoKV, "osops.restart_unit"), map[string]any{"unit": "cron.service", "idempotency_key": "k"})
	if !isErr || !strings.Contains(text, "idempotency store unavailable") {
		t.Fatalf("missing persistent store must fail closed: isErr=%v text=%s", isErr, text)
	}
}
