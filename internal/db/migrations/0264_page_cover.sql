-- muster 0264 — A PAGE VERSION'S COVER (internal/pages embed.go, store.go;
-- docs/pages.md "Linking another page").
--
--   page_versions.cover   the public id of the image asset an EMBED of the
--       page shows (another page that links it draws a card). '' — every
--       existing version — is none: the embed then uses the first image the
--       page shows. (0265 puts it in the page's link preview too.)
--
-- Beside the summary, on the version, for the same reason: a rollback brings
-- it back. That it is one of the page's OWN assets is
-- page_version_assets' foreign key (0164): the store records the cover there
-- with the version's other assets, so a version keeps its cover too. A column
-- on an existing table: page_versions' row-level security (0165) covers it.
--
-- Idempotent (IF NOT EXISTS; DROP CONSTRAINT IF EXISTS before the ADD).
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   ALTER TABLE public.page_versions DROP COLUMN IF EXISTS cover;
--   DELETE FROM schema_migrations WHERE version = 264;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.page_versions ADD COLUMN IF NOT EXISTS cover TEXT NOT NULL DEFAULT '';

ALTER TABLE public.page_versions DROP CONSTRAINT IF EXISTS page_versions_cover_shape;
ALTER TABLE public.page_versions ADD CONSTRAINT page_versions_cover_shape CHECK (cover = '' OR cover ~ '^[A-Za-z0-9_-]{22}$');
