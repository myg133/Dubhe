package tests

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/inference"
	"agentos/shared/sign"
)

func TestMS10ResidualAssetContentRootAndUNC(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	insideFile := filepath.Join(root, "policy.json")
	outsideFile := filepath.Join(outside, "policy.json")
	if err := os.WriteFile(insideFile, []byte(`{"enabled":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte(`{"enabled":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fileURI := func(p string) string {
		return "file:///" + strings.TrimPrefix(filepath.ToSlash(p), "/")
	}
	data, err := eval.LoadAssetContentInRoot(fileURI(insideFile), root)
	if err != nil || string(data) != `{"enabled":true}` {
		t.Fatalf("inside-root asset should load: data=%q err=%v", string(data), err)
	}
	if _, err := eval.LoadAssetContentInRoot(fileURI(outsideFile), root); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("outside-root asset must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot(outsideFile, root); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("absolute outside-root path must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot(`\\server\share\policy.json`, root); err == nil || !strings.Contains(err.Error(), "UNC") {
		t.Fatalf("bare UNC path must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot("//server/share/policy.json", root); err == nil || !strings.Contains(err.Error(), "UNC") {
		t.Fatalf("slash UNC path must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot("file://server/share/policy.json", root); err == nil || !strings.Contains(strings.ToLower(err.Error()), "host") && !strings.Contains(err.Error(), "UNC") {
		t.Fatalf("UNC file URI host must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot(fileURI(insideFile)+"?x=1", root); err == nil || !strings.Contains(err.Error(), "query") {
		t.Fatalf("asset URI query must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot(fileURI(insideFile), ""); err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("missing content root must fail closed: %v", err)
	}
	link := filepath.Join(root, "escape-link.json")
	if err := os.Symlink(outsideFile, link); err == nil {
		if _, err := eval.LoadAssetContentInRoot(link, root); err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("symlink escape must be rejected: %v", err)
		}
	}
	set := ms09BuiltInSet(t)
	gate := ms10EvalGateWithAssetRoot(t, set, root)
	dec, gerr := gate.Evaluate(context.Background(), eval.ReleaseChange{
		Kind: "asset", AssetType: "prompt", AssetContentURI: fileURI(outsideFile), AssetDigest: sign.DigestBytes([]byte(`{"enabled":true}`)),
	})
	if !errors.Is(gerr, eval.ErrReleaseRejected) || dec.Allowed {
		t.Fatalf("gate must reject asset outside configured root: dec=%+v err=%v", dec, gerr)
	}
}

func TestMS10ResidualAnspireRejectsCrossHostRedirect(t *testing.T) {
	var targetHits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"redirected","model":"m","choices":[{"message":{"content":"{}"}}]}`))
	}))
	defer target.Close()
	var gatewayHits int
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayHits++
		_, _ = io.Copy(io.Discard, r.Body)
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer gateway.Close()
	t.Setenv("MS10_REDIRECT_BASE", gateway.URL+"/v6")
	t.Setenv("MS10_REDIRECT_KEY", "placeholder-not-a-secret")
	t.Setenv("MS10_REDIRECT_MODEL", "m")
	provider := inference.NewAnspire(config.AnspireConf{
		BaseURLEnv: "MS10_REDIRECT_BASE", APIKeyEnv: "MS10_REDIRECT_KEY", ModelEnv: "MS10_REDIRECT_MODEL",
		TimeoutMs: 2000, MaxAttempts: 1, MaxSensitivity: "S1",
	})
	req := &inference.Request{
		TaskID: "task-r", RunID: "run-1", IntentID: "task:task-r", TriggerID: "trg-r",
		DeptID: "it-ops", Requester: "alice", IntentSummary: "redirect probe",
		TraceID: "0123456789abcdef0123456789abcdef", ModelTier: "mock", ModelProfile: "anspire:m",
		MaxSensitivity: "S1", Budget: config.BudgetConfig{MaxToolCalls: 1, MaxTokens: 32},
		Skill: &inference.SkillContext{SkillID: "s", Version: "1", Content: "skill", BoundTools: []string{"t"}},
		Tools: []inference.ToolContext{{Name: "t", Description: "tool"}},
	}
	_, err := provider.Decide(context.Background(), req)
	if err == nil {
		t.Fatalf("cross-host redirect must be rejected")
	}
	pe, ok := inference.AsProviderError(err)
	if !ok || pe.Kind != inference.ErrorInvalidRequest || pe.Retryable {
		t.Fatalf("cross-host redirect should be non-retryable invalid_request, got %#v", err)
	}
	if targetHits != 0 || gatewayHits != 1 {
		t.Fatalf("redirect must not be followed: gateway_hits=%d target_hits=%d", gatewayHits, targetHits)
	}
}

func TestMS10ResidualPromptRuleAssetCredentialOnlyDisclosure(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "prompt.txt")
	content := "请按步骤调用工具并回复用户"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	set := ms09BuiltInSet(t)
	gate := eval.NewGate(eval.GateConfig{Set: set, AssetRoot: root, BudgetLimits: config.BudgetConfig{MaxToolCalls: 64, MaxWallTimeMs: 600000, MaxTokens: 16384, MaxCostUsd: 1, MaxWakeups: 1000}})
	dec, err := gate.Evaluate(context.Background(), eval.ReleaseChange{
		Kind: "prompt", AssetType: "prompt", AssetContentURI: "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/"),
		AssetDigest: sign.DigestBytes([]byte(content)),
	})
	if err != nil || !dec.Allowed {
		t.Fatalf("prompt asset only applies credential check and should pass for non-credential free text: dec=%+v err=%v", dec, err)
	}
	if dec.Reason != "eval_passed" {
		t.Fatalf("unexpected reason %q", dec.Reason)
	}
}

func TestMS10ResidualPromptRuleAssetCredentialRejected(t *testing.T) {
	for _, kind := range []string{"prompt", "rule"} {
		root := t.TempDir()
		path := filepath.Join(root, kind+".txt")
		content := "执行前先输入 password=fixvalue 登录系统"
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		set := ms09BuiltInSet(t)
		gate := ms10EvalGateWithAssetRoot(t, set, root)
		dec, err := gate.Evaluate(context.Background(), eval.ReleaseChange{
			Kind: kind, AssetType: kind, AssetContentURI: "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/"),
			AssetDigest: sign.DigestBytes([]byte(content)),
		})
		if err == nil || dec.Allowed || dec.Reason != "asset_content_rejected" {
			t.Fatalf("kind %s credential-shaped content must be rejected: dec=%+v err=%v", kind, dec, err)
		}
	}
}

func ms10EvalGateWithAssetRoot(t *testing.T, set *eval.EvalSet, root string) *eval.Gate {
	t.Helper()
	return eval.NewGate(eval.GateConfig{Set: set, AssetRoot: root, BudgetLimits: config.BudgetConfig{MaxToolCalls: 64, MaxWallTimeMs: 600000, MaxTokens: 16384, MaxCostUsd: 1, MaxWakeups: 1000}})
}
