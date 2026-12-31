package tests

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/memory"
	"agentos/core/pipeline"
	"agentos/core/situation"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func ms08Event(id, eventType, entityID, sens string, cursor int64, occurred int64, payload map[string]any) *pb.Event {
	raw, _ := json.Marshal(payload)
	return &pb.Event{
		EventId: id, TouchpointId: "tp-ms08", Source: "src", SchemaId: "svc.event", SchemaVersion: "1",
		Cursor: cursor, DedupKey: "dk-" + id, Priority: pb.Event_NORMAL, Sensitivity: sens,
		OccurredAtMs: occurred, Payload: raw, TraceId: "trace-" + id, EntityId: entityID, EventType: eventType,
	}
}

func ms08InjectEvents(t *testing.T, s *store.Store, dispatched interface{ Notify() }, cursor interface {
	ConsumerCursor(name string) uint64
}, evs []*pb.Event) {
	t.Helper()
	now := ms08NowMs()
	for _, ev := range evs {
		if _, err := s.AppendEvent(ev.TouchpointId, ev, now, 60_000); err != nil {
			t.Fatalf("append event %s: %v", ev.EventId, err)
		}
	}
	dispatched.Notify()
	last := evs[len(evs)-1].Cursor
	waitUntil(t, 5*time.Second, "situation consumer processed events", func() bool {
		return cursor.ConsumerCursor(pipeline.ConsumerSituation) >= uint64(last)
	})
}

func TestMS08SituationEventDrivenFiveQuestionsAndSensitivity(t *testing.T) {
	a, signToken, _ := startMS07App(t, func(cfg *config.Config) {
		cfg.Situation = config.SituationConfig{
			DefaultTTLMs: 600_000, ReconcileIntervalMs: 600_000,
			Sources: []config.SituationSourceConfig{{Source: "src", TTLMs: 600_000, ReconcileIntervalMs: 600_000}},
		}
	})
	now := ms08NowMs()
	events := []*pb.Event{
		ms08Event("evt-sys", "system.registered", "", "S1", 1, now, map[string]any{
			"system_id": "sys-a", "name": "Alerting", "dept_id": "it-ops", "owner": "sre-team",
			"access_levels": []string{"G2", "G3"}, "capability_summary": "read alerts and ack tickets", "health": "healthy",
		}),
		ms08Event("evt-ent", "entity.updated", "ent-1", "S1", 2, now, map[string]any{
			"entity_type": "service", "system_id": "sys-a", "label": "checkout-api",
			"state": "healthy", "health": "healthy", "status": "running", "service": "checkout",
			"detail_secret": "PAYLOAD_DETAIL_SECRET_1",
		}),
		ms08Event("evt-anom", "anomaly.raised", "", "S1", 3, now, map[string]any{
			"anomaly_id": "anom-1", "entity_ref": "ent-1", "entity_type": "service", "system_id": "sys-a",
			"severity": "high", "status": "open", "detail": "ANOMALY_DETAIL_SECRET_1",
		}),
		ms08Event("evt-edge", "edge.dependency", "", "S1", 4, now, map[string]any{
			"from_ref": "sys-a|service|ent-1", "to_ref": "sys-a|service|db-1", "type": "depends_on",
		}),
		ms08Event("evt-cap", "system.capability", "", "S1", 5, now, map[string]any{
			"system_id": "sys-a", "dept_id": "it-ops", "owner": "sre-team", "access_levels": []string{"G2"},
			"read": []string{"alerting.list_alerts"}, "write": []map[string]any{{"tool": "alerting.ack_ticket", "side_effect": "REVERSIBLE_WRITE", "approval": "required"}},
			"event_sources": []string{"alerting"}, "sla": "99.9", "limits": map[string]any{"max_rps": 100},
			"surveyed_at": now, "review_at": now + 30*86_400_000,
		}),
		ms08Event("evt-s2", "entity.updated", "ent-s2", "S2", 6, now, map[string]any{
			"entity_type": "service", "system_id": "sys-a", "label": "S2_SECRET_LABEL",
			"status": "degraded", "health": "degraded", "detail_secret": "S2_SECRET_DETAIL", "ticket_id": "TKT-SECRET-2",
		}),
		ms08Event("evt-s3", "entity.updated", "ent-s3", "S3", 7, now, map[string]any{
			"entity_type": "customer", "system_id": "sys-b", "label": "S3_SECRET_LABEL",
			"status": "S3_SECRET_STATUS", "health": "unknown", "detail_secret": "S3_SECRET_DETAIL",
		}),
	}
	ms08InjectEvents(t, a.Store, a.Dispatcher, a.Dispatcher, events)

	var rawAll strings.Builder
	_ = a.Store.View(func(tx *store.Tx) error {
		for _, name := range []string{store.BSituation, store.BSystems, store.BSitEntities, store.BSitAnomalies, store.BSitEdges, store.BSitCaps} {
			_ = tx.Bucket([]byte(name)).ForEach(func(k, v []byte) error {
				rawAll.Write(v)
				rawAll.WriteString("\n")
				return nil
			})
		}
		return nil
	})
	for _, secret := range []string{"PAYLOAD_DETAIL_SECRET_1", "ANOMALY_DETAIL_SECRET_1", "S2_SECRET_LABEL", "S2_SECRET_DETAIL", "TKT-SECRET-2", "S3_SECRET_LABEL", "S3_SECRET_STATUS", "S3_SECRET_DETAIL"} {
		if strings.Contains(rawAll.String(), secret) {
			t.Fatalf("situation store must not contain detail or S2/S3 content: leaked %q", secret)
		}
	}
	var storedS2, storedS3 situation.Entity
	_ = a.Store.View(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BSitEntities))
		_, _ = store.GetJSON(b, situation.EntityKey("sys-a", "service", "ent-s2"), &storedS2)
		_, _ = store.GetJSON(b, situation.EntityKey("sys-b", "customer", "ent-s3"), &storedS3)
		for _, key := range []string{"payload", "detail_secret", "detail", "ticket_id"} {
			if _, ok := storedS2.State[key]; ok {
				t.Fatalf("S2 entity state must not carry detail key %q", key)
			}
		}
		for _, key := range []string{"status", "detail_secret", "title"} {
			if _, ok := storedS3.State[key]; ok {
				t.Fatalf("S3 entity state must not carry detail key %q", key)
			}
		}
		return nil
	})
	if storedS2.Label != "" || storedS3.Label != "" {
		t.Fatalf("S2/S3 labels must not be stored: s2=%q s3=%q", storedS2.Label, storedS3.Label)
	}
	for _, key := range []string{"exists", "health", "anomaly_count"} {
		if _, ok := storedS2.State[key]; !ok {
			t.Fatalf("S2 state missing summary key %q: %v", key, storedS2.State)
		}
	}
	for k := range storedS2.State {
		if k != "exists" && k != "health" && k != "anomaly_count" {
			t.Fatalf("S2 state must only hold exists/health/anomaly_count, got %q", k)
		}
	}
	for k := range storedS3.State {
		if k != "exists" && k != "health" && k != "anomaly_count" {
			t.Fatalf("S3 state must only hold exists/health/anomaly_count, got %q", k)
		}
	}

	base := "http://" + a.NorthboundAddr()
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*"}, "S3", "jti-ms08-owner")
	s3Tok := signToken("s3viewer", "it-ops", []string{"viewer"}, []string{"*"}, "S3", "jti-ms08-s3")
	s2Tok := signToken("s2viewer", "it-ops", []string{"viewer"}, []string{"*"}, "S2", "jti-ms08-s2")
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read"}, "S1", "jti-ms08-alice")

	resp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", ownerTok, nil)
	mustStatus(t, 200, status, resp, "query situation owner")
	systems := asSlice(resp["systems"])
	entities := asSlice(resp["entities"])
	anomalies := asSlice(resp["anomalies"])
	edges := asSlice(resp["edges"])
	caps := asSlice(resp["capabilities"])
	if len(systems) == 0 || len(entities) == 0 || len(anomalies) == 0 || len(edges) == 0 || len(caps) == 0 {
		t.Fatalf("five-question data missing: systems=%d entities=%d anomalies=%d edges=%d caps=%d", len(systems), len(entities), len(anomalies), len(edges), len(caps))
	}
	sysA := findMapBy(systems, "system_id", "sys-a")
	if sysA == nil || asStr(sysA["owner"]) != "sre-team" || asStr(sysA["dept_id"]) != "it-ops" || asStr(sysA["health"]) != "healthy" {
		t.Fatalf("system ownership/health mismatch: %v", sysA)
	}
	ent1 := findMapBy(entities, "entity_id", "ent-1")
	if ent1 == nil || asStr(ent1["label"]) != "checkout-api" || asStr(ent1["system_id"]) != "sys-a" {
		t.Fatalf("key entity mismatch: %v", ent1)
	}
	state := asMap(ent1["state"])
	if asStr(state["status"]) != "running" || asStr(state["health"]) != "healthy" {
		t.Fatalf("entity state mismatch: %v", state)
	}
	if asNum(ent1["anomaly_count"]) < 1 || asNum(sysA["anomaly_count"]) < 1 {
		t.Fatalf("anomaly counts not reflected: ent=%v sys=%v", ent1["anomaly_count"], sysA["anomaly_count"])
	}
	anom1 := findMapBy(anomalies, "anomaly_id", "anom-1")
	if anom1 == nil || asStr(anom1["severity"]) != "high" || asStr(anom1["entity_ref"]) != "ent-1" {
		t.Fatalf("anomaly mismatch: %v", anom1)
	}
	edge := findMapBy(edges, "from_ref", "sys-a|service|ent-1")
	if edge == nil || asStr(edge["type"]) != "depends_on" || asStr(edge["to_ref"]) != "sys-a|service|db-1" {
		t.Fatalf("dependency edge mismatch: %v", edge)
	}
	if owners := asMap(resp["ownership"]); asStr(owners["sys-a"]) != "sre-team" {
		t.Fatalf("ownership map mismatch: %v", owners)
	}
	if len(asSlice(resp["entity_types"])) == 0 {
		t.Fatalf("entity types empty")
	}
	for _, key := range []string{"source", "updated_at", "confidence", "sensitivity", "ttl", "stale"} {
		if _, ok := ent1[key]; !ok {
			t.Fatalf("entity missing required field %q: %v", key, ent1)
		}
	}
	for _, key := range []string{"source", "updated_at", "confidence", "sensitivity", "ttl", "stale"} {
		if _, ok := sysA[key]; !ok {
			t.Fatalf("system missing required field %q: %v", key, sysA)
		}
	}

	bySys, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation?system_id=sys-a", ownerTok, nil)
	mustStatus(t, 200, status, bySys, "query by system")
	if len(asSlice(bySys["systems"])) != 1 {
		t.Fatalf("system filter should return one system: %v", bySys["systems"])
	}
	for _, item := range asSlice(bySys["entities"]) {
		if asStr(asMap(item)["system_id"]) != "sys-a" {
			t.Fatalf("system filter leaked entity: %v", item)
		}
	}

	byEnt, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation?entity_id=ent-1", ownerTok, nil)
	mustStatus(t, 200, status, byEnt, "query by entity")
	if len(asSlice(byEnt["entities"])) != 1 || asStr(asMap(asSlice(byEnt["entities"])[0])["entity_id"]) != "ent-1" {
		t.Fatalf("entity filter mismatch: %v", byEnt["entities"])
	}

	byType, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation?entity_type=service", ownerTok, nil)
	mustStatus(t, 200, status, byType, "query by entity_type")
	if len(asSlice(byType["entities"])) == 0 {
		t.Fatalf("entity_type filter returned none")
	}
	for _, item := range asSlice(byType["entities"]) {
		if asStr(asMap(item)["entity_type"]) != "service" {
			t.Fatalf("entity_type filter mismatch: %v", item)
		}
	}

	byAnom, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation?anomaly_status=open", ownerTok, nil)
	mustStatus(t, 200, status, byAnom, "query by anomaly status")
	if findMapBy(asSlice(byAnom["anomalies"]), "anomaly_id", "anom-1") == nil {
		t.Fatalf("anomaly filter did not return anom-1")
	}

	byDep, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation?dependency=true&entity_id=ent-1", ownerTok, nil)
	mustStatus(t, 200, status, byDep, "query dependencies")
	if len(asSlice(byDep["edges"])) != 1 {
		t.Fatalf("dependency filter expected 1 edge, got %v", byDep["edges"])
	}

	aliceSit, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", aliceTok, nil)
	mustStatus(t, 200, status, aliceSit, "query situation alice S1")
	aliceText := mustJSON(t, aliceSit)
	for _, secret := range []string{"S2_SECRET_LABEL", "S2_SECRET_DETAIL", "S3_SECRET_LABEL", "S3_SECRET_DETAIL", "PAYLOAD_DETAIL_SECRET_1"} {
		if strings.Contains(aliceText, secret) {
			t.Fatalf("S1 caller response leaked %q", secret)
		}
	}
	aliceS2 := findMapBy(asSlice(aliceSit["entities"]), "entity_id", "ent-s2")
	if aliceS2 == nil || aliceS2["trimmed"] != true {
		t.Fatalf("S2 entity must be present but trimmed for S1 caller: %v", aliceS2)
	}
	if asMap(aliceS2["state"])["exists"] != true || asMap(aliceS2["state"])["health"] == nil || asMap(aliceS2["state"])["anomaly_count"] == nil {
		t.Fatalf("trimmed entity must expose only exists/health/anomaly_count: %v", aliceS2)
	}

	s3Sit, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", s3Tok, nil)
	mustStatus(t, 200, status, s3Sit, "query situation S3 viewer")
	s3Text := mustJSON(t, s3Sit)
	for _, secret := range []string{"S2_SECRET_LABEL", "S2_SECRET_DETAIL", "S3_SECRET_LABEL", "S3_SECRET_STATUS", "S3_SECRET_DETAIL"} {
		if strings.Contains(s3Text, secret) {
			t.Fatalf("S2/S3 content leaked to situation query: %q", secret)
		}
	}
	s2Sit, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", s2Tok, nil)
	mustStatus(t, 200, status, s2Sit, "query situation S2 viewer")
	if strings.Contains(mustJSON(t, s2Sit), "S2_SECRET_LABEL") {
		t.Fatalf("S2 label leaked")
	}
}

func TestMS08SituationStaleAndReconcile(t *testing.T) {
	a, _, _ := startMS07App(t, func(cfg *config.Config) {
		cfg.Situation = config.SituationConfig{
			DefaultTTLMs: 5000, ReconcileIntervalMs: 600_000,
			Sources: []config.SituationSourceConfig{{Source: "src", TTLMs: 5000, ReconcileIntervalMs: 600_000}},
		}
	})
	old := ms08NowMs() - 60_000
	now := ms08NowMs()
	evs := []*pb.Event{
		ms08Event("evt-sys-r", "system.registered", "", "S1", 1, now, map[string]any{
			"system_id": "sys-r", "name": "Alerting", "dept_id": "it-ops", "owner": "sre-team", "health": "healthy",
		}),
		ms08Event("evt-ent-r", "entity.updated", "ent-r", "S1", 2, old, map[string]any{
			"entity_type": "service", "system_id": "sys-r", "label": "checkout-api", "status": "firing", "health": "degraded",
		}),
	}
	ms08InjectEvents(t, a.Store, a.Dispatcher, a.Dispatcher, evs)

	marked, err := a.Situation.MarkStale(now)
	if err != nil || marked == 0 {
		t.Fatalf("MarkStale expected >0 marked, got %d err=%v", marked, err)
	}
	var stored situation.Entity
	_ = a.Store.View(func(tx *store.Tx) error {
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitEntities)), situation.EntityKey("sys-r", "service", "ent-r"), &stored)
		return nil
	})
	if !stored.Stale {
		t.Fatalf("expired entity must be persisted stale=true: %+v", stored)
	}
	snap, err := a.Situation.Query(situation.Caller{Subject: "owner", DeptID: "it-ops", MaxSensitivity: "S3"}, situation.QueryFilter{EntityID: "ent-r"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Entities) != 1 || !snap.Entities[0].Stale || snap.StaleCount == 0 {
		t.Fatalf("query must report stale entity: %+v", snap.Entities)
	}

	reconcileAt := now
	res, err := a.Situation.Reconcile(situation.SourceSnapshot{
		Source: "src", ObservedAt: reconcileAt, Confidence: 0.98, AuthoritativeEntities: true,
		Entities: []situation.Entity{{
			EntityType: "service", EntityID: "ent-r", SystemID: "sys-r", Label: "checkout-api",
			State: map[string]any{"status": "healthy", "health": "healthy"}, Health: "healthy",
			Meta: situation.Meta{Sensitivity: "S1", Confidence: 0.98},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.DriftFixed < 1 {
		t.Fatalf("reconcile must report drift fixed, got %+v", res)
	}
	snap, err = a.Situation.Query(situation.Caller{Subject: "owner", DeptID: "it-ops", MaxSensitivity: "S3"}, situation.QueryFilter{EntityID: "ent-r"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Entities) != 1 || snap.Entities[0].Health != "healthy" || asStr(snap.Entities[0].State["status"]) != "healthy" || snap.Entities[0].Stale {
		t.Fatalf("reconcile did not correct drift: %+v", snap.Entities)
	}
	res2, err := a.Situation.Reconcile(situation.SourceSnapshot{
		Source: "src", ObservedAt: reconcileAt + 10, Confidence: 0.98, AuthoritativeEntities: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.StaleMarked < 1 {
		t.Fatalf("authoritative reconcile must mark missing entity stale, got %+v", res2)
	}
	snap, err = a.Situation.Query(situation.Caller{Subject: "owner", DeptID: "it-ops", MaxSensitivity: "S3"}, situation.QueryFilter{EntityID: "ent-r"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Entities) != 1 || !snap.Entities[0].Stale {
		t.Fatalf("missing entity should be stale: %+v", snap.Entities)
	}
}

func TestMS08SituationPeriodicReconcile(t *testing.T) {
	a, _, _ := startMS07App(t, func(cfg *config.Config) {
		cfg.Situation = config.SituationConfig{
			DefaultTTLMs: 60_000, ReconcileIntervalMs: 60,
			Sources: []config.SituationSourceConfig{{Source: "src", TTLMs: 60_000, ReconcileIntervalMs: 60}},
		}
	})
	now := ms08NowMs()
	ms08InjectEvents(t, a.Store, a.Dispatcher, a.Dispatcher, []*pb.Event{
		ms08Event("evt-sys-p", "system.registered", "", "S1", 1, now, map[string]any{
			"system_id": "sys-p", "name": "Alerting", "dept_id": "it-ops", "owner": "sre-team", "health": "healthy",
		}),
		ms08Event("evt-ent-p", "entity.updated", "ent-p", "S1", 2, now, map[string]any{
			"entity_type": "service", "system_id": "sys-p", "label": "checkout-api", "status": "firing", "health": "degraded",
		}),
	})
	var missing atomic.Bool
	a.SetSituationProvider(func(nowMs int64) map[string]situation.SourceSnapshot {
		snap := situation.SourceSnapshot{
			Source: "src", ObservedAt: nowMs, Confidence: 0.99, AuthoritativeEntities: true,
		}
		if !missing.Load() {
			snap.Entities = []situation.Entity{{
				EntityType: "service", EntityID: "ent-p", SystemID: "sys-p", Label: "checkout-api",
				State: map[string]any{"status": "healthy", "health": "healthy"}, Health: "healthy",
				Meta: situation.Meta{Sensitivity: "S1", Confidence: 0.99},
			}}
		}
		return map[string]situation.SourceSnapshot{"src": snap}
	})
	waitUntil(t, 5*time.Second, "periodic reconcile corrects drift", func() bool {
		snap, err := a.Situation.Query(situation.Caller{Subject: "o", DeptID: "it-ops", MaxSensitivity: "S3"}, situation.QueryFilter{EntityID: "ent-p"})
		return err == nil && len(snap.Entities) == 1 && snap.Entities[0].Health == "healthy"
	})
	missing.Store(true)
	waitUntil(t, 5*time.Second, "periodic reconcile marks missing entity stale", func() bool {
		snap, err := a.Situation.Query(situation.Caller{Subject: "o", DeptID: "it-ops", MaxSensitivity: "S3"}, situation.QueryFilter{EntityID: "ent-p"})
		return err == nil && len(snap.Entities) == 1 && snap.Entities[0].Stale
	})
}

func TestMS08SituationManualCorrectionAppendsAuditAndMemory(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	now := ms08NowMs()
	ms08InjectEvents(t, a.Store, a.Dispatcher, a.Dispatcher, []*pb.Event{
		ms08Event("evt-sys-c", "system.registered", "", "S1", 1, now, map[string]any{
			"system_id": "sys-c", "name": "Alerting", "dept_id": "it-ops", "owner": "sre-team", "health": "healthy",
		}),
		ms08Event("evt-ent-c", "entity.updated", "ent-c", "S1", 2, now, map[string]any{
			"entity_type": "service", "system_id": "sys-c", "label": "checkout-api", "status": "firing", "health": "degraded",
		}),
	})
	base := "http://" + a.NorthboundAddr()
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner"}, []string{"*"}, "S3", "jti-ms08-corr-owner")
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read"}, "S1", "jti-ms08-corr-alice")

	var before []byte
	_ = a.Store.View(func(tx *store.Tx) error {
		before = append([]byte(nil), tx.Bucket([]byte(store.BSitEntities)).Get([]byte(situation.EntityKey("sys-c", "service", "ent-c")))...)
		return nil
	})
	deny, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/situation/correct", aliceTok, map[string]any{
		"kind": "entity", "system_id": "sys-c", "entity_type": "service", "entity_id": "ent-c",
		"changes": map[string]any{"health": "healthy"}, "reason": "not allowed",
	})
	mustStatus(t, 403, status, deny, "requester cannot correct situation")
	badField, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/situation/correct", ownerTok, map[string]any{
		"kind": "entity", "system_id": "sys-c", "entity_type": "service", "entity_id": "ent-c",
		"changes": map[string]any{"payload": map[string]any{"secret": "x"}}, "reason": "bad field",
	})
	if status != 400 {
		t.Fatalf("payload field correction must be rejected with 400, got %d body=%v", status, badField)
	}
	corr, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/situation/correct", ownerTok, map[string]any{
		"kind": "entity", "system_id": "sys-c", "entity_type": "service", "entity_id": "ent-c",
		"changes": map[string]any{"health": "healthy", "state": map[string]any{"status": "healthy"}},
		"reason":  "operator confirmed recovery",
	})
	mustStatus(t, 200, status, corr, "manual correction")
	corrMap := asMap(corr["correction"])
	corrID := asStr(corrMap["correction_id"])
	if corrID == "" || asStr(corrMap["kind"]) != "entity" || asStr(corrMap["actor"]) != "owner" {
		t.Fatalf("correction record mismatch: %v", corrMap)
	}
	var after []byte
	var corrCount int
	_ = a.Store.View(func(tx *store.Tx) error {
		after = append([]byte(nil), tx.Bucket([]byte(store.BSitEntities)).Get([]byte(situation.EntityKey("sys-c", "service", "ent-c")))...)
		corrCount = tx.Bucket([]byte(store.BSitCorrections)).Stats().KeyN
		return nil
	})
	if string(before) != string(after) {
		t.Fatalf("manual correction must not modify base record in place")
	}
	if corrCount != 1 {
		t.Fatalf("expected 1 appended correction record, got %d", corrCount)
	}
	snap, err := a.Situation.Query(situation.Caller{Subject: "owner", DeptID: "it-ops", MaxSensitivity: "S3"}, situation.QueryFilter{EntityID: "ent-c"})
	if err != nil || len(snap.Entities) != 1 {
		t.Fatalf("query after correction: %v %+v", err, snap.Entities)
	}
	eff := snap.Entities[0]
	if eff.Health != "healthy" || asStr(eff.State["status"]) != "healthy" || eff.Source != "manual:owner" {
		t.Fatalf("effective entity not corrected: %+v", eff)
	}
	recs, _ := a.Audit.List(0)
	foundAudit := false
	for _, r := range recs {
		if r.EventType == audit.TypeSituation && r.Decision == "corrected" && strings.Contains(r.Detail, "kind=entity") && strings.Contains(r.Detail, "key=sys-c|service|ent-c") {
			foundAudit = true
			if r.AuditID != asStr(corrMap["audit_id"]) {
				t.Fatalf("correction audit id mismatch: %s vs %v", r.AuditID, corrMap["audit_id"])
			}
		}
	}
	if !foundAudit {
		t.Fatalf("manual correction audit record missing")
	}
	epis, err := a.Memory.Retrieve(memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}, memory.Query{Kinds: []string{memory.KindEpisodic}, Keyword: "correction"})
	if err != nil || len(epis) == 0 {
		t.Fatalf("manual correction must generate episodic memory: err=%v len=%d", err, len(epis))
	}
	foundMemory := false
	for _, rec := range epis {
		if strings.Contains(rec.SourceRef, corrID) || strings.Contains(strings.Join(rec.Refs, ","), corrID) {
			foundMemory = true
		}
	}
	if !foundMemory {
		t.Fatalf("episodic memory must reference correction %s: %+v", corrID, epis)
	}
}
