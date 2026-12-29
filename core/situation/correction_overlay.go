package situation

import (
	"encoding/json"
	"sort"
	"strings"

	"agentos/core/store"
)

func loadCorrectionsTx(tx *store.Tx) map[string][]CorrectionRecord {
	out := map[string][]CorrectionRecord{}
	b := tx.Bucket([]byte(store.BSitCorrections))
	if b == nil {
		return out
	}
	_ = b.ForEach(func(k, v []byte) error {
		var rec CorrectionRecord
		if err := json.Unmarshal(v, &rec); err != nil {
			return nil
		}
		target := rec.Kind + "|" + rec.Key
		out[target] = append(out[target], rec)
		return nil
	})
	for k := range out {
		sort.SliceStable(out[k], func(i, j int) bool {
			if out[k][i].CreatedAt == out[k][j].CreatedAt {
				return out[k][i].CorrectionID < out[k][j].CorrectionID
			}
			return out[k][i].CreatedAt < out[k][j].CreatedAt
		})
	}
	return out
}

func applySystemCorrection(base *System, corr CorrectionRecord) {
	if corr.CreatedAt <= base.UpdatedAt {
		return
	}
	ch := corr.Changes
	if v, ok := ch["name"].(string); ok {
		base.Name = v
	}
	if v, ok := ch["dept_id"].(string); ok {
		base.DeptID = v
	}
	if v, ok := ch["owner"].(string); ok {
		base.Owner = v
	}
	if v, ok := ch["access_levels"]; ok {
		base.AccessLevels = strListVal(v)
	}
	if v, ok := ch["touchpoint_id"].(string); ok {
		base.TouchpointID = v
	}
	if v, ok := ch["capability_summary"].(string); ok {
		base.CapabilitySummary = v
	}
	if v, ok := ch["health"].(string); ok {
		base.Health = v
	}
	if v, ok := ch["sensitivity"].(string); ok {
		base.Meta.Sensitivity = NormalizeSensitivity(v)
	}
	if v, ok := ch["confidence"]; ok {
		base.Meta.Confidence = numVal(v, base.Meta.Confidence)
	}
	if v, ok := ch["ttl"]; ok {
		base.Meta.TTL = int64Val(v, base.Meta.TTL)
	}
	base.UpdatedAt = corr.CreatedAt
	base.Source = "manual:" + corr.Actor
	base.TTLAt = base.UpdatedAt + base.TTL
	base.Stale = false
	sanitizeSystem(base)
}

func applyEntityCorrection(base *Entity, corr CorrectionRecord) {
	if corr.CreatedAt <= base.UpdatedAt {
		return
	}
	ch := corr.Changes
	if v, ok := ch["label"].(string); ok {
		base.Label = v
	}
	if v, ok := ch["health"].(string); ok {
		base.Health = v
	}
	if v, ok := ch["anomaly_count"]; ok {
		base.AnomalyCount = int(int64Val(v, int64(base.AnomalyCount)))
	}
	if v, ok := ch["state"].(map[string]any); ok {
		if base.State == nil {
			base.State = map[string]any{}
		}
		for k, sv := range v {
			base.State[k] = sv
		}
	}
	if v, ok := ch["sensitivity"].(string); ok {
		base.Meta.Sensitivity = NormalizeSensitivity(v)
	}
	if v, ok := ch["confidence"]; ok {
		base.Meta.Confidence = numVal(v, base.Meta.Confidence)
	}
	if v, ok := ch["ttl"]; ok {
		base.Meta.TTL = int64Val(v, base.Meta.TTL)
	}
	base.UpdatedAt = corr.CreatedAt
	base.Source = "manual:" + corr.Actor
	base.TTLAt = base.UpdatedAt + base.TTL
	base.Stale = false
	if base.Health == "" {
		base.Health = entityHealthFromState(base.State)
	}
	sanitizeEntity(base)
}

func applyAnomalyCorrection(base *Anomaly, corr CorrectionRecord) {
	if corr.CreatedAt <= base.UpdatedAt {
		return
	}
	ch := corr.Changes
	if v, ok := ch["severity"].(string); ok {
		base.Severity = v
	}
	if v, ok := ch["status"].(string); ok {
		base.Status = v
	}
	if v, ok := ch["entity_ref"].(string); ok {
		base.EntityRef = v
	}
	if v, ok := ch["started_at"]; ok {
		base.StartedAt = int64Val(v, base.StartedAt)
	}
	if v, ok := ch["sensitivity"].(string); ok {
		base.Meta.Sensitivity = NormalizeSensitivity(v)
	}
	if v, ok := ch["confidence"]; ok {
		base.Meta.Confidence = numVal(v, base.Meta.Confidence)
	}
	if v, ok := ch["ttl"]; ok {
		base.Meta.TTL = int64Val(v, base.Meta.TTL)
	}
	base.UpdatedAt = corr.CreatedAt
	base.Source = "manual:" + corr.Actor
	base.TTLAt = base.UpdatedAt + base.TTL
	base.Stale = false
	sanitizeAnomaly(base)
}

func applyEdgeCorrection(base *Edge, corr CorrectionRecord) {
	if corr.CreatedAt <= base.UpdatedAt {
		return
	}
	ch := corr.Changes
	if v, ok := ch["sensitivity"].(string); ok {
		base.Meta.Sensitivity = NormalizeSensitivity(v)
	}
	if v, ok := ch["confidence"]; ok {
		base.Meta.Confidence = numVal(v, base.Meta.Confidence)
	}
	if v, ok := ch["ttl"]; ok {
		base.Meta.TTL = int64Val(v, base.Meta.TTL)
	}
	base.UpdatedAt = corr.CreatedAt
	base.Source = "manual:" + corr.Actor
	base.TTLAt = base.UpdatedAt + base.TTL
	base.Stale = false
	sanitizeEdge(base)
}

func applyCapabilityCorrection(base *CapabilityMatrix, corr CorrectionRecord) {
	if corr.CreatedAt <= base.UpdatedAt {
		return
	}
	ch := corr.Changes
	if v, ok := ch["dept_id"].(string); ok {
		base.DeptID = v
	}
	if v, ok := ch["owner"].(string); ok {
		base.Owner = v
	}
	if v, ok := ch["access_levels"]; ok {
		base.AccessLevels = strListVal(v)
	}
	if v, ok := ch["read"]; ok {
		base.Read = strListVal(v)
	}
	if v, ok := ch["write"]; ok {
		out := []CapabilityWrite{}
		if arr, ok := v.([]any); ok {
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					out = append(out, CapabilityWrite{Tool: strVal(m["tool"]), SideEffect: strVal(m["side_effect"]), Approval: strVal(m["approval"])})
				} else if sv := strVal(item); sv != "" {
					out = append(out, CapabilityWrite{Tool: sv})
				}
			}
		}
		base.Write = out
	}
	if v, ok := ch["event_sources"]; ok {
		base.EventSources = strListVal(v)
	}
	if v, ok := ch["sla"].(string); ok {
		base.SLA = v
	}
	if v, ok := ch["limits"].(map[string]any); ok {
		base.Limits = v
	}
	if v, ok := ch["surveyed_at"]; ok {
		base.SurveyedAt = int64Val(v, base.SurveyedAt)
	}
	if v, ok := ch["review_at"]; ok {
		base.ReviewAt = int64Val(v, base.ReviewAt)
	}
	if v, ok := ch["sensitivity"].(string); ok {
		base.Meta.Sensitivity = NormalizeSensitivity(v)
	}
	if v, ok := ch["confidence"]; ok {
		base.Meta.Confidence = numVal(v, base.Meta.Confidence)
	}
	if v, ok := ch["ttl"]; ok {
		base.Meta.TTL = int64Val(v, base.Meta.TTL)
	}
	base.UpdatedAt = corr.CreatedAt
	base.Source = "manual:" + corr.Actor
	base.TTLAt = base.UpdatedAt + base.TTL
	base.Stale = false
	sanitizeCapability(base)
}

type correctionMap struct {
	byKind map[string]map[string][]CorrectionRecord
}

func newCorrectionMap(tx *store.Tx) correctionMap {
	cm := correctionMap{byKind: map[string]map[string][]CorrectionRecord{}}
	for target, list := range loadCorrectionsTx(tx) {
		parts := strings.SplitN(target, "|", 2)
		if len(parts) != 2 {
			continue
		}
		if cm.byKind[parts[0]] == nil {
			cm.byKind[parts[0]] = map[string][]CorrectionRecord{}
		}
		cm.byKind[parts[0]][parts[1]] = list
	}
	return cm
}

func (cm correctionMap) list(kind, key string) []CorrectionRecord {
	if cm.byKind[kind] == nil {
		return nil
	}
	return cm.byKind[kind][key]
}

type anomalyCounter struct {
	byRef  map[string]int
	byID   map[string]int
	byHash map[string]int
	total  int
}

func countAnomaliesTx(tx *store.Tx) anomalyCounter {
	c := anomalyCounter{byRef: map[string]int{}, byID: map[string]int{}, byHash: map[string]int{}}
	b := tx.Bucket([]byte(store.BSitAnomalies))
	if b == nil {
		return c
	}
	_ = b.ForEach(func(k, v []byte) error {
		var a Anomaly
		if err := json.Unmarshal(v, &a); err != nil {
			return nil
		}
		c.total++
		active := a.Active
		if a.Status != "" {
			active = !(strings.EqualFold(a.Status, "resolved") || strings.EqualFold(a.Status, "closed"))
		}
		if !active {
			return nil
		}
		if a.EntityRef != "" {
			c.byRef[a.EntityRef]++
			c.byID[a.EntityRef]++
			if idx := strings.LastIndex(a.EntityRef, "|"); idx >= 0 && idx+1 < len(a.EntityRef) {
				c.byID[a.EntityRef[idx+1:]]++
			}
		} else if a.RefHash != "" {
			c.byHash[a.RefHash]++
		}
		return nil
	})
	return c
}

func (c anomalyCounter) countFor(systemID, entityType, entityID string) int {
	if n := c.byID[entityID]; n > 0 {
		return n
	}
	key := EntityKey(systemID, entityType, entityID)
	if n := c.byRef[key]; n > 0 {
		return n
	}
	short := entityType + ":" + entityID
	if n := c.byRef[short]; n > 0 {
		return n
	}
	for _, candidate := range []string{entityID, key, short} {
		if n := c.byHash[hashAnyValue(candidate)]; n > 0 {
			return n
		}
	}
	return 0
}

func visibleAnomalyCounterTx(tx *store.Tx, cm correctionMap, callerDept string, rank int) anomalyCounter {
	c := anomalyCounter{byRef: map[string]int{}, byID: map[string]int{}, byHash: map[string]int{}}
	b := tx.Bucket([]byte(store.BSitAnomalies))
	if b == nil {
		return c
	}
	_ = b.ForEach(func(k, v []byte) error {
		var rec Anomaly
		if err := json.Unmarshal(v, &rec); err != nil {
			return nil
		}
		for _, correction := range cm.list(KindAnomaly, rec.AnomalyID) {
			applyAnomalyCorrection(&rec, correction)
		}
		if !deptMarkerAllowed(callerDept, combineDeptMarker(rec.DeptID, rec.DeptHash)) {
			return nil
		}
		sensRank := SensRank(rec.Meta.Sensitivity)
		if sensRank >= 2 || sensRank > rank {
			return nil
		}
		active := rec.Active
		if rec.Status != "" {
			active = !(strings.EqualFold(rec.Status, "resolved") || strings.EqualFold(rec.Status, "closed"))
		}
		if !active {
			return nil
		}
		if rec.EntityRef != "" {
			c.byRef[rec.EntityRef]++
			c.byID[rec.EntityRef]++
			if idx := strings.LastIndex(rec.EntityRef, "|"); idx >= 0 && idx+1 < len(rec.EntityRef) {
				c.byID[rec.EntityRef[idx+1:]]++
			}
		} else if rec.RefHash != "" {
			c.byHash[rec.RefHash]++
		}
		return nil
	})
	return c
}
