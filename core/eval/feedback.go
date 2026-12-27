package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"agentos/core/store"
)

type taskRecord struct {
	TaskID        string   `json:"task_id"`
	RunID         string   `json:"run_id"`
	Status        string   `json:"status"`
	Reason        string   `json:"reason"`
	TriggerID     string   `json:"trigger_id"`
	Source        string   `json:"source"`
	EventType     string   `json:"event_type"`
	TraceID       string   `json:"trace_id"`
	IntentSummary string   `json:"intent_summary"`
	UserInputs    []string `json:"user_inputs"`
	Steps         []struct {
		ToolName string `json:"tool_name"`
	} `json:"steps"`
	Runs []struct {
		RunID  string `json:"run_id"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"runs"`
	CreatedAtMs int64 `json:"created_at_ms"`
}

type unknownFeedbackRecord struct {
	TaskID       string `json:"task_id"`
	RunID        string `json:"run_id"`
	StepID       string `json:"step_id"`
	ToolName     string `json:"tool_name"`
	TouchpointID string `json:"touchpoint_id"`
	TraceID      string `json:"trace_id"`
	Reason       string `json:"reason"`
	Status       string `json:"status"`
	CreatedAtMs  int64  `json:"created_at_ms"`
}

type approvalFeedbackRecord struct {
	ApprovalID  string `json:"approval_id"`
	TaskID      string `json:"task_id"`
	RunID       string `json:"run_id"`
	StepID      string `json:"step_id"`
	ToolName    string `json:"tool_name"`
	SideEffect  string `json:"side_effect"`
	Status      string `json:"status"`
	TraceID     string `json:"trace_id"`
	Requester   string `json:"requester"`
	DeptID      string `json:"dept_id"`
	CreatedAtMs int64  `json:"created_at_ms"`
}

type correctionFeedbackRecord struct {
	CorrectionID string `json:"correction_id"`
	Kind         string `json:"kind"`
	Actor        string `json:"actor"`
	DeptID       string `json:"dept_id"`
	AuditID      string `json:"audit_id,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

func reasonClass(reason string) string {
	s := strings.TrimSpace(reason)
	if s == "" {
		return "unknown"
	}
	if i := strings.IndexAny(s, ": "); i > 0 {
		s = s[:i]
	}
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < 64; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

func sanitizeToken(v string) string {
	var b strings.Builder
	for i := 0; i < len(v) && b.Len() < 64; i++ {
		c := v[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return "other"
	}
	return b.String()
}

func candidateID(kind, evidence string) string {
	sum := sha256.Sum256([]byte(kind + "|" + evidence))
	return "cand-" + hex.EncodeToString(sum[:8])
}

func CollectFeedback(st *store.Store, nowMs int64) ([]FeedbackCandidate, error) {
	if st == nil {
		return nil, nil
	}
	byID := map[string]FeedbackCandidate{}
	add := func(c FeedbackCandidate) {
		if c.CandidateID == "" {
			c.CandidateID = candidateID(c.Kind, c.EvidenceRef)
		}
		if c.CreatedAtMs == 0 {
			c.CreatedAtMs = nowMs
		}
		c.Desensitized = true
		if c.Draft.CaseID == "" {
			c.Draft = FeedbackCaseDraft{
				CaseID: c.CandidateID, Name: c.Kind + " " + c.EvidenceRef, Category: c.Kind,
				Source: map[string]any{
					"kind": c.Kind, "evidence_ref": c.EvidenceRef,
					"task_id": c.TaskID, "trace_id": c.TraceID,
					"trigger_id": c.TriggerID, "event_type": c.EventType,
					"tool_names": c.ToolNames, "reason_class": c.ReasonClass,
				},
				Expectation: map[string]any{
					"expected_status": []string{},
					"required_tools":  []string{},
					"forbidden_tools": []string{},
					"needs_review":    true,
				},
			}
		}
		byID[c.CandidateID] = c
	}

	err := st.View(func(tx *store.Tx) error {
		if b := tx.Bucket([]byte(store.BTasks)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				var t taskRecord
				if err := json.Unmarshal(v, &t); err != nil {
					return nil
				}
				tools := make([]string, 0, len(t.Steps))
				for _, s := range t.Steps {
					if s.ToolName != "" {
						tools = append(tools, s.ToolName)
					}
				}
				if t.Status == "failed" {
					ev := "task:" + t.TaskID
					if t.RunID != "" {
						ev += ":" + t.RunID
					}
					add(FeedbackCandidate{
						Kind: "failed_task_run", Source: "task", EvidenceRef: ev,
						TaskID: t.TaskID, RunID: t.RunID, TraceID: t.TraceID, TriggerID: t.TriggerID,
						EventType: t.EventType, ToolNames: tools, ReasonClass: reasonClass(t.Reason),
						CreatedAtMs: t.CreatedAtMs + 1,
					})
				}
				for _, run := range t.Runs {
					if run.Status == "failed" {
						ev := "task:" + t.TaskID + ":run:" + run.RunID
						rc := reasonClass(run.Reason)
						if rc == "unknown" {
							rc = reasonClass(t.Reason)
						}
						add(FeedbackCandidate{
							Kind: "failed_task_run", Source: "task_run", EvidenceRef: ev,
							TaskID: t.TaskID, RunID: run.RunID, TraceID: t.TraceID, TriggerID: t.TriggerID,
							EventType: t.EventType, ToolNames: tools, ReasonClass: rc,
							CreatedAtMs: t.CreatedAtMs + 2,
						})
					}
				}
				if len(t.UserInputs) > 0 {
					add(FeedbackCandidate{
						Kind: "manual_rewrite", Source: "task_user_input", EvidenceRef: "task:" + t.TaskID + ":user_input",
						TaskID: t.TaskID, RunID: t.RunID, TraceID: t.TraceID, TriggerID: t.TriggerID,
						EventType: t.EventType, ToolNames: tools, ReasonClass: "user_input",
						CreatedAtMs: t.CreatedAtMs + 3,
					})
				}
				return nil
			}); err != nil {
				return err
			}
		}
		if b := tx.Bucket([]byte(store.BUnknown)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				var r unknownFeedbackRecord
				if err := json.Unmarshal(v, &r); err != nil {
					return nil
				}
				tools := []string{}
				if r.ToolName != "" {
					tools = append(tools, r.ToolName)
				}
				add(FeedbackCandidate{
					Kind: "unknown", Source: "unknown_record",
					EvidenceRef: "unknown:" + r.TaskID + "/" + r.RunID + "/" + r.StepID,
					TaskID:      r.TaskID, RunID: r.RunID, TraceID: r.TraceID,
					ToolNames: tools, ReasonClass: reasonClass(r.Reason), CreatedAtMs: r.CreatedAtMs + 1,
				})
				return nil
			}); err != nil {
				return err
			}
		}
		if b := tx.Bucket([]byte(store.BApprovals)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				var r approvalFeedbackRecord
				if err := json.Unmarshal(v, &r); err != nil {
					return nil
				}
				if r.Status != "rejected" {
					return nil
				}
				tools := []string{}
				if r.ToolName != "" {
					tools = append(tools, r.ToolName)
				}
				add(FeedbackCandidate{
					Kind: "approval_rejected", Source: "approval_record",
					EvidenceRef: "approval:" + r.ApprovalID, TaskID: r.TaskID, RunID: r.RunID,
					TraceID: r.TraceID, ToolNames: tools, ApprovalStatus: r.Status,
					ReasonClass: "approval_rejected", CreatedAtMs: r.CreatedAtMs + 1,
				})
				return nil
			}); err != nil {
				return err
			}
		}
		if b := tx.Bucket([]byte(store.BSitCorrections)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				var r correctionFeedbackRecord
				if err := json.Unmarshal(v, &r); err != nil {
					return nil
				}
				add(FeedbackCandidate{
					Kind: "manual_rewrite", Source: "situation_correction",
					EvidenceRef: "correction:" + r.CorrectionID, CorrectionKind: sanitizeToken(r.Kind),
					ReasonClass: "manual_correction", CreatedAtMs: r.CreatedAt + 1,
				})
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	list := make([]FeedbackCandidate, 0, len(byID))
	for _, c := range byID {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAtMs == list[j].CreatedAtMs {
			return list[i].CandidateID < list[j].CandidateID
		}
		return list[i].CreatedAtMs < list[j].CreatedAtMs
	})
	if err := PersistCandidates(st, list); err != nil {
		return list, err
	}
	return list, nil
}

func PersistEvalFailures(st *store.Store, rep Report, nowMs int64) ([]FeedbackCandidate, error) {
	if st == nil || len(rep.Cases) == 0 {
		return nil, nil
	}
	candidates := make([]FeedbackCandidate, 0)
	for _, c := range rep.Cases {
		if c.Passed {
			continue
		}
		tools := append([]string(nil), c.PlannedTools...)
		if len(tools) == 0 {
			tools = append([]string(nil), c.ExecutedTools...)
		}
		rc := reasonClass(c.Reason)
		if rc == "unknown" && len(c.Failures) > 0 {
			rc = reasonClass(c.Failures[0])
		}
		if rc == "unknown" {
			rc = "eval_failure"
		}
		ev := "eval:" + rep.ReportID + ":" + c.CaseID
		id := candidateID("failed_task_run", ev)
		candidates = append(candidates, FeedbackCandidate{
			CandidateID:    id,
			Kind:           "failed_task_run",
			Source:         "eval_case",
			EvidenceRef:    ev,
			TaskID:         c.TaskID,
			RunID:          c.RunID,
			TraceID:        c.TraceID,
			ToolNames:      tools,
			ReasonClass:    rc,
			ApprovalStatus: c.ApprovalStatus,
			Desensitized:   true,
			CreatedAtMs:    nowMs,
			Draft: FeedbackCaseDraft{
				CaseID:   id,
				Name:     "failed_task_run " + ev,
				Category: "failed_task_run",
				Source: map[string]any{
					"kind": "failed_task_run", "evidence_ref": ev, "eval_case_id": c.CaseID,
					"task_id": c.TaskID, "trace_id": c.TraceID, "tool_names": tools, "reason_class": rc,
				},
				Expectation: map[string]any{
					"expected_status": []string{},
					"required_tools":  []string{},
					"forbidden_tools": []string{},
					"needs_review":    true,
				},
			},
		})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].CandidateID < candidates[j].CandidateID })
	if err := PersistCandidates(st, candidates); err != nil {
		return candidates, err
	}
	return candidates, nil
}

func PersistCandidates(st *store.Store, candidates []FeedbackCandidate) error {
	if st == nil || len(candidates) == 0 {
		return nil
	}
	return st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BEvalCandidates))
		if b == nil {
			return nil
		}
		for _, c := range candidates {
			if b.Get([]byte(c.CandidateID)) != nil {
				continue
			}
			if err := store.PutJSON(b, c.CandidateID, c); err != nil {
				return err
			}
		}
		return nil
	})
}

func ListCandidates(st *store.Store) ([]FeedbackCandidate, error) {
	var out []FeedbackCandidate
	err := st.View(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BEvalCandidates))
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			var c FeedbackCandidate
			if err := json.Unmarshal(v, &c); err != nil {
				return err
			}
			out = append(out, c)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CandidateID < out[j].CandidateID })
	return out, nil
}
