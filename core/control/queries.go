package control

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/obs"
)

type registryToolView struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	SideEffect  string   `json:"side_effect"`
	Sensitivity string   `json:"sensitivity"`
	Permissions []string `json:"permissions"`
	Idempotent  bool     `json:"idempotent"`
	Rollback    string   `json:"rollback"`
	InputSchema string   `json:"input_schema"`
}

type registrySkillView struct {
	SkillID         string   `json:"skill_id"`
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Purpose         string   `json:"purpose"`
	System          string   `json:"system"`
	Permissions     []string `json:"permissions"`
	Sensitivity     string   `json:"sensitivity"`
	BoundMCP        string   `json:"bound_mcp_server"`
	BoundTools      []string `json:"bound_tools"`
	Digest          string   `json:"digest"`
	HistoryVersions []string `json:"history_versions"`
}

type registryView struct {
	TouchpointID     string              `json:"touchpoint_id"`
	ManifestVersion  string              `json:"manifest_version"`
	OwnerDept        string              `json:"owner_dept"`
	Scope            string              `json:"scope"`
	Kind             string              `json:"kind,omitempty"`
	Builtin          bool                `json:"builtin"`
	Connected        bool                `json:"connected"`
	Quarantined      bool                `json:"quarantined"`
	QuarantineReason string              `json:"quarantine_reason,omitempty"`
	QuarantinedAtMs  int64               `json:"quarantined_at_ms,omitempty"`
	ConnectionID     string              `json:"connection_id,omitempty"`
	Warnings         []string            `json:"warnings,omitempty"`
	Tools            []registryToolView  `json:"tools"`
	Skills           []registrySkillView `json:"skills"`
	EventSources     []string            `json:"event_sources"`
}

func (s *Server) registryViews() []registryView {
	out := []registryView{}
	for _, info := range s.d.Reg.All() {
		v := registryView{
			TouchpointID: info.TouchpointID, ManifestVersion: info.ManifestVersion,
			OwnerDept: info.OwnerDept, Scope: info.Scope, Kind: info.Kind, Builtin: info.Builtin,
			Connected: info.Connected, Quarantined: info.Quarantined,
			QuarantineReason: info.QuarantineReason, QuarantinedAtMs: info.QuarantinedAtMs,
			ConnectionID: info.ConnectionID, Warnings: info.Warnings,
		}
		for _, t := range info.Manifest.GetTools() {
			v.Tools = append(v.Tools, registryToolView{
				Name: t.Name, Description: t.Description, SideEffect: t.SideEffect.String(),
				Sensitivity: t.Sensitivity, Permissions: t.Permissions, Idempotent: t.Idempotent,
				Rollback: t.Rollback, InputSchema: t.InputSchema,
			})
		}
		sort.Slice(v.Tools, func(i, j int) bool { return v.Tools[i].Name < v.Tools[j].Name })
		for _, sk := range info.Skills {
			v.Skills = append(v.Skills, registrySkillView{
				SkillID: sk.SkillId, Name: sk.Name, Version: sk.Version, Purpose: sk.Purpose,
				System: sk.System, Permissions: sk.Permissions, Sensitivity: sk.Sensitivity,
				BoundMCP: sk.BoundMcpServer, BoundTools: sk.BoundTools, Digest: sk.Digest,
				HistoryVersions: sk.HistoryVersions,
			})
		}
		for _, es := range info.EventSources {
			v.EventSources = append(v.EventSources, es.Source)
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) handleRegistry(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"touchpoints": s.registryViews()})
}

func (s *Server) handleObservability(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, obs.Default().Snapshot())
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	gwStatus := s.d.GW.Status()
	estop, _ := s.d.Gov.EstopState()
	lastSeq, _ := s.d.Store.LastEventSeq()
	dedupCount, _ := s.d.Store.DedupCount()
	unknown, _ := s.d.State.ListUnknown()
	tasks, _ := s.d.State.ListTasks()
	byStatus := map[string]int{}
	for _, t := range tasks {
		byStatus[t.Status]++
	}
	funnelSnap := s.d.Funnel.Snapshot()
	resp := map[string]any{
		"core_id":          s.d.Cfg.CoreID,
		"cold_start":       gwStatus.ColdStart,
		"gateway":          gwStatus,
		"estop":            estop,
		"funnel":           funnelSnap,
		"consumer_cursors": s.d.Disp.Cursors(),
		"backlog":          s.d.Disp.Backlog(),
		"credit":           gwStatus.Credit,
		"credit_action":    gwStatus.CreditAction,
		"last_event_seq":   lastSeq,
		"dedup_count":      dedupCount,
		"tasks": map[string]any{
			"total":     len(tasks),
			"by_status": byStatus,
		},
		"registry":      s.registryViews(),
		"unknown_queue": unknown,
	}
	if s.d.Bridge != nil {
		resp["bridge"] = s.d.Bridge.Status()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if tasks == nil {
		tasks = []*orchestration.TaskState{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, ok, err := s.d.State.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleGetManifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("task_id")
	t, ok, err := s.d.State.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok || t.Manifest == nil {
		writeErr(w, http.StatusNotFound, "not_found", "manifest not found")
		return
	}
	writeJSON(w, http.StatusOK, t.Manifest)
}

func (s *Server) handleSituation(w http.ResponseWriter, r *http.Request) {
	items := map[string]json.RawMessage{}
	err := s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSituation)).ForEach(func(k, v []byte) error {
			items[string(k)] = append(json.RawMessage(nil), v...)
			return nil
		})
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"situation": items})
}

func (s *Server) handleUnknown(w http.ResponseWriter, r *http.Request) {
	recs, err := s.d.State.ListUnknown()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if recs == nil {
		recs = []*orchestration.UnknownRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"unknown_queue": recs})
}

func (s *Server) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	list, err := s.d.Gov.ListApprovals(status)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []*governance.ApprovalRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": list})
}

func (s *Server) handleGetApproval(w http.ResponseWriter, r *http.Request) {
	rec, ok, err := s.d.Gov.GetApproval(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "approval not found")
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	correlationID := strings.TrimSpace(r.URL.Query().Get("correlation_id"))
	recs, tasks, err := s.auditRecords(limit, correlationID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	verify, _ := s.d.Audit.Verify()
	res := map[string]any{"records": recs, "count": len(recs), "chain": verify}
	if correlationID != "" {
		res["correlation_id"] = correlationID
		res["tasks"] = tasks
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) auditRecords(limit int, correlationID string) ([]audit.Record, []map[string]any, error) {
	if correlationID == "" {
		recs, err := s.d.Audit.List(limit)
		return recs, nil, err
	}
	all, err := s.d.Audit.List(0)
	if err != nil {
		return nil, nil, err
	}
	taskIDs, tasks := s.auditCorrelationTasks(correlationID)
	recs := []audit.Record{}
	for _, rec := range all {
		if rec.CorrelationID == correlationID || (rec.TaskID != "" && taskIDs[rec.TaskID]) {
			recs = append(recs, rec)
		}
	}
	if limit > 0 && len(recs) > limit {
		recs = recs[len(recs)-limit:]
	}
	return recs, tasks, nil
}

func (s *Server) auditCorrelationTasks(correlationID string) (map[string]bool, []map[string]any) {
	ids := map[string]bool{}
	out := []map[string]any{}
	if s.d.State == nil {
		return ids, out
	}
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return ids, out
	}
	for _, t := range tasks {
		if t == nil || orchestration.TaskCorrelation(t) != correlationID {
			continue
		}
		ids[t.TaskID] = true
		out = append(out, map[string]any{
			"task_id": t.TaskID, "status": t.Status, "requester": t.Requester,
			"dept_id": t.DeptID, "correlation_id": correlationID, "federation": t.Federation,
		})
	}
	return ids, out
}

func (s *Server) handleAuditVerify(w http.ResponseWriter, r *http.Request) {
	res, err := s.d.Audit.Verify()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
