-- muster 0245 — AN OWNER'S AUTO-APPROVAL POLICY FOR CONTENT SETS
-- (internal/plugins content_policies.go; internal/api content_policies.go;
-- docs/plugins.md "Auto-approval policies").
--
--   plugin_content_policies   one owner-configured policy per (plugin,
--       posting officer, AUTHORING officer): a content set filed by an agent
--       working a task that authoring officer handed off (internal/api's
--       agent door, POST /agent/content-sets/{plugin}) is approved with no
--       owner tap when every term holds. Terms: max entries per set, max sets
--       approved by it per rolling day and per rolling week, the venues it may
--       cover, the shortest veto window a set may carry (min_veto_hours, at
--       least 2), and its expiry. status: proposed (stored through the API or
--       CLI, approves NOTHING), enabled (only the owner's browser confirmation
--       under the step-up rule, naming policy_sha256), disabled (the owner's
--       stop switch). Any change of terms puts it back to proposed.
--       trusted_host (optional, ONE host): sets filed by a session muster
--       itself launched on that host for a hand-off from the authoring
--       officer qualify too (see host_dispatches.content_token_hash), the
--       owner having accepted that any process of their user on that host
--       could file one. auto_start, auto_start_repo, max_starts_per_week: the
--       authoring officer's hand-offs to host/<trusted_host>/claude in that
--       repository start with no owner tap, at most max_starts_per_week in any
--       7 days (officer_task_handoffs.auto_started_policy_id counts them).
--
--   plugin_content_sets.author_officer, author_agent_id, author_dispatch_id,
--   author_task_id
--       the hand-off chain a set was filed through (the authoring officer;
--       EITHER the pod agent whose own token filed it OR the host dispatch
--       whose launch token did; the task that officer handed off and that
--       agent or dispatch is bound to); NULL for every set the owner's own
--       token filed. Set at INSERT only, by muster, never from a request body.
--   host_dispatches.content_token_hash
--       the sha256 of the content-author token muster minted when it launched
--       this dispatch for a hand-off whose officer an enabled policy trusts
--       on this host, delivered only into the launched session (the spawn
--       request's content_token). Valid only while the dispatch is live and
--       its task is open.
--   officer_task_handoffs.auto_started_policy_id, auto_started_at
--       the policy that started this hand-off with no owner tap, and when.
--   plugin_content_sets.policy_id
--       the policy that approved the set; NULL for every set the owner
--       decided. Set only with the move pending -> approved.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class (0208's
-- shape): only the owner's principal reads or writes a policy. No team
-- policy: a team never approves its own set (0199's content_set_guard).
-- rollback/rls_off.sql turns it off with the rest, and --rls-on re-applies
-- this file (db.RLSOn), so every statement is idempotent.
--
-- No foreign key from plugin_content_sets.policy_id: a policy is never
-- deleted by muster (only disabled), and a plugin's deletion removes its
-- policies and its sets alike (both cascade from plugins).
--
-- Must apply after its predecessor, 0244 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.contentPoliciesMigrationVersion) at merge if main
-- moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it, and
-- the sets a policy approved stay approved, as the owner's own would):
-- [rollback-sql]
--   ALTER TABLE public.officer_task_handoffs DROP COLUMN IF EXISTS auto_started_at, DROP COLUMN IF EXISTS auto_started_policy_id;
--   DROP INDEX IF EXISTS public.host_dispatches_content_token;
--   ALTER TABLE public.host_dispatches DROP COLUMN IF EXISTS content_token_hash;
--   DROP TRIGGER IF EXISTS content_set_author_guard ON public.plugin_content_sets;
--   DROP FUNCTION IF EXISTS public.muster_content_set_author_guard();
--   ALTER TABLE public.plugin_content_sets DROP CONSTRAINT IF EXISTS plugin_content_sets_author_shape;
--   ALTER TABLE public.plugin_content_sets DROP COLUMN IF EXISTS policy_id, DROP COLUMN IF EXISTS author_task_id,
--     DROP COLUMN IF EXISTS author_dispatch_id, DROP COLUMN IF EXISTS author_agent_id, DROP COLUMN IF EXISTS author_officer;
--   DROP TABLE IF EXISTS public.plugin_content_policies;
--   DELETE FROM schema_migrations WHERE version = 245;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.plugin_content_policies (
    id                  BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id            BIGINT      NOT NULL
                        DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                        REFERENCES public.users (id) ON DELETE CASCADE,
    plugin_id           BIGINT      NOT NULL REFERENCES public.plugins (id) ON DELETE CASCADE,
    posting_officer     TEXT        NOT NULL CHECK (posting_officer ~ '^[a-z0-9-]+:[a-z0-9-]+$'),
    author_officer      TEXT        NOT NULL CHECK (author_officer ~ '^[a-z0-9-]+:[a-z0-9-]+$'),
    status              TEXT        NOT NULL DEFAULT 'proposed' CHECK (status IN ('proposed', 'enabled', 'disabled')),
    max_entries_per_set INTEGER     NOT NULL CHECK (max_entries_per_set BETWEEN 1 AND 100),
    max_sets_per_day    INTEGER     NOT NULL CHECK (max_sets_per_day BETWEEN 1 AND 20),
    max_sets_per_week   INTEGER     NOT NULL CHECK (max_sets_per_week BETWEEN 1 AND 100),
    venues              TEXT[]      NOT NULL CHECK (cardinality(venues) BETWEEN 1 AND 20),
    min_veto_hours      INTEGER     NOT NULL CHECK (min_veto_hours BETWEEN 2 AND 720),
    expires_at          TIMESTAMPTZ NOT NULL,
    policy_sha256       TEXT        NOT NULL CHECK (policy_sha256 ~ '^[0-9a-f]{64}$'),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    enabled_at          TIMESTAMPTZ,
    enabled_via         TEXT        CHECK (char_length(enabled_via) <= 200),
    disabled_at         TIMESTAMPTZ,
    trusted_host        TEXT        CHECK (trusted_host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    auto_start          BOOLEAN     NOT NULL DEFAULT false,
    auto_start_repo     TEXT        CHECK (char_length(auto_start_repo) BETWEEN 3 AND 200),
    max_starts_per_week INTEGER     NOT NULL DEFAULT 0 CHECK (max_starts_per_week BETWEEN 0 AND 50),
    CHECK (NOT auto_start OR (trusted_host IS NOT NULL AND auto_start_repo IS NOT NULL AND max_starts_per_week >= 1)),
    CHECK (max_sets_per_week >= max_sets_per_day),
    CHECK (posting_officer <> author_officer),
    CHECK (status <> 'enabled' OR enabled_at IS NOT NULL),
    UNIQUE (owner_id, plugin_id, posting_officer, author_officer)
);

ALTER TABLE public.plugin_content_policies ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.plugin_content_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.plugin_content_policies FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.plugin_content_policies;
CREATE POLICY owner_isolation ON public.plugin_content_policies
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE ON public.plugin_content_policies TO muster_app;

ALTER TABLE public.plugin_content_sets ADD COLUMN IF NOT EXISTS author_officer  TEXT;
ALTER TABLE public.plugin_content_sets ADD COLUMN IF NOT EXISTS author_agent_id BIGINT;
ALTER TABLE public.plugin_content_sets ADD COLUMN IF NOT EXISTS author_dispatch_id BIGINT;
ALTER TABLE public.plugin_content_sets ADD COLUMN IF NOT EXISTS author_task_id  BIGINT;
ALTER TABLE public.plugin_content_sets ADD COLUMN IF NOT EXISTS policy_id       BIGINT;

-- The chain is whole or absent, and only an authored set is approved by a
-- policy. Every existing row has all four NULL, so it passes.
ALTER TABLE public.plugin_content_sets DROP CONSTRAINT IF EXISTS plugin_content_sets_author_shape;
ALTER TABLE public.plugin_content_sets ADD CONSTRAINT plugin_content_sets_author_shape CHECK (
    (author_officer IS NULL) = (author_task_id IS NULL)
    AND (author_officer IS NULL) = (author_agent_id IS NULL AND author_dispatch_id IS NULL)
    AND (author_agent_id IS NULL OR author_dispatch_id IS NULL)
    AND (author_officer IS NULL OR author_officer ~ '^[a-z0-9-]+:[a-z0-9-]+$')
    AND (policy_id IS NULL OR author_officer IS NOT NULL));

-- 🔴 The chain is written at INSERT and never changes; policy_id is set only
-- with the move pending -> approved (the second guard: the store sets both
-- in one transaction, and only from the agent door's chain).
CREATE OR REPLACE FUNCTION public.muster_content_set_author_guard() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
BEGIN
    IF NEW.author_officer IS DISTINCT FROM OLD.author_officer OR NEW.author_agent_id IS DISTINCT FROM OLD.author_agent_id
       OR NEW.author_task_id IS DISTINCT FROM OLD.author_task_id OR NEW.author_dispatch_id IS DISTINCT FROM OLD.author_dispatch_id THEN
        RAISE EXCEPTION 'plugin_content_sets: set %''s author is fixed', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.policy_id IS DISTINCT FROM OLD.policy_id AND NOT (
           OLD.policy_id IS NULL AND OLD.status = 'pending' AND NEW.status = 'approved') THEN
        RAISE EXCEPTION 'plugin_content_sets: set %''s policy is set only with its approval', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS content_set_author_guard ON public.plugin_content_sets;
CREATE TRIGGER content_set_author_guard BEFORE UPDATE ON public.plugin_content_sets
    FOR EACH ROW EXECUTE FUNCTION public.muster_content_set_author_guard();

CREATE INDEX IF NOT EXISTS plugin_content_sets_policy_decided
    ON public.plugin_content_sets (policy_id, decided_at) WHERE policy_id IS NOT NULL;

-- The launch token of a host dispatch (hash only; the token is the spawned
-- session's). Plain column + partial unique index: a token names one row.
ALTER TABLE public.host_dispatches ADD COLUMN IF NOT EXISTS content_token_hash TEXT
    CHECK (content_token_hash ~ '^[0-9a-f]{64}$');
CREATE UNIQUE INDEX IF NOT EXISTS host_dispatches_content_token
    ON public.host_dispatches (content_token_hash) WHERE content_token_hash IS NOT NULL;

-- A hand-off a policy started with no tap, counted per policy per 7 days.
ALTER TABLE public.officer_task_handoffs ADD COLUMN IF NOT EXISTS auto_started_policy_id BIGINT;
ALTER TABLE public.officer_task_handoffs ADD COLUMN IF NOT EXISTS auto_started_at TIMESTAMPTZ;
ALTER TABLE public.officer_task_handoffs DROP CONSTRAINT IF EXISTS officer_task_handoffs_auto_start_shape;
ALTER TABLE public.officer_task_handoffs ADD CONSTRAINT officer_task_handoffs_auto_start_shape
    CHECK ((auto_started_policy_id IS NULL) = (auto_started_at IS NULL));
CREATE INDEX IF NOT EXISTS officer_task_handoffs_auto_started
    ON public.officer_task_handoffs (auto_started_policy_id, auto_started_at) WHERE auto_started_policy_id IS NOT NULL;
