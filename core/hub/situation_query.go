package hub

import (
	"context"
	"encoding/json"

	"agentos/core/situation"
	"agentos/core/store"
)

func (s *Service) QuerySituation(ctx context.Context, ident Identity) (map[string]any, *HubError) {
	return s.QuerySituationFiltered(ctx, ident, SituationFilter{})
}

type SituationCorrectionInput = situation.CorrectionInput

type SituationFilter struct {
	SystemID            string
	EntityID            string
	EntityType          string
	AnomalyID           string
	AnomalyStatus       string
	EdgeFrom            string
	EdgeTo              string
	EdgeType            string
	DependencyOnly      bool
	IncludeCapabilities bool
}

func (s *Service) QuerySituationFiltered(ctx context.Context, ident Identity, filter SituationFilter) (map[string]any, *HubError) {
	items := map[string]any{}
	err := s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSituation)).ForEach(func(k, v []byte) error {
			var rec map[string]any
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			deptID, _ := rec["dept_id"].(string)
			deptHash, _ := rec["dept_hash"].(string)
			if !legacyDeptAllowed(deptID, deptHash, ident.DeptID) {
				return nil
			}
			sens, _ := rec["sensitivity"].(string)
			sens = situation.NormalizeSensitivity(sens)
			delete(rec, "dept_hash")
			rec["sensitivity"] = sens
			if !sensitivityAllowed(ident.MaxSensitivity, sens) {
				trimmed := map[string]any{
					"entity_id": rec["entity_id"], "last_seen_ms": rec["last_seen_ms"],
					"event_count": rec["event_count"], "sensitivity": sens, "trimmed": true,
				}
				items[string(k)] = trimmed
				return nil
			}
			items[string(k)] = rec
			return nil
		})
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := map[string]any{"situation": items}
	if s.d.Situation == nil {
		return out, nil
	}
	snap, err := s.d.Situation.Query(situation.Caller{
		Subject: ident.Subject, DeptID: ident.DeptID, Roles: ident.Roles,
		Scope: ident.Scope, MaxSensitivity: ident.MaxSensitivity,
	}, situation.QueryFilter{
		SystemID: filter.SystemID, EntityID: filter.EntityID, EntityType: filter.EntityType,
		AnomalyID: filter.AnomalyID, AnomalyStatus: filter.AnomalyStatus,
		EdgeFrom: filter.EdgeFrom, EdgeTo: filter.EdgeTo, EdgeType: filter.EdgeType,
		DependencyOnly: filter.DependencyOnly, IncludeCapabilities: filter.IncludeCapabilities,
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out["generated_at"] = snap.GeneratedAt
	out["revision"] = snap.Revision
	out["systems"] = snap.Systems
	out["entities"] = snap.Entities
	out["anomalies"] = snap.Anomalies
	out["edges"] = snap.Edges
	out["capabilities"] = snap.Capabilities
	out["ownership"] = snap.Ownership
	out["entity_types"] = snap.EntityTypes
	out["counts"] = snap.Counts
	out["anomaly_counts"] = snap.AnomalyCounts
	out["stale_count"] = snap.StaleCount
	out["trimmed_count"] = snap.TrimmedCount
	return out, nil
}
