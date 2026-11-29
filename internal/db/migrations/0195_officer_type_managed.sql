-- muster 0195 — A GIT-MANAGED OFFICER TYPE, AND THE LOCK THAT KEEPS IT SO
-- (internal/officers/builtin managed.go; docs/officers-builtin.md "A type
-- managed in git").
--
--   officer_types.managed_source  where the type is managed (free text, e.g. a
--       repository path), NULL for a type that is not managed. A managed type's
--       charter, name and policy are written by its reconciler and nobody else.
--   officer_types.managed_at      when it was marked managed (NULL with
--       managed_source).
--   officer_types.managed_by      the user whose credential marked it (NULL
--       with managed_source).
--
--   officer_types_managed_lock (BEFORE INSERT OR UPDATE OR DELETE)
--       🔴 THE LOCK IS THE DATABASE'S, NOT EACH WRITER'S. Every statement that
--       writes officer_types — PutType, SetCharter, the declared-officer
--       writes, a team's type form, a writer added later — is refused while
--       the row is managed and the statement would change its charter,
--       charter_version, name, policy, key or owner, or delete it (SQLSTATE MU423, DETAIL the
--       managed_source, HINT the key). Marking, re-pointing or unmarking a
--       type (the three managed_* columns) is refused the same way
--       (SQLSTATE MU403). A statement passes only inside a transaction that
--       has set muster.officer_type_unlock to 'on' (set_config(…, true): that
--       transaction only), which internal/officers/builtin does in ONE
--       function, called only for the reconciler's token. A write that
--       changes none of those columns (the charter summary's columns,
--       updated_at) is not refused, and neither is a put of identical content.
--
--   api_tokens_scope_check widened to allow 'officer-reconcile': a personal
--       token that reaches the officer type routes and nothing else
--       (internal/api tokenScopeRoutes), and the one credential that writes a
--       managed type, marks one or unmarks it. Minted at /account/tokens.
--
-- Inert without its code: every column is NULL by default (no type is
-- managed), and the lock refuses nothing on a row that is not managed except
-- marking it. db.RLSOn re-applies 0118, whose CREATE TABLE IF NOT EXISTS
-- leaves these columns and the trigger alone. Idempotent (IF NOT EXISTS;
-- CREATE OR REPLACE; DROP … IF EXISTS).
--
-- Must apply after its predecessor, 0194_officer_charter_summary (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back: an older image never reads the
-- columns, but the lock still refuses its writes to a managed type, so unmark
-- every type first). 🔴 The narrower scope check is refused while ANY
-- 'officer-reconcile' row exists — a REVOKED one too, since a CHECK reads
-- every row — so the recipe DELETES every such row (live and revoked) before
-- re-adding it: their audit_log rows remain, the tokens themselves are gone.
-- api_tokens is under FORCED row-level security, so run it as the login role
-- or with muster.scope = 'all':
--   DROP TRIGGER IF EXISTS officer_types_managed_lock ON public.officer_types;
--   DROP FUNCTION IF EXISTS public.officer_types_managed_lock();
--   ALTER TABLE public.officer_types DROP CONSTRAINT IF EXISTS officer_types_managed_whole;
--   ALTER TABLE public.officer_types DROP COLUMN IF EXISTS managed_source, DROP COLUMN IF EXISTS managed_at, DROP COLUMN IF EXISTS managed_by;
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
--   DELETE FROM public.api_tokens WHERE scope = 'officer-reconcile';
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage'));
--   DELETE FROM schema_migrations WHERE version = 195;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_types
    ADD COLUMN IF NOT EXISTS managed_source TEXT
        CONSTRAINT officer_types_managed_source_len CHECK (char_length(btrim(managed_source)) BETWEEN 1 AND 500),
    ADD COLUMN IF NOT EXISTS managed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS managed_by BIGINT REFERENCES public.users (id);

-- The three are set together and cleared together.
ALTER TABLE public.officer_types DROP CONSTRAINT IF EXISTS officer_types_managed_whole;
ALTER TABLE public.officer_types ADD CONSTRAINT officer_types_managed_whole
    CHECK ((managed_source IS NULL) = (managed_at IS NULL) AND (managed_source IS NULL) = (managed_by IS NULL));

CREATE OR REPLACE FUNCTION public.officer_types_managed_lock() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('muster.officer_type_unlock', true) = 'on' THEN
        IF TG_OP = 'DELETE' THEN
            RETURN OLD;
        END IF;
        RETURN NEW;
    END IF;
    IF TG_OP = 'DELETE' THEN
        IF OLD.managed_source IS NOT NULL THEN
            RAISE EXCEPTION 'officer type % is managed in git at %; change it there', OLD.key, OLD.managed_source
                USING ERRCODE = 'MU423', DETAIL = OLD.managed_source, HINT = OLD.key;
        END IF;
        RETURN OLD;
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NEW.managed_source IS NOT NULL OR NEW.managed_at IS NOT NULL OR NEW.managed_by IS NOT NULL THEN
            RAISE EXCEPTION 'officer type %: only its reconciler marks a type managed', NEW.key
                USING ERRCODE = 'MU403', HINT = NEW.key;
        END IF;
        RETURN NEW;
    END IF;
    IF (NEW.managed_source, NEW.managed_at, NEW.managed_by) IS DISTINCT FROM (OLD.managed_source, OLD.managed_at, OLD.managed_by) THEN
        RAISE EXCEPTION 'officer type %: only its reconciler marks or unmarks a type managed', OLD.key
            USING ERRCODE = 'MU403', HINT = OLD.key;
    END IF;
    IF OLD.managed_source IS NOT NULL
       AND (NEW.charter, NEW.charter_version, NEW.name, NEW.policy, NEW.key, NEW.owner_id)
           IS DISTINCT FROM (OLD.charter, OLD.charter_version, OLD.name, OLD.policy, OLD.key, OLD.owner_id) THEN
        RAISE EXCEPTION 'officer type % is managed in git at %; change it there', OLD.key, OLD.managed_source
            USING ERRCODE = 'MU423', DETAIL = OLD.managed_source, HINT = OLD.key;
    END IF;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS officer_types_managed_lock ON public.officer_types;
CREATE TRIGGER officer_types_managed_lock
    BEFORE INSERT OR UPDATE OR DELETE ON public.officer_types
    FOR EACH ROW EXECUTE FUNCTION public.officer_types_managed_lock();

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'officer-reconcile'));
