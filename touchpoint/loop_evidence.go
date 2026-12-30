package touchpoint

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"

	"agentos/desktop"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const loopFrameMaxBytes = 262144

type frameCollector struct {
	max    int
	frames []anchorloop.EvidenceMaskedFrame
}

func (c *frameCollector) add(f anchorloop.EvidenceMaskedFrame) {
	if c.max <= 0 {
		return
	}
	if len(c.frames) < c.max {
		c.frames = append(c.frames, f)
		return
	}
	if c.max == 1 {
		c.frames[0] = f
		return
	}
	copy(c.frames[1:], c.frames[2:])
	c.frames[len(c.frames)-1] = f
}

func maskedRegionArrays(in []desktop.MaskedRegion) [][4]int {
	out := make([][4]int, 0, len(in))
	for _, r := range in {
		out = append(out, r.Rect)
	}
	return out
}

func (t *Touchpoint) captureLoopFrame(svc *desktop.Service, seq int) (anchorloop.EvidenceMaskedFrame, desktop.LoopObservation, error) {
	res, err := svc.Screenshot(nil)
	if err != nil {
		return anchorloop.EvidenceMaskedFrame{}, desktop.LoopObservation{}, err
	}
	raw, rerr := os.ReadFile(res.ImageRef)
	if rerr != nil {
		return anchorloop.EvidenceMaskedFrame{}, desktop.LoopObservation{}, rerr
	}
	f := anchorloop.EvidenceMaskedFrame{
		Seq: seq, Ref: fmt.Sprintf("evd-frame-%d", seq), Digest: res.SHA256,
		Width: res.Width, Height: res.Height,
		MaskedRegions: maskedRegionArrays(res.MaskedRegions), VisibleWindowIDs: append([]string(nil), res.VisibleWindowIDs...),
	}
	if len(raw) <= loopFrameMaxBytes {
		f.DataBase64 = base64.StdEncoding.EncodeToString(raw)
	}
	obs := desktop.LoopObservation{
		FrameRef: f.Ref, FrameDigest: f.Digest, Width: f.Width, Height: f.Height,
		MaskedRegions: f.MaskedRegions, VisibleWindowIDs: append([]string(nil), f.VisibleWindowIDs...),
	}
	return f, obs, nil
}

func makeEvidenceBundle(call *boundedCall, cmd *pb.Command, tool *pb.ToolContract, target anchorloop.EvidenceTargetProcess,
	window anchorloop.EvidenceWindow, result, stopReason string, frames []anchorloop.EvidenceMaskedFrame,
	actions []anchorloop.EvidenceAction, selfcheck anchorloop.EvidenceSelfCheck, stats anchorloop.EvidenceLoopStats, model anchorloop.EvidenceModel) *anchorloop.EvidenceBundle {
	approvalID := call.grant.ApprovalId
	if cmd.Approval != nil && cmd.Approval.ApprovalId != "" {
		approvalID = cmd.Approval.ApprovalId
	}
	return &anchorloop.EvidenceBundle{
		EvidenceID: "evd-" + uuid.NewString()[:12], TaskID: cmd.TaskId, GrantID: call.grant.GrantId,
		ApprovalID: approvalID, SkillRef: cmd.SkillRef, Tool: cmd.ToolName,
		TargetProcess: target, Window: window, Result: result, StopReason: stopReason,
		LoopStats: stats, MaskedFrames: frames, Actions: actions, SelfCheck: selfcheck, Model: model,
	}
}

func loopStatsProto(s anchorloop.EvidenceLoopStats) *pb.LoopStats {
	return &pb.LoopStats{
		StepsUsed: int32(s.StepsUsed), ActionsUsed: int32(s.ActionsUsed), CharsUsed: int32(s.CharsUsed),
		RetriesUsed: int32(s.RetriesUsed), ElapsedMs: s.ElapsedMs, StopReason: s.StopReason,
		ModelId: s.Model.ID, ModelVersion: s.Model.Version, ModelDigest: s.Model.Digest,
	}
}

func bundleSummaryJSON(b *anchorloop.EvidenceBundle) string {
	summary := map[string]any{
		"evidence_id": b.EvidenceID, "evidence_digest": b.BundleDigest, "stop_reason": b.StopReason,
		"result": b.Result, "loop_stats": b.LoopStats, "actions": len(b.Actions), "frames": len(b.MaskedFrames),
		"selfcheck_passed": b.SelfCheck.Passed,
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func evidenceSignatureBytes(sig string) []byte {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sig, "ed25519:"))
	if err != nil {
		return nil
	}
	return raw
}
