package tests

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/bridge"
)

func r25DirectManifest(t *testing.T, env *r20Env, skill, version string) (int, map[string]any) {
	t.Helper()
	path := "/hub/v1/bridge/capabilities/" + skill + "/manifest"
	if version != "" {
		path += "?version=" + version
	}
	token := r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b")
	return r20Hub(t, http.MethodGet, env.baseB, path, token, nil)
}

func r25FindCardCap(card *bridge.CapabilityCard, skill string) *bridge.CapabilityCardEntry {
	if card == nil {
		return nil
	}
	for i := range card.Capabilities {
		if card.Capabilities[i].SkillID == skill {
			return &card.Capabilities[i]
		}
	}
	return nil
}

func TestR25CapabilityManifestAndCardOnDemand(t *testing.T) {
	env := r23StartEnv(t)
	opsToken := "test-admin-token"

	legacyCard, err := env.a.Bridge.FetchCapabilityCard("hub-b")
	if err != nil {
		t.Fatalf("fetch legacy card: %v", err)
	}
	if legacyCard.Schema != bridge.SchemaCapabilityCard || len(legacyCard.Capabilities) != 0 {
		t.Fatalf("legacy card should be empty scope: %+v", legacyCard)
	}
	aIn := r24CreateAndApproveGrant(t, env.a.ControlAddr(), opsToken, "approver-token-a", "hub-b", map[string]any{
		"direction": "inbound_use", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	bOut := r24CreateAndApproveGrant(t, env.b.ControlAddr(), opsToken, "approver-token-b", "hub-a", map[string]any{
		"direction": "outbound_expose", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	_ = aIn
	r24SwitchGrantsMode(t, env.a.ControlAddr(), "hub-b", opsToken)
	r24SwitchGrantsMode(t, env.b.ControlAddr(), "hub-a", opsToken)

	m1, err := env.a.Bridge.FetchCapabilityManifest("hub-b", "alert-triage", "1.0.0")
	if err != nil {
		t.Fatalf("fetch manifest in grants mode: %v", err)
	}
	if m1.Schema != bridge.SchemaCapabilityManifest || m1.SkillID != "alert-triage" || m1.Version != "1.0.0" || m1.ManifestDigest == "" {
		t.Fatalf("manifest fields unexpected: %+v", m1)
	}
	if m1.Domain != "alerting" || m1.Sensitivity == "" || m1.SideEffect == "" || m1.Limits == nil {
		t.Fatalf("manifest disclosure incomplete: %+v", m1)
	}
	time.Sleep(25 * time.Millisecond)
	m2, err := env.a.Bridge.FetchCapabilityManifest("hub-b", "alert-triage", "1.0.0")
	if err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if m2.IssuedAtMs != m1.IssuedAtMs || m2.ManifestDigest != m1.ManifestDigest {
		t.Fatalf("manifest cache miss: first=%d second=%d", m1.IssuedAtMs, m2.IssuedAtMs)
	}
	code, direct := r25DirectManifest(t, env, "alert-triage", "1.0.0")
	if code != http.StatusOK {
		t.Fatalf("direct manifest pull failed: %d %v", code, direct)
	}
	if int64(direct["issued_at_ms"].(float64)) <= m1.IssuedAtMs {
		t.Fatalf("direct pull should be fresh beyond cache: %v vs %d", direct["issued_at_ms"], m1.IssuedAtMs)
	}
	rawDirect := r25RawJSON(direct)
	if strings.Contains(rawDirect, "bridge1.") || strings.Contains(rawDirect, "bridge.key") {
		t.Fatalf("manifest leaks sensitive material: %s", rawDirect)
	}
	codeDenied, denied := r25DirectManifest(t, env, "custom.not_exposed", "1.0.0")
	codeMissing, missing := r25DirectManifest(t, env, "no.such.skill", "1.0.0")
	if codeDenied != http.StatusNotFound || codeMissing != http.StatusNotFound {
		t.Fatalf("unexposed skills should return 404: %d %d", codeDenied, codeMissing)
	}
	if denied["code"] != missing["code"] || denied["message"] != missing["message"] || denied["reason"] != missing["reason"] {
		t.Fatalf("unexposed and missing must be indistinguishable: %v vs %v", denied, missing)
	}
	if !r19HasAudit(env.b, "bridge_capability_manifest_denied", "skill_id=custom.not_exposed") {
		t.Fatalf("manifest denial audit missing")
	}
	card1, err := env.a.Bridge.FetchCapabilityCard("hub-b")
	if err != nil {
		t.Fatalf("fetch card in grants mode: %v", err)
	}
	entry := r25FindCardCap(card1, "alert-triage")
	if entry == nil || entry.ManifestDigest != m1.ManifestDigest {
		t.Fatalf("card capability should match manifest digest: entry=%+v digest=%s", entry, m1.ManifestDigest)
	}
	if card1.CardVersion <= legacyCard.CardVersion || card1.PreviousDigest == "" {
		t.Fatalf("card version should advance with chain: prev=%d now=%d prev_digest=%s", legacyCard.CardVersion, card1.CardVersion, card1.PreviousDigest)
	}
	if !r19HasAudit(env.b, "bridge_capability_card_issued", "card_digest="+card1.CardDigest) {
		t.Fatalf("card issuance audit missing")
	}
	r24GrantAction(t, env.b.ControlAddr(), opsToken, "hub-a", bOut, "suspend", "manifest test suspend")
	codeSusp, _ := r25DirectManifest(t, env, "alert-triage", "1.0.0")
	if codeSusp != http.StatusNotFound {
		t.Fatalf("suspended egress grant must deny manifest: %d", codeSusp)
	}
	card2, err := env.a.Bridge.FetchCapabilityCard("hub-b")
	if err != nil {
		t.Fatalf("fetch card after suspend: %v", err)
	}
	if card2.CardVersion != card1.CardVersion+1 || card2.PreviousDigest != card1.CardDigest {
		t.Fatalf("card after suspend should chain from previous: v=%d prev=%s want=%s", card2.CardVersion, card2.PreviousDigest, card1.CardDigest)
	}
	if r25FindCardCap(card2, "alert-triage") != nil {
		t.Fatalf("suspended capability must leave card: %+v", card2.Capabilities)
	}
}

func r25RawJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

func TestR25CapabilityEndpointsDisabledWhenFederationOff(t *testing.T) {
	env := r20StartEnv(t)
	tok := r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b")
	code, _ := r25DirectManifest(t, env, "alert-triage", "1.0.0")
	if code != http.StatusNotFound {
		t.Fatalf("manifest endpoint must be 404 when federation disabled: %d", code)
	}
	codeCard, _ := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/bridge/capability-card", tok, nil)
	if codeCard != http.StatusNotFound {
		t.Fatalf("card endpoint must be 404 when federation disabled: %d", codeCard)
	}
}
