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
