package situation

import (
	"encoding/json"
	"sort"
	"strings"

	"agentos/core/store"
)

func callerRank(v string) int {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0":
		return 0
	case "S1":
		return 1
	case "S2":
		return 2
	case "S3":
		return 3
	default:
		return 0
	}
}

func staleNow(m *Meta, now int64) bool {
	if m.TTLAt > 0 && now > m.TTLAt {
		return true
	}
	if m.UpdatedAt > 0 && m.TTL > 0 && now > m.UpdatedAt+m.TTL {
		return true
	}
	return m.Stale
}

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

func (s *Service) Query(caller Caller, filter QueryFilter) (Snapshot, error) {
	now := s.nowMs()
	snap := Snapshot{
		GeneratedAt:   now,
		Systems:       []System{},
		Entities:      []Entity{},
		Anomalies:     []Anomaly{},
		Edges:         []Edge{},
		Ownership:     map[string]string{},
		EntityTypes:   []string{},
		Counts:        map[string]int{},
		AnomalyCounts: map[string]int{},
	}
	rank := callerRank(caller.MaxSensitivity)
	systemAnomalies := map[string]int{}
	err := s.st.View(func(tx *store.Tx) error {
		cm := newCorrectionMap(tx)
		snap.Revision = getRevisionTx(tx)
		counter := visibleAnomalyCounterTx(tx, cm, caller.DeptID, rank)
		sysBucket := tx.Bucket([]byte(store.BSystems))
		sysMarkers := map[string]string{}
		if err := sysBucket.ForEach(func(k, v []byte) error {
			var rec System
			if err := json.Unmarshal(v, &rec); err != nil {
				return nil
			}
			for _, c := range cm.list(KindSystem, rec.SystemID) {
				applySystemCorrection(&rec, c)
			}
			sysMarkers[rec.SystemID] = combineDeptMarker(rec.DeptID, rec.DeptHash)
			return nil
		}); err != nil {
			return err
		}
		if filter.SystemID != "" {
			var rec System
			found, err := store.GetJSON(sysBucket, SystemKey(filter.SystemID), &rec)
			if err != nil {
				return err
			}
			if found {
				for _, c := range cm.list(KindSystem, SystemKey(rec.SystemID)) {
					applySystemCorrection(&rec, c)
				}
				if deptMarkerAllowed(caller.DeptID, combineDeptMarker(rec.DeptID, rec.DeptHash)) {
					rec.Stale = staleNow(&rec.Meta, now)
					snap.Systems = append(snap.Systems, rec)
				}
			}
		} else if !filter.DependencyOnly && filter.EntityID == "" && filter.EntityType == "" && filter.AnomalyID == "" && filter.EdgeFrom == "" && filter.EdgeTo == "" && filter.EdgeType == "" && filter.AnomalyStatus == "" {
			if err := sysBucket.ForEach(func(k, v []byte) error {
				var rec System
				if err := json.Unmarshal(v, &rec); err != nil {
					return nil
				}
				for _, c := range cm.list(KindSystem, rec.SystemID) {
					applySystemCorrection(&rec, c)
				}
				if !deptMarkerAllowed(caller.DeptID, combineDeptMarker(rec.DeptID, rec.DeptHash)) {
					return nil
				}
				rec.Stale = staleNow(&rec.Meta, now)
				snap.Systems = append(snap.Systems, rec)
				return nil
			}); err != nil {
				return err
			}
		}

		entBucket := tx.Bucket([]byte(store.BSitEntities))
		collectEntity := func(rec Entity) {
			if !deptMarkerAllowed(caller.DeptID, sysMarkers[rec.SystemID]) {
				return
			}
			for _, c := range cm.list(KindEntity, EntityKey(rec.SystemID, rec.EntityType, rec.EntityID)) {
				applyEntityCorrection(&rec, c)
			}
			rec.Stale = staleNow(&rec.Meta, now)
			rec.AnomalyCount = counter.countFor(rec.SystemID, rec.EntityType, rec.EntityID)
			if rec.State == nil {
				rec.State = map[string]any{}
			}
			rec.State["anomaly_count"] = rec.AnomalyCount
			systemAnomalies[rec.SystemID] += rec.AnomalyCount
			hasFilter := filter.SystemID != "" || filter.EntityID != "" || filter.EntityType != ""
			if hasFilter {
				if filter.SystemID != "" && rec.SystemID != filter.SystemID {
					return
				}
				if filter.EntityType != "" && rec.EntityType != filter.EntityType {
					return
				}
				if filter.EntityID != "" && rec.EntityID != filter.EntityID {
					return
				}
			}
			snap.Entities = append(snap.Entities, rec)
		}
		if filter.EntityID != "" {
			idx := tx.Bucket([]byte(store.BSitEntityIDX))
			prefix := []byte(filter.EntityID + "\x00")
			c := idx.Cursor()
			for k, v := c.Seek(prefix); k != nil && strings.HasPrefix(string(k), string(prefix)); k, v = c.Next() {
				var rec Entity
				found, err := store.GetJSON(entBucket, string(v), &rec)
				if err != nil {
					return err
				}
				if found {
					collectEntity(rec)
				}
			}
		} else if filter.SystemID != "" {
			prefix := []byte(filter.SystemID + "|")
			if filter.EntityType != "" {
				prefix = []byte(filter.SystemID + "|" + filter.EntityType + "|")
			}
			c := entBucket.Cursor()
			for k, v := c.Seek(prefix); k != nil && strings.HasPrefix(string(k), string(prefix)); k, v = c.Next() {
				var rec Entity
				if err := json.Unmarshal(v, &rec); err != nil {
					continue
				}
				collectEntity(rec)
			}
		} else if filter.DependencyOnly || filter.EdgeFrom != "" || filter.EdgeTo != "" || filter.EdgeType != "" {
			if filter.EntityType != "" {
				suffix := "|" + filter.EntityType + "|"
				_ = entBucket.ForEach(func(k, v []byte) error {
					if !strings.Contains(string(k), suffix) {
						return nil
					}
					var rec Entity
					if err := json.Unmarshal(v, &rec); err != nil {
						return nil
					}
					if rec.EntityType == filter.EntityType {
						collectEntity(rec)
					}
					return nil
				})
			}
		} else {
			if err := entBucket.ForEach(func(k, v []byte) error {
				var rec Entity
				if err := json.Unmarshal(v, &rec); err != nil {
					return nil
				}
				collectEntity(rec)
				return nil
			}); err != nil {
				return err
			}
		}

		anomBucket := tx.Bucket([]byte(store.BSitAnomalies))
		collectAnomaly := func(rec Anomaly) {
			for _, c := range cm.list(KindAnomaly, rec.AnomalyID) {
				applyAnomalyCorrection(&rec, c)
			}
			if !deptMarkerAllowed(caller.DeptID, combineDeptMarker(rec.DeptID, rec.DeptHash)) {
				return
			}
			rec.Stale = staleNow(&rec.Meta, now)
			if filter.AnomalyID != "" && rec.AnomalyID != filter.AnomalyID {
				return
			}
			if filter.AnomalyStatus != "" && rec.Status != filter.AnomalyStatus {
				return
			}
			if filter.EntityID != "" && rec.EntityRef != filter.EntityID && !strings.Contains(rec.EntityRef, filter.EntityID) {
				return
			}
			if filter.SystemID != "" && !strings.Contains(rec.EntityRef, filter.SystemID) {
				return
			}
			snap.Anomalies = append(snap.Anomalies, rec)
		}
		if filter.AnomalyID != "" {
			var rec Anomaly
			found, err := store.GetJSON(anomBucket, filter.AnomalyID, &rec)
			if err != nil {
				return err
			}
			if found {
				collectAnomaly(rec)
			}
		} else {
			if err := anomBucket.ForEach(func(k, v []byte) error {
				var rec Anomaly
				if err := json.Unmarshal(v, &rec); err != nil {
					return nil
				}
				collectAnomaly(rec)
				return nil
			}); err != nil {
				return err
			}
		}

		edgeBucket := tx.Bucket([]byte(store.BSitEdges))
		edgeRev := tx.Bucket([]byte(store.BSitEdgeRev))
		collectEdge := func(rec Edge, key string) {
			for _, c := range cm.list(KindEdge, key) {
				applyEdgeCorrection(&rec, c)
			}
			if !deptMarkerAllowed(caller.DeptID, combineDeptMarker(rec.DeptID, rec.DeptHash)) {
				return
			}
			rec.Stale = staleNow(&rec.Meta, now)
			if filter.EdgeFrom != "" && rec.FromRef != filter.EdgeFrom {
				return
			}
			if filter.EdgeTo != "" && rec.ToRef != filter.EdgeTo {
				return
			}
			if filter.EdgeType != "" && rec.Type != filter.EdgeType {
				return
			}
			if filter.EntityID != "" && !strings.Contains(rec.FromRef, filter.EntityID) && !strings.Contains(rec.ToRef, filter.EntityID) {
				return
			}
			if filter.SystemID != "" && !strings.Contains(rec.FromRef, filter.SystemID) && !strings.Contains(rec.ToRef, filter.SystemID) {
				return
			}
			snap.Edges = append(snap.Edges, rec)
		}
		if filter.EdgeTo != "" {
			prefix := []byte(filter.EdgeTo + "\x00")
			c := edgeRev.Cursor()
			for k, v := c.Seek(prefix); k != nil && strings.HasPrefix(string(k), string(prefix)); k, v = c.Next() {
				var rec Edge
				found, err := store.GetJSON(edgeBucket, string(v), &rec)
				if err != nil {
					return err
				}
				if found {
					collectEdge(rec, string(v))
				}
			}
		} else if filter.EdgeFrom != "" || filter.DependencyOnly || filter.EdgeType != "" ||
			(filter.SystemID == "" && filter.EntityID == "" && filter.EntityType == "" && filter.AnomalyID == "" && filter.AnomalyStatus == "") {
			if filter.EdgeFrom != "" {
				prefix := []byte(filter.EdgeFrom + "|")
				c := edgeBucket.Cursor()
				for k, v := c.Seek(prefix); k != nil && strings.HasPrefix(string(k), string(prefix)); k, v = c.Next() {
					var rec Edge
					if err := json.Unmarshal(v, &rec); err != nil {
						continue
					}
					collectEdge(rec, string(k))
				}
			} else {
				if err := edgeBucket.ForEach(func(k, v []byte) error {
					var rec Edge
					if err := json.Unmarshal(v, &rec); err != nil {
						return nil
					}
					collectEdge(rec, string(k))
					return nil
				}); err != nil {
					return err
				}
			}
		}

		capBucket := tx.Bucket([]byte(store.BSitCaps))
		if filter.IncludeCapabilities || (filter.SystemID == "" && filter.EntityID == "" && filter.EntityType == "" && filter.AnomalyID == "" && filter.EdgeFrom == "" && filter.EdgeTo == "" && filter.EdgeType == "" && filter.AnomalyStatus == "" && !filter.DependencyOnly) {
			if filter.SystemID != "" {
				var rec CapabilityMatrix
				found, err := store.GetJSON(capBucket, filter.SystemID, &rec)
				if err != nil {
					return err
				}
				if found {
					for _, c := range cm.list(KindCapability, rec.SystemID) {
						applyCapabilityCorrection(&rec, c)
					}
					if deptMarkerAllowed(caller.DeptID, combineDeptMarker(rec.DeptID, rec.DeptHash)) {
						rec.Stale = staleNow(&rec.Meta, now)
						snap.Capabilities = append(snap.Capabilities, rec)
					}
				}
			} else {
				if err := capBucket.ForEach(func(k, v []byte) error {
					var rec CapabilityMatrix
					if err := json.Unmarshal(v, &rec); err != nil {
						return nil
					}
					for _, c := range cm.list(KindCapability, rec.SystemID) {
						applyCapabilityCorrection(&rec, c)
					}
					if !deptMarkerAllowed(caller.DeptID, combineDeptMarker(rec.DeptID, rec.DeptHash)) {
						return nil
					}
					rec.Stale = staleNow(&rec.Meta, now)
					snap.Capabilities = append(snap.Capabilities, rec)
					return nil
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return snap, err
	}

	for i := range snap.Systems {
		snap.Systems[i].AnomalyCount = systemAnomalies[snap.Systems[i].SystemID]
	}

	trimmedSystems := make([]System, 0, len(snap.Systems))
	for _, rec := range snap.Systems {
		if SensRank(rec.Meta.Sensitivity) > rank {
			trimmed := System{
				SystemID: rec.SystemID, Health: rec.Health, Exists: true, AnomalyCount: rec.AnomalyCount,
				Meta: Meta{
					Sensitivity: rec.Meta.Sensitivity, Stale: rec.Stale, Trimmed: true,
					UpdatedAt: rec.Meta.UpdatedAt, TTL: rec.Meta.TTL, TTLAt: rec.Meta.TTLAt,
				},
			}
			trimmedSystems = append(trimmedSystems, trimmed)
			snap.TrimmedCount++
			continue
		}
		if rec.Stale {
			snap.StaleCount++
		}
		trimmedSystems = append(trimmedSystems, rec)
		if rec.Owner != "" {
			snap.Ownership[rec.SystemID] = rec.Owner
		} else if rec.DeptID != "" {
			snap.Ownership[rec.SystemID] = rec.DeptID
		}
	}
	snap.Systems = trimmedSystems

	typeSet := map[string]bool{}
	trimmedEntities := make([]Entity, 0, len(snap.Entities))
	for _, rec := range snap.Entities {
		if SensRank(rec.Meta.Sensitivity) > rank {
			state := map[string]any{"exists": true, "health": rec.Health, "anomaly_count": rec.AnomalyCount}
			trimmed := Entity{
				EntityID: rec.EntityID, SystemID: rec.SystemID,
				State: state, Exists: true, Health: rec.Health, AnomalyCount: rec.AnomalyCount,
				Meta: Meta{
					Sensitivity: rec.Meta.Sensitivity, Stale: rec.Stale, Trimmed: true,
					UpdatedAt: rec.Meta.UpdatedAt, TTL: rec.Meta.TTL, TTLAt: rec.Meta.TTLAt,
				},
			}
			trimmedEntities = append(trimmedEntities, trimmed)
			snap.TrimmedCount++
			continue
		}
		if SensRank(rec.Meta.Sensitivity) <= 1 && rec.EntityType != "" {
			typeSet[rec.EntityType] = true
		}
		if rec.Stale {
			snap.StaleCount++
		}
		trimmedEntities = append(trimmedEntities, rec)
	}
	snap.Entities = trimmedEntities

	visibleAnomalies := make([]Anomaly, 0, len(snap.Anomalies))
	for _, rec := range snap.Anomalies {
		sensRank := SensRank(rec.Meta.Sensitivity)
		if sensRank < 2 && sensRank <= rank && rec.EntityRef != "" {
			snap.AnomalyCounts[rec.EntityRef]++
		}
		if sensRank >= 2 || sensRank > rank {
			continue
		}
		if rec.Stale {
			snap.StaleCount++
		}
		visibleAnomalies = append(visibleAnomalies, rec)
	}
	snap.Anomalies = visibleAnomalies

	visibleEdges := make([]Edge, 0, len(snap.Edges))
	for _, rec := range snap.Edges {
		if SensRank(rec.Meta.Sensitivity) >= 2 || SensRank(rec.Meta.Sensitivity) > rank {
			continue
		}
		if rec.Stale {
			snap.StaleCount++
		}
		visibleEdges = append(visibleEdges, rec)
	}
	snap.Edges = visibleEdges
	edgeCount := len(visibleEdges)

	trimmedCaps := make([]CapabilityMatrix, 0, len(snap.Capabilities))
	for _, rec := range snap.Capabilities {
		if SensRank(rec.Meta.Sensitivity) > rank {
			trimmedCaps = append(trimmedCaps, CapabilityMatrix{
				SystemID: rec.SystemID,
				Meta: Meta{
					Sensitivity: rec.Meta.Sensitivity, Stale: rec.Stale, Trimmed: true,
					UpdatedAt: rec.Meta.UpdatedAt, TTL: rec.Meta.TTL, TTLAt: rec.Meta.TTLAt,
				},
			})
			snap.TrimmedCount++
			continue
		}
		if rec.Stale {
			snap.StaleCount++
		}
		trimmedCaps = append(trimmedCaps, rec)
	}
	snap.Capabilities = trimmedCaps

	types := make([]string, 0, len(typeSet))
	for t := range typeSet {
		types = append(types, t)
	}
	sort.Strings(types)
	snap.EntityTypes = types
	snap.Counts = map[string]int{
		"systems":      len(snap.Systems),
		"entities":     len(snap.Entities),
		"anomalies":    len(visibleAnomalies),
		"edges":        edgeCount,
		"capabilities": len(snap.Capabilities),
		"stale":        snap.StaleCount,
		"trimmed":      snap.TrimmedCount,
	}
	return snap, nil
}

func SensRank(v string) int { return SensitivityRank(v) }
