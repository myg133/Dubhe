package tests

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/shared/sign"
	"agentos/simcloud"
	"agentos/simcloud/mcpserver"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type simcloudEnv struct {
	a         *app.App
	cloud     *simcloud.Cloud
	statePath string
	mcpURL    string
	tpID      string
	tpKeys    *sign.KeyPair
}

func startSimcloudEnv(t *testing.T) *simcloudEnv {
	t.Helper()
	temporalAddr := startTestTemporal(t)
	statePath := filepath.Join(t.TempDir(), "simcloud", "state.json")
	cloud, err := simcloud.New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	mcpSrv := httptest.NewServer(mcpserver.New(cloud).Handler())
	t.Cleanup(mcpSrv.Close)
	mcpURL := mcpSrv.URL + "/mcp"
	tpID := "simcloud"
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(t.TempDir(), "touchpoint.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	idpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	idpKeyPath := filepath.Join(t.TempDir(), "idp.key")
	if err := idpKeys.Save(idpKeyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.CoreID = "simcloud-core"
	cfg.Temporal = config.TemporalConfig{Address: temporalAddr, Namespace: "default", TaskQueue: "simcloud-core"}
	cfg.NorthboundListen = "127.0.0.1:0"
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfg.ColdStart = config.ColdStartConfig{ExpectedTouchpoints: []string{tpID}, MaxWaitMs: 15000}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.Triggers = nil
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"approver-a", "approver-b"}, CredentialTTLMs: 300000, ApprovalTTLMs: 300000}
	cfg.Reconcile = config.ReconcileConfig{Enabled: true}
	cfg.Command = config.CommandConfig{TimeoutMs: 5000, MaxAttempts: 2, ReconcileAttempts: 1, TokenTTLMs: 30000}
	a, err := app.New(cfg, app.Options{TemporalDisabled: false, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start simcloud core: %v", err)
	}
	t.Cleanup(a.Stop)
	startRealTouchpoint(t, tpID, a.GRPCAddr(), mcpSrv.URL, mcpURL, tpKeyPath, func(tc *touchpoint.Config) {
		tc.MCPServerName = "simcloud"
		tc.Sources = []touchpoint.SourceConfig{{
			Source: "simcloud.inventory", Kind: "alert-poll", URL: mcpSrv.URL,
			SchemaID: "simcloud.inventory", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1", QuotaPerMin: 60,
		}}
		tc.Skills = touchpoint.SkillConfig{
			SourceDir: filepath.Join("..", "deploy", "simcloud", "skills"),
			StoreDir:  filepath.Join(tc.DataDir, "skills"),
			Current: map[string]string{
				"instance.create":    "1.0.0",
				"instance.list":      "1.0.0",
				"instance.terminate": "1.0.0",
			},
		}
		tc.ToolContracts = map[string]touchpoint.ToolContractConfig{
			"simcloud.instance_create": {
				Permissions: []string{"simcloud.instance.create"}, Sensitivity: "S1",
				Rollback: "terminate instance via instance.terminate or restore state snapshot", SideEffect: "reversible_write",
			},
			"simcloud.instance_list": {
				Permissions: []string{"simcloud.instance.read"}, Sensitivity: "S0",
				Rollback: "none", SideEffect: "read_only",
			},
			"simcloud.instance_terminate": {
				Permissions: []string{"simcloud.instance.terminate"}, Sensitivity: "S2",
				Rollback: "none (irreversible for simulated instance state)", SideEffect: "irreversible_write",
			},
		}
	})
	waitTouchpointActive(t, a, tpID)
	waitUntil(t, 15*time.Second, "gateway cold start ended", func() bool {
		return !a.Gateway.Status().ColdStart
	})
	return &simcloudEnv{a: a, cloud: cloud, statePath: statePath, mcpURL: mcpURL, tpID: tpID, tpKeys: tpKeys}
}

func simcloudIdent(subject, maxSens string, scope ...string) hub.Identity {
	return hub.Identity{Subject: subject, DeptID: "it-ops", Roles: []string{"requester"}, Scope: scope, MaxSensitivity: maxSens}
}

func (e *simcloudEnv) submit(t *testing.T, ident hub.Identity, idem, skill string, ctx map[string]any) hub.IntentResult {
	t.Helper()
	res, herr := e.a.Hub.SubmitIntent(context.Background(), ident, hub.IntentRequest{
		Text: "simcloud " + skill, IdempotencyKey: idem,
		TaskHint: &hub.TaskHint{SkillID: skill, SkillVersion: "1.0.0", TouchpointID: e.tpID, Context: ctx},
	})
	if herr != nil {
		t.Fatalf("submit simcloud %s failed: %s %s", skill, herr.Code, herr.Message)
	}
	return res
}

func (e *simcloudEnv) approveAs(t *testing.T, approver string, ap *governance.ApprovalRecord, comment string) hub.ApprovalDecisionResult {
	t.Helper()
	res, herr := e.a.Hub.DecideApproval(context.Background(), hub.Identity{
		Subject: approver, DeptID: "it-ops", Roles: []string{"approver"}, Scope: []string{"*"}, MaxSensitivity: "S2",
	}, hub.ApprovalDecisionRequest{ApprovalID: ap.ApprovalID, ArgsDigest: ap.ArgsDigest, Decision: "approved", Comment: comment})
	if herr != nil {
		t.Fatalf("approve %s by %s failed: %s %s", ap.ApprovalID, approver, herr.Code, herr.Message)
	}
	return res
}

func (e *simcloudEnv) receipt(t *testing.T, task *orchestration.TaskState) (*pb.Receipt, map[string]any) {
	t.Helper()
	if len(task.Steps) == 0 {
		t.Fatalf("task %s has no steps", task.TaskID)
	}
	rcpt, found := e.a.Gateway.LookupStoredReceipt(task.Steps[0].IdempotencyKey)
	if !found || rcpt == nil {
		t.Fatalf("receipt missing for task %s step %s", task.TaskID, task.Steps[0].StepID)
	}
	if err := sign.VerifyReceipt(e.tpKeys.Public, rcpt); err != nil {
		t.Fatalf("receipt signature invalid: %v", err)
	}
	result := map[string]any{}
	if err := json.Unmarshal([]byte(rcpt.ResultJson), &result); err != nil {
		t.Fatalf("decode receipt result json: %v (%s)", err, rcpt.ResultJson)
	}
	return rcpt, result
}

func (e *simcloudEnv) touchpointInfo(t *testing.T) *registry.TouchpointInfo {
	t.Helper()
	for _, info := range e.a.Registry.All() {
		if info != nil && info.TouchpointID == e.tpID {
			return info
		}
	}
	t.Fatalf("touchpoint %s not registered", e.tpID)
	return nil
}

func (e *simcloudEnv) stateInstances(t *testing.T) []simcloud.Instance {
	t.Helper()
	raw, err := os.ReadFile(e.statePath)
	if err != nil {
		t.Fatalf("read simcloud state %s: %v", e.statePath, err)
	}
	var st struct {
		Seq       int64               `json:"seq"`
		Instances []simcloud.Instance `json:"instances"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode simcloud state: %v", err)
	}
	return st.Instances
}

func (e *simcloudEnv) approvalCountForTask(taskID string) int {
	recs, err := e.a.Gov.ListApprovals("")
	if err != nil {
		return -1
	}
	n := 0
	for _, rec := range recs {
		if rec.TaskID == taskID {
			n++
		}
	}
	return n
}
