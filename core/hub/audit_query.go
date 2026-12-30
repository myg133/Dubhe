package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentos/core/audit"
	"agentos/core/orchestration"
)

func (s *Service) QueryAudit(ctx context.Context, ident Identity, limit int, correlationID string) (map[string]any, *HubError) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	correlationID = strings.TrimSpace(correlationID)
	priv := hasAnyRole(ident.Roles, s.readRoles())
	var recs []audit.Record
	var matchedTasks []map[string]any
	if correlationID == "" {
		all, err := s.d.Audit.List(limit)
		if err != nil {
			return nil, NewError(CodeInternal, err.Error())
		}
		recs = all
	} else {
		var herr *HubError
		recs, matchedTasks, herr = s.queryCorrelationAudit(ident, priv, limit, correlationID)
		if herr != nil {
			return nil, herr
		}
	}
	out := filterVisibleAudit(recs, ident, priv)
	verify, _ := s.d.Audit.Verify()
	res := map[string]any{"records": out, "count": len(out), "chain": verify}
	if correlationID != "" {
		res["correlation_id"] = correlationID
		if matchedTasks == nil {
			matchedTasks = []map[string]any{}
		}
		res["tasks"] = matchedTasks
	}
	return res, nil
}

func filterVisibleAudit(recs []audit.Record, ident Identity, priv bool) []audit.Record {
	out := []audit.Record{}
	for _, r := range recs {
		if priv {
			out = append(out, r)
			continue
		}
		user := ""
		if r.Principal != nil {
			user = r.Principal.UserID
		}
		if r.RequesterID == ident.Subject || user == ident.Subject {
			out = append(out, r)
		}
	}
	return out
}

func (s *Service) queryCorrelationAudit(ident Identity, priv bool, limit int, correlationID string) ([]audit.Record, []map[string]any, *HubError) {
	all, err := s.d.Audit.List(0)
	if err != nil {
		return nil, nil, NewError(CodeInternal, err.Error())
	}
	taskIDs, tasks := s.correlationTasks(ident, priv, correlationID)
	recs := []audit.Record{}
	for _, r := range all {
		if r.CorrelationID == correlationID || (r.TaskID != "" && taskIDs[r.TaskID]) {
			recs = append(recs, r)
		}
	}
	if limit > 0 && len(recs) > limit {
		recs = recs[len(recs)-limit:]
	}
	return recs, tasks, nil
}

func (s *Service) correlationTasks(ident Identity, priv bool, correlationID string) (map[string]bool, []map[string]any) {
	ids := map[string]bool{}
	tasksOut := []map[string]any{}
	if s.d.State == nil {
		return ids, tasksOut
	}
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return ids, tasksOut
	}
	for _, t := range tasks {
		if t == nil || orchestration.TaskCorrelation(t) != correlationID {
			continue
		}
		ids[t.TaskID] = true
		if priv || t.Requester == ident.Subject || t.DeptID == ident.DeptID {
			tasksOut = append(tasksOut, map[string]any{
				"task_id": t.TaskID, "status": t.Status, "requester": t.Requester,
				"dept_id": t.DeptID, "correlation_id": correlationID, "federation": t.Federation,
			})
		}
	}
	return ids, tasksOut
}

func (s *Service) QueryUnknown(ctx context.Context, ident Identity) ([]map[string]any, *HubError) {
	recs, err := s.d.State.ListUnknown()
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	priv := hasAnyRole(ident.Roles, s.readRoles())
	out := []map[string]any{}
	for _, u := range recs {
		if !priv && u.TaskID != "" {
			if t, ok, _ := s.d.State.GetTask(u.TaskID); ok && t != nil && t.DeptID != ident.DeptID && t.Requester != ident.Subject {
				continue
			}
		}
		raw, _ := json.Marshal(u)
		m := map[string]any{}
		_ = json.Unmarshal(raw, &m)
		out = append(out, m)
	}
	return out, nil
}

func (s *Service) ResolveUnknown(ctx context.Context, ident Identity, req ResolveUnknownRequest) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if !s.isOps(ident) {
		return nil, Errorf(CodeForbidden, "principal %q lacks ops role for unknown resolution", ident.Subject)
	}
	if s.d.ResolveUnknown == nil {
		return nil, NewError(CodeStreamUnavailable, "unknown resolution unavailable")
	}
	rec, err := s.d.ResolveUnknown(ctx, orchestration.ResolveUnknownInput{
		TaskID: req.TaskID, RunID: req.RunID, StepID: req.StepID, Resolution: req.Resolution,
		Reason: req.Reason, Actor: ident.Subject,
	})
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "not found"):
			return nil, NewError(CodeNotFound, msg)
		case strings.Contains(msg, "already resolved"):
			return nil, NewError(CodeConflict, msg)
		default:
			return nil, NewError(CodeUnsupportedType, msg)
		}
	}
	raw, _ := json.Marshal(rec)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func (s *Service) RecordDegradation(ctx context.Context, ident Identity, rec DegradationRecord) error {
	detail := fmt.Sprintf("capability=%s from=%s to=%s reason=%s client_id=%s session_id=%s degraded:%s:%s->%s",
		rec.Capability, rec.From, rec.To, rec.Reason, rec.ClientID, rec.SessionID, rec.Capability, rec.From, rec.To)
	_, err := s.d.Audit.Append(audit.Record{
		EventType: audit.TypeDegradation, DeptID: ident.DeptID, RequesterID: ident.Subject,
		Principal: &audit.Principal{UserID: ident.Subject, ClientID: rec.ClientID, AgentID: "northbound"},
		TokenID:   ident.JTI, ActChain: append([]string(nil), ident.ActChain...),
		Decision: "degraded", TraceID: rec.TraceID, Detail: detail,
	})
	return err
}

type ResolveUnknownRequest struct {
	TaskID     string `json:"task_id"`
	RunID      string `json:"run_id"`
	StepID     string `json:"step_id"`
	Resolution string `json:"resolution"`
	Reason     string `json:"reason,omitempty"`
}

type DegradationRecord struct {
	Capability string `json:"capability"`
	From       string `json:"from"`
	To         string `json:"to"`
	Reason     string `json:"reason"`
	ClientID   string `json:"client_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	TraceID    string `json:"trace_id,omitempty"`
}
