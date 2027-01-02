-- muster 0219 — A PERSONAL API TOKEN APPROVED ON THE OWNER'S PHONE
-- (internal/api token_request.go; internal/apitokens CreateApproved;
-- docs/auth.md "A narrow key approved on your phone").
--
--   api_tokens.approved_for
--       the machine (its mirror host name) a key was minted for when it was
--       REQUESTED by that machine (`muster token request`) and approved by
--       its owner; NULL for every key minted in the browser at
--       /account/tokens, as every key was before.
--   api_tokens.approved_via
--       how the owner approved it: 'phone' (the paired phone's signed action)
--       or 'passkey' (a passkey ceremony on the card in muster). The access
--       keys page says which.
--   api_tokens.approved_mirror_token_id
--       the mirror token that requested it. 🔴 REVOKING THAT MIRROR TOKEN
--       REVOKES THE KEY, in the same transaction (the trigger below), on
--       every path that revokes one: the owner's Account → Hosts, the
--       server's `mirror token revoke`, a host rotation, and a disable (which
--       revokes every key anyway). The key has no other expiry.
--   api_tokens.revoked_with_machine
--       true when the trigger revoked it: the access keys page then says
--       "revoked with <machine>".
--
--   🔴 api_tokens_approved_scope: such a key is NEVER full access. The Go
--   allowlist (apitokens.PhoneApprovable) refuses any other scope at the
--   request and again at the mint; this CHECK is the database's own wall
--   behind both. api_tokens_approved_shape: the three approval columns are set
--   together or not at all.
--
--   mirror_tokens_revoke_approved_keys (AFTER UPDATE OF revoked_at ON
--   mirror_tokens): when a mirror token's revoked_at goes from NULL to set,
--   every live key it requested is revoked. ⚠ IT RUNS AS THE REVOKER (security
--   invoker, under row-level security): every path that revokes a person's
--   mirror token runs as that person or as the system scope, both of which
--   see the person's keys. A team's mirror token never requests a key.
--
-- No row-level security change: 0009's user_isolation policy on api_tokens
-- covers the new columns. Every statement is idempotent. Must apply after its
-- predecessor, 0218 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back, which never reads the columns, so
-- such keys keep working as the task-delivery keys they are — and are no
-- longer revoked with their machine): revoke them if wanted, then:
--   SET LOCAL muster.scope = 'all';
--   DROP TRIGGER IF EXISTS mirror_tokens_revoke_approved_keys ON public.mirror_tokens;
--   DROP FUNCTION IF EXISTS public.muster_revoke_approved_keys();
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_shape;
--   ALTER TABLE public.api_tokens DROP COLUMN IF EXISTS revoked_with_machine,
--     DROP COLUMN IF EXISTS approved_mirror_token_id, DROP COLUMN IF EXISTS approved_via,
--     DROP COLUMN IF EXISTS approved_for;
--   DELETE FROM schema_migrations WHERE version = 219;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.api_tokens ADD COLUMN IF NOT EXISTS approved_for TEXT
    CHECK (approved_for IS NULL OR octet_length(approved_for) BETWEEN 1 AND 200);
ALTER TABLE public.api_tokens ADD COLUMN IF NOT EXISTS approved_via TEXT
    CHECK (approved_via IS NULL OR approved_via IN ('phone', 'passkey'));
ALTER TABLE public.api_tokens ADD COLUMN IF NOT EXISTS approved_mirror_token_id BIGINT
    REFERENCES public.mirror_tokens (id) ON DELETE SET NULL;
ALTER TABLE public.api_tokens ADD COLUMN IF NOT EXISTS revoked_with_machine BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_scope;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_scope
    CHECK (approved_for IS NULL OR scope IN ('task-delivery'));
ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_approved_shape;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_approved_shape
    CHECK ((approved_for IS NULL) = (approved_via IS NULL));

CREATE INDEX IF NOT EXISTS api_tokens_approved_mirror_token_idx
    ON public.api_tokens (approved_mirror_token_id) WHERE approved_mirror_token_id IS NOT NULL;

CREATE OR REPLACE FUNCTION public.muster_revoke_approved_keys() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE public.api_tokens SET revoked_at = now(), revoked_with_machine = true
     WHERE approved_mirror_token_id = NEW.id AND revoked_at IS NULL;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS mirror_tokens_revoke_approved_keys ON public.mirror_tokens;
CREATE TRIGGER mirror_tokens_revoke_approved_keys
    AFTER UPDATE OF revoked_at ON public.mirror_tokens
    FOR EACH ROW WHEN (OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL)
    EXECUTE FUNCTION public.muster_revoke_approved_keys();
