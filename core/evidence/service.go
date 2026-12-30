package evidence

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type StoredEvidence struct {
	EvidenceID   string `json:"evidence_id"`
	TaskID       string `json:"task_id"`
	TouchpointID string `json:"touchpoint_id"`
	BundleJSON   string `json:"bundle_json"`
	CreatedAtMs  int64  `json:"created_at_ms"`
	ExpiresAtMs  int64  `json:"expires_at_ms"`
}

type SkillStats struct {
	TouchpointID            string  `json:"touchpoint_id"`
	SkillID                 string  `json:"skill_id"`
	Samples                 int     `json:"samples"`
	Consistent              int     `json:"consistent"`
	ConsecutiveInconsistent int     `json:"consecutive_inconsistent"`
	BoundaryViolations      int     `json:"boundary_violations"`
	CircuitOpen             bool    `json:"circuit_open"`
	ConsistencyRate         float64 `json:"consistency_rate"`
	PromotionEligible       bool    `json:"promotion_eligible"`
}

func isBoundaryStop(reason string) bool {
	switch reason {
	case anchorloop.StopRegionViolation, anchorloop.StopActionNotAllowed, anchorloop.StopProcessNotAllowed,
		anchorloop.StopTargetNotAllowed, anchorloop.StopWindowChanged, anchorloop.StopTextForbidden,
		anchorloop.StopInvalidProposal, anchorloop.StopLocalEstop, anchorloop.StopEstopActive,
		anchorloop.StopTakeoverActive, anchorloop.StopTTLExpired:
		return true
	}
	return false
}

type IngestResult struct {
	Valid        bool   `json:"valid"`
	EvidenceID   string `json:"evidence_id,omitempty"`
	Digest       string `json:"digest,omitempty"`
	Sampled      bool   `json:"sampled"`
	Consistent   bool   `json:"consistent"`
	CircuitOpen  bool   `json:"circuit_open"`
	ManualReview bool   `json:"manual_review"`
	Degraded     bool   `json:"degraded"`
	Reason       string `json:"reason,omitempty"`
}

type Service struct {
	cfg   *config.Config
	st    *store.Store
	audit *audit.Logger
	now   func() time.Time

	mu     sync.Mutex
	multi  MultimodalVerifier
	skills map[string]*SkillStats
	det    DeterministicVerifier
}

func New(cfg *config.Config, st *store.Store, au *audit.Logger) *Service {
	framesMax := anchorloop.DefaultFramesMax
	if cfg != nil && cfg.Evidence.FramesMax > 0 {
		framesMax = cfg.Evidence.FramesMax
	}
	return &Service{
		cfg: cfg, st: st, audit: au, now: time.Now,
		skills: map[string]*SkillStats{},
		det:    DeterministicVerifier{FramesMax: framesMax},
	}
}

func (s *Service) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

func (s *Service) SetMultimodalVerifier(v MultimodalVerifier) {
	s.mu.Lock()
	s.multi = v
	s.mu.Unlock()
}

func (s *Service) lock() {
	s.mu.Lock()
}

func (s *Service) retentionDays() int {
	if s.cfg != nil && s.cfg.Evidence.RetentionDays > 0 {
		return s.cfg.Evidence.RetentionDays
	}
	return anchorloop.DefaultEvidenceRetentionDay
}

func (s *Service) circuitLimit() int {
	if s.cfg != nil && s.cfg.Evidence.CircuitFailures > 0 {
		return s.cfg.Evidence.CircuitFailures
	}
	return anchorloop.DefaultCircuitFailures
}

func (s *Service) samplingRate() float64 {
	if s.cfg != nil && s.cfg.Evidence.SamplingRateS2 > 0 {
		return s.cfg.Evidence.SamplingRateS2
	}
	return anchorloop.DefaultSamplingRateS2
}

func skillIDFromRef(ref string) string {
	s := strings.TrimSpace(ref)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "@"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

func (s *Service) skillKey(tpID, skillID string) string {
	return tpID + "|" + skillID
}

func (s *Service) auditRec(rec audit.Record) {
	if s.audit == nil {
		return
	}
	if rec.Principal == nil {
		rec.Principal = &audit.Principal{AgentID: "star-core"}
	}
	_, _ = s.audit.Append(rec)
}

func sigMatches(receiptSig []byte, bundleSig string) bool {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(bundleSig, "ed25519:"))
	if err != nil {
		return false
	}
	return len(raw) > 0 && len(raw) == len(receiptSig) && string(raw) == string(receiptSig)
}

func (s *Service) invalidAudit(tpID, taskID, runID, stepID, evidenceID, reason string) {
	s.auditRec(audit.Record{
		EventType: audit.TypeEvidence, TouchpointID: tpID, TaskID: taskID, RunID: runID, StepID: stepID,
		Decision: "evidence_invalid", EvidenceID: evidenceID, Detail: "reason=" + reason,
	})
}

func (s *Service) verifyAndParse(pub ed25519.PublicKey, tpID, taskID, runID, stepID string, r *pb.Receipt) (*anchorloop.EvidenceBundle, error) {
	if r == nil || strings.TrimSpace(r.EvidenceJson) == "" {
		s.invalidAudit(tpID, taskID, runID, stepID, r.GetEvidenceId(), "evidence_json_missing")
		return nil, errors.New("evidence_invalid: evidence_json_missing")
	}
	b, err := anchorloop.DecodeBundle(r.EvidenceJson)
	if err != nil {
		s.invalidAudit(tpID, taskID, runID, stepID, r.GetEvidenceId(), "bundle_parse_failed")
		return nil, errors.New("evidence_invalid: bundle_parse_failed")
	}
	if err := anchorloop.VerifyBundle(pub, b); err != nil {
		s.invalidAudit(tpID, taskID, runID, stepID, b.EvidenceID, err.Error())
		return nil, errors.New("evidence_invalid: " + err.Error())
	}
	if b.EvidenceID != r.EvidenceId || b.BundleDigest != r.EvidenceDigest || !sigMatches(r.EvidenceSignature, b.BundleSig) {
		s.invalidAudit(tpID, taskID, runID, stepID, b.EvidenceID, "receipt_evidence_binding_mismatch")
		return nil, errors.New("evidence_invalid: receipt_evidence_binding_mismatch")
	}
	if b.TaskID != taskID {
		s.invalidAudit(tpID, taskID, runID, stepID, b.EvidenceID, "task_binding_mismatch")
		return nil, errors.New("evidence_invalid: task_binding_mismatch")
	}
	return b, nil
}

func (s *Service) storeBundle(b *anchorloop.EvidenceBundle, tpID, taskID string) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	nowMs := s.now().UnixMilli()
	rec := StoredEvidence{
		EvidenceID: b.EvidenceID, TaskID: taskID, TouchpointID: tpID, BundleJSON: string(raw),
		CreatedAtMs: nowMs, ExpiresAtMs: nowMs + int64(s.retentionDays())*86_400_000,
	}
	blob, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BEvidence)).Put([]byte(b.EvidenceID), blob)
	})
}

func (s *Service) loadSkillStats(tpID, skillID string) (*SkillStats, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadSkillStatsLocked(tpID, skillID)
}

func (s *Service) loadSkillStatsLocked(tpID, skillID string) (*SkillStats, bool) {
	key := s.skillKey(tpID, skillID)
	if st, ok := s.skills[key]; ok {
		return st, false
	}
	st := &SkillStats{TouchpointID: tpID, SkillID: skillID}
	if s.st != nil {
		var raw []byte
		_ = s.st.View(func(tx *store.Tx) error {
			v := tx.Bucket([]byte(store.BKv)).Get([]byte("evidence:circuit:" + key))
			if v != nil {
				raw = append([]byte(nil), v...)
			}
			return nil
		})
		if string(raw) == "open" {
			st.CircuitOpen = true
		}
	}
	s.skills[key] = st
	return st, true
}

func (s *Service) persistCircuit(tpID, skillID string, open bool) {
	if s.st == nil {
		return
	}
	val := "closed"
	if open {
		val = "open"
	}
	_ = s.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Put([]byte("evidence:circuit:"+s.skillKey(tpID, skillID)), []byte(val))
	})
}

func hashRateSample(evidenceID string, rate float64) bool {
	if rate >= 1 {
		return true
	}
	if rate <= 0 {
		return false
	}
	sum := sha256.Sum256([]byte(evidenceID))
	n := binary.BigEndian.Uint64(sum[:8]) % 10000
	return float64(n) < rate*10000
}

func (s *Service) verifySampled(ctx context.Context, b *anchorloop.EvidenceBundle) (Verdict, error) {
	s.mu.Lock()
	multi := s.multi
	s.mu.Unlock()
	if multi != nil && multi.SupportsMultimodal() {
		start := time.Now()
		v, err := multi.Verify(ctx, MultimodalRequest{EvidenceID: b.EvidenceID, TaskID: b.TaskID, Tool: b.Tool, Bundle: b})
		v.ElapsedMs = time.Since(start).Milliseconds()
		v.Verifier = multi.Name()
		v.MultimodalChecked = true
		if err != nil {
			v.Consistent = false
			v.Reason = "multimodal_error:" + err.Error()
			v.ManualReview = true
		}
		return v, nil
	}
	start := time.Now()
	v, err := s.det.Verify(ctx, b)
	v.ElapsedMs = time.Since(start).Milliseconds()
	if s.cfg != nil && s.cfg.Evidence.MultimodalEnabled {
		v.Degraded = true
		v.ManualReview = true
		if v.Reason == "" {
			v.Reason = "multimodal_provider_unavailable"
		}
	}
	return v, err
}

func (s *Service) decideSampling(evidenceID, stopReason, result string, firstUse bool) bool {
	if firstUse {
		return true
	}
	if stopReason != anchorloop.StopDone || result != "succeeded" {
		return true
	}
	return hashRateSample(evidenceID, s.samplingRate())
}

func (s *Service) updateSkillStats(tpID, skillID, stopReason string, consistent bool) (bool, *SkillStats) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, _ := s.loadSkillStatsLocked(tpID, skillID)
	st.Samples++
	if isBoundaryStop(stopReason) {
		st.BoundaryViolations++
	}
	if consistent {
		st.Consistent++
		st.ConsecutiveInconsistent = 0
	} else {
		st.ConsecutiveInconsistent++
		if st.ConsecutiveInconsistent >= s.circuitLimit() && !st.CircuitOpen {
			st.CircuitOpen = true
			s.persistCircuit(tpID, skillID, true)
			s.auditRec(audit.Record{
				EventType: audit.TypeLoop, TouchpointID: tpID, Decision: "circuit_open",
				Detail: "skill=" + skillID + " consecutive_inconsistent=" + itoa(st.ConsecutiveInconsistent),
			})
		}
	}
	if st.Samples > 0 {
		st.ConsistencyRate = float64(st.Consistent) / float64(st.Samples)
	}
	minSamples := 50
	minRate := 0.99
	if s.cfg != nil {
		if s.cfg.Evidence.PromotionMinSample > 0 {
			minSamples = s.cfg.Evidence.PromotionMinSample
		}
		if s.cfg.Evidence.PromotionRate > 0 {
			minRate = s.cfg.Evidence.PromotionRate
		}
	}
	st.PromotionEligible = !st.CircuitOpen && st.BoundaryViolations == 0 && st.Samples >= minSamples && st.ConsistencyRate >= minRate
	return st.CircuitOpen, st
}

func itoa(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

func (s *Service) loopStatsJSON(b *anchorloop.EvidenceBundle) string {
	raw, err := json.Marshal(b.LoopStats)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (s *Service) Ingest(ctx context.Context, pub ed25519.PublicKey, tpID, taskID, runID, stepID string, r *pb.Receipt) (IngestResult, error) {
	b, err := s.verifyAndParse(pub, tpID, taskID, runID, stepID, r)
	if err != nil {
		return IngestResult{Valid: false, EvidenceID: r.GetEvidenceId()}, err
	}
	if err := s.storeBundle(b, tpID, taskID); err != nil {
		return IngestResult{Valid: false, EvidenceID: b.EvidenceID}, err
	}
	s.auditRec(audit.Record{
		EventType: audit.TypeEvidence, TouchpointID: tpID, TaskID: taskID, RunID: runID, StepID: stepID,
		Decision: "evidence_verified", EvidenceID: b.EvidenceID, EvidenceDigest: b.BundleDigest,
		EvidenceSig: b.BundleSig, StopReason: b.StopReason, LoopStats: s.loopStatsJSON(b),
		Detail: "result=" + b.Result + " selfcheck_passed=" + boolStr(b.SelfCheck.Passed) + " frames=" + itoa(len(b.MaskedFrames)),
	})
	skillID := skillIDFromRef(b.SkillRef)
	_, firstUse := s.loadSkillStats(tpID, skillID)
	sampled := firstUse || s.decideSampling(b.EvidenceID, b.StopReason, b.Result, firstUse)
	out := IngestResult{Valid: true, EvidenceID: b.EvidenceID, Digest: b.BundleDigest, Sampled: sampled, ManualReview: true}
	if !sampled {
		_, stats := s.updateSkillStats(tpID, skillID, b.StopReason, true)
		out.Consistent = true
		out.CircuitOpen = stats.CircuitOpen
		return out, nil
	}
	verdict, verr := s.verifySampled(ctx, b)
	if verr != nil && verdict.Reason == "" {
		verdict.Consistent = false
		verdict.Reason = verr.Error()
		verdict.Degraded = true
		verdict.ManualReview = true
	}
	open, stats := s.updateSkillStats(tpID, skillID, b.StopReason, verdict.Consistent)
	out.Consistent = verdict.Consistent
	out.CircuitOpen = open
	out.Degraded = verdict.Degraded
	out.ManualReview = verdict.ManualReview
	out.Reason = verdict.Reason
	decision := "sampled_consistent"
	if !verdict.Consistent {
		decision = "sampled_inconsistent"
	} else if verdict.Degraded {
		decision = "sampled_degraded"
	}
	s.auditRec(audit.Record{
		EventType: audit.TypeSampling, TouchpointID: tpID, TaskID: taskID, RunID: runID, StepID: stepID,
		Decision: decision, EvidenceID: b.EvidenceID, EvidenceDigest: b.BundleDigest,
		EvidenceSig: b.BundleSig, StopReason: b.StopReason, LoopStats: s.loopStatsJSON(b),
		Detail: "skill=" + skillID + " verifier=" + verdict.Verifier + " multimodal_checked=" + boolStr(verdict.MultimodalChecked) +
			" degraded=" + boolStr(verdict.Degraded) + " manual_review=" + boolStr(verdict.ManualReview) +
			" elapsed_ms=" + itoa(int(verdict.ElapsedMs)) + " reason=" + verdict.Reason +
			" consecutive_inconsistent=" + itoa(stats.ConsecutiveInconsistent),
	})
	if !verdict.Consistent {
		return out, errors.New("evidence_sampling_inconsistent: " + verdict.Reason)
	}
	return out, nil
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (s *Service) Get(evidenceID string) (*StoredEvidence, bool, error) {
	if s.st == nil || evidenceID == "" {
		return nil, false, nil
	}
	var rec StoredEvidence
	var found bool
	err := s.st.View(func(tx *store.Tx) error {
		raw := tx.Bucket([]byte(store.BEvidence)).Get([]byte(evidenceID))
		if raw == nil {
			return nil
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, found, err
	}
	return &rec, true, nil
}

func (s *Service) IsSkillCircuitOpen(tpID, skillID string) bool {
	st, _ := s.loadSkillStats(tpID, skillID)
	return st.CircuitOpen
}

func (s *Service) SkillMetrics() []SkillStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SkillStats, 0, len(s.skills))
	for _, st := range s.skills {
		out = append(out, *st)
	}
	return out
}

func (s *Service) CleanupExpired() int {
	if s.st == nil {
		return 0
	}
	nowMs := s.now().UnixMilli()
	var expired []string
	_ = s.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BEvidence)).ForEach(func(k, v []byte) error {
			var rec StoredEvidence
			if err := json.Unmarshal(v, &rec); err == nil && rec.ExpiresAtMs > 0 && rec.ExpiresAtMs < nowMs {
				expired = append(expired, string(k))
			}
			return nil
		})
	})
	if len(expired) == 0 {
		return 0
	}
	_ = s.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BEvidence))
		for _, k := range expired {
			_ = b.Delete([]byte(k))
		}
		return nil
	})
	return len(expired)
}
