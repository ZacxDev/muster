-- muster 0262 — A PAGE'S LIVE DATA (internal/pages live.go; internal/api
-- page_live.go; docs/pages.md "Live updates").
--
--   pages.live_data   keyed JSON the page's agent or its owner's script
--       publishes WITHOUT a new version (page_data_put, PUT
--       /api/pages/{id}/data/{key}): an object of key -> value, newest value
--       wins. An open page reads it through muster.data; a page loaded later
--       gets the current values. '{}' — every existing page — is none.
--
-- A column on an existing table: it inherits pages' row-level security and
-- 0165's pages_team_guard (on a team's page only a manager writes it), as
-- every other column. The store holds it to the caps (pages.MaxDataKeys,
-- MaxDataValueBytes, MaxDataBytes); the CHECK below is the database's own
-- bound on the whole, a little over the store's for JSONB's framing.
--
-- Idempotent (IF NOT EXISTS; DROP CONSTRAINT IF EXISTS before the ADD).
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   ALTER TABLE public.pages DROP COLUMN IF EXISTS live_data;
--   DELETE FROM schema_migrations WHERE version = 262;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.pages ADD COLUMN IF NOT EXISTS live_data JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_live_data_shape;
-- NOT VALID, then VALIDATE, in this migration's one transaction: the lock
-- the ADD takes is held to its end anyway, so this saves no lock time; the
-- scan proves every row ('{}', the column's default, on every one).
ALTER TABLE public.pages ADD CONSTRAINT pages_live_data_shape CHECK (
    jsonb_typeof(live_data) = 'object' AND pg_column_size(live_data) <= 393216) NOT VALID;
ALTER TABLE public.pages VALIDATE CONSTRAINT pages_live_data_shape;
