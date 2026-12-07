-- muster 0221 — THE CHIEF'S CLAUDE ACCOUNT AT ITS LIMIT: THE HOST CHIEF'S
-- ACCOUNT AND THE OPENROUTER FALLBACK CHAT (internal/api chief_limit.go,
-- chief_limit_host.go; docs/chief.md "When the chief's Claude account reaches
-- its limit").
--
--   chief_preferences.cc_account
--       the Claude account (an account pool NAME, never a token) the owner's
--       chief on a machine runs on, '' for the machine's own Claude Code
--       login. muster moves it when the chief's window hits its usage limit and
--       another of the owner's accounts is usable, and starts every later
--       chief window on that machine on it.
--   chat_sessions.fallback_of
--       on a chief chat opened by "Continue on OpenRouter": the Claude chat it
--       continues, NULL for every other chat. It is what offers "Switch back
--       to Claude" in that chat once a Claude account is usable again, and it
--       is cleared once the conversation has been carried back.
--
-- No row-level security change: columns on owned tables under their existing
-- owner isolation (0060's for chief_preferences, chat_sessions' own). Not
-- re-applied by db.RLSOn. Every statement is idempotent. Must apply after its
-- predecessor, 0220 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads either
-- column — its column lists are named, never `*` — so a host chief starts on
-- the machine's own login again and no chat offers Switch back):
--   ALTER TABLE public.chat_sessions DROP COLUMN IF EXISTS fallback_of;
--   ALTER TABLE public.chief_preferences DROP CONSTRAINT IF EXISTS chief_preferences_cc_account_shape;
--   ALTER TABLE public.chief_preferences DROP COLUMN IF EXISTS cc_account;
--   DELETE FROM schema_migrations WHERE version = 221;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chief_preferences ADD COLUMN IF NOT EXISTS cc_account TEXT NOT NULL DEFAULT '';

-- An account name's own shape (internal/ccpool ValidName), or ''.
ALTER TABLE public.chief_preferences DROP CONSTRAINT IF EXISTS chief_preferences_cc_account_shape;
ALTER TABLE public.chief_preferences ADD CONSTRAINT chief_preferences_cc_account_shape CHECK (
    cc_account = '' OR cc_account ~ '^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$'
);

-- A plain id, not a foreign key: the store writes it only when both chats are
-- the same agent's (agents.PGStore.MarkFallbackChat, under the owner's row
-- security), and a chat it names that is gone is read as "nothing to carry
-- back" (internal/api handleChiefSwitchBack answers 409).
ALTER TABLE public.chat_sessions ADD COLUMN IF NOT EXISTS fallback_of BIGINT;
