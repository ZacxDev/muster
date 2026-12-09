-- muster 0226 — THE 'owner-asks' PERSONAL API TOKEN SCOPE
-- (internal/apitokens ScopeOwnerAsks; internal/api token_asks.go;
-- docs/auth.md "Token scopes", docs/attention.md "A key's asks").
--
--   api_tokens.scope 'owner-asks'
--       a token that reaches only the owner-asks routes: raise an ask to its
--       owner, read back and cancel the asks IT raised, create and update the
--       pages IT created. 0217's CHECK widened by one value, and 0219's
--       api_tokens_approved_scope too: like task-delivery, a machine may
--       request one and the owner approve it on their phone.
--
--   attention_asks.api_token_id
--       the key that raised the ask (NULL for every other ask). The routes
--       read and cancel an ask only WHERE api_token_id = the calling key, so
--       one key never reaches another's. Such an ask is muster's own asker
--       (system_asker, labelled with the key's name: nobody waits on it, its
--       answer is read back by the key) and a question, never a notice.
--
--   pages.api_token_id
--       the key that created the page: a third kind of creator beside an
--       agent and a mirrored host. pages_one_creator is widened to "exactly
--       one of the three", and the routes add versions only to a page
--       WHERE api_token_id = the calling key.
--
-- ON DELETE CASCADE on both: a token row is revoked (revoked_at), not
-- deleted, in every path muster has; if one is ever deleted its asks and
-- pages go with it rather than leaving a page with no creator.
--
-- No row-level security change: both tables keep their owner policies, and
-- the key acts as its owner. Every statement is idempotent. Must apply after
-- its predecessor, 0225 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back, which reads such a token as an
-- unknown scope that reaches nothing), as the system scope in one transaction:
--   SET LOCAL muster.scope = 'all';
--   DELETE FROM public.pages WHERE api_token_id IS NOT NULL;
--   DELETE FROM public.attention_asks WHERE api_token_id IS NOT NULL;
--   DELETE FROM public.api_tokens WHERE scope = 'owner-asks';
--   ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_one_creator;
--   ALTER TABLE public.pages ADD CONSTRAINT pages_one_creator CHECK ((agent_id IS NOT NULL) <> (mirror_host <> ''));
--   ALTER TABLE public.pages DROP COLUMN IF EXISTS api_token_id;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS api_token_id;
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_scope CHECK (approved_for IS NULL OR scope IN ('task-delivery'));
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery'));
--   DELETE FROM schema_migrations WHERE version = 226;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check
    CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks'));

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_scope
    CHECK (approved_for IS NULL OR scope IN ('task-delivery', 'owner-asks'));

ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS api_token_id BIGINT
    REFERENCES public.api_tokens (id) ON DELETE CASCADE;
ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_token_asker;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_token_asker
    CHECK (api_token_id IS NULL OR (system_asker AND kind = 'ask'));
CREATE INDEX IF NOT EXISTS attention_asks_api_token_idx
    ON public.attention_asks (api_token_id) WHERE api_token_id IS NOT NULL;

ALTER TABLE public.pages ADD COLUMN IF NOT EXISTS api_token_id BIGINT
    REFERENCES public.api_tokens (id) ON DELETE CASCADE;
ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_one_creator;
ALTER TABLE public.pages ADD CONSTRAINT pages_one_creator
    CHECK ((agent_id IS NOT NULL)::int + (mirror_host <> '')::int + (api_token_id IS NOT NULL)::int = 1);
CREATE INDEX IF NOT EXISTS pages_api_token_idx
    ON public.pages (api_token_id) WHERE api_token_id IS NOT NULL;
