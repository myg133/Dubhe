package touchpoint

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"agentos/desktop"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type loopRunResult struct {
	Decision       string
	Outcome        string
	Reason         string
	EvidenceID     string
	EvidenceDigest string
	EvidenceSig    []byte
	StopReason     string
	LoopStats      *pb.LoopStats
	EvidenceJSON   string
	ResultJSON     string
}

type loopRuntime struct {
	t              *Touchpoint
	svc            *desktop.Service
	call           *boundedCall
	cmd            *pb.Command
	tool           *pb.ToolContract
	args           map[string]any
	window         desktop.WindowInfo
	goal           desktop.LoopFunctionGoal
	allowed        []string
	state          GrantState
	start          time.Time
	frames         frameCollector
	actions        []anchorloop.EvidenceAction
	postconditions []string
	stepSeq        int
	frameSeq       int
	lastSig        string
	model          anchorloop.EvidenceModel
}

func (t *Touchpoint) executeBoundedLoop(ctx context.Context, cmd *pb.Command, tool *pb.ToolContract, args map[string]any, argsDigest string) loopRunResult {
	call, why := t.prepareBoundedCall(cmd, tool, args, argsDigest)
	if why != "" {
		return loopRunResult{Decision: "denied", Outcome: "failed", Reason: why}
	}
	if !t.acquireLoopSlot(call.grant.GrantId) {
		return loopRunResult{Decision: "denied", Outcome: "failed", Reason: anchorloop.ReasonGrantBusy}
	}
	defer t.releaseLoopSlot(call.grant.GrantId)
	state, why := t.loadOrStartGrantState(call.grant)
	if why != "" {
		return loopRunResult{Decision: "denied", Outcome: "failed", Reason: why}
	}
	startNow := t.now()
	rt := &loopRuntime{
		t: t, svc: t.desktopGate.service(), call: call, cmd: cmd, tool: tool, args: args,
		state: state, start: startNow, allowed: loopAllowedActions(tool, call.grant),
		frames:         frameCollector{max: t.cfg.Perception.ExecutionLoop.Evidence.FramesMax},
		postconditions: append([]string(nil), tool.ExecutionPolicy.Postconditions...),
	}
	if len(rt.postconditions) == 0 {
		rt.postconditions = []string{"field_value_equals_text_digest"}
	}
	rt.goal = desktop.LoopFunctionGoal{
		Expect: rt.postconditions[0], TextLen: utf8.RuneCountInString(call.authText),
		TextDigest: anchorloop.TextDigest(call.authText),
	}
	stopReason := rt.run(ctx)
	return rt.finish(stopReason)
}

func (rt *loopRuntime) persist(running bool) {
	rt.state.ElapsedMs = elapsedSince(rt.start, rt.t.now)
	rt.state.UpdatedAtMs = rt.t.now().UnixMilli()
	rt.state.Running = running
	_ = rt.t.store.SaveGrantState(rt.state)
}

func (rt *loopRuntime) preStepGate() string {
	cfg := rt.t.cfg
	if desktop.EstopLatched(cfg.Desktop.DesktopEstop.LatchFile) {
		return anchorloop.StopLocalEstop
	}
	if rt.t.now().UnixMilli() >= rt.call.grant.ExpiresAtMs {
		return anchorloop.StopTTLExpired
	}
	if elapsedSince(rt.start, rt.t.now) >= rt.call.bounds.TimeBudgetMs {
		return anchorloop.StopTimeBudget
	}
	if rt.state.StepsUsed >= rt.call.bounds.MaxSteps {
		return anchorloop.StopMaxSteps
	}
	if !windowStillMatches(rt.svc, rt.window) {
		return anchorloop.StopWindowChanged
	}
	return ""
}

func (rt *loopRuntime) observeFrame() string {
	f, _, err := rt.t.captureLoopFrame(rt.svc, rt.frameSeq+1)
	if err != nil {
		if desktop.ReasonCode(err) == desktop.ReasonLocalEstop {
			return anchorloop.StopLocalEstop
		}
		return anchorloop.StopTargetNotAllowed
	}
	rt.frameSeq++
	rt.frames.add(f)
	return ""
}

func (rt *loopRuntime) nextRequest(obs desktop.LoopObservation) desktop.LoopStepRequest {
	elapsed := elapsedSince(rt.start, rt.t.now)
	remainTime := rt.call.bounds.TimeBudgetMs - elapsed
	if remainTime < 0 {
		remainTime = 0
	}
	actionsRem := rt.call.bounds.MaxActions - rt.state.ActionsUsed
	if actionsRem < 0 {
		actionsRem = 0
	}
	retriesRem := rt.call.bounds.MaxRetries - rt.state.RetriesUsed
	if retriesRem < 0 {
		retriesRem = 0
	}
	return desktop.LoopStepRequest{
		RequestID: "lr-" + uuid.NewString()[:12], GrantID: rt.call.grant.GrantId,
		FunctionTool: rt.cmd.ToolName, TargetProcess: rt.call.targetID,
		Window:       desktop.LoopWindow{WindowID: rt.window.WindowID, ClientRect: rt.window.ClientRect},
		FunctionGoal: rt.goal, AllowedActions: append([]string(nil), rt.allowed...),
		LoopState: desktop.LoopState{
			Step: rt.state.StepsUsed + 1, StepsRemaining: rt.call.bounds.MaxSteps - rt.state.StepsUsed,
			ActionsRemaining: actionsRem, RetriesRemaining: retriesRem, ElapsedMs: elapsed, TimeRemainingMs: remainTime,
		},
		Observation: obs, ModelRef: rt.tool.ExecutionPolicy.ModelRef, StepTimeoutMs: rt.call.bounds.StepTimeoutMs,
	}
}

func (rt *loopRuntime) callModel(ctx context.Context, req desktop.LoopStepRequest) (*desktop.LoopModelReply, string) {
	model := rt.t.loopModelInstance()
	timeout := time.Duration(rt.call.bounds.StepTimeoutMs) * time.Millisecond
	mctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reply, err := model.Propose(mctx, req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(mctx.Err(), context.DeadlineExceeded) {
			return nil, anchorloop.StopModelTimeout
		}
		return nil, anchorloop.StopModelError
	}
	if reply != nil && (reply.ModelID != "" || reply.ModelDigest != "") {
		rt.model = anchorloop.EvidenceModel{ID: reply.ModelID, Version: reply.ModelVersion, Digest: reply.ModelDigest}
	}
	return reply, ""
}

func (rt *loopRuntime) observe() (desktop.LoopObservation, string) {
	f, obs, err := rt.t.captureLoopFrame(rt.svc, rt.frameSeq+1)
	if err != nil {
		if desktop.ReasonCode(err) == desktop.ReasonLocalEstop {
			return desktop.LoopObservation{}, anchorloop.StopLocalEstop
		}
		return desktop.LoopObservation{}, anchorloop.StopTargetNotAllowed
	}
	rt.frameSeq++
	rt.frames.add(f)
	return obs, ""
}

func (rt *loopRuntime) mapActError(err error) string {
	switch desktop.ReasonCode(err) {
	case desktop.ReasonLocalEstop:
		return anchorloop.StopLocalEstop
	case desktop.ReasonWindowChanged:
		return anchorloop.StopWindowChanged
	case desktop.ReasonProcessNotAllowed, desktop.ReasonWindowUnowned:
		return anchorloop.StopProcessNotAllowed
	case desktop.ReasonRegionViolation:
		return anchorloop.StopRegionViolation
	case desktop.ReasonTargetNotAllowed, desktop.ReasonWindowNotForeground:
		return anchorloop.StopTargetNotAllowed
	case desktop.ReasonTextRejected:
		return anchorloop.StopTextForbidden
	default:
		return anchorloop.StopActionNotAllowed
	}
}

func (rt *loopRuntime) recordAction(act *loopAction, outcome string) {
	entry := anchorloop.EvidenceAction{
		Seq: rt.stepSeq, Action: act.Action, TargetWin: rt.window.WindowID, BBox: act.BBox,
		TextDigest: act.TextDigest, TextLen: act.TextLen, Outcome: outcome,
	}
	if d, err := anchorloop.ActionEntryDigest(entry); err == nil {
		entry.EntryDigest = d
	}
	rt.actions = append(rt.actions, entry)
}

func (rt *loopRuntime) applyAction(act *loopAction) string {
	if rt.state.ActionsUsed >= rt.call.bounds.MaxActions {
		return anchorloop.StopMaxActions
	}
	if act.Action == "type_text" && rt.state.CharsUsed+act.TextLen > rt.call.bounds.MaxChars {
		return anchorloop.StopMaxChars
	}
	rt.state.ActionsUsed++
	if act.Action == "type_text" {
		rt.state.CharsUsed += act.TextLen
	}
	var err error
	if act.Action == "click" {
		_, err = rt.svc.MouseClick(map[string]any{
			"window_id": rt.window.WindowID, "x": act.RelX, "y": act.RelY,
			"button": "left", "count": 1, "snapshot_digest": rt.window.SnapshotDigest,
		})
	} else {
		_, err = rt.svc.TypeText(map[string]any{
			"window_id": rt.window.WindowID, "text": act.Text, "snapshot_digest": rt.window.SnapshotDigest,
		})
	}
	if err != nil {
		rt.recordAction(act, "failed")
		rt.persist(true)
		return rt.mapActError(err)
	}
	rt.recordAction(act, "succeeded")
	rt.persist(true)
	return rt.observeFrame()
}

func (rt *loopRuntime) handleAction(act *loopAction) string {
	sig := actionSignature(act)
	if rt.lastSig == sig {
		if rt.state.RetriesUsed >= rt.call.bounds.MaxRetries {
			return anchorloop.StopMaxRetries
		}
		rt.state.RetriesUsed++
	}
	rt.lastSig = sig
	return rt.applyAction(act)
}

func (rt *loopRuntime) windowUsable() bool {
	if rt.window.WindowID == "" {
		return false
	}
	return windowStillMatches(rt.svc, rt.window)
}

func (rt *loopRuntime) handleDone() string {
	sc := evaluateSelfCheck(rt.postconditions, rt.actions, rt.goal, rt.windowUsable(), rt.window.WindowID)
	if sc.Passed {
		return anchorloop.StopDone
	}
	return anchorloop.StopSelfcheckFailed
}

func (rt *loopRuntime) run(ctx context.Context) string {
	win, found, err := findTargetWindow(rt.svc, rt.call.targetID, rt.call.windowID)
	if err != nil {
		if desktop.ReasonCode(err) == desktop.ReasonLocalEstop {
			return anchorloop.StopLocalEstop
		}
		return anchorloop.StopTargetNotAllowed
	}
	if !found {
		return anchorloop.StopTargetNotAllowed
	}
	rt.window = win
	if why := rt.observeFrame(); why != "" {
		return why
	}
	for {
		if why := rt.preStepGate(); why != "" {
			return why
		}
		rt.state.StepsUsed++
		rt.stepSeq = rt.state.StepsUsed
		rt.persist(true)
		obs, why := rt.observe()
		if why != "" {
			return why
		}
		req := rt.nextRequest(obs)
		reply, why := rt.callModel(ctx, req)
		if why != "" {
			return why
		}
		threshold := rt.t.cfg.Perception.ExecutionLoop.LowConfidenceThreshold
		why, kind, act := validateLoopProposal(reply, rt.call, rt.window, rt.allowed, threshold)
		if why != "" {
			return why
		}
		if kind == "done" {
			return rt.handleDone()
		}
		if kind == "wait" {
			continue
		}
		if why := rt.handleAction(act); why != "" {
			return why
		}
	}
}

func (rt *loopRuntime) selfCheck(stopReason string) anchorloop.EvidenceSelfCheck {
	return evaluateSelfCheck(rt.postconditions, rt.actions, rt.goal, rt.windowUsable(), rt.window.WindowID)
}

func (rt *loopRuntime) finish(stopReason string) loopRunResult {
	result := "failed"
	if stopReason == anchorloop.StopDone {
		result = "succeeded"
	}
	sc := rt.selfCheck(stopReason)
	stats := anchorloop.EvidenceLoopStats{
		StepsUsed: rt.state.StepsUsed, ActionsUsed: rt.state.ActionsUsed, CharsUsed: rt.state.CharsUsed,
		RetriesUsed: rt.state.RetriesUsed, ElapsedMs: elapsedSince(rt.start, rt.t.now), StopReason: stopReason,
		Model: rt.model,
	}
	target := anchorloop.EvidenceTargetProcess{
		ID: rt.call.targetID, ExeHash: rt.window.ExeSHA256, PID: rt.window.PID, StartTime: rt.window.ProcessStartTimeMs,
	}
	win := anchorloop.EvidenceWindow{WindowID: rt.window.WindowID, ClientRect: rt.window.ClientRect}
	bundle := makeEvidenceBundle(rt.call, rt.cmd, rt.tool, target, win, result, stopReason,
		rt.frames.frames, rt.actions, sc, stats, rt.model)
	_ = anchorloop.SealBundle(rt.t.kp, bundle)
	rawJSON, _ := json.Marshal(bundle)
	rt.state.Consumed = true
	rt.state.StopReason = stopReason
	rt.persist(false)
	rt.t.auditLoopEvent("loop_stopped", map[string]any{
		"grant_id": rt.call.grant.GrantId, "task_id": rt.cmd.TaskId, "step_id": rt.cmd.StepId,
		"tool": rt.cmd.ToolName, "stop_reason": stopReason, "steps_used": stats.StepsUsed,
		"actions_used": stats.ActionsUsed, "chars_used": stats.CharsUsed, "retries_used": stats.RetriesUsed,
		"evidence_id": bundle.EvidenceID, "evidence_digest": bundle.BundleDigest,
	})
	return loopRunResult{
		Decision: "allowed", Outcome: result, Reason: stopReason,
		EvidenceID: bundle.EvidenceID, EvidenceDigest: bundle.BundleDigest,
		EvidenceSig: evidenceSignatureBytes(bundle.BundleSig), StopReason: stopReason,
		LoopStats: loopStatsProto(stats), EvidenceJSON: string(rawJSON),
		ResultJSON: bundleSummaryJSON(bundle),
	}
}

func (t *Touchpoint) auditLoopEvent(event string, extra map[string]any) {
	if t.desktopGate == nil || t.desktopGate.audit == nil {
		return
	}
	rec := map[string]any{"component": "touchpointd", "touchpoint_id": t.cfg.TouchpointID, "event": event, "ts_ms": t.now().UnixMilli()}
	for k, v := range extra {
		rec[k] = v
	}
	_ = t.desktopGate.audit.Append(rec)
}
