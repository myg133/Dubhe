package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/osops"
)

type runnerCall struct {
	name string
	args []string
}

type fakeRunner struct {
	mu    sync.Mutex
	calls []runnerCall
	fn    func(name string, args []string) osops.CommandResult
}

func (f *fakeRunner) run(ctx context.Context, name string, args ...string) osops.CommandResult {
	f.mu.Lock()
	f.calls = append(f.calls, runnerCall{name: name, args: append([]string(nil), args...)})
	f.mu.Unlock()
	return f.fn(name, args)
}

func (f *fakeRunner) Calls() []runnerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runnerCall(nil), f.calls...)
}

func callRPC(t *testing.T, s *Server, method string, params any) map[string]any {
	t.Helper()
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		body["params"] = params
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/mcp", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("rpc http status %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("rpc response decode: %v: %s", err, rec.Body.String())
	}
	return out
}

func callTool(t *testing.T, s *Server, name string, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	out := callRPC(t, s, "tools/call", map[string]any{"name": name, "arguments": args})
	if errObj, ok := out["error"].(map[string]any); ok {
		t.Fatalf("unexpected rpc error: %v", errObj)
	}
	result := out["result"].(map[string]any)
	isError, _ := result["isError"].(bool)
	text := ""
	if content, ok := result["content"].([]any); ok && len(content) > 0 {
		if m, ok := content[0].(map[string]any); ok {
			text, _ = m["text"].(string)
		}
	}
	structured, _ := result["structuredContent"].(map[string]any)
	return structured, isError, text
}

func TestToolsListContracts(t *testing.T) {
	fake := &fakeRunner{fn: func(string, []string) osops.CommandResult { return osops.CommandResult{} }}
	s := New(fake.run)
	out := callRPC(t, s, "tools/list", map[string]any{})
	result := out["result"].(map[string]any)
	tools := result["tools"].([]any)
	if len(tools) != 5 {
		t.Fatalf("expected 5 tools, got %d", len(tools))
	}
	byName := map[string]map[string]any{}
	for _, raw := range tools {
		m := raw.(map[string]any)
		byName[m["name"].(string)] = m
	}
	for _, name := range []string{"osops.query_journal", "osops.unit_status", "osops.failed_units", "osops.host_status"} {
		m := byName[name]
		if m == nil {
			t.Fatalf("missing tool %s", name)
		}
		ann := m["annotations"].(map[string]any)
		if ann["readOnlyHint"] != true {
			t.Fatalf("tool %s must be readOnlyHint=true", name)
		}
	}
	restart := byName["osops.restart_unit"]
	if restart == nil {
		t.Fatal("missing restart tool")
	}
	ann := restart["annotations"].(map[string]any)
	if ann["readOnlyHint"] != false || ann["idempotentHint"] != true {
		t.Fatalf("restart annotations mismatch: %v", ann)
	}
	schema := restart["inputSchema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	unitProp := props["unit"].(map[string]any)
	enum := unitProp["enum"].([]any)
	if len(enum) != 2 || enum[0] != "cron.service" || enum[1] != "rsyslog.service" {
		t.Fatalf("restart whitelist enum mismatch: %v", enum)
	}
	discover := callRPC(t, s, "server/discover", map[string]any{})
	info := discover["result"].(map[string]any)
	if info["protocolVersion"] != ProtocolVersion {
		t.Fatalf("discover protocol mismatch: %v", info)
	}
}

func TestRestartRejectsNonWhitelistWithoutExecuting(t *testing.T) {
	fake := &fakeRunner{fn: func(string, []string) osops.CommandResult { return osops.CommandResult{} }}
	s := New(fake.run)
	for _, unit := range []string{"ssh.service", "cron", "nginx.service", "cron.service;reboot"} {
		_, isErr, text := callTool(t, s, "osops.restart_unit", map[string]any{"unit": unit})
		if !isErr || !strings.Contains(text, "hard-coded restart whitelist") {
			t.Fatalf("unit %q must be rejected with hard whitelist message, got isError=%v text=%s", unit, isErr, text)
		}
	}
	if len(fake.Calls()) != 0 {
		t.Fatalf("rejected restart must not execute commands: %+v", fake.Calls())
	}
}

func TestRestartIdempotencyAndExactSudoArgs(t *testing.T) {
	restartCalls := 0
	fake := &fakeRunner{fn: func(name string, args []string) osops.CommandResult {
		if name == osops.PathSystemctl && len(args) > 0 && args[0] == "is-active" {
			return osops.CommandResult{Stdout: "active\n"}
		}
		if name == osops.PathSudo {
			restartCalls++
			return osops.CommandResult{}
		}
		return osops.CommandResult{ExitCode: 1, Stderr: "unexpected command"}
	}}
	s := New(fake.run)
	s.now = func() time.Time { return time.UnixMilli(1_800_000_000_000) }
	res, isErr, text := callTool(t, s, "osops.restart_unit", map[string]any{"unit": "cron.service", "idempotency_key": "idem-1"})
	if isErr {
		t.Fatalf("restart failed: %s", text)
	}
	if res["state_before"] != "active" || res["state_after"] != "active" || res["active"] != true || res["replayed"] != false {
		t.Fatalf("unexpected restart result: %+v", res)
	}
	calls := fake.Calls()
	if len(calls) != 3 {
		t.Fatalf("expected pre-state, sudo restart, post-state calls, got %+v", calls)
	}
	sudoCall := calls[1]
	if sudoCall.name != osops.PathSudo || strings.Join(sudoCall.args, " ") != "-n /usr/bin/systemctl restart cron.service" {
		t.Fatalf("unexpected sudo call: %+v", sudoCall)
	}
	replay, isErr, text := callTool(t, s, "osops.restart_unit", map[string]any{"unit": "cron.service", "idempotency_key": "idem-1"})
	if isErr {
		t.Fatalf("restart replay failed: %s", text)
	}
	if replay["replayed"] != true || restartCalls != 1 {
		t.Fatalf("duplicate idempotency key must replay without restart: result=%+v calls=%d", replay, restartCalls)
	}
	_, isErr, text = callTool(t, s, "osops.restart_unit", map[string]any{"unit": "rsyslog.service", "idempotency_key": "idem-1"})
	if !isErr || !strings.Contains(text, "different unit") || restartCalls != 1 {
		t.Fatalf("idempotency key reuse across units must be rejected: isErr=%v text=%s calls=%d", isErr, text, restartCalls)
	}
	_, isErr, text = callTool(t, s, "osops.restart_unit", map[string]any{"unit": "rsyslog.service", "idempotency_key": "idem-2"})
	if isErr || restartCalls != 2 {
		t.Fatalf("second unit restart failed: isErr=%v text=%s calls=%d", isErr, text, restartCalls)
	}
}

func TestRestartFailureReturnsToolError(t *testing.T) {
	fake := &fakeRunner{fn: func(name string, args []string) osops.CommandResult {
		if name == osops.PathSystemctl && len(args) > 0 && args[0] == "is-active" {
			return osops.CommandResult{Stdout: "active\n"}
		}
		return osops.CommandResult{ExitCode: 1, Stderr: "sudo: a password is required"}
	}}
	s := New(fake.run)
	_, isErr, text := callTool(t, s, "osops.restart_unit", map[string]any{"unit": "cron.service"})
	if !isErr || !strings.Contains(text, "systemctl restart cron.service failed") {
		t.Fatalf("restart failure must return tool error: isErr=%v text=%s", isErr, text)
	}
}

func TestQueryJournalCapsParams(t *testing.T) {
	nowMs := int64(1_800_000_000_000)
	untilMs := nowMs
	sinceMs := untilMs - 30*3600*1000
	lines := `{"__CURSOR":"c1","__REALTIME_TIMESTAMP":"1799900000000000","_SYSTEMD_UNIT":"cron.service","_COMM":"CRON","SYSLOG_IDENTIFIER":"CRON","PRIORITY":"6","MESSAGE":"one"}` + "\n" +
		`{"__CURSOR":"c2","__REALTIME_TIMESTAMP":"1799999000000000","_SYSTEMD_UNIT":"cron.service","_COMM":"CRON","SYSLOG_IDENTIFIER":"CRON","PRIORITY":"6","MESSAGE":"two"}` + "\n"
	fake := &fakeRunner{fn: func(name string, args []string) osops.CommandResult {
		if name != osops.PathJournalctl {
			return osops.CommandResult{ExitCode: 1}
		}
		return osops.CommandResult{Stdout: lines}
	}}
	s := New(fake.run)
	s.now = func() time.Time { return time.UnixMilli(nowMs) }
	res, isErr, text := callTool(t, s, "osops.query_journal", map[string]any{"unit": "cron.service", "since_ms": sinceMs, "until_ms": untilMs, "limit": 999})
	if isErr {
		t.Fatalf("query_journal failed: %s", text)
	}
	if res["limit"].(float64) != osops.MaxJournalLimit {
		t.Fatalf("limit must be capped at %d: %+v", osops.MaxJournalLimit, res)
	}
	if int64(res["since_ms"].(float64)) != untilMs-osops.MaxJournalWindowMs {
		t.Fatalf("window must be capped at 24h: %+v", res)
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected one journalctl call, got %d", len(calls))
	}
	joined := strings.Join(calls[0].args, " ")
	if !strings.Contains(joined, "--lines 200") || !strings.Contains(joined, "--unit cron.service") || !strings.Contains(joined, "--since @") || !strings.Contains(joined, "--until @") {
		t.Fatalf("unexpected journalctl args: %s", joined)
	}
	entries := res["entries"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["message"] != "two" {
		t.Fatalf("entries outside effective window must be filtered: %+v", entries)
	}
	_, isErr, _ = callTool(t, s, "osops.query_journal", map[string]any{"unit": "bad unit"})
	if !isErr {
		t.Fatal("invalid unit must be rejected")
	}
	if len(fake.Calls()) != 1 {
		t.Fatal("invalid unit must not call journalctl")
	}
}

func TestReadOnlyTools(t *testing.T) {
	fake := &fakeRunner{fn: func(name string, args []string) osops.CommandResult {
		switch name {
		case osops.PathSystemctl:
			cmd := args[0]
			switch cmd {
			case "show":
				return osops.CommandResult{Stdout: "Id=cron.service\nLoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=enabled\nNRestarts=0\nExecMainPID=741\nActiveEnterTimestamp=Sun 2026-12-27\nInactiveEnterTimestamp=\n"}
			case "is-active":
				return osops.CommandResult{Stdout: "active\n"}
			case "status":
				return osops.CommandResult{Stdout: "● cron.service - Regular background program processing daemon\n"}
			case "list-units":
				return osops.CommandResult{Stdout: "cron.service loaded failed failed Regular background program processing daemon\n"}
			}
		case osops.PathDF:
			return osops.CommandResult{Stdout: "Filesystem Size Used Avail Use% Mounted on\n/dev/vda2 30G 4.8G 24G 17% /\n"}
		case osops.PathFree:
			return osops.CommandResult{Stdout: "total used free shared buff/cache available\nMem: 2014832 338800 1522380 1000 304536 1676032\nSwap: 2097148 0 2097148\n"}
		}
		return osops.CommandResult{ExitCode: 1}
	}}
	s := New(fake.run)
	status, isErr, text := callTool(t, s, "osops.unit_status", map[string]any{"unit": "cron.service"})
	if isErr || status["active_state"] != "active" || status["main_pid"] != "741" || status["is_active"] != "active" {
		t.Fatalf("unit_status mismatch: isErr=%v text=%s res=%+v", isErr, text, status)
	}
	failed, isErr, text := callTool(t, s, "osops.failed_units", map[string]any{})
	if isErr || failed["count"].(float64) != 1 {
		t.Fatalf("failed_units mismatch: isErr=%v text=%s res=%+v", isErr, text, failed)
	}
	host, isErr, text := callTool(t, s, "osops.host_status", map[string]any{})
	if isErr || host["disk"].(map[string]any)["size"] != "30G" || host["memory"].(map[string]any)["total_kib"] != "2014832" {
		t.Fatalf("host_status mismatch: isErr=%v text=%s res=%+v", isErr, text, host)
	}
}
