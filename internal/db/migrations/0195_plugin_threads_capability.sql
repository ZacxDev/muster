-- muster 0195 — THE `threads` PLUGIN CAPABILITY AND ITS `trusted_senders`
-- PROPERTY (docs/plugins.md "Capabilities"; internal/plugins threads.go).
--
--   plugins.capabilities 'threads'   the plugin's messages carry conversation
--       threads muster acts on itself: a reply on a thread one of the owner's
--       sessions started is routed to that session (and may resume it), and a
--       repliable message the chief leaves undispositioned becomes an ask.
--       Needs messages (the application's rule, internal/plugins
--       validCapabilities). Pairable.
--   plugins.capabilities 'trusted_senders'   a property of threads: the
--       plugin's VERIFIED senders are identities the deployment's sender lists
--       (MUSTER_PR_MAIL_SENDERS, MUSTER_FLEET_REPORT_SENDERS) may name. Needs
--       threads. 🔴 NEVER PAIRABLE: only the owner turns it on, on /plugins.
--   plugin_pair_requests.capabilities   threads joins the pairable list.
--
-- Before this, core keyed all of that on two plugin NAMES. So that every
-- existing install behaves exactly as before, the live plugins with those
-- names are given what their name gave them (the only place core still
-- spells them, as history):
--   'agent-mail' → threads + trusted_senders
--   'clankmail'  → threads
-- A plugin is seeded only while it is live and has messages (threads needs
-- it); a revoked one is left alone. Its owner can turn either off on its card.
--
-- 🔴 A LATER CAPABILITY MIGRATION MUST LIST EVERY CAPABILITY, NOT JUST ITS OWN
-- (internal/db TestPluginCapabilityChecksMatchGo, as 0167 says). GUARDED, as
-- 0167 and 0168 are, so a re-application (db.RLSOn re-applies 0141's body,
-- itself guarded) never narrows these CHECKs.
--
-- Must apply after 0194 (the contiguity test refuses a gap); 🔴 RENUMBER IT if
-- another migration takes 0195 first. Idempotent (the seed skips a plugin
-- that already holds the capability).
--
-- ROLLBACK (roll the image back first; an older image does not know either
-- capability, and keys the same behaviour on the names again):
--   UPDATE public.plugins SET capabilities = array_remove(array_remove(capabilities, 'trusted_senders'), 'threads')
--    WHERE 'threads' = ANY (capabilities) OR 'trusted_senders' = ANY (capabilities);
--   ALTER TABLE public.plugins DROP CONSTRAINT IF EXISTS plugins_capabilities_known;
--   ALTER TABLE public.plugins ADD CONSTRAINT plugins_capabilities_known
--     CHECK (capabilities <@ ARRAY['messages', 'viewer', 'draft_checks', 'chief_extension', 'tasks', 'app']::text[]);
--   UPDATE public.plugin_pair_requests SET capabilities = array_remove(capabilities, 'threads')
--    WHERE 'threads' = ANY (capabilities);
--   ALTER TABLE public.plugin_pair_requests DROP CONSTRAINT IF EXISTS plugin_pair_requests_capabilities_check;
--   ALTER TABLE public.plugin_pair_requests ADD CONSTRAINT plugin_pair_requests_capabilities_check
--     CHECK (capabilities <@ ARRAY['messages', 'draft_checks', 'tasks']::text[]
--            AND ('messages' = ANY (capabilities) OR 'tasks' = ANY (capabilities)));
--   DELETE FROM schema_migrations WHERE version = 195;
-- (threads needs messages, so removing both never empties a set.)

SET LOCAL lock_timeout = '3s';

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'plugins_capabilities_known'
                   AND conrelid = 'public.plugins'::regclass AND pg_get_constraintdef(oid) LIKE '%''trusted_senders''%') THEN
    ALTER TABLE public.plugins DROP CONSTRAINT IF EXISTS plugins_capabilities_known;
    ALTER TABLE public.plugins ADD CONSTRAINT plugins_capabilities_known
        CHECK (capabilities <@ ARRAY['messages', 'viewer', 'draft_checks', 'chief_extension', 'tasks', 'app', 'threads', 'trusted_senders']::text[]);
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'plugin_pair_requests_capabilities_check'
                   AND conrelid = 'public.plugin_pair_requests'::regclass AND pg_get_constraintdef(oid) LIKE '%''threads''%') THEN
    ALTER TABLE public.plugin_pair_requests DROP CONSTRAINT IF EXISTS plugin_pair_requests_capabilities_check;
    ALTER TABLE public.plugin_pair_requests ADD CONSTRAINT plugin_pair_requests_capabilities_check
        CHECK (capabilities <@ ARRAY['messages', 'draft_checks', 'tasks', 'threads']::text[]
               AND ('messages' = ANY (capabilities) OR 'tasks' = ANY (capabilities)));
  END IF;
END $$;

-- The seed: what each name gave its plugin before 0195, as capabilities.
UPDATE public.plugins SET capabilities = capabilities || ARRAY['threads']::text[]
 WHERE name IN ('agent-mail', 'clankmail') AND revoked_at IS NULL
   AND 'messages' = ANY (capabilities) AND NOT ('threads' = ANY (capabilities));
UPDATE public.plugins SET capabilities = capabilities || ARRAY['trusted_senders']::text[]
 WHERE name = 'agent-mail' AND revoked_at IS NULL
   AND 'threads' = ANY (capabilities) AND NOT ('trusted_senders' = ANY (capabilities));
