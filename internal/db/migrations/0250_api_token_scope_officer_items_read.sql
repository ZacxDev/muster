-- muster 0250 — THE 'officer-items-read' PERSONAL API TOKEN SCOPE
-- (internal/apitokens ScopeOfficerItemsRead; internal/api
-- token_officer_items.go; docs/auth.md "Token scopes").
--
--   api_tokens.scope 'officer-items-read'
--       a token that reaches ONE route: GET the items of ONE of the owner's
--       built-in officers. Read only: no contacts, no templates, no queue,
--       no answer, resolve or pause. 0232's CHECK widened by one value, and
--       api_tokens_approved_scope too: a machine requests one and the owner
--       approves it on their phone (never minted in the browser, which names
--       no officer).
--
--   api_tokens.relay_read_officer
--       0232's column, reused: the ONE officer such a key is bound to when it
--       is requested. api_tokens_relay_officers is re-created so that
--       relay_read_officer is set iff the scope is officer-relay OR
--       officer-items-read, and relay_queue_officer is set iff the scope is
--       officer-relay (an officer-items-read key never names a queue
--       officer). Every other clause of 0232's CHECK is kept as written.
--
-- No new column, no row-level security change. Every statement is
-- idempotent. Must apply after its predecessor, 0246 (the contiguity test
-- refuses a gap). 🔴 RENUMBER IT at merge if main moved (and
-- officerItemsReadScopeMigrationVersion in internal/db/rollback.go with it).
--
-- ROLLBACK (after rolling the image back, which reads such a token as an
-- unknown scope that reaches nothing), as the system scope in one transaction:
--   SET LOCAL muster.scope = 'all';
--   DELETE FROM public.api_tokens WHERE scope = 'officer-items-read';
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_relay_officers;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_relay_officers
--       CHECK ((scope = 'officer-relay') = (relay_read_officer IS NOT NULL)
--          AND (scope = 'officer-relay') = (relay_queue_officer IS NOT NULL)
--          AND (relay_read_officer IS NULL OR relay_read_officer <> relay_queue_officer)
--          AND (relay_read_officer IS NULL OR length(relay_read_officer) BETWEEN 1 AND 200)
--          AND (relay_queue_officer IS NULL OR length(relay_queue_officer) BETWEEN 1 AND 200));
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_scope CHECK (approved_for IS NULL OR scope IN ('task-delivery', 'owner-asks', 'officer-relay'));
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks', 'officer-relay'));
--   DELETE FROM schema_migrations WHERE version = 250;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check
    CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks', 'officer-relay', 'officer-items-read'));

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_scope
    CHECK (approved_for IS NULL OR scope IN ('task-delivery', 'owner-asks', 'officer-relay', 'officer-items-read'));

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_relay_officers;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_relay_officers
    CHECK ((scope IN ('officer-relay', 'officer-items-read')) = (relay_read_officer IS NOT NULL)
       AND (scope = 'officer-relay') = (relay_queue_officer IS NOT NULL)
       AND (relay_read_officer IS NULL OR relay_read_officer <> relay_queue_officer)
       AND (relay_read_officer IS NULL OR length(relay_read_officer) BETWEEN 1 AND 200)
       AND (relay_queue_officer IS NULL OR length(relay_queue_officer) BETWEEN 1 AND 200));
