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
