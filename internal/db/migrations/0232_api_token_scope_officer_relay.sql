-- muster 0232 — THE 'officer-relay' PERSONAL API TOKEN SCOPE
-- (internal/apitokens ScopeOfficerRelay; internal/api token_relay.go;
-- docs/auth.md "Token scopes", docs/officers-builtin.md "A relay key").
--
--   api_tokens.scope 'officer-relay'
--       a token that reaches only the officer-relay routes: read ONE of the
--       owner's built-in officers' items, contacts and approved templates,
--       and queue relay.* items for ONE other. 0226's CHECK widened by one
--       value, and api_tokens_approved_scope too: a machine requests one and
--       the owner approves it on their phone (it is never minted in the
--       browser, which names no officers).
--
--   api_tokens.relay_read_officer, api_tokens.relay_queue_officer
--       the two officers the key is BOUND to when it is requested (stored at
--       mint, never changed). api_tokens_relay_officers: both set iff the
--       scope is officer-relay, and never the same officer. No foreign key:
--       officer_defs is keyed (owner_id, officer) and a deleted officer must
--       not delete or rewrite the key; its routes then find no officer (404).
--
--   officer_items.api_token_id
--       the relay key that queued the item (NULL for every other item): the
--       per-key rolling cap counts these, and officer_items_relay_kind keeps
--       such an item's kind under 'relay.'. ON DELETE SET NULL: a token row
--       is revoked (revoked_at), not deleted, in every path muster has; if
--       one is ever deleted its items stay as the officer's work.
--
-- No row-level security change: api_tokens and officer_items keep their
-- owner policies, and the key acts as its owner. Every statement is
-- idempotent. Must apply after its predecessor, 0231 (the contiguity test
-- refuses a gap). 🔴 RENUMBER IT at merge if main moved (and
-- officerRelayScopeMigrationVersion in internal/db/rollback.go with it).
--
-- ROLLBACK (after rolling the image back, which reads such a token as an
-- unknown scope that reaches nothing), as the system scope in one transaction:
--   SET LOCAL muster.scope = 'all';
--   ALTER TABLE public.officer_items DROP CONSTRAINT IF EXISTS officer_items_relay_kind;
--   DROP INDEX IF EXISTS public.officer_items_relay_token_idx;
--   ALTER TABLE public.officer_items DROP COLUMN IF EXISTS api_token_id;
--   DELETE FROM public.api_tokens WHERE scope = 'officer-relay';
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_relay_officers;
--   ALTER TABLE public.api_tokens DROP COLUMN IF EXISTS relay_read_officer, DROP COLUMN IF EXISTS relay_queue_officer;
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_scope CHECK (approved_for IS NULL OR scope IN ('task-delivery', 'owner-asks'));
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks'));
--   DELETE FROM schema_migrations WHERE version = 232;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check
    CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks', 'officer-relay'));

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_scope
    CHECK (approved_for IS NULL OR scope IN ('task-delivery', 'owner-asks', 'officer-relay'));

ALTER TABLE public.api_tokens ADD COLUMN IF NOT EXISTS relay_read_officer TEXT;
ALTER TABLE public.api_tokens ADD COLUMN IF NOT EXISTS relay_queue_officer TEXT;
ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_relay_officers;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_relay_officers
    CHECK ((scope = 'officer-relay') = (relay_read_officer IS NOT NULL)
       AND (scope = 'officer-relay') = (relay_queue_officer IS NOT NULL)
       AND (relay_read_officer IS NULL OR relay_read_officer <> relay_queue_officer)
       AND (relay_read_officer IS NULL OR length(relay_read_officer) BETWEEN 1 AND 200)
       AND (relay_queue_officer IS NULL OR length(relay_queue_officer) BETWEEN 1 AND 200));

ALTER TABLE public.officer_items ADD COLUMN IF NOT EXISTS api_token_id BIGINT
    REFERENCES public.api_tokens (id) ON DELETE SET NULL;
ALTER TABLE public.officer_items DROP CONSTRAINT IF EXISTS officer_items_relay_kind;
-- NOT VALID, then VALIDATE. ⚠ This does NOT shorten the lock here: the
-- runner applies each migration in ONE transaction, and the ADD COLUMN above
-- already holds ACCESS EXCLUSIVE on officer_items until it commits. What
-- keeps the migration short is that the scan is cheap: api_token_id is NULL
-- in every existing row (the column is new and has no default), so every
-- row passes at once. officer_items holds each officer's queue (finished
-- items are kept), expected in the tens of thousands of rows on a busy
-- deployment, not millions. The two steps are kept as the shape a later,
-- non-transactional split would need.
ALTER TABLE public.officer_items ADD CONSTRAINT officer_items_relay_kind
    CHECK (api_token_id IS NULL OR kind LIKE 'relay.%') NOT VALID;
ALTER TABLE public.officer_items VALIDATE CONSTRAINT officer_items_relay_kind;
-- Plain CREATE INDEX, as the other migrations make theirs (each runs in a
-- transaction, where CONCURRENTLY is not allowed); partial, so it holds only
-- relay items.
CREATE INDEX IF NOT EXISTS officer_items_relay_token_idx
    ON public.officer_items (api_token_id, created_at) WHERE api_token_id IS NOT NULL;
