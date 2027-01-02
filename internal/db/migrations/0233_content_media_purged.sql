-- muster 0233 — MUSTER DELETES A CONTENT ENTRY'S MEDIA ITSELF (internal/plugins
-- content_sets.go ContentMediaToPurge / MarkContentMediaPurged; internal/api
-- RunContentMediaSweep; docs/uploads.md "Content set media").
--
-- An approved content set's media used to be kept under uploads/plugin-content/,
-- where the bucket's uploads/ lifecycle rule (8 days) expired them — every
-- medium of a set bound longer ago than that was deleted before its post went
-- out. They are now kept under plugin-content/, which
-- no lifecycle rule may expire, so muster deletes them itself once no entry
-- can still post them: the entry was vetoed or posted, or its set was
-- rejected, suspended or has expired.
--
--   plugin_content_entries.media_purged_at
--       when muster deleted the entry's media objects; NULL = not deleted
--       (every row before this migration). The row's media list is left as it
--       was (content_entry_guard fixes it once the entry is vetoed or
--       consumed): the hashes are the record of what was approved.
--
-- 🔴 BACKWARD COMPATIBLE BY CONSTRUCTION: the column is nullable with no
-- default and no backfill. content_entry_guard does not name it, so it is
-- writable in every state. Row-level security is unchanged: the column is on
-- plugin_content_entries, whose policies (0199) cover every column of the row.
-- Not re-applied by db.RLSOn and idempotent.
--
-- Must apply after its predecessor, 0232 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column, and its media serve route answers 502 for a purged entry's
-- thumbnail, as it already did for an object the lifecycle rule expired):
--   ALTER TABLE public.plugin_content_entries DROP COLUMN IF EXISTS media_purged_at;
--   DELETE FROM schema_migrations WHERE version = 233;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugin_content_entries ADD COLUMN IF NOT EXISTS media_purged_at TIMESTAMPTZ;
