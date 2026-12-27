package situation

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func sitBE64(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

func getRevisionTx(tx *store.Tx) uint64 {
	b := tx.Bucket([]byte(store.BSitMeta))
	if b == nil {
		return 0
	}
	return store.DecodeBE64(b.Get([]byte("revision")))
}

func bumpRevisionTx(tx *store.Tx) error {
	b := tx.Bucket([]byte(store.BSitMeta))
	rev := store.DecodeBE64(b.Get([]byte("revision"))) + 1
	return b.Put([]byte("revision"), sitBE64(rev))
}

func (s *Service) Revision() uint64 {
	var rev uint64
	_ = s.st.View(func(tx *store.Tx) error {
		rev = getRevisionTx(tx)
		return nil
	})
	return rev
}

func (s *Service) Counts() map[string]int {
	out := map[string]int{
		"systems": 0, "entities": 0, "anomalies": 0, "edges": 0, "capabilities": 0, "corrections": 0,
	}
	_ = s.st.View(func(tx *store.Tx) error {
		out["systems"] = tx.Bucket([]byte(store.BSystems)).Stats().KeyN
		out["entities"] = tx.Bucket([]byte(store.BSitEntities)).Stats().KeyN
		out["anomalies"] = tx.Bucket([]byte(store.BSitAnomalies)).Stats().KeyN
		out["edges"] = tx.Bucket([]byte(store.BSitEdges)).Stats().KeyN
		out["capabilities"] = tx.Bucket([]byte(store.BSitCaps)).Stats().KeyN
		out["corrections"] = tx.Bucket([]byte(store.BSitCorrections)).Stats().KeyN
		return nil
	})
	out["invalid_keys"] = int(s.InvalidKeyCount())
	return out
}

func strVal(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case float64:
		return fmt.Sprintf("%g", t)
	case int:
		return fmt.Sprintf("%d", t)
	case int64:
		return fmt.Sprintf("%d", t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func numVal(v any, def float64) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return f
		}
	case string:
		var f float64
		if _, err := fmt.Sscanf(strings.TrimSpace(t), "%f", &f); err == nil {
			return f
		}
	}
	return def
}

func int64Val(v any, def int64) int64 {
	n := numVal(v, float64(def))
	return int64(n)
}

func strListVal(v any) []string {
	out := []string{}
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			if s := strVal(x); s != "" {
				out = append(out, s)
			}
		}
	case []string:
		for _, x := range t {
			if s := strings.TrimSpace(x); s != "" {
				out = append(out, s)
			}
		}
	case string:
		for _, x := range strings.Split(t, ",") {
			if s := strings.TrimSpace(x); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func mapVal(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func decodePayload(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func systemMarkerTx(tx *store.Tx, systemID string) string {
	systemID = strings.TrimSpace(systemID)
	if systemID == "" {
		return ""
	}
	var rec System
	found, err := store.GetJSON(tx.Bucket([]byte(store.BSystems)), SystemKey(systemID), &rec)
	if err != nil || !found {
		return ""
	}
	return combineDeptMarker(rec.DeptID, rec.DeptHash)
}

func entityMarkerTx(tx *store.Tx, entityID string) string {
	entityID = strings.TrimSpace(entityID)
	if entityID == "" {
		return ""
	}
	idx := tx.Bucket([]byte(store.BSitEntityIDX))
	prefix := []byte(entityID + "\x00")
	c := idx.Cursor()
	for k, v := c.Seek(prefix); k != nil && strings.HasPrefix(string(k), string(prefix)); k, v = c.Next() {
		parts := strings.SplitN(string(v), "|", 2)
		if len(parts) == 2 {
			if marker := systemMarkerTx(tx, parts[0]); marker != "" {
				return marker
			}
		}
	}
	return ""
}

func refMarkerTx(tx *store.Tx, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if marker := systemMarkerTx(tx, ref); marker != "" {
		return marker
	}
	if parts := strings.Split(ref, "|"); len(parts) >= 2 {
		if marker := systemMarkerTx(tx, parts[0]); marker != "" {
			return marker
		}
	}
	if marker := entityMarkerTx(tx, ref); marker != "" {
		return marker
	}
	if idx := strings.LastIndex(ref, ":"); idx >= 0 && idx+1 < len(ref) {
		if marker := entityMarkerTx(tx, ref[idx+1:]); marker != "" {
			return marker
		}
	}
	return ""
}

func setDeptMarker(marker string) (string, string) {
	marker = strings.TrimSpace(marker)
	if strings.HasPrefix(marker, "h:") {
		return "", strings.TrimPrefix(marker, "h:")
	}
	return marker, ""
}

func resolveDeptMarkerTx(tx *store.Tx, ev *pb.Event, payload map[string]any, sens string) string {
	marker := ""
	if sys := strVal(payload["system_id"]); sys != "" {
		marker = systemMarkerTx(tx, sys)
	}
	if marker == "" {
		for _, ref := range []string{strVal(payload["entity_ref"]), strVal(payload["from_ref"]), strVal(payload["to_ref"]), strVal(payload["entity_id"])} {
			if m := refMarkerTx(tx, ref); m != "" {
				marker = m
				break
			}
		}
	}
	if marker == "" && ev != nil {
		if m := refMarkerTx(tx, ev.EntityId); m != "" {
			marker = m
		}
	}
	if marker == "" {
		if dept := strVal(payload["dept_id"]); dept != "" {
			if SensitivityRank(sens) >= 2 {
				return "h:" + hashAnyValue(dept)
			}
			return dept
		}
	}
	if marker != "" && SensitivityRank(sens) >= 2 && !strings.HasPrefix(marker, "h:") {
		return "h:" + hashAnyValue(marker)
	}
	return marker
}

func legacyDeptMarkerTx(tx *store.Tx, ev *pb.Event, payload map[string]any, sens string) string {
	return resolveDeptMarkerTx(tx, ev, payload, sens)
}

func entityHealthFromState(state map[string]any) string {
	if state == nil {
		return "unknown"
	}
	for _, k := range []string{"health", "status", "state"} {
		if v, ok := state[k]; ok {
			if s := strVal(v); s != "" {
				return s
			}
		}
	}
	return "unknown"
}

func extractEntityState(payload map[string]any) map[string]any {
	out := map[string]any{}
	allowed := []string{"status", "state", "health", "severity", "level", "service", "title", "ticket_id", "alert_id", "count", "anomaly_count"}
	for _, k := range allowed {
		if v, ok := payload[k]; ok {
			switch v.(type) {
			case string, float64, bool, int, int64, json.Number:
				out[k] = v
			}
		}
	}
	if nested, ok := payload["state"].(map[string]any); ok {
		for _, k := range allowed {
			if v, ok := nested[k]; ok {
				switch v.(type) {
				case string, float64, bool, int, int64, json.Number:
					out[k] = v
				}
			}
		}
	}
	return out
}

func sanitizeSystem(v *System) {
	v.Meta.Sensitivity = NormalizeSensitivity(v.Meta.Sensitivity)
	v.Meta.Trimmed = false
	v.Exists = true
	v.Health = defaultHealth(v.Health)
	if SensitivityRank(v.Meta.Sensitivity) >= 2 {
		if dept := strings.TrimSpace(v.DeptID); dept != "" {
			v.DeptHash = hashAnyValue(dept)
		}
		v.Name = ""
		v.DeptID = ""
		v.Owner = ""
		v.AccessLevels = nil
		v.CapabilitySummary = ""
		v.TouchpointID = ""
	} else if strings.TrimSpace(v.DeptID) != "" {
		v.DeptHash = ""
	}
}

func sanitizeEntity(v *Entity) {
	v.Meta.Sensitivity = NormalizeSensitivity(v.Meta.Sensitivity)
	v.Meta.Trimmed = false
	v.Exists = true
	label, state, health := summarizeForStorage(&v.Meta, v.Label, v.State, v.Health)
	v.Label = label
	v.State = state
	v.Health = health
	if _, ok := v.State["anomaly_count"]; !ok {
		v.State["anomaly_count"] = v.AnomalyCount
	}
}

func sanitizeAnomaly(v *Anomaly) {
	v.Meta.Sensitivity = NormalizeSensitivity(v.Meta.Sensitivity)
	v.Meta.Trimmed = false
	status := strings.TrimSpace(v.Status)
	if status != "" {
		v.Active = !(strings.EqualFold(status, "resolved") || strings.EqualFold(status, "closed"))
	}
	if SensitivityRank(v.Meta.Sensitivity) >= 2 {
		if ref := strings.TrimSpace(v.EntityRef); ref != "" {
			v.RefHash = hashAnyValue(ref)
		}
		if dept := strings.TrimSpace(v.DeptID); dept != "" {
			v.DeptHash = hashAnyValue(dept)
		}
		v.EntityRef = ""
		v.Severity = ""
		v.Status = ""
		v.DeptID = ""
	} else {
		if v.Status == "" {
			v.Status = "open"
		}
		v.RefHash = ""
		if strings.TrimSpace(v.DeptID) != "" {
			v.DeptHash = ""
		}
	}
}

func sanitizeEdge(v *Edge) {
	v.Meta.Sensitivity = NormalizeSensitivity(v.Meta.Sensitivity)
	v.Meta.Trimmed = false
	if SensitivityRank(v.Meta.Sensitivity) >= 2 {
		if dept := strings.TrimSpace(v.DeptID); dept != "" {
			v.DeptHash = hashAnyValue(dept)
		}
		v.FromRef = ""
		v.ToRef = ""
		v.Type = ""
		v.DeptID = ""
	} else {
		if v.Type == "" {
			v.Type = "depends_on"
		}
		if strings.TrimSpace(v.DeptID) != "" {
			v.DeptHash = ""
		}
	}
}

func sanitizeCapability(v *CapabilityMatrix) {
	v.Meta.Sensitivity = NormalizeSensitivity(v.Meta.Sensitivity)
	v.Meta.Trimmed = false
	if SensitivityRank(v.Meta.Sensitivity) >= 2 {
		if dept := strings.TrimSpace(v.DeptID); dept != "" {
			v.DeptHash = hashAnyValue(dept)
		}
		v.DeptID = ""
		v.Owner = ""
		v.AccessLevels = nil
		v.Read = nil
		v.Write = nil
		v.EventSources = nil
		v.SLA = ""
		v.Limits = nil
	} else if strings.TrimSpace(v.DeptID) != "" {
		v.DeptHash = ""
	}
}

func rawKeyString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return strVal(v)
}

func eventInvalidKey(ev *pb.Event, payload map[string]any) string {
	checks := []struct {
		name  string
		value string
	}{
		{"source", ev.Source},
		{"event_id", ev.EventId},
		{"entity_id", ev.EntityId},
		{"payload.system_id", rawKeyString(payload["system_id"])},
		{"payload.entity_id", rawKeyString(payload["entity_id"])},
		{"payload.entity_ref", rawKeyString(payload["entity_ref"])},
		{"payload.anomaly_id", rawKeyString(payload["anomaly_id"])},
		{"payload.from_ref", rawKeyString(payload["from_ref"])},
		{"payload.to_ref", rawKeyString(payload["to_ref"])},
		{"payload.type", rawKeyString(payload["type"])},
		{"payload.edge_type", rawKeyString(payload["edge_type"])},
		{"payload.entity_type", rawKeyString(payload["entity_type"])},
		{"payload.dept_id", rawKeyString(payload["dept_id"])},
	}
	for _, c := range checks {
		if c.value != "" && !config.IsRefValue(c.value) {
			return c.name
		}
	}
	return ""
}

func (s *Service) rejectInvalidKey(ev *pb.Event, field string) {
	s.bumpInvalidKey()
	if s.au == nil {
		return
	}
	_, _ = s.au.Append(audit.Record{
		EventType: audit.TypeSituation, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: ev.TouchpointId,
		Decision: "event_rejected_invalid_key", TraceID: ev.TraceId,
		Detail: "field=" + field + " invalid_identifier",
	})
}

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

func (s *Service) MarkStale(nowMs int64) (int, error) {
	if nowMs <= 0 {
		nowMs = s.nowMs()
	}
	changed := 0
	err := s.st.Update(func(tx *store.Tx) error {
		for _, name := range []string{store.BSystems, store.BSitEntities, store.BSitAnomalies, store.BSitEdges, store.BSitCaps} {
			b := tx.Bucket([]byte(name))
			type pendingUpdate struct {
				key string
				raw []byte
			}
			var pending []pendingUpdate
			if err := b.ForEach(func(k, v []byte) error {
				var meta struct {
					Stale bool  `json:"stale"`
					TTLAt int64 `json:"ttl_at"`
					TTL   int64 `json:"ttl"`
				}
				if err := json.Unmarshal(v, &meta); err != nil {
					return nil
				}
				if meta.Stale || meta.TTLAt <= 0 || meta.TTLAt > nowMs {
					return nil
				}
				var m map[string]any
				if err := json.Unmarshal(v, &m); err != nil {
					return nil
				}
				m["stale"] = true
				raw, err := json.Marshal(m)
				if err != nil {
					return err
				}
				pending = append(pending, pendingUpdate{key: string(k), raw: raw})
				return nil
			}); err != nil {
				return err
			}
			for _, u := range pending {
				if err := b.Put([]byte(u.key), u.raw); err != nil {
					return err
				}
			}
			changed += len(pending)
		}
		if changed > 0 {
			return bumpRevisionTx(tx)
		}
		return nil
	})
	return changed, err
}

func (s *Service) Reconcile(snap SourceSnapshot) (ReconcileResult, error) {
	res := ReconcileResult{Source: snap.Source}
	if strings.TrimSpace(snap.Source) == "" {
		return res, fmt.Errorf("%w: source is required", ErrInvalid)
	}
	now := s.nowMs()
	if snap.ObservedAt <= 0 {
		snap.ObservedAt = now
	}
	conf := snap.Confidence
	if conf <= 0 {
		conf = 0.9
	}
	ttl := s.sourceTTL(snap.Source)
	if sc := s.sourceConfig(snap.Source); sc != nil {
		if !snap.AuthoritativeEntities && sc.AuthoritativeEntities {
			snap.AuthoritativeEntities = true
		}
		if !snap.AuthoritativeSystems && sc.AuthoritativeSystems {
			snap.AuthoritativeSystems = true
		}
		if !snap.AuthoritativeEdges && sc.AuthoritativeEdges {
			snap.AuthoritativeEdges = true
		}
	}
	err := s.st.Update(func(tx *store.Tx) error {
		seenSystems := map[string]bool{}
		seenEntities := map[string]bool{}
		seenEdges := map[string]bool{}
		seenAnomalies := map[string]bool{}

		sysBucket := tx.Bucket([]byte(store.BSystems))
		for i := range snap.Systems {
			rec := snap.Systems[i]
			if rec.SystemID == "" {
				continue
			}
			seenSystems[rec.SystemID] = true
			var old System
			found, err := store.GetJSON(sysBucket, SystemKey(rec.SystemID), &old)
			if err != nil {
				return err
			}
			if !found {
				rec.Exists = true
				if rec.Health == "" {
					rec.Health = "unknown"
				}
				reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
				sanitizeSystem(&rec)
				if err := store.PutJSON(sysBucket, SystemKey(rec.SystemID), &rec); err != nil {
					return err
				}
				res.Upserted++
				continue
			}
			if systemFP(old) != systemFP(rec) {
				res.DriftFixed++
			}
			if rec.Name == "" {
				rec.Name = old.Name
			}
			if rec.DeptID == "" && rec.DeptHash == "" {
				rec.DeptID = old.DeptID
				rec.DeptHash = old.DeptHash
			}
			if rec.Owner == "" {
				rec.Owner = old.Owner
			}
			if rec.AccessLevels == nil {
				rec.AccessLevels = old.AccessLevels
			}
			if rec.TouchpointID == "" {
				rec.TouchpointID = old.TouchpointID
			}
			if rec.CapabilitySummary == "" {
				rec.CapabilitySummary = old.CapabilitySummary
			}
			if rec.Health == "" {
				rec.Health = old.Health
			}
			if rec.Meta.Sensitivity == "" {
				rec.Meta.Sensitivity = old.Meta.Sensitivity
			}
			rec.Exists = true
			reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
			sanitizeSystem(&rec)
			if err := store.PutJSON(sysBucket, SystemKey(rec.SystemID), &rec); err != nil {
				return err
			}
			res.Upserted++
		}

		entBucket := tx.Bucket([]byte(store.BSitEntities))
		idxBucket := tx.Bucket([]byte(store.BSitEntityIDX))
		for i := range snap.Entities {
			rec := snap.Entities[i]
			if rec.EntityID == "" {
				continue
			}
			if rec.EntityType == "" {
				rec.EntityType = "entity"
			}
			if rec.SystemID == "" {
				rec.SystemID = snap.Source
			}
			key := EntityKey(rec.SystemID, rec.EntityType, rec.EntityID)
			seenEntities[key] = true
			var old Entity
			found, err := store.GetJSON(entBucket, key, &old)
			if err != nil {
				return err
			}
			if !found {
				rec.Exists = true
				reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
				sanitizeEntity(&rec)
				if err := store.PutJSON(entBucket, key, &rec); err != nil {
					return err
				}
				if err := idxBucket.Put([]byte(EntityIndexKey(rec.EntityID, rec.SystemID, rec.EntityType)), []byte(key)); err != nil {
					return err
				}
				res.Upserted++
				continue
			}
			if entityFP(old) != entityFP(rec) {
				res.DriftFixed++
			}
			if rec.Label == "" {
				rec.Label = old.Label
			}
			if rec.State == nil {
				rec.State = old.State
			}
			if rec.Health == "" {
				rec.Health = old.Health
			}
			if rec.AnomalyCount == 0 {
				rec.AnomalyCount = old.AnomalyCount
			}
			if rec.Meta.Sensitivity == "" {
				rec.Meta.Sensitivity = old.Meta.Sensitivity
			}
			rec.Exists = true
			reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
			sanitizeEntity(&rec)
			if err := store.PutJSON(entBucket, key, &rec); err != nil {
				return err
			}
			if err := idxBucket.Put([]byte(EntityIndexKey(rec.EntityID, rec.SystemID, rec.EntityType)), []byte(key)); err != nil {
				return err
			}
			res.Upserted++
		}

		anomBucket := tx.Bucket([]byte(store.BSitAnomalies))
		for i := range snap.Anomalies {
			rec := snap.Anomalies[i]
			if rec.AnomalyID == "" {
				continue
			}
			if strings.TrimSpace(rec.DeptID) == "" && strings.TrimSpace(rec.DeptHash) == "" {
				if marker := refMarkerTx(tx, rec.EntityRef); marker != "" {
					rec.DeptID, rec.DeptHash = setDeptMarker(marker)
				}
			}
			seenAnomalies[rec.AnomalyID] = true
			var old Anomaly
			found, err := store.GetJSON(anomBucket, rec.AnomalyID, &old)
			if err != nil {
				return err
			}
			if !found {
				reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
				sanitizeAnomaly(&rec)
				if err := store.PutJSON(anomBucket, rec.AnomalyID, &rec); err != nil {
					return err
				}
				res.Upserted++
				continue
			}
			if anomalyFP(old) != anomalyFP(rec) {
				res.DriftFixed++
			}
			if rec.EntityRef == "" {
				rec.EntityRef = old.EntityRef
			}
			if rec.DeptID == "" && rec.DeptHash == "" {
				rec.DeptID = old.DeptID
				rec.DeptHash = old.DeptHash
			}
			if rec.RefHash == "" {
				rec.RefHash = old.RefHash
			}
			if rec.Status == "" && !rec.Active {
				rec.Active = old.Active
			}
			if rec.Status == "" {
				rec.Status = old.Status
			}
			if rec.Severity == "" {
				rec.Severity = old.Severity
			}
			if rec.StartedAt == 0 {
				rec.StartedAt = old.StartedAt
			}
			if rec.Meta.Sensitivity == "" {
				rec.Meta.Sensitivity = old.Meta.Sensitivity
			}
			reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
			sanitizeAnomaly(&rec)
			if err := store.PutJSON(anomBucket, rec.AnomalyID, &rec); err != nil {
				return err
			}
			res.Upserted++
		}

		edgeBucket := tx.Bucket([]byte(store.BSitEdges))
		revBucket := tx.Bucket([]byte(store.BSitEdgeRev))
		for i := range snap.Edges {
			rec := snap.Edges[i]
			if rec.FromRef == "" || rec.ToRef == "" {
				continue
			}
			if rec.Type == "" {
				rec.Type = "depends_on"
			}
			if strings.TrimSpace(rec.DeptID) == "" && strings.TrimSpace(rec.DeptHash) == "" {
				marker := refMarkerTx(tx, rec.FromRef)
				if marker == "" {
					marker = refMarkerTx(tx, rec.ToRef)
				}
				if marker != "" {
					rec.DeptID, rec.DeptHash = setDeptMarker(marker)
				}
			}
			key := edgeStorageKey(rec.FromRef, rec.ToRef, rec.Type, rec.Meta.Sensitivity)
			seenEdges[key] = true
			var old Edge
			found, err := store.GetJSON(edgeBucket, key, &old)
			if err != nil {
				return err
			}
			if !found {
				reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
				sanitizeEdge(&rec)
				if err := store.PutJSON(edgeBucket, key, &rec); err != nil {
					return err
				}
				if err := revBucket.Put([]byte(edgeRevStorageKey(rec.ToRef, rec.FromRef, rec.Type, rec.Meta.Sensitivity)), []byte(key)); err != nil {
					return err
				}
				res.Upserted++
				continue
			}
			if edgeFP(old) != edgeFP(rec) {
				res.DriftFixed++
			}
			if rec.DeptID == "" && rec.DeptHash == "" {
				rec.DeptID = old.DeptID
				rec.DeptHash = old.DeptHash
			}
			if rec.Meta.Sensitivity == "" {
				rec.Meta.Sensitivity = old.Meta.Sensitivity
			}
			reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
			sanitizeEdge(&rec)
			if err := store.PutJSON(edgeBucket, key, &rec); err != nil {
				return err
			}
			res.Upserted++
		}

		capBucket := tx.Bucket([]byte(store.BSitCaps))
		for i := range snap.Capabilities {
			rec := snap.Capabilities[i]
			if rec.SystemID == "" {
				continue
			}
			if strings.TrimSpace(rec.DeptID) == "" && strings.TrimSpace(rec.DeptHash) == "" {
				if marker := systemMarkerTx(tx, rec.SystemID); marker != "" {
					rec.DeptID, rec.DeptHash = setDeptMarker(marker)
				}
			}
			var old CapabilityMatrix
			found, err := store.GetJSON(capBucket, rec.SystemID, &old)
			if err != nil {
				return err
			}
			if !found {
				reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
				sanitizeCapability(&rec)
				if err := store.PutJSON(capBucket, rec.SystemID, &rec); err != nil {
					return err
				}
				res.Upserted++
				continue
			}
			if capabilityFP(old) != capabilityFP(rec) {
				res.DriftFixed++
			}
			if rec.DeptID == "" && rec.DeptHash == "" {
				rec.DeptID = old.DeptID
				rec.DeptHash = old.DeptHash
			}
			if rec.Meta.Sensitivity == "" {
				rec.Meta.Sensitivity = old.Meta.Sensitivity
			}
			reviseMeta(&rec.Meta, snap.Source, snap.ObservedAt, rec.Meta.Sensitivity, ttl, conf)
			sanitizeCapability(&rec)
			if err := store.PutJSON(capBucket, rec.SystemID, &rec); err != nil {
				return err
			}
			res.Upserted++
		}

		if snap.AuthoritativeSystems {
			if err := s.markMissingStaleTx(tx, sysBucket, snap.Source, seenSystems, snap.ObservedAt, &res); err != nil {
				return err
			}
		}
		if snap.AuthoritativeEntities {
			if err := s.markMissingStaleTx(tx, entBucket, snap.Source, seenEntities, snap.ObservedAt, &res); err != nil {
				return err
			}
		}
		if snap.AuthoritativeAnomalies {
			if err := s.markMissingStaleTx(tx, anomBucket, snap.Source, seenAnomalies, snap.ObservedAt, &res); err != nil {
				return err
			}
		}
		if snap.AuthoritativeEdges {
			if err := s.markMissingStaleTx(tx, edgeBucket, snap.Source, seenEdges, snap.ObservedAt, &res); err != nil {
				return err
			}
		}
		if res.Upserted+res.DriftFixed+res.StaleMarked > 0 {
			if err := bumpRevisionTx(tx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	if res.Upserted+res.DriftFixed+res.StaleMarked > 0 && s.au != nil {
		_, _ = s.au.Append(audit.Record{
			EventType: audit.TypeSituation, RequesterID: "system:reconcile",
			Principal: &audit.Principal{UserID: "system:reconcile", AgentID: "situation-reconcile"},
			Decision:  "reconciled",
			Detail:    fmt.Sprintf("source=%s upserted=%d drift_fixed=%d stale_marked=%d", snap.Source, res.Upserted, res.DriftFixed, res.StaleMarked),
		})
	}
	return res, nil
}

func (s *Service) markMissingStaleTx(tx *store.Tx, b *store.Bucket, source string, seen map[string]bool, nowMs int64, res *ReconcileResult) error {
	var updates []struct {
		key string
		raw []byte
	}
	if err := b.ForEach(func(k, v []byte) error {
		if seen[string(k)] {
			return nil
		}
		var m map[string]any
		if err := json.Unmarshal(v, &m); err != nil {
			return nil
		}
		if strVal(m["source"]) != source {
			return nil
		}
		if st, _ := m["stale"].(bool); st {
			return nil
		}
		m["stale"] = true
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		updates = append(updates, struct {
			key string
			raw []byte
		}{key: string(k), raw: raw})
		return nil
	}); err != nil {
		return err
	}
	for _, u := range updates {
		if err := b.Put([]byte(u.key), u.raw); err != nil {
			return err
		}
		res.StaleMarked++
	}
	return nil
}

func (s *Service) Maintain(nowMs int64, snapshots map[string]SourceSnapshot) []ReconcileResult {
	if nowMs <= 0 {
		nowMs = s.nowMs()
	}
	_, _ = s.MarkStale(nowMs)
	sources := make([]string, 0, len(snapshots))
	for src := range snapshots {
		sources = append(sources, src)
	}
	sort.Strings(sources)
	out := make([]ReconcileResult, 0, len(sources))
	for _, src := range sources {
		snap := snapshots[src]
		if snap.Source == "" {
			snap.Source = src
		}
		interval := s.sourceInterval(src)
		last := s.lastReconcile(src)
		if last > 0 && nowMs-last < interval {
			continue
		}
		res, err := s.Reconcile(snap)
		if err == nil {
			_ = s.st.Update(func(tx *store.Tx) error {
				return tx.Bucket([]byte(store.BSitMeta)).Put([]byte("last_reconcile:"+src), sitBE64(uint64(nowMs)))
			})
			out = append(out, res)
		}
	}
	return out
}

func (s *Service) lastReconcile(source string) int64 {
	var last int64
	_ = s.st.View(func(tx *store.Tx) error {
		last = int64(store.DecodeBE64(tx.Bucket([]byte(store.BSitMeta)).Get([]byte("last_reconcile:" + source))))
		return nil
	})
	return last
}

func systemFP(v System) string {
	c := v
	c.Meta.Source = ""
	c.Meta.UpdatedAt = 0
	c.Meta.TTL = 0
	c.Meta.TTLAt = 0
	c.Meta.Stale = false
	c.Meta.Trimmed = false
	c.Meta.Confidence = 0
	return hashAnyValue(c)
}

func entityFP(v Entity) string {
	c := v
	c.Meta.Source = ""
	c.Meta.UpdatedAt = 0
	c.Meta.TTL = 0
	c.Meta.TTLAt = 0
	c.Meta.Stale = false
	c.Meta.Trimmed = false
	c.Meta.Confidence = 0
	return hashAnyValue(c)
}

func anomalyFP(v Anomaly) string {
	c := v
	c.Meta.Source = ""
	c.Meta.UpdatedAt = 0
	c.Meta.TTL = 0
	c.Meta.TTLAt = 0
	c.Meta.Stale = false
	c.Meta.Trimmed = false
	c.Meta.Confidence = 0
	return hashAnyValue(c)
}

func edgeFP(v Edge) string {
	c := v
	c.Meta.Source = ""
	c.Meta.UpdatedAt = 0
	c.Meta.TTL = 0
	c.Meta.TTLAt = 0
	c.Meta.Stale = false
	c.Meta.Trimmed = false
	c.Meta.Confidence = 0
	return hashAnyValue(c)
}

func capabilityFP(v CapabilityMatrix) string {
	c := v
	c.Meta.Source = ""
	c.Meta.UpdatedAt = 0
	c.Meta.TTL = 0
	c.Meta.TTLAt = 0
	c.Meta.Stale = false
	c.Meta.Trimmed = false
	c.Meta.Confidence = 0
	return hashAnyValue(c)
}

func (s *Service) CorrectionKey(in CorrectionInput) string {
	if strings.TrimSpace(in.Key) != "" {
		return strings.TrimSpace(in.Key)
	}
	switch in.Kind {
	case KindSystem:
		return SystemKey(in.SystemID)
	case KindEntity:
		return EntityKey(in.SystemID, in.EntityType, in.EntityID)
	case KindAnomaly:
		return in.AnomalyID
	case KindEdge:
		return EdgeKey(in.FromRef, in.ToRef, in.EdgeType)
	case KindCapability:
		return in.SystemID
	}
	return ""
}

func validateCorrectionChanges(kind string, changes map[string]any) (map[string]any, error) {
	if len(changes) == 0 {
		return nil, fmt.Errorf("%w: changes are required", ErrInvalid)
	}
	allowed := map[string]bool{}
	switch kind {
	case KindSystem:
		for _, k := range []string{"name", "owner", "access_levels", "touchpoint_id", "capability_summary", "health", "confidence", "ttl"} {
			allowed[k] = true
		}
	case KindEntity:
		for _, k := range []string{"label", "health", "state", "anomaly_count", "confidence", "ttl"} {
			allowed[k] = true
		}
	case KindAnomaly:
		for _, k := range []string{"severity", "status", "started_at", "entity_ref", "confidence", "ttl"} {
			allowed[k] = true
		}
	case KindEdge:
		for _, k := range []string{"confidence", "ttl"} {
			allowed[k] = true
		}
	case KindCapability:
		for _, k := range []string{"owner", "access_levels", "read", "write", "event_sources", "sla", "limits", "surveyed_at", "review_at", "confidence", "ttl"} {
			allowed[k] = true
		}
	default:
		return nil, fmt.Errorf("%w: unknown kind %q", ErrInvalid, kind)
	}
	out := map[string]any{}
	for k, v := range changes {
		kl := strings.ToLower(k)
		if strings.Contains(kl, "payload") || strings.Contains(kl, "detail") || strings.Contains(kl, "secret") {
			return nil, fmt.Errorf("%w: field %q is not allowed in situation store", ErrInvalid, k)
		}
		if !allowed[k] {
			return nil, fmt.Errorf("%w: field %q not allowed for %s", ErrInvalid, k, kind)
		}
		if k == "state" {
			m, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%w: state must be an object", ErrInvalid)
			}
			clean := map[string]any{}
			for sk, sv := range m {
				switch sv.(type) {
				case string, float64, bool, int, int64, json.Number:
					clean[sk] = sv
				default:
					return nil, fmt.Errorf("%w: state field %q must be scalar", ErrInvalid, sk)
				}
			}
			out[k] = clean
			continue
		}
		out[k] = v
	}
	return out, nil
}

func sanitizeCorrectionChanges(kind string, changes map[string]any, sensitivity string) map[string]any {
	rank := SensitivityRank(NormalizeSensitivity(sensitivity))
	out := map[string]any{}
	for k, v := range changes {
		out[k] = v
	}
	switch kind {
	case KindSystem:
		if rank >= 2 {
			for _, k := range []string{"name", "dept_id", "owner", "access_levels", "touchpoint_id", "capability_summary"} {
				delete(out, k)
			}
		}
	case KindEntity:
		if rank >= 2 {
			delete(out, "label")
		}
		if v, ok := out["state"].(map[string]any); ok {
			clean := map[string]any{}
			for sk, sv := range v {
				if rank >= 2 {
					if sk != "exists" && sk != "health" && sk != "anomaly_count" {
						continue
					}
				} else if !allowedStateKeys[sk] {
					continue
				}
				switch sv.(type) {
				case string, float64, bool, int, int64, json.Number:
					clean[sk] = sv
				}
			}
			if len(clean) == 0 {
				delete(out, "state")
			} else {
				out["state"] = clean
			}
		}
	case KindAnomaly:
		if rank >= 2 {
			delete(out, "severity")
			delete(out, "status")
			delete(out, "entity_ref")
		}
	case KindCapability:
		if rank >= 2 {
			for _, k := range []string{"dept_id", "owner", "access_levels", "read", "write", "event_sources", "sla", "limits"} {
				delete(out, k)
			}
		}
	}
	return out
}

func validSensitivityLiteral(v string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0":
		return "S0", true
	case "S1":
		return "S1", true
	case "S2":
		return "S2", true
	case "S3":
		return "S3", true
	default:
		return "", false
	}
}

func (s *Service) Correct(caller Caller, in CorrectionInput) (CorrectionRecord, error) {
	var out CorrectionRecord
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	key := s.CorrectionKey(in)
	if key == "" {
		return out, fmt.Errorf("%w: target key is required", ErrInvalid)
	}
	if !config.IsRefValue(key) {
		return out, fmt.Errorf("%w: target key must be an identifier", ErrInvalid)
	}
	for k := range in.Changes {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "sensitivity" || kl == "dept_id" {
			return out, fmt.Errorf("%w: correction cannot change %s", ErrForbidden, kl)
		}
	}
	rawChanges, err := validateCorrectionChanges(in.Kind, in.Changes)
	if err != nil {
		return out, err
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = caller.Subject
	}
	if actor == "" {
		actor = "operator"
	}
	dept := in.DeptID
	if dept == "" {
		dept = caller.DeptID
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "manual correction"
	}
	var baseHash, resolvedKey, baseSens string
	var baseUpdatedAt int64
	var lastCorrAt uint64
	var corr CorrectionRecord
	err = s.st.View(func(tx *store.Tx) error {
		rk, raw, err := loadBaseRawResolved(tx, in.Kind, key)
		if err != nil {
			return err
		}
		if raw == nil {
			return ErrUnknownTarget
		}
		resolvedKey = rk
		baseHash = hashAnyValue(json.RawMessage(raw))
		var probe struct {
			UpdatedAt   int64  `json:"updated_at"`
			Sensitivity string `json:"sensitivity"`
			DeptID      string `json:"dept_id"`
			DeptHash    string `json:"dept_hash"`
			SystemID    string `json:"system_id"`
			EntityRef   string `json:"entity_ref"`
			FromRef     string `json:"from_ref"`
			ToRef       string `json:"to_ref"`
		}
		_ = json.Unmarshal(raw, &probe)
		baseUpdatedAt = probe.UpdatedAt
		baseSens = NormalizeSensitivity(probe.Sensitivity)
		marker := combineDeptMarker(probe.DeptID, probe.DeptHash)
		if in.Kind == KindEntity {
			marker = systemMarkerTx(tx, probe.SystemID)
		} else if marker == "" {
			for _, ref := range []string{probe.EntityRef, probe.FromRef, probe.ToRef} {
				if m := refMarkerTx(tx, ref); m != "" {
					marker = m
					break
				}
			}
		}
		if !deptMarkerAllowed(caller.DeptID, marker) {
			return fmt.Errorf("%w: target outside caller department visibility", ErrForbidden)
		}
		if SensitivityRank(baseSens) > callerRank(caller.MaxSensitivity) {
			return fmt.Errorf("%w: target sensitivity exceeds caller ceiling", ErrForbidden)
		}
		lastCorrAt = store.DecodeBE64(tx.Bucket([]byte(store.BSitMeta)).Get([]byte("last_correction_at")))
		return nil
	})
	if err != nil {
		return out, err
	}
	baseRank := SensitivityRank(baseSens)
	if baseRank < 2 {
		if err := config.ValidateCredential(reason); err != nil {
			return out, fmt.Errorf("%w: correction reason rejected by content policy", ErrInvalid)
		}
	}
	changes := sanitizeCorrectionChanges(in.Kind, rawChanges, baseSens)
	auditActor := strings.TrimSpace(caller.Subject)
	if auditActor == "" {
		auditActor = actor
	}
	auditDept := strings.TrimSpace(caller.DeptID)
	if auditDept == "" {
		auditDept = dept
	}
	storedActor, storedDept, storedReason := actor, dept, reason
	auditReason := reason
	if baseRank >= 2 {
		storedActor = "redacted"
		storedDept = ""
		storedReason = "redacted"
		auditReason = "redacted"
	}
	var auditID string
	if s.au != nil {
		rec, aerr := s.au.Append(audit.Record{
			EventType: audit.TypeSituation, DeptID: auditDept, RequesterID: auditActor,
			Principal: &audit.Principal{UserID: auditActor, AgentID: "situation-correction"},
			Decision:  "corrected",
			Detail:    fmt.Sprintf("kind=%s key=%s reason=%s fields=%d", in.Kind, resolvedKey, auditReason, len(changes)),
		})
		if aerr != nil {
			return out, aerr
		}
		if rec != nil {
			auditID = rec.AuditID
		}
	}
	err = s.st.Update(func(tx *store.Tx) error {
		meta := tx.Bucket([]byte(store.BSitMeta))
		seq := store.DecodeBE64(meta.Get([]byte("correction_seq"))) + 1
		if err := meta.Put([]byte("correction_seq"), sitBE64(seq)); err != nil {
			return err
		}
		corrNow := s.nowMs()
		maxT := baseUpdatedAt
		if int64(lastCorrAt) > maxT {
			maxT = int64(lastCorrAt)
		}
		if last := int64(store.DecodeBE64(meta.Get([]byte("last_correction_at")))); last > maxT {
			maxT = last
		}
		if corrNow <= maxT {
			corrNow = maxT + 1
		}
		if err := meta.Put([]byte("last_correction_at"), sitBE64(uint64(corrNow))); err != nil {
			return err
		}
		corr = CorrectionRecord{
			CorrectionID: fmt.Sprintf("corr-%06d", seq), Kind: in.Kind, Key: resolvedKey,
			Changes: changes, Actor: storedActor, DeptID: storedDept, Reason: storedReason,
			CreatedAt: corrNow, AuditID: auditID, BaseHash: baseHash,
		}
		b := tx.Bucket([]byte(store.BSitCorrections))
		storageKey := fmt.Sprintf("%s|%s|%010d", in.Kind, resolvedKey, seq)
		if err := store.PutJSON(b, storageKey, &corr); err != nil {
			return err
		}
		return bumpRevisionTx(tx)
	})
	if err != nil {
		return out, err
	}
	if fn := s.correctionHook(); fn != nil {
		hookCorr := corr
		if baseRank >= 2 {
			if hookCorr.DeptID == "" {
				hookCorr.DeptID = caller.DeptID
			}
			if hookCorr.Actor == "redacted" && strings.TrimSpace(caller.Subject) != "" {
				hookCorr.Actor = caller.Subject
			}
		}
		fn(hookCorr)
	}
	return corr, nil
}

func loadBaseRawResolved(tx *store.Tx, kind, key string) (string, []byte, error) {
	raw, err := loadBaseRaw(tx, kind, key)
	if err != nil {
		return key, nil, err
	}
	if raw != nil || kind != KindEdge {
		return key, raw, nil
	}
	hashed := "h:" + hashAnyValue(key)
	raw, err = loadBaseRaw(tx, kind, hashed)
	if err != nil {
		return key, nil, err
	}
	if raw != nil {
		return hashed, raw, nil
	}
	return key, nil, nil
}

func loadBaseRaw(tx *store.Tx, kind, key string) ([]byte, error) {
	var bucket string
	switch kind {
	case KindSystem:
		bucket = store.BSystems
	case KindEntity:
		bucket = store.BSitEntities
	case KindAnomaly:
		bucket = store.BSitAnomalies
	case KindEdge:
		bucket = store.BSitEdges
	case KindCapability:
		bucket = store.BSitCaps
	default:
		return nil, ErrInvalid
	}
	v := tx.Bucket([]byte(bucket)).Get([]byte(key))
	if v == nil {
		return nil, nil
	}
	return append([]byte(nil), v...), nil
}
