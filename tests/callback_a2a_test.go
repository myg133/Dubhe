package tests

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/hub"
	"agentos/northbound"
	"agentos/northbound/adapters/a2a"
)

func setupCallbackA2AHub(t *testing.T, recv *cbReceiver, mutate func(*config.CallbackPushConfig)) (*cbTestEnv, *stubBackend, *tls.Config, string) {
	t.Helper()
	env := newCallbackTestEnv(t, recv, mutate)
	_, srv, stub, tlsCfg, base := newTestHubServer(t, func(o *northbound.Options) {
		o.Callback = env.svc
		o.PollInterval = 10 * time.Millisecond
	})
	adapter := a2a.New(srv)
	srv.SetA2A(adapter)
	env.svc.SetTaskBuilder(func(ctx context.Context, ident hub.Identity, taskID, contextID string) (map[string]any, bool) {
		task, herr := stub.QueryTask(ctx, ident, taskID)
		if herr != nil {
			return nil, false
		}
		return adapter.BuildTask(task, contextID), true
	})
	return env, stub, tlsCfg, base
}

func a2aCall(t *testing.T, base string, tlsCfg *tls.Config, token, method string, params any) (map[string]any, int) {
	t.Helper()
	return restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/a2a", token, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	})
}

func rpcErrorData(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	errObj, _ := resp["error"].(map[string]any)
	if errObj == nil {
		t.Fatalf("expected JSON-RPC error, got %v", resp)
	}
	data, _ := errObj["data"].(map[string]any)
	if data == nil {
		return map[string]any{}
	}
	return data
}

func forceTaskSucceeded(stub *stubBackend, taskID string) {
	stub.mu.Lock()
	if task := stub.tasks[taskID]; task != nil {
		task.Status = "succeeded"
		task.ModelSummary = "finished"
		task.ManifestID = "mf-" + taskID
		task.ManifestHash = "sha256:mf-" + taskID
	}
	stub.mu.Unlock()
}

func TestCallbackA2APushNotificationConfig(t *testing.T) {
	recv := newCallbackReceiver(t)
	_, stub, tlsCfg, base := setupCallbackA2AHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	stub.registerToken("tok-bob", hub.Identity{Subject: "bob", DeptID: "it-ops", Roles: []string{"approver"}, MaxSensitivity: "S1"})
	stub.registerToken("tok-carol", hub.Identity{Subject: "carol", DeptID: "other", Roles: []string{"viewer"}, MaxSensitivity: "S1"})
	intentRes, herr := stub.SubmitIntent(context.Background(), hub.Identity{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"}, hub.IntentRequest{Text: "a2a callback task", IdempotencyKey: "idem-a2a-1"})
	if herr != nil {
		t.Fatalf("submit intent: %v", herr)
	}
	taskID := intentRes.TaskID
	forceTaskSucceeded(stub, taskID)

	card, status := restCall(t, base, tlsCfg, http.MethodGet, "/.well-known/agent-card.json", "", nil)
	caps, _ := card["capabilities"].(map[string]any)
	if status != 200 || caps == nil || caps["pushNotifications"] != true {
		t.Fatalf("agent card pushNotifications must be true when enabled: %d %v", status, card)
	}

	setResp, status := a2aCall(t, base, tlsCfg, "tok-alice", "tasks/pushNotificationConfig/set", map[string]any{
		"taskId": taskID,
		"pushNotificationConfig": map[string]any{
			"id": "cb-a2a-1", "url": recv.hookURL() + "/a2a", "token": "a2a-token",
			"authentication": map[string]any{"schemes": []string{"Bearer"}},
		},
	})
	if status != 200 {
		t.Fatalf("a2a set status=%d resp=%v", status, setResp)
	}
	result, _ := setResp["result"].(map[string]any)
	if result == nil || result["taskId"] != taskID || result["state"] != hub.CallbackStateChallengePending {
		t.Fatalf("a2a set result unexpected: %v", setResp)
	}
	cfgView, _ := result["pushNotificationConfig"].(map[string]any)
	if cfgView == nil || cfgView["id"] != "cb-a2a-1" || cfgView["url"] != recv.hookURL()+"/a2a" {
		t.Fatalf("a2a set config view unexpected: %v", result)
	}
	secret, _ := result["signingSecret"].(string)
	secretRaw, derr := base64.RawURLEncoding.DecodeString(secret)
	if secret == "" || derr != nil || len(secretRaw) != 32 {
		t.Fatalf("server generated signingSecret unexpected: %q err=%v", secret, derr)
	}
	recv.setSecret(secretRaw)
	recv.waitChallenge(t, 3*time.Second)
	waitCallbackState(t, base, tlsCfg, "tok-alice", "cb-a2a-1", hub.CallbackStateActive, 3*time.Second)
	_, info := callbackState(t, base, tlsCfg, "tok-alice", "cb-a2a-1")
	if info["source"] != hub.CallbackSourceA2A || info["task_id"] != taskID || info["wire_profile"] != hub.CallbackProfileA2A {
		t.Fatalf("a2a callback summary unexpected: %v", info)
	}
	if strings.Contains(asJSON(info), secret) || strings.Contains(asJSON(info), "a2a-token") {
		t.Fatalf("callback summary leaked a2a secret/token: %v", info)
	}

	conflictResp, status := a2aCall(t, base, tlsCfg, "tok-alice", "tasks/pushNotificationConfig/set", map[string]any{
		"taskId": taskID,
		"pushNotificationConfig": map[string]any{
			"id": "cb-a2a-1", "url": recv.hookURL() + "/other", "token": "a2a-token",
		},
	})
	if status != http.StatusConflict || rpcErrorData(t, conflictResp)["code"] != hub.CodeConflict {
		t.Fatalf("duplicate id conflict unexpected: status=%d resp=%v", status, conflictResp)
	}
	resetResp, status := a2aCall(t, base, tlsCfg, "tok-alice", "pushNotificationConfig/set", map[string]any{
		"taskId": taskID,
		"pushNotificationConfig": map[string]any{
			"id": "cb-a2a-1", "url": recv.hookURL() + "/a2a", "token": "a2a-token",
		},
	})
	if status != 200 {
		t.Fatalf("idempotent re-set status=%d resp=%v", status, resetResp)
	}
	resetResult, _ := resetResp["result"].(map[string]any)
	if resetResult["state"] != hub.CallbackStateActive {
		t.Fatalf("idempotent re-set state=%v", resetResult["state"])
	}
	if _, has := resetResult["signingSecret"]; has {
		t.Fatalf("signingSecret must be returned only once: %v", resetResult)
	}

	getResp, _ := a2aCall(t, base, tlsCfg, "tok-alice", "tasks/pushNotificationConfig/get", map[string]any{
		"taskId": taskID, "pushNotificationConfigId": "cb-a2a-1",
	})
	getResult, _ := getResp["result"].(map[string]any)
	if getResult == nil || getResult["taskId"] != taskID {
		t.Fatalf("a2a get result unexpected: %v", getResp)
	}
	gotCfg, _ := getResult["pushNotificationConfig"].(map[string]any)
	if gotCfg == nil || gotCfg["id"] != "cb-a2a-1" || gotCfg["url"] != recv.hookURL()+"/a2a" {
		t.Fatalf("a2a get config unexpected: %v", getResult)
	}
	if strings.Contains(asJSON(getResp), secret) || strings.Contains(asJSON(getResp), "a2a-token") {
		t.Fatalf("a2a get leaked secret/token: %v", getResp)
	}
	missingResp, _ := a2aCall(t, base, tlsCfg, "tok-alice", "pushNotificationConfig/get", map[string]any{"taskId": taskID, "pushNotificationConfigId": "cb-missing"})
	if errObj, _ := missingResp["error"].(map[string]any); errObj == nil || toFloat(errObj["code"]) != -32001 {
		t.Fatalf("missing config get unexpected: %v", missingResp)
	}
	listResp, _ := a2aCall(t, base, tlsCfg, "tok-alice", "tasks/pushNotificationConfig/list", map[string]any{"taskId": taskID})
	listResult, _ := listResp["result"].([]any)
	if len(listResult) != 1 || strings.Contains(asJSON(listResp), secret) || strings.Contains(asJSON(listResp), "a2a-token") {
		t.Fatalf("a2a list unexpected: %v", listResp)
	}

	stub.AppendEvent("tasks", "S1", "alice", "it-ops", taskID, "", map[string]any{
		"task_id": taskID, "state": "succeeded", "status": "succeeded", "terminal": true, "summary": "done",
	})
	rec := recv.waitNotify(t, 3*time.Second)
	if rec.Path != "/hooks/dubhe/a2a" || rec.NotificationType != "task.terminal" || rec.Seq != "1" || !rec.SigValid || rec.Bearer != "a2a-token" {
		t.Fatalf("a2a notification transport unexpected: path=%s type=%s seq=%s sig=%v bearer=%q", rec.Path, rec.NotificationType, rec.Seq, rec.SigValid, rec.Bearer)
	}
	if _, hasV := rec.JSON["v"]; hasV {
		t.Fatalf("a2a payload must be a raw Task object without callback.v1 wrapper: %v", rec.JSON)
	}
	if rec.JSON["id"] != taskID || rec.JSON["kind"] != "task" {
		t.Fatalf("a2a task payload unexpected: %v", rec.JSON)
	}
	stObj, _ := rec.JSON["status"].(map[string]any)
	if stObj == nil || stObj["state"] != "completed" {
		t.Fatalf("a2a task status unexpected: %v", rec.JSON["status"])
	}
	meta, _ := rec.JSON["metadata"].(map[string]any)
	if meta == nil || meta["task_id"] != taskID {
		t.Fatalf("a2a task metadata unexpected: %v", rec.JSON["metadata"])
	}

	delResp, _ := a2aCall(t, base, tlsCfg, "tok-alice", "pushNotificationConfig/delete", map[string]any{"taskId": taskID, "pushNotificationConfigId": "cb-a2a-1"})
	if _, hasErr := delResp["error"]; hasErr {
		t.Fatalf("a2a delete failed: %v", delResp)
	}
	listAfter, _ := a2aCall(t, base, tlsCfg, "tok-alice", "tasks/pushNotificationConfig/list", map[string]any{"taskId": taskID})
	if len(asList(listAfter["result"])) != 0 {
		t.Fatalf("a2a list after delete unexpected: %v", listAfter)
	}
	state, _ := callbackState(t, base, tlsCfg, "tok-alice", "cb-a2a-1")
	if state != hub.CallbackStateRevoked {
		t.Fatalf("a2a callback state after delete=%q", state)
	}
	stub.AppendEvent("tasks", "S1", "alice", "it-ops", taskID, "", map[string]any{"task_id": taskID, "terminal": true, "state": "succeeded", "status": "succeeded"})
	recv.expectNoNotify(t, 120*time.Millisecond)

	schemeResp, _ := a2aCall(t, base, tlsCfg, "tok-alice", "tasks/pushNotificationConfig/set", map[string]any{
		"taskId": taskID,
		"pushNotificationConfig": map[string]any{
			"url": recv.hookURL() + "/bad-scheme", "authentication": map[string]any{"schemes": []string{"Basic"}},
		},
	})
	if rpcErrorData(t, schemeResp)["code"] != hub.CodeUnsupportedType {
		t.Fatalf("unsupported auth scheme unexpected: %v", schemeResp)
	}
	blockedResp, status := a2aCall(t, base, tlsCfg, "tok-alice", "tasks/pushNotificationConfig/set", map[string]any{
		"taskId": taskID,
		"pushNotificationConfig": map[string]any{
			"url": "http://127.0.0.1/hook", "signingSecret": cbTestSecretB64(),
		},
	})
	if status != http.StatusBadRequest || rpcErrorData(t, blockedResp)["code"] != hub.CodeCallbackRejected {
		t.Fatalf("a2a url blocked unexpected: status=%d resp=%v", status, blockedResp)
	}
	invisibleResp, _ := a2aCall(t, base, tlsCfg, "tok-carol", "tasks/pushNotificationConfig/set", map[string]any{
		"taskId": taskID,
		"pushNotificationConfig": map[string]any{
			"url": recv.hookURL() + "/invisible", "signingSecret": cbTestSecretB64(),
		},
	})
	if errObj, _ := invisibleResp["error"].(map[string]any); errObj == nil || toFloat(errObj["code"]) != -32001 {
		t.Fatalf("invisible task set unexpected: %v", invisibleResp)
	}

	msgResp, status := a2aCall(t, base, tlsCfg, "tok-alice", "message/send", map[string]any{
		"message": map[string]any{"role": "user", "messageId": "msg-a2a-2", "parts": []map[string]any{{"kind": "text", "text": "second a2a task"}}},
		"configuration": map[string]any{
			"pushNotificationConfig": map[string]any{
				"id": "cb-a2a-msg", "url": recv.hookURL() + "/a2amsg", "token": "msg-token", "signingSecret": cbTestSecretB64(),
			},
		},
	})
	if status != 200 {
		t.Fatalf("message/send status=%d resp=%v", status, msgResp)
	}
	msgResult, _ := msgResp["result"].(map[string]any)
	task2 := strAny(msgResult["id"])
	if task2 == "" {
		t.Fatalf("message/send result task missing: %v", msgResp)
	}
	recv.setSecret(cbTestSecretRaw)
	recv.waitChallenge(t, 3*time.Second)
	waitCallbackState(t, base, tlsCfg, "tok-alice", "cb-a2a-msg", hub.CallbackStateActive, 3*time.Second)
	_, info2 := callbackState(t, base, tlsCfg, "tok-alice", "cb-a2a-msg")
	if info2["task_id"] != task2 || info2["source"] != hub.CallbackSourceA2A {
		t.Fatalf("sendMessage push config summary unexpected: %v", info2)
	}
	forceTaskSucceeded(stub, task2)
	stub.AppendEvent("tasks", "S1", "alice", "it-ops", task2, "", map[string]any{"task_id": task2, "terminal": true, "state": "succeeded", "status": "succeeded"})
	rec2 := recv.waitNotify(t, 3*time.Second)
	if rec2.Path != "/hooks/dubhe/a2amsg" || rec2.Bearer != "msg-token" || !rec2.SigValid || rec2.JSON["id"] != task2 {
		t.Fatalf("sendMessage push notification unexpected: path=%s bearer=%q sig=%v id=%v", rec2.Path, rec2.Bearer, rec2.SigValid, rec2.JSON["id"])
	}
}
