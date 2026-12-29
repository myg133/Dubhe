package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/hub"
	"agentos/northbound"
)

type Adapter struct {
	Srv *northbound.Server
	Now func() time.Time
}

func New(srv *northbound.Server) *Adapter {
	return &Adapter{Srv: srv, Now: time.Now}
}

func MapTaskState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "received":
		return "submitted"
	case "planning", "running", "canceling":
		return "working"
	case "waiting_input", "waiting_approval", "waiting_budget":
		return "input-required"
	case "succeeded":
		return "completed"
	case "failed":
		return "failed"
	case "canceled":
		return "canceled"
	case "rejected":
		return "rejected"
	default:
		return "failed"
	}
}

func (a *Adapter) clock() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (a *Adapter) writeRPC(w http.ResponseWriter, id json.RawMessage, result any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	a.Srv.WriteJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func correlateErrorData(w http.ResponseWriter, data any) any {
	corr := w.Header().Get("X-Correlation-Id")
	if corr == "" {
		return data
	}
	m, ok := data.(map[string]any)
	if !ok || m == nil {
		return data
	}
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	out["correlation_id"] = corr
	return out
}

func (a *Adapter) writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string, data any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	a.Srv.WriteJSON(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0", "id": id, "error": rpcError{Code: code, Message: msg, Data: correlateErrorData(w, data)},
	})
}

func (a *Adapter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.Srv.WriteHubError(w, hub.NewError(hub.CodeNotFound, "a2a endpoint requires POST"))
		return
	}
	ident, herr := a.Srv.AuthenticateHTTP(r)
	if herr != nil {
		a.Srv.WriteHubError(w, herr)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(a.Srv.MaxMessageBytes())))
	_ = r.Body.Close()
	if err != nil {
		a.Srv.WriteHubError(w, hub.NewError(hub.CodeUnsupportedType, "read jsonrpc body: "+err.Error()))
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		a.writeRPCError(w, nil, -32700, "parse error: "+err.Error(), nil)
		return
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		a.writeRPCError(w, req.ID, -32600, "invalid jsonrpc version", nil)
		return
	}
	switch req.Method {
	case "SendMessage", "message/send":
		a.handleSendMessage(w, r, ident, req)
	case "SendStreamingMessage", "message/stream":
		a.handleStreaming(w, r, ident, req)
	case "GetTask", "tasks/get":
		a.handleGetTask(w, r, ident, req)
	case "ListTasks", "tasks/list":
		a.handleListTasks(w, r, ident, req)
	case "tasks/pushNotificationConfig/set", "pushNotificationConfig/set":
		a.handlePushSet(w, r, ident, req)
	case "tasks/pushNotificationConfig/get", "pushNotificationConfig/get":
		a.handlePushGet(w, r, ident, req)
	case "tasks/pushNotificationConfig/list", "pushNotificationConfig/list":
		a.handlePushList(w, r, ident, req)
	case "tasks/pushNotificationConfig/delete", "pushNotificationConfig/delete":
		a.handlePushDelete(w, r, ident, req)
	default:
		a.writeRPCError(w, req.ID, -32601, "method not found: "+req.Method, nil)
	}
}

type a2aPart struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
	Data any    `json:"data,omitempty"`
}

type a2aMessage struct {
	Role      string         `json:"role,omitempty"`
	Parts     []a2aPart      `json:"parts"`
	MessageID string         `json:"messageId,omitempty"`
	ContextID string         `json:"contextId,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

type sendParams struct {
	Message        *a2aMessage    `json:"message"`
	Metadata       map[string]any `json:"metadata,omitempty"`
	ContextID      string         `json:"contextId,omitempty"`
	MessageID      string         `json:"messageId,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	TaskHint       *hub.TaskHint  `json:"task_hint,omitempty"`
}

func (p *sendParams) messageText() string {
	if p.Message == nil {
		return ""
	}
	parts := []string{}
	for _, part := range p.Message.Parts {
		if part.Text != "" {
			parts = append(parts, part.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (p *sendParams) contextID() string {
	if p.ContextID != "" {
		return p.ContextID
	}
	if p.Message != nil && p.Message.ContextID != "" {
		return p.Message.ContextID
	}
	return "ctx-" + uuid.NewString()[:12]
}

func (p *sendParams) idemKey() string {
	if p.IdempotencyKey != "" {
		return p.IdempotencyKey
	}
	if p.Metadata != nil {
		if v, ok := p.Metadata["idempotency_key"].(string); ok && v != "" {
			return v
		}
	}
	if p.Message != nil && p.Message.MessageID != "" {
		return p.Message.MessageID
	}
	if p.MessageID != "" {
		return p.MessageID
	}
	return "a2a-" + uuid.NewString()[:12]
}

func (p *sendParams) hint() *hub.TaskHint {
	if p.TaskHint != nil {
		return p.TaskHint
	}
	if p.Metadata != nil {
		if v, ok := p.Metadata["task_hint"]; ok && v != nil {
			raw, err := json.Marshal(v)
			if err == nil {
				var h hub.TaskHint
				if json.Unmarshal(raw, &h) == nil {
					return &h
				}
			}
		}
	}
	if p.Message != nil && p.Message.Metadata != nil {
		if v, ok := p.Message.Metadata["task_hint"]; ok && v != nil {
			raw, err := json.Marshal(v)
			if err == nil {
				var h hub.TaskHint
				if json.Unmarshal(raw, &h) == nil {
					return &h
				}
			}
		}
	}
	return nil
}

func (a *Adapter) submitFromParams(ctx context.Context, ident hub.Identity, req *rpcRequest) (hub.IntentResult, string, *hub.HubError) {
	var params sendParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return hub.IntentResult{}, "", hub.NewError(hub.CodeUnsupportedType, "invalid SendMessage params: "+err.Error())
		}
	}
	text := strings.TrimSpace(params.messageText())
	if text == "" {
		return hub.IntentResult{}, "", hub.NewError(hub.CodeUnsupportedType, "message text is required")
	}
	intent := hub.IntentRequest{
		Text: text, IdempotencyKey: params.idemKey(), TaskHint: params.hint(),
		TraceID: strings.TrimSpace(ctxTraceID(ctx)),
	}
	res, herr := a.Srv.Backend().SubmitIntent(ctx, ident, intent)
	return res, params.contextID(), herr
}

func ctxTraceID(ctx context.Context) string {
	if v, ok := ctx.Value(traceKey{}).(string); ok {
		return v
	}
	return ""
}

type traceKey struct{}

func (a *Adapter) handleSendMessage(w http.ResponseWriter, r *http.Request, ident hub.Identity, req rpcRequest) {
	res, contextID, herr := a.submitFromParams(r.Context(), ident, &req)
	if herr != nil {
		status := herr.Status
		if status == 0 {
			status = hub.ErrorStatus(herr.Code)
		}
		a.writeRPCErrorWithStatus(w, status, req.ID, -32000, herr.Message, map[string]any{"code": herr.Code, "http_status": status})
		return
	}
	task, herr := a.Srv.Backend().QueryTask(r.Context(), ident, res.TaskID)
	if herr != nil {
		status := herr.Status
		if status == 0 {
			status = hub.ErrorStatus(herr.Code)
		}
		a.writeRPCErrorWithStatus(w, status, req.ID, -32000, herr.Message, map[string]any{"code": herr.Code, "http_status": status})
		return
	}
	if pushCfg := extractPushConfig(&req); pushCfg != nil {
		if _, perr := a.setTaskPushConfig(r.Context(), ident, res.TaskID, pushCfg); perr != nil {
			a.writePushError(w, req, perr)
			return
		}
	}
	a.writeRPC(w, req.ID, a.BuildTask(task, contextID))
}

func (a *Adapter) writeRPCErrorWithStatus(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string, data any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	a.Srv.WriteJSON(w, status, map[string]any{
		"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg, "data": correlateErrorData(w, data)},
	})
}

func (a *Adapter) handleGetTask(w http.ResponseWriter, r *http.Request, ident hub.Identity, req rpcRequest) {
	var params struct {
		ID        string `json:"id"`
		TaskID    string `json:"taskId"`
		ContextID string `json:"contextId"`
	}
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &params)
	}
	id := params.ID
	if id == "" {
		id = params.TaskID
	}
	if id == "" {
		a.writeRPCError(w, req.ID, -32602, "id is required", nil)
		return
	}
	task, herr := a.Srv.Backend().QueryTask(r.Context(), ident, id)
	if herr != nil {
		if herr.Code == hub.CodeTaskNotFound {
			a.writeRPCError(w, req.ID, -32001, "task not found", map[string]any{"task_id": id})
			return
		}
		status := herr.Status
		if status == 0 {
			status = hub.ErrorStatus(herr.Code)
		}
		a.writeRPCErrorWithStatus(w, status, req.ID, -32000, herr.Message, map[string]any{"code": herr.Code, "http_status": status})
		return
	}
	ctxID := params.ContextID
	if ctxID == "" {
		ctxID = id
	}
	a.writeRPC(w, req.ID, a.BuildTask(task, ctxID))
}

func (a *Adapter) handleListTasks(w http.ResponseWriter, r *http.Request, ident hub.Identity, req rpcRequest) {
	var params struct {
		ContextID string `json:"contextId"`
		Status    string `json:"status"`
		Limit     int    `json:"limit"`
	}
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &params)
	}
	hubStatus := ""
	if params.Status != "" {
		hubStatus = mapA2AStatusToHub(params.Status)
	}
	list, herr := a.Srv.Backend().ListTasks(r.Context(), ident, hub.TaskFilter{Status: hubStatus, Limit: params.Limit})
	if herr != nil {
		status := herr.Status
		if status == 0 {
			status = hub.ErrorStatus(herr.Code)
		}
		a.writeRPCErrorWithStatus(w, status, req.ID, -32000, herr.Message, map[string]any{"code": herr.Code, "http_status": status})
		return
	}
	tasks := make([]map[string]any, 0, len(list))
	for _, t := range list {
		ctxID := taskString(t, "task_id")
		if params.ContextID != "" {
			ctxID = params.ContextID
		}
		tasks = append(tasks, a.BuildTask(t, ctxID))
	}
	a.writeRPC(w, req.ID, map[string]any{"tasks": tasks, "nextPageToken": ""})
}

func mapA2AStatusToHub(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "submitted":
		return "received"
	case "working":
		return "running"
	case "input-required":
		return "waiting_approval"
	case "completed":
		return "succeeded"
	case "failed":
		return "failed"
	case "canceled":
		return "canceled"
	case "rejected":
		return "rejected"
	default:
		return state
	}
}

func taskString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		switch t := v.(type) {
		case string:
			return t
		case nil:
			return ""
		default:
			return fmt.Sprint(t)
		}
	}
	return ""
}

func taskInt64(m map[string]any, key string) int64 {
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(t, 10, 64)
		return n
	default:
		return 0
	}
}

func taskMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key]; ok {
		if mm, ok := v.(map[string]any); ok {
			return mm
		}
	}
	return nil
}

func (a *Adapter) BuildTask(t map[string]any, contextID string) map[string]any {
	taskID := taskString(t, "task_id")
	hubState := taskString(t, "status")
	now := a.clock().UnixMilli()
	summary := taskString(t, "model_summary")
	if summary == "" {
		summary = taskString(t, "reason")
	}
	if summary == "" {
		summary = taskString(t, "intent_summary")
	}
	messageText := summary
	statusObj := map[string]any{
		"state":     MapTaskState(hubState),
		"timestamp": time.UnixMilli(now).UTC().Format(time.RFC3339Nano),
	}
	if messageText != "" {
		statusObj["message"] = map[string]any{
			"role": "agent", "messageId": "msg-" + taskID, "kind": "message",
			"parts": []map[string]any{{"kind": "text", "text": messageText}},
		}
	}
	manifest := taskMap(t, "manifest")
	manifestID := taskString(t, "manifest_id")
	manifestHash := taskString(t, "manifest_hash")
	if manifest != nil {
		if manifestID == "" {
			manifestID = taskString(manifest, "manifest_id")
		}
		if manifestHash == "" {
			manifestHash = taskString(manifest, "manifest_hash")
		}
	}
	auditReceipt := t["audit_receipt"]
	artifacts := []map[string]any{}
	deterministic := []map[string]any{}
	if steps, ok := t["steps"].([]any); ok {
		for _, st := range steps {
			sm, _ := st.(map[string]any)
			if sm == nil {
				continue
			}
			deterministic = append(deterministic, map[string]any{
				"step_id": taskString(sm, "step_id"), "tool_name": taskString(sm, "tool_name"),
				"status": taskString(sm, "status"), "outcome": taskString(sm, "outcome"),
				"receipt_id": taskString(sm, "receipt_id"), "args_digest": taskString(sm, "args_digest"),
			})
		}
	}
	if manifestID != "" || auditReceipt != nil {
		parts := []map[string]any{}
		if manifestID != "" {
			parts = append(parts, map[string]any{"kind": "text", "text": manifestID})
		}
		artifacts = append(artifacts, map[string]any{
			"artifactId": "artifact-" + taskID,
			"name":       "manifest",
			"parts":      parts,
			"metadata": map[string]any{
				"task_id": taskID, "manifest_id": manifestID, "manifest_hash": manifestHash,
				"hash": manifestHash, "audit_receipt": auditReceipt,
			},
		})
	}
	out := map[string]any{
		"id": taskID, "contextId": contextID, "kind": "task",
		"status": statusObj, "artifacts": artifacts,
		"metadata": map[string]any{
			"task_id": taskID, "hub_state": hubState, "a2a_state": MapTaskState(hubState),
			"dept_id": taskString(t, "dept_id"), "requester": taskString(t, "requester"),
			"manifest_id": manifestID, "manifest_hash": manifestHash, "audit_receipt": auditReceipt,
			"trimmed": t["trimmed"] == true, "taken_over": t["taken_over"] == true,
			"steps": deterministic, "updated_at_ms": taskInt64(t, "updated_at_ms"),
		},
	}
	return out
}

func (a *Adapter) handleStreaming(w http.ResponseWriter, r *http.Request, ident hub.Identity, req rpcRequest) {
	res, contextID, herr := a.submitFromParams(r.Context(), ident, &req)
	if herr != nil {
		status := herr.Status
		if status == 0 {
			status = hub.ErrorStatus(herr.Code)
		}
		a.writeRPCErrorWithStatus(w, status, req.ID, -32000, herr.Message, map[string]any{"code": herr.Code, "http_status": status})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		a.writeRPCError(w, req.ID, -32603, "streaming unsupported by server", nil)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	idRaw := req.ID
	if len(idRaw) == 0 {
		idRaw = json.RawMessage("null")
	}
	emit := func(result any) {
		line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(idRaw), "result": result})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", string(line))
		flusher.Flush()
	}
	lastState := ""
	pollEvery := 40 * time.Millisecond
	deadline := time.NewTimer(25 * time.Second)
	defer deadline.Stop()
	for {
		task, herr := a.Srv.Backend().QueryTask(r.Context(), ident, res.TaskID)
		if herr != nil {
			if herr.Code == hub.CodeTaskNotFound {
				emit(map[string]any{"kind": "status-update", "taskId": res.TaskID, "contextId": contextID, "status": map[string]any{"state": "failed"}, "final": true})
				return
			}
		} else {
			built := a.BuildTask(task, contextID)
			statusObj, _ := built["status"].(map[string]any)
			state := ""
			if statusObj != nil {
				state, _ = statusObj["state"].(string)
			}
			hubState := taskString(task, "status")
			final := hubState == "succeeded" || hubState == "failed" || hubState == "canceled" || hubState == "rejected"
			if state != lastState || final {
				lastState = state
				ev := map[string]any{
					"kind": "status-update", "taskId": res.TaskID, "contextId": contextID,
					"status": statusObj, "final": final,
				}
				if final {
					ev["artifacts"] = built["artifacts"]
					ev["metadata"] = built["metadata"]
				}
				emit(ev)
			}
			if final {
				return
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			emit(map[string]any{"kind": "status-update", "taskId": res.TaskID, "contextId": contextID, "status": map[string]any{"state": "working"}, "final": true, "timeout": true})
			return
		case <-time.After(pollEvery):
		}
	}
}

var _ = traceKey{}
