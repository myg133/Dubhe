package tests

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/northbound/adapters/a2a"
	"agentos/northbound/adapters/cli"
	"agentos/northbound/adapters/im"
)

type stubIMOutbound struct {
	mu   sync.Mutex
	seq  int
	msgs []map[string]any
}

func (s *stubIMOutbound) nextID() string {
	s.seq++
	return fmt.Sprintf("im-msg-%d", s.seq)
}

func (s *stubIMOutbound) SendText(ctx context.Context, chatID, text string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID()
	s.msgs = append(s.msgs, map[string]any{"kind": "text", "id": id, "chat_id": chatID, "text": text})
	return id, nil
}

func (s *stubIMOutbound) EditText(ctx context.Context, chatID, msgID, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, map[string]any{"kind": "edit_text", "id": msgID, "chat_id": chatID, "text": text})
	return nil
}

func (s *stubIMOutbound) SendCard(ctx context.Context, chatID string, card im.Card) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID()
	actions := make([]map[string]any, 0, len(card.Actions))
	for _, a := range card.Actions {
		actions = append(actions, map[string]any{"label": a.Label, "kind": a.Kind, "approval_id": a.ApprovalID, "args_digest": a.ArgsDigest, "ticket": a.Ticket})
	}
	s.msgs = append(s.msgs, map[string]any{"kind": "card", "id": id, "chat_id": chatID, "title": card.Title, "body": card.Body, "actions": actions})
	return id, nil
}

func (s *stubIMOutbound) EditCardResult(ctx context.Context, chatID, msgID, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, map[string]any{"kind": "card_result", "id": msgID, "chat_id": chatID, "text": text})
	return nil
}

func (s *stubIMOutbound) snapshot() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, len(s.msgs))
	copy(out, s.msgs)
	return out
}

func (s *stubIMOutbound) find(pred func(m map[string]any) bool) map[string]any {
	for _, m := range s.snapshot() {
		if pred(m) {
			return m
		}
	}
	return nil
}

func TestMS06AdaptersCLI(t *testing.T) {
	_, hubSrv, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bobOut := &bytes.Buffer{}
	bobResult := make(chan struct {
		dec    *hub.ApprovalDecisionResult
		prompt cli.ApprovalPrompt
		err    error
	}, 1)
	go func() {
		dec, prompt, err := cli.RunApproverOnce(ctx, cli.Options{
			BaseURL: base, Token: "bob-token", ClientID: "cli-bob", ClientType: "cli",
			Streaming: false, ApprovalUI: true, TLSConfig: tlsCfg, Out: bobOut,
			Confirmer: cli.StdinConfirmer{In: strings.NewReader("y\n"), Out: bobOut},
		})
		bobResult <- struct {
			dec    *hub.ApprovalDecisionResult
			prompt cli.ApprovalPrompt
			err    error
		}{dec, prompt, err}
	}()
	waitUntil(t, 3*time.Second, "bob cli session registered", func() bool {
		for _, s := range hubSrv.Store().ListSessions() {
			if s.Identity.Subject == "bob" {
				return true
			}
		}
		return false
	})

	aliceOut := &bytes.Buffer{}
	runResult := make(chan struct {
		res *cli.RunResult
		err error
	}, 1)
	go func() {
		res, err := cli.RunIntent(ctx, cli.Options{
			BaseURL: base, Token: "alice-token", ClientID: "cli-alice", ClientType: "cli",
			Streaming: false, ApprovalUI: false, TLSConfig: tlsCfg, Out: aliceOut,
		}, "cli intent for approval", "cli-e2e-1", &hub.TaskHint{SkillID: "skill-1"})
		runResult <- struct {
			res *cli.RunResult
			err error
		}{res, err}
	}()
	bobRes := <-bobResult
	if bobRes.err != nil || bobRes.dec == nil || bobRes.dec.Status != "approved" || bobRes.prompt.ToolName == "" {
		t.Fatalf("cli approver flow failed: %+v err=%v out=%s", bobRes, bobRes.err, bobOut.String())
	}
	aliceRes := <-runResult
	if aliceRes.err != nil || aliceRes.res == nil || aliceRes.res.Status != "succeeded" {
		t.Fatalf("cli intent flow failed: %+v err=%v out=%s", aliceRes, aliceRes.err, aliceOut.String())
	}
	if aliceRes.res.ManifestID == "" || len(aliceRes.res.Artifacts) == 0 {
		t.Fatalf("cli terminal artifacts missing: %+v", aliceRes.res)
	}
	out := aliceOut.String()
	if !strings.Contains(out, "[accepted]") || !strings.Contains(out, "waiting_approval") || !strings.Contains(out, "terminal") {
		t.Fatalf("cli line-buffered output missing stages:\n%s", out)
	}
	if !strings.Contains(bobOut.String(), "Approve") || !strings.Contains(bobOut.String(), "decision=approved") {
		t.Fatalf("cli tty confirmation output unexpected:\n%s", bobOut.String())
	}
}

func TestMS06AdaptersIMCardStub(t *testing.T) {
	_, hubSrv, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	out := &stubIMOutbound{}
	bridge := im.NewBridge(base, out)
	bridge.TLSConfig = tlsCfg
	bridge.ChunkLimit = 90
	hubSrv.SetIMWebhook(bridge)
	t.Cleanup(bridge.Close)

	connectResp, status := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/adapters/im/webhook", "", map[string]any{
		"type": "connect", "chat_id": "chat-bob", "user": "bob", "idp_token": "bob-token",
	})
	if status != 200 || connectResp["session_id"] == nil {
		t.Fatalf("im connect bob failed: %d %v", status, connectResp)
	}
	waitUntil(t, 3*time.Second, "im bob session registered", func() bool {
		for _, s := range hubSrv.Store().ListSessions() {
			if s.Identity.Subject == "bob" && s.ClientType == "im" {
				return true
			}
		}
		return false
	})

	intentResp, status := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/adapters/im/webhook", "", map[string]any{
		"type": "intent", "chat_id": "chat-alice", "user": "alice", "idp_token": "alice-token",
		"text":            "im cannot be too long; this intent text is intentionally a bit longer to exercise segmented message output",
		"idempotency_key": "im-intent-1",
		"task_hint":       map[string]any{"skill_id": "skill-1", "context": map[string]any{"k": "v"}},
	})
	if status != 200 || intentResp["task_id"] == nil {
		t.Fatalf("im intent failed: %d %v", status, intentResp)
	}
	taskID := asStr(intentResp["task_id"])

	var card map[string]any
	waitUntil(t, 4*time.Second, "im approval card sent to bob", func() bool {
		card = out.find(func(m map[string]any) bool {
			return m["kind"] == "card" && m["chat_id"] == "chat-bob"
		})
		return card != nil
	})
	actions := asList(card["actions"])
	if len(actions) != 2 {
		t.Fatalf("im card should have approve/reject actions: %v", card)
	}
	approve := asMap(actions[0])
	if approve["label"] != "Approve" || asStr(approve["approval_id"]) == "" || asStr(approve["args_digest"]) == "" || asStr(approve["ticket"]) == "" {
		t.Fatalf("im approve action missing binding fields: %v", approve)
	}
	approvalID := asStr(approve["approval_id"])
	argsDigest := asStr(approve["args_digest"])
	ticket := asStr(approve["ticket"])

	decResp, status := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/adapters/im/webhook", "", map[string]any{
		"type": "approval_decision", "chat_id": "chat-bob", "user": "bob", "idp_token": "bob-token",
		"approval_id": approvalID, "args_digest": argsDigest, "ticket": ticket, "decision": "approved",
	})
	if status != 200 || decResp["ok"] != true {
		t.Fatalf("im card approval failed: %d %v", status, decResp)
	}
	waitUntil(t, 4*time.Second, "im card result edited", func() bool {
		return out.find(func(m map[string]any) bool {
			return m["kind"] == "card_result" && m["chat_id"] == "chat-bob" &&
				strings.Contains(asStr(m["text"]), "approved") && strings.Contains(asStr(m["text"]), "final=true")
		}) != nil
	})
	termDeadline := time.Now().Add(4 * time.Second)
	termFound := false
	for time.Now().Before(termDeadline) && !termFound {
		termSucceeded := out.find(func(m map[string]any) bool {
			return asStr(m["chat_id"]) == "chat-alice" && (m["kind"] == "text" || m["kind"] == "edit_text") &&
				strings.Contains(asStr(m["text"]), "terminal: succeeded")
		}) != nil
		manifestSent := out.find(func(m map[string]any) bool {
			return asStr(m["chat_id"]) == "chat-alice" && (m["kind"] == "text" || m["kind"] == "edit_text") &&
				strings.Contains(asStr(m["text"]), "manifest: manifest-"+taskID)
		}) != nil
		termFound = termSucceeded && manifestSent
		if !termFound {
			time.Sleep(25 * time.Millisecond)
		}
	}
	if !termFound {
		raw, _ := json.Marshal(out.snapshot())
		t.Fatalf("im alice terminal missing; outbound=%s", string(raw))
	}
	progressFound := out.find(func(m map[string]any) bool {
		return asStr(m["chat_id"]) == "chat-alice" && strings.Contains(asStr(m["text"]), "Task "+taskID)
	})
	if progressFound == nil {
		t.Fatalf("im progress message missing for alice")
	}
	foundDeg := false
	for _, d := range stub.degradationList() {
		if d.Capability == "streaming_mode" || d.Capability == "media_mode" || d.Capability == "approval_mode" {
			foundDeg = true
		}
	}
	if !foundDeg {
		t.Fatalf("im adapter capability degradation audit missing")
	}

	if _, status := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/adapters/im/webhook", "", map[string]any{"type": "unknown", "chat_id": "chat-alice", "idp_token": "alice-token"}); status != 400 {
		t.Fatalf("unknown im webhook type must be 400, got %d", status)
	}
	if _, status := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/adapters/im/webhook", "", map[string]any{"type": "connect", "idp_token": "alice-token"}); status != 400 {
		t.Fatalf("missing im chat_id must be 400, got %d", status)
	}
	if _, status := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/adapters/im/webhook", "", map[string]any{"type": "connect", "chat_id": "chat-bad", "idp_token": "bad-token"}); status != 401 {
		t.Fatalf("im bad token must be 401, got %d", status)
	}
}

func a2aRPC(t *testing.T, base string, tlsCfg *tls.Config, token, id, method string, params any) (map[string]any, int) {
	t.Helper()
	body := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	resp, status := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/a2a", token, body)
	return resp, status
}

func TestMS06AdaptersA2AStubAndStateMapping(t *testing.T) {
	mapping := map[string]string{
		"received": "submitted", "planning": "working", "running": "working",
		"waiting_input": "input-required", "waiting_approval": "input-required", "waiting_budget": "input-required",
		"succeeded": "completed", "failed": "failed", "canceled": "canceled", "rejected": "rejected",
		"canceling": "working",
	}
	for hubState, want := range mapping {
		if got := a2a.MapTaskState(hubState); got != want {
			t.Fatalf("MapTaskState(%q) = %q, want %q", hubState, got, want)
		}
	}

	_, hubSrv, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	hubSrv.SetA2A(a2a.New(hubSrv))

	card, status := restCall(t, base, tlsCfg, http.MethodGet, "/.well-known/agent-card.json", "", nil)
	if status != 200 || card["name"] == nil {
		t.Fatalf("agent card fetch failed: %d %v", status, card)
	}

	_, status = a2aRPC(t, base, tlsCfg, "", "1", "SendMessage", map[string]any{
		"message": map[string]any{"role": "user", "parts": []map[string]any{{"kind": "text", "text": "x"}}},
	})
	if status != 401 {
		t.Fatalf("a2a without token must be 401, got %d", status)
	}

	sendResp, status := a2aRPC(t, base, tlsCfg, "alice-token", "req-1", "SendMessage", map[string]any{
		"message": map[string]any{
			"role": "user", "messageId": "a2a-idem-1", "contextId": "ctx-1",
			"parts":    []map[string]any{{"kind": "text", "text": "a2a intent"}},
			"metadata": map[string]any{"task_hint": map[string]any{"skill_id": "skill-1"}},
		},
	})
	if status != 200 || sendResp["error"] != nil {
		t.Fatalf("SendMessage failed: %d %v", status, sendResp)
	}
	result := asMap(sendResp["result"])
	taskID := asStr(result["id"])
	if taskID == "" || asStr(result["contextId"]) != "ctx-1" || result["kind"] != "task" {
		t.Fatalf("SendMessage result unexpected: %v", result)
	}
	st := asMap(result["status"])
	if st["state"] != "input-required" {
		t.Fatalf("waiting_approval must map to input-required, got %v", st)
	}
	meta := asMap(result["metadata"])
	if asStr(meta["hub_state"]) != "waiting_approval" || asStr(meta["task_id"]) != taskID {
		t.Fatalf("a2a metadata unexpected: %v", meta)
	}

	getResp, status := a2aRPC(t, base, tlsCfg, "alice-token", "req-2", "GetTask", map[string]any{"id": taskID})
	if status != 200 || getResp["error"] != nil {
		t.Fatalf("GetTask failed: %d %v", status, getResp)
	}
	getResult := asMap(getResp["result"])
	if getResult["id"] != taskID || asStr(asMap(getResult["status"])["state"]) != "input-required" {
		t.Fatalf("GetTask result unexpected: %v", getResult)
	}
	missingResp, status := a2aRPC(t, base, tlsCfg, "alice-token", "req-3", "GetTask", map[string]any{"id": "task-nope"})
	if status != 200 {
		t.Fatalf("GetTask missing should return JSON-RPC error with HTTP 200, got %d", status)
	}
	errObj := asMap(missingResp["error"])
	if errObj["code"] != float64(-32001) {
		t.Fatalf("GetTask missing must use -32001, got %v", missingResp)
	}

	listResp, status := a2aRPC(t, base, tlsCfg, "alice-token", "req-4", "ListTasks", map[string]any{})
	if status != 200 || listResp["error"] != nil {
		t.Fatalf("ListTasks failed: %d %v", status, listResp)
	}
	tasks := asList(asMap(listResp["result"])["tasks"])
	if len(tasks) != 1 || asMap(tasks[0])["id"] != taskID {
		t.Fatalf("ListTasks result unexpected: %v", listResp)
	}
	filtered, status := a2aRPC(t, base, tlsCfg, "alice-token", "req-5", "ListTasks", map[string]any{"status": "input-required"})
	if status != 200 || len(asList(asMap(filtered["result"])["tasks"])) != 1 {
		t.Fatalf("ListTasks input-required filter unexpected: %d %v", status, filtered)
	}
	filtered2, _ := a2aRPC(t, base, tlsCfg, "alice-token", "req-5b", "ListTasks", map[string]any{"status": "completed"})
	if len(asList(asMap(filtered2["result"])["tasks"])) != 0 {
		t.Fatalf("ListTasks completed filter should be empty: %v", filtered2)
	}
	unsup, status := a2aRPC(t, base, tlsCfg, "alice-token", "req-6", "NoSuchMethod", map[string]any{})
	if status != 200 || asMap(unsup["error"])["code"] != float64(-32601) {
		t.Fatalf("unsupported method must return -32601, got %d %v", status, unsup)
	}

	appsResp, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/approvals?status=pending", "bob-token", nil)
	var approvalID, argsDigest string
	for _, it := range asList(appsResp["approvals"]) {
		am := asMap(it)
		if asStr(am["task_id"]) == taskID {
			approvalID = asStr(am["approval_id"])
			argsDigest = asStr(am["args_digest"])
		}
	}
	if approvalID == "" {
		t.Fatalf("pending approval not found for a2a task")
	}
	decResp, status := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/approvals/"+approvalID+"/decision", "bob-token", map[string]any{
		"args_digest": argsDigest, "decision": "approved",
	})
	if status != 200 || decResp["status"] != "approved" {
		t.Fatalf("a2a task approval failed: %d %v", status, decResp)
	}
	completedResp, status := a2aRPC(t, base, tlsCfg, "alice-token", "req-7", "GetTask", map[string]any{"id": taskID})
	if status != 200 || completedResp["error"] != nil {
		t.Fatalf("GetTask completed failed: %d %v", status, completedResp)
	}
	completed := asMap(completedResp["result"])
	if asStr(asMap(completed["status"])["state"]) != "completed" {
		t.Fatalf("succeeded must map to completed: %v", completed)
	}
	artifacts := asList(completed["artifacts"])
	if len(artifacts) == 0 {
		t.Fatalf("completed task must include artifacts: %v", completed)
	}
	artifact := asMap(artifacts[0])
	am := asMap(artifact["metadata"])
	if asStr(am["manifest_id"]) != "manifest-"+taskID || asStr(am["manifest_hash"]) == "" || asStr(am["hash"]) == "" || am["audit_receipt"] == nil {
		t.Fatalf("artifact metadata missing manifest_id/hash/audit_receipt: %v", artifact)
	}
	parts := asList(artifact["parts"])
	if len(parts) == 0 || asStr(asMap(parts[0])["text"]) != "manifest-"+taskID {
		t.Fatalf("artifact parts missing manifest_id: %v", artifact)
	}
	cmeta := asMap(completed["metadata"])
	if asStr(cmeta["manifest_id"]) != "manifest-"+taskID || cmeta["audit_receipt"] == nil {
		t.Fatalf("task metadata missing manifest_id/audit_receipt: %v", cmeta)
	}

	streamReq, _ := http.NewRequest(http.MethodPost, base+"/hub/v1/a2a", strings.NewReader(fmt.Sprintf(
		`{"jsonrpc":"2.0","id":"stream-1","method":"SendStreamingMessage","params":{"message":{"role":"user","messageId":"a2a-stream-1","parts":[{"kind":"text","text":"a2a streaming"}]}}}`)))
	streamReq.Header.Set("Content-Type", "application/json")
	streamReq.Header.Set("Authorization", "Bearer alice-token")
	httpClient := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	doneApprove := make(chan struct{})
	go func() {
		defer close(doneApprove)
		deadline := time.Now().Add(6 * time.Second)
		var approvedTask string
		for time.Now().Before(deadline) {
			apResp, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/approvals?status=pending", "bob-token", nil)
			for _, it := range asList(apResp["approvals"]) {
				am := asMap(it)
				tid := asStr(am["task_id"])
				if tid != taskID && asStr(am["requester"]) == "alice" {
					approvedTask = tid
					_, stc := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/approvals/"+asStr(am["approval_id"])+"/decision", "bob-token", map[string]any{
						"args_digest": asStr(am["args_digest"]), "decision": "approved",
					})
					if stc == 200 {
						return
					}
				}
			}
			time.Sleep(40 * time.Millisecond)
		}
		_ = approvedTask
	}()
	streamResp, err := httpClient.Do(streamReq)
	if err != nil {
		t.Fatalf("SendStreamingMessage request: %v", err)
	}
	defer streamResp.Body.Close()
	if streamResp.StatusCode != 200 || !strings.Contains(streamResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("streaming response unexpected: %d %s", streamResp.StatusCode, streamResp.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(streamResp.Body)
	sawFinal := false
	sawWorkingOrInput := false
	var finalEvent map[string]any
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		ev := map[string]any{}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			continue
		}
		res := asMap(ev["result"])
		if asStr(res["kind"]) != "status-update" {
			continue
		}
		state := asStr(asMap(res["status"])["state"])
		if state == "input-required" || state == "working" {
			sawWorkingOrInput = true
		}
		if res["final"] == true {
			sawFinal = true
			finalEvent = res
			break
		}
	}
	<-doneApprove
	if !sawWorkingOrInput || !sawFinal {
		t.Fatalf("streaming events missing progress/final: workingOrInput=%v final=%v", sawWorkingOrInput, sawFinal)
	}
	if asStr(asMap(finalEvent["status"])["state"]) != "completed" {
		t.Fatalf("streaming final state should be completed: %v", finalEvent)
	}
	if len(asList(finalEvent["artifacts"])) == 0 {
		t.Fatalf("streaming final event missing artifacts: %v", finalEvent)
	}
}
