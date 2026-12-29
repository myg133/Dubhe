package tests

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/orchestration"
	"agentos/core/store"
)

func TestMS10ReworkTemporalManifestConsistency(t *testing.T) {
	root := filepath.Join("..", "deploy", "temporal")
	raw, err := os.ReadFile(filepath.Join(root, "deployment.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mf struct {
		Namespace string `json:"namespace"`
		TaskQueue string `json:"task_queue"`
		MTLS      struct {
			Enabled bool `json:"enabled"`
		} `json:"mtls"`
	}
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	if mf.Namespace != "agent-os-prod" || mf.TaskQueue != "agent-os-core" {
		t.Fatalf("deployment manifest namespace/task queue wrong: %+v", mf)
	}
	if mf.MTLS.Enabled {
		t.Fatalf("deployment manifest claims mtls enabled while compose/core client do not wire TLS")
	}
	composeRaw, err := os.ReadFile(filepath.Join(root, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	compose := string(composeRaw)
	if !strings.Contains(compose, "DEFAULT_NAMESPACE") || !strings.Contains(compose, "agent-os-prod") {
		t.Fatalf("compose does not configure the agent-os-prod default namespace")
	}
	if !strings.Contains(compose, "namespace create") || !strings.Contains(compose, "namespace describe") {
		t.Fatalf("admin-tools must create and then verify the agent-os-prod namespace")
	}
	if strings.Contains(compose, "server-tls.example.yaml") || strings.Contains(compose, "/etc/temporal/certs") {
		t.Fatalf("compose mounts mTLS materials although mTLS is declared disabled")
	}
	readmeRaw, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(readmeRaw)
	if !strings.Contains(readme, "mTLS 未启用") {
		t.Fatalf("README must explicitly state that mTLS is not enabled")
	}
	if strings.Contains(readme, "mTLS（本地/测试 CA 与文件证书") {
		t.Fatalf("README still claims active mTLS")
	}
}

func TestMS10ReworkTemporalNamespaceHealthCheck(t *testing.T) {
	proc := startMS10TemporalProc(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	state := orchestration.NewStateStore(st)
	cfg := baseCoreConfig(t)
	cfg.Temporal = config.TemporalConfig{Address: proc.addr, Namespace: "default", TaskQueue: "agent-os-core"}
	orch := orchestration.NewOrchestrator(cfg, state, &orchestration.Activities{Cfg: cfg, State: state})
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := orch.Start(ctx); err != nil {
		t.Fatalf("start orchestrator: %v", err)
	}
	defer orch.Stop()
	cfg.Temporal.Namespace = "agent-os-missing-ns"
	req := funnel.TaskStartRequest{
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1",
		SourceTouchpoint: "tp-missing-ns", Source: "alerting", EventID: "evt-missing-ns", EventType: "alert.raised",
		EventCursor: 1, DedupKey: "dedup-missing-ns", TraceID: "trace-missing-ns",
		IntentSummary: "namespace health check", TargetSkill: "alert-triage", SkillVersion: "1.0.0",
		ModelTier: "mock", Budget: cfg.Triggers[0].Budget, OccurredAtMs: time.Now().UnixMilli(),
	}
	taskID, err := orch.StartTask(ctx, req)
	if err == nil {
		t.Fatalf("task started with missing namespace: task=%s", taskID)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "namespace") {
		t.Fatalf("rejection reason does not mention namespace: %v", err)
	}
	tasks, err := state.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("missing namespace left %d persisted task(s): %+v", len(tasks), tasks)
	}
}
