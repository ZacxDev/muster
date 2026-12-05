-- muster 0215 — THE INDEX A PERSON'S CHAT WITH AN OFFICER READS ITS ASKS BY
-- (internal/officers/builtin chat_asks.go; internal/api officer_chat_asks.go;
-- docs/officers-builtin.md "Chat with it").
--
--   officer_items_asked  (owner_id, officer, updated_at) of the items that
--       carry at least one ask (officer_items.asks, 0120): the chat's newest
--       items with asks, re-read on every refresh of the Chat tab. Without
--       it the read filtered every one of the officer's items (a sequential
--       scan of the table on a measured fixture); with it, it reads only the
--       items that carry asks, newest first, and stops at its limit. The
--       predicate is the read's own (asks <> '[]'), so the planner can use it.
--
-- Inert without its code: an older image never reads it. Idempotent (IF NOT
-- EXISTS).
--
-- Must apply after its predecessor, 0214_plugin_content_templates (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (optional; an older image ignores it):
--   DROP INDEX IF EXISTS public.officer_items_asked;
--   DELETE FROM schema_migrations WHERE version = 215;

SET LOCAL lock_timeout = '3s';

CREATE INDEX IF NOT EXISTS officer_items_asked
    ON public.officer_items (owner_id, officer, updated_at)
    WHERE asks <> '[]'::jsonb;
