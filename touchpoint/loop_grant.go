package touchpoint

import (
	"strings"
	"time"

	"agentos/desktop"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type boundedCall struct {
	grant    *pb.BoundedExecutionGrant
	bounds   anchorloop.Bounds
	targetID string
	windowID string
	authText string
}

func sensitivityRank(s string) int {
	t := strings.ToUpper(strings.TrimSpace(s))
	if !strings.HasPrefix(t, "S") {
		return 99
	}
	n := 0
	for _, c := range t[1:] {
		if c < '0' || c > '9' {
			return 99
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func toolIsBoundedLoop(tool *pb.ToolContract) bool {
	return tool != nil && tool.ExecutionPolicy != nil && tool.ExecutionPolicy.ExecutionMode == anchorloop.ExecutionModeBoundedLoop
}

func (t *Touchpoint) checkLoopSD3(tool *pb.ToolContract, grant *pb.BoundedExecutionGrant) string {
	if grant != nil && tool.SideEffect == pb.ToolContract_IRREVERSIBLE_WRITE {
		return anchorloop.ReasonBoundedForbidden
	}
	if toolIsBoundedLoop(tool) {
		if tool.SideEffect == pb.ToolContract_IRREVERSIBLE_WRITE || sensitivityRank(tool.Sensitivity) >= 3 {
			return anchorloop.ReasonBoundedForbidden
		}
		if grant != nil && grant.ExecutionMode != anchorloop.ExecutionModeBoundedLoop {
			return anchorloop.ReasonGrantInvalid
		}
	}
	return ""
}

func grantIdentityValid(grant *pb.BoundedExecutionGrant) bool {
	return grant.GrantId != "" && grant.ExecutionMode == anchorloop.ExecutionModeBoundedLoop && grant.PolicyVersion == anchorloop.PolicyVersion
}

func grantMatchesCommand(cmd *pb.Command, grant *pb.BoundedExecutionGrant, argsDigest string) bool {
	if grant.TaskId != cmd.TaskId || grant.RunId != cmd.RunId || grant.StepId != cmd.StepId {
		return false
	}
	if grant.FunctionTool != cmd.ToolName || grant.ParamsDigest != argsDigest || grant.IdempotencyKey != cmd.IdempotencyKey {
		return false
	}
	if cmd.SkillRef != "" && grant.SkillRef != cmd.SkillRef {
		return false
	}
	return cmd.Approval == nil || grant.ApprovalId == "" || grant.ApprovalId == cmd.Approval.ApprovalId
}

func (t *Touchpoint) validateGrantBinding(cmd *pb.Command, tool *pb.ToolContract, grant *pb.BoundedExecutionGrant, argsDigest string) string {
	pub := t.corePublicKey()
	if pub == nil {
		return anchorloop.ReasonGrantInvalid
	}
	if err := anchorloop.VerifyGrant(pub, grant); err != nil {
		return anchorloop.ReasonGrantInvalid
	}
	if !grantIdentityValid(grant) {
		return anchorloop.ReasonGrantInvalid
	}
	if !grantMatchesCommand(cmd, grant, argsDigest) {
		return anchorloop.ReasonGrantBinding
	}
	if why := t.checkLoopSD3(tool, grant); why != "" {
		return why
	}
	return ""
}

func (t *Touchpoint) validateGrantTiming(grant *pb.BoundedExecutionGrant) string {
	nowMs := t.now().UnixMilli()
	if grant.IssuedAtMs > nowMs+5*60*1000 {
		return anchorloop.ReasonGrantInvalid
	}
	if grant.ExpiresAtMs <= nowMs {
		return anchorloop.ReasonGrantExpired
	}
	if grant.TtlMs <= 0 || grant.ExpiresAtMs-grant.IssuedAtMs > grant.TtlMs+1000 {
		return anchorloop.ReasonGrantInvalid
	}
	return ""
}

func (t *Touchpoint) executionLoopReady(skillRef string) string {
	cfg := t.cfg.Perception.ExecutionLoop
	if !cfg.Enabled {
		return "execution_loop_disabled"
	}
	if cfg.Mode == anchorloop.ExecutionModeVerifyOnly {
		return desktop.ReasonShadowModeReadOnly
	}
	if cfg.Mode != anchorloop.ExecutionModeBoundedLoop {
		return desktop.ReasonShadowModeReadOnly
	}
	if !desktop.ShadowAllowsWrite(t.desktopGate.shadowStage(skillIDFromRef(skillRef))) {
		return desktop.ReasonShadowModeReadOnly
	}
	if t.desktopGate == nil || t.desktopGate.service() == nil {
		return desktop.ReasonDesktopUnavailable
	}
	return ""
}

func (t *Touchpoint) effectiveCallBounds(grant *pb.BoundedExecutionGrant, tool *pb.ToolContract) anchorloop.Bounds {
	var policy anchorloop.Bounds
	if tool.ExecutionPolicy != nil && tool.ExecutionPolicy.Bounds != nil {
		policy = anchorloop.BoundsFromProto(tool.ExecutionPolicy.Bounds)
	}
	grantB := anchorloop.Bounds{
		MaxSteps: int(grant.MaxSteps), MaxActions: int(grant.MaxActions), MaxChars: int(grant.MaxChars),
		MaxRetries: int(grant.MaxRetries), TimeBudgetMs: grant.TimeBudgetMs,
		StepTimeoutMs: grant.StepTimeoutMs, TTLMs: grant.TtlMs,
	}
	hard := t.cfg.Perception.ExecutionLoop.bounds()
	return anchorloop.Strictest(grantB, policy, hard)
}

func stringParam(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func (t *Touchpoint) resolveTargetProcess(call *boundedCall, args map[string]any) string {
	target := stringParam(args, "target_process")
	if target == "" {
		return desktop.ReasonInvalidParams
	}
	known := false
	for _, ap := range t.cfg.Desktop.AllowedProcesses {
		if ap.ID == target {
			known = true
			break
		}
	}
	if !known {
		return anchorloop.StopProcessNotAllowed
	}
	if len(call.grant.AllowedProcesses) > 0 && !anchorloop.GrantTargetProcess(call.grant, target) {
		return anchorloop.StopProcessNotAllowed
	}
	call.targetID = target
	call.windowID = stringParam(args, "window_id")
	if call.windowID != "" {
		if _, err := desktop.ParseWindowID(call.windowID); err != nil {
			return anchorloop.StopTargetNotAllowed
		}
	}
	return ""
}

func (t *Touchpoint) prepareBoundedCall(cmd *pb.Command, tool *pb.ToolContract, args map[string]any, argsDigest string) (*boundedCall, string) {
	if t.checkLoopSD3(tool, cmd.BoundedGrant) != "" {
		return nil, anchorloop.ReasonBoundedForbidden
	}
	if !toolIsBoundedLoop(tool) {
		return nil, anchorloop.ReasonGrantInvalid
	}
	if cmd.BoundedGrant == nil {
		return nil, anchorloop.ReasonGrantInvalid
	}
	if why := t.validateGrantBinding(cmd, tool, cmd.BoundedGrant, argsDigest); why != "" {
		return nil, why
	}
	if why := t.validateGrantTiming(cmd.BoundedGrant); why != "" {
		return nil, why
	}
	if why := t.executionLoopReady(cmd.SkillRef); why != "" {
		return nil, why
	}
	call := &boundedCall{grant: cmd.BoundedGrant, bounds: t.effectiveCallBounds(cmd.BoundedGrant, tool)}
	if why := t.resolveTargetProcess(call, args); why != "" {
		return nil, why
	}
	if txt, ok := args["text"].(string); ok {
		if err := desktop.ValidateText(txt); err != nil {
			return nil, anchorloop.StopTextForbidden
		}
		call.authText = txt
	}
	return call, ""
}

func (t *Touchpoint) acquireLoopSlot(grantID string) bool {
	t.loopMu.Lock()
	defer t.loopMu.Unlock()
	if len(t.loopBusy) > 0 {
		return false
	}
	t.loopBusy[grantID] = true
	return true
}

func (t *Touchpoint) releaseLoopSlot(grantID string) {
	t.loopMu.Lock()
	delete(t.loopBusy, grantID)
	t.loopMu.Unlock()
}

func (t *Touchpoint) loadOrStartGrantState(grant *pb.BoundedExecutionGrant) (GrantState, string) {
	st, found, err := t.store.GetGrantState(grant.GrantId)
	if err != nil {
		return GrantState{}, anchorloop.ReasonGrantInvalid
	}
	if found {
		if st.Consumed {
			return st, anchorloop.ReasonGrantConsumed
		}
		if st.Running {
			st.Consumed = true
			st.Running = false
			st.StopReason = anchorloop.StopChannelLost
			st.UpdatedAtMs = t.now().UnixMilli()
			_ = t.store.SaveGrantState(st)
			return st, anchorloop.ReasonGrantConsumed
		}
		st.Running = true
		st.UpdatedAtMs = t.now().UnixMilli()
		_ = t.store.SaveGrantState(st)
		return st, ""
	}
	nowMs := t.now().UnixMilli()
	st = GrantState{GrantID: grant.GrantId, TaskID: grant.TaskId, StepID: grant.StepId, Running: true, StartedAtMs: nowMs, UpdatedAtMs: nowMs}
	_ = t.store.SaveGrantState(st)
	return st, ""
}

func elapsedSince(start time.Time, now func() time.Time) int64 {
	d := now().Sub(start).Milliseconds()
	if d < 0 {
		return 0
	}
	return d
}
