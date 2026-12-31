package orchestration

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/inference"
	"agentos/core/store"
	"agentos/shared/federation"
	"agentos/shared/obs"
)

const (
	TaskReceived        = "received"
	TaskPlanning        = "planning"
	TaskRunning         = "running"
	TaskWaitingApproval = "waiting_approval"
	TaskWaitingInput    = "waiting_input"
	TaskWaitingBudget   = "waiting_budget"
	TaskCanceling       = "canceling"
	TaskSucceeded       = "succeeded"
	TaskFailed          = "failed"
	TaskCanceled        = "canceled"
	TaskRejected        = "rejected"
)

const (
	StepPending         = "pending"
	StepWaitingApproval = "waiting_approval"
	StepDispatched      = "dispatched"
	StepAcked           = "acked"
	StepSucceeded       = "succeeded"
	StepFailed          = "failed"
	StepTimedOut        = "timed_out"
	StepUnknown         = "unknown"
	StepReconciling     = "reconciling"
)

type TaskRunState struct {
	RunID        string       `json:"run_id"`
	Status       string       `json:"status"`
	Reason       string       `json:"reason,omitempty"`
	SkillRef     string       `json:"skill_ref,omitempty"`
	ModelProfile string       `json:"model_profile,omitempty"`
	ModelSummary string       `json:"model_summary,omitempty"`
	ManifestID   string       `json:"manifest_id,omitempty"`
	Steps        []*StepState `json:"steps"`
	ApprovalIDs  []string     `json:"approval_ids"`
	ReceiptIDs   []string     `json:"receipt_ids"`
	TokenUsage   int64        `json:"token_usage,omitempty"`
	CostUsd      float64      `json:"cost_usd,omitempty"`
	CreatedAtMs  int64        `json:"created_at_ms"`
	FinishedAtMs int64        `json:"finished_at_ms,omitempty"`
}

type TaskState struct {
	TaskID           string                  `json:"task_id"`
	RunID            string                  `json:"run_id"`
	WorkflowID       string                  `json:"workflow_id"`
	Status           string                  `json:"status"`
	Reason           string                  `json:"reason,omitempty"`
	TriggerID        string                  `json:"trigger_id"`
	PolicyVersion    string                  `json:"policy_version"`
	DeptID           string                  `json:"dept_id"`
	GoalID           string                  `json:"goal_id,omitempty"`
	Requester        string                  `json:"requester"`
	RequesterScope   []string                `json:"requester_scope"`
	MaxSensitivity   string                  `json:"max_sensitivity"`
	IntentSummary    string                  `json:"intent_summary"`
	ConversationID   string                  `json:"conversation_id,omitempty"`
	Source           string                  `json:"source"`
	SourceTouchpoint string                  `json:"source_touchpoint"`
	EventID          string                  `json:"event_id"`
	EventType        string                  `json:"event_type"`
	EventCursor      int64                   `json:"event_cursor"`
	DedupKey         string                  `json:"dedup_key"`
	TraceID          string                  `json:"trace_id"`
	SkillRef         string                  `json:"skill_ref,omitempty"`
	ModelTier        string                  `json:"model_tier,omitempty"`
	ModelProfile     string                  `json:"model_profile,omitempty"`
	ModelSummary     string                  `json:"model_summary,omitempty"`
	TokenUsage       int64                   `json:"token_usage"`
	CostUsd          float64                 `json:"cost_usd"`
	Budget           config.BudgetConfig     `json:"budget"`
	UsedToolCalls    int32                   `json:"used_tool_calls"`
	Steps            []*StepState            `json:"steps"`
	ApprovalIDs      []string                `json:"approval_ids"`
	ReceiptIDs       []string                `json:"receipt_ids"`
	Manifest         *Manifest               `json:"manifest,omitempty"`
	Runs             []*TaskRunState         `json:"runs,omitempty"`
	UserInputs       []string                `json:"user_inputs,omitempty"`
	WaitingPrompt    string                  `json:"waiting_prompt,omitempty"`
	Reconciled       bool                    `json:"reconciled"`
	UnknownReconcile bool                    `json:"unknown_reconciliation,omitempty"`
	BudgetReason     string                  `json:"budget_reason,omitempty"`
	BudgetStatus     string                  `json:"budget_status,omitempty"`
	BudgetPausedAtMs int64                   `json:"budget_paused_at_ms,omitempty"`
	BudgetExtensions int                     `json:"budget_extension_count,omitempty"`
	Compensations    []*CompensationRecord   `json:"compensations,omitempty"`
	TakenOver        bool                    `json:"taken_over,omitempty"`
	TakenOverBy      string                  `json:"taken_over_by,omitempty"`
	TakenOverAtMs    int64                   `json:"taken_over_at_ms,omitempty"`
	TakeoverPaused   bool                    `json:"takeover_paused,omitempty"`
	CreatedAtMs      int64                   `json:"created_at_ms"`
	UpdatedAtMs      int64                   `json:"updated_at_ms"`
	FinishedAtMs     int64                   `json:"finished_at_ms,omitempty"`
	Federation       *federation.TaskContext `json:"federation,omitempty"`
}

func TaskCorrelation(t *TaskState) string {
	if t == nil || t.Federation == nil {
		return ""
	}
	return t.Federation.CorrelationID
}

func TaskOriginRef(t *TaskState) *federation.OriginTaskRef {
	if t == nil || t.Federation == nil {
		return nil
	}
	return t.Federation.OriginTaskRef
}

type CompensationRecord struct {
	CompensationID         string          `json:"compensation_id"`
	TaskID                 string          `json:"task_id"`
	RunID                  string          `json:"run_id"`
	StepID                 string          `json:"step_id"`
	CompensationStepID     string          `json:"compensation_step_id"`
	ToolName               string          `json:"tool_name"`
	CompensationTool       string          `json:"compensation_tool"`
	TouchpointID           string          `json:"touchpoint_id"`
	OriginalIdempotencyKey string          `json:"original_idempotency_key,omitempty"`
	IdempotencyKey         string          `json:"idempotency_key"`
	Params                 json.RawMessage `json:"params,omitempty"`
	Status                 string          `json:"status"`
	Outcome                string          `json:"outcome,omitempty"`
	ReceiptID              string          `json:"receipt_id,omitempty"`
	ResultDigest           string          `json:"result_digest,omitempty"`
	Reason                 string          `json:"reason,omitempty"`
	ApprovalID             string          `json:"approval_id,omitempty"`
	RequestedBy            string          `json:"requested_by,omitempty"`
	TraceID                string          `json:"trace_id,omitempty"`
	RequestedAtMs          int64           `json:"requested_at_ms"`
	FinishedAtMs           int64           `json:"finished_at_ms,omitempty"`
}

func cloneSteps(steps []*StepState) []*StepState {
	if len(steps) == 0 {
		return []*StepState{}
	}
	raw, err := json.Marshal(steps)
	if err != nil {
		return append([]*StepState(nil), steps...)
	}
	var out []*StepState
	if err := json.Unmarshal(raw, &out); err != nil {
		return append([]*StepState(nil), steps...)
	}
	return out
}

type StepState struct {
	StepID           string          `json:"step_id"`
	Index            int             `json:"index"`
	ToolName         string          `json:"tool_name"`
	Params           json.RawMessage `json:"params"`
	PlanReason       string          `json:"plan_reason,omitempty"`
	ExpectedImpact   string          `json:"expected_impact,omitempty"`
	TouchpointID     string          `json:"touchpoint_id,omitempty"`
	SideEffect       string          `json:"side_effect,omitempty"`
	ArgsDigest       string          `json:"args_digest,omitempty"`
	IdempotencyKey   string          `json:"idempotency_key,omitempty"`
	Status           string          `json:"status"`
	ApprovalID       string          `json:"approval_id,omitempty"`
	ReceiptID        string          `json:"receipt_id,omitempty"`
	EvidenceID       string          `json:"evidence_id,omitempty"`
	Decision         string          `json:"decision,omitempty"`
	Outcome          string          `json:"outcome,omitempty"`
	ResultExcerpt    string          `json:"result_excerpt,omitempty"`
	Reason           string          `json:"reason,omitempty"`
	Attempts         int32           `json:"attempts"`
	IdempotentReplay bool            `json:"idempotent_replay,omitempty"`
	StartedAtMs      int64           `json:"started_at_ms,omitempty"`
	FinishedAtMs     int64           `json:"finished_at_ms,omitempty"`
}

type ManifestRef struct {
	Type      string `json:"type"`
	SkillRef  string `json:"skill_ref,omitempty"`
	Version   string `json:"version,omitempty"`
	Digest    string `json:"digest,omitempty"`
	Source    string `json:"source"`
	Reason    string `json:"reason,omitempty"`
	Signature string `json:"signature_status,omitempty"`
}

type Manifest struct {
	ManifestID            string                     `json:"manifest_id"`
	TaskID                string                     `json:"task_id"`
	RunID                 string                     `json:"run_id"`
	DeptID                string                     `json:"dept_id"`
	Requester             string                     `json:"requester"`
	CreatedAtMs           int64                      `json:"created_at_ms"`
	TriggerSource         string                     `json:"trigger_source"`
	IntentSummary         string                     `json:"intent_summary"`
	ActiveSkillRef        string                     `json:"active_skill_ref"`
	Refs                  []ManifestRef              `json:"refs"`
	ToolSchemaDigests     map[string]string          `json:"tool_schema_digests"`
	ModelProfile          string                     `json:"model_profile"`
	ModelTier             string                     `json:"model_tier"`
	PolicyDecision        string                     `json:"policy_decision"`
	PolicyVersion         string                     `json:"policy_version"`
	ApprovalTickets       []string                   `json:"approval_tickets"`
	Budget                config.BudgetConfig        `json:"budget"`
	StepIDs               []string                   `json:"step_ids"`
	Context               *contextasm.Bundle         `json:"context,omitempty"`
	PinnedVersions        *contextasm.PinnedVersions `json:"pinned_versions,omitempty"`
	PlanningMode          string                     `json:"planning_mode,omitempty"`
	CandidateToolCount    int                        `json:"candidate_tool_count,omitempty"`
	CandidateToolLimit    int                        `json:"candidate_tool_limit,omitempty"`
	CandidateToolsTrimmed int                        `json:"candidate_tools_trimmed,omitempty"`
	ContentGuard          *inference.Provenance      `json:"content_guard,omitempty"`
	ManifestHash          string                     `json:"manifest_hash"`
}

type UnknownRecord struct {
	TaskID         string `json:"task_id"`
	RunID          string `json:"run_id"`
	StepID         string `json:"step_id"`
	ToolName       string `json:"tool_name"`
	TouchpointID   string `json:"touchpoint_id"`
	IdempotencyKey string `json:"idempotency_key"`
	ArgsDigest     string `json:"args_digest"`
	Reason         string `json:"reason"`
	TraceID        string `json:"trace_id"`
	CreatedAtMs    int64  `json:"created_at_ms"`
	Status         string `json:"status"`
	Resolution     string `json:"resolution,omitempty"`
	ResolvedBy     string `json:"resolved_by,omitempty"`
	ResolvedAtMs   int64  `json:"resolved_at_ms,omitempty"`
}

const (
	KVModelProfile    = "runtime:model_profile"
	KVModelTier       = "runtime:model_tier"
	KVTriggerPolicies = "runtime:trigger_policies"
	KVBudgetPolicies  = "runtime:budget_policies"
	KVBridgePeers     = "runtime:bridge_peers"
)

func (s *StateStore) GetKVValue(key string) (string, bool, error) {
	var value string
	var found bool
	err := s.st.View(func(tx *store.Tx) error {
		raw := tx.Bucket([]byte(store.BKv)).Get([]byte(key))
		if raw != nil {
			value = string(raw)
			found = true
		}
		return nil
	})
	return value, found, err
}

func (s *StateStore) PutKVValue(key, value string) error {
	return s.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Put([]byte(key), []byte(value))
	})
}

func taskKey(id string) string { return id }

type StateStore struct {
	st  *store.Store
	now func() time.Time
}

func NewStateStore(st *store.Store) *StateStore {
	return &StateStore{st: st, now: time.Now}
}

func (s *StateStore) SetClock(fn func() time.Time) { s.now = fn }

var ErrTaskExists = errors.New("task already exists")

func (s *StateStore) CreateTask(t *TaskState) error {
	if err := config.ValidateCredential(t.IntentSummary); err != nil {
		return fmt.Errorf("task intent rejected by content policy: %w", err)
	}
	now := s.now().UnixMilli()
	if t.CreatedAtMs == 0 {
		t.CreatedAtMs = now
	}
	if t.UpdatedAtMs == 0 {
		t.UpdatedAtMs = now
	}
	err := s.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BTasks))
		if b.Get([]byte(taskKey(t.TaskID))) != nil {
			return ErrTaskExists
		}
		return store.PutJSON(b, taskKey(t.TaskID), t)
	})
	if err == nil {
		source := t.Source
		if source == "" {
			source = "unknown"
		}
		rec := obs.Default()
		rec.Counter("agentos.tasks.created", map[string]string{"source": source}, 1)
		rec.Log("info", "core.orchestration", "task_created", map[string]any{
			"trace_id": t.TraceID, "task_id": t.TaskID, "dept_id": t.DeptID, "source": source,
		})
	}
	return err
}

func (s *StateStore) GetTask(id string) (*TaskState, bool, error) {
	var t TaskState
	var found bool
	err := s.st.View(func(tx *store.Tx) error {
		var err error
		found, err = store.GetJSON(tx.Bucket([]byte(store.BTasks)), taskKey(id), &t)
		return err
	})
	if err != nil || !found {
		return nil, found, err
	}
	return &t, true, nil
}

func (s *StateStore) UpdateTask(id string, fn func(t *TaskState) error) (*TaskState, error) {
	var out TaskState
	err := s.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BTasks))
		found, err := store.GetJSON(b, taskKey(id), &out)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("task %s not found", id)
		}
		if err := fn(&out); err != nil {
			return err
		}
		out.UpdatedAtMs = s.now().UnixMilli()
		return store.PutJSON(b, taskKey(id), &out)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (t *TaskState) FindStep(stepID string) *StepState {
	for _, st := range t.Steps {
		if st.StepID == stepID {
			return st
		}
	}
	return nil
}

func (t *TaskState) IsTerminal() bool {
	switch t.Status {
	case TaskSucceeded, TaskFailed, TaskCanceled, TaskRejected:
		return true
	}
	return false
}

func (s *StateStore) ListTasks() ([]*TaskState, error) {
	var out []*TaskState
	err := s.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BTasks)).ForEach(func(k, v []byte) error {
			var t TaskState
			if err := json.Unmarshal(v, &t); err != nil {
				return err
			}
			out = append(out, &t)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAtMs == out[j].CreatedAtMs {
			return out[i].TaskID < out[j].TaskID
		}
		return out[i].CreatedAtMs < out[j].CreatedAtMs
	})
	return out, nil
}

func (s *StateStore) PutUnknown(rec *UnknownRecord) error {
	key := rec.TaskID + "/" + rec.RunID + "/" + rec.StepID
	return s.st.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BUnknown)), key, rec)
	})
}

func (s *StateStore) ListUnknown() ([]*UnknownRecord, error) {
	var out []*UnknownRecord
	err := s.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BUnknown)).ForEach(func(k, v []byte) error {
			var rec UnknownRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			out = append(out, &rec)
			return nil
		})
	})
	return out, err
}

func (s *StateStore) GetUnknown(taskID, runID, stepID string) (*UnknownRecord, bool, error) {
	var rec UnknownRecord
	var found bool
	err := s.st.View(func(tx *store.Tx) error {
		var err error
		found, err = store.GetJSON(tx.Bucket([]byte(store.BUnknown)), taskID+"/"+runID+"/"+stepID, &rec)
		return err
	})
	if err != nil || !found {
		return nil, found, err
	}
	return &rec, true, nil
}
