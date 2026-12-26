-- muster 0260 — WHAT A PAGE'S OWNER GRANTED IT BEYOND THE SANDBOX
-- (internal/pages capabilities.go, store_caps.go; internal/api page_caps.go;
-- docs/pages.md "Capabilities").
--
--   pages.capabilities        the granted capabilities' names (pages.AllCapabilities),
--       canonical order. Empty — every existing page, and every new one — is
--       the sandbox as it always was.
--   pages.capability_origins  network's allowlist: https origins, canonical
--       (pages.CanonicalOrigin), sorted. Empty unless network is granted.
--   pages.capability_request  an agent's PENDING request (pages.CapRequest as
--       JSON: what it asked for that the page lacks, its reason, who asked,
--       the owner card deciding it), or NULL for none. One at a time: a new
--       request replaces it.
--   pages.capability_log      the newest 20 requests and the newest 50
--       decisions (pages.CapEvent as JSON, newest first, each kind bounded
--       apart): who requested, granted, revoked or declined what, and when.
--
-- Columns on an existing table: they inherit pages' row-level security and
-- 0165's pages_team_guard (on a team's page only a manager changes them), as
-- every other column. The store writes them; the CHECKs below bound them.
-- What a granted set MEANS (the headers it builds) is code, not data:
-- pages.PolicyFor.
--
-- Idempotent (IF NOT EXISTS; DROP CONSTRAINT IF EXISTS before each ADD).
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads them,
-- and serves every page with no capability, which is the safe direction):
--   ALTER TABLE public.pages DROP COLUMN IF EXISTS capability_log;
--   ALTER TABLE public.pages DROP COLUMN IF EXISTS capability_request;
--   ALTER TABLE public.pages DROP COLUMN IF EXISTS capability_origins;
--   ALTER TABLE public.pages DROP COLUMN IF EXISTS capabilities;
--   DELETE FROM schema_migrations WHERE version = 260;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.pages ADD COLUMN IF NOT EXISTS capabilities TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE public.pages ADD COLUMN IF NOT EXISTS capability_origins TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE public.pages ADD COLUMN IF NOT EXISTS capability_request JSONB;
ALTER TABLE public.pages ADD COLUMN IF NOT EXISTS capability_log JSONB NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_capabilities_known;
ALTER TABLE public.pages ADD CONSTRAINT pages_capabilities_known CHECK (
    capabilities <@ ARRAY['network', 'wasm', 'eval', 'workers', 'fullscreen', 'pointer-lock', 'downloads',
        'camera', 'microphone', 'trusted-sends']::text[]);
ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_capability_origins_bound;
ALTER TABLE public.pages ADD CONSTRAINT pages_capability_origins_bound CHECK (
    cardinality(capability_origins) <= 20
    AND (cardinality(capability_origins) = 0 OR 'network' = ANY (capabilities)));
ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_capability_request_shape;
ALTER TABLE public.pages ADD CONSTRAINT pages_capability_request_shape CHECK (
    capability_request IS NULL
    OR (jsonb_typeof(capability_request) = 'object' AND pg_column_size(capability_request) <= 16384));
ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_capability_log_shape;
ALTER TABLE public.pages ADD CONSTRAINT pages_capability_log_shape CHECK (
    jsonb_typeof(capability_log) = 'array' AND jsonb_array_length(capability_log) <= 70);
