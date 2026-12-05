-- muster 0214 — A HAND-OFF RECORDS WHETHER IT NAMED ITS TARGET
-- (internal/officers/builtin handoffs.go, internal/api officer_task_handoff.go;
-- docs/officers-builtin.md "Handing a task to the chief").
--
--   officer_task_handoffs.targeted
--       true for a hand-off whose officer named the target: muster filed the
--       owner's approval card itself and never put it to the chief. false for
--       one put to the chief as a turn. A hand-off is once per task, so the
--       row must say which kind it is: when the chief answers an untargeted
--       hand-off by putting the task to the owner as a question instead of
--       starting an agent (task_route_attention), muster releases the row
--       (builtin.ReleaseRoutedHandoff) and the officer may hand the task off
--       again, with a target. A targeted row is never released that way: its
--       card is the owner's to answer.
--
-- Rows written before this column are backfilled from the one fact that
-- tells them apart: a targeted row was inserted already stamped, so its
-- chief_turn_at is its created_at (one now(), one transaction); an untargeted
-- row is stamped later, by another transaction.
--
-- No row-level security change (0208's owner policy covers the column).
-- Every statement is idempotent. Must apply after its predecessor, 0213 (the
-- contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   ALTER TABLE public.officer_task_handoffs DROP COLUMN IF EXISTS targeted;
--   DELETE FROM schema_migrations WHERE version = 214;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_task_handoffs ADD COLUMN IF NOT EXISTS targeted BOOLEAN NOT NULL DEFAULT false;

-- The backfill: the table is under FORCED row-level security, which binds its
-- owner too, so the scope is set for this transaction (the migration runner
-- sets it as well; stated so the file is right when applied by hand).
SET LOCAL muster.scope = 'all';

UPDATE public.officer_task_handoffs SET targeted = true
 WHERE NOT targeted AND chief_turn_at IS NOT NULL AND chief_turn_at = created_at;
