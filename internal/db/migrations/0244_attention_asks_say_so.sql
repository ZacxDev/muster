-- muster 0244 — THE OWNER'S SAY-SO AN ASK WAS FILED UNDER (internal/api
-- chief_say_so.go; docs/chief.md "Your answer counts as your say-so").
--
--   attention_asks.say_so_message_id
--       the owner's TYPED chat message (chat_messages.id) whose say-so the
--       chief's turn carried when it filed this ask: the owner's own typed
--       turn, or an answer turn chained from one. NULL on an ask filed in a
--       turn that did not count (a plugin, mail or routed message, a nudge, a
--       turn nobody typed), on every ask that is not the chief's own question,
--       and on every row written before this migration.
--
-- Written once, right after the ask is filed, by muster's own check of the
-- turn (never from anything the chief sends); read when the owner's answer to
-- the ask is delivered and the chief acts on it.
--
-- The message is a foreign key with ON DELETE SET NULL: a deleted chat ends
-- the chain. The columns inherit the table's row-level security; no policy
-- changes. Must apply after 0243 (the contiguity test refuses a gap).
-- Idempotent. 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- columns — its column lists are named, never `*` — so an answer just stops
-- counting as say-so):
-- [rollback-sql]
--   DROP INDEX IF EXISTS public.attention_asks_say_so_message;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS say_so_message_id;
--   DELETE FROM schema_migrations WHERE version = 244;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks
    ADD COLUMN IF NOT EXISTS say_so_message_id BIGINT REFERENCES public.chat_messages (id) ON DELETE SET NULL;

-- A chat's messages deleted (a session removed) look their asks up by it.
CREATE INDEX IF NOT EXISTS attention_asks_say_so_message ON public.attention_asks (say_so_message_id)
    WHERE say_so_message_id IS NOT NULL;
