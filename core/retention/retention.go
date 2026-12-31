package retention

import (
	"encoding/json"
	"fmt"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const dayMs int64 = 86_400_000

type Stats struct {
	DryRun            bool   `json:"dry_run"`
	EventsDeleted     int    `json:"events_deleted"`
	EventSrcDeleted   int    `json:"event_src_deleted"`
	DedupDeleted      int    `json:"dedup_deleted"`
	FunnelSeenDeleted int    `json:"funnel_seen_deleted"`
	ReceiptsDeleted   int    `json:"receipts_deleted"`
	ApprovalsExpired  int    `json:"approvals_expired"`
	ApprovalsDeleted  int    `json:"approvals_deleted"`
	TasksArchived     int    `json:"tasks_archived"`
	UnknownArchived   int    `json:"unknown_archived"`
	AuditArchived     int    `json:"audit_archived"`
	AuditColdSeq      uint64 `json:"audit_cold_seq"`
	MemoriesArchived  int    `json:"memories_archived"`
	CallbackInboxDel  int    `json:"callback_inbox_deleted"`
	CallbackSubsDel   int    `json:"callback_subs_deleted"`
	CallbackChallsDel int    `json:"callback_challenges_deleted"`
}

func cutoffMs(nowMs int64, days int64) (int64, bool) {
	if days < 0 {
		return 0, false
	}
	if days == 0 {
		return 0, false
	}
	return nowMs - days*dayMs, true
}

func eventIndexKeysToDelete(srcIdx *store.Bucket, ev *pb.Event, seq uint64) [][]byte {
	var out [][]byte
	for _, k := range [][]byte{
		store.EventSrcKey(ev.TouchpointId, ev.Source, ev.Cursor),
		store.LegacyEventSrcKey(ev.Source, ev.Cursor),
	} {
		if v := srcIdx.Get(k); v != nil && len(v) == 8 && store.DecodeBE64(v) == seq {
			out = append(out, k)
		}
	}
	return out
}

func Cleanup(cfg *config.Config, st *store.Store, au *audit.Logger, nowMs int64) (Stats, error) {
	return CleanupWithOptions(cfg, st, au, nowMs, false)
}

func CleanupWithOptions(cfg *config.Config, st *store.Store, au *audit.Logger, nowMs int64, dryRun bool) (Stats, error) {
	var stats Stats
	stats.DryRun = dryRun
	maxEvents := cfg.EventLogMaxEvents

	var minConsumer uint64
	var lastSeq uint64
	revealed := false
	if err := st.View(func(tx *store.Tx) error {
		lastSeq = store.DecodeBE64(tx.Bucket([]byte(store.BMeta)).Get([]byte("evt_seq")))
		minConsumer = lastSeq
		seen := false
		err := tx.Bucket([]byte(store.BConsumers)).ForEach(func(k, v []byte) error {
			cur := store.DecodeBE64(v)
			if !seen || cur < minConsumer {
				minConsumer = cur
			}
			seen = true
			return nil
		})
		revealed = seen
		return err
	}); err != nil {
		return stats, err
	}
	if !revealed {
		minConsumer = lastSeq
	}

	ageCutoff, ageEnabled := cutoffMs(nowMs, cfg.Retention.EventRetentionDays)
	if ageEnabled || maxEvents > 0 {
		if err := st.Update(func(tx *store.Tx) error {
			events := tx.Bucket([]byte(store.BEvents))
			srcIdx := tx.Bucket([]byte(store.BEventSrc))
			acked := tx.Bucket([]byte(store.BAcked))
			ackedMap := map[string]int64{}
			_ = acked.ForEach(func(k, v []byte) error {
				ackedMap[string(k)] = int64(store.DecodeBE64(v))
				return nil
			})
			c := events.Cursor()
			var delEvents [][]byte
			var delSrc [][]byte
			for k, v := c.First(); k != nil; k, v = c.Next() {
				if len(k) != 8 {
					continue
				}
				seq := store.DecodeBE64(k)
				if seq > minConsumer {
					continue
				}
				var rec store.EventRecord
				if err := json.Unmarshal(v, &rec); err != nil {
					continue
				}
				expiredAge := ageEnabled && rec.ReceivedAtMs > 0 && rec.ReceivedAtMs <= ageCutoff
				expiredCount := maxEvents > 0 && lastSeq > uint64(maxEvents) && seq <= lastSeq-uint64(maxEvents)
				if !expiredAge && !expiredCount {
					continue
				}
				ev, err := rec.EventPB()
				if err != nil {
					continue
				}
				if a, ok := ackedMap[string(store.AckedKey(ev.TouchpointId, ev.Source))]; !ok || a < ev.Cursor {
					continue
				}
				delEvents = append(delEvents, append([]byte(nil), k...))
				if keys := eventIndexKeysToDelete(srcIdx, ev, seq); len(keys) > 0 {
					delSrc = append(delSrc, keys...)
				}
			}
			for _, k := range delEvents {
				if !dryRun {
					if err := events.Delete(k); err != nil {
						return err
					}
				}
				stats.EventsDeleted++
			}
			for _, k := range delSrc {
				if !dryRun {
					if err := srcIdx.Delete(k); err != nil {
						return err
					}
				}
				stats.EventSrcDeleted++
			}
			return nil
		}); err != nil {
			return stats, err
		}
	}

	if err := st.Update(func(tx *store.Tx) error {
		dedup := tx.Bucket([]byte(store.BDedup))
		kv := tx.Bucket([]byte(store.BKv))
		c := dedup.Cursor()
		var del [][]byte
		var keys []string
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var d store.DedupRecord
			if err := json.Unmarshal(v, &d); err != nil {
				continue
			}
			if d.ExpiresAtMs > 0 && d.ExpiresAtMs <= nowMs {
				del = append(del, append([]byte(nil), k...))
				keys = append(keys, string(k))
			}
		}
		for i, k := range del {
			if !dryRun {
				if err := dedup.Delete(k); err != nil {
					return err
				}
			}
			stats.DedupDeleted++
			if kv.Get([]byte("funnel_seen:"+keys[i])) != nil {
				if !dryRun {
					if err := kv.Delete([]byte("funnel_seen:" + keys[i])); err != nil {
						return err
					}
				}
				stats.FunnelSeenDeleted++
			}
		}
		if !ageEnabled {
			return nil
		}
		kvC := kv.Cursor()
		for k, _ := kvC.First(); k != nil; k, _ = kvC.Next() {
			ks := string(k)
			if len(ks) <= len("funnel_seen:") || ks[:len("funnel_seen:")] != "funnel_seen:" {
				continue
			}
			dk := ks[len("funnel_seen:"):]
			if dedup.Get([]byte(dk)) == nil {
				if !dryRun {
					if err := kv.Delete(append([]byte(nil), k...)); err != nil {
						return err
					}
				}
				stats.FunnelSeenDeleted++
			}
		}
		return nil
	}); err != nil {
		return stats, err
	}

	receiptCutoff, receiptEnabled := cutoffMs(nowMs, cfg.Retention.ReceiptRetentionDays)
	if receiptEnabled {
		if err := st.Update(func(tx *store.Tx) error {
			b := tx.Bucket([]byte(store.BReceipts))
			c := b.Cursor()
			var del [][]byte
			for k, v := c.First(); k != nil; k, v = c.Next() {
				var r pb.Receipt
				if err := store.UnmarshalProto(v, &r); err != nil {
					continue
				}
				ts := r.FinishedAtMs
				if ts == 0 {
					ts = r.StartedAtMs
				}
				if ts > 0 && ts <= receiptCutoff {
					del = append(del, append([]byte(nil), k...))
				}
			}
			for _, k := range del {
				if !dryRun {
					if err := b.Delete(k); err != nil {
						return err
					}
				}
				stats.ReceiptsDeleted++
			}
			return nil
		}); err != nil {
			return stats, err
		}
	}

	apprCutoff, apprEnabled := cutoffMs(nowMs, cfg.Retention.ApprovalRetentionDays)
	if err := st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BApprovals))
		c := b.Cursor()
		type apprRec = governance.ApprovalRecord
		var del [][]byte
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var rec apprRec
			if err := json.Unmarshal(v, &rec); err != nil {
				continue
			}
			if rec.Status == "pending" && rec.ExpiresAtMs > 0 && rec.ExpiresAtMs <= nowMs {
				rec.Status = "expired"
				rec.DecidedAtMs = nowMs
				raw, err := json.Marshal(&rec)
				if err == nil {
					if !dryRun {
						if err := b.Put(append([]byte(nil), k...), raw); err != nil {
							return err
						}
					}
					stats.ApprovalsExpired++
				}
				if apprEnabled && rec.ExpiresAtMs <= apprCutoff {
					del = append(del, append([]byte(nil), k...))
				}
				continue
			}
			if !apprEnabled || rec.Status == "pending" {
				continue
			}
			ts := rec.DecidedAtMs
			if ts == 0 {
				ts = rec.CreatedAtMs
			}
			if ts > 0 && ts <= apprCutoff {
				del = append(del, append([]byte(nil), k...))
			}
		}
		for _, k := range del {
			if !dryRun {
				if err := b.Delete(k); err != nil {
					return err
				}
			}
			stats.ApprovalsDeleted++
		}
		return nil
	}); err != nil {
		return stats, err
	}

	taskCutoff, taskEnabled := cutoffMs(nowMs, cfg.Retention.TaskRetentionDays)
	if taskEnabled {
		if err := st.Update(func(tx *store.Tx) error {
			b := tx.Bucket([]byte(store.BTasks))
			arch := tx.Bucket([]byte(store.BArchive))
			c := b.Cursor()
			type taskRec struct {
				TaskID        string   `json:"task_id"`
				RunID         string   `json:"run_id"`
				Status        string   `json:"status"`
				Reason        string   `json:"reason"`
				TriggerID     string   `json:"trigger_id"`
				DeptID        string   `json:"dept_id"`
				Requester     string   `json:"requester"`
				IntentSummary string   `json:"intent_summary"`
				ApprovalIDs   []string `json:"approval_ids"`
				ReceiptIDs    []string `json:"receipt_ids"`
				CreatedAtMs   int64    `json:"created_at_ms"`
				FinishedAtMs  int64    `json:"finished_at_ms"`
				UpdatedAtMs   int64    `json:"updated_at_ms"`
			}
			var dels [][]byte
			for k, v := c.First(); k != nil; k, v = c.Next() {
				var rec taskRec
				if err := json.Unmarshal(v, &rec); err != nil {
					continue
				}
				switch rec.Status {
				case "succeeded", "failed", "canceled", "rejected":
				default:
					continue
				}
				ts := rec.FinishedAtMs
				if ts == 0 {
					ts = rec.UpdatedAtMs
				}
				if ts == 0 || ts > taskCutoff {
					continue
				}
				summary := map[string]any{
					"type": "task", "task_id": rec.TaskID, "run_id": rec.RunID, "status": rec.Status,
					"reason": rec.Reason, "trigger_id": rec.TriggerID, "dept_id": rec.DeptID,
					"requester": rec.Requester, "intent_summary": rec.IntentSummary,
					"approval_ids": rec.ApprovalIDs, "receipt_ids": rec.ReceiptIDs,
					"created_at_ms": rec.CreatedAtMs, "finished_at_ms": rec.FinishedAtMs, "archived_at_ms": nowMs,
				}
				if !dryRun {
					if err := store.PutJSON(arch, "task:"+rec.TaskID, summary); err != nil {
						return err
					}
				}
				dels = append(dels, append([]byte(nil), k...))
			}
			for _, k := range dels {
				if !dryRun {
					if err := b.Delete(k); err != nil {
						return err
					}
				}
				stats.TasksArchived++
			}
			return nil
		}); err != nil {
			return stats, err
		}
	}

	unknownCutoff, unknownEnabled := cutoffMs(nowMs, cfg.Retention.UnknownRetentionDays)
	if unknownEnabled {
		if err := st.Update(func(tx *store.Tx) error {
			b := tx.Bucket([]byte(store.BUnknown))
			arch := tx.Bucket([]byte(store.BArchive))
			c := b.Cursor()
			type unkRec struct {
				TaskID       string `json:"task_id"`
				RunID        string `json:"run_id"`
				StepID       string `json:"step_id"`
				ToolName     string `json:"tool_name"`
				TouchpointID string `json:"touchpoint_id"`
				Status       string `json:"status"`
				CreatedAtMs  int64  `json:"created_at_ms"`
				ResolvedAtMs int64  `json:"resolved_at_ms"`
				Resolution   string `json:"resolution"`
			}
			var dels [][]byte
			for k, v := c.First(); k != nil; k, v = c.Next() {
				var rec unkRec
				if err := json.Unmarshal(v, &rec); err != nil {
					continue
				}
				ts := rec.CreatedAtMs
				if rec.ResolvedAtMs > 0 {
					ts = rec.ResolvedAtMs
				}
				if ts == 0 || ts > unknownCutoff {
					continue
				}
				summary := map[string]any{
					"type": "unknown", "task_id": rec.TaskID, "run_id": rec.RunID, "step_id": rec.StepID,
					"tool_name": rec.ToolName, "touchpoint_id": rec.TouchpointID, "status": rec.Status,
					"resolution": rec.Resolution, "archived_at_ms": nowMs,
				}
				if !dryRun {
					if err := store.PutJSON(arch, "unknown:"+rec.TaskID+"/"+rec.RunID+"/"+rec.StepID, summary); err != nil {
						return err
					}
				}
				dels = append(dels, append([]byte(nil), k...))
			}
			for _, k := range dels {
				if !dryRun {
					if err := b.Delete(k); err != nil {
						return err
					}
				}
				stats.UnknownArchived++
			}
			return nil
		}); err != nil {
			return stats, err
		}
	}

	auditCutoff, auditEnabled := cutoffMs(nowMs, cfg.Retention.AuditHotRetentionDays)
	if auditEnabled && au != nil {
		if dryRun {
			n, coldSeq, err := au.CountArchiveBefore(auditCutoff)
			if err != nil {
				return stats, err
			}
			stats.AuditArchived = n
			stats.AuditColdSeq = coldSeq
		} else {
			n, coldSeq, err := au.ArchiveBefore(auditCutoff)
			if err != nil {
				return stats, err
			}
			stats.AuditArchived = n
			stats.AuditColdSeq = coldSeq
		}
	}

	if err := cleanupAux(cfg, st, au, nowMs, dryRun, &stats); err != nil {
		return stats, err
	}

	if !dryRun && au != nil {
		detail, _ := json.Marshal(stats)
		if _, err := au.Append(audit.Record{
			EventType:   audit.TypeAdmin,
			RequesterID: "system:retention",
			Principal:   &audit.Principal{UserID: "system:retention", ClientID: "core", AgentID: "star-core"},
			Decision:    "retention_cleanup",
			Detail:      fmt.Sprintf("at_ms=%d stats=%s", nowMs, string(detail)),
		}); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func DefaultNowMs() int64 { return time.Now().UnixMilli() }
