-- muster 0257 — WHICH OF ITS COPIES RAN AN OFFICER'S ITEM, AND WHEN THAT RUN
-- ENDED, KEPT AFTER IT FINISHED (internal/officers/builtin backend.go Claim and
-- ClaimNext, runs.go RunOf; internal/api officer_run_chat.go;
-- docs/officers-builtin.md "A run as a chat").
--
--   officer_items.ran_by   the instance (its agent's name) that last claimed
--       the item, written by the claim itself, beside claimed_by. claimed_by
--       is the HOLDER and is cleared when the item finishes, is released or
--       waits; ran_by is never cleared, so a finished run still says which
--       copy's conversation it ran in. NULL for an item never claimed, and for
--       every item claimed before this migration (its run is then shown
--       without its conversation, rather than guessed at).
--   officer_items.ran_until  when that claim ENDED: the moment claimed_by went
--       from a holder to none (completed, released, handed to waiting,
--       escalated), by the database's clock — the clock chat messages are
--       dated by. WRITTEN BY THE TRIGGER BELOW, NOT BY ANY STATEMENT: a dozen
--       statements end a claim, and none can forget to. A new claim clears
--       it. NOT updated_at: a later change to the item (a draft it filed
--       being sent, an answer re-opening it) moves updated_at long after its
--       run, and a run read up to it took in later runs.
--
-- Columns on an existing table: they inherit officer_items' row-level
-- security (owner_isolation), so a person reads them only on their own (or
-- their team's) items, as every other column.
--
-- Idempotent (IF NOT EXISTS; CREATE OR REPLACE; DROP TRIGGER IF EXISTS).
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads them):
--   DROP TRIGGER IF EXISTS officer_items_ran_until ON public.officer_items;
--   DROP FUNCTION IF EXISTS public.officer_items_ran_until();
--   ALTER TABLE public.officer_items DROP COLUMN IF EXISTS ran_until;
--   ALTER TABLE public.officer_items DROP COLUMN IF EXISTS ran_by;
--   DELETE FROM schema_migrations WHERE version = 257;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_items
    ADD COLUMN IF NOT EXISTS ran_by TEXT
        CHECK (ran_by IS NULL OR length(ran_by) BETWEEN 1 AND 200),
    ADD COLUMN IF NOT EXISTS ran_until TIMESTAMPTZ;

-- The trigger owns ran_until: cleared by a claim (a holder set, or a new
-- holder or claim time), stamped when a holder's claim ends, kept otherwise.
CREATE OR REPLACE FUNCTION public.officer_items_ran_until() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.claimed_by IS NOT NULL AND (OLD.claimed_by IS DISTINCT FROM NEW.claimed_by OR OLD.claimed_at IS DISTINCT FROM NEW.claimed_at) THEN
        NEW.ran_until := NULL;
    ELSIF OLD.claimed_by IS NOT NULL AND NEW.claimed_by IS NULL THEN
        NEW.ran_until := now();
    ELSE
        NEW.ran_until := OLD.ran_until;
    END IF;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS officer_items_ran_until ON public.officer_items;
CREATE TRIGGER officer_items_ran_until
    BEFORE UPDATE ON public.officer_items
    FOR EACH ROW EXECUTE FUNCTION public.officer_items_ran_until();
