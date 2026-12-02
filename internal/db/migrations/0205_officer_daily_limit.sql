-- muster 0205 — AN OFFICER'S DAILY SPENDING LIMIT, SET ON ITS PAGE
-- (internal/officers budget.go DailyBudget; internal/officers/builtin
-- daily_limit.go; internal/api officer_daily_limit.go;
-- docs/officers-builtin.md "An officer's page").
--
--   officer_defs.daily_limit_usd   the daily spending limit its owner (or a
--       manager of its team) set on the officer's page. NULL: none set, so
--       the declared daily_budget_usd (MUSTER_OFFICERS) is the limit, as
--       before. A value takes precedence over the declared one; 0 is "no
--       limit". The same bounds as daily_budget_usd: 0 to 1000 USD.
--
--   Every reader of the limit — the wake loop, the claim, the raise, the
--   pages — reads it through officers.Officer.DailyBudget, which applies
--   this column and today's raise (officer_cap_raises, 0157) over the
--   declared value: ONE rule.
--
-- No row-level security change: one nullable column on 0118's owned def
-- (its policies and 0127's share class: a team's officer's limit is its
-- managers' to set). db.RLSOn re-applies 0118's body, which creates the
-- table only if it is missing, so it never drops this column.
--
-- Every statement is idempotent. Must apply after its predecessor, 0204 (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column, so each officer goes back to its declared daily_budget_usd):
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS daily_limit_usd;
--   DELETE FROM schema_migrations WHERE version = 205;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_defs ADD COLUMN IF NOT EXISTS daily_limit_usd DOUBLE PRECISION
    CONSTRAINT officer_defs_daily_limit_usd_check CHECK (daily_limit_usd IS NULL OR (daily_limit_usd >= 0 AND daily_limit_usd <= 1000));
