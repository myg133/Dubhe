package tests

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"agentos/core/contextasm"
	"agentos/core/hub"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/northbound"
)

func r3Corrections(t *testing.T, e *reworkEnv) []situation.CorrectionRecord {
	t.Helper()
	var out []situation.CorrectionRecord
	err := e.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSitCorrections)).ForEach(func(k, v []byte) error {
			var rec situation.CorrectionRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			out = append(out, rec)
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func r3EntityByID(entities []situation.Entity, id string) *situation.Entity {
	for i := range entities {
		if entities[i].EntityID == id {
			return &entities[i]
		}
	}
	return nil
}

func r3SystemByID(systems []situation.System, id string) *situation.System {
	for i := range systems {
		if systems[i].SystemID == id {
			return &systems[i]
		}
	}
	return nil
}

func TestMS08R3SituationCorrectAuthorization(t *testing.T) {
	e := newReworkEnv(t)
	now := *e.now
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r3-cor-sys", "system.registered", "", "S3", now, map[string]any{
		"system_id": "sys-secret-r3", "name": "R3_SECRET_SYS_NAME", "dept_id": "it-ops",
		"owner": "R3_SECRET_OWNER", "health": "healthy",
	}), reworkEventAt("evt-r3-cor-ent", "entity.updated", "ent-secret-r3", "S3", now, map[string]any{
		"system_id": "sys-secret-r3", "entity_type": "service", "label": "R3_SECRET_LABEL", "health": "degraded",
	}))
	svc := reworkHubService(e)
	finIdent := hub.Identity{Subject: "fin-owner", DeptID: "finance", Roles: []string{"domain_owner"}, MaxSensitivity: "S1"}
	_, herr := svc.CorrectSituation(context.Background(), finIdent, situation.CorrectionInput{
		Kind: "system", SystemID: "sys-secret-r3",
		Changes: map[string]any{"sensitivity": "S1", "dept_id": "finance", "name": "R3_EXFIL_NAME", "owner": "R3_EXFIL_OWNER"},
		Reason:  "r3 cross-dept downgrade",
	})
	if herr == nil || herr.Code != hub.CodeForbidden {
		t.Fatalf("hub cross-dept S3 correction must be forbidden, got %+v", herr)
	}
	finReq := situation.Caller{Subject: "fin-req", DeptID: "finance", Roles: []string{"requester"}, MaxSensitivity: "S1"}
	if _, err := e.sit.Correct(finReq, situation.CorrectionInput{
		Kind: "entity", SystemID: "sys-secret-r3", EntityType: "service", EntityID: "ent-secret-r3",
		Changes: map[string]any{"label": "R3_INJECT_LABEL", "health": "healthy"}, Reason: "r3 direct unauthorized",
	}); !errors.Is(err, situation.ErrForbidden) {
		t.Fatalf("direct cross-dept correction must be forbidden, got %v", err)
	}
	itOpsS2 := situation.Caller{Subject: "it-owner-s2", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S2"}
	if _, err := e.sit.Correct(itOpsS2, situation.CorrectionInput{
		Kind: "entity", SystemID: "sys-secret-r3", EntityType: "service", EntityID: "ent-secret-r3",
		Changes: map[string]any{"health": "healthy"}, Reason: "r3 below target sensitivity",
	}); !errors.Is(err, situation.ErrForbidden) {
		t.Fatalf("correction below target sensitivity must be forbidden, got %v", err)
	}
	ownerS3 := situation.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	if _, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: "system", SystemID: "sys-secret-r3", Changes: map[string]any{"sensitivity": "S1"}, Reason: "r3 downgrade",
	}); !errors.Is(err, situation.ErrForbidden) {
		t.Fatalf("correction changing sensitivity must be forbidden, got %v", err)
	}
	if _, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: "system", SystemID: "sys-secret-r3", Changes: map[string]any{"dept_id": "finance"}, Reason: "r3 transfer",
	}); !errors.Is(err, situation.ErrForbidden) {
		t.Fatalf("correction changing dept_id must be forbidden, got %v", err)
	}
	if _, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: "system", SystemID: "sys-secret-r3", Changes: map[string]any{"health": "degraded"}, Reason: "r3 valid",
	}); err != nil {
		t.Fatalf("authorized same-dept S3 correction must succeed: %v", err)
	}
	q, err := e.sit.Query(finReq, situation.QueryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if r3SystemByID(q.Systems, "sys-secret-r3") != nil || strings.Contains(mustJSON(t, q), "R3_EXFIL_NAME") {
		t.Fatalf("finance/S1 must not see corrected it-ops S3 system: %+v", q.Systems)
	}
}

func TestMS08R3SituationSubscriptionIsolation(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	ctx := context.Background()
	if _, err := a.Hub.PollEvents(ctx, 0); err != nil {
		t.Fatal(err)
	}
	finTok := signToken("fin", "finance", []string{"requester"}, []string{"svc.read"}, "S1", "jti-r3-sub-fin")
	client, err := northbound.Dial(ctx, "http://"+a.NorthboundAddr(), northbound.ClientOptions{
		Token: finTok, ClientID: "r3-fin-sub", ClientType: "web", Capabilities: fullCaps(),
	})
	if err != nil {
		t.Fatalf("dial finance subscriber: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if _, herr := client.SetSubscription(ctx, []string{"situation"}, nil); herr != nil {
		t.Fatalf("subscribe situation: %v", herr)
	}
	now := ms08NowMs()
	ev := reworkEventAt("evt-r3-ws", "system.registered", "", "S1", now, map[string]any{
		"system_id": "sys-ws-r3", "name": "R3_WS_IT_OPS_SYS", "dept_id": "it-ops", "owner": "R3_WS_OWNER", "health": "healthy",
	})
	if err := a.Situation.ApplyEvent(&store.EventRecord{Seq: 1}, ev); err != nil {
		t.Fatal(err)
	}
	events, err := a.Hub.PollEvents(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	sitCount := 0
	for _, e := range events {
		if e.Topic != "situation" {
			continue
		}
		sitCount++
		raw := mustJSON(t, e.Data)
		for _, forbidden := range []string{"it-ops", "R3_WS_IT_OPS_SYS", "R3_WS_OWNER", "counts"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("hub situation event leaked %q: %s", forbidden, raw)
			}
		}
	}
	if sitCount == 0 {
		t.Fatalf("expected at least one content-free situation change hint")
	}
	_, pushed := waitForEnvelopeType(t, client, 3*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation"
	})
	pushRaw := mustJSON(t, pushed)
	for _, forbidden := range []string{"it-ops", "R3_WS_IT_OPS_SYS", "R3_WS_OWNER", "counts"} {
		if strings.Contains(pushRaw, forbidden) {
			t.Fatalf("finance/S1 situation subscription leaked %q: %s", forbidden, pushRaw)
		}
	}
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case env, ok := <-client.Events():
			if !ok {
				t.Fatalf("subscriber channel closed")
			}
			payload := map[string]any{}
			_ = json.Unmarshal(env.Payload, &payload)
			if asStr(payload["topic"]) != "situation" {
				continue
			}
			raw := mustJSON(t, payload)
			for _, forbidden := range []string{"it-ops", "R3_WS_IT_OPS_SYS", "R3_WS_OWNER", "counts"} {
				if strings.Contains(raw, forbidden) {
					t.Fatalf("late situation push leaked %q: %s", forbidden, raw)
				}
			}
		case <-deadline:
			return
		}
	}
}

func TestMS08R3ReconcilePreservesSensitiveMarkers(t *testing.T) {
	e := newReworkEnv(t)
	now := *e.now
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r3-rec-sys", "system.registered", "", "S2", now, map[string]any{
		"system_id": "sys-rec-r3", "name": "R3_REC_SYS", "dept_id": "it-ops", "owner": "R3_REC_OWNER", "health": "healthy",
	}), reworkEventAt("evt-r3-rec-anom", "anomaly.raised", "", "S2", now, map[string]any{
		"anomaly_id": "anom-rec-r3", "system_id": "sys-rec-r3", "entity_ref": "sys-rec-r3|service|ent-rec",
		"severity": "high", "status": "open",
	}))
	var sysBefore situation.System
	var anomBefore situation.Anomaly
	_ = e.st.View(func(tx *store.Tx) error {
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSystems)), "sys-rec-r3", &sysBefore)
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitAnomalies)), "anom-rec-r3", &anomBefore)
		return nil
	})
	if sysBefore.DeptHash == "" || anomBefore.DeptHash == "" || anomBefore.RefHash == "" {
		t.Fatalf("precondition: S2 markers must exist before reconcile: sys=%+v anom=%+v", sysBefore, anomBefore)
	}
	if _, err := e.sit.Reconcile(situation.SourceSnapshot{
		Source: "src",
		Systems: []situation.System{{
			SystemID: "sys-rec-r3", Health: "healthy", Meta: situation.Meta{Sensitivity: "S2"},
		}},
		Anomalies: []situation.Anomaly{{
			AnomalyID: "anom-rec-r3", EntityRef: "sys-rec-r3|service|ent-rec", Status: "open",
			Meta: situation.Meta{Sensitivity: "S2"},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	var sysAfter situation.System
	var anomAfter situation.Anomaly
	_ = e.st.View(func(tx *store.Tx) error {
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSystems)), "sys-rec-r3", &sysAfter)
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitAnomalies)), "anom-rec-r3", &anomAfter)
		return nil
	})
	if sysAfter.DeptHash != sysBefore.DeptHash {
		t.Fatalf("reconcile wiped system dept_hash: before=%q after=%q", sysBefore.DeptHash, sysAfter.DeptHash)
	}
	if anomAfter.DeptHash != anomBefore.DeptHash {
		t.Fatalf("reconcile wiped anomaly dept_hash: before=%q after=%q", anomBefore.DeptHash, anomAfter.DeptHash)
	}
	if anomAfter.RefHash != anomBefore.RefHash {
		t.Fatalf("reconcile wiped anomaly ref_hash: before=%q after=%q", anomBefore.RefHash, anomAfter.RefHash)
	}
	fin := situation.Caller{Subject: "fin", DeptID: "finance", MaxSensitivity: "S1"}
	q, err := e.sit.Query(fin, situation.QueryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if r3SystemByID(q.Systems, "sys-rec-r3") != nil || r3EntityByID(q.Entities, "ent-rec") != nil {
		t.Fatalf("finance/S1 must not see reconciled it-ops S2 objects: systems=%+v entities=%+v", q.Systems, q.Entities)
	}
}

func TestMS08R3AnomalyCountVisibility(t *testing.T) {
	e := newReworkEnv(t)
	now := *e.now
	applyReworkEvents(t, e.sit,
		reworkEventAt("evt-r3-anc-sys", "system.registered", "", "S1", now, map[string]any{
			"system_id": "sys-glob-r3", "name": "GlobalR3", "health": "healthy",
		}),
		reworkEventAt("evt-r3-anc-ent1", "entity.updated", "ent-glob-r3", "S1", now, map[string]any{
			"system_id": "sys-glob-r3", "entity_type": "service", "label": "glob-r3", "health": "healthy",
		}),
		reworkEventAt("evt-r3-anc-ent2", "entity.updated", "ent-visible-r3", "S1", now, map[string]any{
			"system_id": "sys-glob-r3", "entity_type": "service", "label": "visible-r3", "health": "healthy",
		}),
		reworkEventAt("evt-r3-anc-hidden", "anomaly.raised", "", "S2", now, map[string]any{
			"anomaly_id": "anom-hidden-r3", "entity_ref": "sys-glob-r3|service|ent-glob-r3",
			"severity": "high", "status": "open", "dept_id": "finance", "title": "R3_HIDDEN_TITLE",
		}),
		reworkEventAt("evt-r3-anc-visible", "anomaly.raised", "", "S1", now, map[string]any{
			"anomaly_id": "anom-visible-r3", "entity_ref": "ent-visible-r3",
			"severity": "low", "status": "open",
		}),
	)
	for _, caller := range []situation.Caller{
		{Subject: "it-low", DeptID: "it-ops", MaxSensitivity: "S1"},
		{Subject: "fin-low", DeptID: "finance", MaxSensitivity: "S1"},
	} {
		snap, err := e.sit.Query(caller, situation.QueryFilter{})
		if err != nil {
			t.Fatal(err)
		}
		hiddenEnt := r3EntityByID(snap.Entities, "ent-glob-r3")
		visibleEnt := r3EntityByID(snap.Entities, "ent-visible-r3")
		sys := r3SystemByID(snap.Systems, "sys-glob-r3")
		if hiddenEnt == nil || visibleEnt == nil || sys == nil {
			t.Fatalf("global S1 objects missing for %s: entities=%+v systems=%+v", caller.DeptID, snap.Entities, snap.Systems)
		}
		if hiddenEnt.AnomalyCount != 0 {
			t.Fatalf("%s hidden S2 anomaly counted on entity: %d", caller.DeptID, hiddenEnt.AnomalyCount)
		}
		if visibleEnt.AnomalyCount != 1 {
			t.Fatalf("%s visible S1 anomaly count mismatch: %d", caller.DeptID, visibleEnt.AnomalyCount)
		}
		if sys.AnomalyCount != 1 {
			t.Fatalf("%s system anomaly count must equal visible entity count, got %d", caller.DeptID, sys.AnomalyCount)
		}
		if len(snap.Anomalies) != 1 || snap.Anomalies[0].AnomalyID != "anom-visible-r3" {
			t.Fatalf("%s visible anomalies mismatch: %+v", caller.DeptID, snap.Anomalies)
		}
		if len(snap.AnomalyCounts) != 1 || snap.AnomalyCounts["ent-visible-r3"] != 1 {
			t.Fatalf("%s anomaly_counts mismatch: %+v", caller.DeptID, snap.AnomalyCounts)
		}
	}
}

func TestMS08R3TrimmedCacheExpiry(t *testing.T) {
	e := newReworkEnv(t)
	now := *e.now
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r3-trim", "system.registered", "", "S2", now, map[string]any{
		"system_id": "sys-trim-r3", "name": "R3_TRIMMED_SYS", "dept_id": "it-ops", "health": "healthy", "ttl": 1500,
	}))
	caller := contextasm.Caller{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"}
	q := contextasm.Query{Keyword: "R3_NO_MEMORY_MATCH"}
	b1, err := e.asm.Assemble(context.Background(), "r3-trim-1", caller, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(b1.Situation.Systems) != 1 || !b1.Situation.Systems[0].Meta.Trimmed {
		t.Fatalf("expected trimmed S2 system before expiry: %+v", b1.Situation.Systems)
	}
	*e.now += 2000
	direct, err := e.sit.Query(situation.Caller{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"}, situation.QueryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(direct.Systems) != 1 || !direct.Systems[0].Meta.Stale {
		t.Fatalf("direct query after TTL must mark trimmed system stale: %+v", direct.Systems)
	}
	b2, err := e.asm.Assemble(context.Background(), "r3-trim-2", caller, q)
	if err != nil {
		t.Fatal(err)
	}
	if b2.CacheHit {
		t.Fatalf("trimmed S2 row cached past TTL; bundle meta=%+v", b2.Situation.Systems)
	}
	if len(b2.Situation.Systems) != 1 || !b2.Situation.Systems[0].Meta.Trimmed || !b2.Situation.Systems[0].Meta.Stale {
		t.Fatalf("rebuilt trimmed snapshot must be stale after TTL: %+v", b2.Situation.Systems)
	}
}

func TestMS08R3CorrectionMetadataRedaction(t *testing.T) {
	e := newReworkEnv(t)
	now := *e.now
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r3-meta-sys", "system.registered", "", "S2", now, map[string]any{
		"system_id": "sys-meta-r3", "name": "R3_META_SYS", "dept_id": "it-ops", "owner": "R3_META_OWNER", "health": "healthy",
	}))
	owner := situation.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	if _, err := e.sit.Correct(owner, situation.CorrectionInput{
		Kind: "system", SystemID: "sys-meta-r3", Changes: map[string]any{"health": "degraded"},
		Actor: "R3_SECRET_ACTOR", DeptID: "R3_SECRET_DEPT", Reason: "R3_SECRET_REASON",
	}); err != nil {
		t.Fatalf("S2 authorized correction must succeed: %v", err)
	}
	corrs := r3Corrections(t, e)
	if len(corrs) != 1 {
		t.Fatalf("expected one correction, got %d", len(corrs))
	}
	rawCorr := mustJSON(t, corrs[0])
	for _, secret := range []string{"R3_SECRET_ACTOR", "R3_SECRET_DEPT", "R3_SECRET_REASON"} {
		if strings.Contains(rawCorr, secret) {
			t.Fatalf("situation_corrections leaked %q: %s", secret, rawCorr)
		}
	}
	if corrs[0].Actor != "redacted" || corrs[0].DeptID != "" || corrs[0].Reason != "redacted" {
		t.Fatalf("S2 correction metadata must be redacted: %+v", corrs[0])
	}
	audits, err := e.au.List(0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rec := range audits {
		if rec.EventType == "situation" && rec.Decision == "corrected" && strings.Contains(rec.Detail, "sys-meta-r3") {
			found = true
			if strings.Contains(rec.Detail, "R3_SECRET_REASON") {
				t.Fatalf("audit detail leaked S2 correction reason: %s", rec.Detail)
			}
		}
	}
	if !found {
		t.Fatalf("expected situation correction audit record")
	}
}
