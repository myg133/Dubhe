package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/hub"
	"agentos/shared/federation"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func sampleV2Envelope(t *testing.T) (*sign.KeyPair, *peerRuntime, *DelegationRequest) {
	t.Helper()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	pr := newPeerRuntime(config.BridgePeerConfig{PeerID: "hub-a", CoreID: "hub-a", MaxSensitivity: "S1"}, kp.Public, nil)
	req := &DelegationRequest{
		DelegationID: "dlg-sample-0001", OriginCoreID: "hub-a", OriginBridgeID: "hub-a",
		TargetSkill: "sample-skill", TargetVersion: "1.0.0", Intent: "sample intent",
		RequesterSubject: "alice", RequesterDept: "it-ops", MaxSensitivity: "S1",
		TraceID: "trace-sample", Schema: federation.SchemaDelegationV2,
		CorrelationID:    federation.DeriveCorrelationID("hub-a", "task-1", "run-1", "step-1", "idem-1"),
		FederatedSubject: "bridge-peer/hub-a",
		OriginTaskRef:    &federation.OriginTaskRef{CoreID: "hub-a", TaskID: "task-1", RunID: "run-1", StepID: "step-1", IdempotencyKey: "idem-1"},
		CapabilityRef:    &federation.CapabilityRef{Domain: "sample-domain", SkillID: "sample-skill", Version: "1.0.0"},
		Budget:           &federation.Budget{Owner: "target_core", MaxSteps: 3},
		Hop:              &federation.HopChain{HopIndex: 1, MaxHops: 1, Path: []federation.HopEntry{{CoreID: "hub-a", BridgeID: "hub-a"}}},
	}
	return kp, pr, req
}

func TestFederationV2EnvelopeSignVerifyAndTamper(t *testing.T) {
	kp, pr, req := sampleV2Envelope(t)
	claims := &TokenClaims{Issuer: "hub-a", Subject: "hub-a"}
	beforeDigest, err := envelopeDigest(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := signDelegationEnvelope(kp, "hub-a", req); err != nil {
		t.Fatal(err)
	}
	afterDigest, err := envelopeDigest(req)
	if err != nil {
		t.Fatal(err)
	}
	if beforeDigest != afterDigest {
		t.Fatalf("envelope digest must exclude origin_signature: %s != %s", beforeDigest, afterDigest)
	}
	if req.OriginSignature == nil || req.OriginSignature.Alg != "ed25519" || req.OriginSignature.KeyID != "hub-a" {
		t.Fatalf("signature metadata unexpected: %+v", req.OriginSignature)
	}
	if ok, why := verifyDelegationEnvelope(pr, claims, req); !ok {
		t.Fatalf("valid envelope rejected: %s", why)
	}
	if ok, why := verifyDelegationEnvelope(pr, &TokenClaims{Issuer: "hub-x", Subject: "hub-x"}, req); ok || why != "signature_key_mismatch" {
		t.Fatalf("key mismatch must fail: ok=%v why=%s", ok, why)
	}
	tampered := *req
	tampered.Intent = req.Intent + " tampered"
	if ok, why := verifyDelegationEnvelope(pr, claims, &tampered); ok || why != "signature_invalid" {
		t.Fatalf("tampered intent must fail: ok=%v why=%s", ok, why)
	}
	tampered = *req
	tampered.MaxSensitivity = "S2"
	if ok, why := verifyDelegationEnvelope(pr, claims, &tampered); ok || why != "signature_invalid" {
		t.Fatalf("tampered max_sensitivity must fail: ok=%v why=%s", ok, why)
	}
	missing := *req
	missing.OriginSignature = nil
	if ok, why := verifyDelegationEnvelope(pr, claims, &missing); ok || why != "signature_missing" {
		t.Fatalf("missing signature must fail: ok=%v why=%s", ok, why)
	}
	badAlg := *req
	badAlg.OriginSignature = &federation.EnvelopeSignature{Alg: "rsa", KeyID: "hub-a", Value: req.OriginSignature.Value}
	if ok, why := verifyDelegationEnvelope(pr, claims, &badAlg); ok || why != "signature_alg_invalid" {
		t.Fatalf("bad alg must fail: ok=%v why=%s", ok, why)
	}
	badKey := *req
	badKey.OriginSignature = &federation.EnvelopeSignature{Alg: "ed25519", KeyID: "", Value: req.OriginSignature.Value}
	if ok, why := verifyDelegationEnvelope(pr, claims, &badKey); ok || why != "signature_key_missing" {
		t.Fatalf("missing key id must fail: ok=%v why=%s", ok, why)
	}
	malformed := *req
	malformed.OriginSignature = &federation.EnvelopeSignature{Alg: "ed25519", KeyID: "hub-a", Value: base64.StdEncoding.EncodeToString([]byte("short"))}
	if ok, why := verifyDelegationEnvelope(pr, claims, &malformed); ok || why != "signature_malformed" {
		t.Fatalf("malformed signature must fail: ok=%v why=%s", ok, why)
	}
	otherKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	otherPeer := newPeerRuntime(config.BridgePeerConfig{PeerID: "hub-a", CoreID: "hub-a", MaxSensitivity: "S1"}, otherKP.Public, nil)
	if ok, why := verifyDelegationEnvelope(otherPeer, claims, req); ok || why != "signature_invalid" {
		t.Fatalf("wrong peer key must fail: ok=%v why=%s", ok, why)
	}
	if err := signDelegationEnvelope(kp, "hub-a", &tampered); err != nil {
		t.Fatal(err)
	}
	if ok, why := verifyDelegationEnvelope(pr, claims, &tampered); !ok {
		t.Fatalf("re-signed envelope rejected: %s", why)
	}
}

func TestFederationV2IdentityCapabilityBudgetValidation(t *testing.T) {
	_, _, req := sampleV2Envelope(t)
	claims := &TokenClaims{Issuer: "hub-a", Subject: "hub-a"}
	if rej := validateV2Identity(claims, req); rej != nil {
		t.Fatalf("valid identity rejected: %+v", rej)
	}
	if rej := validateV2CapabilityRef(req); rej != nil {
		t.Fatalf("valid capability ref rejected: %+v", rej)
	}
	if rej := validateV2Budget(req); rej != nil {
		t.Fatalf("valid budget rejected: %+v", rej)
	}
	identityCases := []struct {
		name string
		mut  func(*DelegationRequest)
		why  string
	}{
		{"origin_core_mismatch", func(r *DelegationRequest) { r.OriginCoreID = "hub-x" }, "origin_identity_mismatch"},
		{"origin_bridge_mismatch", func(r *DelegationRequest) { r.OriginBridgeID = "hub-x" }, "origin_identity_mismatch"},
		{"bad_correlation", func(r *DelegationRequest) { r.CorrelationID = "fcor-short" }, "invalid_correlation_id"},
		{"bad_federated_subject", func(r *DelegationRequest) { r.FederatedSubject = "bridge-peer/hub-x" }, "invalid_federated_subject"},
		{"missing_origin_ref", func(r *DelegationRequest) { r.OriginTaskRef = nil }, "invalid_origin_task_ref"},
		{"origin_ref_core", func(r *DelegationRequest) { r.OriginTaskRef.CoreID = "hub-x" }, "invalid_origin_task_ref"},
		{"origin_ref_control", func(r *DelegationRequest) { r.OriginTaskRef.TaskID = "bad\x01task" }, "invalid_origin_task_ref"},
		{"origin_ref_long", func(r *DelegationRequest) { r.OriginTaskRef.RunID = strings.Repeat("a", 257) }, "invalid_origin_task_ref"},
	}
	for _, tc := range identityCases {
		cp := *req
		cp.OriginTaskRef = &federation.OriginTaskRef{}
		*cp.OriginTaskRef = *req.OriginTaskRef
		cp.CapabilityRef = &federation.CapabilityRef{}
		*cp.CapabilityRef = *req.CapabilityRef
		tc.mut(&cp)
		if rej := validateV2Identity(claims, &cp); rej == nil || rej.Reason != tc.why {
			t.Fatalf("%s: got %+v want %s", tc.name, rej, tc.why)
		}
	}
	capCases := []struct {
		name string
		mut  func(*DelegationRequest)
		why  string
	}{
		{"missing", func(r *DelegationRequest) { r.CapabilityRef = nil }, "capability_ref_missing"},
		{"wildcard_domain", func(r *DelegationRequest) { r.CapabilityRef.Domain = "sample*" }, "invalid_capability_ref"},
		{"skill_mismatch", func(r *DelegationRequest) { r.CapabilityRef.SkillID = "other-skill" }, "invalid_capability_ref"},
		{"version_mismatch", func(r *DelegationRequest) { r.CapabilityRef.Version = "2.0.0" }, "invalid_capability_ref"},
		{"bad_semver", func(r *DelegationRequest) { r.CapabilityRef.Version = "1.0"; r.TargetVersion = "1.0" }, "invalid_capability_ref"},
		{"bad_manifest_digest", func(r *DelegationRequest) { r.CapabilityRef.ManifestDigest = "md5:abc" }, "invalid_capability_ref"},
		{"bad_card_digest", func(r *DelegationRequest) { r.CapabilityRef.CardDigest = "sha256:xyz" }, "invalid_capability_ref"},
	}
	for _, tc := range capCases {
		cp := *req
		cp.CapabilityRef = &federation.CapabilityRef{}
		*cp.CapabilityRef = *req.CapabilityRef
		tc.mut(&cp)
		if rej := validateV2CapabilityRef(&cp); rej == nil || rej.Reason != tc.why {
			t.Fatalf("%s: got %+v want %s", tc.name, rej, tc.why)
		}
	}
	withDigests := *req
	withDigests.CapabilityRef = &federation.CapabilityRef{
		Domain: "sample-domain", SkillID: "sample-skill", Version: "1.0.0",
		ManifestDigest: "sha256:" + strings.Repeat("ab", 32), CardDigest: "sha256:" + strings.Repeat("cd", 32), CardVersion: 2,
	}
	if rej := validateV2CapabilityRef(&withDigests); rej != nil {
		t.Fatalf("valid digests rejected: %+v", rej)
	}
	budgetCases := []struct {
		name string
		val  *federation.Budget
		why  string
	}{
		{"bad_owner", &federation.Budget{Owner: "nobody"}, "invalid_budget"},
		{"negative_steps", &federation.Budget{Owner: "target_core", MaxSteps: -1}, "invalid_budget"},
		{"too_many_steps", &federation.Budget{Owner: "origin_core", MaxSteps: 101}, "invalid_budget"},
	}
	for _, tc := range budgetCases {
		cp := *req
		cp.Budget = tc.val
		if rej := validateV2Budget(&cp); rej == nil || rej.Reason != tc.why {
			t.Fatalf("%s: got %+v want %s", tc.name, rej, tc.why)
		}
	}
	cp := *req
	cp.Budget = nil
	if rej := validateV2Budget(&cp); rej != nil {
		t.Fatalf("nil budget should be allowed: %+v", rej)
	}
}

func TestFederationV2HopValidation(t *testing.T) {
	hopReq := func(hop *federation.HopChain) *DelegationRequest {
		return &DelegationRequest{Hop: hop}
	}
	pathEntry := func(core string) federation.HopEntry {
		return federation.HopEntry{CoreID: core, BridgeID: core}
	}
	if _, rej := validateV2Hop(hopReq(nil), 3, true, "hub-a"); rej == nil || rej.Reason != "invalid_hop" {
		t.Fatalf("nil hop must fail invalid_hop: %+v", rej)
	}
	root, rej := validateV2Hop(hopReq(&federation.HopChain{Path: []federation.HopEntry{pathEntry("hub-a")}}), 3, false, "hub-a")
	if rej != nil || root != "hub-a" {
		t.Fatalf("default hop normalization failed: root=%s rej=%+v", root, rej)
	}
	cases := []struct {
		name     string
		hop      *federation.HopChain
		hard     int
		allowSub bool
		origin   string
		wantRoot string
		wantCode string
		wantReas string
	}{
		{"index_over_max", &federation.HopChain{HopIndex: 2, MaxHops: 1, Path: []federation.HopEntry{pathEntry("hub-a"), pathEntry("hub-b")}}, 3, false, "hub-b", "", ErrHopLimit, "hop_limit_exceeded"},
		{"over_hard_cap", &federation.HopChain{HopIndex: 1, MaxHops: 4, Path: []federation.HopEntry{pathEntry("hub-a")}}, 3, true, "hub-a", "", ErrHopLimit, "hop_limit_exceeded"},
		{"empty_path", &federation.HopChain{HopIndex: 1, MaxHops: 1}, 3, false, "hub-a", "", ErrBadRequest, "path_invalid"},
		{"path_len_mismatch", &federation.HopChain{HopIndex: 2, MaxHops: 2, Path: []federation.HopEntry{pathEntry("hub-a")}}, 3, false, "hub-a", "", ErrBadRequest, "path_invalid"},
		{"duplicate_core", &federation.HopChain{HopIndex: 2, MaxHops: 2, Path: []federation.HopEntry{pathEntry("hub-a"), pathEntry("hub-a")}}, 3, false, "hub-a", "", ErrBadRequest, "path_invalid"},
		{"last_not_origin", &federation.HopChain{HopIndex: 2, MaxHops: 2, Path: []federation.HopEntry{pathEntry("hub-a"), pathEntry("hub-b")}}, 3, false, "hub-c", "", ErrBadRequest, "path_invalid"},
		{"bad_core_token", &federation.HopChain{HopIndex: 1, MaxHops: 1, Path: []federation.HopEntry{pathEntry("bad core")}}, 3, false, "bad core", "", ErrBadRequest, "path_invalid"},
		{"subdelegation_config_off", &federation.HopChain{HopIndex: 1, MaxHops: 2, AllowSubdelegation: true, Path: []federation.HopEntry{pathEntry("hub-a")}}, 3, false, "hub-a", "", ErrHopLimit, "subdelegation_not_allowed"},
		{"subdelegation_last_hop", &federation.HopChain{HopIndex: 2, MaxHops: 2, AllowSubdelegation: true, Path: []federation.HopEntry{pathEntry("hub-a"), pathEntry("hub-b")}}, 3, true, "hub-b", "", ErrHopLimit, "subdelegation_not_allowed"},
		{"subdelegation_ok", &federation.HopChain{HopIndex: 1, MaxHops: 2, AllowSubdelegation: true, Path: []federation.HopEntry{pathEntry("hub-a")}}, 3, true, "hub-a", "hub-a", "", ""},
		{"second_hop_ok", &federation.HopChain{HopIndex: 2, MaxHops: 2, Path: []federation.HopEntry{pathEntry("hub-a"), pathEntry("hub-b")}}, 3, false, "hub-b", "hub-a", "", ""},
	}
	for _, tc := range cases {
		root, rej := validateV2Hop(hopReq(tc.hop), tc.hard, tc.allowSub, tc.origin)
		if tc.wantReas == "" {
			if rej != nil || root != tc.wantRoot {
				t.Fatalf("%s: root=%s rej=%+v", tc.name, root, rej)
			}
			continue
		}
		if rej == nil || rej.Code != tc.wantCode || rej.Reason != tc.wantReas {
			t.Fatalf("%s: got %+v want code=%s reason=%s", tc.name, rej, tc.wantCode, tc.wantReas)
		}
	}
	if _, rej := validateV2Hop(&DelegationRequest{Hop: &federation.HopChain{HopIndex: 1, MaxHops: 2, Path: []federation.HopEntry{pathEntry("hub-a")}}}, 3, false, "hub-a"); rej != nil {
		t.Fatalf("hop without allow_subdelegation should pass: %+v", rej)
	}
	if _, rej := validateV2Hop(&DelegationRequest{Hop: &federation.HopChain{HopIndex: 1, MaxHops: 2, Path: []federation.HopEntry{pathEntry("hub-a")}}}, 1, false, "hub-a"); rej == nil || rej.Status != http.StatusForbidden {
		t.Fatalf("hard cap 1 must reject max_hops 2: %+v", rej)
	}
}

func TestFederationV2InboundDeclarationValidation(t *testing.T) {
	base := hub.CapabilityGrant{
		GrantID: "decl-1", PeerID: "hub-a", Direction: GrantDirectionInbound, Domain: "sample-domain",
		SkillID: "sample-skill", VersionConstraint: ">=1.0.0 <2.0.0", MaxSensitivity: "S1", State: GrantStateActive,
	}
	decl, rej := validateInboundDeclaration([]hub.CapabilityGrant{base})
	if rej != nil || len(decl) != 1 || decl[0].State != GrantStateActive || decl[0].Direction != GrantDirectionInbound {
		t.Fatalf("valid declaration rejected: decl=%+v rej=%+v", decl, rej)
	}
	susp := base
	susp.State = GrantStateSuspended
	decl, rej = validateInboundDeclaration([]hub.CapabilityGrant{susp})
	if rej != nil || decl[0].State != GrantStateSuspended {
		t.Fatalf("suspended declaration should be parsed: decl=%+v rej=%+v", decl, rej)
	}
	mutations := []struct {
		name string
		mut  func(*hub.CapabilityGrant)
	}{
		{"wrong_direction", func(g *hub.CapabilityGrant) { g.Direction = GrantDirectionOutbound }},
		{"bad_domain", func(g *hub.CapabilityGrant) { g.Domain = "*" }},
		{"bad_skill", func(g *hub.CapabilityGrant) { g.SkillID = "bad skill" }},
		{"bad_constraint", func(g *hub.CapabilityGrant) { g.VersionConstraint = "latest" }},
		{"bad_state", func(g *hub.CapabilityGrant) { g.State = GrantStatePendingApproval }},
		{"bad_sensitivity", func(g *hub.CapabilityGrant) { g.MaxSensitivity = "S9" }},
	}
	for _, tc := range mutations {
		g := base
		tc.mut(&g)
		if _, rej := validateInboundDeclaration([]hub.CapabilityGrant{g}); rej == nil || rej.Reason != "invalid_inbound_declaration" {
			t.Fatalf("%s: got %+v", tc.name, rej)
		}
	}
	many := make([]hub.CapabilityGrant, 101)
	for i := range many {
		many[i] = base
	}
	if _, rej := validateInboundDeclaration(many); rej == nil || rej.Reason != "invalid_inbound_declaration" {
		t.Fatalf("too many declarations must reject: %+v", rej)
	}
	if decl, rej := validateInboundDeclaration(nil); rej != nil || len(decl) != 0 {
		t.Fatalf("empty declaration should be allowed: decl=%+v rej=%+v", decl, rej)
	}
}

func TestFederationV2ReasonMappingAndAuditFields(t *testing.T) {
	reasonCases := map[string]string{
		"approval_rejected":           "approval_rejected",
		"approval rejected by policy": "approval_rejected",
		"estop_active: global":        "estop_active",
		"takeover paused":             "takeover_active",
		"capability_revoked: x":       "capability_revoked",
		"budget_exceeded: steps":      "budget_exceeded",
		"peer quarantined":            "target_unavailable",
		"internal provider exploded":  "execution_failed",
		"":                            "execution_failed",
	}
	for in, want := range reasonCases {
		if got := sanitizeV2FailureReason(in); got != want {
			t.Fatalf("sanitizeV2FailureReason(%q)=%q want %q", in, got, want)
		}
	}
	v1Rec := delegInRecord{Schema: ""}
	if got := delegationStatusReason(v1Rec, "failed", true, "failed", "raw_internal_reason"); got != "raw_internal_reason" {
		t.Fatalf("legacy reason must pass through: %q", got)
	}
	v2Rec := delegInRecord{Schema: federation.SchemaDelegationV2}
	if got := delegationStatusReason(v2Rec, "running", false, "pending", "internal_detail"); got != "internal_detail" {
		t.Fatalf("non-terminal v2 reason should pass through: %q", got)
	}
	if got := delegationStatusReason(v2Rec, "failed", true, "failed", "approval denied by approver-b: secret"); got != "approval_rejected" {
		t.Fatalf("v2 terminal failure must be sanitized: %q", got)
	}
	if got := delegationStatusReason(v2Rec, "succeeded", true, "succeeded", "ok"); got != "ok" {
		t.Fatalf("v2 success reason should pass through: %q", got)
	}
	if got := mapV2DecisionReason("local_capability_suspended"); got != "capability_suspended" {
		t.Fatalf("mapV2DecisionReason local=%q", got)
	}
	if got := mapV2DecisionReason("peer_capability_revoked"); got != "capability_revoked" {
		t.Fatalf("mapV2DecisionReason peer=%q", got)
	}
	if got := mapV2DecisionReason(""); got != "capability_denied" {
		t.Fatalf("mapV2DecisionReason empty=%q", got)
	}
	oneHop := buildFederationActChain("alice", &federation.HopChain{Path: []federation.HopEntry{{CoreID: "hub-a"}}}, "hub-a")
	if strings.Join(oneHop, ",") != "alice,bridge-peer/hub-a,bridge:hub-a,agentos-core" {
		t.Fatalf("single hop act_chain unexpected: %v", oneHop)
	}
	twoHop := buildFederationActChain("alice", &federation.HopChain{Path: []federation.HopEntry{{CoreID: "hub-a"}, {CoreID: "hub-b"}}}, "hub-b")
	if strings.Join(twoHop, ",") != "alice,bridge-peer/hub-a,bridge-peer/hub-b,bridge:hub-b,agentos-core" {
		t.Fatalf("two hop act_chain unexpected: %v", twoHop)
	}
	if got := strings.Join(buildFederationActChain("alice", nil, "hub-a"), ","); got != "alice,bridge:hub-a,agentos-core" {
		t.Fatalf("nil hop act_chain unexpected: %v", got)
	}
	local := &hub.CapabilityGrant{MaxSensitivity: "S2"}
	peer := &hub.CapabilityGrant{MaxSensitivity: "S0"}
	if got := effectiveDelegationSensitivity("S1", local, peer, "S1", "S1"); got != "S0" {
		t.Fatalf("sensitivity should take min across sources: %q", got)
	}
	if got := effectiveDelegationSensitivity("bogus", local, nil, "S2", "S1"); got != "S1" {
		t.Fatalf("invalid request sensitivity should default then take min: %q", got)
	}
	if got := effectiveDelegationSensitivity("S1", nil, nil, "S2", ""); got != "S1" {
		t.Fatalf("request sensitivity below caps should be used: %q", got)
	}
	raw, err := json.Marshal(v1Rec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "correlation_id") {
		t.Fatalf("legacy deleg_in record must omit correlation_id: %s", raw)
	}
	b := &Bridge{cfg: &config.Config{CoreID: "hub-a"}, bc: config.BridgeConfig{BridgeID: "hub-a"}, peers: map[string]*peerRuntime{}}
	legacyResult := b.delegatedResultJSON(&delegOutRecord{DelegationID: "dlg-legacy", PeerID: "hub-b"}, "succeeded", "remote_succeeded")
	for _, key := range []string{"correlation_id", "hop_index", "root_core_id", "capability_ref", "remote_principal"} {
		if strings.Contains(legacyResult, `"`+key+`"`) {
			t.Fatalf("legacy result json must omit %s: %s", key, legacyResult)
		}
	}
	v2Result := b.delegatedResultJSON(&delegOutRecord{DelegationID: "dlg-v2", PeerID: "hub-b", Schema: federation.SchemaDelegationV2, CorrelationID: "fcor-" + strings.Repeat("a", 24), RootCoreID: "hub-a", HopIndex: 1}, "succeeded", "remote_succeeded")
	for _, key := range []string{"correlation_id", "hop_index", "root_core_id", "capability_ref", "remote_principal"} {
		if !strings.Contains(v2Result, `"`+key+`"`) {
			t.Fatalf("v2 result json missing %s: %s", key, v2Result)
		}
	}
}

func TestFederationV2HopBuilderLimitsAndLoops(t *testing.T) {
	newBuilder := func(coreID, bridgeID string, hard int, allowSub bool) *Bridge {
		return &Bridge{
			cfg:   &config.Config{CoreID: coreID},
			bc:    config.BridgeConfig{BridgeID: bridgeID, Federation: config.BridgeFederationConfig{Enabled: true, DefaultMaxHops: hard, AllowSubdelegation: allowSub}},
			nowFn: time.Now,
			peers: map[string]*peerRuntime{},
		}
	}
	withPeer := func(b *Bridge, peerID, coreID string) {
		kp, err := sign.GenerateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		b.peers[peerID] = newPeerRuntime(config.BridgePeerConfig{PeerID: peerID, CoreID: coreID, MaxSensitivity: "S1"}, kp.Public, nil)
	}
	b := newBuilder("hub-a", "hub-a", 3, true)
	withPeer(b, "hub-b", "hub-b")
	allowGrant := hub.CapabilityGrant{AllowSubdelegation: true, MaxHops: 3, MaxSensitivity: "S1"}
	hop, why := b.buildV2Hop(nil, map[string]any{}, allowGrant, "hub-b")
	if why != "" || hop.HopIndex != 1 || hop.MaxHops != 1 || hop.AllowSubdelegation || len(hop.Path) != 1 || hop.Path[0].CoreID != "hub-a" {
		t.Fatalf("default root hop unexpected: hop=%+v why=%s", hop, why)
	}
	if _, why := b.buildV2Hop(nil, map[string]any{"max_hops": float64(2), "allow_subdelegation": true}, allowGrant, "hub-b"); why != "" {
		t.Fatalf("explicit root subdelegation should pass with grant and config: %s", why)
	}
	if _, why := b.buildV2Hop(nil, map[string]any{"max_hops": float64(2), "allow_subdelegation": false}, allowGrant, "hub-b"); why != "hop_limit_exceeded" {
		t.Fatalf("max_hops without allow_subdelegation must fail: %s", why)
	}
	if _, why := b.buildV2Hop(nil, map[string]any{"max_hops": float64(4), "allow_subdelegation": true}, allowGrant, "hub-b"); why != "hop_limit_exceeded" {
		t.Fatalf("max_hops above hard cap must fail: %s", why)
	}
	if _, why := b.buildV2Hop(nil, map[string]any{"max_hops": float64(2), "allow_subdelegation": true}, hub.CapabilityGrant{MaxHops: 1}, "hub-b"); why != "hop_limit_exceeded" {
		t.Fatalf("grant without subdelegation must fail: %s", why)
	}
	if _, why := b.buildV2Hop(nil, map[string]any{"max_hops": float64(2), "allow_subdelegation": true}, hub.CapabilityGrant{AllowSubdelegation: true, MaxHops: 1}, "hub-b"); why != "hop_limit_exceeded" {
		t.Fatalf("grant max_hops below request must fail: %s", why)
	}
	off := newBuilder("hub-a", "hub-a", 3, false)
	withPeer(off, "hub-b", "hub-b")
	if _, why := off.buildV2Hop(nil, map[string]any{"max_hops": float64(2), "allow_subdelegation": true}, allowGrant, "hub-b"); why != "hop_limit_exceeded" {
		t.Fatalf("config subdelegation off must fail: %s", why)
	}
	hop, why = b.buildV2Hop(nil, map[string]any{"max_hops": float64(1), "allow_subdelegation": true}, allowGrant, "hub-b")
	if why != "" || hop.AllowSubdelegation {
		t.Fatalf("allow_subdelegation with max_hops 1 must normalize to false: hop=%+v why=%s", hop, why)
	}
	parent := &federation.TaskContext{
		CorrelationID: "fcor-" + strings.Repeat("a", 24), RootCoreID: "hub-a", HopIndex: 1, MaxHops: 2,
		AllowSubdelegation: true, Inbound: true,
		Path: []federation.HopEntry{{CoreID: "hub-a", BridgeID: "hub-a"}},
	}
	child := newBuilder("hub-b", "hub-b", 3, true)
	withPeer(child, "hub-c", "hub-c")
	hop, why = child.buildV2Hop(parent, map[string]any{}, allowGrant, "hub-c")
	if why != "" || hop.HopIndex != 2 || hop.MaxHops != 2 || hop.AllowSubdelegation || len(hop.Path) != 2 || hop.Path[0].CoreID != "hub-a" || hop.Path[1].CoreID != "hub-b" {
		t.Fatalf("subdelegation hop unexpected: hop=%+v why=%s", hop, why)
	}
	parent.MaxHops = 3
	hop, why = child.buildV2Hop(parent, map[string]any{}, allowGrant, "hub-c")
	if why != "" || hop.HopIndex != 2 || hop.AllowSubdelegation != true {
		t.Fatalf("subdelegation with remaining hops unexpected: hop=%+v why=%s", hop, why)
	}
	parent.AllowSubdelegation = false
	if _, why = child.buildV2Hop(parent, map[string]any{}, allowGrant, "hub-c"); why != "hop_limit_exceeded" {
		t.Fatalf("parent without allow_subdelegation must fail: %s", why)
	}
	parent.AllowSubdelegation = true
	parent.HopIndex = 2
	parent.MaxHops = 2
	if _, why = child.buildV2Hop(parent, map[string]any{}, allowGrant, "hub-c"); why != "hop_limit_exceeded" {
		t.Fatalf("parent at max hop must fail: %s", why)
	}
	parent.HopIndex = 1
	parent.MaxHops = 3
	if _, why = off.buildV2Hop(parent, map[string]any{}, allowGrant, "hub-c"); why != "subdelegation_not_allowed" {
		t.Fatalf("subdelegation config off must fail: %s", why)
	}
	loop := &federation.TaskContext{
		CorrelationID: parent.CorrelationID, HopIndex: 1, MaxHops: 3, AllowSubdelegation: true, Inbound: true,
		Path: []federation.HopEntry{{CoreID: "hub-a"}, {CoreID: "hub-c"}},
	}
	if _, why = child.buildV2Hop(loop, map[string]any{}, allowGrant, "hub-c"); why != "path_loop" {
		t.Fatalf("target core in path must be rejected as loop: %s", why)
	}
	selfLoop := &federation.TaskContext{
		CorrelationID: parent.CorrelationID, HopIndex: 1, MaxHops: 3, AllowSubdelegation: true, Inbound: true,
		Path: []federation.HopEntry{{CoreID: "hub-b"}},
	}
	if _, why = child.buildV2Hop(selfLoop, map[string]any{}, allowGrant, "hub-c"); why != "path_loop" {
		t.Fatalf("own core in path must be rejected as loop: %s", why)
	}
	hardLimit := newBuilder("hub-b", "hub-b", 2, true)
	withPeer(hardLimit, "hub-c", "hub-c")
	overHard := &federation.TaskContext{
		CorrelationID: parent.CorrelationID, HopIndex: 2, MaxHops: 3, AllowSubdelegation: true, Inbound: true,
		Path: []federation.HopEntry{{CoreID: "hub-a"}, {CoreID: "hub-d"}},
	}
	if _, why = hardLimit.buildV2Hop(overHard, map[string]any{}, allowGrant, "hub-c"); why != "hop_limit_exceeded" {
		t.Fatalf("next hop above hard cap must fail: %s", why)
	}
	lone := newBuilder("hub-a", "hub-a", 3, true)
	if _, why = lone.buildV2Hop(nil, map[string]any{"max_hops": float64(2), "allow_subdelegation": true}, allowGrant, "hub-missing"); why != "" {
		t.Fatalf("root hop without resolved peer core should still build: %s", why)
	}
}

func TestFederationV2UnknownTimeoutDoesNotRetryOrFallback(t *testing.T) {
	peerKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	nowMs := time.Now().UnixMilli()
	b := &Bridge{
		cfg: &config.Config{CoreID: "hub-a"},
		bc: config.BridgeConfig{
			BridgeID: "hub-a", TouchpointID: "bridge",
			DelegationTimeoutMs: 1, RequestTimeoutMs: 50,
		},
		nowFn:  time.Now,
		ctx:    context.Background(),
		peers:  map[string]*peerRuntime{"hub-b": newPeerRuntime(config.BridgePeerConfig{PeerID: "hub-b", CoreID: "hub-b", MaxSensitivity: "S1"}, peerKP.Public, nil)},
		replay: map[string]int64{},
	}
	corr := federation.DeriveCorrelationID("hub-a", "task-u", "run-u", "step-u", "idem-u")
	outRec := &delegOutRecord{
		DelegationID: "dlg-unknown-1", PeerID: "hub-b", TargetSkill: "sample-skill",
		Schema: federation.SchemaDelegationV2, CorrelationID: corr, RootCoreID: "hub-a", HopIndex: 1,
		CapabilityRef: &federation.CapabilityRef{Domain: "sample-domain", SkillID: "sample-skill", Version: "1.0.0"},
		RemoteTaskID:  "task-remote-1", IdempotencyKey: "idem-u", State: DelegStateAccepted, CreatedAtMs: nowMs - 1000,
	}
	cmd := &pb.Command{
		CommandId: "cmd-u", TaskId: "task-u", RunId: "run-u", StepId: "step-u",
		IdempotencyKey: "idem-u", ToolName: ToolDelegate, TraceId: "trace-u",
	}
	pr := b.peerByID("hub-b")
	receipt := b.runDelegateLoop(cmd, "sha256:"+strings.Repeat("ab", 32), pr, outRec, &DelegationRequest{})
	if receipt == nil || receipt.Outcome != "unknown" || receipt.Reason != "delegation_timeout" || receipt.Decision != "allowed" {
		t.Fatalf("timeout must converge to unknown receipt: %+v", receipt)
	}
	if outRec.State != DelegStateAccepted || outRec.RemoteTaskID != "task-remote-1" || outRec.RemoteReason != "" || outRec.RemoteOutcome != "" {
		t.Fatalf("timeout must not fake terminal state or retry: %+v", outRec)
	}
	result := r24DecodeJSONForBridge(t, receipt.ResultJson)
	if result["outcome"] != "unknown" || result["reason"] != "delegation_timeout" || result["correlation_id"] != corr || result["hop_index"] != float64(1) || result["root_core_id"] != "hub-a" {
		t.Fatalf("unknown result_json unexpected: %s", receipt.ResultJson)
	}
	if cr, _ := result["capability_ref"].(map[string]any); cr == nil || cr["skill_id"] != "sample-skill" {
		t.Fatalf("unknown result_json capability_ref unexpected: %s", receipt.ResultJson)
	}
}

func r24DecodeJSONForBridge(t *testing.T, raw string) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode result json: %v", err)
	}
	return out
}
