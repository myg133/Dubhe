package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"agentos/core/store"
)

func toMap(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func mStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		switch t := v.(type) {
		case string:
			return t
		case float64:
			return fmt.Sprintf("%g", t)
		case bool:
			if t {
				return "true"
			}
			return "false"
		}
	}
	return ""
}

func mInt(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	}
	return 0
}

func mFloat(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return v
	case int64:
		return float64(v)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f
	}
	return 0
}

func mBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	if v, ok := m[key].(bool); ok {
		return v
	}
	return false
}

func mStrings(m map[string]any, key string) []string {
	if m == nil {
		return []string{}
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return []string{}
	}
	arr, ok := raw.([]any)
	if !ok {
		if ss, ok := raw.([]string); ok {
			return append([]string(nil), ss...)
		}
		return []string{}
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func mJSON(m map[string]any, key, def string) string {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return def
	}
	return string(raw)
}

func mRawJSON(raw []byte, key, def string) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return def
	}
	v, ok := m[key]
	if !ok || len(v) == 0 || string(v) == "null" {
		return def
	}
	return string(v)
}

func upsertManifest(ctx context.Context, tx pgx.Tx, m map[string]any) error {
	if len(m) == 0 {
		return nil
	}
	manifestID := mStr(m, "manifest_id")
	if manifestID == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO manifests (manifest_id, task_id, run_id, dept_id, requester, trigger_source, intent_summary, active_skill_ref, refs, tool_schema_digests, model_profile, policy_decision, policy_version, approval_tickets, budget, step_ids, manifest_hash, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10::jsonb,$11,$12,$13,$14,$15::jsonb,$16,$17,$18)
ON CONFLICT (manifest_id) DO UPDATE SET task_id=EXCLUDED.task_id, run_id=EXCLUDED.run_id, dept_id=EXCLUDED.dept_id, requester=EXCLUDED.requester, trigger_source=EXCLUDED.trigger_source, intent_summary=EXCLUDED.intent_summary, active_skill_ref=EXCLUDED.active_skill_ref, refs=EXCLUDED.refs, tool_schema_digests=EXCLUDED.tool_schema_digests, model_profile=EXCLUDED.model_profile, policy_decision=EXCLUDED.policy_decision, policy_version=EXCLUDED.policy_version, approval_tickets=EXCLUDED.approval_tickets, budget=EXCLUDED.budget, step_ids=EXCLUDED.step_ids, manifest_hash=EXCLUDED.manifest_hash`,
		manifestID, mStr(m, "task_id"), mStr(m, "run_id"), mStr(m, "dept_id"), mStr(m, "requester"),
		mStr(m, "trigger_source"), mStr(m, "intent_summary"), mStr(m, "active_skill_ref"),
		mJSON(m, "refs", "[]"), mJSON(m, "tool_schema_digests", "{}"), mStr(m, "model_profile"),
		mStr(m, "policy_decision"), mStr(m, "policy_version"), mStrings(m, "approval_tickets"),
		mJSON(m, "budget", "{}"), mStrings(m, "step_ids"), mStr(m, "manifest_hash"), mInt(m, "created_at_ms"))
	return err
}

func ProjectRow(ctx context.Context, tx pgx.Tx, bucket string, key, value []byte) error {
	return projectRow(ctx, tx, bucket, key, value, false)
}

func projectAcked(ctx context.Context, tx pgx.Tx, key, value []byte, deleted bool) error {
	touchpointID, source, ok := store.SplitAckedKey(key)
	if !ok {
		return nil
	}
	if deleted {
		_, err := tx.Exec(ctx, `DELETE FROM source_cursors WHERE touchpoint_id = $1 AND source = $2`, touchpointID, source)
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO source_cursors (touchpoint_id, source, acked_cursor, updated_at) VALUES ($1,$2,$3,floor(extract(epoch from clock_timestamp())*1000)::bigint)
ON CONFLICT (touchpoint_id, source) DO UPDATE SET acked_cursor=EXCLUDED.acked_cursor, updated_at=EXCLUDED.updated_at`, touchpointID, source, beInt64(value))
	return err
}

func projectRow(ctx context.Context, tx pgx.Tx, bucket string, key, value []byte, deleted bool) error {
	switch bucket {
	case store.BEvents:
		seq := int64(beUint64(key))
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM events_log WHERE seq = $1`, seq)
			return err
		}
		rec := toMap(value)
		if s := mInt(rec, "seq"); s > 0 {
			seq = s
		}
		ev := toMap([]byte(mRawJSON(value, "event", "{}")))
		payload := mJSON(ev, "payload", "{}")
		if encoded, ok := ev["payload"].(string); ok && encoded != "" {
			if decoded, derr := base64.StdEncoding.DecodeString(encoded); derr == nil && json.Valid(decoded) {
				payload = string(decoded)
			}
		}
		priority := ev["priority"]
		prio := ""
		if p, ok := priority.(string); ok {
			prio = p
		} else if priority != nil {
			prio = fmt.Sprintf("%v", priority)
		}
		replay := mBool(ev, "replay")
		_, err := tx.Exec(ctx, `INSERT INTO events_log (seq, received_at, source, cursor, touchpoint_id, event_type, priority, sensitivity, dedup_key, payload, trace_id, replay)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,$12)
ON CONFLICT (seq) DO UPDATE SET received_at=EXCLUDED.received_at, source=EXCLUDED.source, cursor=EXCLUDED.cursor, touchpoint_id=EXCLUDED.touchpoint_id, event_type=EXCLUDED.event_type, priority=EXCLUDED.priority, sensitivity=EXCLUDED.sensitivity, dedup_key=EXCLUDED.dedup_key, payload=EXCLUDED.payload, trace_id=EXCLUDED.trace_id, replay=EXCLUDED.replay`,
			seq, mInt(rec, "received_at_ms"), mStr(ev, "source"), mInt(ev, "cursor"),
			mStr(ev, "touchpoint_id"), mStr(ev, "event_type"), prio, mStr(ev, "sensitivity"),
			mStr(ev, "dedup_key"), payload, mStr(ev, "trace_id"), replay)
		return err
	case store.BAcked:
		return projectAcked(ctx, tx, key, value, deleted)
	case store.BConsumers:
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM consumer_cursors WHERE consumer_name = $1`, string(key))
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO consumer_cursors (consumer_name, cursor_seq, updated_at) VALUES ($1,$2,floor(extract(epoch from clock_timestamp())*1000)::bigint)
ON CONFLICT (consumer_name) DO UPDATE SET cursor_seq=EXCLUDED.cursor_seq, updated_at=EXCLUDED.updated_at`, string(key), beInt64(value))
		return err
	case store.BDedup:
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM dedup_keys WHERE dedup_key = $1`, string(key))
			return err
		}
		m := toMap(value)
		_, err := tx.Exec(ctx, `INSERT INTO dedup_keys (dedup_key, seq, source, cursor, expires_at) VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (dedup_key) DO UPDATE SET seq=EXCLUDED.seq, source=EXCLUDED.source, cursor=EXCLUDED.cursor, expires_at=EXCLUDED.expires_at`,
			string(key), mInt(m, "seq"), mStr(m, "source"), mInt(m, "cursor"), mInt(m, "expires_at_ms"))
		return err
	case store.BTasks:
		taskID := string(key)
		if deleted {
			if _, err := tx.Exec(ctx, `DELETE FROM task_steps WHERE task_id = $1`, taskID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `DELETE FROM tasks WHERE task_id = $1`, taskID)
			return err
		}
		m := toMap(value)
		if id := mStr(m, "task_id"); id != "" {
			taskID = id
		}
		manifestID := ""
		if rawManifest, ok := m["manifest"]; ok && rawManifest != nil {
			if mm, ok := rawManifest.(map[string]any); ok {
				manifestID = mStr(mm, "manifest_id")
				if err := upsertManifest(ctx, tx, mm); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO tasks (task_id, run_id, status, reason, trigger_id, policy_version, dept_id, requester, intent_summary, skill_ref, model_profile, budget, steps, approval_ids, receipt_ids, manifest_id, reconciled, unknown_reconciliation, created_at, updated_at, finished_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::jsonb,$13::jsonb,$14,$15,$16,$17,$18,$19,$20,$21)
ON CONFLICT (task_id) DO UPDATE SET run_id=EXCLUDED.run_id, status=EXCLUDED.status, reason=EXCLUDED.reason, trigger_id=EXCLUDED.trigger_id, policy_version=EXCLUDED.policy_version, dept_id=EXCLUDED.dept_id, requester=EXCLUDED.requester, intent_summary=EXCLUDED.intent_summary, skill_ref=EXCLUDED.skill_ref, model_profile=EXCLUDED.model_profile, budget=EXCLUDED.budget, steps=EXCLUDED.steps, approval_ids=EXCLUDED.approval_ids, receipt_ids=EXCLUDED.receipt_ids, manifest_id=EXCLUDED.manifest_id, reconciled=EXCLUDED.reconciled, unknown_reconciliation=EXCLUDED.unknown_reconciliation, created_at=EXCLUDED.created_at, updated_at=EXCLUDED.updated_at, finished_at=EXCLUDED.finished_at`,
			taskID, mStr(m, "run_id"), mStr(m, "status"), mStr(m, "reason"), mStr(m, "trigger_id"),
			mStr(m, "policy_version"), mStr(m, "dept_id"), mStr(m, "requester"), mStr(m, "intent_summary"),
			mStr(m, "skill_ref"), mStr(m, "model_profile"), mJSON(m, "budget", "{}"), mJSON(m, "steps", "[]"),
			mStrings(m, "approval_ids"), mStrings(m, "receipt_ids"), manifestID, mBool(m, "reconciled"),
			mBool(m, "unknown_reconciliation"), mInt(m, "created_at_ms"), mInt(m, "updated_at_ms"), mInt(m, "finished_at_ms"))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM task_steps WHERE task_id = $1`, taskID); err != nil {
			return err
		}
		steps, _ := m["steps"].([]any)
		runID := mStr(m, "run_id")
		for i, rawStep := range steps {
			sm, ok := rawStep.(map[string]any)
			if !ok {
				continue
			}
			_, err := tx.Exec(ctx, `INSERT INTO task_steps (task_id, run_id, step_id, idx, tool_name, params, args_digest, idempotency_key, status, approval_id, receipt_id, attempts, started_at, finished_at)
VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9,$10,$11,$12,$13,$14)
ON CONFLICT (task_id, run_id, step_id) DO UPDATE SET idx=EXCLUDED.idx, tool_name=EXCLUDED.tool_name, params=EXCLUDED.params, args_digest=EXCLUDED.args_digest, idempotency_key=EXCLUDED.idempotency_key, status=EXCLUDED.status, approval_id=EXCLUDED.approval_id, receipt_id=EXCLUDED.receipt_id, attempts=EXCLUDED.attempts, started_at=EXCLUDED.started_at, finished_at=EXCLUDED.finished_at`,
				taskID, runID, mStr(sm, "step_id"), i, mStr(sm, "tool_name"), mJSON(sm, "params", "{}"),
				mStr(sm, "args_digest"), mStr(sm, "idempotency_key"), mStr(sm, "status"),
				mStr(sm, "approval_id"), mStr(sm, "receipt_id"), int(mInt(sm, "attempts")),
				mInt(sm, "started_at_ms"), mInt(sm, "finished_at_ms"))
			if err != nil {
				return err
			}
		}
		return nil
	case store.BApprovals:
		approvalID := string(key)
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM approvals WHERE approval_id = $1`, approvalID)
			return err
		}
		m := toMap(value)
		if id := mStr(m, "approval_id"); id != "" {
			approvalID = id
		}
		credential := mRawJSON(value, "credential", "")
		var cred any
		if credential != "" {
			cred = credential
		}
		_, err := tx.Exec(ctx, `INSERT INTO approvals (approval_id, task_id, run_id, step_id, tool_name, touchpoint_id, args_digest, idempotency_key, request_summary, risk, side_effect, rollback, requester, dept_id, status, required_approvals, approvers, actions, created_at, expires_at, decided_at, credential)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18::jsonb,$19,$20,$21,$22::jsonb)
ON CONFLICT (approval_id) DO UPDATE SET task_id=EXCLUDED.task_id, run_id=EXCLUDED.run_id, step_id=EXCLUDED.step_id, tool_name=EXCLUDED.tool_name, touchpoint_id=EXCLUDED.touchpoint_id, args_digest=EXCLUDED.args_digest, idempotency_key=EXCLUDED.idempotency_key, request_summary=EXCLUDED.request_summary, risk=EXCLUDED.risk, side_effect=EXCLUDED.side_effect, rollback=EXCLUDED.rollback, requester=EXCLUDED.requester, dept_id=EXCLUDED.dept_id, status=EXCLUDED.status, required_approvals=EXCLUDED.required_approvals, approvers=EXCLUDED.approvers, actions=EXCLUDED.actions, created_at=EXCLUDED.created_at, expires_at=EXCLUDED.expires_at, decided_at=EXCLUDED.decided_at, credential=EXCLUDED.credential`,
			approvalID, mStr(m, "task_id"), mStr(m, "run_id"), mStr(m, "step_id"), mStr(m, "tool_name"),
			mStr(m, "touchpoint_id"), mStr(m, "args_digest"), mStr(m, "idempotency_key"), mStr(m, "request_summary"),
			mStr(m, "risk"), mStr(m, "side_effect"), mStr(m, "rollback"), mStr(m, "requester"), mStr(m, "dept_id"),
			mStr(m, "status"), int(mInt(m, "required_approvals")), mStrings(m, "approvers"), mJSON(m, "actions", "[]"),
			mInt(m, "created_at_ms"), mInt(m, "expires_at_ms"), mInt(m, "decided_at_ms"), cred)
		return err
	case store.BReceipts:
		idemKey := string(key)
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM receipts WHERE idempotency_key = $1`, idemKey)
			return err
		}
		m := toMap(value)
		receiptID := mStr(m, "receipt_id")
		_, err := tx.Exec(ctx, `INSERT INTO receipts (receipt_id, command_id, task_id, run_id, step_id, idempotency_key, decision, outcome, args_digest, result_digest, side_effect, reconcile_status, receipt, received_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,floor(extract(epoch from clock_timestamp())*1000)::bigint)
ON CONFLICT (receipt_id) DO UPDATE SET command_id=EXCLUDED.command_id, task_id=EXCLUDED.task_id, run_id=EXCLUDED.run_id, step_id=EXCLUDED.step_id, idempotency_key=EXCLUDED.idempotency_key, decision=EXCLUDED.decision, outcome=EXCLUDED.outcome, args_digest=EXCLUDED.args_digest, result_digest=EXCLUDED.result_digest, side_effect=EXCLUDED.side_effect, reconcile_status=EXCLUDED.reconcile_status, receipt=EXCLUDED.receipt, received_at=EXCLUDED.received_at`,
			receiptID, mStr(m, "command_id"), mStr(m, "task_id"), mStr(m, "run_id"), mStr(m, "step_id"),
			idemKey, mStr(m, "decision"), mStr(m, "outcome"), mStr(m, "args_digest"), mStr(m, "result_digest"),
			mBool(m, "side_effect"), mStr(m, "reconcile_status"), string(value))
		return err
	case store.BUnknown:
		parts := strings.Split(string(key), "/")
		taskID, runID, stepID := "", "", ""
		if len(parts) > 0 {
			taskID = parts[0]
		}
		if len(parts) > 1 {
			runID = parts[1]
		}
		if len(parts) > 2 {
			stepID = parts[2]
		}
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM unknown_queue WHERE task_id=$1 AND run_id=$2 AND step_id=$3`, taskID, runID, stepID)
			return err
		}
		m := toMap(value)
		if s := mStr(m, "task_id"); s != "" {
			taskID = s
		}
		if s := mStr(m, "run_id"); s != "" {
			runID = s
		}
		if s := mStr(m, "step_id"); s != "" {
			stepID = s
		}
		_, err := tx.Exec(ctx, `INSERT INTO unknown_queue (task_id, run_id, step_id, tool_name, touchpoint_id, idempotency_key, args_digest, reason, trace_id, status, resolution, created_at, resolved_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
ON CONFLICT (task_id, run_id, step_id) DO UPDATE SET tool_name=EXCLUDED.tool_name, touchpoint_id=EXCLUDED.touchpoint_id, idempotency_key=EXCLUDED.idempotency_key, args_digest=EXCLUDED.args_digest, reason=EXCLUDED.reason, trace_id=EXCLUDED.trace_id, status=EXCLUDED.status, resolution=EXCLUDED.resolution, created_at=EXCLUDED.created_at, resolved_at=EXCLUDED.resolved_at`,
			taskID, runID, stepID, mStr(m, "tool_name"), mStr(m, "touchpoint_id"), mStr(m, "idempotency_key"),
			mStr(m, "args_digest"), mStr(m, "reason"), mStr(m, "trace_id"), mStr(m, "status"),
			mStr(m, "resolution"), mInt(m, "created_at_ms"), mInt(m, "resolved_at_ms"))
		return err
	case store.BAudit:
		seq := int64(beUint64(key))
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE seq = $1`, seq)
			return err
		}
		m := toMap(value)
		if s := mInt(m, "seq"); s > 0 {
			seq = s
		}
		principal := mRawJSON(value, "principal", "")
		var principalArg any
		if principal != "" {
			principalArg = principal
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_log (seq, audit_id, ts, dept_id, requester_id, principal, act_chain, task_id, run_id, step_id, event_type, asset_refs, touchpoint_id, policy_id_version, decision, idempotency_key, args_digest, result_digest, receipt_id, approval_ticket_id, model_profile, token_usage, cost_usd, trace_id, detail, prev_hash, record_hash)
VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27)
ON CONFLICT (seq) DO NOTHING`,
			seq, mStr(m, "audit_id"), mInt(m, "timestamp_ms"), mStr(m, "dept_id"), mStr(m, "requester_id"),
			principalArg, mStrings(m, "act_chain"), mStr(m, "task_id"), mStr(m, "run_id"), mStr(m, "step_id"),
			mStr(m, "event_type"), mStrings(m, "asset_refs"), mStr(m, "touchpoint_id"), mStr(m, "policy_id_version"),
			mStr(m, "decision"), mStr(m, "idempotency_key"), mStr(m, "args_digest"), mStr(m, "result_digest"),
			mStr(m, "receipt_id"), mStr(m, "approval_ticket_id"), mStr(m, "model_profile"),
			mInt(m, "token_usage"), mFloat(m, "cost_usd"), mStr(m, "trace_id"), mStr(m, "detail"),
			mStr(m, "prev_hash"), mStr(m, "record_hash"))
		return err
	case store.BAuditMeta:
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM audit_meta WHERE name = $1`, string(key))
			return err
		}
		val := string(value)
		if len(value) == 8 {
			val = fmt.Sprintf("%d", beUint64(value))
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_meta (name, value) VALUES ($1,$2) ON CONFLICT (name) DO UPDATE SET value=EXCLUDED.value`, string(key), val)
		return err
	case store.BEstop:
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM estop_state WHERE scope_key = $1`, string(key))
			return err
		}
		m := toMap(value)
		_, err := tx.Exec(ctx, `INSERT INTO estop_state (scope_key, scope, target, actor, reason, engaged_at) VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (scope_key) DO UPDATE SET scope=EXCLUDED.scope, target=EXCLUDED.target, actor=EXCLUDED.actor, reason=EXCLUDED.reason, engaged_at=EXCLUDED.engaged_at`,
			string(key), mStr(m, "scope"), mStr(m, "target"), mStr(m, "actor"), mStr(m, "reason"), mInt(m, "engaged_at_ms"))
		return err
	case store.BAssets:
		parts := strings.SplitN(string(key), "@", 2)
		assetID, version := "", ""
		if len(parts) > 0 {
			assetID = parts[0]
		}
		if len(parts) > 1 {
			version = parts[1]
		}
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM assets WHERE asset_id=$1 AND version=$2`, assetID, version)
			return err
		}
		m := toMap(value)
		if s := mStr(m, "asset_id"); s != "" {
			assetID = s
		}
		if s := mStr(m, "version"); s != "" {
			version = s
		}
		_, err := tx.Exec(ctx, `INSERT INTO assets (asset_id, version, type, digest, status, visibility, owner_dept, signature, content_uri, gate_decision, gate_reason, gate_report_id, created_at, updated_at, approved_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
ON CONFLICT (asset_id, version) DO UPDATE SET type=EXCLUDED.type, digest=EXCLUDED.digest, status=EXCLUDED.status, visibility=EXCLUDED.visibility, owner_dept=EXCLUDED.owner_dept, signature=EXCLUDED.signature, content_uri=EXCLUDED.content_uri, gate_decision=EXCLUDED.gate_decision, gate_reason=EXCLUDED.gate_reason, gate_report_id=EXCLUDED.gate_report_id, created_at=EXCLUDED.created_at, updated_at=EXCLUDED.updated_at, approved_at=EXCLUDED.approved_at`,
			assetID, version, mStr(m, "type"), mStr(m, "digest"), mStr(m, "status"), mStr(m, "visibility"),
			mStr(m, "owner_dept"), mStr(m, "signature"), mStr(m, "content_uri"), mStr(m, "gate_decision"),
			mStr(m, "gate_reason"), mStr(m, "gate_report_id"), mInt(m, "created_at_ms"), mInt(m, "updated_at_ms"), mInt(m, "approved_at_ms"))
		return err
	case store.BMemories:
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM memories WHERE memory_id = $1`, string(key))
			return err
		}
		m := toMap(value)
		memID := string(key)
		if s := mStr(m, "memory_id"); s != "" {
			memID = s
		}
		_, err := tx.Exec(ctx, `INSERT INTO memories (memory_id, kind, scope, dept_id, owner_subject, category, content_ref, summary, source_ref, source_task_id, refs, system_id, entity_id, tags, confidence, sensitivity, supersedes_id, valid_until, review_due_at, last_reviewed_at, reviewed_by, status, created_by, created_at, updated_at, archived_at, rejection_reason, digest)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb,$12,$13,$14::jsonb,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28)
ON CONFLICT (memory_id) DO UPDATE SET kind=EXCLUDED.kind, scope=EXCLUDED.scope, dept_id=EXCLUDED.dept_id, owner_subject=EXCLUDED.owner_subject, category=EXCLUDED.category, content_ref=EXCLUDED.content_ref, summary=EXCLUDED.summary, source_ref=EXCLUDED.source_ref, source_task_id=EXCLUDED.source_task_id, refs=EXCLUDED.refs, system_id=EXCLUDED.system_id, entity_id=EXCLUDED.entity_id, tags=EXCLUDED.tags, confidence=EXCLUDED.confidence, sensitivity=EXCLUDED.sensitivity, supersedes_id=EXCLUDED.supersedes_id, valid_until=EXCLUDED.valid_until, review_due_at=EXCLUDED.review_due_at, last_reviewed_at=EXCLUDED.last_reviewed_at, reviewed_by=EXCLUDED.reviewed_by, status=EXCLUDED.status, created_by=EXCLUDED.created_by, created_at=EXCLUDED.created_at, updated_at=EXCLUDED.updated_at, archived_at=EXCLUDED.archived_at, rejection_reason=EXCLUDED.rejection_reason, digest=EXCLUDED.digest`,
			memID, mStr(m, "kind"), mStr(m, "scope"), mStr(m, "dept_id"), mStr(m, "owner_subject"),
			mStr(m, "category"), mStr(m, "content_ref"), mStr(m, "summary"), mStr(m, "source_ref"),
			mStr(m, "source_task_id"), mJSON(m, "refs", "[]"), mStr(m, "system_id"), mStr(m, "entity_id"),
			mJSON(m, "tags", "[]"), mFloat(m, "confidence"), mStr(m, "sensitivity"), mStr(m, "supersedes_id"),
			mInt(m, "valid_until"), mInt(m, "review_due_at"), mInt(m, "last_reviewed_at"), mStr(m, "reviewed_by"),
			mStr(m, "status"), mStr(m, "created_by"), mInt(m, "created_at"), mInt(m, "updated_at"),
			mInt(m, "archived_at"), mStr(m, "rejection_reason"), mStr(m, "digest"))
		return err
	case store.BMemoryUsage:
		usageID := strings.SplitN(string(key), "|", 2)[0]
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM memory_usage WHERE usage_id = $1`, usageID)
			return err
		}
		m := toMap(value)
		if s := mStr(m, "usage_id"); s != "" {
			usageID = s
		}
		_, err := tx.Exec(ctx, `INSERT INTO memory_usage (usage_id, memory_id, kind, task_id, used_at) VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (usage_id) DO UPDATE SET memory_id=EXCLUDED.memory_id, kind=EXCLUDED.kind, task_id=EXCLUDED.task_id, used_at=EXCLUDED.used_at`,
			usageID, mStr(m, "memory_id"), mStr(m, "kind"), mStr(m, "task_id"), mInt(m, "used_at"))
		return err
	case store.BSitCorrections:
		m := toMap(value)
		corrID := string(key)
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM situation_corrections WHERE correction_id = $1`, corrID)
			return err
		}
		if s := mStr(m, "correction_id"); s != "" {
			corrID = s
		}
		_, err := tx.Exec(ctx, `INSERT INTO situation_corrections (correction_id, kind, target_key, changes, actor, dept_id, reason, created_at, audit_id, base_hash)
VALUES ($1,$2,$3,$4::jsonb,$5,$6,$7,$8,$9,$10)
ON CONFLICT (correction_id) DO UPDATE SET kind=EXCLUDED.kind, target_key=EXCLUDED.target_key, changes=EXCLUDED.changes, actor=EXCLUDED.actor, dept_id=EXCLUDED.dept_id, reason=EXCLUDED.reason, created_at=EXCLUDED.created_at, audit_id=EXCLUDED.audit_id, base_hash=EXCLUDED.base_hash`,
			corrID, mStr(m, "kind"), mStr(m, "key"), mJSON(m, "changes", "{}"), mStr(m, "actor"),
			mStr(m, "dept_id"), mStr(m, "reason"), mInt(m, "created_at"), mStr(m, "audit_id"), mStr(m, "base_hash"))
		return err
	case store.BSystems:
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM systems WHERE system_id = $1`, string(key))
			return err
		}
		m := toMap(value)
		_, err := tx.Exec(ctx, `INSERT INTO systems (system_id, name, dept_id, owner, access_levels, touchpoint_id, capability_summary, health, exists, anomaly_count, source, updated_at, confidence, sensitivity, ttl_ms, ttl_at, stale)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
ON CONFLICT (system_id) DO UPDATE SET name=EXCLUDED.name, dept_id=EXCLUDED.dept_id, owner=EXCLUDED.owner, access_levels=EXCLUDED.access_levels, touchpoint_id=EXCLUDED.touchpoint_id, capability_summary=EXCLUDED.capability_summary, health=EXCLUDED.health, exists=EXCLUDED.exists, anomaly_count=EXCLUDED.anomaly_count, source=EXCLUDED.source, updated_at=EXCLUDED.updated_at, confidence=EXCLUDED.confidence, sensitivity=EXCLUDED.sensitivity, ttl_ms=EXCLUDED.ttl_ms, ttl_at=EXCLUDED.ttl_at, stale=EXCLUDED.stale`,
			string(key), mStr(m, "name"), mStr(m, "dept_id"), mStr(m, "owner"), mStrings(m, "access_levels"),
			mStr(m, "touchpoint_id"), mStr(m, "capability_summary"), mStr(m, "health"), mBool(m, "exists"),
			int(mInt(m, "anomaly_count")), mStr(m, "source"), mInt(m, "updated_at"), mFloat(m, "confidence"),
			mStr(m, "sensitivity"), mInt(m, "ttl"), mInt(m, "ttl_at"), mBool(m, "stale"))
		return err
	case store.BSitEntities:
		if deleted {
			parts := strings.SplitN(string(key), "|", 3)
			if len(parts) == 3 {
				_, err := tx.Exec(ctx, `DELETE FROM situation_entities WHERE system_id=$1 AND entity_type=$2 AND entity_id=$3`, parts[0], parts[1], parts[2])
				return err
			}
			return nil
		}
		m := toMap(value)
		_, err := tx.Exec(ctx, `INSERT INTO situation_entities (system_id, entity_type, entity_id, label, state, health, exists, anomaly_count, source, updated_at, confidence, sensitivity, ttl_ms, ttl_at, stale)
VALUES ($1,$2,$3,$4,$5::jsonb,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
ON CONFLICT (system_id, entity_type, entity_id) DO UPDATE SET label=EXCLUDED.label, state=EXCLUDED.state, health=EXCLUDED.health, exists=EXCLUDED.exists, anomaly_count=EXCLUDED.anomaly_count, source=EXCLUDED.source, updated_at=EXCLUDED.updated_at, confidence=EXCLUDED.confidence, sensitivity=EXCLUDED.sensitivity, ttl_ms=EXCLUDED.ttl_ms, ttl_at=EXCLUDED.ttl_at, stale=EXCLUDED.stale`,
			mStr(m, "system_id"), mStr(m, "entity_type"), mStr(m, "entity_id"), mStr(m, "label"), mJSON(m, "state", "{}"),
			mStr(m, "health"), mBool(m, "exists"), int(mInt(m, "anomaly_count")), mStr(m, "source"),
			mInt(m, "updated_at"), mFloat(m, "confidence"), mStr(m, "sensitivity"), mInt(m, "ttl"), mInt(m, "ttl_at"), mBool(m, "stale"))
		return err
	case store.BSitAnomalies:
		if deleted {
			_, err := tx.Exec(ctx, `DELETE FROM situation_anomalies WHERE anomaly_id = $1`, string(key))
			return err
		}
		m := toMap(value)
		anomID := string(key)
		if s := mStr(m, "anomaly_id"); s != "" {
			anomID = s
		}
		_, err := tx.Exec(ctx, `INSERT INTO situation_anomalies (anomaly_id, entity_ref, severity, started_at, source, status, confidence, sensitivity, updated_at, ttl_ms, ttl_at, stale)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
ON CONFLICT (anomaly_id) DO UPDATE SET entity_ref=EXCLUDED.entity_ref, severity=EXCLUDED.severity, started_at=EXCLUDED.started_at, source=EXCLUDED.source, status=EXCLUDED.status, confidence=EXCLUDED.confidence, sensitivity=EXCLUDED.sensitivity, updated_at=EXCLUDED.updated_at, ttl_ms=EXCLUDED.ttl_ms, ttl_at=EXCLUDED.ttl_at, stale=EXCLUDED.stale`,
			anomID, mStr(m, "entity_ref"), mStr(m, "severity"), mInt(m, "started_at"), mStr(m, "source"),
			mStr(m, "status"), mFloat(m, "confidence"), mStr(m, "sensitivity"), mInt(m, "updated_at"),
			mInt(m, "ttl"), mInt(m, "ttl_at"), mBool(m, "stale"))
		return err
	case store.BSitEdges:
		if deleted {
			if strings.HasPrefix(string(key), "h:") {
				return nil
			}
			parts := strings.Split(string(key), "|")
			if len(parts) < 3 {
				return nil
			}
			_, err := tx.Exec(ctx, `DELETE FROM situation_edges WHERE from_ref=$1 AND to_ref=$2 AND edge_type=$3`, parts[0], parts[1], strings.Join(parts[2:], "|"))
			return err
		}
		m := toMap(value)
		fromRef := mStr(m, "from_ref")
		toRef := mStr(m, "to_ref")
		edgeType := mStr(m, "type")
		if (fromRef == "" || toRef == "" || edgeType == "") && !strings.HasPrefix(string(key), "h:") {
			parts := strings.Split(string(key), "|")
			if len(parts) >= 3 {
				fromRef, toRef, edgeType = parts[0], parts[1], strings.Join(parts[2:], "|")
			}
		}
		if fromRef == "" || toRef == "" || edgeType == "" {
			return nil
		}
		_, err := tx.Exec(ctx, `INSERT INTO situation_edges (from_ref, to_ref, edge_type, source, confidence, updated_at, sensitivity, ttl_ms, ttl_at, stale)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
ON CONFLICT (from_ref, to_ref, edge_type) DO UPDATE SET source=EXCLUDED.source, confidence=EXCLUDED.confidence, updated_at=EXCLUDED.updated_at, sensitivity=EXCLUDED.sensitivity, ttl_ms=EXCLUDED.ttl_ms, ttl_at=EXCLUDED.ttl_at, stale=EXCLUDED.stale`,
			fromRef, toRef, edgeType, mStr(m, "source"), mFloat(m, "confidence"), mInt(m, "updated_at"),
			mStr(m, "sensitivity"), mInt(m, "ttl"), mInt(m, "ttl_at"), mBool(m, "stale"))
		return err
	}
	return nil
}
