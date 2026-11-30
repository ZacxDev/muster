-- muster 0196 — THE `threads` PLUGIN CAPABILITY AND ITS `trusted_senders`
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
-- THE REVIEW-ANSWERING TEXT CORE USED TO PASTE (operator decision): before
-- this, core told a session routed a no-reply pull-request review how to
-- answer it through the reviewer's own channel. That text now comes from the
-- delivering plugin's APPROVED chief_extension section (internal/api
-- noMailReviewNote). So nothing goes quiet on deploy, the live
-- person-or-team-owned 'agent-mail' plugin with messages gets:
--   chief_extension, when it lacks it;
--   that text as its section, APPROVED, marked
--   plugin_chief_instructions.approved_by = 'upgrade' — only when it has NO
--   section yet: a section its owner (or the plugin) already stored, approved
--   or pending, is never touched.
--   plugin_chief_instructions.approved_by   NULL (the owner approved it on
--       /plugins, as before) or 'upgrade' (this migration did). Set only beside
--       an approval (plugin_chief_instructions_approved_by), and cleared in the
--       same write that clears the approval (the plugin storing other text,
--       internal/plugins PutChiefInstructions). The /plugins card says
--       "approved by the upgrade, not by you"; turning Chief instructions off
--       there deletes it, as for any section.
-- The text is pasted into a routed session only (beside the review's fenced
-- body), and rendered into the owner's Kubernetes chief at its next start, as
-- every approved section is.
--
-- 🔴 A LATER CAPABILITY MIGRATION MUST LIST EVERY CAPABILITY, NOT JUST ITS OWN
-- (internal/db TestPluginCapabilityChecksMatchGo, as 0167 says). GUARDED, as
-- 0167 and 0168 are, so a re-application (db.RLSOn re-applies 0141's body,
-- itself guarded) never narrows these CHECKs.
--
-- Must apply after 0194 (the contiguity test refuses a gap); 🔴 RENUMBER IT if
-- another migration takes 0196 first. Idempotent (the seed skips a plugin
-- that already holds the capability).
--
-- ROLLBACK (roll the image back first; an older image does not know either
-- capability, and keys the same behaviour on the names again; chief_extension,
-- if this added it, stays on: with its section gone it renders nothing):
--   DELETE FROM public.plugin_chief_instructions WHERE approved_by = 'upgrade';
--   ALTER TABLE public.plugin_chief_instructions DROP CONSTRAINT IF EXISTS plugin_chief_instructions_approved_by;
--   ALTER TABLE public.plugin_chief_instructions DROP COLUMN IF EXISTS approved_by;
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
--   DELETE FROM schema_migrations WHERE version = 196;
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

-- The seed: what each name gave its plugin before 0196, as capabilities.
UPDATE public.plugins SET capabilities = capabilities || ARRAY['threads']::text[]
 WHERE name IN ('agent-mail', 'clankmail') AND revoked_at IS NULL
   AND 'messages' = ANY (capabilities) AND NOT ('threads' = ANY (capabilities));
UPDATE public.plugins SET capabilities = capabilities || ARRAY['trusted_senders']::text[]
 WHERE name = 'agent-mail' AND revoked_at IS NULL
   AND 'threads' = ANY (capabilities) AND NOT ('trusted_senders' = ANY (capabilities));

-- Who approved a section: NULL (its owner, on /plugins) or 'upgrade'.
ALTER TABLE public.plugin_chief_instructions ADD COLUMN IF NOT EXISTS approved_by TEXT;
ALTER TABLE public.plugin_chief_instructions DROP CONSTRAINT IF EXISTS plugin_chief_instructions_approved_by;
ALTER TABLE public.plugin_chief_instructions ADD CONSTRAINT plugin_chief_instructions_approved_by
    CHECK (approved_by IS NULL OR (approved_by = 'upgrade' AND approved_sha IS NOT NULL));

-- The review-answering text, as agent-mail's approved section (see above).
UPDATE public.plugins SET capabilities = capabilities || ARRAY['chief_extension']::text[]
 WHERE name = 'agent-mail' AND revoked_at IS NULL AND scope = 'person' AND owner_id IS NOT NULL
   AND 'messages' = ANY (capabilities) AND NOT ('chief_extension' = ANY (capabilities))
   AND NOT EXISTS (SELECT 1 FROM public.plugin_chief_instructions c WHERE c.plugin_id = plugins.id);
WITH seed(text) AS (SELECT $seed$When muster routes you a review of your own pull request from this plugin and says its reviewer takes no mail (HQ's PR-review gate):
- Act on it: judge each finding against the code yourself and fix what is real. Never answer the review through muster.
- To answer a finding you do not fix (why it stays), use HQ's PR-review respond channel: the pr_review_why_respond tool of HQ's MCP server with finding (its f_ id, from the review's machine block), pr (owner/repo#n), reason_kind (false_positive, intended, out_of_scope, fixed_elsewhere or accepted_risk) and reason. Only if that tool is not in your tool list, run: hq pr-review why respond <finding id> --pr <owner/repo#n> --kind <reason_kind> --reason "<why it stays>". Both are POST /api/v1/pr-reviews/why/respond with your own HQ token, which needs the ack scope. A round whose machine block lists no findings ("findings": []) has nothing to answer finding by finding.
- If HQ has no intent recorded for the pull request (its mail then opens by asking for one), record what was asked and why (at least 80 characters) with the pr_review_why_set tool of HQ's MCP server, with pr and intent; only if that tool is not in your tool list, write it to a file and run: hq pr-review why set <owner/repo#n> --intent-file <path>. The intent is internal to HQ: never put it in the PR body or anywhere on GitHub.$seed$)
INSERT INTO public.plugin_chief_instructions (owner_id, plugin_id, text, sha, approved_sha, approved_at, approved_by)
SELECT p.owner_id, p.id, seed.text, encode(sha256(convert_to(seed.text, 'UTF8')), 'hex'),
       encode(sha256(convert_to(seed.text, 'UTF8')), 'hex'), now(), 'upgrade'
  FROM public.plugins p, seed
 WHERE p.name = 'agent-mail' AND p.revoked_at IS NULL AND p.scope = 'person' AND p.owner_id IS NOT NULL
   AND 'messages' = ANY (p.capabilities) AND 'chief_extension' = ANY (p.capabilities)
ON CONFLICT (plugin_id) DO NOTHING;
