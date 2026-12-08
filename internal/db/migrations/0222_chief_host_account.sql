-- muster 0222 — THE CHIEF ON A MACHINE: WHICH CLAUDE ACCOUNT IT RUNS ON
-- (internal/api chief_limit_host.go; internal/chiefpref host.go; docs/chief.md
-- "When the chief's Claude account reaches its limit").
--
--   chief_preferences.cc_account
--       the Claude account (an account pool NAME, never a token) the owner's
--       chief on a machine runs on, '' for the machine's own Claude Code
--       login. muster moves it when the chief's window hits its usage limit and
--       another of the owner's accounts is usable, and starts every later
--       chief window on that machine on it.
--
-- No row-level security change: a column on an owned table under 0060's
-- owner_isolation. Not re-applied by db.RLSOn. Every statement is idempotent.
-- Must apply after its predecessor, 0221 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column, so a host chief starts on the machine's own login again):
--   ALTER TABLE public.chief_preferences DROP CONSTRAINT IF EXISTS chief_preferences_cc_account_shape;
--   ALTER TABLE public.chief_preferences DROP COLUMN IF EXISTS cc_account;
--   DELETE FROM schema_migrations WHERE version = 222;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chief_preferences ADD COLUMN IF NOT EXISTS cc_account TEXT NOT NULL DEFAULT '';

-- An account name's own shape (internal/ccpool ValidName), or ''.
ALTER TABLE public.chief_preferences DROP CONSTRAINT IF EXISTS chief_preferences_cc_account_shape;
ALTER TABLE public.chief_preferences ADD CONSTRAINT chief_preferences_cc_account_shape CHECK (
    cc_account = '' OR cc_account ~ '^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$'
);
