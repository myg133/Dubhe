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
