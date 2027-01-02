-- muster 0241 — A PLUGIN MAY NAME A MESSAGE'S SENDER FOR DISPLAY AND MARK A
-- MESSAGE A STATUS MESSAGE; A STATUS MESSAGE IS NOTED AT MOST ONCE
-- (internal/plugins MessageIn.SenderName, MessageIn.Class; internal/api
-- noteMessage; docs/plugins.md#post-pluginv1messages-an-inbound-message).
--
--   plugin_messages.sender_name   the plugin's display name for the sender
--       ("#team-chat" for a chat channel, a person's name for a direct
--       message), one line, at most 200 characters. An ask's headline and the
--       first line of its question lead with it when it is set, and with the
--       raw `sender` otherwise; the ask's From line keeps the raw `sender`,
--       its full provenance. NULL when the plugin sent none.
--
--   plugin_messages.message_class   the plugin's `class`: 'status' marks a
--       message that reports something and asks nothing of the owner. One the
--       chief does not route or act on is recorded for the owner as a closed
--       notice, never an open ask. NULL when the plugin sent none: today's
--       behaviour. (Not no_reply: no_reply says nobody may reply, not that
--       nobody needs to act.)
--
--   attention_asks_one_notice_per_plugin_message   at most ONE notice per
--       plugin message (a noted message's closed notice), so two routes, or a
--       route and the sweep, racing to note one file one. No row has a notice
--       naming a plugin message before this migration (the application
--       refused one), so the build indexes none.
--
-- Both columns are written only at insert; no statement updates them. The
-- CHECKs are added NOT VALID, then VALIDATEd (0186's pattern). Every existing
-- row has both NULL (the columns are new), so the checks' scans pass every row.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes the columns):
-- an older image leads with the raw sender, and asks about a status message
-- as about any other.
--
-- The columns inherit the tables' row-level security; no policy changes.
-- Must apply after 0240 (the contiguity test refuses a gap). Idempotent.
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads them):
-- [rollback-sql]
--   DROP INDEX IF EXISTS public.attention_asks_one_notice_per_plugin_message;
--   ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_message_class_check;
--   ALTER TABLE public.plugin_messages DROP COLUMN IF EXISTS message_class;
--   ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_sender_name_check;
--   ALTER TABLE public.plugin_messages DROP COLUMN IF EXISTS sender_name;
--   DELETE FROM schema_migrations WHERE version = 241;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugin_messages ADD COLUMN IF NOT EXISTS sender_name TEXT;
ALTER TABLE public.plugin_messages ADD COLUMN IF NOT EXISTS message_class TEXT;

ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_sender_name_check;
ALTER TABLE public.plugin_messages ADD CONSTRAINT plugin_messages_sender_name_check
    CHECK (sender_name IS NULL OR char_length(sender_name) BETWEEN 1 AND 200) NOT VALID;
ALTER TABLE public.plugin_messages VALIDATE CONSTRAINT plugin_messages_sender_name_check;

ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_message_class_check;
ALTER TABLE public.plugin_messages ADD CONSTRAINT plugin_messages_message_class_check
    CHECK (message_class IS NULL OR message_class = 'status') NOT VALID;
ALTER TABLE public.plugin_messages VALIDATE CONSTRAINT plugin_messages_message_class_check;

CREATE UNIQUE INDEX IF NOT EXISTS attention_asks_one_notice_per_plugin_message
    ON public.attention_asks (plugin_message_id) WHERE plugin_message_id IS NOT NULL AND kind = 'notice';
