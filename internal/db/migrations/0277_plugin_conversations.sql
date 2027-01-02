-- muster 0277 — WHICH CONVERSATION A PLUGIN'S MESSAGE BELONGS TO
-- (docs/plugins.md#which-conversation-a-message-belongs-to; internal/plugins
-- conversations.go).
--
--   plugin_messages.refs   what the plugin said of each upstream message one
--       delivery carries, in the order of its text: its id, whether the owner's
--       own account wrote it, what it replies to, and the marks of the agents
--       that wrote it. NULL for a plugin that says nothing, and for every
--       message from before this. Part of what arrived, so it never changes.
--   session_routes.by_conversation   muster made the route itself, because the
--       message continues a conversation the session is in.
--   session_routes.chief_told_at     when the chief was told of such a route.
--   agents.message_mark    what an agent's messages to people carry, so that a
--       reply finds who wrote them: random, never made from its id, which is a
--       small number anybody could try.
--   plugin_message_handling.handler  gains 'conversation'.
--
-- No new table or policy: 0015's, 0021's, 0107's and the agents' policies and grants cover
-- the columns, so db.RLSOn re-applies nothing for them. Idempotent.
--
-- 🔴 RENUMBER IT if another migration takes 0277 first.
--
-- ROLLBACK (after rolling the image back; an older image never reads them, and
-- hands such a route's message back to the chief as any other's. It holds the
-- answer of one still open for its owner: the route's audit row has a judged_why):
--   DROP TRIGGER IF EXISTS plugin_messages_refs_immutable ON public.plugin_messages;
--   DROP FUNCTION IF EXISTS public.plugin_messages_refs_immutable();
--   DROP INDEX IF EXISTS public.plugin_messages_thread_idx;
--   DROP INDEX IF EXISTS public.session_routes_untold_idx;
--   ALTER TABLE public.plugin_messages DROP COLUMN IF EXISTS refs;
--   ALTER TABLE public.session_routes DROP COLUMN IF EXISTS by_conversation, DROP COLUMN IF EXISTS chief_told_at;
--   ALTER TABLE public.agents DROP COLUMN IF EXISTS message_mark;
--   DELETE FROM schema_migrations WHERE version = 277;
-- The widened handler CHECK may stay.

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugin_messages ADD COLUMN IF NOT EXISTS refs JSONB;
ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_refs_shape;
ALTER TABLE public.plugin_messages ADD CONSTRAINT plugin_messages_refs_shape
    CHECK (refs IS NULL OR (jsonb_typeof(refs) = 'array' AND jsonb_array_length(refs) BETWEEN 1 AND 200)) NOT VALID;
ALTER TABLE public.plugin_messages VALIDATE CONSTRAINT plugin_messages_refs_shape;

CREATE OR REPLACE FUNCTION public.plugin_messages_refs_immutable() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
BEGIN
    IF NEW.refs IS DISTINCT FROM OLD.refs THEN
        RAISE EXCEPTION 'plugin_messages: what a message''s parts are is immutable (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS plugin_messages_refs_immutable ON public.plugin_messages;
CREATE TRIGGER plugin_messages_refs_immutable BEFORE UPDATE OF refs ON public.plugin_messages
    FOR EACH ROW EXECUTE FUNCTION public.plugin_messages_refs_immutable();

-- One channel's messages.
CREATE INDEX IF NOT EXISTS plugin_messages_thread_idx
    ON public.plugin_messages (plugin_id, thread, id) WHERE refs IS NOT NULL;

ALTER TABLE public.session_routes ADD COLUMN IF NOT EXISTS by_conversation BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE public.session_routes ADD COLUMN IF NOT EXISTS chief_told_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS session_routes_untold_idx
    ON public.session_routes (owner_id, id) WHERE by_conversation AND chief_told_at IS NULL;

-- A default that differs by row: each existing agent gets its own.
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS message_mark TEXT NOT NULL
    DEFAULT encode(substring(uuid_send(gen_random_uuid()) from 9 for 8), 'hex')
    CONSTRAINT agents_message_mark_shape CHECK (message_mark ~ '^[0-9a-f]{16}$');

ALTER TABLE public.plugin_message_handling DROP CONSTRAINT IF EXISTS plugin_message_handling_handler_check;
ALTER TABLE public.plugin_message_handling ADD CONSTRAINT plugin_message_handling_handler_check
    CHECK (handler IN ('fleet_report', 'thread', 'closed_pr', 'pr_route', 'mail_resume', 'task_event_mention',
                       'task_forward', 'task_route', 'task_board', 'task_claimed', 'rule', 'chief', 'conversation')) NOT VALID;
ALTER TABLE public.plugin_message_handling VALIDATE CONSTRAINT plugin_message_handling_handler_check;
