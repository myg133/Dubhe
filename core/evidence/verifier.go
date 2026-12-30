package evidence

import (
	"context"
	"errors"

	"agentos/shared/anchorloop"
)

type Verdict struct {
	Consistent        bool   `json:"consistent"`
	MultimodalChecked bool   `json:"multimodal_checked"`
	Degraded          bool   `json:"degraded"`
	ManualReview      bool   `json:"manual_review"`
	Reason            string `json:"reason,omitempty"`
	Verifier          string `json:"verifier"`
	ElapsedMs         int64  `json:"elapsed_ms"`
}

type MultimodalRequest struct {
	EvidenceID string
	TaskID     string
	Tool       string
	Bundle     *anchorloop.EvidenceBundle
}

type MultimodalVerifier interface {
	Name() string
	SupportsMultimodal() bool
	Verify(ctx context.Context, req MultimodalRequest) (Verdict, error)
}

type DeterministicVerifier struct {
	FramesMax int
}

func (v DeterministicVerifier) Name() string { return "deterministic" }

func (v DeterministicVerifier) Verify(ctx context.Context, b *anchorloop.EvidenceBundle) (Verdict, error) {
	out := Verdict{Verifier: v.Name(), Degraded: true, ManualReview: true}
	if b == nil {
		out.Reason = "bundle_missing"
		return out, nil
	}
	maxFrames := v.FramesMax
	if maxFrames <= 0 {
		maxFrames = anchorloop.DefaultFramesMax
	}
	if err := checkBundleShape(b, maxFrames); err != nil {
		out.Reason = err.Error()
		return out, nil
	}
	out.Consistent = true
	return out, nil
}

func checkStopShape(b *anchorloop.EvidenceBundle) error {
	if !anchorloop.ValidStopReason(b.StopReason) {
		return errors.New("unknown_stop_reason")
	}
	if b.Result == "succeeded" {
		if b.StopReason != anchorloop.StopDone || !b.SelfCheck.Passed {
			return errors.New("success_without_done_selfcheck")
		}
	} else if b.StopReason == anchorloop.StopDone {
		return errors.New("non_success_with_done")
	}
	if b.LoopStats.StopReason != b.StopReason {
		return errors.New("loop_stats_stop_mismatch")
	}
	return nil
}

func checkLoopStats(b *anchorloop.EvidenceBundle, maxFrames int) error {
	if len(b.MaskedFrames) > maxFrames {
		return errors.New("frames_exceed_limit")
	}
	if b.LoopStats.ActionsUsed != len(b.Actions) {
		return errors.New("action_count_mismatch")
	}
	if b.LoopStats.ActionsUsed > b.LoopStats.StepsUsed {
		return errors.New("actions_exceed_steps")
	}
	if b.LoopStats.CharsUsed > anchorloop.DefaultMaxChars {
		return errors.New("chars_exceed_limit")
	}
	return nil
}

func checkEvidenceEntries(b *anchorloop.EvidenceBundle) error {
	if b.SelfCheck.Expect == "" {
		return errors.New("selfcheck_missing")
	}
	for _, f := range b.MaskedFrames {
		if f.Digest == "" || f.Ref == "" {
			return errors.New("frame_digest_missing")
		}
	}
	for _, a := range b.Actions {
		if a.EntryDigest == "" || a.Action == "" || a.Outcome == "" {
			return errors.New("action_entry_incomplete")
		}
	}
	return nil
}

func checkBundleShape(b *anchorloop.EvidenceBundle, maxFrames int) error {
	if err := checkStopShape(b); err != nil {
		return err
	}
	if err := checkLoopStats(b, maxFrames); err != nil {
		return err
	}
	return checkEvidenceEntries(b)
}
