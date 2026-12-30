package anchorloop

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agentos/shared/sign"
)

type EvidenceTargetProcess struct {
	ID        string `json:"id"`
	ExeHash   string `json:"exe_hash,omitempty"`
	PID       int    `json:"pid,omitempty"`
	StartTime int64  `json:"start_time,omitempty"`
}

type EvidenceWindow struct {
	WindowID   string `json:"window_id"`
	ClientRect [4]int `json:"client_rect,omitempty"`
}

type EvidenceMaskedFrame struct {
	Seq              int      `json:"seq"`
	Ref              string   `json:"ref"`
	Digest           string   `json:"digest"`
	Width            int      `json:"width"`
	Height           int      `json:"height"`
	MaskedRegions    [][4]int `json:"masked_regions"`
	VisibleWindowIDs []string `json:"visible_window_ids"`
	DataBase64       string   `json:"data_b64,omitempty"`
}

type EvidenceAction struct {
	Seq         int    `json:"seq"`
	Action      string `json:"action"`
	TargetWin   string `json:"target_window"`
	BBox        [4]int `json:"bbox"`
	TextDigest  string `json:"text_digest,omitempty"`
	TextLen     int    `json:"text_len"`
	Outcome     string `json:"outcome"`
	EntryDigest string `json:"entry_digest,omitempty"`
}

type EvidenceSelfCheck struct {
	Expect         string `json:"expect"`
	ObservedDigest string `json:"observed_digest,omitempty"`
	Passed         bool   `json:"passed"`
}

type EvidenceModel struct {
	ID      string `json:"id,omitempty"`
	Version string `json:"version,omitempty"`
	Digest  string `json:"digest,omitempty"`
	Runtime string `json:"runtime,omitempty"`
}

type EvidenceLoopStats struct {
	StepsUsed   int           `json:"steps_used"`
	ActionsUsed int           `json:"actions_used"`
	CharsUsed   int           `json:"chars_used"`
	RetriesUsed int           `json:"retries_used"`
	ElapsedMs   int64         `json:"elapsed_ms"`
	StopReason  string        `json:"stop_reason"`
	Model       EvidenceModel `json:"model,omitempty"`
}

type EvidenceBundle struct {
	EvidenceID    string                `json:"evidence_id"`
	TaskID        string                `json:"task_id"`
	GrantID       string                `json:"grant_id"`
	ApprovalID    string                `json:"approval_id"`
	SkillRef      string                `json:"skill_ref"`
	Tool          string                `json:"tool"`
	TargetProcess EvidenceTargetProcess `json:"target_process"`
	Window        EvidenceWindow        `json:"window"`
	Result        string                `json:"result"`
	StopReason    string                `json:"stop_reason"`
	LoopStats     EvidenceLoopStats     `json:"loop_stats"`
	MaskedFrames  []EvidenceMaskedFrame `json:"masked_frames"`
	Actions       []EvidenceAction      `json:"actions"`
	SelfCheck     EvidenceSelfCheck     `json:"selfcheck"`
	Model         EvidenceModel         `json:"model,omitempty"`
	BundleDigest  string                `json:"bundle_digest"`
	BundleSig     string                `json:"bundle_sig"`
}

func evidenceDigestPayload(b *EvidenceBundle) ([]byte, error) {
	cp := *b
	cp.BundleDigest = ""
	cp.BundleSig = ""
	return json.Marshal(cp)
}

func ComputeBundleDigest(b *EvidenceBundle) (string, error) {
	raw, err := evidenceDigestPayload(b)
	if err != nil {
		return "", err
	}
	return sign.DigestBytes(raw), nil
}

func ActionEntryDigest(a EvidenceAction) (string, error) {
	cp := a
	cp.EntryDigest = ""
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	return sign.DigestBytes(raw), nil
}

func TextDigest(text string) string {
	return sign.DigestBytes([]byte("agentos-ui-text-v1|" + text))
}

func SealBundle(kp *sign.KeyPair, b *EvidenceBundle) error {
	if b == nil || kp == nil {
		return errors.New("evidence bundle or key is nil")
	}
	for i := range b.Actions {
		if b.Actions[i].EntryDigest == "" {
			d, err := ActionEntryDigest(b.Actions[i])
			if err != nil {
				return err
			}
			b.Actions[i].EntryDigest = d
		}
	}
	d, err := ComputeBundleDigest(b)
	if err != nil {
		return err
	}
	b.BundleDigest = d
	b.BundleSig = "ed25519:" + base64.StdEncoding.EncodeToString(kp.Sign([]byte(d)))
	return nil
}

func frameDigestValid(f EvidenceMaskedFrame) bool {
	if f.DataBase64 == "" {
		return strings.HasPrefix(f.Digest, "sha256:")
	}
	raw, err := base64.StdEncoding.DecodeString(f.DataBase64)
	if err != nil {
		return false
	}
	return sign.DigestBytes(raw) == f.Digest
}

func verifyBundleIdentity(pub ed25519.PublicKey, b *EvidenceBundle) error {
	if b == nil {
		return errors.New("evidence bundle is nil")
	}
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("evidence public key unavailable")
	}
	if b.EvidenceID == "" || b.TaskID == "" || b.GrantID == "" || b.Tool == "" {
		return errors.New("evidence bundle missing required identity fields")
	}
	return nil
}

func verifyBundleFrames(b *EvidenceBundle) error {
	if len(b.MaskedFrames) > DefaultFramesMax {
		return fmt.Errorf("evidence frames exceed %d", DefaultFramesMax)
	}
	for _, f := range b.MaskedFrames {
		if !frameDigestValid(f) {
			return errors.New("evidence frame digest mismatch")
		}
	}
	return nil
}

func verifyBundleActions(b *EvidenceBundle) error {
	for _, a := range b.Actions {
		if a.EntryDigest == "" {
			continue
		}
		d, err := ActionEntryDigest(a)
		if err != nil || d != a.EntryDigest {
			return errors.New("evidence action digest mismatch")
		}
	}
	return nil
}

func verifyBundleSignature(pub ed25519.PublicKey, b *EvidenceBundle) error {
	d, err := ComputeBundleDigest(b)
	if err != nil {
		return err
	}
	if d != b.BundleDigest {
		return errors.New("evidence bundle digest mismatch")
	}
	sig := strings.TrimPrefix(b.BundleSig, "ed25519:")
	rawSig, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || !sign.Verify(pub, []byte(d), rawSig) {
		return errors.New("evidence bundle signature invalid")
	}
	return nil
}

func VerifyBundle(pub ed25519.PublicKey, b *EvidenceBundle) error {
	if err := verifyBundleIdentity(pub, b); err != nil {
		return err
	}
	if err := verifyBundleFrames(b); err != nil {
		return err
	}
	if err := verifyBundleActions(b); err != nil {
		return err
	}
	return verifyBundleSignature(pub, b)
}

func DecodeBundle(raw string) (*EvidenceBundle, error) {
	var b EvidenceBundle
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return nil, err
	}
	return &b, nil
}
