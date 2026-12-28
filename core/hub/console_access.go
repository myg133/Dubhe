package hub

import (
	"sort"
	"strings"

	"agentos/core/config"
)

func rejectDecision(decision string) bool {
	switch decision {
	case "hello_rejected", "register_rejected", "register_stale", "register_unavailable", "identity_mismatch_rejected", "mtls_rejected":
		return true
	}
	return false
}

func (s *Service) touchpointAccess() map[string]any {
	access := []map[string]any{}
	seen := map[string]bool{}
	lastReject := map[string]map[string]any{}
	rejectCount := map[string]int{}
	rejections := []map[string]any{}
	rejectedTotal := 0
	if s.d.Audit != nil {
		recs, _ := s.d.Audit.List(0)
		for _, r := range recs {
			if !rejectDecision(r.Decision) {
				continue
			}
			rejectedTotal++
			tpID := strings.TrimSpace(r.TouchpointID)
			item := map[string]any{
				"audit_id": r.AuditID, "seq": r.Seq, "timestamp_ms": r.TimestampMs,
				"touchpoint_id": tpID, "decision": r.Decision, "reason": r.Detail,
			}
			rejections = append(rejections, item)
			key := tpID
			if key == "" {
				key = "_unattributed"
			}
			lastReject[key] = item
			rejectCount[key]++
		}
	}
	expected := []config.ExpectedTouchpoint{}
	if s.d.Cfg != nil {
		expected = append(expected, s.d.Cfg.ExpectedTouchpoints...)
	}
	for _, e := range expected {
		tpID := strings.TrimSpace(e.TouchpointID)
		if tpID == "" || seen[tpID] {
			continue
		}
		seen[tpID] = true
		entry := map[string]any{
			"touchpoint_id": tpID, "owner_dept": e.OwnerDept, "scope": e.Scope,
			"whitelisted": true, "in_registry": false, "connected": false,
			"kind": "external", "builtin": false, "quarantined": false,
			"status": "waiting_registration", "manifest_version": "", "warnings": []string{},
			"tools_count": 0, "skills_count": 0, "rejected_count": rejectCount[tpID],
		}
		if s.d.Reg != nil {
			if info, ok := s.d.Reg.Get(tpID); ok && info != nil {
				entry["in_registry"] = true
				entry["connected"] = info.Connected
				entry["manifest_version"] = info.ManifestVersion
				entry["warnings"] = append([]string(nil), info.Warnings...)
				entry["tools_count"] = len(info.Tools)
				entry["skills_count"] = len(info.Skills)
				entry["kind"] = info.Kind
				entry["builtin"] = info.Builtin
				entry["quarantined"] = info.Quarantined
				entry["quarantine_reason"] = info.QuarantineReason
				entry["quarantined_at_ms"] = info.QuarantinedAtMs
				if info.Quarantined {
					entry["status"] = "quarantined"
				} else if info.Connected {
					entry["status"] = "active"
				} else {
					entry["status"] = "disconnected"
				}
				if info.OwnerDept != "" {
					entry["owner_dept"] = info.OwnerDept
				}
				if info.Scope != "" {
					entry["scope"] = info.Scope
				}
			}
		}
		if rej, ok := lastReject[tpID]; ok {
			entry["last_reject_reason"] = rej["reason"]
			entry["last_reject_at_ms"] = rej["timestamp_ms"]
			entry["last_reject_decision"] = rej["decision"]
		}
		access = append(access, entry)
	}
	if s.d.Reg != nil {
		infos := s.d.Reg.All()
		sort.SliceStable(infos, func(i, j int) bool {
			if infos[i] == nil || infos[j] == nil {
				return infos[j] == nil
			}
			return infos[i].TouchpointID < infos[j].TouchpointID
		})
		for _, info := range infos {
			if info == nil || seen[info.TouchpointID] {
				continue
			}
			seen[info.TouchpointID] = true
			status := "disconnected"
			if info.Connected {
				status = "active"
			}
			if info.Quarantined {
				status = "quarantined"
			}
			entry := map[string]any{
				"touchpoint_id": info.TouchpointID, "owner_dept": info.OwnerDept, "scope": info.Scope,
				"whitelisted": false, "in_registry": true, "connected": info.Connected,
				"kind": info.Kind, "builtin": info.Builtin, "quarantined": info.Quarantined,
				"quarantine_reason": info.QuarantineReason, "quarantined_at_ms": info.QuarantinedAtMs,
				"status": status, "manifest_version": info.ManifestVersion,
				"warnings":    append([]string(nil), info.Warnings...),
				"tools_count": len(info.Tools), "skills_count": len(info.Skills),
				"rejected_count": rejectCount[info.TouchpointID],
			}
			if rej, ok := lastReject[info.TouchpointID]; ok {
				entry["last_reject_reason"] = rej["reason"]
				entry["last_reject_at_ms"] = rej["timestamp_ms"]
				entry["last_reject_decision"] = rej["decision"]
			}
			access = append(access, entry)
		}
	}
	for key, rej := range lastReject {
		if key == "_unattributed" || seen[key] {
			continue
		}
		seen[key] = true
		access = append(access, map[string]any{
			"touchpoint_id": key, "whitelisted": false, "in_registry": false, "connected": false,
			"status": "rejected", "owner_dept": "", "scope": "", "manifest_version": "",
			"warnings": []string{}, "tools_count": 0, "skills_count": 0,
			"rejected_count": rejectCount[key], "last_reject_reason": rej["reason"],
			"last_reject_at_ms": rej["timestamp_ms"], "last_reject_decision": rej["decision"],
		})
	}
	sort.SliceStable(access, func(i, j int) bool {
		ai, _ := access[i]["touchpoint_id"].(string)
		aj, _ := access[j]["touchpoint_id"].(string)
		return ai < aj
	})
	if len(rejections) > 20 {
		rejections = rejections[len(rejections)-20:]
	}
	recent := make([]map[string]any, 0, len(rejections))
	for i := len(rejections) - 1; i >= 0; i-- {
		recent = append(recent, rejections[i])
	}
	return map[string]any{
		"expected_touchpoints": access,
		"rejected_total":       rejectedTotal,
		"last_rejections":      recent,
	}
}
