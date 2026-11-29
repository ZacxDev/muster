-- muster 0199 — SINGLE SIGN-ON IDENTITIES (docs/auth.md#single-sign-on).
--
--   user_identities   one row per muster user linked to an account at an
--       outside OpenID Connect provider (MUSTER_OIDC_ISSUER). A sign-in with
--       that provider finds its muster user HERE, by (issuer, subject), and
--       nowhere else: muster never matches a provider account to a muster
--       user by email.
--
--     issuer / subject   the provider's issuer identifier, exactly as
--                        configured, and the account's `sub` there. UNIQUE
--                        together: one provider account is linked to at
--                        most one muster user.
--     user_id            the muster user. UNIQUE with the issuer: a user
--                        links at most one account per provider. Deleted
--                        with the user.
--     username           the provider's preferred_username when it was
--                        linked or last checked, for the Account page only.
--     refresh_sealed     the provider refresh token (offline_access) the
--                        daily role re-check uses, AES-256-GCM under a key
--                        derived from MUSTER_CONNECTOR_ENCRYPTION_KEY, bound
--                        to (user_id, issuer, subject) (internal/oidc
--                        Sealer). Never plaintext.
--     created_user       the row was made by a first sign-in that created
--                        the account (as opposed to a link from Account).
--     last_ok_at         the last time the provider confirmed the account
--                        and its required role (a sign-in or a re-check).
--     last_checked_at    the last re-check ATTEMPT, whatever it found; the
--                        re-check claims a row by moving it.
--     check_failures / last_error   consecutive failed re-checks, and the
--                        last one's reason (never a token).
--
-- 🔴 NOT OWNED: no owner_id. A row is read to LEARN who is signing in, before
-- any principal exists, and by the system's re-check loop. Row-level security
-- is enabled and forced with one policy, scope_all (the 0174 shape), so a
-- user's principal reads and writes nothing; internal/users runs every query
-- as the system through its one ledgered helper.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   DROP TABLE IF EXISTS public.user_identities;
--   DELETE FROM schema_migrations WHERE version = 199;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.user_identities (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id          BIGINT      NOT NULL REFERENCES public.users (id) ON DELETE CASCADE,
    issuer           TEXT        NOT NULL,
    subject          TEXT        NOT NULL,
    username         TEXT        NOT NULL DEFAULT '',
    refresh_sealed   BYTEA       NOT NULL,
    created_user     BOOLEAN     NOT NULL DEFAULT false,
    linked_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_ok_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_checked_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    check_failures   INTEGER     NOT NULL DEFAULT 0,
    last_error       TEXT        NOT NULL DEFAULT '',
    CONSTRAINT user_identities_issuer_subject_key UNIQUE (issuer, subject),
    CONSTRAINT user_identities_user_issuer_key UNIQUE (user_id, issuer),
    CONSTRAINT user_identities_issuer_check CHECK (char_length(issuer) BETWEEN 1 AND 512),
    CONSTRAINT user_identities_subject_check CHECK (char_length(subject) BETWEEN 1 AND 255),
    CONSTRAINT user_identities_username_check CHECK (char_length(username) <= 255),
    CONSTRAINT user_identities_error_check CHECK (char_length(last_error) <= 500),
    CONSTRAINT user_identities_sealed_check CHECK (octet_length(refresh_sealed) BETWEEN 1 AND 8192)
);

CREATE INDEX IF NOT EXISTS idx_user_identities_checked ON public.user_identities (issuer, last_checked_at);

ALTER TABLE public.user_identities ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_identities FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS scope_all ON public.user_identities;
CREATE POLICY scope_all ON public.user_identities AS PERMISSIVE FOR ALL TO PUBLIC
    USING (current_setting('muster.scope', true) = 'all')
    WITH CHECK (current_setting('muster.scope', true) = 'all');

GRANT SELECT, INSERT, UPDATE, DELETE ON public.user_identities TO muster_app;
GRANT USAGE, SELECT, UPDATE ON SEQUENCE public.user_identities_id_seq TO muster_app;
