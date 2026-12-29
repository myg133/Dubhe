package control

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentos/core/config"
	"agentos/core/orchestration"
	"agentos/core/store"
)

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Actor  string `json:"actor"`
		Reason string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := config.ValidateCredential(req.Reason); err != nil {
		writeErr(w, http.StatusBadRequest, "cancel_failed", "cancel reason rejected by content policy: "+err.Error())
		return
	}
	if s.d.CancelTask == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "cancel task unavailable")
		return
	}
	status, err := s.d.CancelTask(r.Context(), id, principalFrom(r).Subject, req.Reason)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeErr(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeErr(w, http.StatusBadRequest, "cancel_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task_id": id, "status": status})
}

func (s *Server) handleTaskBudget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Decision string              `json:"decision"`
		Approver string              `json:"approver"`
		Comment  string              `json:"comment"`
		Extend   config.BudgetConfig `json:"extend"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Decision != "approved" && req.Decision != "rejected" {
		writeErr(w, http.StatusBadRequest, "bad_request", "decision must be approved or rejected")
		return
	}
	task, ok, err := s.d.State.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	if task.Status != orchestration.TaskWaitingBudget {
		writeErr(w, http.StatusConflict, "budget_error", "task is not waiting_budget: "+task.Status)
		return
	}
	resultBudget := task.Budget
	if req.Decision == "approved" {
		limits := config.EffectiveBudgetLimits(config.BudgetConfig{})
		if s.d.Cfg != nil {
			limits = config.EffectiveBudgetLimits(s.d.Cfg.Eval.BudgetLimits)
		}
		next, berr := config.ValidateBudgetExtension(task.Budget, req.Extend, limits)
		if berr != nil {
			writeErr(w, http.StatusBadRequest, "budget_error", berr.Error())
			return
		}
		resultBudget = next
	}
	approver := principalFrom(r).Subject
	if req.Decision == "approved" {
		ident, status, code, msg := s.resolveApproverIdentity(r, req.Approver)
		if status != 0 {
			writeErr(w, status, code, msg)
			return
		}
		if ident.Subject == task.Requester {
			writeErr(w, http.StatusForbidden, "budget_error", "requester cannot approve budget extension")
			return
		}
		if !s.d.Gov.ApproverAllowed(ident.Subject, ident.Roles) {
			writeErr(w, http.StatusForbidden, "budget_error", "approver is not in the allowed approver list or lacks approver role")
			return
		}
		approver = ident.Subject
	}
	if s.d.SignalBudget == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "budget signal unavailable")
		return
	}
	sig := orchestration.BudgetSignal{
		Decision: req.Decision, Extend: req.Extend, Approver: approver, Comment: req.Comment,
	}
	if err := s.d.SignalBudget(r.Context(), id, sig); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task_id": id, "decision": req.Decision, "signaled": true, "result_budget": resultBudget})
}

func (s *Server) handleTaskCompensate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Actor      string `json:"actor"`
		Reason     string `json:"reason"`
		ApprovalID string `json:"approval_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if s.d.CompensateTask == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "compensation unavailable")
		return
	}
	res, err := s.d.CompensateTask(r.Context(), orchestration.CompensateTaskInput{
		TaskID: id, Actor: principalFrom(r).Subject, Reason: req.Reason, ApprovalID: req.ApprovalID,
	})
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeErr(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeErr(w, http.StatusBadRequest, "compensation_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (s *Server) handleResolveUnknown(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req orchestration.ResolveUnknownInput
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req.Actor = principalFrom(r).Subject
	if s.d.ResolveUnknown == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "unknown resolution unavailable")
		return
	}
	rec, err := s.d.ResolveUnknown(r.Context(), req)
	if err != nil {
		msg := err.Error()
		status := http.StatusBadRequest
		if strings.Contains(msg, "not found") {
			status = http.StatusNotFound
		} else if strings.Contains(msg, "already resolved") {
			status = http.StatusConflict
		}
		writeErr(w, status, "unknown_error", msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "record": rec})
}

func (s *Server) handleRetentionCleanup(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.d.Cleanup == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "retention cleanup unavailable")
		return
	}
	var req struct {
		DryRun bool `json:"dry_run"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	stats, err := s.d.Cleanup(r.Context(), req.DryRun)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dry_run": req.DryRun, "stats": stats})
}

func (s *Server) handleStorageStats(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	out := map[string]any{"driver": strings.TrimSpace(s.d.Cfg.Storage.Driver)}
	if out["driver"] == "" {
		out["driver"] = "bbolt"
	}
	if strings.EqualFold(out["driver"].(string), "bbolt") {
		if info, err := os.Stat(filepath.Join(s.d.Cfg.DataDir, "core.db")); err == nil {
			out["db_bytes"] = info.Size()
		}
	}
	buckets := []string{
		store.BEvents, store.BEventSrc, store.BDedup, store.BTasks, store.BApprovals,
		store.BReceipts, store.BUnknown, store.BAudit, store.BArchive, store.BQuota,
		store.BKv, store.BMemories, store.BMemoryUsage, store.BAuditOutbox, store.BRevoked,
		store.BSituation, store.BSystems, store.BSitEntities, store.BSitAnomalies,
		store.BSitEdges, store.BSitCaps, store.BSitCorrections,
	}
	counts, err := s.d.Store.BucketCounts(buckets)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out["buckets"] = counts
	if s.d.Audit != nil {
		if verify, verr := s.d.Audit.Verify(); verr == nil {
			out["audit_chain"] = map[string]any{"valid": verify.Valid, "count": verify.Count, "last_hash": verify.LastHash}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAuditArchive(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req struct {
		CutoffMs int64 `json:"cutoff_ms"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	cutoff := req.CutoffMs
	if cutoff == 0 {
		days := s.d.Cfg.Retention.AuditHotRetentionDays
		if days < 0 {
			days = 0
		}
		cutoff = time.Now().UnixMilli() - days*86_400_000
	}
	archived, coldSeq, err := s.d.Audit.ArchiveBefore(cutoff)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "archived": archived, "cold_before_seq": coldSeq})
}

func (s *Server) handleAuditFlush(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	flushed, err := s.d.Audit.FlushOutbox()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "flushed": flushed, "pending": s.d.Audit.PendingOutbox()})
}
