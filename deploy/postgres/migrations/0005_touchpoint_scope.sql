DO $$
BEGIN
  IF to_regclass('public.events_log') IS NOT NULL THEN
    ALTER TABLE events_log DROP CONSTRAINT IF EXISTS events_log_source_cursor_key;
    ALTER TABLE events_log ADD CONSTRAINT events_log_touchpoint_source_cursor_key UNIQUE (touchpoint_id, source, cursor);
  END IF;
  IF to_regclass('public.source_cursors') IS NOT NULL THEN
    ALTER TABLE source_cursors ADD COLUMN IF NOT EXISTS touchpoint_id text NOT NULL DEFAULT '';
    ALTER TABLE source_cursors DROP CONSTRAINT IF EXISTS source_cursors_pkey;
    DELETE FROM source_cursors;
    ALTER TABLE source_cursors ADD PRIMARY KEY (touchpoint_id, source);
  END IF;
END
$$;
