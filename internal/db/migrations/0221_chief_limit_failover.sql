-- muster 0221 — THE CHIEF'S CLAUDE ACCOUNTS AT THEIR LIMIT: THE OPENROUTER
-- FALLBACK CHAT (internal/api chief_limit.go; docs/chief.md "When the chief's
-- Claude account reaches its limit").
--
--   chat_sessions.fallback_of
--       on a chief chat opened by "Continue on OpenRouter": the Claude chat it
--       continues, NULL for every other chat. It is what offers "Switch back
--       to Claude" in that chat once a Claude account is usable again, and it
--       is cleared once the conversation has been carried back.
--
-- A plain id, not a foreign key: the store writes it only when both chats are
-- the same agent's (agents.PGStore.MarkFallbackChat, under the owner's row
-- security), and a chat it names that is gone is read as "nothing to carry
-- back" (internal/api handleChiefSwitchBack answers 409).
--
-- No row-level security change: a column on chat_sessions, under its own
-- owner isolation. Not re-applied by db.RLSOn. Idempotent. Must apply after
-- its predecessor, 0220 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column — its column lists are named, never `*` — so no chat offers Switch
-- back):
--   ALTER TABLE public.chat_sessions DROP COLUMN IF EXISTS fallback_of;
--   DELETE FROM schema_migrations WHERE version = 221;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chat_sessions ADD COLUMN IF NOT EXISTS fallback_of BIGINT;
