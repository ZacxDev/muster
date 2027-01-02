-- muster 0252 — AN OFFICER'S FROZEN KPI BASELINES (internal/officers/metrics
-- scoreboard.go; docs/officers-builtin.md "Progress: the scoreboard").
--
--   officer_kpi_baselines   one row per baseline of an (owner, officer, KPI):
--       the mean of a registry metric (metric = name@version, internal/
--       officers/metrics) over the officer's sent posts in two QUALIFYING
--       weeks (closed, covered, >= 5 posts measured and >= 90% of the week's
--       sent posts measured; week_a, week_b: their Mondays), and how many
--       posts it was computed from (n). The scoreboard read that first finds
--       two such weeks stores the first row; the owner's re-baseline (POST
--       /api/officers/defs/{officer}/scoreboard/baseline, or Reset on the
--       officer page) stores a NEW row from the next two qualifying weeks
--       after the current one. The NEWEST row is the baseline; older rows
--       are kept as the history.
--
-- 🔴 INSERT-ONLY. A baseline is frozen: a new baseline is a NEW ROW, never an
-- edit: muster_kpi_baseline_frozen refuses every UPDATE that reaches a row,
-- and muster never deletes one. A re-baseline is always another row, of
-- later weeks; officer_kpi_baselines_one_per_window makes the same two weeks
-- one row, so concurrent first reads or a repeated reset (both insert ON
-- CONFLICT DO NOTHING) store one. (The app role keeps the UPDATE and DELETE
-- grants every owned table has, so the row-level-security sweeps can prove
-- another principal reaches none of its rows.) Reads take the officer's
-- newest row per metric. It goes with its owner (ON DELETE CASCADE);
-- deleting an officer with its history keeps it, as it keeps the drafts it
-- was computed from.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class (as
-- 0248's plugin_post_metrics, which it is computed from): only the owner's
-- principal reads or writes it. rollback/rls_off.sql turns it off with the
-- rest, and --rls-on re-applies this file (db.RLSOn), so every statement is
-- idempotent.
--
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.kpiBaselinesMigrationVersion) at merge if main
-- moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   DROP TABLE IF EXISTS public.officer_kpi_baselines;
--   DROP FUNCTION IF EXISTS public.muster_kpi_baseline_frozen();
--   DELETE FROM schema_migrations WHERE version = 252;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.officer_kpi_baselines (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id) ON DELETE CASCADE,
    officer     TEXT        NOT NULL CHECK (officer ~ '^[a-z0-9-]+:[a-z0-9-]+$'),
    metric      TEXT        NOT NULL CHECK (metric ~ '^[a-z0-9_.]{1,64}@[0-9]{1,4}$'),
    week_a      DATE        NOT NULL,
    week_b      DATE        NOT NULL,
    value       DOUBLE PRECISION NOT NULL CHECK (value >= 0 AND value < 'Infinity'::float8),
    n           INTEGER     NOT NULL CHECK (n >= 1),
    computed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT officer_kpi_baselines_weeks CHECK (
        week_a < week_b AND extract(isodow FROM week_a) = 1 AND extract(isodow FROM week_b) = 1)
);

CREATE INDEX IF NOT EXISTS officer_kpi_baselines_officer
    ON public.officer_kpi_baselines (owner_id, officer, metric, computed_at);
CREATE UNIQUE INDEX IF NOT EXISTS officer_kpi_baselines_one_per_window
    ON public.officer_kpi_baselines (owner_id, officer, metric, week_a, week_b);

-- 🔴 FROZEN: no row is ever changed.
CREATE OR REPLACE FUNCTION public.muster_kpi_baseline_frozen() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
BEGIN
    RAISE EXCEPTION 'officer_kpi_baselines is insert-only: a new baseline is a new row'
        USING ERRCODE = 'check_violation';
END
$$;

DROP TRIGGER IF EXISTS kpi_baseline_frozen ON public.officer_kpi_baselines;
CREATE TRIGGER kpi_baseline_frozen BEFORE UPDATE ON public.officer_kpi_baselines
    FOR EACH ROW EXECUTE FUNCTION public.muster_kpi_baseline_frozen();

ALTER TABLE public.officer_kpi_baselines ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.officer_kpi_baselines ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.officer_kpi_baselines FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.officer_kpi_baselines;
CREATE POLICY owner_isolation ON public.officer_kpi_baselines
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.officer_kpi_baselines TO muster_app;
