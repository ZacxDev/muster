-- muster 0231 — AT MOST ONE OPEN ASK PER PLUGIN MESSAGE, NOT ONE FOR ALL TIME.
--
-- 0051's attention_asks_one_per_plugin_message was unique over asks in EVERY
-- state. A message that ever had an ask (expired, answered, or withdrawn after
-- a draft or a route that later failed) could therefore never have another:
-- raising one was a silent no-op. When the chief's route of such a message is
-- refused for want of an exact target (internal/api route_exact_target.go),
-- muster puts the message in front of the owner with an ask, and that no-op
-- left the message with no open surface at all. The index now covers OPEN asks
-- only: one open ask per message at a time, as before, and a new one once the
-- last is closed.
--
-- The unrouted-message sweep is unchanged: it raises its own ask only for a
-- message that never had one (internal/plugins unroutedDue), so a message the
-- owner already answered or dismissed is not raised again by it.
--
-- Must apply after 0230 (the contiguity test refuses a gap). Not re-applied by
-- db.RLSOn (no policy, grant or default change); idempotent.
--
-- ROLLBACK. The old index is unique over every state, so before it can be
-- rebuilt each message must keep its link on ONE ask only (its newest); the
-- older asks keep their text and state, unlinked, as 0051's ON DELETE SET NULL
-- would leave them:
-- [rollback-sql]
--   UPDATE public.attention_asks a SET plugin_message_id = NULL
--       WHERE a.plugin_message_id IS NOT NULL AND EXISTS (SELECT 1 FROM public.attention_asks b
--           WHERE b.plugin_message_id = a.plugin_message_id AND b.id > a.id);
--   DROP INDEX IF EXISTS public.attention_asks_one_open_per_plugin_message;
--   CREATE UNIQUE INDEX IF NOT EXISTS attention_asks_one_per_plugin_message
--       ON public.attention_asks (plugin_message_id) WHERE plugin_message_id IS NOT NULL;
--   DELETE FROM schema_migrations WHERE version = 231;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

DROP INDEX IF EXISTS public.attention_asks_one_per_plugin_message;

CREATE UNIQUE INDEX IF NOT EXISTS attention_asks_one_open_per_plugin_message
    ON public.attention_asks (plugin_message_id) WHERE plugin_message_id IS NOT NULL AND status = 'open';
