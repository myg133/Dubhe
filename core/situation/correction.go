package situation

import (
	"encoding/json"
	"fmt"
	"strings"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
)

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
