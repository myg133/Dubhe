package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/federation"
	"agentos/shared/obs"
)

func (s *Service) skillFor(ident Identity, hint *TaskHint) (ownerTP string, skillID, version string, herr *HubError) {
	if s.d.Reg == nil {
		return "", "", "", NewError(CodeStreamUnavailable, "runtime registry unavailable")
	}
	if hint != nil && strings.TrimSpace(hint.TouchpointID) != "" && s.d.Reg.IsQuarantined(hint.TouchpointID) {
		return "", "", "", Errorf(CodeForbidden, "touchpoint %s is quarantined; new tasks rejected", hint.TouchpointID)
	}
	if hint != nil && strings.TrimSpace(hint.SkillID) != "" {
		owner, idx, found := s.d.Reg.FindSkill(hint.TouchpointID, hint.SkillID)
		if !found {
			return "", "", "", Errorf(CodeNotFound, "skill %q is not registered", hint.SkillID)
		}
		if s.d.Reg.IsQuarantined(owner) {
			return "", "", "", Errorf(CodeForbidden, "touchpoint %s is quarantined; new tasks rejected", owner)
		}
		if !governance.PermissionSatisfied(ident.Scope, idx.Permissions) {
			return "", "", "", Errorf(CodeForbidden, "requester lacks permission for skill %s", idx.SkillId)
		}
		if !sensitivityAllowed(ident.MaxSensitivity, idx.Sensitivity) {
			return "", "", "", Errorf(CodeForbidden, "skill %s sensitivity exceeds requester ceiling", idx.SkillId)
		}
		ver := hint.SkillVersion
		if ver == "" {
			ver = idx.Version
		}
		return owner, idx.SkillId, ver, nil
	}
	type candidate struct {
		owner string
		idx   *indexedSkill
	}
	var cands []candidate
	for _, info := range s.d.Reg.All() {
		if hint != nil && hint.TouchpointID != "" && info.TouchpointID != hint.TouchpointID {
			continue
		}
		for _, sk := range info.Skills {
			cands = append(cands, candidate{owner: info.TouchpointID, idx: &indexedSkill{
				SkillId: sk.SkillId, Version: sk.Version, Permissions: sk.Permissions, Sensitivity: sk.Sensitivity,
			}})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].idx.SkillId < cands[j].idx.SkillId })
	matched := false
	quarantinedOnly := false
	for _, c := range cands {
		if s.d.Reg.IsQuarantined(c.owner) {
			quarantinedOnly = true
			continue
		}
		if !governance.PermissionSatisfied(ident.Scope, c.idx.Permissions) || !sensitivityAllowed(ident.MaxSensitivity, c.idx.Sensitivity) {
			continue
		}
		matched = true
		return c.owner, c.idx.SkillId, c.idx.Version, nil
	}
	if len(cands) > 0 && !matched {
		if quarantinedOnly {
			return "", "", "", NewError(CodeForbidden, "candidate touchpoint is quarantined; new tasks rejected")
		}
		return "", "", "", NewError(CodeForbidden, "no registered skill is permitted for requester")
	}
	return "", "", "", NewError(CodeStreamUnavailable, "no registered skill available")
}

type indexedSkill struct {
	SkillId     string
	Version     string
	Permissions []string
	Sensitivity string
}

func (s *Service) SubmitIntent(ctx context.Context, ident Identity, req IntentRequest) (IntentResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return IntentResult{}, herr
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return IntentResult{}, NewError(CodeUnsupportedType, "intent text is required")
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		return IntentResult{}, NewError(CodeUnsupportedType, "idempotency_key is required")
	}
	if len(req.Text) > 16384 {
		return IntentResult{}, NewError(CodePayloadTooLarge, "intent text too large")
	}
	convID := strings.TrimSpace(req.ConversationID)
	if len(convID) > 256 {
		return IntentResult{}, NewError(CodeUnsupportedType, "conversation_id exceeds 256 characters")
	}
	goalID := ""
	if req.TaskHint != nil {
		goalID = strings.TrimSpace(req.TaskHint.GoalID)
	}
	if len(goalID) > 128 {
		return IntentResult{}, NewError(CodeUnsupportedType, "goal_id exceeds 128 characters")
	}
	if err := config.ValidateCredential(text); err != nil {
		return IntentResult{}, NewError(CodeUnsupportedType, "intent text rejected by content policy: "+err.Error())
	}
	if s.d.Reg != nil && req.TaskHint != nil && strings.TrimSpace(req.TaskHint.TouchpointID) != "" && s.d.Reg.IsQuarantined(strings.TrimSpace(req.TaskHint.TouchpointID)) {
		return IntentResult{}, Errorf(CodeForbidden, "touchpoint %s is quarantined; new tasks rejected", strings.TrimSpace(req.TaskHint.TouchpointID))
	}
	raw, _ := json.Marshal(map[string]any{
		"text": req.Text, "attachments": req.Attachments, "context_refs": req.ContextRefs, "task_hint": req.TaskHint,
	})
	sum := sha256.Sum256(raw)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	idemKey := "hub:idem:" + ident.Subject + ":" + req.IdempotencyKey
	var existing struct {
		Digest string `json:"digest"`
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	found := false
	if err := s.d.Store.View(func(tx *store.Tx) error {
		var err error
		found, err = store.GetJSON(tx.Bucket([]byte(store.BKv)), idemKey, &existing)
		return err
	}); err != nil {
		return IntentResult{}, NewError(CodeInternal, err.Error())
	}
	if found {
		if existing.Digest != digest {
			return IntentResult{}, NewError(CodeIdempotencyConflict, "same idempotency_key used with different intent content")
		}
		return IntentResult{TaskID: existing.TaskID, Status: existing.Status, IdempotencyKey: req.IdempotencyKey}, nil
	}
	if allowed, reason := s.d.Gov.AllowWakeupLayers(ident.DeptID, "northbound", "northbound-intent", 0, 0); !allowed {
		return IntentResult{}, Errorf(CodeRateLimited, "intent rate limited: %s", reason)
	}
	owner, skillID, version, herr := s.skillFor(ident, req.TaskHint)
	expectedSkill := ""
	if req.TaskHint != nil {
		expectedSkill = strings.TrimSpace(req.TaskHint.SkillID)
	}
	if herr != nil {
		matchResult := "unresolved"
		if expectedSkill != "" {
			matchResult = "mismatch"
		}
		obs.Default().Counter("agentos.quality.intent_skill_match", map[string]string{"channel": "intent", "result": matchResult}, 1)
		return IntentResult{}, herr
	}
	matchResult := "unresolved"
	if expectedSkill != "" {
		if expectedSkill == skillID {
			matchResult = "matched"
		} else {
			matchResult = "mismatch"
		}
	}
	obs.Default().Counter("agentos.quality.intent_skill_match", map[string]string{"channel": "intent", "result": matchResult}, 1)
	budget := s.d.Cfg.Budgets.Default
	modelTier := "mock"
	payload := map[string]any{}
	if req.TaskHint != nil {
		if req.TaskHint.ModelTier != "" {
			modelTier = req.TaskHint.ModelTier
		}
		if req.TaskHint.Context != nil {
			payload = req.TaskHint.Context
		}
		if req.TaskHint.MaxToolCalls > 0 {
			budget.MaxToolCalls = req.TaskHint.MaxToolCalls
		}
		if req.TaskHint.MaxWallTimeMs > 0 {
			budget.MaxWallTimeMs = req.TaskHint.MaxWallTimeMs
		}
	}
	if req.TaskHint != nil && req.TaskHint.TaskID != "" {
		if t, ok, err := s.d.State.GetTask(req.TaskHint.TaskID); err == nil && ok {
			if t.Requester != ident.Subject && !s.isOps(ident) {
				return IntentResult{}, NewError(CodeForbidden, "requester cannot supply input to another user's task")
			}
			if s.d.SignalInput == nil {
				return IntentResult{}, NewError(CodeStreamUnavailable, "task input signal unavailable")
			}
			if err := s.d.SignalInput(ctx, t.TaskID, text, ident.Subject); err != nil {
				return IntentResult{}, NewError(CodeStreamUnavailable, err.Error())
			}
			return IntentResult{TaskID: t.TaskID, Status: t.Status, IdempotencyKey: req.IdempotencyKey}, nil
		}
	}
	if s.d.Starter == nil {
		return IntentResult{}, NewError(CodeStreamUnavailable, "task starter unavailable")
	}
	eventID := "north-" + uuid.NewString()[:12]
	traceID := strings.TrimSpace(req.TraceID)
	if traceID == "" {
		traceID = obs.NewTraceID()
	}
	eventContext := map[string]any{
		"source":       "northbound",
		"event_type":   "intent.submit",
		"intent":       text,
		"payload":      payload,
		"attachments":  req.Attachments,
		"context_refs": req.ContextRefs,
	}
	if convID != "" {
		eventContext["conversation_id"] = convID
	}
	startReq := funnel.TaskStartRequest{
		TriggerID:        "northbound",
		PolicyVersion:    "northbound-v1",
		DeptID:           ident.DeptID,
		Requester:        ident.Subject,
		RequesterScope:   append([]string(nil), ident.Scope...),
		MaxSensitivity:   ident.MaxSensitivity,
		SourceTouchpoint: owner,
		Source:           "northbound",
		EventID:          eventID,
		EventType:        "intent.submit",
		DedupKey:         "north:" + ident.Subject + ":" + req.IdempotencyKey,
		TraceID:          traceID,
		IntentSummary:    text,
		TargetSkill:      skillID,
		SkillVersion:     version,
		ModelTier:        modelTier,
		Budget:           budget,
		ConversationID:   convID,
		GoalID:           goalID,
		OccurredAtMs:     s.nowMs(),
		EventContext:     eventContext,
		Federation:       req.Federation,
	}
	intentCtx, intentSpan := obs.StartSpan(obs.ContextWithTraceID(ctx, traceID), "hub.intent", "core.hub", map[string]string{
		"dept_id": ident.DeptID, "skill_id": skillID,
	})
	taskID, err := s.d.Starter.StartTask(intentCtx, startReq)
	if err != nil {
		intentSpan.End("error")
		return IntentResult{}, NewError(CodeStreamUnavailable, "start task: "+err.Error())
	}
	intentSpan.SetAttr("task_id", taskID)
	intentSpan.End("ok")
	obs.Default().Counter("agentos.wakeups", map[string]string{"trigger": "northbound-intent"}, 1)
	obs.Default().LogWithContext(intentCtx, "info", "core.hub", "intent_submitted", map[string]any{
		"task_id": taskID, "dept_id": ident.DeptID, "skill_id": skillID, "outcome": "accepted",
	})
	status := orchestration.TaskReceived
	if t, ok, gerr := s.d.State.GetTask(taskID); gerr == nil && ok && t.Status != "" {
		status = t.Status
	}
	rec := struct {
		Digest string `json:"digest"`
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}{Digest: digest, TaskID: taskID, Status: status}
	if err := s.d.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BKv)), idemKey, rec)
	}); err != nil {
		return IntentResult{}, NewError(CodeInternal, err.Error())
	}
	s.auditRecord(ident, audit.Record{
		EventType: audit.TypeIntent, TaskID: taskID, RunID: "run-1", PolicyIDVersion: "northbound-v1",
		Decision: "task_created", IdempotencyKey: req.IdempotencyKey, TraceID: traceID,
		Detail: fmt.Sprintf("source=northbound skill=%s@%s touchpoint=%s idempotency_key=%s", skillID, version, owner, req.IdempotencyKey),
	})
	return IntentResult{TaskID: taskID, Status: status, IdempotencyKey: req.IdempotencyKey}, nil
}

func (s *Service) SensoryInput(ctx context.Context, ident Identity, req SensoryInputRequest) (SensoryInputResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return SensoryInputResult{}, herr
	}
	if strings.TrimSpace(req.Ref) == "" {
		return SensoryInputResult{}, NewError(CodeUnsupportedType, "sensory.input ref is required")
	}
	switch req.Kind {
	case "clarification_answer", "selection", "upload", "takeover_request":
	default:
		return SensoryInputResult{}, Errorf(CodeUnsupportedType, "unknown sensory.input kind %q", req.Kind)
	}
	if req.Kind == "clarification_answer" || req.Kind == "selection" {
		text := ""
		switch v := req.Data.(type) {
		case string:
			text = v
		case map[string]any:
			if t, ok := v["text"].(string); ok {
				text = t
			}
		}
		taskID := req.Ref
		if t, ok, _ := s.d.State.GetTask(taskID); !ok || t == nil {
			return SensoryInputResult{}, NewError(CodeTaskNotFound, "task not found for ref "+req.Ref)
		}
		t, _, _ := s.d.State.GetTask(taskID)
		if t.Requester != ident.Subject && !s.isOps(ident) {
			return SensoryInputResult{}, NewError(CodeForbidden, "requester cannot supply input to another user's task")
		}
		if s.d.SignalInput == nil {
			return SensoryInputResult{}, NewError(CodeStreamUnavailable, "task input signal unavailable")
		}
		if err := s.d.SignalInput(ctx, taskID, text, ident.Subject); err != nil {
			return SensoryInputResult{}, NewError(CodeStreamUnavailable, err.Error())
		}
		s.auditRecord(ident, audit.Record{EventType: audit.TypeIntent, TaskID: taskID, Decision: "sensory_input", Detail: "kind=" + req.Kind})
		return SensoryInputResult{Ref: req.Ref, Kind: req.Kind, Status: "accepted"}, nil
	}
	if req.Kind == "takeover_request" {
		if _, herr := s.RequestTakeover(ctx, ident, "task", req.Ref, "sensory.input"); herr != nil {
			return SensoryInputResult{}, herr
		}
		return SensoryInputResult{Ref: req.Ref, Kind: req.Kind, Status: "accepted"}, nil
	}
	s.auditRecord(ident, audit.Record{EventType: audit.TypeIntent, Decision: "sensory_input", Detail: "kind=" + req.Kind + " ref=" + req.Ref})
	return SensoryInputResult{Ref: req.Ref, Kind: req.Kind, Status: "accepted"}, nil
}

type Attachment struct {
	Ref    string `json:"ref"`
	Name   string `json:"name,omitempty"`
	Digest string `json:"digest,omitempty"`
}

type TaskHint struct {
	SkillID       string         `json:"skill_id,omitempty"`
	SkillVersion  string         `json:"skill_version,omitempty"`
	TouchpointID  string         `json:"touchpoint_id,omitempty"`
	ModelTier     string         `json:"model_tier,omitempty"`
	Context       map[string]any `json:"context,omitempty"`
	TaskID        string         `json:"task_id,omitempty"`
	GoalID        string         `json:"goal_id,omitempty"`
	MaxToolCalls  int32          `json:"max_tool_calls,omitempty"`
	MaxWallTimeMs int64          `json:"max_wall_time_ms,omitempty"`
}

type IntentRequest struct {
	Text           string                  `json:"text"`
	Attachments    []Attachment            `json:"attachments,omitempty"`
	ContextRefs    []string                `json:"context_refs,omitempty"`
	IdempotencyKey string                  `json:"idempotency_key"`
	ConversationID string                  `json:"conversation_id,omitempty"`
	TaskHint       *TaskHint               `json:"task_hint,omitempty"`
	TraceID        string                  `json:"-"`
	Raw            map[string]any          `json:"-"`
	Federation     *federation.TaskContext `json:"-"`
}

type IntentResult struct {
	TaskID         string `json:"task_id"`
	Status         string `json:"status"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

type SensoryInputRequest struct {
	Ref  string `json:"ref"`
	Kind string `json:"kind"`
	Data any    `json:"data,omitempty"`
}

type SensoryInputResult struct {
	Ref    string `json:"ref"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}
