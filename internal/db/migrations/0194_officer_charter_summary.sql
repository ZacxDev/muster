-- muster 0194 — AN OFFICER TYPE'S CHARTER SUMMARY, ITS EDIT HISTORY, AND
-- THE INDEXES ITS PAGE'S "RECENT ACTIVITY" READS BY
-- (internal/officers/builtin charter_summary.go, activity.go;
-- docs/officers-builtin.md "An officer's page").
--
--   officer_types.charter_summary          a 2–3 sentence plain-language
--       summary of the type's charter, written by the scale-down model
--       (internal/api charter_summary.go) — '' for none yet.
--   officer_types.charter_summary_version  the charter_version that summary
--       was written FROM (0: none). The page shows the summary as current only
--       when it equals charter_version.
--   officer_types.charter_summary_at       when it was written.
--   officer_types.charter_summary_error    the last attempt's failure in a
--       short line (NULL: the last attempt did not fail). The previous summary
--       is KEPT on a failure: this column is the only thing a failure writes.
--   officer_types.charter_summary_attempt_version / _attempt_at / _attempts
--       / _retry_at   the charter_version the last attempt was for, when it
--       started, how many attempts that version has had (a version is tried
--       at most 3 times; an owner with no key is not an attempt), and when it
--       may be claimed again: the claim that keeps two replicas from
--       summarising one version twice, and the back-off after a failure.
--   officer_types.charter_edits            the type's recent charter changes,
--       newest first, at most 50: [{"version": N, "at": "<timestamptz>"}].
--       WRITTEN BY THE TRIGGER BELOW, NOT BY ANY STATEMENT: every writer of a
--       charter (PutType, SetCharter, the declared-officer writes) bumps
--       charter_version, and the trigger records each bump — so a new writer
--       cannot forget to.
--
--   officer_items.schedule_name  the name of the schedule whose fire queued
--       the item (FireDue writes it; nothing else does), NULL for every item
--       a schedule did not queue — and for every item queued before 0194:
--       those are NOT guessed at (a kind and subject match is not proof), so
--       an old schedule fire counts as "not a schedule's". Kept when the
--       schedule is deleted: it is the fire's record, not a reference.
--
--   officer_items_created   (owner_id, officer, created_at): the page's "What
--       else wakes it" (the last 30 days' items by where they came from) and
--       its schedule fires.
--   officer_items_finished  (owner_id, officer, updated_at) of finished items:
--       the page's Recent activity, newest first, a page at a time.
--   plugin_reply_drafts_officer_sent  an officer's SENT drafts, newest first.
--
-- Inert without its code: every column is defaulted, an older image never
-- reads them, and the trigger only fills charter_edits. Idempotent (IF NOT
-- EXISTS; CREATE OR REPLACE; DROP TRIGGER IF EXISTS). db.RLSOn re-applies 0118,
-- whose CREATE TABLE IF NOT EXISTS leaves these columns alone.
--
-- Must apply after its predecessor, 0193_page_review (the contiguity test
-- refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image ignores all of it):
--   DROP TRIGGER IF EXISTS officer_types_charter_edits ON public.officer_types;
--   DROP FUNCTION IF EXISTS public.officer_types_charter_edits();
--   DROP INDEX IF EXISTS public.officer_items_created;
--   DROP INDEX IF EXISTS public.officer_items_finished;
--   DROP INDEX IF EXISTS public.plugin_reply_drafts_officer_sent;
--   ALTER TABLE public.officer_items DROP COLUMN IF EXISTS schedule_name;
--   ALTER TABLE public.officer_types DROP COLUMN IF EXISTS charter_summary,
--       DROP COLUMN IF EXISTS charter_summary_version, DROP COLUMN IF EXISTS charter_summary_at,
--       DROP COLUMN IF EXISTS charter_summary_error, DROP COLUMN IF EXISTS charter_summary_attempt_version,
--       DROP COLUMN IF EXISTS charter_summary_attempt_at, DROP COLUMN IF EXISTS charter_summary_attempts,
--       DROP COLUMN IF EXISTS charter_summary_retry_at, DROP COLUMN IF EXISTS charter_edits;
--   DELETE FROM schema_migrations WHERE version = 194;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_types
    ADD COLUMN IF NOT EXISTS charter_summary TEXT NOT NULL DEFAULT ''
        CONSTRAINT officer_types_charter_summary_len CHECK (char_length(charter_summary) <= 1000),
    ADD COLUMN IF NOT EXISTS charter_summary_version INTEGER NOT NULL DEFAULT 0
        CONSTRAINT officer_types_charter_summary_version_min CHECK (charter_summary_version >= 0),
    ADD COLUMN IF NOT EXISTS charter_summary_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS charter_summary_error TEXT
        CONSTRAINT officer_types_charter_summary_error_len CHECK (char_length(charter_summary_error) <= 300),
    ADD COLUMN IF NOT EXISTS charter_summary_attempt_version INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS charter_summary_attempt_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS charter_summary_attempts INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS charter_summary_retry_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS charter_edits JSONB NOT NULL DEFAULT '[]'
        CONSTRAINT officer_types_charter_edits_array CHECK (jsonb_typeof(charter_edits) = 'array');

ALTER TABLE public.officer_items
    ADD COLUMN IF NOT EXISTS schedule_name TEXT
        CONSTRAINT officer_items_schedule_name_len CHECK (length(schedule_name) BETWEEN 1 AND 63);

-- Every change of charter_version (and a type created with a charter) is one
-- entry, newest first, the list cut to its newest 50.
CREATE OR REPLACE FUNCTION public.officer_types_charter_edits() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF (TG_OP = 'INSERT' AND NEW.charter <> '')
       OR (TG_OP = 'UPDATE' AND NEW.charter_version IS DISTINCT FROM OLD.charter_version) THEN
        NEW.charter_edits := (
            SELECT coalesce(jsonb_agg(e ORDER BY n), '[]'::jsonb) FROM (
                SELECT e, n FROM jsonb_array_elements(
                    jsonb_build_array(jsonb_build_object('version', NEW.charter_version, 'at', now()))
                    || coalesce(CASE WHEN TG_OP = 'UPDATE' THEN OLD.charter_edits END, '[]'::jsonb)
                ) WITH ORDINALITY AS x(e, n)
                ORDER BY n LIMIT 50) cut);
    END IF;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS officer_types_charter_edits ON public.officer_types;
CREATE TRIGGER officer_types_charter_edits
    BEFORE INSERT OR UPDATE ON public.officer_types
    FOR EACH ROW EXECUTE FUNCTION public.officer_types_charter_edits();

CREATE INDEX IF NOT EXISTS officer_items_created
    ON public.officer_items (owner_id, officer, created_at);
CREATE INDEX IF NOT EXISTS officer_items_finished
    ON public.officer_items (owner_id, officer, updated_at)
    WHERE status IN ('done', 'escalated');
CREATE INDEX IF NOT EXISTS plugin_reply_drafts_officer_sent
    ON public.plugin_reply_drafts (owner_id, officer, (coalesce(finished_at, created_at)))
    WHERE status = 'sent' AND officer IS NOT NULL;
