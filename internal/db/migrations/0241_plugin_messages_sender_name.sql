-- muster 0241 — A PLUGIN MAY NAME A MESSAGE'S SENDER FOR DISPLAY
-- (internal/plugins MessageIn.SenderName; docs/plugins.md#post-pluginv1messages-an-inbound-message).
--
--   plugin_messages.sender_name   the plugin's display name for the sender
--       ("#team-chat" for a chat channel, a person's name for a direct
--       message), one line, at most 200 characters. The one-line surfaces
--       (an ask's headline and the first line of its question) lead with it
--       when it is set, and with the raw `sender` otherwise; the ask's From
--       line keeps the raw `sender`, its full provenance. NULL when the plugin
--       sent none. Written only at insert; no statement updates it.
--
-- The CHECK is added NOT VALID, then VALIDATEd (0186's pattern). Every
-- existing row has sender_name NULL (the column is new), so the check's scan
-- passes every row.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes the column):
-- an older image leads with the raw sender, as before.
--
-- The column inherits the table's row-level security; no policy changes.
-- Must apply after 0240 (the contiguity test refuses a gap). Idempotent.
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
-- [rollback-sql]
--   ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_sender_name_check;
--   ALTER TABLE public.plugin_messages DROP COLUMN IF EXISTS sender_name;
--   DELETE FROM schema_migrations WHERE version = 241;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugin_messages ADD COLUMN IF NOT EXISTS sender_name TEXT;

ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_sender_name_check;
ALTER TABLE public.plugin_messages ADD CONSTRAINT plugin_messages_sender_name_check
    CHECK (sender_name IS NULL OR char_length(sender_name) BETWEEN 1 AND 200) NOT VALID;
ALTER TABLE public.plugin_messages VALIDATE CONSTRAINT plugin_messages_sender_name_check;
