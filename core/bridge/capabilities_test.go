package bridge

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"agentos/core/config"
	"agentos/shared/sign"
)

func testCapabilityBridge(t *testing.T, bridgeID string) (*Bridge, *sign.KeyPair) {
	t.Helper()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	b := &Bridge{
		cfg: &config.Config{CoreID: "hub-b"},
		bc:  config.BridgeConfig{BridgeID: bridgeID, Federation: config.BridgeFederationConfig{Enabled: true, CardTTLMs: 60000, ManifestCacheTTLMs: 30000}},
		kp:  kp,
	}
	return b, kp
}

func TestCapabilityManifestSignVerifyAndTamper(t *testing.T) {
	b, kp := testCapabilityBridge(t, "bridge-hub-b")
	m := &CapabilityManifest{
		Schema: SchemaCapabilityManifest, CoreID: "hub-b", BridgeID: "bridge-hub-b",
		SkillID: "sample.echo", Version: "1.0.0", Purpose: "示例能力",
		System: "sample", Domain: "sample", Sensitivity: "S1", SideEffect: "REVERSIBLE_WRITE",
		RequiresApproval: true, BoundTools: []string{"sample.one", "sample.two"},
		InputsSchema: json.RawMessage(`{"type":"object"}`), OutputsSchema: json.RawMessage(`{"type":"object"}`),
		Limits:     &CapabilityManifestLimits{MaxIntentBytes: manifestMaxIntentBytes, MaxContextBytes: manifestMaxContextBytes, MaxDeadlineMs: manifestMaxDeadlineMs},
		IssuedAtMs: 1000, ExpiresAtMs: 61000,
	}
	if err := signCapabilityManifest(b, m); err != nil {
		t.Fatal(err)
	}
	digest, reason := VerifyCapabilityManifest(kp.Public, m, "hub-b", "bridge-hub-b", 2000)
	if reason != "" || digest != m.ManifestDigest || m.ManifestDigest == "" {
		t.Fatalf("valid manifest rejected: reason=%s digest=%s", reason, digest)
	}
	if _, reason := VerifyCapabilityManifest(kp.Public, m, "hub-b", "bridge-hub-b", 62000); reason != "manifest_expired" {
		t.Fatalf("expired manifest reason=%s", reason)
	}
	other, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if _, reason := VerifyCapabilityManifest(other.Public, m, "hub-b", "bridge-hub-b", 2000); reason != "key_mismatch" {
		t.Fatalf("wrong key reason=%s", reason)
	}
	if _, reason := VerifyCapabilityManifest(kp.Public, m, "hub-a", "bridge-hub-b", 2000); reason != "identity_mismatch" {
		t.Fatalf("wrong core reason=%s", reason)
	}
	tampered := *m
	tampered.Purpose = "篡改的用途"
	if _, reason := VerifyCapabilityManifest(kp.Public, &tampered, "hub-b", "bridge-hub-b", 2000); reason != "digest_mismatch" {
		t.Fatalf("tampered manifest reason=%s", reason)
	}
	badSig := *m
	badSig.Signature = base64.StdEncoding.EncodeToString(make([]byte, 64))
	if _, reason := VerifyCapabilityManifest(kp.Public, &badSig, "hub-b", "bridge-hub-b", 2000); reason != "signature_invalid" {
		t.Fatalf("bad signature reason=%s", reason)
	}
	moved := *m
	moved.IssuedAtMs = 5000
	moved.ExpiresAtMs = 95000
	if _, reason := VerifyCapabilityManifest(kp.Public, &moved, "hub-b", "bridge-hub-b", 2000); reason != "" {
		t.Fatalf("manifest digest should bind content only, got reason=%s", reason)
	}
}

func TestCapabilityCardSignVerifyAndTamper(t *testing.T) {
	b, kp := testCapabilityBridge(t, "bridge-hub-b")
	card := &CapabilityCard{
		Schema: SchemaCapabilityCard, CoreID: "hub-b", BridgeID: "bridge-hub-b",
		CardVersion: 3, PreviousDigest: "sha256:" + "aa", IssuedAtMs: 1000, ExpiresAtMs: 61000,
		Policy: CapabilityCardPolicy{
			MaxSensitivity: "S1", AllowedDepts: []string{"it-ops"}, MaxHops: 1,
			ApprovalModel: "local-governance", DelegateMaxSensitivity: "S1",
		},
		Capabilities: []CapabilityCardEntry{{
			SkillID: "sample.echo", Versions: []string{"1.0.0"}, ManifestDigest: "sha256:" + "bb",
			Domain: "sample", Sensitivity: "S1", SideEffect: "REVERSIBLE_WRITE", RequiresApproval: true,
		}},
	}
	card.Key = capabilityKey(b, b.bc.BridgeID)
	digest, err := capabilityCardDigest(card)
	if err != nil {
		t.Fatal(err)
	}
	card.CardDigest = digest
	card.Signature = base64.StdEncoding.EncodeToString(b.kp.Sign([]byte(digest)))
	got, reason := VerifyCapabilityCard(kp.Public, card, "hub-b", "bridge-hub-b", 2000)
	if reason != "" || got != digest {
		t.Fatalf("valid card rejected: reason=%s digest=%s", reason, got)
	}
	if _, reason := VerifyCapabilityCard(kp.Public, card, "hub-b", "bridge-hub-b", 61000); reason != "card_expired" {
		t.Fatalf("expired card reason=%s", reason)
	}
	tampered := *card
	tampered.Policy.MaxSensitivity = "S3"
	if _, reason := VerifyCapabilityCard(kp.Public, &tampered, "hub-b", "bridge-hub-b", 2000); reason != "digest_mismatch" {
		t.Fatalf("tampered card reason=%s", reason)
	}
	tamperedCaps := *card
	tamperedCaps.Capabilities = append([]CapabilityCardEntry(nil), card.Capabilities...)
	tamperedCaps.Capabilities[0].Domain = "other"
	if _, reason := VerifyCapabilityCard(kp.Public, &tamperedCaps, "hub-b", "bridge-hub-b", 2000); reason != "digest_mismatch" {
		t.Fatalf("tampered card capabilities reason=%s", reason)
	}
	if _, reason := VerifyCapabilityCard(kp.Public, card, "hub-a", "bridge-hub-b", 2000); reason != "identity_mismatch" {
		t.Fatalf("wrong card identity reason=%s", reason)
	}
}
