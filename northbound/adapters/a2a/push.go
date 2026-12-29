package a2a

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"agentos/core/hub"
)

type a2aPushAuth struct {
	Schemes     []string `json:"schemes,omitempty"`
	Credentials string   `json:"credentials,omitempty"`
}

type a2aPushConfig struct {
	ID             string       `json:"id,omitempty"`
	URL            string       `json:"url"`
	Token          string       `json:"token,omitempty"`
	Authentication *a2aPushAuth `json:"authentication,omitempty"`
	SigningSecret  string       `json:"signingSecret,omitempty"`
}

type sendConfiguration struct {
	PushNotificationConfig *a2aPushConfig `json:"pushNotificationConfig,omitempty"`
}

type pushSetParams struct {
	TaskID                 string         `json:"taskId"`
	ID                     string         `json:"id"`
	PushNotificationConfig *a2aPushConfig `json:"pushNotificationConfig"`
}

type pushLookupParams struct {
	TaskID                   string `json:"taskId"`
	ID                       string `json:"id"`
	PushNotificationConfigID string `json:"pushNotificationConfigId"`
}

func (a *Adapter) pushBackend() hub.CallbackBackend {
	if a.Srv == nil {
		return nil
	}
	return a.Srv.CallbackBackend()
}

func (a *Adapter) writePushError(w http.ResponseWriter, req rpcRequest, herr *hub.HubError) {
	status := herr.Status
	if status == 0 {
		status = hub.ErrorStatus(herr.Code)
	}
	a.writeRPCErrorWithStatus(w, status, req.ID, -32000, herr.Message, map[string]any{"code": herr.Code, "http_status": status})
}

func (a *Adapter) writeTaskNotFound(w http.ResponseWriter, req rpcRequest, taskID string) {
	a.writeRPCError(w, req.ID, -32001, "task not found", map[string]any{"task_id": taskID})
}

func extractPushConfig(req *rpcRequest) *a2aPushConfig {
	if len(req.Params) == 0 {
		return nil
	}
	var wrap struct {
		Configuration *sendConfiguration `json:"configuration"`
	}
	if err := json.Unmarshal(req.Params, &wrap); err != nil || wrap.Configuration == nil {
		return nil
	}
	return wrap.Configuration.PushNotificationConfig
}

func buildPushDeclaration(taskID string, cfg *a2aPushConfig) (hub.CallbackDeclaration, bool, *hub.HubError) {
	var decl hub.CallbackDeclaration
	if cfg == nil || strings.TrimSpace(cfg.URL) == "" {
		return decl, false, hub.NewError(hub.CodeUnsupportedType, "pushNotificationConfig.url is required")
	}
	bearer := cfg.Token
	if cfg.Authentication != nil {
		for _, scheme := range cfg.Authentication.Schemes {
			if strings.ToLower(strings.TrimSpace(scheme)) != "bearer" {
				return decl, false, hub.NewError(hub.CodeUnsupportedType, "unsupported pushNotificationConfig.authentication scheme")
			}
		}
		if bearer == "" && cfg.Authentication.Credentials != "" {
			bearer = cfg.Authentication.Credentials
		}
	}
	generate := cfg.SigningSecret == ""
	decl = hub.CallbackDeclaration{
		URL:        cfg.URL,
		Credential: &hub.CallbackCredential{HMACSecret: cfg.SigningSecret, BearerToken: bearer},
		Notify: &hub.CallbackNotify{
			Types:   []string{hub.CallbackTypeApprovalRequest, hub.CallbackTypeEvent, hub.CallbackTypeTaskTerminal},
			Topics:  []string{"approvals", "tasks"},
			Filters: map[string]any{"task_id": taskID},
		},
	}
	return decl, generate, nil
}

func (a *Adapter) setTaskPushConfig(ctx context.Context, ident hub.Identity, taskID string, cfg *a2aPushConfig) (hub.CallbackRegisterResult, *hub.HubError) {
	var res hub.CallbackRegisterResult
	cb := a.pushBackend()
	if cb == nil {
		return res, hub.NewError(hub.CodeCallbackRejected, "callback push is not enabled")
	}
	decl, generate, herr := buildPushDeclaration(taskID, cfg)
	if herr != nil {
		return res, herr
	}
	return cb.CallbackRegister(ctx, ident, hub.CallbackRegisterRequest{
		ClientID: "a2a", Source: hub.CallbackSourceA2A, WireProfile: hub.CallbackProfileA2A,
		TaskID: taskID, RequestedID: strings.TrimSpace(cfg.ID), GenerateSecret: generate, Declaration: decl,
	})
}

func pushConfigView(id, url string) map[string]any {
	return map[string]any{"id": id, "url": url}
}

func (a *Adapter) handlePushSet(w http.ResponseWriter, r *http.Request, ident hub.Identity, req rpcRequest) {
	var params pushSetParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			a.writeRPCError(w, req.ID, -32602, "invalid params: "+err.Error(), nil)
			return
		}
	}
	taskID := strings.TrimSpace(params.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(params.ID)
	}
	if taskID == "" || params.PushNotificationConfig == nil {
		a.writeRPCError(w, req.ID, -32602, "taskId and pushNotificationConfig are required", nil)
		return
	}
	if _, herr := a.Srv.Backend().QueryTask(r.Context(), ident, taskID); herr != nil {
		if herr.Code == hub.CodeTaskNotFound || herr.Code == hub.CodeForbidden {
			a.writeTaskNotFound(w, req, taskID)
			return
		}
		a.writePushError(w, req, herr)
		return
	}
	res, herr := a.setTaskPushConfig(r.Context(), ident, taskID, params.PushNotificationConfig)
	if herr != nil {
		a.writePushError(w, req, herr)
		return
	}
	result := map[string]any{
		"taskId":                 taskID,
		"pushNotificationConfig": pushConfigView(res.Record.CallbackID, params.PushNotificationConfig.URL),
		"state":                  res.Welcome.State,
	}
	if res.Welcome.State == hub.CallbackStateRejected && res.Welcome.Reason != "" {
		result["reason"] = res.Welcome.Reason
	}
	if res.Welcome.ChallengeID != "" {
		result["challenge_id"] = res.Welcome.ChallengeID
	}
	if res.Welcome.ExpiresAtMs > 0 {
		result["expires_at_ms"] = res.Welcome.ExpiresAtMs
	}
	if res.SigningSecret != "" {
		result["signingSecret"] = res.SigningSecret
	}
	a.writeRPC(w, req.ID, result)
}

func (a *Adapter) taskPushSubs(ident hub.Identity, taskID string) []hub.CallbackSubInfo {
	cb := a.pushBackend()
	if cb == nil {
		return nil
	}
	out := []hub.CallbackSubInfo{}
	for _, sub := range cb.CallbackList(ident) {
		if sub.Source == hub.CallbackSourceA2A && sub.TaskID == taskID && sub.State != hub.CallbackStateRevoked {
			out = append(out, sub)
		}
	}
	return out
}

func pickPushSub(subs []hub.CallbackSubInfo, id string) (hub.CallbackSubInfo, bool) {
	if id == "" {
		if len(subs) == 1 {
			return subs[0], true
		}
		return hub.CallbackSubInfo{}, false
	}
	for _, sub := range subs {
		if sub.CallbackID == id {
			return sub, true
		}
	}
	return hub.CallbackSubInfo{}, false
}

func (a *Adapter) handlePushGet(w http.ResponseWriter, r *http.Request, ident hub.Identity, req rpcRequest) {
	var params pushLookupParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			a.writeRPCError(w, req.ID, -32602, "invalid params: "+err.Error(), nil)
			return
		}
	}
	taskID := strings.TrimSpace(params.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(params.ID)
	}
	if taskID == "" {
		a.writeRPCError(w, req.ID, -32602, "taskId is required", nil)
		return
	}
	if _, herr := a.Srv.Backend().QueryTask(r.Context(), ident, taskID); herr != nil {
		if herr.Code == hub.CodeTaskNotFound || herr.Code == hub.CodeForbidden {
			a.writeTaskNotFound(w, req, taskID)
			return
		}
		a.writePushError(w, req, herr)
		return
	}
	sub, ok := pickPushSub(a.taskPushSubs(ident, taskID), strings.TrimSpace(params.PushNotificationConfigID))
	if !ok {
		a.writeRPCError(w, req.ID, -32001, "push notification config not found", map[string]any{"task_id": taskID})
		return
	}
	a.writeRPC(w, req.ID, map[string]any{
		"taskId":                 taskID,
		"pushNotificationConfig": pushConfigView(sub.CallbackID, sub.URL),
		"state":                  sub.State,
	})
}

func (a *Adapter) handlePushList(w http.ResponseWriter, r *http.Request, ident hub.Identity, req rpcRequest) {
	var params pushLookupParams
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &params)
	}
	taskID := strings.TrimSpace(params.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(params.ID)
	}
	if taskID == "" {
		a.writeRPCError(w, req.ID, -32602, "taskId is required", nil)
		return
	}
	if _, herr := a.Srv.Backend().QueryTask(r.Context(), ident, taskID); herr != nil {
		if herr.Code == hub.CodeTaskNotFound || herr.Code == hub.CodeForbidden {
			a.writeTaskNotFound(w, req, taskID)
			return
		}
		a.writePushError(w, req, herr)
		return
	}
	subs := a.taskPushSubs(ident, taskID)
	list := make([]map[string]any, 0, len(subs))
	for _, sub := range subs {
		list = append(list, map[string]any{
			"taskId":                 taskID,
			"pushNotificationConfig": pushConfigView(sub.CallbackID, sub.URL),
			"state":                  sub.State,
		})
	}
	a.writeRPC(w, req.ID, list)
}

func (a *Adapter) handlePushDelete(w http.ResponseWriter, r *http.Request, ident hub.Identity, req rpcRequest) {
	var params pushLookupParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			a.writeRPCError(w, req.ID, -32602, "invalid params: "+err.Error(), nil)
			return
		}
	}
	taskID := strings.TrimSpace(params.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(params.ID)
	}
	cfgID := strings.TrimSpace(params.PushNotificationConfigID)
	if taskID == "" || cfgID == "" {
		a.writeRPCError(w, req.ID, -32602, "taskId and pushNotificationConfigId are required", nil)
		return
	}
	if _, herr := a.Srv.Backend().QueryTask(r.Context(), ident, taskID); herr != nil {
		if herr.Code == hub.CodeTaskNotFound || herr.Code == hub.CodeForbidden {
			a.writeTaskNotFound(w, req, taskID)
			return
		}
		a.writePushError(w, req, herr)
		return
	}
	sub, ok := pickPushSub(a.taskPushSubs(ident, taskID), cfgID)
	if !ok {
		a.writeRPCError(w, req.ID, -32001, "push notification config not found", map[string]any{"task_id": taskID})
		return
	}
	cb := a.pushBackend()
	if cb == nil {
		a.writeRPCError(w, req.ID, -32001, "push notification config not found", nil)
		return
	}
	if herr := cb.CallbackRevoke(ident, sub.CallbackID, ""); herr != nil {
		a.writePushError(w, req, herr)
		return
	}
	a.writeRPC(w, req.ID, nil)
}
