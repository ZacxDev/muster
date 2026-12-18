-- muster 0249 — A FAILED TURN'S KIND, STORED WITH ITS OUTCOME
-- (internal/agentoutcome store.go Fail; internal/api agent_outcome.go
-- turnFailureCounts; internal/ui agent_outcome.go).
--
--   agents.outcome_failure_type  the runtime's typed failure of the CURRENT
--       failed turn (ccd's `type`: not_submitted, not_ready, rate_limited, …),
--       '' for a failure the runtime did not type. NULL: a failure recorded
--       before this column (or none).
--   agents.outcome_failure_code  that failure's `code` (a not_submitted's
--       input_cleared or unconfirmed), '' for none.
--
-- 🔴 WHY: the failed-turn notice said a typed failure in words by RE-PARSING
-- the stored reason (its "responses HTTP <status>: <json>" text). The kind is
-- now written beside the reason by the one write that records a failure, and
-- the notice reads the columns; a NULL row (recorded before) is drawn with the
-- generic words.
--
-- Like the other outcome columns (0088, 0222) it does NOT write updated_at and
-- is written as the system (internal/api outcomeCtx). Inert without its code:
-- an older image never reads or writes them. Idempotent (IF NOT EXISTS). Must
-- apply after its predecessor, 0248_plugin_post_metrics (#1497; the contiguity
-- test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads them):
--   ALTER TABLE public.agents DROP COLUMN IF EXISTS outcome_failure_type,
--     DROP COLUMN IF EXISTS outcome_failure_code;
--   DELETE FROM schema_migrations WHERE version = 249;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS outcome_failure_type TEXT,
  ADD COLUMN IF NOT EXISTS outcome_failure_code TEXT;
