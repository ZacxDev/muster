-- muster 0263 — A PAGE VERSION'S SUMMARY (internal/pages store.go, preview.go;
-- docs/pages.md "Link previews").
--
--   page_versions.summary   the one line its author wrote for the preview a
--       chat app draws of the page's share link, at most 200 characters. '' —
--       every existing version — is none: the preview then says only which
--       instance shared it. 🔴 PUBLIC to whoever has a live link, and copied
--       by the chat app.
--
-- Beside the title it belongs with, on the version: a version is immutable,
-- so a rollback brings its summary back with its title. A column on an
-- existing table: page_versions' row-level security (0165: read by member,
-- written by owner) covers it. The store holds it to one line; the CHECK is
-- the database's own bound.
--
-- Idempotent (IF NOT EXISTS; DROP CONSTRAINT IF EXISTS before the ADD).
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   ALTER TABLE public.page_versions DROP COLUMN IF EXISTS summary;
--   DELETE FROM schema_migrations WHERE version = 263;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.page_versions ADD COLUMN IF NOT EXISTS summary TEXT NOT NULL DEFAULT '';

ALTER TABLE public.page_versions DROP CONSTRAINT IF EXISTS page_versions_summary_length;
ALTER TABLE public.page_versions ADD CONSTRAINT page_versions_summary_length CHECK (char_length(summary) <= 200);
