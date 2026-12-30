package tests

import (
	"net/http"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/shared/sign"
)

func TestSituationReflectsTouchpointStateChangeImmediately(t *testing.T) {
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	a, signToken, _ := startMS07App(t, func(cfg *config.Config) {
		cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
			TouchpointID: "tp-refresh", OwnerDept: "it-ops", Scope: "shared",
			PublicKey: sign.EncodePublicKey(kp.Public),
		}}
		cfg.Situation.ReconcileIntervalMs = 600000
	})
	base := "http://" + a.NorthboundAddr()
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall", "platform_ops"}, []string{"*"}, "S3", "jti-sit-refresh")
	sysHealth := func() string {
		resp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", ownerTok, nil)
		if status != http.StatusOK {
			return ""
		}
		for _, item := range asList(resp["systems"]) {
			m := asMap(item)
			if m != nil && asStr(m["system_id"]) == "tp-refresh" {
				return asStr(m["health"])
			}
		}
		return ""
	}
	f := dialFakeTP(t, a.GRPCAddr(), "tp-refresh", kp)
	welcome := f.sendHello("tp.v1")
	if welcome == nil || !welcome.Accepted {
		t.Fatalf("hello not accepted: %+v", welcome)
	}
	ack := f.sendRegister(testManifest(t, kp, "tp-refresh"))
	if ack == nil || !ack.Accepted {
		t.Fatalf("register not accepted: %+v", ack)
	}
	waitUntil(t, 3*time.Second, "register reflected as healthy in situation snapshot", func() bool {
		return sysHealth() == "healthy"
	})
	f.cancel()
	waitUntil(t, 3*time.Second, "disconnect reflected as degraded in situation snapshot", func() bool {
		return sysHealth() == "degraded"
	})
}
