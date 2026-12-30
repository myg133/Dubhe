package situation

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"agentos/core/audit"
	"agentos/core/store"
)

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

func (s *Service) RefreshSource(nowMs int64, snap SourceSnapshot) (ReconcileResult, error) {
	if nowMs <= 0 {
		nowMs = s.nowMs()
	}
	if _, err := s.MarkStale(nowMs); err != nil {
		return ReconcileResult{}, err
	}
	if strings.TrimSpace(snap.Source) == "" {
		return ReconcileResult{}, fmt.Errorf("%w: source is required", ErrInvalid)
	}
	res, err := s.Reconcile(snap)
	if err != nil {
		return res, err
	}
	if uerr := s.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSitMeta)).Put([]byte("last_reconcile:"+snap.Source), sitBE64(uint64(nowMs)))
	}); uerr != nil {
		return res, uerr
	}
	return res, nil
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
