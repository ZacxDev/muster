-- muster 0216 — A HAND-OFF RECORDS WHETHER IT NAMED ITS TARGET, AND A ROUTED ONE STAYS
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
--   officer_task_handoffs.routed_at
--       when that release happened. The row is KEPT, not deleted: it still
--       counts toward the officer's hand-offs in a day (no refund), and it is
--       what refuses an untargeted retry on the task — after the chief has
--       put the task to the owner, only a hand-off naming its target is taken
--       (builtin.ErrHandoffNeedsTarget). So a task can no longer loop through
--       chief turns and owner asks without bound.
--
--   UNIQUE (owner_id, task_id) becomes a partial unique index over the rows
--   NOT routed: a task still has at most one live hand-off, and its routed
--   ones are kept beside it.
--
-- Rows written before this column are backfilled from the one fact that
-- tells them apart: a targeted row was inserted already stamped, so its
-- chief_turn_at is its created_at (one now(), one transaction); an untargeted
-- row is stamped later, by another transaction.
--
-- No row-level security change (0208's owner policy covers the column).
-- Every statement is idempotent. Must apply after its predecessor, 0215 (the
-- contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   SET LOCAL muster.scope = 'all';
--   DELETE FROM public.officer_task_handoffs WHERE routed_at IS NOT NULL;
--   DROP INDEX IF EXISTS public.officer_task_handoffs_live_task;
--   ALTER TABLE public.officer_task_handoffs ADD CONSTRAINT officer_task_handoffs_owner_id_task_id_key UNIQUE (owner_id, task_id);
--   ALTER TABLE public.officer_task_handoffs DROP COLUMN IF EXISTS routed_at;
--   ALTER TABLE public.officer_task_handoffs DROP COLUMN IF EXISTS targeted;
--   DELETE FROM schema_migrations WHERE version = 216;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_task_handoffs ADD COLUMN IF NOT EXISTS targeted BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE public.officer_task_handoffs ADD COLUMN IF NOT EXISTS routed_at TIMESTAMPTZ;

ALTER TABLE public.officer_task_handoffs DROP CONSTRAINT IF EXISTS officer_task_handoffs_owner_id_task_id_key;
CREATE UNIQUE INDEX IF NOT EXISTS officer_task_handoffs_live_task
    ON public.officer_task_handoffs (owner_id, task_id) WHERE routed_at IS NULL;

-- The backfill: the table is under FORCED row-level security, which binds its
-- owner too, so the scope is set for this transaction (the migration runner
-- sets it as well; stated so the file is right when applied by hand).
SET LOCAL muster.scope = 'all';

UPDATE public.officer_task_handoffs SET targeted = true
 WHERE NOT targeted AND chief_turn_at IS NOT NULL AND chief_turn_at = created_at;
