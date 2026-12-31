package bridge

import (
	"encoding/json"
	"strings"
	"testing"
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
