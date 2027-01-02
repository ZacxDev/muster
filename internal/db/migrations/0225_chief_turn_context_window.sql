-- muster 0225 — THE CONTEXT WINDOW A CHIEF TURN'S RUNTIME REPORTED
-- (internal/chiefusage; internal/api chief_chats.go contextWindow; docs/chief.md
-- "The context meter").
--
--   chief_turn_usage.context_window  the context window, in tokens, the runtime
--       that ran the turn said it ran on: a Claude Code CLI's own, read by ccd
--       from its status line (cmd/ccd statusline.go). The chief chat's context
--       meter measures the turn's context_tokens against it. NULL when the
--       runtime reported none (an older ccd, an opencode session, a turn with
--       no usage) and for every row before this migration: the meter then
--       falls back on muster's own table of model windows, as before.
--
-- Must apply after 0224 (the contiguity test refuses a gap). One new column on
-- an owned table: its row-level security covers it; not re-applied by
-- db.RLSOn. Idempotent.
--
-- ROLLBACK. An older image neither writes nor reads the column; it may stay.
-- To drop it:
--   ALTER TABLE chief_turn_usage DROP COLUMN IF EXISTS context_window;
--   DELETE FROM schema_migrations WHERE version = 225;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chief_turn_usage ADD COLUMN IF NOT EXISTS context_window BIGINT
    CHECK (context_window IS NULL OR context_window > 0);
