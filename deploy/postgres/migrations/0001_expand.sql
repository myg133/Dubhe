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
