package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

const migrationLockKey int64 = 7044

var migrationOrder = []struct {
	version string
	sql     string
}{
	{"0001_expand", migrationExpand},
	{"0002_migrate", migrationMigrate},
	{"0003_contract", migrationContract},
	{"0004_drop_legacy", migrationDropLegacy},
	{"0005_touchpoint_scope", migrationTouchpointScope},
}

func ApplyMigrations(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLockKey); err != nil {
		return fmt.Errorf("postgres migration lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrationLockKey)
	}()
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("postgres migration metadata: %w", err)
	}
	rows, err := conn.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("postgres migration versions: %w", err)
	}
	applied := map[string]bool{}
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return fmt.Errorf("postgres migration versions: %w", err)
		}
		applied[version] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("postgres migration versions: %w", err)
	}
	for _, m := range migrationOrder {
		if applied[m.version] {
			continue
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("postgres migration %s begin: %w", m.version, err)
		}
		if _, err := tx.Conn().PgConn().Exec(ctx, m.sql).ReadAll(); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("postgres migration %s: %w", m.version, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1) ON CONFLICT (version) DO NOTHING`, m.version); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("postgres record migration %s: %w", m.version, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("postgres migration %s commit: %w", m.version, err)
		}
	}
	return nil
}

const migrationExpand = `
CREATE TABLE IF NOT EXISTS schema_migrations (
  version text PRIMARY KEY,
  applied_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS kv_store (
  bucket text NOT NULL,
  key bytea NOT NULL,
  value bytea NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (bucket, key)
);

CREATE TABLE IF NOT EXISTS consumer_leases (
  name text PRIMARY KEY,
  owner text NOT NULL,
  expires_at bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS events_log (
  seq bigserial PRIMARY KEY,
  received_at bigint NOT NULL,
  source text NOT NULL,
  cursor bigint NOT NULL,
  touchpoint_id text NOT NULL DEFAULT '',
  event_type text NOT NULL DEFAULT '',
  priority text NOT NULL DEFAULT '',
  sensitivity text NOT NULL DEFAULT '',
  dedup_key text NOT NULL DEFAULT '',
  payload jsonb NOT NULL DEFAULT '{}'::jsonb,
  trace_id text NOT NULL DEFAULT '',
  replay boolean NOT NULL DEFAULT false,
  UNIQUE (source, cursor)
);

CREATE TABLE IF NOT EXISTS source_cursors (
  source text PRIMARY KEY,
  acked_cursor bigint NOT NULL,
  updated_at bigint NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS dedup_keys (
  dedup_key text PRIMARY KEY,
  seq bigint NOT NULL,
  source text NOT NULL DEFAULT '',
  cursor bigint NOT NULL DEFAULT 0,
  expires_at bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS consumer_cursors (
  consumer_name text PRIMARY KEY,
  cursor_seq bigint NOT NULL,
  updated_at bigint NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS tasks (
  task_id text PRIMARY KEY,
  run_id text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  reason text NOT NULL DEFAULT '',
  trigger_id text NOT NULL DEFAULT '',
  policy_version text NOT NULL DEFAULT '',
  dept_id text NOT NULL DEFAULT '',
  requester text NOT NULL DEFAULT '',
  intent_summary text NOT NULL DEFAULT '',
  skill_ref text NOT NULL DEFAULT '',
  model_profile text NOT NULL DEFAULT '',
  budget jsonb NOT NULL DEFAULT '{}'::jsonb,
  steps jsonb NOT NULL DEFAULT '[]'::jsonb,
  approval_ids text[] NOT NULL DEFAULT '{}',
  receipt_ids text[] NOT NULL DEFAULT '{}',
  manifest_id text NOT NULL DEFAULT '',
  reconciled boolean NOT NULL DEFAULT false,
  unknown_reconciliation boolean NOT NULL DEFAULT false,
  created_at bigint NOT NULL DEFAULT 0,
  updated_at bigint NOT NULL DEFAULT 0,
  finished_at bigint NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS task_steps (
  task_id text NOT NULL,
  run_id text NOT NULL,
  step_id text NOT NULL,
  idx integer NOT NULL DEFAULT 0,
  tool_name text NOT NULL DEFAULT '',
  params jsonb NOT NULL DEFAULT '{}'::jsonb,
  args_digest text NOT NULL DEFAULT '',
  idempotency_key text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  approval_id text NOT NULL DEFAULT '',
  receipt_id text NOT NULL DEFAULT '',
  attempts integer NOT NULL DEFAULT 0,
  started_at bigint NOT NULL DEFAULT 0,
  finished_at bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (task_id, run_id, step_id)
);

CREATE TABLE IF NOT EXISTS approvals (
  approval_id text PRIMARY KEY,
  task_id text NOT NULL DEFAULT '',
  run_id text NOT NULL DEFAULT '',
  step_id text NOT NULL DEFAULT '',
  tool_name text NOT NULL DEFAULT '',
  touchpoint_id text NOT NULL DEFAULT '',
  args_digest text NOT NULL DEFAULT '',
  idempotency_key text NOT NULL DEFAULT '',
  request_summary text NOT NULL DEFAULT '',
  risk text NOT NULL DEFAULT '',
  side_effect text NOT NULL DEFAULT '',
  rollback text NOT NULL DEFAULT '',
  requester text NOT NULL DEFAULT '',
  dept_id text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  required_approvals integer NOT NULL DEFAULT 0,
  approvers text[] NOT NULL DEFAULT '{}',
  actions jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_at bigint NOT NULL DEFAULT 0,
  expires_at bigint NOT NULL DEFAULT 0,
  decided_at bigint NOT NULL DEFAULT 0,
  credential jsonb
);

CREATE TABLE IF NOT EXISTS receipts (
  receipt_id text PRIMARY KEY,
  command_id text NOT NULL DEFAULT '',
  task_id text NOT NULL DEFAULT '',
  run_id text NOT NULL DEFAULT '',
  step_id text NOT NULL DEFAULT '',
  idempotency_key text NOT NULL UNIQUE,
  decision text NOT NULL DEFAULT '',
  outcome text NOT NULL DEFAULT '',
  args_digest text NOT NULL DEFAULT '',
  result_digest text NOT NULL DEFAULT '',
  side_effect boolean NOT NULL DEFAULT false,
  reconcile_status text NOT NULL DEFAULT '',
  receipt jsonb NOT NULL DEFAULT '{}'::jsonb,
  received_at bigint NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS unknown_queue (
  task_id text NOT NULL,
  run_id text NOT NULL,
  step_id text NOT NULL,
  tool_name text NOT NULL DEFAULT '',
  touchpoint_id text NOT NULL DEFAULT '',
  idempotency_key text NOT NULL DEFAULT '',
  args_digest text NOT NULL DEFAULT '',
  reason text NOT NULL DEFAULT '',
  trace_id text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  resolution text NOT NULL DEFAULT '',
  created_at bigint NOT NULL DEFAULT 0,
  resolved_at bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (task_id, run_id, step_id)
);

CREATE TABLE IF NOT EXISTS audit_log (
  seq bigserial PRIMARY KEY,
  audit_id text NOT NULL DEFAULT '',
  ts bigint NOT NULL DEFAULT 0,
  dept_id text NOT NULL DEFAULT '',
  requester_id text NOT NULL DEFAULT '',
  principal jsonb,
  act_chain text[],
  task_id text NOT NULL DEFAULT '',
  run_id text NOT NULL DEFAULT '',
  step_id text NOT NULL DEFAULT '',
  event_type text NOT NULL DEFAULT '',
  asset_refs text[],
  touchpoint_id text NOT NULL DEFAULT '',
  policy_id_version text NOT NULL DEFAULT '',
  decision text NOT NULL DEFAULT '',
  idempotency_key text NOT NULL DEFAULT '',
  args_digest text NOT NULL DEFAULT '',
  result_digest text NOT NULL DEFAULT '',
  receipt_id text NOT NULL DEFAULT '',
  approval_ticket_id text NOT NULL DEFAULT '',
  model_profile text NOT NULL DEFAULT '',
  token_usage bigint NOT NULL DEFAULT 0,
  cost_usd double precision NOT NULL DEFAULT 0,
  trace_id text NOT NULL DEFAULT '',
  detail text NOT NULL DEFAULT '',
  prev_hash text NOT NULL DEFAULT '',
  record_hash text NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS audit_meta (
  name text PRIMARY KEY,
  value text NOT NULL
);

CREATE TABLE IF NOT EXISTS estop_state (
  scope_key text PRIMARY KEY,
  scope text NOT NULL,
  target text NOT NULL DEFAULT '',
  actor text NOT NULL DEFAULT '',
  reason text NOT NULL DEFAULT '',
  engaged_at bigint NOT NULL DEFAULT 0
);
`

const migrationMigrate = `
CREATE TABLE IF NOT EXISTS systems (
  system_id text PRIMARY KEY,
  name text NOT NULL DEFAULT '',
  dept_id text NOT NULL DEFAULT '',
  owner text NOT NULL DEFAULT '',
  access_levels text[] NOT NULL DEFAULT '{}',
  touchpoint_id text NOT NULL DEFAULT '',
  capability_summary text NOT NULL DEFAULT '',
  health text NOT NULL DEFAULT '',
  exists boolean NOT NULL DEFAULT false,
  anomaly_count integer NOT NULL DEFAULT 0,
  source text NOT NULL DEFAULT '',
  updated_at bigint NOT NULL DEFAULT 0,
  confidence double precision NOT NULL DEFAULT 0,
  sensitivity text NOT NULL DEFAULT '',
  ttl_ms bigint NOT NULL DEFAULT 0,
  ttl_at bigint NOT NULL DEFAULT 0,
  stale boolean NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS situation_entities (
  system_id text NOT NULL,
  entity_type text NOT NULL,
  entity_id text NOT NULL,
  label text NOT NULL DEFAULT '',
  state jsonb NOT NULL DEFAULT '{}'::jsonb,
  health text NOT NULL DEFAULT '',
  exists boolean NOT NULL DEFAULT false,
  anomaly_count integer NOT NULL DEFAULT 0,
  source text NOT NULL DEFAULT '',
  updated_at bigint NOT NULL DEFAULT 0,
  confidence double precision NOT NULL DEFAULT 0,
  sensitivity text NOT NULL DEFAULT '',
  ttl_ms bigint NOT NULL DEFAULT 0,
  ttl_at bigint NOT NULL DEFAULT 0,
  stale boolean NOT NULL DEFAULT false,
  PRIMARY KEY (system_id, entity_type, entity_id)
);

CREATE TABLE IF NOT EXISTS situation_anomalies (
  anomaly_id text PRIMARY KEY,
  entity_ref text NOT NULL DEFAULT '',
  severity text NOT NULL DEFAULT '',
  started_at bigint NOT NULL DEFAULT 0,
  source text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  confidence double precision NOT NULL DEFAULT 0,
  sensitivity text NOT NULL DEFAULT '',
  updated_at bigint NOT NULL DEFAULT 0,
  ttl_ms bigint NOT NULL DEFAULT 0,
  ttl_at bigint NOT NULL DEFAULT 0,
  stale boolean NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS situation_edges (
  from_ref text NOT NULL,
  to_ref text NOT NULL,
  edge_type text NOT NULL,
  source text NOT NULL DEFAULT '',
  confidence double precision NOT NULL DEFAULT 0,
  updated_at bigint NOT NULL DEFAULT 0,
  sensitivity text NOT NULL DEFAULT '',
  ttl_ms bigint NOT NULL DEFAULT 0,
  ttl_at bigint NOT NULL DEFAULT 0,
  stale boolean NOT NULL DEFAULT false,
  PRIMARY KEY (from_ref, to_ref, edge_type)
);

CREATE TABLE IF NOT EXISTS memories (
  memory_id text PRIMARY KEY,
  kind text NOT NULL DEFAULT '',
  scope text NOT NULL DEFAULT '',
  dept_id text NOT NULL DEFAULT '',
  owner_subject text NOT NULL DEFAULT '',
  category text NOT NULL DEFAULT '',
  content_ref text NOT NULL DEFAULT '',
  summary text NOT NULL DEFAULT '',
  source_ref text NOT NULL DEFAULT '',
  source_task_id text NOT NULL DEFAULT '',
  refs jsonb NOT NULL DEFAULT '[]'::jsonb,
  system_id text NOT NULL DEFAULT '',
  entity_id text NOT NULL DEFAULT '',
  tags jsonb NOT NULL DEFAULT '[]'::jsonb,
  confidence double precision NOT NULL DEFAULT 0,
  sensitivity text NOT NULL DEFAULT '',
  supersedes_id text NOT NULL DEFAULT '',
  valid_until bigint NOT NULL DEFAULT 0,
  review_due_at bigint NOT NULL DEFAULT 0,
  last_reviewed_at bigint NOT NULL DEFAULT 0,
  reviewed_by text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  created_by text NOT NULL DEFAULT '',
  created_at bigint NOT NULL DEFAULT 0,
  updated_at bigint NOT NULL DEFAULT 0,
  archived_at bigint NOT NULL DEFAULT 0,
  rejection_reason text NOT NULL DEFAULT '',
  digest text NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS assets (
  asset_id text NOT NULL,
  version text NOT NULL,
  type text NOT NULL DEFAULT '',
  digest text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '',
  visibility text NOT NULL DEFAULT '',
  owner_dept text NOT NULL DEFAULT '',
  signature text NOT NULL DEFAULT '',
  content_uri text NOT NULL DEFAULT '',
  gate_decision text NOT NULL DEFAULT '',
  gate_reason text NOT NULL DEFAULT '',
  gate_report_id text NOT NULL DEFAULT '',
  created_at bigint NOT NULL DEFAULT 0,
  updated_at bigint NOT NULL DEFAULT 0,
  approved_at bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (asset_id, version)
);

CREATE TABLE IF NOT EXISTS manifests (
  manifest_id text PRIMARY KEY,
  task_id text NOT NULL DEFAULT '',
  run_id text NOT NULL DEFAULT '',
  dept_id text NOT NULL DEFAULT '',
  requester text NOT NULL DEFAULT '',
  trigger_source text NOT NULL DEFAULT '',
  intent_summary text NOT NULL DEFAULT '',
  active_skill_ref text NOT NULL DEFAULT '',
  refs jsonb NOT NULL DEFAULT '[]'::jsonb,
  tool_schema_digests jsonb NOT NULL DEFAULT '{}'::jsonb,
  model_profile text NOT NULL DEFAULT '',
  policy_decision text NOT NULL DEFAULT '',
  policy_version text NOT NULL DEFAULT '',
  approval_tickets text[] NOT NULL DEFAULT '{}',
  budget jsonb NOT NULL DEFAULT '{}'::jsonb,
  step_ids text[] NOT NULL DEFAULT '{}',
  manifest_hash text NOT NULL DEFAULT '',
  created_at bigint NOT NULL DEFAULT 0,
  UNIQUE (manifest_hash)
);

CREATE TABLE IF NOT EXISTS situation_corrections (
  correction_id text PRIMARY KEY,
  kind text NOT NULL DEFAULT '',
  target_key text NOT NULL DEFAULT '',
  changes jsonb NOT NULL DEFAULT '{}'::jsonb,
  actor text NOT NULL DEFAULT '',
  dept_id text NOT NULL DEFAULT '',
  reason text NOT NULL DEFAULT '',
  created_at bigint NOT NULL DEFAULT 0,
  audit_id text NOT NULL DEFAULT '',
  base_hash text NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS memory_usage (
  usage_id text PRIMARY KEY,
  memory_id text NOT NULL DEFAULT '',
  kind text NOT NULL DEFAULT '',
  task_id text NOT NULL DEFAULT '',
  used_at bigint NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_events_log_dedup_key ON events_log (dedup_key);
CREATE INDEX IF NOT EXISTS idx_events_log_received_at ON events_log (received_at);
CREATE INDEX IF NOT EXISTS idx_dedup_keys_expires_at ON dedup_keys (expires_at);
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks (status);
CREATE INDEX IF NOT EXISTS idx_tasks_dept_created ON tasks (dept_id, created_at);
CREATE INDEX IF NOT EXISTS idx_tasks_trigger_created ON tasks (trigger_id, created_at);
CREATE INDEX IF NOT EXISTS idx_task_steps_idempotency_key ON task_steps (idempotency_key);
CREATE INDEX IF NOT EXISTS idx_approvals_status_expires ON approvals (status, expires_at);
CREATE INDEX IF NOT EXISTS idx_approvals_task_id ON approvals (task_id);
CREATE INDEX IF NOT EXISTS idx_receipts_received_at ON receipts (received_at);
CREATE INDEX IF NOT EXISTS idx_unknown_queue_status ON unknown_queue (status);
CREATE INDEX IF NOT EXISTS idx_audit_log_task_id ON audit_log (task_id);
CREATE INDEX IF NOT EXISTS idx_audit_log_event_ts ON audit_log (event_type, ts);
CREATE INDEX IF NOT EXISTS idx_audit_log_trace_id ON audit_log (trace_id);
CREATE INDEX IF NOT EXISTS idx_systems_dept ON systems (dept_id);
CREATE INDEX IF NOT EXISTS idx_situation_entities_system_type ON situation_entities (system_id, entity_type);
CREATE INDEX IF NOT EXISTS idx_situation_entities_entity_id ON situation_entities (entity_id);
CREATE INDEX IF NOT EXISTS idx_situation_anomalies_status_severity ON situation_anomalies (status, severity);
CREATE INDEX IF NOT EXISTS idx_situation_anomalies_entity_ref ON situation_anomalies (entity_ref);
CREATE INDEX IF NOT EXISTS idx_situation_edges_from_ref ON situation_edges (from_ref);
CREATE INDEX IF NOT EXISTS idx_situation_edges_to_ref ON situation_edges (to_ref);
CREATE INDEX IF NOT EXISTS idx_memories_kind_scope ON memories (kind, scope);
CREATE INDEX IF NOT EXISTS idx_memories_dept_id ON memories (dept_id);
CREATE INDEX IF NOT EXISTS idx_memories_supersedes_id ON memories (supersedes_id);
CREATE INDEX IF NOT EXISTS idx_assets_type_status_dept ON assets (type, status, owner_dept);
CREATE INDEX IF NOT EXISTS idx_manifests_task_id ON manifests (task_id);
CREATE INDEX IF NOT EXISTS idx_situation_corrections_kind_target ON situation_corrections (kind, target_key, created_at);
CREATE INDEX IF NOT EXISTS idx_memory_usage_task_id ON memory_usage (task_id);
CREATE INDEX IF NOT EXISTS idx_memory_usage_memory_id ON memory_usage (memory_id);
`

const migrationContract = `
CREATE OR REPLACE FUNCTION audit_log_append_only() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'audit_log is append-only';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_audit_log_append_only ON audit_log;
CREATE TRIGGER trg_audit_log_append_only
BEFORE UPDATE OR DELETE ON audit_log
FOR EACH ROW EXECUTE FUNCTION audit_log_append_only();

CREATE UNIQUE INDEX IF NOT EXISTS idx_manifests_manifest_hash ON manifests (manifest_hash);
CREATE INDEX IF NOT EXISTS idx_task_steps_idem_not_empty ON task_steps (idempotency_key) WHERE idempotency_key <> '';
CREATE INDEX IF NOT EXISTS idx_audit_log_seq_desc ON audit_log (seq DESC);
`

const migrationDropLegacy = `
DROP TABLE IF EXISTS trigger_policies;
DROP TABLE IF EXISTS eval_sets;
DROP TABLE IF EXISTS eval_runs;
`

const migrationTouchpointScope = `
DO $$
DECLARE
  has_tp boolean;
BEGIN
  IF to_regclass('public.events_log') IS NOT NULL THEN
    ALTER TABLE events_log DROP CONSTRAINT IF EXISTS events_log_source_cursor_key;
    ALTER TABLE events_log DROP CONSTRAINT IF EXISTS events_log_touchpoint_source_cursor_key;
    ALTER TABLE events_log ADD CONSTRAINT events_log_touchpoint_source_cursor_key UNIQUE (touchpoint_id, source, cursor);
  END IF;
  IF to_regclass('public.source_cursors') IS NOT NULL THEN
    SELECT EXISTS (
      SELECT 1 FROM information_schema.columns
      WHERE table_schema = 'public' AND table_name = 'source_cursors' AND column_name = 'touchpoint_id'
    ) INTO has_tp;
    ALTER TABLE source_cursors ADD COLUMN IF NOT EXISTS touchpoint_id text NOT NULL DEFAULT '';
    ALTER TABLE source_cursors DROP CONSTRAINT IF EXISTS source_cursors_pkey;
    IF NOT has_tp THEN
      IF to_regclass('public.events_log') IS NOT NULL THEN
        DELETE FROM source_cursors sc WHERE sc.touchpoint_id = '' AND EXISTS (
          SELECT 1 FROM events_log e WHERE e.source = sc.source GROUP BY e.source HAVING COUNT(DISTINCT e.touchpoint_id) > 1
        );
        UPDATE source_cursors sc SET touchpoint_id = (
          SELECT MIN(e.touchpoint_id) FROM events_log e WHERE e.source = sc.source
        ) WHERE sc.touchpoint_id = '' AND (
          SELECT COUNT(DISTINCT e.touchpoint_id) FROM events_log e WHERE e.source = sc.source
        ) = 1;
        DELETE FROM source_cursors sc WHERE sc.touchpoint_id = '' AND NOT EXISTS (
          SELECT 1 FROM events_log e WHERE e.source = sc.source
        );
      ELSE
        DELETE FROM source_cursors;
      END IF;
    END IF;
    ALTER TABLE source_cursors ADD PRIMARY KEY (touchpoint_id, source);
    IF to_regclass('public.events_log') IS NOT NULL THEN
      INSERT INTO source_cursors (touchpoint_id, source, acked_cursor, updated_at)
      SELECT touchpoint_id, source, MAX(cursor), floor(extract(epoch from clock_timestamp())*1000)::bigint
      FROM events_log GROUP BY touchpoint_id, source
      ON CONFLICT (touchpoint_id, source) DO UPDATE SET
        acked_cursor = GREATEST(source_cursors.acked_cursor, EXCLUDED.acked_cursor),
        updated_at = EXCLUDED.updated_at;
    END IF;
  END IF;
END
$$;
`
