package tests

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/identity"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func ms07FindBrowser() string {
	cands := []string{
		os.Getenv("AGENTOS_BROWSER"),
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		"/usr/bin/google-chrome",
		"/usr/bin/google-chrome-stable",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/microsoft-edge",
	}
	for _, c := range cands {
		if strings.TrimSpace(c) == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func ms07MkFixtureTask(t *testing.T, env *ms07Env, taskID, status, requester, sens string, steps []*orchestration.StepState) *orchestration.TaskState {
	t.Helper()
	now := time.Now().UnixMilli()
	task := &orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "wf-" + taskID, Status: status,
		TriggerID: "ms07-fixture", PolicyVersion: "fixture-v1", DeptID: "it-ops", Requester: requester,
		RequesterScope: []string{"alerting.read", "alerting.ticket.ack"}, MaxSensitivity: sens,
		IntentSummary: "fixture " + taskID, SourceTouchpoint: env.TPID, Steps: steps,
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := env.App.State.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	return task
}

func ms07SeedUITest(t *testing.T, env *ms07Env) map[string]string {
	t.Helper()
	now := time.Now().UnixMilli()
	s2Task := ms07MkFixtureTask(t, env, "task-s2-ui", orchestration.TaskWaitingApproval, "alice", "S2", []*orchestration.StepState{{
		StepID: "step-1", Index: 1, ToolName: "alerting.ack_ticket", Status: orchestration.StepWaitingApproval,
		TouchpointID: env.TPID, SideEffect: "REVERSIBLE_WRITE", ApprovalID: "apr-secret-ui",
		Params:         json.RawMessage(`{"ticket_id":"T-UI-SECRET","note":"UI_SECRET_PARAM"}`),
		PlanReason:     "UI_SECRET_PLAN",
		ExpectedImpact: "UI_SECRET_IMPACT",
	}})
	s2Task.Manifest = &orchestration.Manifest{
		ManifestID: "man-s2-ui", ManifestHash: "sha256:man-s2-ui", TaskID: "task-s2-ui", RunID: "run-1",
		DeptID: "it-ops", Requester: "alice", CreatedAtMs: now, TriggerSource: "fixture",
		IntentSummary: "fixture S2", ActiveSkillRef: "tp-ui/alert-triage@1.0.0",
		ModelProfile: "mock-deterministic-v1", ModelTier: "mock", PolicyDecision: "allow", PolicyVersion: "fixture-v1",
		StepIDs: []string{"step-1"},
	}
	if _, err := env.App.State.UpdateTask("task-s2-ui", func(ts *orchestration.TaskState) error {
		ts.Manifest = s2Task.Manifest
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	payloadS2, _ := json.Marshal(map[string]any{"alert_id": "A-UI-SECRET", "secret": "EVENT_SECRET_UI", "note": "EVENT_SECRET_UI"})
	if _, err := env.App.Store.AppendEvent(env.TPID, &pb.Event{
		EventId: "ev-ui-s2", TouchpointId: env.TPID, Source: "alerting", SchemaId: "alerting.alert", SchemaVersion: "1",
		Cursor: 900000, DedupKey: "dedup-ui-s2", Priority: pb.Event_HIGH, Sensitivity: "S2",
		OccurredAtMs: now, Payload: payloadS2, TraceId: "trace-ui-s2", EntityId: "ev-entity-s2", EventType: "alert.raised", Replay: true,
	}, now, 60000); err != nil {
		t.Fatal(err)
	}
	if err := env.App.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BSituation)), "alerting/ent-s2-ui", map[string]any{
			"source": "alerting", "entity_id": "ent-s2-ui", "sensitivity": "S2", "last_seen_ms": now,
			"event_count": 7, "last_event_type": "alert.raised", "detail_secret": "SITUATION_SECRET_UI", "last_cursor": 900000,
		})
	}); err != nil {
		t.Fatal(err)
	}

	ms07MkFixtureTask(t, env, "task-unknown-ui", orchestration.TaskFailed, "alice", "S1", []*orchestration.StepState{{
		StepID: "step-1", Index: 1, ToolName: "alerting.ack_ticket", Status: orchestration.StepUnknown,
		TouchpointID: env.TPID, SideEffect: "REVERSIBLE_WRITE", IdempotencyKey: "idem-ui-unknown", ArgsDigest: "sha256:ui-unknown",
	}})
	_, _ = env.App.State.UpdateTask("task-unknown-ui", func(ts *orchestration.TaskState) error {
		ts.Reason = "manual_reconciliation_required"
		ts.UnknownReconcile = true
		return nil
	})
	if err := env.App.State.PutUnknown(&orchestration.UnknownRecord{
		TaskID: "task-unknown-ui", RunID: "run-1", StepID: "step-1", ToolName: "alerting.ack_ticket",
		TouchpointID: env.TPID, IdempotencyKey: "idem-ui-unknown", ArgsDigest: "sha256:ui-unknown",
		Reason: "receipt missing during UI drill", Status: "pending_manual_reconciliation", CreatedAtMs: now,
	}); err != nil {
		t.Fatal(err)
	}

	ms07MkFixtureTask(t, env, "task-exp-ui", orchestration.TaskWaitingApproval, "alice", "S1", []*orchestration.StepState{{
		StepID: "step-1", Index: 1, ToolName: "alerting.ack_ticket", Status: orchestration.StepWaitingApproval,
		TouchpointID: env.TPID, SideEffect: "REVERSIBLE_WRITE",
	}})
	expRec, err := env.App.Gov.CreateApproval("task-exp-ui", "run-1", "step-1", env.TPID, "alice", "it-ops", "fixture-v1", "trace-exp", &governance.ApprovalRequirement{
		ToolName: "alerting.ack_ticket", ArgsDigest: "sha256:ui-expired", IdempotencyKey: "idem-ui-expired",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "expired fixture approval", Rollback: "reopen ticket",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.App.Store.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BApprovals))
		var rec governance.ApprovalRecord
		ok, gerr := store.GetJSON(b, expRec.ApprovalID, &rec)
		if gerr != nil || !ok {
			return gerr
		}
		rec.ExpiresAtMs = now - 5000
		return store.PutJSON(b, expRec.ApprovalID, &rec)
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = env.App.State.UpdateTask("task-exp-ui", func(ts *orchestration.TaskState) error {
		ts.ApprovalIDs = append(ts.ApprovalIDs, expRec.ApprovalID)
		if st := ts.FindStep("step-1"); st != nil {
			st.ApprovalID = expRec.ApprovalID
			st.ArgsDigest = "sha256:ui-expired"
		}
		return nil
	})

	ms07MkFixtureTask(t, env, "task-conflict-ui", orchestration.TaskWaitingApproval, "alice", "S1", []*orchestration.StepState{{
		StepID: "step-1", Index: 1, ToolName: "alerting.ack_ticket", Status: orchestration.StepWaitingApproval,
		TouchpointID: env.TPID, SideEffect: "REVERSIBLE_WRITE",
	}})
	confRec, err := env.App.Gov.CreateApproval("task-conflict-ui", "run-1", "step-1", env.TPID, "alice", "it-ops", "fixture-v1", "trace-conflict", &governance.ApprovalRequirement{
		ToolName: "alerting.ack_ticket", ArgsDigest: "sha256:ui-conflict", IdempotencyKey: "idem-ui-conflict",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "conflict fixture approval", Rollback: "reopen ticket",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = env.App.State.UpdateTask("task-conflict-ui", func(ts *orchestration.TaskState) error {
		ts.ApprovalIDs = append(ts.ApprovalIDs, confRec.ApprovalID)
		if st := ts.FindStep("step-1"); st != nil {
			st.ApprovalID = confRec.ApprovalID
			st.ArgsDigest = "sha256:ui-conflict"
		}
		return nil
	})
	return map[string]string{
		"MS07_TASK_S2":           "task-s2-ui",
		"MS07_SECRET_PARAM":      "UI_SECRET_PARAM",
		"MS07_SECRET_PLAN":       "UI_SECRET_PLAN",
		"MS07_SECRET_IMPACT":     "UI_SECRET_IMPACT",
		"MS07_SIT_S2_KEY":        "alerting/ent-s2-ui",
		"MS07_EVENT_SECRET":      "EVENT_SECRET_UI",
		"MS07_SITUATION_SECRET":  "SITUATION_SECRET_UI",
		"MS07_TASK_UNKNOWN":      "task-unknown-ui",
		"MS07_EXPIRED_APPROVAL":  expRec.ApprovalID,
		"MS07_CONFLICT_APPROVAL": confRec.ApprovalID,
		"MS07_CONFLICT_TASK":     "task-conflict-ui",
		"MS07_CONFLICT_DIGEST":   "sha256:ui-conflict",
	}
}

func TestMS07ConsoleUIEndToEnd(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available for headless browser UI test")
	}
	browser := ms07FindBrowser()
	if browser == "" {
		t.Skip("no chromium/edge browser available for headless UI test")
	}
	driver, err := filepath.Abs("console_ui_driver.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(driver); err != nil {
		t.Fatalf("ui driver missing: %v", err)
	}
	env := startMS07RealEnv(t)
	fixtures := ms07SeedUITest(t, env)
	for k, v := range consoleV2SeedUI(t, env) {
		fixtures[k] = v
	}
	mintV2 := func(subject, dept string, roles, scope []string, maxSens, jti string) string {
		signer := identity.NewLocalSigner("agentos-local-idp", "local-idp-1", env.IDPKeys)
		tok, serr := signer.Sign(identity.Claims{
			Issuer: "agentos-local-idp", Subject: subject, Audience: []string{"agentos"},
			ExpiresAt: time.Now().Add(30 * time.Minute).Unix(),
			DeptID:    dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens, JTI: jti,
			ActChain: []string{subject, "agentos-core"},
		})
		if serr != nil {
			t.Fatal(serr)
		}
		return tok
	}
	auditorTok := mintV2("auditor.li", "it-ops", []string{"auditor"}, []string{"*"}, "S3", "jti-v2-ui-auditor")
	secTok := mintV2("sec.oncall", "it-ops", []string{"security_oncall"}, []string{"*"}, "S3", "jti-v2-ui-sec")
	domTok := mintV2("domain.owner", "it-ops", []string{"domain_owner"}, []string{"*"}, "S3", "jti-v2-ui-dom")
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signer := identity.NewLocalSigner("agentos-local-idp", "local-idp-1", env.IDPKeys)
		tok, serr := signer.Sign(identity.Claims{
			Issuer: "agentos-local-idp", Subject: "shortlived", Audience: []string{"agentos"},
			ExpiresAt: time.Now().Add(-120 * time.Second).Unix(), DeptID: "it-ops", Roles: []string{"viewer"},
			Scope: []string{"alerting.read"}, MaxSensitivity: "S1", JTI: "jti-ms07-short",
			ActChain: []string{"shortlived", "agentos-core"},
		})
		if serr != nil {
			http.Error(w, serr.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": tok})
	}))
	t.Cleanup(tokenSrv.Close)
	shotsDir, err := filepath.Abs(filepath.Join("..", "var", "ms07-evidence"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(shotsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexAbs, err := filepath.Abs(filepath.Join("..", "web", "console", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	fileURL := "file:///" + strings.TrimPrefix(filepath.ToSlash(indexAbs), "/")
	cdpAddr := freeAddr(t)
	port := cdpAddr[strings.LastIndex(cdpAddr, ":")+1:]
	userData := uiProfileDir(t)
	cmdEnv := append([]string{}, os.Environ()...)
	add := func(k, v string) {
		cmdEnv = append(cmdEnv, k+"="+v)
	}
	add("MS07_BROWSER", browser)
	add("MS07_CDP_PORT", port)
	add("MS07_USER_DATA_DIR", userData)
	add("MS07_CONSOLE_URL", env.Base+"/console/")
	add("MS07_FILE_URL", fileURL)
	add("MS07_HUB_BASE", env.Base)
	add("MS07_DEMO_URL", env.DemoURL)
	add("MS07_TOKEN_ALICE", env.Tokens["alice"])
	add("MS07_TOKEN_BOB", env.Tokens["bob"])
	add("MS07_TOKEN_DAVE", env.Tokens["dave"])
	add("MS07_TOKEN_OWNER", env.Tokens["owner"])
	add("MS07_TOKEN_OPS", env.Tokens["ops"])
	add("MS07_TOKEN_CAROL", env.Tokens["carol"])
	add("MS07_TOKEN_AUDITOR", auditorTok)
	add("MS07_TOKEN_SEC", secTok)
	add("MS07_TOKEN_DOM", domTok)
	add("MS07_TOKEN_URL", tokenSrv.URL)
	add("MS07_SHOTS_DIR", shotsDir)
	add("MS07_TPID", env.TPID)
	for k, v := range fixtures {
		add(k, v)
	}
	requiredShots := []string{
		"01-login-offline.png", "02-map-live-wss.png", "03-todo-s2-trimmed.png",
		"04-todo-breakglass-revealed.png", "05-timeline-seven-stages.png", "06-touchpoint-detail.png",
		"07-audit-evidence.png", "08-manage-ops-touchpoint-access.png", "09-estop-global-confirm.png",
		"10-estop-active-banner.png", "11-unknown-combined.png", "12-readonly-check.png",
		"13-gate-modal.png", "14-auditor-readonly.png", "15-audit-chain.png",
		"16-peer-situation.png", "17-todo-complete.png", "18-map-storm.png",
		"20-map-replay-on.png", "21-map-replay-off.png", "22-session-restored.png",
	}
	for _, s := range requiredShots {
		_ = os.Remove(filepath.Join(shotsDir, s))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 320*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodePath, driver)
	cmd.Env = cmdEnv
	cmd.Dir = filepath.Dir(driver)
	outPath := filepath.Join(t.TempDir(), "ui-driver.log")
	outFile, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = outFile
	cmd.Stderr = outFile
	runErr := cmd.Run()
	_ = outFile.Close()
	rawOut, _ := os.ReadFile(outPath)
	text := string(rawOut)
	t.Logf("ui driver output:\n%s", text)
	if runErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			t.Fatalf("console UI e2e timed out after 180s: %v\n%s", runErr, text)
		}
		t.Fatalf("console UI e2e failed: %v\n%s", runErr, text)
	}
	seenHashes := map[string]string{}
	for _, s := range requiredShots {
		raw, rerr := os.ReadFile(filepath.Join(shotsDir, s))
		if rerr != nil || len(raw) == 0 {
			t.Fatalf("expected UI evidence screenshot missing or empty: %s (%v)", s, rerr)
		}
		sum := sha256.Sum256(raw)
		key := string(sum[:])
		if prev, dup := seenHashes[key]; dup {
			t.Fatalf("UI evidence screenshots must be distinct: %s equals %s", s, prev)
		}
		seenHashes[key] = s
	}
}
