package situation

import (
	"encoding/json"
	"fmt"
	"strings"

	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (s *Service) ApplyEvent(rec *store.EventRecord, ev *pb.Event) error {
	if ev == nil {
		return nil
	}
	if field := eventInvalidKey(ev, decodePayload(ev.Payload)); field != "" {
		s.rejectInvalidKey(ev, field)
		return nil
	}
	now := s.nowMs()
	return s.st.Update(func(tx *store.Tx) error {
		if err := s.applyEventTx(tx, ev, now); err != nil {
			return err
		}
		if err := legacySummaryTx(tx, ev); err != nil {
			return err
		}
		return bumpRevisionTx(tx)
	})
}

func (s *Service) ApplyBatch(evs []*pb.Event, nowMs int64) error {
	if nowMs <= 0 {
		nowMs = s.nowMs()
	}
	valid := make([]*pb.Event, 0, len(evs))
	for _, ev := range evs {
		if ev == nil {
			continue
		}
		if field := eventInvalidKey(ev, decodePayload(ev.Payload)); field != "" {
			s.rejectInvalidKey(ev, field)
			continue
		}
		valid = append(valid, ev)
	}
	if len(valid) == 0 {
		return nil
	}
	return s.st.Update(func(tx *store.Tx) error {
		for _, ev := range valid {
			if err := s.applyEventTx(tx, ev, nowMs); err != nil {
				return err
			}
		}
		return bumpRevisionTx(tx)
	})
}

func legacySummaryTx(tx *store.Tx, ev *pb.Event) error {
	entity := ev.EntityId
	if entity == "" {
		entity = ev.EventId
	}
	key := ev.Source + "/" + entity
	b := tx.Bucket([]byte(store.BSituation))
	var prev struct {
		EventCount int64 `json:"event_count"`
	}
	_, _ = store.GetJSON(b, key, &prev)
	payload := decodePayload(ev.Payload)
	sens := NormalizeSensitivity(ev.Sensitivity)
	marker := legacyDeptMarkerTx(tx, ev, payload, sens)
	summary := map[string]any{
		"source":          ev.Source,
		"entity_id":       entity,
		"last_event_type": ev.EventType,
		"last_cursor":     ev.Cursor,
		"last_priority":   ev.Priority.String(),
		"sensitivity":     sens,
		"last_seen_ms":    ev.OccurredAtMs,
		"event_count":     prev.EventCount + 1,
	}
	if strings.HasPrefix(marker, "h:") {
		summary["dept_hash"] = strings.TrimPrefix(marker, "h:")
	} else if marker != "" {
		summary["dept_id"] = marker
	}
	return store.PutJSON(b, key, summary)
}

func (s *Service) applyEventTx(tx *store.Tx, ev *pb.Event, nowMs int64) error {
	payload := decodePayload(ev.Payload)
	typ := strings.ToLower(strings.TrimSpace(ev.EventType))
	obj := strings.ToLower(strVal(payload["object"]))
	sens := NormalizeSensitivity(ev.Sensitivity)
	updatedAt := ev.OccurredAtMs
	if updatedAt <= 0 {
		updatedAt = nowMs
	}
	confidence := numVal(payload["confidence"], 0.9)
	if confidence < 0 || confidence > 1 {
		confidence = 0.9
	}
	ttl := int64Val(payload["ttl"], 0)
	if ttl <= 0 {
		ttl = s.sourceTTL(ev.Source)
	}
	if ttl <= 0 {
		ttl = 900_000
	}

	if strings.Contains(typ, "anomal") || obj == "anomaly" {
		return s.upsertAnomalyFromEventTx(tx, ev, payload, typ, sens, updatedAt, confidence, ttl)
	}
	if strings.Contains(typ, "edge") || strings.Contains(typ, "depend") || strings.Contains(typ, "link") || obj == "edge" ||
		(strVal(payload["from_ref"]) != "" && strVal(payload["to_ref"]) != "") {
		return s.upsertEdgeFromEventTx(tx, ev, payload, sens, updatedAt, confidence, ttl)
	}
	if strings.Contains(typ, "capabilit") || obj == "capability" ||
		(strings.Contains(typ, "system") && (payload["read"] != nil || payload["write"] != nil || payload["event_sources"] != nil)) {
		systemID := strVal(payload["system_id"])
		if systemID == "" {
			systemID = ev.Source
		}
		if err := s.ensureSystemTx(tx, systemID, ev, payload, sens, updatedAt, confidence, ttl); err != nil {
			return err
		}
		return s.upsertCapabilityFromEventTx(tx, systemID, ev, payload, sens, updatedAt, confidence, ttl)
	}
	if strings.HasPrefix(typ, "system.") || strings.Contains(typ, ".system.") || obj == "system" {
		systemID := strVal(payload["system_id"])
		if systemID == "" {
			systemID = ev.Source
		}
		return s.upsertSystemFromEventTx(tx, systemID, ev, payload, sens, updatedAt, confidence, ttl)
	}
	entityID := strings.TrimSpace(ev.EntityId)
	if entityID == "" {
		entityID = strVal(payload["entity_id"])
	}
	if entityID != "" {
		systemID := strVal(payload["system_id"])
		if systemID == "" {
			systemID = ev.Source
		}
		entityType := strVal(payload["entity_type"])
		if entityType == "" {
			entityType = ev.SchemaId
		}
		if entityType == "" {
			entityType = "entity"
		}
		if err := s.ensureSystemTx(tx, systemID, ev, map[string]any{"health": "unknown"}, sens, updatedAt, confidence, ttl); err != nil {
			return err
		}
		return s.upsertEntityFromEventTx(tx, systemID, entityType, entityID, ev, payload, sens, updatedAt, confidence, ttl)
	}
	return nil
}

func (s *Service) ensureSystemTx(tx *store.Tx, systemID string, ev *pb.Event, payload map[string]any, sens string, updatedAt int64, confidence float64, ttl int64) error {
	b := tx.Bucket([]byte(store.BSystems))
	var existing System
	found, err := store.GetJSON(b, SystemKey(systemID), &existing)
	if err != nil {
		return err
	}
	if found {
		if existing.Meta.Source == "" {
			existing.Meta.Source = ev.Source
		}
		return nil
	}
	sys := System{
		SystemID: systemID, Health: strVal(payload["health"]), Exists: true,
	}
	reviseMeta(&sys.Meta, ev.Source, updatedAt, sens, ttl, confidence)
	sanitizeSystem(&sys)
	return store.PutJSON(b, SystemKey(systemID), &sys)
}

func (s *Service) upsertSystemFromEventTx(tx *store.Tx, systemID string, ev *pb.Event, payload map[string]any, sens string, updatedAt int64, confidence float64, ttl int64) error {
	b := tx.Bucket([]byte(store.BSystems))
	var rec System
	found, err := store.GetJSON(b, SystemKey(systemID), &rec)
	if err != nil {
		return err
	}
	if !found {
		rec = System{SystemID: systemID, Health: "unknown"}
	}
	if v := strVal(payload["name"]); v != "" {
		rec.Name = v
	}
	if v := strVal(payload["dept_id"]); v != "" {
		rec.DeptID = v
	}
	if v := strVal(payload["owner"]); v != "" {
		rec.Owner = v
	}
	if v, ok := payload["access_levels"]; ok {
		rec.AccessLevels = strListVal(v)
	}
	if v := strVal(payload["touchpoint_id"]); v != "" {
		rec.TouchpointID = v
	} else if rec.TouchpointID == "" {
		rec.TouchpointID = ev.TouchpointId
	}
	if v := strVal(payload["capability_summary"]); v != "" {
		rec.CapabilitySummary = v
	}
	if v := strVal(payload["health"]); v != "" {
		rec.Health = v
	}
	if v := strVal(payload["status"]); v != "" && strVal(payload["health"]) == "" {
		rec.Health = v
	}
	rec.Exists = true
	reviseMeta(&rec.Meta, ev.Source, updatedAt, sens, ttl, confidence)
	sanitizeSystem(&rec)
	return store.PutJSON(b, SystemKey(systemID), &rec)
}

func (s *Service) upsertEntityFromEventTx(tx *store.Tx, systemID, entityType, entityID string, ev *pb.Event, payload map[string]any, sens string, updatedAt int64, confidence float64, ttl int64) error {
	b := tx.Bucket([]byte(store.BSitEntities))
	idx := tx.Bucket([]byte(store.BSitEntityIDX))
	key := EntityKey(systemID, entityType, entityID)
	var rec Entity
	found, err := store.GetJSON(b, key, &rec)
	if err != nil {
		return err
	}
	if !found {
		rec = Entity{EntityType: entityType, EntityID: entityID, SystemID: systemID, State: map[string]any{}}
	}
	label := strVal(payload["label"])
	if label == "" {
		label = strVal(payload["name"])
	}
	if label == "" {
		label = strVal(payload["title"])
	}
	if label != "" {
		rec.Label = label
	}
	state := extractEntityState(payload)
	merged := map[string]any{}
	for k, v := range rec.State {
		merged[k] = v
	}
	for k, v := range state {
		merged[k] = v
	}
	rec.State = merged
	health := strVal(payload["health"])
	if health == "" {
		health = entityHealthFromState(rec.State)
	}
	rec.Health = health
	reviseMeta(&rec.Meta, ev.Source, updatedAt, sens, ttl, confidence)
	sanitizeEntity(&rec)
	if err := store.PutJSON(b, key, &rec); err != nil {
		return err
	}
	return idx.Put([]byte(EntityIndexKey(entityID, systemID, entityType)), []byte(key))
}

func (s *Service) upsertAnomalyFromEventTx(tx *store.Tx, ev *pb.Event, payload map[string]any, typ, sens string, updatedAt int64, confidence float64, ttl int64) error {
	anomalyID := strVal(payload["anomaly_id"])
	if anomalyID == "" {
		if ev.EventId != "" {
			anomalyID = ev.EventId
		} else {
			anomalyID = fmt.Sprintf("anom-%d", updatedAt)
		}
	}
	entityRef := strVal(payload["entity_ref"])
	if entityRef == "" {
		entityRef = strings.TrimSpace(ev.EntityId)
	}
	if entityRef == "" {
		entityRef = strVal(payload["entity_id"])
	}
	status := strVal(payload["status"])
	if status == "" {
		status = "open"
	}
	severity := strVal(payload["severity"])
	if severity == "" && payload["severity"] != nil {
		severity = fmt.Sprintf("%v", payload["severity"])
	}
	if severity == "" {
		severity = "medium"
	}
	started := int64Val(payload["started_at"], updatedAt)
	b := tx.Bucket([]byte(store.BSitAnomalies))
	var rec Anomaly
	found, err := store.GetJSON(b, anomalyID, &rec)
	if err != nil {
		return err
	}
	if !found {
		rec = Anomaly{AnomalyID: anomalyID}
	}
	rec.EntityRef = entityRef
	rec.Severity = severity
	rec.StartedAt = started
	rec.Status = status
	rec.DeptID, rec.DeptHash = setDeptMarker(resolveDeptMarkerTx(tx, ev, payload, sens))
	reviseMeta(&rec.Meta, ev.Source, updatedAt, sens, ttl, confidence)
	sanitizeAnomaly(&rec)
	if err := store.PutJSON(b, anomalyID, &rec); err != nil {
		return err
	}
	if entityRef != "" {
		if err := s.refreshEntityAnomalyCountsTx(tx, entityRef, ev.Source); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) refreshEntityAnomalyCountsTx(tx *store.Tx, entityRef, source string) error {
	entBucket := tx.Bucket([]byte(store.BSitEntities))
	counter := countAnomaliesTx(tx)
	var updates []struct {
		key string
		rec Entity
	}
	if err := entBucket.ForEach(func(k, v []byte) error {
		var ent Entity
		if err := json.Unmarshal(v, &ent); err != nil {
			return nil
		}
		if source != "" && ent.Meta.Source != source && ent.EntityID != entityRef && ent.SystemID != entityRef {
			return nil
		}
		c := counter.countFor(ent.SystemID, ent.EntityType, ent.EntityID)
		if c == ent.AnomalyCount {
			return nil
		}
		ent.AnomalyCount = c
		if ent.State == nil {
			ent.State = map[string]any{}
		}
		ent.State["anomaly_count"] = c
		updates = append(updates, struct {
			key string
			rec Entity
		}{key: string(k), rec: ent})
		return nil
	}); err != nil {
		return err
	}
	for _, u := range updates {
		if err := store.PutJSON(entBucket, u.key, &u.rec); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) upsertEdgeFromEventTx(tx *store.Tx, ev *pb.Event, payload map[string]any, sens string, updatedAt int64, confidence float64, ttl int64) error {
	fromRef := strVal(payload["from_ref"])
	toRef := strVal(payload["to_ref"])
	if fromRef == "" {
		fromRef = strVal(payload["from"])
	}
	if toRef == "" {
		toRef = strVal(payload["to"])
	}
	if fromRef == "" || toRef == "" {
		return nil
	}
	typ := strVal(payload["type"])
	if typ == "" {
		typ = strVal(payload["edge_type"])
	}
	if typ == "" {
		typ = "depends_on"
	}
	key := edgeStorageKey(fromRef, toRef, typ, sens)
	b := tx.Bucket([]byte(store.BSitEdges))
	rev := tx.Bucket([]byte(store.BSitEdgeRev))
	var rec Edge
	found, err := store.GetJSON(b, key, &rec)
	if err != nil {
		return err
	}
	if !found {
		rec = Edge{FromRef: fromRef, ToRef: toRef, Type: typ}
	}
	if marker := resolveDeptMarkerTx(tx, ev, payload, sens); marker != "" {
		rec.DeptID, rec.DeptHash = setDeptMarker(marker)
	}
	reviseMeta(&rec.Meta, ev.Source, updatedAt, sens, ttl, confidence)
	sanitizeEdge(&rec)
	if err := store.PutJSON(b, key, &rec); err != nil {
		return err
	}
	return rev.Put([]byte(edgeRevStorageKey(toRef, fromRef, typ, sens)), []byte(key))
}

func (s *Service) upsertCapabilityFromEventTx(tx *store.Tx, systemID string, ev *pb.Event, payload map[string]any, sens string, updatedAt int64, confidence float64, ttl int64) error {
	b := tx.Bucket([]byte(store.BSitCaps))
	var rec CapabilityMatrix
	found, err := store.GetJSON(b, systemID, &rec)
	if err != nil {
		return err
	}
	if !found {
		rec = CapabilityMatrix{SystemID: systemID}
	}
	if v := strVal(payload["dept_id"]); v != "" {
		rec.DeptID = v
	}
	if v := strVal(payload["owner"]); v != "" {
		rec.Owner = v
	}
	if v, ok := payload["access_levels"]; ok {
		rec.AccessLevels = strListVal(v)
	}
	if v, ok := payload["read"]; ok {
		rec.Read = strListVal(v)
	}
	if v, ok := payload["write"]; ok {
		out := []CapabilityWrite{}
		switch tv := v.(type) {
		case []any:
			for _, item := range tv {
				if m, ok := item.(map[string]any); ok {
					out = append(out, CapabilityWrite{Tool: strVal(m["tool"]), SideEffect: strVal(m["side_effect"]), Approval: strVal(m["approval"])})
				} else if s := strVal(item); s != "" {
					out = append(out, CapabilityWrite{Tool: s})
				}
			}
		case []string:
			for _, s := range tv {
				out = append(out, CapabilityWrite{Tool: s})
			}
		}
		rec.Write = out
	}
	if v, ok := payload["event_sources"]; ok {
		rec.EventSources = strListVal(v)
	}
	if v := strVal(payload["sla"]); v != "" {
		rec.SLA = v
	}
	if v, ok := payload["limits"].(map[string]any); ok {
		limits := map[string]any{}
		for k, lv := range v {
			switch lv.(type) {
			case string, float64, bool, int, int64, json.Number:
				limits[k] = lv
			}
		}
		rec.Limits = limits
	}
	rec.SurveyedAt = int64Val(payload["surveyed_at"], rec.SurveyedAt)
	rec.ReviewAt = int64Val(payload["review_at"], rec.ReviewAt)
	if strings.TrimSpace(rec.DeptID) == "" && strings.TrimSpace(rec.DeptHash) == "" {
		if marker := systemMarkerTx(tx, systemID); marker != "" {
			rec.DeptID, rec.DeptHash = setDeptMarker(marker)
		}
	}
	reviseMeta(&rec.Meta, ev.Source, updatedAt, sens, ttl, confidence)
	sanitizeCapability(&rec)
	return store.PutJSON(b, systemID, &rec)
}
