-- muster 0218 — A PERSONAL API TOKEN APPROVED ON THE OWNER'S PHONE
-- (internal/api token_request.go; internal/apitokens CreateApproved;
-- docs/auth.md "A narrow key approved on your phone").
--
--   api_tokens.approved_for
--       the machine (its mirror host name) a key was minted for when it was
--       REQUESTED by that machine (`muster token request`) and approved on the
--       owner's paired phone, or with a passkey on its card; NULL for every
--       key minted in the browser at /account/tokens, as every key was before.
--       The access keys page shows it ("approved on your phone for <host>").
--
--       🔴 api_tokens_approved_scope: such a key is NEVER full access. The
--       Go allowlist (apitokens.PhoneApprovable) refuses any other scope at
--       the request and again at the mint; this CHECK is the database's own
--       wall behind both, so a key with approved_for set and a scope outside
--       the list cannot be stored at all.
--
-- No row-level security change: 0009's user_isolation policy on api_tokens
-- covers the new column. Every statement is idempotent. Must apply after its
-- predecessor, 0217 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back, which never reads the column, so
-- such keys keep working as the task-delivery keys they are): revoke them if
-- wanted, then drop the column:
--   SET LOCAL muster.scope = 'all';
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
--   ALTER TABLE public.api_tokens DROP COLUMN IF EXISTS approved_for;
--   DELETE FROM schema_migrations WHERE version = 218;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.api_tokens ADD COLUMN IF NOT EXISTS approved_for TEXT
    CHECK (approved_for IS NULL OR octet_length(approved_for) BETWEEN 1 AND 200);
ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_scope
    CHECK (approved_for IS NULL OR scope IN ('task-delivery'));
