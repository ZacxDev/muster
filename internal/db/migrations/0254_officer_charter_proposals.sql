-- muster 0254 — AN OFFICER PROPOSES A CHANGE TO ITS OWN INSTRUCTIONS; ITS
-- OWNER APPROVES IT; EVERY SUPERSEDED VERSION IS KEPT FOR A ONE-TAP REVERT
-- (internal/officers/builtin charter_proposals.go; internal/api
-- officer_instructions.go; docs/officers-builtin.md "It proposes changes to
-- its own instructions").
--
--   officer_types.charter_source     how the CURRENT charter_version was
--       written: 'put' (PUT /api/officers/types/{key}, `muster officer type
--       put`), 'proposal' (its owner approved the officer's proposal),
--       'revert' (its owner reverted to the version before), '' (any other
--       writer: the page's Save, a declared officer's edit, a team form).
--   officer_types.charter_source_by  the person who approved or reverted it
--       (NULL for every other source).
--       Both are WRITTEN BY THE TRIGGER BELOW from two transaction-local
--       settings (muster.charter_source, muster.charter_source_by), and only
--       when charter_version changes: a writer that sets neither records ''.
--   officer_types.charter_history    the versions this charter replaced,
--       newest first, at most 10: [{"version", "charter", "source", "by"}].
--       WRITTEN BY THE TRIGGER BELOW, NOT BY ANY STATEMENT: every bump of
--       charter_version moves the old text here, so no writer can forget to,
--       and a statement that sets the column is overwritten with the old one.
--       Revert reads the entry for charter_version - 1.
--   officer_types.charter_pushed_sha256 / charter_pushed_at
--       the SHA-256 of the charter the type PUT last sent (EVERY put, its text
--       changed or not), and when. NULL for a type no put ever wrote. A type
--       whose charter differs from it was changed in muster since its source
--       last pushed it: the page says so ("differs from its source"), so the
--       next push does not overwrite an approved change silently.
--   officer_types.charter_proposal   the officer's ONE open proposal for its
--       type's charter (NULL: none): {id, officer, instance, summary,
--       reason, charter, base_version, base_charter, at}. One per type BY
--       CONSTRUCTION (a column, not a table). It changes NOTHING by itself:
--       only its owner's Apply writes the charter, through the type PUT's
--       own path.
--   officer_types.charter_proposal_declined_at  when its owner last
--       DECLINED a proposal that could still be applied (NULL: never). For
--       builtin.ProposalDeclineCooldown after it the type takes no new
--       proposal, so an officer told no does not ask again at once.
--
-- Columns on an existing table: they inherit officer_types' row-level
-- security and team share class (read viewer, write manager), no policy
-- changes. Inert without its code: every column is defaulted, an older image
-- never reads them (its column lists are named), and the trigger only fills
-- these columns. Idempotent (IF NOT EXISTS; CREATE OR REPLACE; DROP TRIGGER
-- IF EXISTS). db.RLSOn re-applies 0118, whose CREATE TABLE IF NOT EXISTS
-- leaves these columns alone.
--
-- Must apply after its predecessor, 0253 (the contiguity test refuses a
-- gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- columns, so a proposal left open is simply never shown):
--   DROP TRIGGER IF EXISTS officer_types_charter_history ON public.officer_types;
--   DROP FUNCTION IF EXISTS public.officer_types_charter_history();
--   ALTER TABLE public.officer_types DROP COLUMN IF EXISTS charter_proposal_declined_at,
--       DROP COLUMN IF EXISTS charter_proposal,
--       DROP COLUMN IF EXISTS charter_pushed_at, DROP COLUMN IF EXISTS charter_pushed_sha256,
--       DROP COLUMN IF EXISTS charter_history, DROP COLUMN IF EXISTS charter_source_by,
--       DROP COLUMN IF EXISTS charter_source;
--   DELETE FROM schema_migrations WHERE version = 254;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_types
    ADD COLUMN IF NOT EXISTS charter_source TEXT NOT NULL DEFAULT ''
        CONSTRAINT officer_types_charter_source_known CHECK (charter_source IN ('', 'put', 'proposal', 'revert')),
    ADD COLUMN IF NOT EXISTS charter_source_by BIGINT
        CONSTRAINT officer_types_charter_source_by_positive CHECK (charter_source_by > 0),
    ADD COLUMN IF NOT EXISTS charter_history JSONB NOT NULL DEFAULT '[]'
        CONSTRAINT officer_types_charter_history_array CHECK (jsonb_typeof(charter_history) = 'array'),
    ADD COLUMN IF NOT EXISTS charter_pushed_sha256 TEXT
        CONSTRAINT officer_types_charter_pushed_sha256_hex CHECK (charter_pushed_sha256 ~ '^[0-9a-f]{64}$'),
    ADD COLUMN IF NOT EXISTS charter_pushed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS charter_proposal JSONB
        CONSTRAINT officer_types_charter_proposal_object CHECK (jsonb_typeof(charter_proposal) = 'object'),
    ADD COLUMN IF NOT EXISTS charter_proposal_declined_at TIMESTAMPTZ;

-- The trigger owns charter_history, charter_source and charter_source_by.
CREATE OR REPLACE FUNCTION public.officer_types_charter_history() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    src TEXT   := coalesce(current_setting('muster.charter_source', true), '');
    src_by BIGINT := nullif(coalesce(current_setting('muster.charter_source_by', true), ''), '')::bigint;
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.charter_history := '[]'::jsonb;
        NEW.charter_source := src;
        NEW.charter_source_by := src_by;
    ELSIF NEW.charter_version IS DISTINCT FROM OLD.charter_version THEN
        NEW.charter_history := (
            SELECT coalesce(jsonb_agg(e ORDER BY n), '[]'::jsonb) FROM (
                SELECT e, n FROM jsonb_array_elements(
                    jsonb_build_array(jsonb_build_object('version', OLD.charter_version, 'charter', OLD.charter,
                        'source', OLD.charter_source, 'by', OLD.charter_source_by))
                    || OLD.charter_history
                ) WITH ORDINALITY AS x(e, n)
                ORDER BY n LIMIT 10) cut);
        NEW.charter_source := src;
        NEW.charter_source_by := src_by;
    ELSE
        NEW.charter_history := OLD.charter_history;
        NEW.charter_source := OLD.charter_source;
        NEW.charter_source_by := OLD.charter_source_by;
    END IF;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS officer_types_charter_history ON public.officer_types;
CREATE TRIGGER officer_types_charter_history
    BEFORE INSERT OR UPDATE ON public.officer_types
    FOR EACH ROW EXECUTE FUNCTION public.officer_types_charter_history();
