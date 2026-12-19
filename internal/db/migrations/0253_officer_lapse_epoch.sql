-- muster 0253 — WHEN AN UNANSWERED ESCALATION STARTED TO LAPSE
-- (internal/officers/builtin lapse.go lapseDueWhere; docs/officers-builtin.md
-- "Asks nobody answers").
--
--   officer_lapse_epoch   one row, or none, for the whole server: started_at,
--       the moment this migration ran — the release that taught an item
--       escalated and unanswered for 14 days to lapse.
--
-- 🔴 WHY: the 14 days are counted from the item's last change, but never
-- from before started_at (GREATEST(updated_at, started_at)). Without it the
-- first deploy would lapse every item escalated more than 14 days before the
-- release in ONE sweep — each re-opened for its officer to ask again — and
-- the owner would be asked a whole backlog at once. With it, an item
-- escalated before the release gets its 14 days from the deploy. No row
-- reads as "no floor" ('-infinity').
--
-- 🔴 NOT OWNED. It belongs to the server, not to a user: no owner_id and no
-- owner_isolation policy. FORCED row-level security with one policy,
-- scope_all (0105's instance_branding shape): only the system scope (the
-- officer sweep) reads it; a user's principal reads nothing here. It is
-- written once, by this migration, and never by muster.
--
-- rollback/rls_off.sql does not touch it and db.RLSOn does not re-apply it:
-- they turn the OWNED tables' security off and on. Idempotent: a re-run keeps
-- the first started_at (ON CONFLICT DO NOTHING).
--
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it, and
-- lapses nothing at all):
--   DROP TABLE IF EXISTS public.officer_lapse_epoch;
--   DELETE FROM schema_migrations WHERE version = 253;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.officer_lapse_epoch (
    singleton  BOOLEAN     PRIMARY KEY DEFAULT true CHECK (singleton),
    started_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO public.officer_lapse_epoch (singleton, started_at) VALUES (true, now())
    ON CONFLICT (singleton) DO NOTHING;

ALTER TABLE public.officer_lapse_epoch ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.officer_lapse_epoch FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS scope_all ON public.officer_lapse_epoch;
CREATE POLICY scope_all ON public.officer_lapse_epoch AS PERMISSIVE FOR ALL TO PUBLIC
    USING (current_setting('muster.scope', true) = 'all')
    WITH CHECK (current_setting('muster.scope', true) = 'all');

GRANT SELECT ON public.officer_lapse_epoch TO muster_app;
