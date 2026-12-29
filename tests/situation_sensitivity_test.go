package tests

import (
	"context"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/northbound"
)

func TestMS08R3NorthboundUnknownSensitivityFailClosed(t *testing.T) {
	_, _, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	stub.setToken(t, "s4-token", hub.Identity{
		Subject: "s4", DeptID: "it-ops", Roles: []string{"viewer"}, Scope: []string{"svc.read"},
		MaxSensitivity: "S4", JTI: "jti-r3-s4", ActChain: []string{"s4", "agentos-core"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	bob := mustDialClient(t, base, tlsCfg, "bob-token", fullCaps())
	s4 := mustDialClient(t, base, tlsCfg, "s4-token", fullCaps())
	for _, c := range []*northbound.Client{bob, s4} {
		if _, herr := c.SetSubscription(ctx, []string{"situation"}, nil); herr != nil {
			t.Fatalf("subscribe situation: %v", herr)
		}
	}
	stub.AppendEvent("situation", "S4", "", "", "", "", map[string]any{
		"entity_id": "ent-r3-unknown-req", "sensitivity": "S4", "event_count": 1,
	})
	_, bobData := waitForEnvelopeType(t, bob, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation"
	})
	bobInner := asMap(bobData["data"])
	if bobInner["trimmed"] != true {
		t.Fatalf("unknown S4 required sensitivity must be treated as highest and trimmed for S2 ceiling: %v", bobInner)
	}
	_, s4Data1 := waitForEnvelopeType(t, s4, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation"
	})
	if asMap(s4Data1["data"])["trimmed"] != true {
		t.Fatalf("unknown S4 required sensitivity must be trimmed even for S4 token: %v", s4Data1)
	}
	stub.AppendEvent("situation", "S1", "bob", "it-ops", "", "", map[string]any{
		"entity_id": "ent-r3-known-s1", "sensitivity": "S1", "event_count": 1, "source": "src",
	})
	_, s4Data2 := waitForEnvelopeType(t, s4, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation" && asStr(asMap(data["data"])["entity_id"]) == "ent-r3-known-s1"
	})
	if asMap(s4Data2["data"])["trimmed"] != true {
		t.Fatalf("unknown S4 token ceiling must fall back to lowest and trim S1: %v", s4Data2)
	}
	_, bobData2 := waitForEnvelopeType(t, bob, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation" && asStr(asMap(data["data"])["entity_id"]) == "ent-r3-known-s1"
	})
	if asMap(bobData2["data"])["trimmed"] == true {
		t.Fatalf("S2 ceiling should receive S1 situation untrimmed: %v", bobData2)
	}
}
