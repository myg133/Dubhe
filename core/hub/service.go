package hub

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/memory"
	"agentos/core/notify"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type ApprovalNotifier interface {
	Notify(notice notify.Notice) bool
	ReminderDue(approvalID string, expiresAtMs, nowMs, remindBeforeMs int64) bool
}

type Deps struct {
	Cfg              *config.Config
	Gov              *governance.Governance
	State            *orchestration.StateStore
	Audit            *audit.Logger
	Store            *store.Store
	Reg              *registry.Registry
	Funnel           *funnel.Evaluator
	Starter          funnel.TaskStarter
	HasOrchestrator  bool
	CancelTask       func(ctx context.Context, taskID, actor, reason string) (string, error)
	SignalApproval   func(ctx context.Context, taskID string, sig orchestration.ApprovalSignal) error
	SignalInput      func(ctx context.Context, taskID, text, actor string) error
	SignalTakeover   func(ctx context.Context, taskID string, sig orchestration.TakeoverSignal) error
	NotifyEstop      func(ctx context.Context, scope, target, reason string) int
	SendCommand      func(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error)
	RuntimeStatus    func() map[string]any
	GovernanceStatus func() map[string]any
	ResolveUnknown   func(ctx context.Context, in orchestration.ResolveUnknownInput) (*orchestration.UnknownRecord, error)
	Now              func() time.Time
	Situation        *situation.Service
	Memory           *memory.Service
	TerminalHook     func(task *orchestration.TaskState)
	BaseURL          string
	Notifier         ApprovalNotifier
	BridgeStatus     func() map[string]any
}

type Service struct {
	d Deps

	feedMu     sync.Mutex
	feedReady  bool
	feedSeq    int64
	events     []Event
	taskHashes map[string]string
	apprHashes map[string]string
	funnelSnap map[string]int64
	auditSeq   uint64
	situation  map[string]string
	pollHashes map[string]string
	sitRev     uint64
}

func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	s := &Service{
		d:          d,
		taskHashes: map[string]string{},
		apprHashes: map[string]string{},
		funnelSnap: map[string]int64{},
		situation:  map[string]string{},
		pollHashes: map[string]string{},
	}
	if s.d.Notifier != nil && s.d.Gov != nil {
		s.d.Gov.SetApprovalCreatedHook(s.onApprovalCreated)
	}
	return s
}

func (s *Service) nowMs() int64 { return s.d.Now().UnixMilli() }

func (s *Service) AuthenticateToken(raw string) (Identity, *HubError) {
	if strings.TrimSpace(raw) == "" {
		return Identity{}, NewError(CodeAuthInvalid, "missing idp token")
	}
	rt := s.d.Gov.Identity()
	if rt == nil || rt.UserVerifier == nil {
		return Identity{}, NewError(CodeAuthInvalid, "idp verifier is not configured")
	}
	claims, err := rt.UserVerifier.Verify(raw)
	if err != nil {
		return Identity{}, NewError(CodeAuthInvalid, "invalid idp token: "+err.Error())
	}
	if strings.TrimSpace(claims.Subject) == "" {
		return Identity{}, NewError(CodeAuthInvalid, "idp token has no subject")
	}
	maxSens := strings.ToUpper(strings.TrimSpace(claims.MaxSensitivity))
	switch maxSens {
	case "S0", "S1", "S2", "S3":
	default:
		maxSens = "S0"
	}
	chain := claims.EffectiveActChain()
	if len(chain) == 0 {
		chain = []string{claims.Subject}
	}
	if chain[len(chain)-1] != "agentos-core" {
		chain = append(chain, "agentos-core")
	}
	return Identity{
		Subject:        claims.Subject,
		DeptID:         claims.DeptID,
		Roles:          append([]string(nil), claims.Roles...),
		Scope:          append([]string(nil), claims.Scope...),
		MaxSensitivity: maxSens,
		JTI:            claims.JTI,
		ActChain:       chain,
	}, nil
}

func (s *Service) RecordAuthDenied(ident Identity, rec AuthDeniedRecord) {
	if s == nil || s.d.Audit == nil {
		return
	}
	if rec.Principal == "" {
		rec.Principal = ident.Subject
	}
	if rec.DeptID == "" {
		rec.DeptID = ident.DeptID
	}
	raw, _ := json.Marshal(rec)
	s.auditRecord(ident, audit.Record{
		DeptID: rec.DeptID, RequesterID: rec.Principal,
		EventType: audit.TypeAuth, Decision: "denied",
		TraceID: rec.CorrelationID, Detail: string(raw),
	})
}

func (s *Service) auditRecord(ident Identity, rec audit.Record) {
	if s.d.Audit == nil {
		return
	}
	if rec.DeptID == "" {
		rec.DeptID = ident.DeptID
	}
	if rec.RequesterID == "" {
		rec.RequesterID = ident.Subject
	}
	if rec.Principal == nil {
		rec.Principal = &audit.Principal{UserID: ident.Subject, ClientID: ident.ClientID, AgentID: "northbound"}
	}
	if rec.TokenID == "" {
		rec.TokenID = ident.JTI
	}
	if len(rec.ActChain) == 0 {
		rec.ActChain = append([]string(nil), ident.ActChain...)
	}
	_, _ = s.d.Audit.Append(rec)
}

func hasAnyRole(roles []string, want []string) bool {
	for _, r := range roles {
		if r == "*" {
			return true
		}
		for _, w := range want {
			if r == w {
				return true
			}
		}
	}
	return false
}

func sensitivityRank(v string) int {
	s := strings.ToUpper(strings.TrimSpace(v))
	switch {
	case s == "S0":
		return 0
	case s == "S1":
		return 1
	case s == "S2":
		return 2
	case s == "S3":
		return 3
	default:
		return 3
	}
}

func sensitivityCeilingRank(v string) int {
	s := strings.ToUpper(strings.TrimSpace(v))
	switch s {
	case "S0":
		return 0
	case "S1":
		return 1
	case "S2":
		return 2
	case "S3":
		return 3
	default:
		return 0
	}
}

func sensitivityAllowed(ceiling, required string) bool {
	return sensitivityRank(required) <= sensitivityCeilingRank(ceiling)
}

func legacyDeptAllowed(deptID, deptHash, callerDept string) bool {
	plain := strings.TrimSpace(deptID)
	hash := strings.TrimSpace(deptHash)
	callerDept = strings.TrimSpace(callerDept)
	if plain == "" && hash == "" {
		return true
	}
	if plain != "" {
		if callerDept == "" {
			return false
		}
		return plain == callerDept
	}
	if callerDept == "" {
		return false
	}
	raw, _ := json.Marshal(callerDept)
	sum := sha256.Sum256(raw)
	return hash == "sha256:"+hex.EncodeToString(sum[:])
}

func (s *Service) isOps(ident Identity) bool {
	return hasAnyRole(ident.Roles, s.d.Cfg.Security.Control.Roles.Ops)
}

func (s *Service) privilegeRoles() []string {
	if s.d.Cfg == nil {
		return []string{"platform_ops", "oncall", "security_oncall", "domain_owner"}
	}
	return append([]string{"platform_ops", "oncall", "security_oncall", "domain_owner"}, s.d.Cfg.Security.Control.Roles.Ops...)
}

func (s *Service) auditorRoles() []string {
	if s.d.Cfg != nil && len(s.d.Cfg.Security.Control.Roles.Auditor) > 0 {
		return s.d.Cfg.Security.Control.Roles.Auditor
	}
	return []string{"auditor"}
}

func (s *Service) isAuditor(ident Identity) bool {
	return hasAnyRole(ident.Roles, s.auditorRoles())
}

func (s *Service) readRoles() []string {
	roles := s.privilegeRoles()
	for _, r := range s.auditorRoles() {
		if !containsString(roles, r) {
			roles = append(roles, r)
		}
	}
	return roles
}

func (s *Service) canEngageGlobalEstop(ident Identity) bool {
	if strings.TrimSpace(ident.Subject) == "" || s.isAuditor(ident) {
		return false
	}
	return true
}

func (s *Service) denyAuditorWrite(ident Identity) *HubError {
	if s.isAuditor(ident) {
		return Errorf(CodeForbidden, "principal %q has read-only auditor role", ident.Subject)
	}
	return nil
}

func (s *Service) canSeeTask(ident Identity, t *orchestration.TaskState) bool {
	if t == nil {
		return false
	}
	if t.Requester == ident.Subject {
		return true
	}
	if t.DeptID != "" && t.DeptID == ident.DeptID {
		return true
	}
	return hasAnyRole(ident.Roles, s.readRoles())
}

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

func approvalToView(rec *governance.ApprovalRecord, sens string, nowMs int64) ApprovalView {
	actions := make([]map[string]any, 0, len(rec.Actions))
	for _, a := range rec.Actions {
		actions = append(actions, map[string]any{"approver": a.Approver, "decision": a.Decision, "comment": a.Comment, "at_ms": a.AtMs})
	}
	if rec.Approvers == nil {
		rec.Approvers = []string{}
	}
	impact := fmt.Sprintf("side_effect=%s rollback=%s dept=%s", rec.SideEffect, rec.Rollback, rec.DeptID)
	status := rec.Status
	if status == governance.ApprovalPending && rec.ExpiresAtMs > 0 && nowMs > rec.ExpiresAtMs {
		status = governance.ApprovalExpired
	}
	return ApprovalView{
		ApprovalID: rec.ApprovalID, TaskID: rec.TaskID, RunID: rec.RunID, StepID: rec.StepID,
		ToolName: rec.ToolName, TouchpointID: rec.TouchpointID, RequestSummary: rec.RequestSummary,
		Risk: rec.Risk, SideEffect: rec.SideEffect, Rollback: rec.Rollback, Requester: rec.Requester,
		DeptID: rec.DeptID, Status: status, ArgsDigest: rec.ArgsDigest, IdempotencyKey: rec.IdempotencyKey,
		RequiredApprovals: rec.RequiredApprovals, Approvers: append([]string(nil), rec.Approvers...),
		Actions: actions, CreatedAtMs: rec.CreatedAtMs, ExpiresAtMs: rec.ExpiresAtMs,
		DecidedAtMs: rec.DecidedAtMs, PolicyVersion: rec.PolicyVersion, Sensitivity: sens, Impact: impact,
	}
}

func (s *Service) approvalViewFor(ident Identity, rec *governance.ApprovalRecord) ApprovalView {
	sens := s.approvalSensitivity(rec)
	v := approvalToView(rec, sens, s.nowMs())
	if !sensitivityAllowed(ident.MaxSensitivity, sens) {
		v.RequestSummary = ""
		v.Impact = ""
		v.Rollback = ""
		v.ArgsDigest = ""
		v.IdempotencyKey = ""
		v.Actions = []map[string]any{}
		v.Trimmed = true
	}
	return v
}

type BreakGlassStep struct {
	StepID         string `json:"step_id"`
	ToolName       string `json:"tool_name"`
	Status         string `json:"status"`
	Params         any    `json:"params,omitempty"`
	PlanReason     string `json:"plan_reason,omitempty"`
	ExpectedImpact string `json:"expected_impact,omitempty"`
}

type BreakGlassView struct {
	ApprovalID     string           `json:"approval_id"`
	TaskID         string           `json:"task_id"`
	RunID          string           `json:"run_id"`
	StepID         string           `json:"step_id"`
	ToolName       string           `json:"tool_name"`
	RequestSummary string           `json:"request_summary"`
	Impact         string           `json:"impact"`
	Rollback       string           `json:"rollback"`
	Risk           string           `json:"risk"`
	SideEffect     string           `json:"side_effect"`
	Sensitivity    string           `json:"sensitivity"`
	ArgsDigest     string           `json:"args_digest"`
	IdempotencyKey string           `json:"idempotency_key"`
	ManifestID     string           `json:"manifest_id,omitempty"`
	ManifestHash   string           `json:"manifest_hash,omitempty"`
	IntentSummary  string           `json:"intent_summary,omitempty"`
	Steps          []BreakGlassStep `json:"steps"`
	GrantedAtMs    int64            `json:"granted_at_ms"`
	ExpiresAtMs    int64            `json:"expires_at_ms"`
	AuditID        string           `json:"audit_id"`
	AuditSeq       uint64           `json:"audit_seq"`
}

func (s *Service) BreakGlassApproval(ctx context.Context, ident Identity, approvalID, reason string) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if strings.TrimSpace(reason) == "" {
		return nil, NewError(CodeUnsupportedType, "break-glass reason is required")
	}
	if err := config.ValidateCredential(reason); err != nil {
		return nil, NewError(CodeUnsupportedType, "break-glass reason rejected by content policy: "+err.Error())
	}
	rec, ok, err := s.d.Gov.GetApproval(approvalID)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	if !ok {
		return nil, Errorf(CodeNotFound, "approval %s not found", approvalID)
	}
	if !s.ApproverEligible(ident) {
		return nil, Errorf(CodeApprovalForbidden, "principal %q is not an eligible approver for break-glass reveal", ident.Subject)
	}
	if rec.Status != governance.ApprovalPending || (rec.ExpiresAtMs > 0 && s.nowMs() > rec.ExpiresAtMs) {
		return nil, Errorf(CodeApprovalNotPending, "approval %s is not pending", approvalID)
	}
	sens := s.approvalSensitivity(rec)
	if sensitivityAllowed(ident.MaxSensitivity, sens) {
		return nil, NewError(CodeUnsupportedType, "approval is already within caller sensitivity ceiling")
	}
	now := s.nowMs()
	expires := now + 60000
	auditRec, err := s.d.Audit.Append(audit.Record{
		EventType: audit.TypeApproval, DeptID: rec.DeptID, RequesterID: ident.Subject,
		Principal: &audit.Principal{UserID: ident.Subject, ClientID: ident.ClientID, AgentID: "northbound"},
		TokenID:   ident.JTI, ActChain: append([]string(nil), ident.ActChain...),
		TaskID: rec.TaskID, RunID: rec.RunID, StepID: rec.StepID,
		TouchpointID: rec.TouchpointID, ApprovalTicketID: rec.ApprovalID,
		PolicyIDVersion: rec.PolicyVersion, Decision: "break_glass_revealed",
		ArgsDigest: rec.ArgsDigest, IdempotencyKey: rec.IdempotencyKey,
		TraceID: obs.TraceIDFromContext(ctx),
		Detail: fmt.Sprintf("approval_id=%s sensitivity=%s reason=%s expires_at_ms=%d fields=summary,impact,args_digest,steps,manifest",
			rec.ApprovalID, sens, reason, expires),
	})
	if err != nil {
		return nil, NewError(CodeInternal, "break-glass audit write failed: "+err.Error())
	}
	view := BreakGlassView{
		ApprovalID: rec.ApprovalID, TaskID: rec.TaskID, RunID: rec.RunID, StepID: rec.StepID,
		ToolName: rec.ToolName, RequestSummary: rec.RequestSummary,
		Impact:   approvalToView(rec, sens, now).Impact,
		Rollback: rec.Rollback, Risk: rec.Risk, SideEffect: rec.SideEffect, Sensitivity: sens,
		ArgsDigest: rec.ArgsDigest, IdempotencyKey: rec.IdempotencyKey, Steps: []BreakGlassStep{},
		GrantedAtMs: now, ExpiresAtMs: expires, AuditID: auditRec.AuditID, AuditSeq: auditRec.Seq,
	}
	if t, ok, gerr := s.d.State.GetTask(rec.TaskID); gerr == nil && ok && t != nil {
		view.IntentSummary = t.IntentSummary
		if t.Manifest != nil {
			view.ManifestID = t.Manifest.ManifestID
			view.ManifestHash = t.Manifest.ManifestHash
		}
		for _, st := range t.Steps {
			view.Steps = append(view.Steps, BreakGlassStep{
				StepID: st.StepID, ToolName: st.ToolName, Status: st.Status,
				Params: jsonToAny(st.Params), PlanReason: st.PlanReason, ExpectedImpact: st.ExpectedImpact,
			})
		}
	}
	raw, _ := json.Marshal(view)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func (s *Service) approvalSensitivity(rec *governance.ApprovalRecord) string {
	if s.d.Reg != nil && rec.TouchpointID != "" {
		if _, tool, ok := s.d.Reg.FindToolOn(rec.TouchpointID, rec.ToolName); ok && tool != nil && tool.Sensitivity != "" {
			return tool.Sensitivity
		}
	}
	return "S1"
}

func (s *Service) approverIdent(ident Identity) governance.ApproverIdentity {
	chain := append([]string(nil), ident.ActChain...)
	if len(chain) == 0 {
		chain = []string{ident.Subject, governance.CoreActor}
	} else if chain[len(chain)-1] != governance.CoreActor {
		chain = append(chain, governance.CoreActor)
	}
	return governance.ApproverIdentity{
		Subject: ident.Subject, Roles: append([]string(nil), ident.Roles...), DeptID: ident.DeptID,
		TokenID: ident.JTI, ActChain: chain, Source: "northbound",
	}
}

func (s *Service) DecideApproval(ctx context.Context, ident Identity, req ApprovalDecisionRequest) (ApprovalDecisionResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return ApprovalDecisionResult{}, herr
	}
	if strings.TrimSpace(req.ApprovalID) == "" {
		return ApprovalDecisionResult{}, NewError(CodeUnsupportedType, "approval_id is required")
	}
	if req.Decision != "approved" && req.Decision != "rejected" {
		return ApprovalDecisionResult{}, Errorf(CodeUnsupportedType, "decision must be approved or rejected, got %q", req.Decision)
	}
	if req.Decision == "rejected" && strings.TrimSpace(req.Comment) == "" {
		return ApprovalDecisionResult{}, NewError(CodeApprovalReasonNeeded, "rejection requires a non-empty reason/comment")
	}
	rec, ok, err := s.d.Gov.GetApproval(req.ApprovalID)
	if err != nil {
		return ApprovalDecisionResult{}, NewError(CodeInternal, err.Error())
	}
	if !ok {
		return ApprovalDecisionResult{}, Errorf(CodeNotFound, "approval %s not found", req.ApprovalID)
	}
	if req.Ticket != "" {
		if valid, why := s.VerifyTicket(req.Ticket, req.ApprovalID, req.ArgsDigest); !valid {
			return ApprovalDecisionResult{}, NewError(CodeApprovalForbidden, "invalid approval ticket: "+why)
		}
	}
	if strings.TrimSpace(req.ArgsDigest) == "" || req.ArgsDigest != rec.ArgsDigest {
		return ApprovalDecisionResult{}, NewError(CodeApprovalArgsMismatch, "args_digest does not match pending approval record")
	}
	if rec.Status != governance.ApprovalPending {
		e := Errorf(CodeApprovalNotPending, "approval %s is not pending (status=%s)", req.ApprovalID, rec.Status)
		e.Approval = map[string]any{"status": rec.Status}
		return ApprovalDecisionResult{}, e
	}
	updated, cred, final, err := s.d.Gov.DecideApprovalAs(req.ApprovalID, req.Decision, s.approverIdent(ident), req.Comment)
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "not found"):
			return ApprovalDecisionResult{}, NewError(CodeNotFound, msg)
		case strings.Contains(msg, "rejection reason is required"):
			return ApprovalDecisionResult{}, NewError(CodeApprovalReasonNeeded, msg)
		case strings.Contains(msg, "not pending"), strings.Contains(msg, "expired"):
			e := NewError(CodeApprovalNotPending, msg)
			if updated != nil {
				e.Approval = map[string]any{"status": updated.Status}
			}
			return ApprovalDecisionResult{}, e
		case strings.Contains(msg, "already approved"):
			return ApprovalDecisionResult{}, NewError(CodeApprovalForbidden, msg)
		case strings.Contains(msg, "not in the allowed"), strings.Contains(msg, "cannot approve"), strings.Contains(msg, "lacks approver role"), strings.Contains(msg, "quarantined"):
			return ApprovalDecisionResult{}, NewError(CodeApprovalForbidden, msg)
		default:
			return ApprovalDecisionResult{}, NewError(CodeUnsupportedType, msg)
		}
	}
	out := ApprovalDecisionResult{
		ApprovalID: updated.ApprovalID, TaskID: updated.TaskID, Status: updated.Status,
		ArgsDigest: updated.ArgsDigest, Final: final,
		Approvers: append([]string(nil), updated.Approvers...), RequiredApprovals: updated.RequiredApprovals,
	}
	if final && s.d.SignalApproval != nil {
		sig := orchestration.ApprovalSignal{ApprovalID: updated.ApprovalID, Decision: updated.Status, Approvers: updated.Approvers, ArgsDigest: updated.ArgsDigest}
		if updated.Status == governance.ApprovalApproved {
			sig.Decision = "approved"
			if cred == nil {
				if c, cerr := updated.CredentialPB(); cerr == nil {
					cred = c
				}
			}
			if cred != nil {
				if raw, rerr := store.MarshalProto(cred); rerr == nil {
					sig.CredentialJSON = raw
				}
			}
		} else {
			sig.Decision = "rejected"
		}
		if err := s.d.SignalApproval(ctx, updated.TaskID, sig); err != nil {
			out.SignalError = err.Error()
		} else {
			out.Signaled = true
		}
	}
	return out, nil
}

func (s *Service) DecideApprovalBatch(ctx context.Context, ident Identity, req ApprovalBatchRequest) (ApprovalBatchResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return ApprovalBatchResult{}, herr
	}
	res := ApprovalBatchResult{
		Total:   len(req.Items),
		Results: make([]ApprovalBatchItemResult, 0, len(req.Items)),
		RiskSummary: ApprovalBatchRiskSummary{
			Total:        len(req.Items),
			BySideEffect: map[string]int{},
			ByRisk:       map[string]int{},
		},
		Note: "items are decided independently; partial success is allowed; irreversible approvals still require 2 distinct non-requester approvers",
	}
	if len(req.Items) == 0 {
		return ApprovalBatchResult{}, NewError(CodeUnsupportedType, "items must contain at least one approval decision")
	}
	for i, item := range req.Items {
		itemRes := ApprovalBatchItemResult{Index: i, ApprovalID: item.ApprovalID}
		rec, found, gerr := s.d.Gov.GetApproval(item.ApprovalID)
		sideEffect := "unknown"
		risk := "unknown"
		if gerr == nil && found && rec != nil {
			itemRes.Risk = rec.Risk
			itemRes.SideEffect = rec.SideEffect
			itemRes.RequiredApprovals = rec.RequiredApprovals
			if strings.TrimSpace(rec.Risk) != "" {
				risk = rec.Risk
			}
			if strings.TrimSpace(rec.SideEffect) != "" {
				sideEffect = rec.SideEffect
			}
		}
		res.RiskSummary.BySideEffect[sideEffect]++
		res.RiskSummary.ByRisk[risk]++
		if strings.EqualFold(sideEffect, "IRREVERSIBLE_WRITE") || strings.Contains(strings.ToLower(risk), "irreversible") {
			res.RiskSummary.Irreversible++
		}
		decisionReq := ApprovalDecisionRequest{
			ApprovalID: item.ApprovalID, ArgsDigest: item.ArgsDigest, Decision: item.Decision,
			Comment: item.Comment, IdempotencyKey: item.IdempotencyKey, Ticket: item.Ticket, TraceID: req.TraceID,
		}
		out, herr := s.DecideApproval(ctx, ident, decisionReq)
		if herr != nil {
			itemRes.OK = false
			itemRes.Error = herr
			res.Failed++
			auditRec := audit.Record{
				EventType: audit.TypeApproval, Decision: "batch_denied", ApprovalTicketID: item.ApprovalID,
				TraceID: req.TraceID, Detail: fmt.Sprintf("item=%d code=%s", i, herr.Code),
			}
			if rec != nil {
				auditRec.DeptID = rec.DeptID
				auditRec.RequesterID = rec.Requester
				auditRec.TaskID = rec.TaskID
				auditRec.StepID = rec.StepID
				auditRec.TouchpointID = rec.TouchpointID
				auditRec.PolicyIDVersion = rec.PolicyVersion
				auditRec.ArgsDigest = rec.ArgsDigest
			}
			s.auditRecord(ident, auditRec)
		} else {
			itemRes.OK = true
			cp := out
			itemRes.Result = &cp
			res.Succeeded++
			switch out.Status {
			case governance.ApprovalApproved:
				res.RiskSummary.ApprovedFinal++
			case governance.ApprovalRejected:
				res.RiskSummary.Rejected++
			case governance.ApprovalPending:
				res.RiskSummary.PartialApproved++
			}
		}
		res.Results = append(res.Results, itemRes)
	}
	res.RiskSummary.Succeeded = res.Succeeded
	res.RiskSummary.Failed = res.Failed
	s.auditRecord(ident, audit.Record{
		EventType: audit.TypeApproval, Decision: "batch_submitted", TraceID: req.TraceID,
		Detail: fmt.Sprintf("total=%d succeeded=%d failed=%d approved_final=%d rejected=%d partial_approved=%d irreversible=%d",
			res.Total, res.Succeeded, res.Failed, res.RiskSummary.ApprovedFinal, res.RiskSummary.Rejected, res.RiskSummary.PartialApproved, res.RiskSummary.Irreversible),
	})
	return res, nil
}

func (s *Service) notifyOOBURL(approvalID, ticket string) string {
	base := strings.TrimRight(strings.TrimSpace(s.d.BaseURL), "/")
	if base == "" {
		base = "https://hub.local"
	}
	return base + "/hub/v1/oob/approval/" + url.PathEscape(approvalID) + "?ticket=" + url.QueryEscape(ticket)
}

func (s *Service) approvalNotice(event string, rec *governance.ApprovalRecord) notify.Notice {
	ticket, err := s.SignTicket(rec.ApprovalID, rec.ArgsDigest, rec.ExpiresAtMs)
	oob := ""
	if err == nil {
		oob = s.notifyOOBURL(rec.ApprovalID, ticket)
	}
	return notify.BuildNotice(event, notify.Input{
		ApprovalID: rec.ApprovalID, TaskID: rec.TaskID, StepID: rec.StepID, ToolName: rec.ToolName,
		Risk: rec.Risk, SideEffect: rec.SideEffect, DeptID: rec.DeptID,
		RequiredApprovals: rec.RequiredApprovals, ApprovedCount: len(rec.Approvers),
		ExpiresAtMs: rec.ExpiresAtMs, OutOfBandURL: oob,
	})
}

func (s *Service) onApprovalCreated(rec *governance.ApprovalRecord) {
	if s.d.Notifier == nil || rec == nil {
		return
	}
	s.d.Notifier.Notify(s.approvalNotice(notify.EventApprovalPending, rec))
}

func (s *Service) CheckApprovalReminders() int {
	if s.d.Notifier == nil || s.d.Gov == nil || s.d.Cfg == nil {
		return 0
	}
	remindBefore := s.d.Cfg.Approval.RemindBeforeMs
	if remindBefore <= 0 {
		return 0
	}
	pending, err := s.d.Gov.ListApprovals(governance.ApprovalPending)
	if err != nil {
		return 0
	}
	nowMs := s.nowMs()
	sent := 0
	for _, rec := range pending {
		if rec == nil || rec.ExpiresAtMs <= 0 {
			continue
		}
		if !s.d.Notifier.ReminderDue(rec.ApprovalID, rec.ExpiresAtMs, nowMs, remindBefore) {
			continue
		}
		if s.d.Notifier.Notify(s.approvalNotice(notify.EventApprovalReminder, rec)) {
			sent++
		}
	}
	return sent
}

func (s *Service) ReminderLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.CheckApprovalReminders()
		}
	}
}

func (s *Service) GetApproval(ctx context.Context, ident Identity, approvalID string) (ApprovalView, *HubError) {
	rec, ok, err := s.d.Gov.GetApproval(approvalID)
	if err != nil {
		return ApprovalView{}, NewError(CodeInternal, err.Error())
	}
	if !ok {
		return ApprovalView{}, Errorf(CodeNotFound, "approval %s not found", approvalID)
	}
	if rec.Requester != ident.Subject && rec.DeptID != ident.DeptID && !s.ApproverEligible(ident) && !hasAnyRole(ident.Roles, s.readRoles()) {
		return ApprovalView{}, Errorf(CodeNotFound, "approval %s not found", approvalID)
	}
	return s.approvalViewFor(ident, rec), nil
}

func (s *Service) ListApprovals(ctx context.Context, ident Identity, status string) ([]ApprovalView, *HubError) {
	all, err := s.d.Gov.ListApprovals(status)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	eligible := s.ApproverEligible(ident) && !s.isAuditor(ident)
	priv := hasAnyRole(ident.Roles, s.readRoles())
	out := []ApprovalView{}
	for _, rec := range all {
		if !(rec.Requester == ident.Subject || rec.DeptID == ident.DeptID || eligible || priv) {
			continue
		}
		if !sensitivityAllowed(ident.MaxSensitivity, s.approvalSensitivity(rec)) && !eligible {
			continue
		}
		out = append(out, s.approvalViewFor(ident, rec))
	}
	return out, nil
}

func (s *Service) CancelTask(ctx context.Context, ident Identity, taskID, reason string) (CancelResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return CancelResult{}, herr
	}
	t, ok, err := s.d.State.GetTask(taskID)
	if err != nil {
		return CancelResult{}, NewError(CodeInternal, err.Error())
	}
	if !ok || !s.canSeeTask(ident, t) {
		return CancelResult{}, NewError(CodeTaskNotFound, "task not found")
	}
	if t.Requester != ident.Subject && !s.isOps(ident) {
		return CancelResult{}, NewError(CodeForbidden, "only requester or ops role may cancel task")
	}
	if t.IsTerminal() {
		return CancelResult{}, Errorf(CodeCancelNotAllowed, "task %s is already %s", taskID, t.Status)
	}
	if s.d.CancelTask == nil {
		return CancelResult{}, NewError(CodeStreamUnavailable, "cancel task unavailable")
	}
	if reason == "" {
		reason = "cancel_requested"
	}
	if err := config.ValidateCredential(reason); err != nil {
		return CancelResult{}, NewError(CodeUnsupportedType, "cancel reason rejected by content policy: "+err.Error())
	}
	status, err := s.d.CancelTask(ctx, taskID, ident.Subject, reason)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return CancelResult{}, NewError(CodeTaskNotFound, err.Error())
		}
		return CancelResult{}, NewError(CodeStreamUnavailable, err.Error())
	}
	if t2, ok, gerr := s.d.State.GetTask(taskID); gerr == nil && ok && t2.IsTerminal() && s.d.TerminalHook != nil {
		s.d.TerminalHook(t2)
	}
	return CancelResult{TaskID: taskID, Status: status, Reason: reason}, nil
}

func (s *Service) RequestTakeover(ctx context.Context, ident Identity, scope, target, reason string) (TakeoverResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return TakeoverResult{}, herr
	}
	if !hasAnyRole(ident.Roles, s.d.Cfg.Security.Control.Roles.Takeover) {
		return TakeoverResult{}, Errorf(CodeTakeoverForbidden, "principal %q lacks takeover role", ident.Subject)
	}
	if (scope != "task" && scope != "touchpoint") || strings.TrimSpace(target) == "" {
		return TakeoverResult{}, NewError(CodeUnsupportedType, "scope must be task or touchpoint and target is required")
	}
	if scope == "task" {
		t, ok, err := s.d.State.GetTask(target)
		if err != nil {
			return TakeoverResult{}, NewError(CodeInternal, err.Error())
		}
		if !ok {
			return TakeoverResult{}, NewError(CodeTaskNotFound, "task not found: "+target)
		}
		if t.IsTerminal() && !s.taskHasPendingUnknown(t.TaskID) {
			return TakeoverResult{}, Errorf(CodeConflict, "task %s is already %s and cannot be taken over", target, t.Status)
		}
	}
	now := s.nowMs()
	affected := s.tasksForScope(scope, target)
	for _, t := range affected {
		if t.IsTerminal() {
			continue
		}
		if _, err := s.d.State.UpdateTask(t.TaskID, func(ts *orchestration.TaskState) error {
			if ts.IsTerminal() {
				return nil
			}
			ts.TakenOver = true
			ts.TakenOverBy = ident.Subject
			ts.TakenOverAtMs = now
			return nil
		}); err != nil {
			return TakeoverResult{}, NewError(CodeInternal, err.Error())
		}
	}
	handoff := s.buildHandoff(ident, scope, target)
	rec := TakeoverRecord{Scope: scope, Target: target, Actor: ident.Subject, Reason: reason, AtMs: now, Handoff: handoff}
	if err := s.d.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BKv)), "takeover:"+scope+":"+target, rec)
	}); err != nil {
		return TakeoverResult{}, NewError(CodeInternal, err.Error())
	}
	if s.d.SignalTakeover != nil {
		for _, t := range affected {
			if t.IsTerminal() {
				continue
			}
			_ = s.d.SignalTakeover(ctx, t.TaskID, orchestration.TakeoverSignal{
				Active: true, Scope: scope, Target: target, Actor: ident.Subject, Reason: reason,
			})
		}
	}
	taskID, tpID := "", ""
	if scope == "task" {
		taskID = target
	} else {
		tpID = target
	}
	s.auditRecord(ident, audit.Record{
		EventType: audit.TypeTakeover, TaskID: taskID, TouchpointID: tpID, Decision: "taken_over",
		TraceID: obs.TraceIDFromContext(ctx),
		Detail:  "scope=" + scope + " target=" + target + " reason=" + reason + " " + handoffSummary(handoff),
	})
	obs.Default().Counter("agentos.takeover.events", map[string]string{"action": "requested", "scope": scope}, 1)
	obs.Default().LogWithContext(ctx, "info", "core.hub", "takeover_requested", map[string]any{
		"scope": scope, "task_id": taskID, "touchpoint_id": tpID, "outcome": "requested",
	})
	return TakeoverResult{Scope: scope, Target: target, Actor: ident.Subject, Reason: reason, Active: true, AtMs: now, Handoff: handoff}, nil
}

func (s *Service) taskHasPendingUnknown(taskID string) bool {
	if strings.TrimSpace(taskID) == "" || s.d.State == nil {
		return false
	}
	recs, err := s.d.State.ListUnknown()
	if err != nil {
		return false
	}
	for _, u := range recs {
		if u != nil && u.TaskID == taskID && u.Status == "pending_manual_reconciliation" {
			return true
		}
	}
	return false
}

func (s *Service) ReleaseTakeover(ctx context.Context, ident Identity, scope, target string) (TakeoverResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return TakeoverResult{}, herr
	}
	if !hasAnyRole(ident.Roles, s.d.Cfg.Security.Control.Roles.Takeover) {
		return TakeoverResult{}, Errorf(CodeTakeoverForbidden, "principal %q lacks takeover role", ident.Subject)
	}
	if (scope != "task" && scope != "touchpoint") || strings.TrimSpace(target) == "" {
		return TakeoverResult{}, NewError(CodeUnsupportedType, "scope must be task or touchpoint and target is required")
	}
	key := "takeover:" + scope + ":" + target
	found := false
	if err := s.d.Store.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BKv))
		if b.Get([]byte(key)) == nil {
			return nil
		}
		found = true
		return b.Delete([]byte(key))
	}); err != nil {
		return TakeoverResult{}, NewError(CodeInternal, err.Error())
	}
	if !found {
		return TakeoverResult{}, NewError(CodeNotFound, "takeover not active")
	}
	affected := s.tasksForScope(scope, target)
	for _, t := range affected {
		_, _ = s.d.State.UpdateTask(t.TaskID, func(ts *orchestration.TaskState) error {
			ts.TakenOver = false
			ts.TakenOverBy = ""
			ts.TakenOverAtMs = 0
			ts.TakeoverPaused = false
			return nil
		})
	}
	if s.d.SignalTakeover != nil {
		for _, t := range affected {
			_ = s.d.SignalTakeover(ctx, t.TaskID, orchestration.TakeoverSignal{
				Active: false, Scope: scope, Target: target, Actor: ident.Subject,
			})
		}
	}
	handoff := s.buildHandoff(ident, scope, target)
	taskID, tpID := "", ""
	if scope == "task" {
		taskID = target
	} else {
		tpID = target
	}
	s.auditRecord(ident, audit.Record{
		EventType: audit.TypeTakeover, TaskID: taskID, TouchpointID: tpID, Decision: "released",
		TraceID: obs.TraceIDFromContext(ctx),
		Detail:  "scope=" + scope + " target=" + target + " " + handoffSummary(handoff),
	})
	obs.Default().Counter("agentos.takeover.events", map[string]string{"action": "released", "scope": scope}, 1)
	return TakeoverResult{Scope: scope, Target: target, Actor: ident.Subject, Active: false, Handoff: handoff}, nil
}

func (s *Service) ListTakeovers(ctx context.Context, ident Identity) ([]TakeoverRecord, *HubError) {
	records := []TakeoverRecord{}
	err := s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), "takeover:") {
				return nil
			}
			var rec TakeoverRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			records = append(records, rec)
			return nil
		})
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := []TakeoverRecord{}
	for _, rec := range records {
		if !s.canSeeTakeover(ident, rec) {
			continue
		}
		rec.Handoff = s.buildHandoff(ident, rec.Scope, rec.Target)
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		return out[i].Target < out[j].Target
	})
	return out, nil
}

func (s *Service) estopRoles(scope string) []string {
	rp := s.d.Cfg.Security.Control.Roles
	if scope == "global" {
		return rp.EstopGlobal
	}
	return rp.EstopLocal
}

func (s *Service) EngageEstop(ctx context.Context, ident Identity, scope, target, reason string) (EstopResult, *HubError) {
	if scope != "global" && scope != "dept" && scope != "touchpoint" && scope != "task" {
		return EstopResult{}, Errorf(CodeUnsupportedType, "invalid estop scope %q", scope)
	}
	if scope != "global" && strings.TrimSpace(target) == "" {
		return EstopResult{}, Errorf(CodeUnsupportedType, "estop scope %s requires target", scope)
	}
	if s.isAuditor(ident) {
		return EstopResult{}, Errorf(CodeForbidden, "principal %q has read-only auditor role", ident.Subject)
	}
	fallback := false
	roleMatched := hasAnyRole(ident.Roles, s.estopRoles(scope))
	if scope == "global" {
		if !s.canEngageGlobalEstop(ident) {
			return EstopResult{}, Errorf(CodeForbidden, "principal %q cannot engage global estop", ident.Subject)
		}
		fallback = !roleMatched
	} else if !roleMatched {
		return EstopResult{}, Errorf(CodeForbidden, "principal %q lacks estop role for scope %s", ident.Subject, scope)
	}
	if err := config.ValidateCredential(reason); err != nil {
		return EstopResult{}, NewError(CodeUnsupportedType, "estop reason rejected by content policy: "+err.Error())
	}
	if err := s.d.Gov.EngageEstop(scope, target, ident.Subject, reason); err != nil {
		return EstopResult{}, NewError(CodeUnsupportedType, err.Error())
	}
	if fallback {
		s.auditRecord(ident, audit.Record{
			EventType: audit.TypeEstop, Decision: "global_fallback",
			TraceID: obs.TraceIDFromContext(ctx),
			Detail:  "scope=global reason=" + reason + " safety_first=true roles=" + strings.Join(ident.Roles, ","),
		})
	}
	signaled := 0
	if s.d.NotifyEstop != nil {
		signaled = s.d.NotifyEstop(ctx, scope, target, reason)
	}
	if !s.d.HasOrchestrator {
		signaled += s.cancelTasksForEstop(ident, scope, target, reason)
	}
	return EstopResult{Scope: scope, Target: target, Reason: reason, Active: true, Signaled: signaled}, nil
}

func (s *Service) cancelTasksForEstop(ident Identity, scope, target, reason string) int {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return 0
	}
	n := 0
	now := s.nowMs()
	for _, t := range tasks {
		if t.IsTerminal() {
			continue
		}
		match := false
		switch scope {
		case "global":
			match = true
		case "dept":
			match = t.DeptID == target
		case "task":
			match = t.TaskID == target
		case "touchpoint":
			if t.SourceTouchpoint == target {
				match = true
			}
			for _, st := range t.Steps {
				if st.TouchpointID == target {
					match = true
				}
			}
		}
		if !match {
			continue
		}
		_, err := s.d.State.UpdateTask(t.TaskID, func(ts *orchestration.TaskState) error {
			if ts.IsTerminal() {
				return nil
			}
			ts.Status = orchestration.TaskCanceled
			ts.Reason = "estop: " + reason
			ts.FinishedAtMs = now
			return nil
		})
		if err != nil {
			continue
		}
		if updated, ok, gerr := s.d.State.GetTask(t.TaskID); gerr == nil && ok && s.d.TerminalHook != nil {
			s.d.TerminalHook(updated)
		}
		obs.Default().Counter("agentos.tasks.terminal", map[string]string{"status": orchestration.TaskCanceled}, 1)
		if t.CreatedAtMs > 0 && now >= t.CreatedAtMs {
			obs.Default().Observe("agentos.task.duration_ms", map[string]string{"status": orchestration.TaskCanceled}, float64(now-t.CreatedAtMs))
		}
		_, _ = s.d.Gov.CancelOpenApprovalsForTask(t.TaskID, "estop: "+reason)
		s.auditRecord(ident, audit.Record{
			EventType: audit.TypeAdmin, DeptID: t.DeptID, RequesterID: t.Requester,
			Principal: &audit.Principal{UserID: ident.Subject, AgentID: "northbound"},
			TaskID:    t.TaskID, RunID: t.RunID, TraceID: t.TraceID,
			Decision: "task_terminal", Detail: "status=canceled reason=estop: " + reason,
		})
		n++
	}
	return n
}

func (s *Service) ReleaseEstop(ctx context.Context, ident Identity, scope, target string) (EstopResult, *HubError) {
	if scope != "global" && scope != "dept" && scope != "touchpoint" && scope != "task" {
		return EstopResult{}, Errorf(CodeUnsupportedType, "invalid estop scope %q", scope)
	}
	if scope != "global" && strings.TrimSpace(target) == "" {
		return EstopResult{}, Errorf(CodeUnsupportedType, "estop scope %s requires target", scope)
	}
	if s.isAuditor(ident) {
		return EstopResult{}, Errorf(CodeForbidden, "principal %q has read-only auditor role", ident.Subject)
	}
	if !hasAnyRole(ident.Roles, s.estopRoles(scope)) {
		return EstopResult{}, Errorf(CodeForbidden, "principal %q lacks estop role for scope %s", ident.Subject, scope)
	}
	if err := s.d.Gov.ReleaseEstop(scope, target, ident.Subject); err != nil {
		return EstopResult{}, NewError(CodeUnsupportedType, err.Error())
	}
	return EstopResult{Scope: scope, Target: target, Active: false}, nil
}

func (s *Service) GetEstop(ctx context.Context, ident Identity) ([]map[string]any, *HubError) {
	recs, err := s.d.Gov.EstopState()
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		out = append(out, map[string]any{"scope": r.Scope, "target": r.Target, "actor": r.Actor, "reason": r.Reason, "engaged_at_ms": r.EngagedAtMs})
	}
	return out, nil
}

func (s *Service) taskView(ident Identity, t *orchestration.TaskState) map[string]any {
	raw, _ := json.Marshal(t)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	taskSens := t.MaxSensitivity
	if taskSens == "" {
		taskSens = "S3"
	}
	recs, _ := s.d.Audit.List(100)
	var receipt any
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].TaskID == t.TaskID {
			receipt = map[string]any{
				"audit_id": recs[i].AuditID, "seq": recs[i].Seq,
				"record_hash": recs[i].RecordHash, "event_type": recs[i].EventType,
				"decision": recs[i].Decision,
			}
			break
		}
	}
	out["audit_receipt"] = receipt
	if t.Manifest != nil {
		out["manifest_id"] = t.Manifest.ManifestID
		out["manifest_hash"] = t.Manifest.ManifestHash
	}
	active, why := s.d.Gov.TakeoverBlocking(t.SourceTouchpoint, t.TaskID)
	if !active {
		for _, st := range t.Steps {
			if st.TouchpointID == "" {
				continue
			}
			if blocked, reason := s.d.Gov.TakeoverBlocking(st.TouchpointID, t.TaskID); blocked {
				active = true
				why = reason
				break
			}
		}
	}
	out["takeover_active"] = active
	if why != "" {
		out["takeover_reason"] = why
	}
	if unks, uerr := s.d.State.ListUnknown(); uerr == nil {
		items := []map[string]any{}
		for _, u := range unks {
			if u.TaskID != t.TaskID {
				continue
			}
			rawU, _ := json.Marshal(u)
			m := map[string]any{}
			_ = json.Unmarshal(rawU, &m)
			items = append(items, m)
		}
		out["unknown_records"] = items
	}
	if !sensitivityAllowed(ident.MaxSensitivity, taskSens) {
		out["trimmed"] = true
		delete(out, "manifest")
		delete(out, "manifest_id")
		delete(out, "manifest_hash")
		if steps, ok := out["steps"].([]any); ok {
			for _, st := range steps {
				if m, ok := st.(map[string]any); ok {
					delete(m, "params")
					delete(m, "plan_reason")
					delete(m, "expected_impact")
				}
			}
		}
	}
	return out
}

func (s *Service) QueryTask(ctx context.Context, ident Identity, taskID string) (map[string]any, *HubError) {
	t, ok, err := s.d.State.GetTask(taskID)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	if !ok || !s.canSeeTask(ident, t) {
		return nil, NewError(CodeTaskNotFound, "task not found")
	}
	return s.taskView(ident, t), nil
}

func (s *Service) ListTasks(ctx context.Context, ident Identity, filter TaskFilter) ([]map[string]any, *HubError) {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := []map[string]any{}
	skipped := 0
	for _, t := range tasks {
		if !s.canSeeTask(ident, t) {
			continue
		}
		if filter.Status != "" && t.Status != filter.Status {
			continue
		}
		if filter.Offset > 0 && skipped < filter.Offset {
			skipped++
			continue
		}
		out = append(out, s.taskView(ident, t))
		if filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out, nil
}

func (s *Service) QuerySituation(ctx context.Context, ident Identity) (map[string]any, *HubError) {
	return s.QuerySituationFiltered(ctx, ident, SituationFilter{})
}

type SituationFilter struct {
	SystemID            string
	EntityID            string
	EntityType          string
	AnomalyID           string
	AnomalyStatus       string
	EdgeFrom            string
	EdgeTo              string
	EdgeType            string
	DependencyOnly      bool
	IncludeCapabilities bool
}

type SituationBackend interface {
	QuerySituationFiltered(ctx context.Context, ident Identity, filter SituationFilter) (map[string]any, *HubError)
}

func (s *Service) QuerySituationFiltered(ctx context.Context, ident Identity, filter SituationFilter) (map[string]any, *HubError) {
	items := map[string]any{}
	err := s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSituation)).ForEach(func(k, v []byte) error {
			var rec map[string]any
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			deptID, _ := rec["dept_id"].(string)
			deptHash, _ := rec["dept_hash"].(string)
			if !legacyDeptAllowed(deptID, deptHash, ident.DeptID) {
				return nil
			}
			sens, _ := rec["sensitivity"].(string)
			sens = situation.NormalizeSensitivity(sens)
			delete(rec, "dept_hash")
			rec["sensitivity"] = sens
			if !sensitivityAllowed(ident.MaxSensitivity, sens) {
				trimmed := map[string]any{
					"entity_id": rec["entity_id"], "last_seen_ms": rec["last_seen_ms"],
					"event_count": rec["event_count"], "sensitivity": sens, "trimmed": true,
				}
				items[string(k)] = trimmed
				return nil
			}
			items[string(k)] = rec
			return nil
		})
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := map[string]any{"situation": items}
	if s.d.Situation == nil {
		return out, nil
	}
	snap, err := s.d.Situation.Query(situation.Caller{
		Subject: ident.Subject, DeptID: ident.DeptID, Roles: ident.Roles,
		Scope: ident.Scope, MaxSensitivity: ident.MaxSensitivity,
	}, situation.QueryFilter{
		SystemID: filter.SystemID, EntityID: filter.EntityID, EntityType: filter.EntityType,
		AnomalyID: filter.AnomalyID, AnomalyStatus: filter.AnomalyStatus,
		EdgeFrom: filter.EdgeFrom, EdgeTo: filter.EdgeTo, EdgeType: filter.EdgeType,
		DependencyOnly: filter.DependencyOnly, IncludeCapabilities: filter.IncludeCapabilities,
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out["generated_at"] = snap.GeneratedAt
	out["revision"] = snap.Revision
	out["systems"] = snap.Systems
	out["entities"] = snap.Entities
	out["anomalies"] = snap.Anomalies
	out["edges"] = snap.Edges
	out["capabilities"] = snap.Capabilities
	out["ownership"] = snap.Ownership
	out["entity_types"] = snap.EntityTypes
	out["counts"] = snap.Counts
	out["anomaly_counts"] = snap.AnomalyCounts
	out["stale_count"] = snap.StaleCount
	out["trimmed_count"] = snap.TrimmedCount
	return out, nil
}

func (s *Service) QueryRegistry(ctx context.Context, ident Identity) (map[string]any, *HubError) {
	tps := []map[string]any{}
	for _, info := range s.d.Reg.All() {
		tools := []map[string]any{}
		for _, t := range info.Manifest.GetTools() {
			tools = append(tools, map[string]any{
				"name": t.Name, "description": t.Description, "side_effect": t.SideEffect.String(),
				"sensitivity": t.Sensitivity, "permissions": t.Permissions, "idempotent": t.Idempotent,
				"rollback": t.Rollback, "input_schema": t.InputSchema,
			})
		}
		sort.Slice(tools, func(i, j int) bool { return tools[i]["name"].(string) < tools[j]["name"].(string) })
		skills := []map[string]any{}
		for _, sk := range info.Skills {
			skills = append(skills, map[string]any{
				"skill_id": sk.SkillId, "name": sk.Name, "version": sk.Version, "purpose": sk.Purpose,
				"system": sk.System, "permissions": sk.Permissions, "sensitivity": sk.Sensitivity,
				"bound_mcp_server": sk.BoundMcpServer, "bound_tools": sk.BoundTools, "digest": sk.Digest,
				"history_versions": sk.HistoryVersions,
			})
		}
		sources := []string{}
		for _, es := range info.EventSources {
			sources = append(sources, es.Source)
		}
		tps = append(tps, map[string]any{
			"touchpoint_id": info.TouchpointID, "manifest_version": info.ManifestVersion,
			"owner_dept": info.OwnerDept, "scope": info.Scope, "connected": info.Connected,
			"kind": info.Kind, "builtin": info.Builtin, "quarantined": info.Quarantined,
			"quarantine_reason": info.QuarantineReason, "quarantined_at_ms": info.QuarantinedAtMs,
			"connection_id": info.ConnectionID, "warnings": info.Warnings,
			"tools": tools, "skills": skills, "event_sources": sources,
		})
	}
	return map[string]any{"touchpoints": tps, "touchpoint_access": s.touchpointAccess()}, nil
}

func capabilitySkills(info *registry.TouchpointInfo) []*pb.SkillIndex {
	if info == nil {
		return nil
	}
	var list []*pb.SkillIndex
	if len(info.Skills) > 0 {
		list = append(list, info.Skills...)
	} else if info.Manifest != nil {
		list = append(list, info.Manifest.GetSkills()...)
	}
	out := make([]*pb.SkillIndex, 0, len(list))
	for _, sk := range list {
		if sk != nil {
			out = append(out, sk)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SkillId != out[j].SkillId {
			return out[i].SkillId < out[j].SkillId
		}
		return out[i].Version < out[j].Version
	})
	return out
}

func capabilityTools(info *registry.TouchpointInfo) []*pb.ToolContract {
	if info == nil {
		return nil
	}
	byName := map[string]*pb.ToolContract{}
	for name, t := range info.Tools {
		if t == nil {
			continue
		}
		key := t.Name
		if key == "" {
			key = name
		}
		byName[key] = t
	}
	if len(byName) == 0 && info.Manifest != nil {
		for _, t := range info.Manifest.GetTools() {
			if t != nil && t.Name != "" {
				byName[t.Name] = t
			}
		}
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]*pb.ToolContract, 0, len(names))
	for _, name := range names {
		out = append(out, byName[name])
	}
	return out
}

func capabilityFoldMatch(q string, values ...string) bool {
	if q == "" {
		return true
	}
	for _, v := range values {
		if v != "" && strings.Contains(strings.ToLower(v), q) {
			return true
		}
	}
	return false
}

func capabilitySkillMatches(sk *pb.SkillIndex, q string, trimmed bool) bool {
	if q == "" {
		return true
	}
	if capabilityFoldMatch(q, sk.SkillId, sk.Name) {
		return true
	}
	if trimmed {
		return false
	}
	if capabilityFoldMatch(q, sk.Purpose, sk.System, sk.BoundMcpServer, sk.Category, sk.Digest) {
		return true
	}
	for _, v := range sk.BoundTools {
		if capabilityFoldMatch(q, v) {
			return true
		}
	}
	for _, v := range sk.Tags {
		if capabilityFoldMatch(q, v) {
			return true
		}
	}
	for _, v := range sk.Triggers {
		if capabilityFoldMatch(q, v) {
			return true
		}
	}
	return false
}

func capabilityToolMatches(t *pb.ToolContract, q string, trimmed bool) bool {
	if q == "" {
		return true
	}
	if capabilityFoldMatch(q, t.Name) {
		return true
	}
	if trimmed {
		return false
	}
	if capabilityFoldMatch(q, t.Description, t.McpServer, t.McpToolName, t.ToolVersion, t.CompensationTool) {
		return true
	}
	for _, v := range t.Tags {
		if capabilityFoldMatch(q, v) {
			return true
		}
	}
	return false
}

func (s *Service) QueryCapabilities(ctx context.Context, ident Identity, filter CapabilityFilter) (map[string]any, *HubError) {
	if s.d.Reg == nil {
		return nil, NewError(CodeStreamUnavailable, "runtime registry unavailable")
	}
	typ := strings.ToLower(strings.TrimSpace(filter.Type))
	if typ != "" && typ != "skill" && typ != "tool" {
		return nil, Errorf(CodeUnsupportedType, "invalid capabilities type %q", filter.Type)
	}
	q := strings.ToLower(strings.TrimSpace(filter.Query))
	priv := hasAnyRole(ident.Roles, s.readRoles())
	infos := s.d.Reg.All()
	sort.SliceStable(infos, func(i, j int) bool {
		if infos[i] == nil || infos[j] == nil {
			return infos[j] == nil
		}
		return infos[i].TouchpointID < infos[j].TouchpointID
	})
	capabilities := []map[string]any{}
	totalTP, totalSkills, totalTools, trimmedSkills, trimmedTools := 0, 0, 0, 0, 0
	for _, info := range infos {
		if info == nil || !info.Connected {
			continue
		}
		if !priv && (info.OwnerDept == "" || info.OwnerDept != ident.DeptID) {
			continue
		}
		skills := []map[string]any{}
		tools := []map[string]any{}
		if typ == "" || typ == "skill" {
			for _, sk := range capabilitySkills(info) {
				if !governance.PermissionSatisfied(ident.Scope, sk.Permissions) {
					continue
				}
				sens := sk.Sensitivity
				if sens == "" {
					sens = registry.DefaultSensitivity
				}
				trimmed := !sensitivityAllowed(ident.MaxSensitivity, sens)
				if !capabilitySkillMatches(sk, q, trimmed) {
					continue
				}
				if trimmed {
					trimmedSkills++
					skills = append(skills, map[string]any{
						"skill_id": sk.SkillId, "name": sk.Name, "version": sk.Version,
						"sensitivity": sens, "trimmed": true,
					})
					continue
				}
				item := map[string]any{
					"skill_id": sk.SkillId, "name": sk.Name, "version": sk.Version, "purpose": sk.Purpose,
					"system": sk.System, "permissions": sk.Permissions, "sensitivity": sens,
					"bound_mcp_server": sk.BoundMcpServer, "bound_tools": sk.BoundTools, "digest": sk.Digest,
				}
				if sk.Category != "" {
					item["category"] = sk.Category
				}
				if len(sk.Tags) > 0 {
					item["tags"] = sk.Tags
				}
				if len(sk.Triggers) > 0 {
					item["triggers"] = sk.Triggers
				}
				skills = append(skills, item)
			}
		}
		if typ == "" || typ == "tool" {
			for _, t := range capabilityTools(info) {
				if !governance.PermissionSatisfied(ident.Scope, t.Permissions) {
					continue
				}
				sens := t.Sensitivity
				if sens == "" {
					sens = registry.DefaultSensitivity
				}
				trimmed := !sensitivityAllowed(ident.MaxSensitivity, sens)
				if !capabilityToolMatches(t, q, trimmed) {
					continue
				}
				if trimmed {
					trimmedTools++
					tools = append(tools, map[string]any{
						"name": t.Name, "sensitivity": sens, "trimmed": true,
					})
					continue
				}
				item := map[string]any{
					"name": t.Name, "description": t.Description, "side_effect": t.SideEffect.String(),
					"sensitivity": sens, "permissions": t.Permissions, "idempotent": t.Idempotent,
					"rollback": t.Rollback, "input_schema": t.InputSchema,
				}
				if t.ToolVersion != "" {
					item["tool_version"] = t.ToolVersion
				}
				if len(t.Tags) > 0 {
					item["tags"] = t.Tags
				}
				if t.CompensationTool != "" {
					item["compensation_tool"] = t.CompensationTool
				}
				tools = append(tools, item)
			}
		}
		if len(skills) == 0 && len(tools) == 0 {
			continue
		}
		totalTP++
		totalSkills += len(skills)
		totalTools += len(tools)
		entry := map[string]any{"touchpoint_id": info.TouchpointID, "owner_dept": info.OwnerDept}
		if typ == "" || typ == "skill" {
			entry["skills"] = skills
		}
		if typ == "" || typ == "tool" {
			entry["tools"] = tools
		}
		capabilities = append(capabilities, entry)
	}
	out := map[string]any{
		"generated_at_ms": s.nowMs(),
		"capabilities":    capabilities,
		"counts": map[string]any{
			"touchpoints": totalTP, "skills": totalSkills, "tools": totalTools,
			"trimmed_skills": trimmedSkills, "trimmed_tools": trimmedTools,
		},
		"read_only": true,
		"source":    "runtime_registry",
	}
	if typ != "" {
		out["type"] = typ
	}
	if q != "" {
		out["q"] = filter.Query
	}
	return out, nil
}

type runCostEntry struct {
	RunID      string
	Status     string
	TokenUsage int64
	CostUsd    float64
}

func taskRunCostEntries(t *orchestration.TaskState) []runCostEntry {
	var out []runCostEntry
	var closedTokens int64
	var closedCost float64
	for _, r := range t.Runs {
		if r == nil {
			continue
		}
		out = append(out, runCostEntry{RunID: r.RunID, Status: r.Status, TokenUsage: r.TokenUsage, CostUsd: r.CostUsd})
		closedTokens += r.TokenUsage
		closedCost += r.CostUsd
	}
	activeTokens := t.TokenUsage - closedTokens
	if activeTokens < 0 {
		activeTokens = 0
	}
	activeCost := t.CostUsd - closedCost
	if activeCost < 0 {
		activeCost = 0
	}
	out = append(out, runCostEntry{RunID: t.RunID, Status: t.Status, TokenUsage: activeTokens, CostUsd: activeCost})
	return out
}

func (s *Service) QueryCosts(ctx context.Context, ident Identity, filter CostFilter) (CostSummary, *HubError) {
	var out CostSummary
	_ = ctx
	if s.d.State == nil {
		return out, NewError(CodeInternal, "task state unavailable")
	}
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return out, NewError(CodeInternal, err.Error())
	}
	goalBuckets := map[string]*CostBucket{}
	var goalOrder []string
	var totals CostBucket
	for _, t := range tasks {
		if t == nil || !s.canSeeTask(ident, t) {
			continue
		}
		goalID := strings.TrimSpace(t.GoalID)
		if goalID == "" {
			goalID = t.TaskID
		}
		if filter.GoalID != "" && goalID != filter.GoalID {
			continue
		}
		if filter.TaskID != "" && t.TaskID != filter.TaskID {
			continue
		}
		if filter.DeptID != "" && t.DeptID != filter.DeptID {
			continue
		}
		runs := taskRunCostEntries(t)
		var selected []runCostEntry
		for _, rc := range runs {
			if filter.RunID != "" && rc.RunID != filter.RunID {
				continue
			}
			selected = append(selected, rc)
		}
		if len(selected) == 0 {
			continue
		}
		var taskTokens int64
		var taskCost float64
		if filter.RunID != "" {
			for _, rc := range selected {
				taskTokens += rc.TokenUsage
				taskCost += rc.CostUsd
			}
		} else {
			taskTokens = t.TokenUsage
			taskCost = t.CostUsd
		}
		bucket := goalBuckets[goalID]
		if bucket == nil {
			bucket = &CostBucket{GoalID: goalID, DeptID: t.DeptID}
			goalBuckets[goalID] = bucket
			goalOrder = append(goalOrder, goalID)
		}
		bucket.TokenUsage += taskTokens
		bucket.CostUsd += taskCost
		bucket.Tasks++
		totals.TokenUsage += taskTokens
		totals.CostUsd += taskCost
		totals.Tasks++
		for _, rc := range selected {
			out.ByRun = append(out.ByRun, CostBucket{
				GoalID: goalID, TaskID: t.TaskID, RunID: rc.RunID, DeptID: t.DeptID, Status: rc.Status,
				TokenUsage: rc.TokenUsage, CostUsd: rc.CostUsd, Runs: 1,
			})
			totals.Runs++
		}
	}
	sort.Strings(goalOrder)
	for _, goalID := range goalOrder {
		out.ByGoal = append(out.ByGoal, *goalBuckets[goalID])
	}
	sort.Slice(out.ByRun, func(i, j int) bool {
		a, b := out.ByRun[i], out.ByRun[j]
		if a.GoalID != b.GoalID {
			return a.GoalID < b.GoalID
		}
		if a.TaskID != b.TaskID {
			return a.TaskID < b.TaskID
		}
		return a.RunID < b.RunID
	})
	if out.ByGoal == nil {
		out.ByGoal = []CostBucket{}
	}
	if out.ByRun == nil {
		out.ByRun = []CostBucket{}
	}
	out.Totals = totals
	out.GoalCount = len(out.ByGoal)
	out.TaskCount = totals.Tasks
	out.RunCount = len(out.ByRun)
	return out, nil
}

func (s *Service) QueryAudit(ctx context.Context, ident Identity, limit int) (map[string]any, *HubError) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	recs, err := s.d.Audit.List(limit)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	priv := hasAnyRole(ident.Roles, s.readRoles())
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
	verify, _ := s.d.Audit.Verify()
	return map[string]any{"records": out, "count": len(out), "chain": verify}, nil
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

func (s *Service) ApproverEligible(ident Identity) bool {
	if ident.Subject == "" {
		return false
	}
	return s.d.Gov.ApproverEligible(governance.ApproverIdentity{Subject: ident.Subject, Roles: ident.Roles, DeptID: ident.DeptID})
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

type ticketPayload struct {
	ApprovalID  string `json:"approval_id"`
	ArgsDigest  string `json:"args_digest"`
	IssuedAtMs  int64  `json:"iat_ms"`
	ExpiresAtMs int64  `json:"exp_ms"`
}

func (s *Service) SignTicket(approvalID, argsDigest string, expiresAtMs int64) (string, error) {
	if expiresAtMs <= 0 {
		expiresAtMs = s.nowMs() + s.d.Cfg.ApprovalSLA()
	}
	raw, err := json.Marshal(ticketPayload{ApprovalID: approvalID, ArgsDigest: argsDigest, IssuedAtMs: s.nowMs(), ExpiresAtMs: expiresAtMs})
	if err != nil {
		return "", err
	}
	sig := s.d.Gov.KeyPair().Sign(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (s *Service) VerifyTicket(ticket, approvalID, argsDigest string) (bool, string) {
	parts := strings.Split(strings.TrimSpace(ticket), ".")
	if len(parts) != 2 {
		return false, "malformed ticket"
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false, "malformed ticket payload"
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false, "malformed ticket signature"
	}
	if !sign.Verify(s.d.Gov.KeyPair().Public, raw, sig) {
		return false, "ticket signature invalid"
	}
	var p ticketPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return false, "malformed ticket json"
	}
	if p.ApprovalID != approvalID {
		return false, "ticket approval_id mismatch"
	}
	if argsDigest != "" && p.ArgsDigest != argsDigest {
		return false, "ticket args_digest mismatch"
	}
	if p.ExpiresAtMs > 0 && s.nowMs() > p.ExpiresAtMs {
		return false, "ticket expired"
	}
	return true, ""
}

func hashAny(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *Service) PollEvents(ctx context.Context, afterSeq int64) ([]Event, error) {
	s.feedMu.Lock()
	defer s.feedMu.Unlock()
	first := !s.feedReady
	if first {
		s.feedReady = true
	}
	emit := func(ev Event) {
		if first {
			return
		}
		s.feedSeq++
		ev.Seq = s.feedSeq
		s.events = append(s.events, ev)
		if len(s.events) > 1024 {
			s.events = append([]Event(nil), s.events[len(s.events)-1024:]...)
		}
	}
	s.pollTasksLocked(emit)
	s.pollApprovalsLocked(emit)
	s.pollFunnelLocked(emit)
	s.pollAuditLocked(emit)
	s.pollSituationLocked(emit)
	out := []Event{}
	for _, ev := range s.events {
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	return out, nil
}

func taskHash(t *orchestration.TaskState) string {
	steps := make([]string, 0, len(t.Steps))
	for _, st := range t.Steps {
		steps = append(steps, st.StepID+":"+st.Status+":"+st.ApprovalID+":"+st.ReceiptID+":"+st.Outcome)
	}
	return hashAny(map[string]any{
		"status": t.Status, "reason": t.Reason, "updated": t.UpdatedAtMs, "steps": steps,
		"approvals": t.ApprovalIDs, "receipts": t.ReceiptIDs, "taken": t.TakenOver, "taken_by": t.TakenOverBy,
		"paused": t.TakeoverPaused,
	})
}

func (s *Service) pollTasksLocked(emit func(Event)) {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, t := range tasks {
		seen[t.TaskID] = true
		h := taskHash(t)
		if s.taskHashes[t.TaskID] == h {
			continue
		}
		s.taskHashes[t.TaskID] = h
		steps := make([]map[string]any, 0, len(t.Steps))
		for _, st := range t.Steps {
			summary := st.Reason
			if summary == "" {
				summary = st.Outcome
			}
			steps = append(steps, map[string]any{
				"step_id": st.StepID, "title": st.ToolName, "status": st.Status, "summary": summary,
				"tool_name": st.ToolName,
			})
		}
		sens := t.MaxSensitivity
		if sens == "" {
			sens = "S3"
		}
		data := map[string]any{
			"task_id": t.TaskID, "state": t.Status, "status": t.Status, "run_id": t.RunID,
			"steps": steps, "reason": t.Reason, "requester": t.Requester, "dept_id": t.DeptID,
			"intent_summary": t.IntentSummary, "skill_ref": t.SkillRef,
			"taken_over": t.TakenOver, "taken_over_by": t.TakenOverBy, "takeover_paused": t.TakeoverPaused,
			"terminal": t.IsTerminal(), "updated_at_ms": t.UpdatedAtMs,
		}
		if t.WaitingPrompt != "" && t.Status == orchestration.TaskWaitingInput {
			data["blocked_reason"] = t.WaitingPrompt
		}
		if t.Status == orchestration.TaskWaitingApproval || t.Status == orchestration.TaskWaitingBudget {
			data["blocked_reason"] = t.Status
		}
		if t.IsTerminal() {
			artifacts := []map[string]any{}
			if t.Manifest != nil {
				artifacts = append(artifacts, map[string]any{
					"name": "manifest", "ref": "manifest:" + t.Manifest.ManifestID,
					"digest": t.Manifest.ManifestHash,
				})
				data["manifest_id"] = t.Manifest.ManifestID
				data["manifest_hash"] = t.Manifest.ManifestHash
			}
			data["summary"] = t.ModelSummary
			data["artifacts"] = artifacts
			if t.Reason != "" {
				data["error"] = map[string]any{"message": t.Reason}
			}
			recs, _ := s.d.Audit.List(100)
			var receipt any
			for i := len(recs) - 1; i >= 0; i-- {
				if recs[i].TaskID == t.TaskID {
					receipt = map[string]any{
						"audit_id": recs[i].AuditID, "seq": recs[i].Seq,
						"record_hash": recs[i].RecordHash, "event_type": recs[i].EventType,
						"decision": recs[i].Decision,
					}
					break
				}
			}
			data["audit_receipt"] = receipt
		}
		emit(Event{
			Topic: "tasks", Sensitivity: sens, Requester: t.Requester, DeptID: t.DeptID,
			TaskID: t.TaskID, Data: data,
		})
	}
	for id := range s.taskHashes {
		if !seen[id] {
			delete(s.taskHashes, id)
		}
	}
}

func (s *Service) pollApprovalsLocked(emit func(Event)) {
	list, err := s.d.Gov.ListApprovals("")
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, rec := range list {
		seen[rec.ApprovalID] = true
		h := hashAny(map[string]any{"status": rec.Status, "approvers": rec.Approvers, "decided": rec.DecidedAtMs, "actions": len(rec.Actions)})
		prev, existed := s.apprHashes[rec.ApprovalID]
		if existed && prev == h {
			continue
		}
		s.apprHashes[rec.ApprovalID] = h
		sens := s.approvalSensitivity(rec)
		v := approvalToView(rec, sens, s.nowMs())
		data := map[string]any{
			"approval_id": v.ApprovalID, "task_id": v.TaskID, "run_id": v.RunID, "step_id": v.StepID,
			"tool_name": v.ToolName, "risk": v.Risk, "args_digest": v.ArgsDigest,
			"summary": v.RequestSummary, "request_summary": v.RequestSummary, "impact": v.Impact,
			"rollback": v.Rollback, "required_approvals": v.RequiredApprovals,
			"expires_at_ms": v.ExpiresAtMs, "status": v.Status, "approvers": v.Approvers,
			"requester": v.Requester, "dept_id": v.DeptID, "side_effect": v.SideEffect,
			"idempotency_key": v.IdempotencyKey, "created_at_ms": v.CreatedAtMs,
		}
		emit(Event{
			Topic: "approvals", Sensitivity: sens, Requester: rec.Requester, DeptID: rec.DeptID,
			TaskID: rec.TaskID, ApprovalID: rec.ApprovalID, Data: data,
		})
		if !existed && rec.Status == governance.ApprovalPending {
			notice := map[string]any{
				"notice_id": "notice-approval-" + rec.ApprovalID, "severity": "high",
				"title": "Approval required: " + rec.ToolName, "body": rec.RequestSummary,
				"refs": []string{"approval:" + rec.ApprovalID, "task:" + rec.TaskID},
				"actions": []map[string]any{{
					"kind": "approve", "approval_id": rec.ApprovalID, "args_digest": rec.ArgsDigest,
				}},
				"approval_id": rec.ApprovalID, "task_id": rec.TaskID, "args_digest": rec.ArgsDigest,
				"requester": rec.Requester,
			}
			emit(Event{
				Topic: "notices", Sensitivity: sens, Requester: rec.Requester, DeptID: rec.DeptID,
				TaskID: rec.TaskID, ApprovalID: rec.ApprovalID, Data: notice,
			})
		}
	}
	for id := range s.apprHashes {
		if !seen[id] {
			delete(s.apprHashes, id)
		}
	}
}

func (s *Service) pollFunnelLocked(emit func(Event)) {
	if s.d.Funnel == nil {
		return
	}
	snap := s.d.Funnel.Snapshot()
	keys := map[string]bool{}
	for k := range snap {
		keys[k] = true
	}
	for k := range s.funnelSnap {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		val := snap[name]
		old := s.funnelSnap[name]
		if val == old {
			continue
		}
		s.funnelSnap[name] = val
		emit(Event{Topic: "funnel", Sensitivity: "S1", Data: map[string]any{"name": name, "value": val, "delta": val - old}})
	}
}

func (s *Service) pollAuditLocked(emit func(Event)) {
	recs, err := s.d.Audit.List(0)
	if err != nil {
		return
	}
	for _, r := range recs {
		if r.Seq <= s.auditSeq {
			continue
		}
		s.auditSeq = r.Seq
		raw, _ := json.Marshal(r)
		data := map[string]any{}
		_ = json.Unmarshal(raw, &data)
		reqID := r.RequesterID
		if reqID == "" && r.Principal != nil {
			reqID = r.Principal.UserID
		}
		emit(Event{
			Topic: "audit", Sensitivity: "S1", Requester: reqID, DeptID: r.DeptID,
			TaskID: r.TaskID, ApprovalID: r.ApprovalTicketID, Data: data,
		})
	}
}

func (s *Service) pollSituationLocked(emit func(Event)) {
	changed := false
	_ = s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSituation)).ForEach(func(k, v []byte) error {
			key := string(k)
			h := hashAny(json.RawMessage(v))
			if s.situation[key] != h {
				s.situation[key] = h
				changed = true
			}
			return nil
		})
	})
	rev := uint64(0)
	if s.d.Situation != nil {
		rev = s.d.Situation.Revision()
	}
	if rev != s.sitRev || changed {
		s.sitRev = rev
		emit(Event{Topic: "situation", Sensitivity: "S1", TaskID: "", Data: map[string]any{
			"structured": true, "revision": rev,
		}})
	}
}

var _ = uuid.NewString
