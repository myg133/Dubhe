package northbound

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"agentos/core/hub"
)

func trimSituationData(data map[string]any) map[string]any {
	return map[string]any{
		"entity_id": data["entity_id"], "last_seen_ms": data["last_seen_ms"],
		"event_count": data["event_count"], "sensitivity": data["sensitivity"], "trimmed": true,
	}
}

func copyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+2)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *Server) dispatchEvent(ev hub.Event) {
	matchedCallbacks := s.dispatchCallbacks(ev)
	sessions := s.sessionsNotSuppressed(s.store.ListSessions(), matchedCallbacks)
	for _, sess := range sessions {
		ident := sess.Identity
		switch ev.Topic {
		case "tasks":
			if ident.Subject == ev.Requester {
				if !allowedForCeiling(ident.MaxSensitivity, ev.Sensitivity) {
					continue
				}
				typ := TypeTaskProgress
				if terminal, _ := ev.Data["terminal"].(bool); terminal {
					typ = TypeTaskTerminal
				}
				env, err := NewEnvelope(typ, sess.ID, "", "", copyMap(ev.Data))
				if err == nil {
					s.deliverToSession(sess, env, "tasks")
				}
			}
		case "approvals":
			status, _ := ev.Data["status"].(string)
			if status == "pending" && s.backend.ApproverEligible(ident) && ident.Subject != ev.Requester && allowedForCeiling(ident.MaxSensitivity, ev.Sensitivity) {
				payload := copyMap(ev.Data)
				argsDigest, _ := payload["args_digest"].(string)
				expires := int64(0)
				if v, ok := payload["expires_at_ms"].(float64); ok {
					expires = int64(v)
				} else if v, ok := payload["expires_at_ms"].(int64); ok {
					expires = v
				}
				if ticket, terr := s.backend.SignTicket(ev.ApprovalID, argsDigest, expires); terr == nil {
					payload["ticket"] = ticket
					if !sess.Caps.ApprovalUI {
						payload["out_of_band_url"] = s.oobURL(ev.ApprovalID, ticket)
						payload["approval_url"] = payload["out_of_band_url"]
						payload["approval_mode"] = "out_of_band_link"
					}
				}
				env, err := NewEnvelope(TypeApprovalRequest, sess.ID, "", "", payload)
				if err == nil {
					s.deliverToSession(sess, env, "approvals")
				}
			}
		case "notices":
			if s.backend.ApproverEligible(ident) && ident.Subject != ev.Requester && allowedForCeiling(ident.MaxSensitivity, ev.Sensitivity) {
				payload := copyMap(ev.Data)
				if !sess.Caps.ApprovalUI {
					if argsDigest, ok := payload["args_digest"].(string); ok {
						if id, ok2 := payload["approval_id"].(string); ok2 {
							if ticket, terr := s.backend.SignTicket(id, argsDigest, 0); terr == nil {
								payload["out_of_band_url"] = s.oobURL(id, ticket)
								payload["ticket"] = ticket
							}
						}
					}
				}
				env, err := NewEnvelope(TypeNoticeProactive, sess.ID, "", "", payload)
				if err == nil {
					s.deliverToSession(sess, env, "notices")
				}
			}
			continue
		}
		if !s.sessionSubscribed(sess, ev.Topic, ev) {
			continue
		}
		if ev.Topic == "situation" {
			data, ok := situationEventFor(ident, ev)
			if !ok {
				continue
			}
			env, err := NewEnvelope(TypeSubscriptionPush, sess.ID, "", "", map[string]any{
				"topic": ev.Topic, "seq": ev.Seq, "data": data, "sensitivity": ev.Sensitivity,
			})
			if err == nil {
				s.deliverToSession(sess, env, ev.Topic)
			}
			continue
		}
		if !canSeeTopicEvent(ident, ev) {
			continue
		}
		data := ev.Data
		if !allowedForCeiling(ident.MaxSensitivity, ev.Sensitivity) {
			continue
		}
		env, err := NewEnvelope(TypeSubscriptionPush, sess.ID, "", "", map[string]any{
			"topic": ev.Topic, "seq": ev.Seq, "data": data, "sensitivity": ev.Sensitivity,
		})
		if err == nil {
			s.deliverToSession(sess, env, ev.Topic)
		}
	}
}

func situationEventFor(ident hub.Identity, ev hub.Event) (map[string]any, bool) {
	data := ev.Data
	if data == nil {
		data = map[string]any{}
	}
	if structured, ok := data["structured"].(bool); ok && structured {
		hint := map[string]any{"structured": true}
		if rev, ok := data["revision"]; ok {
			hint["revision"] = rev
		}
		return hint, true
	}
	deptID, _ := data["dept_id"].(string)
	deptHash, _ := data["dept_hash"].(string)
	if !eventDeptAllowed(ident.DeptID, deptID, deptHash) {
		return nil, false
	}
	sens, _ := data["sensitivity"].(string)
	if strings.TrimSpace(sens) == "" {
		sens = ev.Sensitivity
	}
	if !allowedForCeiling(ident.MaxSensitivity, sens) {
		return trimSituationData(data), true
	}
	return data, true
}

func eventDeptAllowed(callerDept, deptID, deptHash string) bool {
	plain := strings.TrimSpace(deptID)
	hash := strings.TrimSpace(deptHash)
	callerDept = strings.TrimSpace(callerDept)
	if plain == "" && hash == "" {
		return true
	}
	if plain != "" {
		return callerDept != "" && plain == callerDept
	}
	if callerDept == "" {
		return false
	}
	raw, _ := json.Marshal(callerDept)
	sum := sha256.Sum256(raw)
	return hash == "sha256:"+hex.EncodeToString(sum[:])
}

func allowedForCeiling(ceiling, required string) bool {
	req := strings.ToUpper(strings.TrimSpace(required))
	if req == "" {
		req = "S3"
	}
	reqRank := 3
	switch req {
	case "S0":
		reqRank = 0
	case "S1":
		reqRank = 1
	case "S2":
		reqRank = 2
	case "S3":
		reqRank = 3
	default:
		reqRank = 3
	}
	ceilRank := 0
	switch strings.ToUpper(strings.TrimSpace(ceiling)) {
	case "S0":
		ceilRank = 0
	case "S1":
		ceilRank = 1
	case "S2":
		ceilRank = 2
	case "S3":
		ceilRank = 3
	default:
		ceilRank = 0
	}
	return reqRank <= ceilRank
}
