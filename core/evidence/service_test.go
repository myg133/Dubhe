package evidence

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
	"agentos/shared/anchorloop"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type evidenceFixture struct {
	svc    *Service
	st     *store.Store
	au     *audit.Logger
	cfg    *config.Config
	kp     *sign.KeyPair
	coreKP *sign.KeyPair
}

func newEvidenceFixture(t *testing.T, mut func(*config.Config)) *evidenceFixture {
	t.Helper()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	cfg.Evidence.SamplingRateS2 = 0.15
	cfg.Evidence.CircuitFailures = 3
	cfg.Evidence.RetentionDays = 30
	cfg.Evidence.PromotionMinSample = 50
	cfg.Evidence.PromotionRate = 0.99
	if mut != nil {
		mut(cfg)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "evidence.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	kp, _ := sign.GenerateKeyPair()
	coreKP, _ := sign.GenerateKeyPair()
	return &evidenceFixture{svc: New(cfg, st, au), st: st, au: au, cfg: cfg, kp: kp, coreKP: coreKP}
}

func makeBundle(t *testing.T, kp *sign.KeyPair, evidenceID, skillRef, stopReason, result string, passed bool) *anchorloop.EvidenceBundle {
	t.Helper()
	action := anchorloop.EvidenceAction{
		Seq: 1, Action: "type_text", TargetWin: "win-1", BBox: [4]int{1, 1, 20, 10},
		TextDigest: anchorloop.TextDigest("hello"), TextLen: 5, Outcome: "succeeded",
	}
	d, _ := anchorloop.ActionEntryDigest(action)
	action.EntryDigest = d
	b := &anchorloop.EvidenceBundle{
		EvidenceID: evidenceID, TaskID: "task-1", GrantID: "bge-1", ApprovalID: "apr-1",
		SkillRef: skillRef, Tool: "ui.input_text",
		TargetProcess: anchorloop.EvidenceTargetProcess{ID: "notepad", ExeHash: "sha256:" + strings.Repeat("a", 64), PID: 100, StartTime: 1700000000000},
		Window:        anchorloop.EvidenceWindow{WindowID: "win-1", ClientRect: [4]int{0, 0, 80, 40}},
		Result:        result, StopReason: stopReason,
		LoopStats: anchorloop.EvidenceLoopStats{StepsUsed: 1, ActionsUsed: 1, CharsUsed: 5, RetriesUsed: 0, ElapsedMs: 10, StopReason: stopReason},
		MaskedFrames: []anchorloop.EvidenceMaskedFrame{{
			Seq: 1, Ref: "evd-frame-1", Digest: sign.DigestBytes([]byte("masked-frame")),
			Width: 80, Height: 40, MaskedRegions: [][4]int{{0, 0, 10, 10}}, VisibleWindowIDs: []string{"win-1"},
			DataBase64: base64.StdEncoding.EncodeToString([]byte("masked-frame")),
		}},
		Actions:   []anchorloop.EvidenceAction{action},
		SelfCheck: anchorloop.EvidenceSelfCheck{Expect: "field_value_equals_text_digest", ObservedDigest: anchorloop.TextDigest("hello"), Passed: passed},
		Model:     anchorloop.EvidenceModel{ID: "ui-navigator", Version: "1.0.0", Digest: "sha256:" + strings.Repeat("b", 64)},
	}
	if err := anchorloop.SealBundle(kp, b); err != nil {
		t.Fatal(err)
	}
	return b
}

func receiptFor(t *testing.T, b *anchorloop.EvidenceBundle) *pb.Receipt {
	t.Helper()
	raw, err := jsonMarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(b.BundleSig, "ed25519:"))
	if err != nil {
		t.Fatal(err)
	}
	return &pb.Receipt{
		ReceiptId: "rcpt-1", TaskId: b.TaskID, StepId: "step-1",
		EvidenceId: b.EvidenceID, EvidenceDigest: b.BundleDigest, EvidenceSignature: sig,
		StopReason: b.StopReason, EvidenceJson: string(raw),
	}
}

func jsonMarshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

func auditRecords(t *testing.T, au *audit.Logger) []audit.Record {
	t.Helper()
	recs, err := au.List(0)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func TestEvidenceIngestStoresVerifiesAndAuditsMetadataOnly(t *testing.T) {
	f := newEvidenceFixture(t, nil)
	b := makeBundle(t, f.kp, "evd-000000000001", "tp/ui_input_text@1.0.0#sha256:"+strings.Repeat("c", 64), anchorloop.StopDone, "succeeded", true)
	rec := receiptFor(t, b)
	res, err := f.svc.Ingest(context.Background(), f.kp.Public, "tp", "task-1", "run-1", "step-1", rec)
	if err != nil || !res.Valid || !res.Sampled || !res.Consistent {
		t.Fatalf("ingest unexpected: res=%+v err=%v", res, err)
	}
	if !res.Degraded || !res.ManualReview {
		t.Fatalf("no multimodal provider must degrade to manual review: %+v", res)
	}
	stored, ok, err := f.svc.Get(b.EvidenceID)
	if err != nil || !ok || stored.TaskID != "task-1" || !strings.Contains(stored.BundleJSON, b.BundleDigest) {
		t.Fatalf("stored evidence unexpected: ok=%v err=%v stored=%+v", ok, err, stored)
	}
	recs := auditRecords(t, f.au)
	var verified, sampled *audit.Record
	for i := range recs {
		r := &recs[i]
		if r.EventType == audit.TypeEvidence && r.Decision == "evidence_verified" {
			verified = r
		}
		if r.EventType == audit.TypeSampling && r.Decision == "sampled_degraded" {
			sampled = r
		}
	}
	if verified == nil || verified.EvidenceID != b.EvidenceID || verified.EvidenceDigest != b.BundleDigest || verified.StopReason != anchorloop.StopDone || verified.LoopStats == "" {
		t.Fatalf("evidence audit record missing metadata: %+v", verified)
	}
	if sampled == nil || !strings.Contains(sampled.Detail, "degraded=true") || !strings.Contains(sampled.Detail, "multimodal_checked=false") || !strings.Contains(sampled.Detail, "manual_review=true") {
		t.Fatalf("sampling audit unexpected: %+v", sampled)
	}
	if _, err := f.au.Verify(); err != nil {
		t.Fatal(err)
	}
}

func TestEvidenceInvalidSignatureIsAuditedAndNotStored(t *testing.T) {
	f := newEvidenceFixture(t, nil)
	b := makeBundle(t, f.kp, "evd-000000000002", "tp/ui@1.0.0#sha256:"+strings.Repeat("c", 64), anchorloop.StopDone, "succeeded", true)
	b.BundleDigest = "sha256:" + strings.Repeat("0", 64)
	rec := receiptFor(t, b)
	rec.EvidenceDigest = b.BundleDigest
	res, err := f.svc.Ingest(context.Background(), f.kp.Public, "tp", "task-1", "run-1", "step-1", rec)
	if err == nil || res.Valid || !strings.Contains(err.Error(), "evidence_invalid") {
		t.Fatalf("tampered evidence must be invalid: res=%+v err=%v", res, err)
	}
	if _, ok, _ := f.svc.Get(b.EvidenceID); ok {
		t.Fatal("invalid evidence must not be stored")
	}
	found := false
	for _, r := range auditRecords(t, f.au) {
		if r.EventType == audit.TypeEvidence && r.Decision == "evidence_invalid" && r.EvidenceID == b.EvidenceID {
			found = true
		}
	}
	if !found {
		t.Fatal("evidence_invalid audit record missing")
	}
}

type fakeMultimodal struct {
	supported bool
	verdict   Verdict
	calls     int
}

func (f *fakeMultimodal) Name() string             { return "fake-multimodal" }
func (f *fakeMultimodal) SupportsMultimodal() bool { return f.supported }
func (f *fakeMultimodal) Verify(ctx context.Context, req MultimodalRequest) (Verdict, error) {
	f.calls++
	v := f.verdict
	v.Verifier = f.Name()
	return v, nil
}

func TestSamplingCircuitBreakerAndMultimodalDegrade(t *testing.T) {
	f := newEvidenceFixture(t, func(c *config.Config) {
		c.Evidence.CircuitFailures = 3
		c.Evidence.MultimodalEnabled = true
		c.Evidence.SamplingRateS2 = 1.0
	})
	fm := &fakeMultimodal{supported: true, verdict: Verdict{Consistent: false, Reason: "mismatch"}}
	f.svc.SetMultimodalVerifier(fm)
	for i := 1; i <= 3; i++ {
		b := makeBundle(t, f.kp, "evd-breaker-0"+string(rune('0'+i)), "tp/ui@1.0.0#sha256:"+strings.Repeat("c", 64), anchorloop.StopDone, "succeeded", true)
		_, err := f.svc.Ingest(context.Background(), f.kp.Public, "tp", "task-1", "run-1", "step-1", receiptFor(t, b))
		if err == nil || !strings.Contains(err.Error(), "evidence_sampling_inconsistent") {
			t.Fatalf("bundle %d expected sampling inconsistent got %v", i, err)
		}
	}
	if fm.calls != 3 {
		t.Fatalf("multimodal verifier calls=%d", fm.calls)
	}
	if !f.svc.IsSkillCircuitOpen("tp", "ui") {
		t.Fatal("circuit must open after 3 consecutive inconsistent samples")
	}
	circuitAudit := false
	invalidAudit := false
	for _, r := range auditRecords(t, f.au) {
		if r.EventType == audit.TypeLoop && r.Decision == "circuit_open" {
			circuitAudit = true
		}
		if r.Decision == "sampled_inconsistent" {
			invalidAudit = true
		}
	}
	if !circuitAudit || !invalidAudit {
		t.Fatalf("audit records missing circuit/sampling: circuit=%v sampled=%v", circuitAudit, invalidAudit)
	}

	f2 := newEvidenceFixture(t, func(c *config.Config) {
		c.Evidence.MultimodalEnabled = true
		c.Evidence.PromotionMinSample = 1
	})
	fakeUnsupported := &fakeMultimodal{supported: false}
	f2.svc.SetMultimodalVerifier(fakeUnsupported)
	b := makeBundle(t, f2.kp, "evd-degrade-01", "tp/ui@1.0.0#sha256:"+strings.Repeat("c", 64), anchorloop.StopDone, "succeeded", true)
	res, err := f2.svc.Ingest(context.Background(), f2.kp.Public, "tp", "task-1", "run-1", "step-1", receiptFor(t, b))
	if err != nil || !res.Valid || !res.Degraded || !res.ManualReview || res.Consistent != true {
		t.Fatalf("unsupported multimodal must fail-closed to degraded manual review: res=%+v err=%v", res, err)
	}
	if fakeUnsupported.calls != 0 {
		t.Fatal("unsupported multimodal verifier must not be called")
	}
	metrics := f2.svc.SkillMetrics()
	if len(metrics) != 1 || metrics[0].Samples != 1 || !metrics[0].PromotionEligible {
		t.Fatalf("metrics unexpected: %+v", metrics)
	}
}

func TestSamplingFailureAndFirstUseAlwaysSampled(t *testing.T) {
	f := newEvidenceFixture(t, func(c *config.Config) {
		c.Evidence.SamplingRateS2 = 0.0001
	})
	b := makeBundle(t, f.kp, "evd-fail-0001", "tp/ui@1.0.0#sha256:"+strings.Repeat("c", 64), anchorloop.StopModelError, "failed", false)
	rec := receiptFor(t, b)
	res, err := f.svc.Ingest(context.Background(), f.kp.Public, "tp", "task-1", "run-1", "step-1", rec)
	if err != nil || !res.Valid || !res.Sampled {
		t.Fatalf("failed/stop call must be sampled 100%%: res=%+v err=%v", res, err)
	}
}
