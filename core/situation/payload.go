package situation

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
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
	allowed := []string{"status", "state", "health", "severity", "level", "service", "title", "count", "anomaly_count"}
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
