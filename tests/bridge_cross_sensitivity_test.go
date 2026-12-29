package tests

import (
	"net/http"
	"testing"
	"time"

	"agentos/core/bridge"
	"agentos/core/situation"
)

func r19SeedSituation(t *testing.T, env *r19Env) {
	t.Helper()
	now := time.Now().UnixMilli()
	meta := func(sens string) situation.Meta {
		return situation.Meta{Source: "r19-src", UpdatedAt: now, Confidence: 0.95, Sensitivity: sens, TTL: 600000}
	}
	_, err := env.b.Situation.Reconcile(situation.SourceSnapshot{
		Source: "r19-src", ObservedAt: now, Confidence: 0.95,
		AuthoritativeSystems: true, AuthoritativeEntities: true, AuthoritativeAnomalies: true,
		Systems: []situation.System{
			{SystemID: "sys-b1", Name: "告警系统 B", DeptID: "it-ops", Owner: "sre", Health: "healthy", Exists: true, Meta: meta("S1")},
			{SystemID: "sys-fin", Name: "财务系统", DeptID: "finance", Owner: "fin", Health: "healthy", Exists: true, Meta: meta("S1")},
			{SystemID: "sys-s2", Name: "高敏系统", DeptID: "it-ops", Owner: "sre", Health: "healthy", Exists: true, Meta: meta("S2")},
		},
		Entities: []situation.Entity{
			{EntityType: "service", EntityID: "ent-b1", SystemID: "sys-b1", Label: "checkout", Health: "healthy", Exists: true, Meta: meta("S1")},
			{EntityType: "service", EntityID: "ent-s2", SystemID: "sys-s2", Label: "secret", Health: "healthy", Exists: true, Meta: meta("S2")},
		},
		Anomalies: []situation.Anomaly{
			{AnomalyID: "anom-b1", EntityRef: "sys-b1|service|ent-b1", Severity: "high", StartedAt: now, Status: "open", Active: true, DeptID: "it-ops", Meta: meta("S1")},
			{AnomalyID: "anom-fin", EntityRef: "sys-fin|service|ent-fin", Severity: "high", StartedAt: now, Status: "open", Active: true, DeptID: "finance", Meta: meta("S1")},
		},
	})
	if err != nil {
		t.Fatalf("seed situation: %v", err)
	}
}

func r19MarkerCounts(recs []r19InboxRecord) map[string]int {
	out := map[string]int{}
	for _, rec := range recs {
		if m := r19InboxPayload(rec); m != nil {
			if v, ok := m["marker"].(string); ok {
				out[v]++
			}
		}
	}
	return out
}

func TestR19BridgeCrossingSensitivityDeptResumeAndSituation(t *testing.T) {
	var proxy, proxyB *r19Proxy
	env := r19StartEnvWith(t, r19Opts{
		aPeerEndpoint: func(def string) string {
			proxy = newR19Proxy(t, def)
			return proxy.URL()
		},
		bPeerEndpoint: func(def string) string {
			proxyB = newR19Proxy(t, def)
			return proxyB.URL()
		},
	})
	if proxy == nil || proxyB == nil {
		t.Fatal("proxy not initialized")
	}
	r19SeedSituation(t, env)

	var sit *bridge.SituationSummary
	waitUntil(t, 10*time.Second, "hub-a peer hub-b situation summary populated", func() bool {
		s := r19PeerSituation(env.a, "hub-b")
		if s == nil || s.Counts.Systems < 1 || len(s.Systems) < 1 || s.Counts.Anomalies < 1 {
			return false
		}
		sit = s
		return true
	})
	if !sit.ReadOnly || sit.Counts.Systems != len(sit.Systems) || sit.Counts.Anomalies != 1 || sit.Counts.ActiveAnomalies != 1 {
		t.Fatalf("situation summary counts unexpected: %+v", sit)
	}
	if sit.Counts.Entities < 1 || sit.Counts.Entities > 2 {
		t.Fatalf("situation summary entity trim unexpected: %+v", sit.Counts)
	}
	foundSysB1 := false
	for _, sys := range sit.Systems {
		if sys.SystemID == "sys-fin" || sys.SystemID == "sys-s2" {
			t.Fatalf("situation summary leaked excluded system: %+v", sys)
		}
		if sys.SystemID == "sys-b1" {
			if sys.Health != "healthy" || sys.DeptID != "it-ops" || sys.Sensitivity != "S1" {
				t.Fatalf("situation summary sys-b1 unexpected: %+v", sys)
			}
			foundSysB1 = true
		}
	}
	if !foundSysB1 {
		t.Fatalf("situation summary missing sys-b1: %+v", sit.Systems)
	}
	if sit.AnomaliesBySeverity["high"] != 1 || len(sit.Depts) != 1 || sit.Depts[0] != "it-ops" || sit.MaxSensitivity != "S1" {
		t.Fatalf("situation summary trimming unexpected: %+v", sit)
	}
	snap, err := env.a.Situation.Query(situation.Caller{Subject: "probe", DeptID: "it-ops", MaxSensitivity: "S1"}, situation.QueryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, sys := range snap.Systems {
		if sys.SystemID == "sys-b1" {
			t.Fatal("peer situation must not be merged into local situation store")
		}
	}

	r19AppendEvent(t, env.b, "r19-ok", 1, "tp-b", "alert.raised", "S1", map[string]any{"dept_id": "it-ops", "marker": "ok"})
	r19AppendEvent(t, env.b, "r19-s2", 1, "tp-b", "alert.raised", "S2", map[string]any{"dept_id": "it-ops", "marker": "s2"})
	r19AppendEvent(t, env.b, "r19-fin", 1, "tp-b", "alert.raised", "S1", map[string]any{"dept_id": "finance", "marker": "fin"})
	r19AppendEvent(t, env.b, "r19-unk", 1, "tp-unknown", "custom.event", "S1", map[string]any{"marker": "unk"})
	deadlineWait := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadlineWait) && len(r19Inbox(t, env.a, "hub-b")) < 1 {
		time.Sleep(50 * time.Millisecond)
	}
	if len(r19Inbox(t, env.a, "hub-b")) < 1 {
		t.Fatalf("no crossing; B-PEER-A=%v A-PEER-B=%v B-AUDIT=%v", r19PeerStatus(env.b, "hub-a"), r19PeerStatus(env.a, "hub-b"), r19AuditDecisions(env.b))
	}
	waitUntil(t, 6*time.Second, "crossing blocked counters settled", func() bool {
		st := r19PeerStatus(env.b, "hub-a")
		if st == nil {
			return false
		}
		sens, _ := st["events_blocked_sensitivity"].(int64)
		dept, _ := st["events_blocked_dept"].(int64)
		return sens >= 1 && dept >= 2
	})
	inbox := r19Inbox(t, env.a, "hub-b")
	if len(inbox) != 1 {
		t.Fatalf("inbox should contain only the allowed event, got %d: %+v", len(inbox), inbox)
	}
	if inbox[0].Event.DeptID != "it-ops" || inbox[0].Event.Sens != "S1" {
		t.Fatalf("crossed event metadata unexpected: %+v", inbox[0])
	}
	if m := r19InboxPayload(inbox[0]); m["marker"] != "ok" {
		t.Fatalf("crossed event payload unexpected: %+v", m)
	}
	stB := r19PeerStatus(env.b, "hub-a")
	if stB == nil {
		t.Fatal("hub-b peer hub-a status missing")
	}
	if n, _ := stB["events_blocked_sensitivity"].(int64); n < 1 {
		t.Fatalf("blocked sensitivity count missing: %v", stB["events_blocked_sensitivity"])
	}
	if n, _ := stB["events_blocked_dept"].(int64); n < 2 {
		t.Fatalf("blocked dept count missing: %v", stB["events_blocked_dept"])
	}

	r19AppendEvent(t, env.a, "r19-a-ok", 1, "tp-a-unknown", "note.created", "S1", map[string]any{"dept_id": "it-ops", "marker": "a-ok"})
	waitUntil(t, 6*time.Second, "hub-a event crossed to hub-b", func() bool {
		return len(r19Inbox(t, env.b, "hub-a")) >= 1
	})
	if m := r19MarkerCounts(r19Inbox(t, env.b, "hub-a")); m["a-ok"] != 1 {
		t.Fatalf("reverse crossing missing: %v", m)
	}
	waitUntil(t, 5*time.Second, "reverse crossing acked by hub-b", func() bool {
		st := r19PeerStatus(env.a, "hub-b")
		if st == nil {
			return false
		}
		n, _ := st["events_acked"].(int64)
		return n >= 1
	})

	proxy.SetDown(true)
	r19AppendEvent(t, env.a, "r19-resp", 1, "tp-a-unknown", "note.created", "S1", map[string]any{"dept_id": "it-ops", "marker": "resp-1"})
	r19AppendEvent(t, env.a, "r19-resp", 2, "tp-a-unknown", "note.created", "S1", map[string]any{"dept_id": "it-ops", "marker": "resp-2"})
	proxy.DropNext(http.MethodPost, "/hub/v1/bridge/events")
	proxy.SetDown(false)
	waitUntil(t, 8*time.Second, "events crossed after dropped response", func() bool {
		m := r19MarkerCounts(r19Inbox(t, env.b, "hub-a"))
		return m["resp-1"] == 1 && m["resp-2"] == 1
	})
	waitUntil(t, 5*time.Second, "duplicate delivery recorded", func() bool {
		st := r19PeerStatus(env.b, "hub-a")
		if st == nil {
			return false
		}
		n, _ := st["inbox_duplicates"].(int64)
		return n >= 2
	})

	proxy.SetDown(true)
	proxyB.SetDown(true)
	waitUntil(t, 15*time.Second, "hub-a peer hub-b disconnected during outage", func() bool {
		st := r19PeerStatus(env.a, "hub-b")
		if st == nil {
			return false
		}
		c, _ := st["connected"].(bool)
		return !c
	})
	r19AppendEvent(t, env.a, "r19-outage", 1, "tp-a-unknown", "note.created", "S1", map[string]any{"dept_id": "it-ops", "marker": "outage-1"})
	r19AppendEvent(t, env.a, "r19-outage", 2, "tp-a-unknown", "note.created", "S1", map[string]any{"dept_id": "it-ops", "marker": "outage-2"})
	time.Sleep(500 * time.Millisecond)
	m := r19MarkerCounts(r19Inbox(t, env.b, "hub-a"))
	if m["outage-1"] != 0 || m["outage-2"] != 0 {
		t.Fatalf("events crossed while bridge down: %v", m)
	}
	proxy.SetDown(false)
	proxyB.SetDown(false)
	waitUntil(t, 8*time.Second, "hub-a peer hub-b reconnected", func() bool {
		return r19ConnectedPeers(env.a) == 1
	})
	waitUntil(t, 8*time.Second, "outage events crossed after reconnect", func() bool {
		mm := r19MarkerCounts(r19Inbox(t, env.b, "hub-a"))
		return mm["outage-1"] == 1 && mm["outage-2"] == 1
	})
	time.Sleep(300 * time.Millisecond)
	finalRecs := r19Inbox(t, env.b, "hub-a")
	final := r19MarkerCounts(finalRecs)
	for marker, cnt := range final {
		if cnt != 1 {
			t.Fatalf("duplicate inbox marker %s count=%d", marker, cnt)
		}
	}
	for _, want := range []string{"a-ok", "resp-1", "resp-2", "outage-1", "outage-2"} {
		if final[want] != 1 {
			t.Fatalf("missing inbox marker %s: %v", want, final)
		}
	}
	if len(final) != 5 {
		t.Fatalf("unexpected hub-b inbox markers: %v", final)
	}
	seenSeq := map[uint64]bool{}
	for _, rec := range finalRecs {
		if seenSeq[rec.Seq] {
			t.Fatalf("duplicate seq in inbox: %d", rec.Seq)
		}
		seenSeq[rec.Seq] = true
	}
	if am := r19MarkerCounts(r19Inbox(t, env.a, "hub-b")); am["ok"] != 1 || len(am) != 1 {
		t.Fatalf("hub-a inbox markers unexpected: %v", am)
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit chain invalid: %+v err=%v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid: %+v err=%v", v, err)
	}
}
