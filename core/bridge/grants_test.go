package bridge

import (
	"strings"
	"testing"

	"agentos/core/config"
	"agentos/core/hub"
)

func TestGrantValidationNoWildcardAndDefaults(t *testing.T) {
	bc := config.BridgeConfig{
		MaxSensitivity: "S1", DelegateMaxSensitivity: "S1",
		DelegateDept: "it-ops", DelegateScope: []string{"sample.read", "sample.write"},
		DelegateAllowedSkills: []string{"sample-skill"},
	}
	peer := config.BridgePeerConfig{PeerID: "hub-a", CoreID: "hub-a", AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1"}
	now := int64(1798600000000)
	base := func() hub.CapabilityGrantInput {
		return hub.CapabilityGrantInput{
			Direction: GrantDirectionOutbound, Domain: "sample-domain", SkillID: "sample-skill",
			VersionConstraint: ">=1.0.0 <2.0.0", MaxSensitivity: "S1",
		}
	}
	cases := []struct {
		name string
		mut  func(*hub.CapabilityGrantInput)
	}{
		{"empty_direction", func(x *hub.CapabilityGrantInput) { x.Direction = "" }},
		{"bad_direction", func(x *hub.CapabilityGrantInput) { x.Direction = "both" }},
		{"wildcard_domain", func(x *hub.CapabilityGrantInput) { x.Domain = "*" }},
		{"wildcard_skill", func(x *hub.CapabilityGrantInput) { x.SkillID = "*" }},
		{"wildcard_version", func(x *hub.CapabilityGrantInput) { x.VersionConstraint = "*" }},
		{"wildcard_range", func(x *hub.CapabilityGrantInput) { x.VersionConstraint = ">=1.0.0 *" }},
		{"caret_constraint", func(x *hub.CapabilityGrantInput) { x.VersionConstraint = "^1.0.0" }},
		{"short_version", func(x *hub.CapabilityGrantInput) { x.VersionConstraint = "1.0" }},
		{"sensitivity_above_cap", func(x *hub.CapabilityGrantInput) { x.MaxSensitivity = "S2" }},
		{"sensitivity_invalid", func(x *hub.CapabilityGrantInput) { x.MaxSensitivity = "S9" }},
		{"expired_window", func(x *hub.CapabilityGrantInput) { x.ExpiresAtMs = 100 }},
		{"bad_digest", func(x *hub.CapabilityGrantInput) { x.ManifestDigest = "md5:abc" }},
	}
	for _, tc := range cases {
		in := base()
		tc.mut(&in)
		if _, err := buildGrantFromInput(bc, peer, in, "ops:alice", now, "sample-domain", "1.0.0", true); err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
	}
	if _, err := buildGrantFromInput(bc, peer, base(), "ops:alice", now, "ticketing", "1.0.0", true); err == nil {
		t.Fatal("domain mismatch with skill metadata should fail")
	}
	noDelegate := bc
	noDelegate.DelegateDept = ""
	if _, err := buildGrantFromInput(noDelegate, peer, base(), "ops:alice", now, "sample-domain", "1.0.0", true); err == nil {
		t.Fatal("outbound grant without delegate_dept should fail")
	}

	g, err := buildGrantFromInput(bc, peer, base(), "ops:alice", now, "sample-domain", "1.0.0", true)
	if err != nil {
		t.Fatalf("valid outbound grant: %v", err)
	}
	if g.State != GrantStatePendingApproval || g.Revision != 1 || g.LocalDept != "it-ops" {
		t.Fatalf("outbound defaults unexpected: %+v", g)
	}
	if len(g.AllowedRequesterDepts) != 1 || g.AllowedRequesterDepts[0] != "it-ops" {
		t.Fatalf("allowed_requester_depts default unexpected: %+v", g.AllowedRequesterDepts)
	}
	if g.Budget != nil || g.AllowSubdelegation || g.MaxHops != 1 {
		t.Fatalf("outbound should not carry inbound fields: %+v", g)
	}
	if !strings.HasPrefix(g.GrantID, "cg-") || len(g.GrantID) != 15 {
		t.Fatalf("grant id format unexpected: %q", g.GrantID)
	}

	in := hub.CapabilityGrantInput{
		Direction: "ingress", Domain: "remote", SkillID: "remote.analyze",
		VersionConstraint: "=1.0.0", ExpiresAtMs: now + 60000,
	}
	gi, err := buildGrantFromInput(bc, peer, in, "ops:alice", now, "", "", false)
	if err != nil {
		t.Fatalf("valid inbound grant: %v", err)
	}
	if gi.Direction != GrantDirectionInbound || gi.MaxSensitivity != "S1" || gi.Budget == nil || gi.Budget.Owner != "target_core" || gi.MaxHops != 1 || gi.AllowSubdelegation || gi.LocalDept != "" {
		t.Fatalf("inbound defaults unexpected: %+v", gi)
	}
	if len(gi.AllowedRequesterDepts) != 0 {
		t.Fatalf("inbound should not carry requester depts: %+v", gi.AllowedRequesterDepts)
	}
	badBudget := in
	badBudget.Budget = &hub.CapabilityGrantBudget{Owner: "somewhere"}
	if _, err := buildGrantFromInput(bc, peer, badBudget, "ops:alice", now, "", "", false); err == nil {
		t.Fatal("bad budget owner should fail")
	}
	badHops := in
	badHops.AllowSubdelegation = true
	badHops.MaxHops = 1
	if _, err := buildGrantFromInput(bc, peer, badHops, "ops:alice", now, "", "", false); err == nil {
		t.Fatal("allow_subdelegation with max_hops=1 should fail")
	}
	goodHops := in
	goodHops.AllowSubdelegation = true
	goodHops.MaxHops = 2
	if _, err := buildGrantFromInput(bc, peer, goodHops, "ops:alice", now, "", "", false); err != nil {
		t.Fatalf("valid inbound subdelegation grant: %v", err)
	}
}

func TestVersionConstraintMatching(t *testing.T) {
	cases := []struct {
		constraint string
		version    string
		want       bool
	}{
		{"=1.0.0", "1.0.0", true},
		{"=1.0.0", "1.0.1", false},
		{"1.2.3", "1.2.3", true},
		{">=1.0.0 <2.0.0", "1.9.9", true},
		{">=1.0.0 <2.0.0", "2.0.0", false},
		{">=1.0.0 <2.0.0", "0.9.9", false},
		{">1.0.0", "1.0.1", true},
		{">1.0.0", "1.0.0", false},
		{"<=2.0.0", "2.0.0", true},
		{">=1.0.0, <2.0.0", "1.0.0", true},
		{"=1.0.0", "1.0.0-rc1", false},
	}
	for _, tc := range cases {
		if got := versionSatisfies(tc.constraint, tc.version); got != tc.want {
			t.Fatalf("versionSatisfies(%q,%q)=%v want %v", tc.constraint, tc.version, got, tc.want)
		}
	}
	for _, bad := range []string{"", "*", ">=1.0.0 *", "latest", "^1.0.0", "~1.0.0", "1.0", "1.0.x"} {
		if _, err := parseVersionConstraint(bad); err == nil {
			t.Fatalf("constraint %q should be rejected", bad)
		}
	}
}

func TestGrantANDDecisionMatrix(t *testing.T) {
	now := int64(1798600000000)
	outbound := hub.CapabilityGrant{
		GrantID: "g-out", PeerID: "hub-a", Direction: GrantDirectionOutbound, Domain: "sample-domain",
		SkillID: "sample-skill", VersionConstraint: ">=1.0.0 <2.0.0", AllowedRequesterDepts: []string{"it-ops"},
		MaxSensitivity: "S1", State: GrantStateActive, LocalDept: "it-ops",
	}
	inbound := hub.CapabilityGrant{
		GrantID: "g-in", PeerID: "hub-a", Direction: GrantDirectionInbound, Domain: "sample-domain",
		SkillID: "sample-skill", VersionConstraint: ">=1.0.0 <2.0.0", MaxSensitivity: "S1", State: GrantStateActive,
	}
	check := func(name string, local, peer []hub.CapabilityGrant, dir, domain, skill, version, dept, sens string, expires int64, wantAllowed bool, wantReason string) {
		t.Helper()
		if len(local) > 0 && expires > 0 {
			local[0].ExpiresAtMs = expires
		}
		dec := evaluateGrantsAND(local, peer, dir, domain, skill, version, dept, sens, now)
		if dec.Allowed != wantAllowed {
			t.Fatalf("%s: allowed=%v want %v reason=%s", name, dec.Allowed, wantAllowed, dec.Reason)
		}
		if wantReason != "" && !strings.Contains(dec.Reason, wantReason) {
			t.Fatalf("%s: reason=%q want contains %q", name, dec.Reason, wantReason)
		}
	}
	check("both_active_egress_side", []hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", 0, true, "")
	check("peer_missing", []hub.CapabilityGrant{outbound}, nil, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", 0, false, "peer_declaration_missing")
	check("peer_suspended", []hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{withGrantState(inbound, GrantStateSuspended)}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", 0, false, "peer_capability_suspended")
	check("local_revoked", []hub.CapabilityGrant{withGrantState(outbound, GrantStateRevoked)}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", 0, false, "local_capability_revoked")
	check("local_pending", []hub.CapabilityGrant{withGrantState(outbound, GrantStatePendingApproval)}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", 0, false, "local_capability_pending_approval")
	check("local_expired_attr", []hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", now-1, false, "local_capability_expired")
	check("version_mismatch", []hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "sample-domain", "sample-skill", "2.0.0", "it-ops", "S1", 0, false, "local_version_not_allowed")
	check("sensitivity_exceeded", []hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S2", 0, false, "local_sensitivity_exceeded")
	check("requester_dept_denied", []hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "sales", "S1", 0, false, "local_requester_dept_not_allowed")
	check("unknown_capability", []hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "ticketing", "other-skill", "1.2.0", "it-ops", "S1", 0, false, "local_capability_not_found")
	check("caller_side_ingress", []hub.CapabilityGrant{inbound}, []hub.CapabilityGrant{outbound}, GrantDirectionInbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", 0, true, "")
	dec := evaluateGrantsAND([]hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{inbound}, "both", "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", now)
	if dec.Allowed || dec.Reason != "bad_direction" {
		t.Fatalf("bad direction decision unexpected: %+v", dec)
	}
	dec = evaluateGrantsAND([]hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{withGrantState(inbound, GrantStateSuspended)}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", now)
	if dec.LocalGrantID != "g-out" || dec.Allowed {
		t.Fatalf("denied decision should report local grant id: %+v", dec)
	}
	dec = evaluateGrantsAND([]hub.CapabilityGrant{outbound}, []hub.CapabilityGrant{inbound}, GrantDirectionOutbound, "sample-domain", "sample-skill", "1.2.0", "it-ops", "S1", now)
	if !dec.Allowed || dec.LocalGrantID != "g-out" || dec.PeerGrantID != "g-in" {
		t.Fatalf("allowed decision ids unexpected: %+v", dec)
	}
}

func withGrantState(g hub.CapabilityGrant, state string) hub.CapabilityGrant {
	g.State = state
	return g
}
