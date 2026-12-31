package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/store"
	"agentos/shared/sign"
)

func nebulaCard(version int64, policy CapabilityCardPolicy, caps ...CapabilityCardEntry) *CapabilityCard {
	return &CapabilityCard{
		Schema: SchemaCapabilityCard, CoreID: "hub-b", BridgeID: "bridge-hub-b",
		CardVersion: version, CardDigest: "sha256:card" + strings.Repeat("0", 8),
		IssuedAtMs: 1000, ExpiresAtMs: 61000, Policy: policy, Capabilities: caps,
	}
}

func TestCapabilityCardDiffHighlightsAddedRemovedChangedAndPolicy(t *testing.T) {
	policy := CapabilityCardPolicy{MaxSensitivity: "S1", AllowedDepts: []string{"it-ops"}, MaxHops: 1, ApprovalModel: "local-governance", DelegateMaxSensitivity: "S1"}
	prev := nebulaCard(1, policy,
		CapabilityCardEntry{SkillID: "sample.one", Versions: []string{"1.0.0"}, ManifestDigest: "sha256:old", Domain: "sample", Sensitivity: "S1", SideEffect: "REVERSIBLE_WRITE", RequiresApproval: true},
		CapabilityCardEntry{SkillID: "sample.two", Versions: []string{"1.0.0"}, ManifestDigest: "sha256:tc", Domain: "sample", Sensitivity: "S1", SideEffect: "IRREVERSIBLE_WRITE", RequiresApproval: true},
	)
	nextPolicy := policy
	nextPolicy.MaxHops = 2
	next := nebulaCard(2, nextPolicy,
		CapabilityCardEntry{SkillID: "sample.one", Versions: []string{"1.0.0", "1.1.0"}, ManifestDigest: "sha256:new", Domain: "sample", Sensitivity: "S1", SideEffect: "REVERSIBLE_WRITE", RequiresApproval: true},
		CapabilityCardEntry{SkillID: "sample.three", Versions: []string{"1.0.0"}, ManifestDigest: "sha256:ab", Domain: "sample", Sensitivity: "S1", SideEffect: "READ_ONLY", RequiresApproval: false},
	)
	diff := buildCapabilityCardDiff(prev, next, 2000)
	if diff.FromVersion != 1 || diff.ToVersion != 2 || diff.ChangedAtMs != 2000 || diff.RenewalOnly {
		t.Fatalf("diff header unexpected: %+v", diff)
	}
	if len(diff.Added) != 1 || diff.Added[0].SkillID != "sample.three" {
		t.Fatalf("diff added unexpected: %+v", diff.Added)
	}
	if len(diff.Removed) != 1 || diff.Removed[0].SkillID != "sample.two" {
		t.Fatalf("diff removed unexpected: %+v", diff.Removed)
	}
	if len(diff.Changed) != 1 || diff.Changed[0].SkillID != "sample.one" || len(diff.Changed[0].Fields) != 2 {
		t.Fatalf("diff changed unexpected: %+v", diff.Changed)
	}
	if len(diff.PolicyChanges) != 1 || diff.PolicyChanges[0].Field != "max_hops" || diff.PolicyChanges[0].Before != "1" || diff.PolicyChanges[0].After != "2" {
		t.Fatalf("diff policy unexpected: %+v", diff.PolicyChanges)
	}
	renewal := buildCapabilityCardDiff(next, nebulaCard(3, nextPolicy, next.Capabilities...), 3000)
	if !renewal.RenewalOnly || len(renewal.Added) != 0 || len(renewal.Removed) != 0 || len(renewal.Changed) != 0 || len(renewal.PolicyChanges) != 0 {
		t.Fatalf("renewal-only diff unexpected: %+v", renewal)
	}
	raw, _ := json.Marshal(diff)
	if strings.Contains(string(raw), "bridge.key") || strings.Contains(string(raw), "private") {
		t.Fatalf("diff leaked sensitive material: %s", raw)
	}
}

func TestCardRenewalViewStatesAndWarningWindow(t *testing.T) {
	now := int64(100000)
	warn := int64(250)
	okView := cardRenewalView(now, now+1000, warn, true, true, "")
	if okView["state"] != "ok" || okView["due"] != false || okView["remaining_ms"] != int64(1000) {
		t.Fatalf("ok renewal unexpected: %+v", okView)
	}
	soon := cardRenewalView(now, now+200, warn, true, true, "")
	if soon["state"] != "due_soon" || soon["due"] != true || soon["remaining_ms"] != int64(200) {
		t.Fatalf("due_soon renewal unexpected: %+v", soon)
	}
	expired := cardRenewalView(now, now-5, warn, true, true, "")
	if expired["state"] != "expired" || expired["due"] != true || expired["remaining_ms"] != int64(0) {
		t.Fatalf("expired renewal unexpected: %+v", expired)
	}
	unsynced := cardRenewalView(now, 0, warn, false, false, "")
	if unsynced["state"] != "unsynced" || unsynced["due"] != false {
		t.Fatalf("unsynced renewal unexpected: %+v", unsynced)
	}
	invalid := cardRenewalView(now, now+1000, warn, true, false, "signature_invalid")
	if invalid["state"] != "invalid" || invalid["due"] != false {
		t.Fatalf("invalid renewal unexpected: %+v", invalid)
	}
}

func TestManifestSummaryContainsDigestAndSchemaFieldsWithoutSignature(t *testing.T) {
	b, _ := testCapabilityBridge(t, "bridge-hub-b")
	m := &CapabilityManifest{
		Schema: SchemaCapabilityManifest, CoreID: "hub-b", BridgeID: "bridge-hub-b",
		SkillID: "sample.echo", Version: "1.0.0", ManifestDigest: "sha256:" + strings.Repeat("ab", 32),
		Purpose: "示例能力", System: "sample", Domain: "sample", Sensitivity: "S1",
		SideEffect: "REVERSIBLE_WRITE", RequiresApproval: true, BoundTools: []string{"sample.one", "sample.two"},
		InputsSchema:  json.RawMessage(`{"type":"object","required":["item_id"],"properties":{"item_id":{"type":"string"},"note_id":{"type":"string"}}}`),
		OutputsSchema: json.RawMessage(`{"type":"object","properties":{"status":{"type":"string"}}}`),
		Limits:        &CapabilityManifestLimits{MaxIntentBytes: 16384, MaxContextBytes: 32768, MaxDeadlineMs: 600000},
		IssuedAtMs:    1000, ExpiresAtMs: 61000,
		Key: capabilityKey(b, b.bc.BridgeID), Signature: "c2lnbmF0dXJl",
	}
	view := manifestSummaryView("hub-b", m, false, 2000)
	raw, _ := json.Marshal(view)
	text := string(raw)
	if view["manifest_digest"] != m.ManifestDigest || view["domain"] != "sample" || view["purpose"] != "示例能力" {
		t.Fatalf("summary fields unexpected: %+v", view)
	}
	if strings.Contains(text, "c2lnbmF0dXJl") || strings.Contains(text, "public_key") || strings.Contains(text, "signature") {
		t.Fatalf("summary must not expose signature or key material: %s", text)
	}
	req, _ := view["inputs_required"].([]string)
	fields, _ := view["inputs_fields"].([]string)
	if len(req) != 1 || req[0] != "item_id" || len(fields) != 2 || fields[0] != "item_id" || fields[1] != "note_id" {
		t.Fatalf("summary schema fields unexpected: required=%v fields=%v", req, fields)
	}
	if view["cached"] != false || view["fetched_at_ms"] != int64(2000) {
		t.Fatalf("summary cache metadata unexpected: %+v", view)
	}
}

func TestManifestPullReasonClassifiesPeerErrorsDistinctly(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&remoteError{Status: http.StatusNotFound, Code: ErrCapabilityDenied}, "capability_unavailable"},
		{&remoteError{Status: http.StatusForbidden, Code: ErrQuarantined}, "peer_rejected"},
		{&remoteError{Status: http.StatusTooManyRequests, Code: ErrRateLimited}, "rate_limited"},
		{&remoteError{Status: http.StatusInternalServerError, Code: ErrInternal}, "upstream_error"},
		{errors.New("bridge: capability manifest rejected: signature_invalid"), "manifest_invalid"},
		{context.DeadlineExceeded, "peer_timeout"},
		{errors.New("dial tcp 127.0.0.1:1: connectex: connection refused"), "peer_unreachable"},
	}
	for _, tc := range cases {
		if got := manifestPullReason(tc.err); got != tc.want {
			t.Fatalf("manifestPullReason(%v)=%s want=%s", tc.err, got, tc.want)
		}
	}
	if !manifestPullHTTPError(&remoteError{Status: http.StatusInternalServerError, Code: ErrInternal}) {
		t.Fatalf("remote HTTP error must keep delegation continuation semantics")
	}
	if manifestPullHTTPError(errors.New("bridge: capability manifest rejected: signature_invalid")) {
		t.Fatalf("manifest validation failure must fail closed in delegation")
	}
	statusCases := []struct {
		reason string
		status int
		code   string
	}{
		{"capability_unavailable", http.StatusNotFound, "capability_unavailable"},
		{"manifest_invalid", http.StatusBadGateway, "capability_manifest_invalid"},
		{"rate_limited", http.StatusTooManyRequests, "rate_limited"},
		{"upstream_error", http.StatusBadGateway, "upstream_error"},
		{"peer_rejected", http.StatusBadGateway, "peer_rejected"},
		{"peer_timeout", http.StatusBadGateway, "upstream_unavailable"},
		{"peer_unreachable", http.StatusBadGateway, "upstream_unavailable"},
	}
	for _, tc := range statusCases {
		var ae *AdminError
		if !errors.As(manifestPullAdminError(tc.reason), &ae) || ae.Status != tc.status || ae.Code != tc.code {
			t.Fatalf("manifestPullAdminError(%s) unexpected: %+v", tc.reason, ae)
		}
	}
}

func TestSaveRotatedKeyFileReplacesAtomicallyAndRestores(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.key")
	oldKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := oldKP.Save(path); err != nil {
		t.Fatal(err)
	}
	oldRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	newKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := saveRotatedKeyFile(path, newKP); err != nil {
		t.Fatal(err)
	}
	curRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := sign.LoadKeyPair(path)
	if err != nil || string(loaded.Public) != string(newKP.Public) {
		t.Fatalf("rotated key file mismatch: err=%v", err)
	}
	if string(curRaw) == string(oldRaw) {
		t.Fatalf("rotated key file unchanged")
	}
	prevRaw, err := os.ReadFile(path + ".prev")
	if err != nil || string(prevRaw) != string(oldRaw) {
		t.Fatalf("backup .prev should preserve old key: err=%v", err)
	}
	if _, err := os.Stat(path + ".new"); !os.IsNotExist(err) {
		t.Fatalf("staging file .new must not remain: err=%v", err)
	}
	if err := restoreRotatedKeyFiles(path, oldRaw, nil, true, false); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(path)
	if err != nil || string(restored) != string(oldRaw) {
		t.Fatalf("restore main key failed: err=%v", err)
	}
	if _, err := os.Stat(path + ".prev"); !os.IsNotExist(err) {
		t.Fatalf("restore should remove newly created backup: err=%v", err)
	}
}

type nebulaMemBucket struct {
	name string
	tx   *nebulaMemTx
}

func (b *nebulaMemBucket) Get(key []byte) []byte {
	v, ok := b.tx.buckets[b.name][string(key)]
	if !ok {
		return nil
	}
	return append([]byte(nil), v...)
}

func (b *nebulaMemBucket) Put(key, value []byte) error {
	if b.name == store.BBridgeGrants && b.tx.backend.failAt > 0 {
		b.tx.backend.puts++
		if b.tx.backend.puts == b.tx.backend.failAt {
			return errors.New("injected grant persistence failure")
		}
	}
	if b.tx.buckets[b.name] == nil {
		b.tx.buckets[b.name] = map[string][]byte{}
	}
	b.tx.buckets[b.name][string(key)] = append([]byte(nil), value...)
	return nil
}

func (b *nebulaMemBucket) Delete(key []byte) error {
	delete(b.tx.buckets[b.name], string(key))
	return nil
}

func (b *nebulaMemBucket) ForEach(fn func(k, v []byte) error) error {
	keys := make([]string, 0, len(b.tx.buckets[b.name]))
	for k := range b.tx.buckets[b.name] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := fn([]byte(k), append([]byte(nil), b.tx.buckets[b.name][k]...)); err != nil {
			return err
		}
	}
	return nil
}

func (b *nebulaMemBucket) Cursor() store.CursorDriver { return nebulaMemCursor{} }

func (b *nebulaMemBucket) Stats() store.BucketStats {
	return store.BucketStats{KeyN: len(b.tx.buckets[b.name])}
}

type nebulaMemCursor struct{}

func (nebulaMemCursor) First() ([]byte, []byte)             { return nil, nil }
func (nebulaMemCursor) Next() ([]byte, []byte)              { return nil, nil }
func (nebulaMemCursor) Seek(prefix []byte) ([]byte, []byte) { return nil, nil }

type nebulaMemTx struct {
	buckets map[string]map[string][]byte
	backend *nebulaFailBackend
}

func (tx *nebulaMemTx) Bucket(name []byte) store.BucketDriver {
	return &nebulaMemBucket{name: string(name), tx: tx}
}

func (tx *nebulaMemTx) CreateBucketIfNotExists(name []byte) (store.BucketDriver, error) {
	if tx.buckets[string(name)] == nil {
		tx.buckets[string(name)] = map[string][]byte{}
	}
	return tx.Bucket(name), nil
}

type nebulaFailBackend struct {
	data   map[string]map[string][]byte
	failAt int
	puts   int
}

func cloneNebulaBuckets(src map[string]map[string][]byte) map[string]map[string][]byte {
	out := make(map[string]map[string][]byte, len(src))
	for name, bucket := range src {
		cp := make(map[string][]byte, len(bucket))
		for k, v := range bucket {
			cp[k] = append([]byte(nil), v...)
		}
		out[name] = cp
	}
	return out
}

func (f *nebulaFailBackend) Update(fn func(*store.Tx) error) error {
	work := cloneNebulaBuckets(f.data)
	if err := fn(store.WrapTx(&nebulaMemTx{buckets: work, backend: f})); err != nil {
		return err
	}
	f.data = work
	return nil
}

func (f *nebulaFailBackend) View(fn func(*store.Tx) error) error {
	work := cloneNebulaBuckets(f.data)
	return fn(store.WrapTx(&nebulaMemTx{buckets: work, backend: f}))
}

func (f *nebulaFailBackend) Close() error { return nil }
func (f *nebulaFailBackend) Path() string { return "nebula-mem" }

func TestBatchGrantDecisionPersistenceFailureHasNoPartialEffect(t *testing.T) {
	backend := &nebulaFailBackend{data: map[string]map[string][]byte{}, failAt: 2}
	auditStore, err := store.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = auditStore.Close() })
	au := audit.New(auditStore)
	pending := func(id, skill string) hub.CapabilityGrant {
		return hub.CapabilityGrant{
			GrantID: id, PeerID: "hub-b", Direction: GrantDirectionOutbound, Domain: "sample",
			SkillID: skill, VersionConstraint: "=1.0.0", MaxSensitivity: "S1",
			State: GrantStatePendingApproval, RequestedBy: "ops.zhang", Revision: 1, CreatedAtMs: 10, UpdatedAtMs: 10,
		}
	}
	g1 := pending("cg-batch-1", "sample.one")
	g2 := pending("cg-batch-2", "sample.two")
	b := &Bridge{
		cfg:          &config.Config{CoreID: "hub-b"},
		bc:           config.BridgeConfig{BridgeID: "bridge-hub-b", Federation: config.BridgeFederationConfig{Enabled: true}},
		st:           store.NewWithBackend(backend),
		au:           au,
		nowFn:        func() time.Time { return time.UnixMilli(5000) },
		grants:       map[string]hub.CapabilityGrant{g1.GrantID: g1, g2.GrantID: g2},
		grantsLoaded: true,
		peers:        map[string]*peerRuntime{},
	}
	items := []hub.CapabilityGrantDecisionItem{{PeerID: "hub-b", GrantID: g1.GrantID}, {PeerID: "hub-b", GrantID: g2.GrantID}}
	if _, err := b.BatchDecideCapabilityGrants("approver-li", "approved", "逐项核对", items); err == nil || !strings.Contains(err.Error(), "injected grant persistence failure") {
		t.Fatalf("batch decision should surface persistence failure: %v", err)
	}
	for _, id := range []string{g1.GrantID, g2.GrantID} {
		got := b.grants[id]
		if got.State != GrantStatePendingApproval || len(got.Approvals) != 0 || got.Revision != 1 {
			t.Fatalf("in-memory grant %s must remain untouched: %+v", id, got)
		}
	}
	if err := b.st.View(func(tx *store.Tx) error {
		bk := tx.Bucket([]byte(store.BBridgeGrants))
		if bk == nil {
			return nil
		}
		return bk.ForEach(func(k, v []byte) error {
			t.Fatalf("persisted grant %s should not exist after rollback", string(k))
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	records, err := au.List(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range records {
		if rec.Decision == "bridge_capability_grant_approved" || rec.Decision == "bridge_capability_grant_rejected" {
			t.Fatalf("failed batch must not write decision audit: %+v", rec)
		}
	}
}
