-- muster 0208 — A PLUGIN MESSAGE THE CHIEF'S WINDOW CAN NEVER TAKE IS REFUSED
-- (internal/plugins deliver.go; internal/api chief_host_turns.go;
-- docs/design/three-components.md, "As built: PR 5b").
--
--   plugin_messages.status 'refused'
--       a message whose turn the chief on a host's window can never take:
--       the paste refuses its text (over mirror.MaxPaste, which muster renders
--       within, or text the paste will not type). NOTHING WAS TYPED, so it is
--       not 'unconfirmed' ("may have been pasted"), and it is never queued
--       again: queued, it would be refused at every attempt and hold up every
--       message behind it. Settled (delivered_at set) like the other two
--       outcomes; it keeps the chief it was refused for in agent_id.
--
-- Only the status set grows: no column, no row-level security change (0015's
-- owner policy covers the row). Written only with MUSTER_CHIEF_RUNTIME=host.
-- Every statement is idempotent. Must apply after its predecessor, 0207 (the
-- contiguity test refuses a gap).
--
-- ROLLBACK (after rolling the image back; an older image never writes it):
--   UPDATE public.plugin_messages SET status = 'unconfirmed' WHERE status = 'refused';
--   ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_status_check;
--   ALTER TABLE public.plugin_messages ADD CONSTRAINT plugin_messages_status_check
--     CHECK (status IN ('queued', 'delivering', 'delivered', 'unconfirmed'));
--   DELETE FROM schema_migrations WHERE version = 208;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugin_messages DROP CONSTRAINT IF EXISTS plugin_messages_status_check;
ALTER TABLE public.plugin_messages ADD CONSTRAINT plugin_messages_status_check
    CHECK (status IN ('queued', 'delivering', 'delivered', 'unconfirmed', 'refused'));
