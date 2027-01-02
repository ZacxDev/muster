-- muster 0242 — HOW LONG EACH TOOL CALL TOOK (internal/agents transcript.go
-- PartCollector; docs/chief.md "How long each step took").
--
--   chat_messages.tool_ms
--       on a tool_result row: the milliseconds between its tool call and its
--       result — for a tool the runtime ran itself (Claude Code), from the
--       call's record to its result's in the runtime's own transcript; for one
--       muster's tool loop dispatched, by muster's clock between the two
--       events — at most a day (agents.MaxToolMS). NULL on every other row,
--       for a runtime that reports no times (opencode), on a result whose call
--       muster did not see in the same turn, and on every row written before
--       this migration. A measured call shorter than a millisecond is stored
--       as 1, so 0 is never written.
--
-- A turn's rows are all stored when the turn ends, so their created_at cannot
-- break a slow turn down; this column can. It is written in the same INSERT as
-- the row (agents.PGStore.AddChatMessage): no extra statement per call.
--
-- The column inherits the table's row-level security; no policy changes.
-- Must apply after 0241 (the contiguity test refuses a gap). Idempotent.
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column — its column lists are named, never `*` — so it shows no durations):
-- [rollback-sql]
--   ALTER TABLE public.chat_messages DROP CONSTRAINT IF EXISTS chat_messages_tool_ms_shape;
--   ALTER TABLE public.chat_messages DROP COLUMN IF EXISTS tool_ms;
--   DELETE FROM schema_migrations WHERE version = 242;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chat_messages ADD COLUMN IF NOT EXISTS tool_ms INTEGER;

-- NOT VALID: every existing row is NULL, so there is nothing to check, and a
-- validating scan of the whole table under its lock would buy nothing. New and
-- updated rows are checked all the same.
ALTER TABLE public.chat_messages DROP CONSTRAINT IF EXISTS chat_messages_tool_ms_shape;
ALTER TABLE public.chat_messages ADD CONSTRAINT chat_messages_tool_ms_shape CHECK (
    tool_ms IS NULL OR (tool_ms > 0 AND kind = 'tool_result')) NOT VALID;
