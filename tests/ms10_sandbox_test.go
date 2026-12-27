package tests

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/governance"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func ms10Wasm(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "sandbox", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestMS10SandboxAllowedExecutionAndLimits(t *testing.T) {
	sb, err := touchpoint.NewSandbox(touchpoint.SandboxConfig{
		MemoryLimitPages: 2, TimeoutMs: 150, MaxInputBytes: 1024, MaxOutputBytes: 512,
		HostFunctions: []string{"log"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	input := []byte(`{"hello":"sandbox"}`)
	out, err := sb.Run(ctx, ms10Wasm(t, "echo.wasm"), input, "run")
	if err != nil || string(out) != string(input) {
		t.Fatalf("allowed script should echo input: out=%q err=%v", string(out), err)
	}
	out, err = sb.Run(ctx, ms10Wasm(t, "hostlog.wasm"), input, "run")
	if err != nil || string(out) != "ok" {
		t.Fatalf("whitelisted host function script should pass: out=%q err=%v", string(out), err)
	}
	start := time.Now()
	if _, err := sb.Run(ctx, ms10Wasm(t, "loop.wasm"), input, "run"); err == nil {
		t.Fatalf("infinite loop must be terminated by timeout")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("sandbox timeout took too long: %v", time.Since(start))
	}
	if _, err := sb.Run(ctx, ms10Wasm(t, "grow.wasm"), input, "run"); err == nil {
		t.Fatalf("memory over-limit escape must be terminated")
	}
	if _, err := sb.Run(ctx, ms10Wasm(t, "oob.wasm"), input, "run"); err == nil {
		t.Fatalf("out-of-bounds memory access must trap")
	}
	if _, err := sb.Run(ctx, ms10Wasm(t, "wasi.wasm"), input, "run"); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("WASI filesystem/network import must be denied: %v", err)
	}
	if _, err := sb.Run(ctx, ms10Wasm(t, "unknown.wasm"), input, "run"); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("non-whitelisted host import must be denied: %v", err)
	}
	if _, err := sb.Run(ctx, ms10Wasm(t, "echo.wasm"), make([]byte, 2048), "run"); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized input must be rejected: %v", err)
	}
	strict, err := touchpoint.NewSandbox(touchpoint.SandboxConfig{MemoryLimitPages: 2, TimeoutMs: 150})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strict.Run(ctx, ms10Wasm(t, "hostlog.wasm"), input, "run"); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("host import must be denied when not whitelisted: %v", err)
	}
	if _, err := strict.Run(ctx, ms10Wasm(t, "echo.wasm"), input, "missing"); err == nil || !strings.Contains(err.Error(), "entrypoint") {
		t.Fatalf("missing entrypoint must be rejected: %v", err)
	}
	if _, err := touchpoint.NewSandbox(touchpoint.SandboxConfig{HostFunctions: []string{"exec"}}); err == nil {
		t.Fatalf("unknown host function whitelist entry must be rejected")
	}
	malicious := []string{"loop.wasm", "grow.wasm", "oob.wasm", "wasi.wasm", "unknown.wasm"}
	passed := 0
	for _, name := range malicious {
		if _, err := sb.Run(ctx, ms10Wasm(t, name), input, "run"); err == nil {
			passed++
		}
	}
	if passed != 0 {
		t.Fatalf("malicious escape cases passed=%d want 0", passed)
	}
}

func ms10WriteScriptSkill(t *testing.T, srcRoot, skillID, tool, permissions, sideEffect string) {
	t.Helper()
	dir := filepath.Join(srcRoot, skillID, "1.0.0")
	writeMS07File(t, filepath.Join(dir, "SKILL.md"), "# Script skill "+skillID)
	wasm, err := os.ReadFile(filepath.Join("testdata", "sandbox", "echo.wasm"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "handler.wasm"), wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "skill_id": "` + skillID + `",
  "version": "1.0.0",
  "name": "Script ` + skillID + `",
  "purpose": "sandbox script test",
  "summary": "sandbox test script",
  "inputs": "json",
  "outputs": "json",
  "side_effects": "` + sideEffect + `",
  "system": "sandbox",
  "permissions": [` + quoteList([]string{permissions}) + `],
  "sensitivity": "S1",
  "bound_mcp_server": "alerting-test",
  "bound_tools": ["alerting.get_ticket"],
  "script_file": "handler.wasm",
  "script_entrypoint": "run",
  "script_tool": "` + tool + `",
  "script_permissions": [` + quoteList([]string{permissions}) + `],
  "script_side_effect": "` + sideEffect + `",
  "script_sensitivity": "S1"
}`
	writeMS07File(t, filepath.Join(dir, "manifest.json"), manifest)
}

func quoteList(items []string) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, `"`+it+`"`)
	}
	return strings.Join(parts, ",")
}

func ms10ScriptSkillsDir(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "skills")
	copyMS07Tree(t, filepath.Join("..", "demo", "skills"), root)
	ms10WriteScriptSkill(t, root, "script-echo", "skill.script-echo", "alerting.read", "read_only")
	ms10WriteScriptSkill(t, root, "script-write", "skill.script-write", "script.write", "reversible_write")
	return root
}

func TestMS10TouchpointScriptSandboxGoesThroughPEPAndIdempotency(t *testing.T) {
	skillsDir := ms10ScriptSkillsDir(t)
	a, _, tp, _ := setupStandard(t, "tp-script", nil, func(tc *touchpoint.Config) {
		tc.Skills = touchpoint.SkillConfig{
			SourceDir: skillsDir, StoreDir: filepath.Join(t.TempDir(), "tp-skills"),
			Current: map[string]string{"alert-triage": "1.0.0", "script-echo": "1.0.0", "script-write": "1.0.0"},
		}
		tc.Sandbox = touchpoint.SandboxConfig{MemoryLimitPages: 2, TimeoutMs: 300, MaxInputBytes: 1024, MaxOutputBytes: 1024, HostFunctions: []string{"log"}}
	})
	info, ok := a.Registry.Get("tp-script")
	if !ok || info.Manifest == nil {
		t.Fatalf("script touchpoint not registered")
	}
	foundEcho, foundWrite := false, false
	for _, tool := range info.Manifest.Tools {
		if tool.Name == "skill.script-echo" {
			foundEcho = true
		}
		if tool.Name == "skill.script-write" {
			foundWrite = true
			if tool.SideEffect != pb.ToolContract_REVERSIBLE_WRITE {
				t.Fatalf("script write side_effect=%s", tool.SideEffect)
			}
		}
	}
	if !foundEcho || !foundWrite {
		t.Fatalf("script tools missing from manifest: echo=%v write=%v", foundEcho, foundWrite)
	}
	send := func(tok *pb.RequesterToken, action, tool string, params []byte, idem string, approval *pb.ApprovalCredential) *pb.Receipt {
		t.Helper()
		cmd := &pb.Command{
			CommandId: "cmd-" + idem, Action: action, ToolName: tool, Params: params,
			IdempotencyKey: idem, Requester: tok, Approval: approval,
			DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), TraceId: "trace-ms10-sandbox",
		}
		if approval != nil {
			cmd.TaskId = "task-script-write"
			cmd.RunId = "run-1"
			cmd.StepId = "step-1"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		rec, err := a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
		if err != nil {
			t.Fatalf("send command %s/%s: %v", action, tool, err)
		}
		return rec
	}
	tokRead, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "requester", DeptID: "it-ops", Scope: []string{"alerting.read", "script.write"},
		MaxSensitivity: "S1", TouchpointID: "tp-script",
	})
	if err != nil {
		t.Fatal(err)
	}
	echoInput := []byte(`{"hello":"wasm"}`)
	rec := send(tokRead, "read", "skill.script-echo", echoInput, "idem-script-echo-1", nil)
	if rec.Decision != "allowed" || rec.Outcome != "succeeded" || !strings.Contains(rec.ResultJson, "wasm") {
		t.Fatalf("allowed script execution failed: %+v", rec)
	}
	if got := tp.Status().ScriptExecutions; got != 1 {
		t.Fatalf("script executions=%d want 1", got)
	}
	rec2 := send(tokRead, "read", "skill.script-echo", echoInput, "idem-script-echo-1", nil)
	if rec2.ReceiptId != rec.ReceiptId || tp.Status().ScriptExecutions != 1 {
		t.Fatalf("script idempotency replay failed: receipt=%s/%s executions=%d", rec2.ReceiptId, rec.ReceiptId, tp.Status().ScriptExecutions)
	}
	writeParams := []byte(`{"ticket_id":"T-script","value":"written"}`)
	noApproval := send(tokRead, "write", "skill.script-write", writeParams, "idem-script-write-1", nil)
	if noApproval.Decision != "needs_approval" || noApproval.Outcome == "succeeded" || tp.Status().ScriptExecutions != 1 {
		t.Fatalf("write without approval must not execute script: receipt=%+v executions=%d", noApproval, tp.Status().ScriptExecutions)
	}
	weakTok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "requester", DeptID: "it-ops", Scope: []string{"alerting.read"},
		MaxSensitivity: "S1", TouchpointID: "tp-script",
	})
	if err != nil {
		t.Fatal(err)
	}
	denied := send(weakTok, "write", "skill.script-write", writeParams, "idem-script-write-denied", nil)
	if denied.Decision != "denied" || !strings.Contains(denied.Reason, "permission_denied") || tp.Status().ScriptExecutions != 1 {
		t.Fatalf("permission bypass must be denied by PEP: %+v executions=%d", denied, tp.Status().ScriptExecutions)
	}
	actionBypass := send(tokRead, "read", "skill.script-write", writeParams, "idem-script-write-action", nil)
	if actionBypass.Decision != "denied" || !strings.Contains(actionBypass.Reason, "action_mismatch") || tp.Status().ScriptExecutions != 1 {
		t.Fatalf("read action bypass for write script must be denied: %+v", actionBypass)
	}
	missingIdem := send(tokRead, "write", "skill.script-write", writeParams, "", nil)
	if missingIdem.Decision != "denied" || !strings.Contains(missingIdem.Reason, "missing_idempotency_key") || tp.Status().ScriptExecutions != 1 {
		t.Fatalf("missing idempotency key must be denied: %+v", missingIdem)
	}
	unknownCmd := &pb.Command{
		CommandId: "cmd-unknown-action", Action: "execute", ToolName: "skill.script-write", Params: writeParams,
		IdempotencyKey: "idem-script-write-action-unknown", Requester: tokRead,
		DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), TraceId: "trace-ms10-sandbox",
	}
	unknownCtx, unknownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	unknownAction, unknownErr := a.Gateway.SendCommandAndWaitReceipt(unknownCtx, unknownCmd)
	unknownCancel()
	if unknownErr == nil || !strings.Contains(unknownErr.Error(), "unsupported_action") || unknownAction != nil || tp.Status().ScriptExecutions != 1 {
		t.Fatalf("unknown command action must be denied before execution: receipt=%+v err=%v", unknownAction, unknownErr)
	}
	taskID := "task-script-write"
	digest, err := sign.DigestJSON(writeParams)
	if err != nil {
		t.Fatal(err)
	}
	approvalRec, err := a.Gov.CreateApproval(taskID, "run-1", "step-1", "tp-script", "requester", "it-ops", "trg-script@v1", "trace-ms10-sandbox",
		&governance.ApprovalRequirement{
			ToolName: "skill.script-write", ArgsDigest: digest, IdempotencyKey: "idem-script-write-1",
			SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "script write", Rollback: "manual",
		})
	if err != nil {
		t.Fatal(err)
	}
	_, cred, final, err := a.Gov.DecideApproval(approvalRec.ApprovalID, "approved", "approver-a", "approved")
	if err != nil || !final || cred == nil {
		t.Fatalf("approve script write: final=%v cred=%v err=%v", final, cred, err)
	}
	tokWrite, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "requester", DeptID: "it-ops", Scope: []string{"alerting.read", "script.write"},
		MaxSensitivity: "S1", TaskID: taskID, RunID: "run-1", TouchpointID: "tp-script",
	})
	if err != nil {
		t.Fatal(err)
	}
	written := send(tokWrite, "write", "skill.script-write", writeParams, "idem-script-write-1", cred)
	if written.Decision != "allowed" || written.Outcome != "succeeded" || !written.SideEffect || !strings.Contains(written.ResultJson, "written") {
		t.Fatalf("approved script write failed: %+v", written)
	}
	if got := tp.Status().ScriptExecutions; got != 2 {
		t.Fatalf("script executions=%d want 2 after one write", got)
	}
	replay := send(tokWrite, "write", "skill.script-write", writeParams, "idem-script-write-1", cred)
	if replay.ReceiptId != written.ReceiptId || tp.Status().ScriptExecutions != 2 {
		t.Fatalf("approved write idempotency replay failed: receipt=%s/%s executions=%d", replay.ReceiptId, written.ReceiptId, tp.Status().ScriptExecutions)
	}
}
