-- muster 0256 — WHICH OF ITS COPIES RAN AN OFFICER'S ITEM, KEPT AFTER IT
-- FINISHED (internal/officers/builtin backend.go Claim and ClaimNext, runs.go
-- RunOf; internal/api officer_run_chat.go; docs/officers-builtin.md "A run as
-- a chat").
--
--   officer_items.ran_by   the instance (its agent's name) that last claimed
--       the item, written by the claim itself, beside claimed_by. claimed_by
--       is the HOLDER and is cleared when the item finishes, is released or
--       waits; ran_by is never cleared, so a finished run still says which
--       copy's conversation it ran in. NULL for an item never claimed, and for
--       every item claimed before this migration (its run is then shown
--       without its conversation, rather than guessed at).
--
-- A column on an existing table: it inherits officer_items' row-level
-- security (owner_isolation), so a person reads it only on their own (or
-- their team's) items, as every other column.
--
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   ALTER TABLE public.officer_items DROP COLUMN IF EXISTS ran_by;
--   DELETE FROM schema_migrations WHERE version = 256;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_items ADD COLUMN IF NOT EXISTS ran_by TEXT
    CHECK (ran_by IS NULL OR length(ran_by) BETWEEN 1 AND 200);
