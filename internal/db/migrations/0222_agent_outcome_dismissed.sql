-- muster 0222 — THE OWNER CAN DISMISS THEIR CHIEF'S FAILED-TURN NOTICE
-- (internal/agentoutcome store.go Dismiss; internal/api agent_outcome_dismiss.go;
-- internal/ui agent_outcome.go).
--
--   agents.outcome_dismissed_at  when the owner dismissed the CURRENT failure
--       of their chief (outcome 'failed'): the notice above its chat, the
--       strip's badge and the sidebar's marker are then not drawn. NULL while
--       nobody dismissed it.
--
-- 🔴 KEYED TO THE FAILURE, NOT TO THE AGENT. Every failed turn's write
-- (agentoutcome.Store.Fail) sets it back to NULL, so a NEW failure is shown
-- again whatever was dismissed before; and a dismissal is a write conditional
-- on the outcome still being 'failed' at the outcome_at the page showed, so a
-- page drawn before a recovery and a new failure dismisses nothing.
--
-- Like the other outcome columns (0088) it does NOT write updated_at. 🔴 THE
-- WRITE RUNS AS THE SYSTEM (internal/api outcomeCtx), so row-level security is
-- NOT what guards it: the guard is the dismiss handler's own read of the row
-- AS THE PRINCIPAL (another owner's agent is not found) followed by its check
-- that the row's owner IS the principal and the agent is their chief; only
-- then is the system write made.
--
-- Inert without its code: an older image never reads or writes it. Idempotent
-- (IF NOT EXISTS). Must apply after its predecessor, 0221_chief_limit_failover (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved: another
-- open change also uses 0222, and whichever merges second takes 0223.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column, and a dismissed failure is simply shown again):
--   ALTER TABLE public.agents DROP COLUMN IF EXISTS outcome_dismissed_at;
--   DELETE FROM schema_migrations WHERE version = 222;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS outcome_dismissed_at TIMESTAMPTZ;
