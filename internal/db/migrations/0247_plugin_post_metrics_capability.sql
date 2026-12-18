-- muster 0247 — THE `post_metrics` PLUGIN CAPABILITY (docs/plugins.md
-- "Post metrics: engagement snapshots of sent posts"; internal/plugins
-- post_metrics.go).
--
--   plugins.capabilities 'post_metrics'   the plugin READS ENGAGEMENT
--       COUNTERS of the posts it sent: muster schedules reads of each of its
--       sent posts at fixed offsets after the send (0248's
--       plugin_post_metrics), and the plugin claims and answers them
--       (POST /plugin/v1/post-metrics/claim, …/{id}/answer). Needs messages
--       (the application's rule, internal/plugins validCapabilities): only a
--       messages plugin sends drafts. Not pairable: the owner turns it on, on
--       the plugin's card. A plugin without it gets no reads scheduled and is
--       refused the two routes.
--
-- Its own migration, apart from 0248's table, ON PURPOSE: db.RLSOn re-applies
-- 0248 (an owned table), and a re-application of a capability CHECK would
-- NARROW it again once a later capability migration has widened it.
--
-- 🔴 A LATER CAPABILITY MIGRATION MUST LIST EVERY CAPABILITY, NOT JUST ITS OWN
-- (internal/db TestPluginCapabilityChecksMatchGo). GUARDED, as 0196 is, so a
-- re-application never narrows this CHECK.
--
-- Must apply after 0246 (the contiguity test refuses a gap); 🔴 RENUMBER IT
-- (and 0248 with it) if another migration takes 0247 first.
--
-- ROLLBACK (roll the image back first; an older image does not know the
-- capability, and 0248's rollback drops the table):
--   UPDATE public.plugins SET capabilities = array_remove(capabilities, 'post_metrics')
--    WHERE 'post_metrics' = ANY (capabilities);
--   ALTER TABLE public.plugins DROP CONSTRAINT IF EXISTS plugins_capabilities_known;
--   ALTER TABLE public.plugins ADD CONSTRAINT plugins_capabilities_known
--     CHECK (capabilities <@ ARRAY['messages', 'viewer', 'draft_checks', 'chief_extension', 'tasks', 'app', 'threads', 'trusted_senders']::text[]);
--   DELETE FROM schema_migrations WHERE version = 247;
-- (post_metrics needs messages, so removing it never empties a set.)

SET LOCAL lock_timeout = '3s';

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'plugins_capabilities_known'
                   AND conrelid = 'public.plugins'::regclass AND pg_get_constraintdef(oid) LIKE '%''post_metrics''%') THEN
    ALTER TABLE public.plugins DROP CONSTRAINT IF EXISTS plugins_capabilities_known;
    ALTER TABLE public.plugins ADD CONSTRAINT plugins_capabilities_known
        CHECK (capabilities <@ ARRAY['messages', 'viewer', 'draft_checks', 'chief_extension', 'tasks', 'app', 'threads', 'trusted_senders', 'post_metrics']::text[]);
  END IF;
END $$;
