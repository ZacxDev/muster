-- muster 0203 — AN OFFICER'S OWN PAGE
-- (internal/pages PublishOfficerPage, internal/api officer_page.go;
-- docs/pages.md "An officer's page", docs/officers.md).
--
-- An officer may keep ONE page — its dashboard — and publish a new version of
-- it each run with officer_page_publish. Its instances come and go (a new
-- agent row, a restart, a pod officer or a host one), so the page cannot be
-- found by the instance that made it (pages.agent_id, which page_update's
-- creator scope reads): it is found by its OFFICER.
--
--   pages.officer_id   the officer whose page this is (its declared id, as
--       officer_defs and officer_items name it), NULL on every other page.
--       Unique per owner (pages_one_per_officer), so an officer has at most
--       one page; the store looks it up by (owner, officer_id) under the page
--       row's lock and adds a version to it, or makes it.
--
-- 🔴 IT SQUARES WITH pages_one_creator BY KEEPING agent_id: an officer's page
-- still has ONE creator, the instance that published its newest version (the
-- store moves agent_id and creator_label to each publisher). officer_id adds
-- a lookup key, never a second kind of creator, so pages_officer_has_agent
-- holds it to an agent's page (never a mirrored host's).
--
-- No row-level security change: the column is read and written under 0165's
-- policies like every other pages column (a team's officer page is the
-- team's, read by its members).
--
-- Every statement is idempotent. --rls-on re-applies 0116's body
-- (db.RLSOn), which creates the table only if it is missing, so it never
-- drops this column.
--
-- Must apply after its predecessor, 0202 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column, and an officer's page then reads as its newest instance's page):
--   DROP INDEX IF EXISTS public.pages_one_per_officer;
--   ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_officer_has_agent;
--   ALTER TABLE public.pages DROP COLUMN IF EXISTS officer_id;
--   DELETE FROM schema_migrations WHERE version = 203;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.pages ADD COLUMN IF NOT EXISTS officer_id TEXT;

ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_officer_has_agent;
ALTER TABLE public.pages ADD CONSTRAINT pages_officer_has_agent CHECK (
    officer_id IS NULL OR (char_length(officer_id) BETWEEN 1 AND 200 AND agent_id IS NOT NULL));

CREATE UNIQUE INDEX IF NOT EXISTS pages_one_per_officer ON public.pages (owner_id, officer_id) WHERE officer_id IS NOT NULL;
