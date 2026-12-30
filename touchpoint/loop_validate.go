package touchpoint

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"agentos/desktop"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type loopAction struct {
	Action     string
	BBox       [4]int
	RelX       int
	RelY       int
	Text       string
	TextDigest string
	TextLen    int
}

func findTargetWindow(svc *desktop.Service, targetID, pinnedWindowID string) (desktop.WindowInfo, bool, error) {
	res, err := svc.WindowList(nil)
	if err != nil {
		return desktop.WindowInfo{}, false, err
	}
	var match *desktop.WindowInfo
	for i := range res.Windows {
		w := &res.Windows[i]
		if w.OwnerID != targetID {
			continue
		}
		if pinnedWindowID != "" && w.WindowID != pinnedWindowID {
			continue
		}
		if pinnedWindowID != "" {
			return *w, true, nil
		}
		if match == nil || (w.Foreground && !match.Foreground) {
			match = w
		}
	}
	if match == nil {
		return desktop.WindowInfo{}, false, nil
	}
	return *match, true, nil
}

func windowStillMatches(svc *desktop.Service, w desktop.WindowInfo) bool {
	res, err := svc.WindowList(nil)
	if err != nil {
		return false
	}
	for _, cur := range res.Windows {
		if cur.WindowID == w.WindowID {
			return cur.OwnerID == w.OwnerID && cur.SnapshotDigest == w.SnapshotDigest && cur.ExeSHA256 == w.ExeSHA256
		}
	}
	return false
}

func loopAllowedActions(tool *pb.ToolContract, grant *pb.BoundedExecutionGrant) []string {
	policySet := map[string]bool{}
	if tool.ExecutionPolicy != nil && len(tool.ExecutionPolicy.AllowedActions) > 0 {
		for _, a := range tool.ExecutionPolicy.AllowedActions {
			policySet[a] = true
		}
	} else {
		for _, a := range anchorloop.DefaultAllowedActions {
			policySet[a] = true
		}
	}
	out := []string{}
	for _, a := range grant.GetAllowedActions() {
		if policySet[a] && anchorloop.ValidAction(a) {
			out = append(out, a)
		}
	}
	if len(grant.GetAllowedActions()) == 0 {
		for _, a := range anchorloop.DefaultAllowedActions {
			if policySet[a] {
				out = append(out, a)
			}
		}
	}
	return out
}

func actionAllowed(allowed []string, action string) bool {
	for _, a := range allowed {
		if a == action {
			return true
		}
	}
	return false
}

func proposalConfidenceLow(reply *desktop.LoopModelReply, threshold float64) bool {
	if reply.Proposal == nil {
		return false
	}
	if reply.UIUnderstanding.Confidence > 0 && reply.UIUnderstanding.Confidence < threshold {
		return true
	}
	return reply.Proposal.Confidence < threshold
}

func validateLoopTarget(proposal *desktop.LoopProposalAction, window desktop.WindowInfo, call *boundedCall) (int, int, string) {
	if proposal.Target.WindowID != window.WindowID {
		return 0, 0, anchorloop.StopTargetNotAllowed
	}
	x, y, w, h := proposal.Target.BBox[0], proposal.Target.BBox[1], proposal.Target.BBox[2], proposal.Target.BBox[3]
	if w <= 0 || h <= 0 || x < 0 || y < 0 {
		return 0, 0, anchorloop.StopRegionViolation
	}
	cw, ch := window.ClientRect[2], window.ClientRect[3]
	if x+w > cw || y+h > ch {
		return 0, 0, anchorloop.StopRegionViolation
	}
	return x + w/2, y + h/2, ""
}

func validateReplyBasics(reply *desktop.LoopModelReply, threshold float64) string {
	if reply == nil {
		return anchorloop.StopModelError
	}
	switch reply.Kind {
	case "unknown_ui":
		return anchorloop.StopUnknownUI
	case "error":
		return anchorloop.StopModelError
	case "proposal":
	default:
		return anchorloop.StopInvalidProposal
	}
	if reply.Proposal == nil {
		return anchorloop.StopInvalidProposal
	}
	if !reply.UIUnderstanding.Known {
		return anchorloop.StopUnknownUI
	}
	if proposalConfidenceLow(reply, threshold) {
		return anchorloop.StopLowConfidence
	}
	return ""
}

func prepareTypeTextAction(prop *desktop.LoopProposalAction, call *boundedCall, act *loopAction) string {
	if prop.Text != call.authText {
		return anchorloop.StopTextForbidden
	}
	act.Text = prop.Text
	act.TextDigest = anchorloop.TextDigest(prop.Text)
	act.TextLen = utf8.RuneCountInString(prop.Text)
	return ""
}

func validateLoopAct(prop *desktop.LoopProposalAction, call *boundedCall, window desktop.WindowInfo) (string, string, *loopAction) {
	if prop.Action != "click" && prop.Action != "type_text" {
		return anchorloop.StopActionNotAllowed, "", nil
	}
	rx, ry, why := validateLoopTarget(prop, window, call)
	if why != "" {
		return why, "", nil
	}
	act := &loopAction{Action: prop.Action, BBox: prop.Target.BBox, RelX: rx, RelY: ry}
	if prop.Action == "type_text" {
		if why := prepareTypeTextAction(prop, call, act); why != "" {
			return why, "", nil
		}
	}
	return "", "act", act
}

func validateLoopProposal(reply *desktop.LoopModelReply, call *boundedCall, window desktop.WindowInfo, allowed []string, threshold float64) (string, string, *loopAction) {
	if why := validateReplyBasics(reply, threshold); why != "" {
		return why, "", nil
	}
	prop := reply.Proposal
	if !anchorloop.ValidAction(prop.Action) {
		return anchorloop.StopInvalidProposal, "", nil
	}
	if !actionAllowed(allowed, prop.Action) {
		return anchorloop.StopActionNotAllowed, "", nil
	}
	switch prop.Action {
	case "done":
		return "", "done", nil
	case "wait", "noop":
		return "", "wait", nil
	}
	return validateLoopAct(prop, call, window)
}

func lastTypedDigest(actions []anchorloop.EvidenceAction) string {
	found := ""
	for _, a := range actions {
		if a.Action == "type_text" && a.Outcome == "succeeded" && a.TextDigest != "" {
			found = a.TextDigest
		}
	}
	return found
}

func evalSelfCheckCond(cond string, actions []anchorloop.EvidenceAction, goal desktop.LoopFunctionGoal, windowOK bool) (bool, string) {
	lc := strings.ToLower(cond)
	if strings.Contains(lc, "text") && (strings.Contains(lc, "digest") || strings.Contains(lc, "equals")) {
		found := lastTypedDigest(actions)
		return found != "" && found == goal.TextDigest, found
	}
	if strings.Contains(lc, "window") && (strings.Contains(lc, "present") || strings.Contains(lc, "visible")) {
		return windowOK, ""
	}
	return false, ""
}

func evaluateSelfCheck(postconditions []string, actions []anchorloop.EvidenceAction, goal desktop.LoopFunctionGoal, windowOK bool, windowID string) anchorloop.EvidenceSelfCheck {
	out := anchorloop.EvidenceSelfCheck{Expect: strings.Join(postconditions, ",")}
	if len(postconditions) == 0 {
		return out
	}
	passed := true
	observed := ""
	for _, cond := range postconditions {
		ok, obs := evalSelfCheckCond(cond, actions, goal, windowOK)
		if obs != "" {
			observed = obs
		}
		if !ok {
			passed = false
		}
	}
	out.Passed = passed
	out.ObservedDigest = observed
	return out
}

func actionSignature(a *loopAction) string {
	return a.Action + "|" + strconv.Itoa(a.RelX) + "|" + strconv.Itoa(a.RelY) + "|" + a.TextDigest
}
