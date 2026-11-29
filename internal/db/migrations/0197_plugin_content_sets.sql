-- muster 0197 — APPROVED CONTENT SETS: AN OWNER APPROVES A SET OF SCHEDULED
-- POSTS ONCE (internal/plugins content_sets.go; docs/plugins.md "Approved
-- content sets").
--
--   plugin_content_sets   one owner-approved set of scheduled posts for one
--       plugin and one of the owner's officers. status: pending (created,
--       awaiting the owner), approved, rejected, suspended (the owner's stop
--       switch: nothing more is auto-approved; final). Expiry ends
--       an approved set: it needs no status of its own. set_sha256 is the
--       binding the owner's decision named (plugins.ContentSetSHA256 over the
--       entries and the set's terms). expires_at is at most 180 days after
--       creation; veto_hours is how long after an entry's media are bound
--       the owner may still veto it; max_per_day_per_venue caps how many of
--       the set's entries are auto-approved per venue per day.
--       requested_by_user is who created it, decided_by_user who decided it:
--       both stamped by the database (0127's muster_actor_column), never by
--       a statement.
--   plugin_content_entries   one scheduled post of a set: its key (unique in
--       the set), venue, target kind (post only), the exact body and its
--       SHA-256, the day it may go out (post_on, in tz), and its media —
--       media_sha256 NULL is "media later"; media is the bound bytes' objects
--       (under uploads/plugin-content/), media_bound_at when they were bound
--       and media_bound_by who bound them (stamped). vetoed_at/veto_reason is
--       the owner's veto of the one entry. consumed_draft_id (UNIQUE) is the
--       draft that was auto-approved for it: set once, atomically, so one
--       entry is approved for at most one draft. external_ref is the post's
--       reference once its draft was sent.
--   plugin_reply_drafts.content_entry_id   the content entry an outbound
--       draft was filed for (officer_post_draft's content_entry), immutable.
--
-- 🔴 WHAT THE TRIGGERS HOLD (they are the second guard; the store refuses
-- first):
--   - a set's terms (plugin, officer, title, expiry, veto window, cap) never
--     change; its status moves only pending -> approved | rejected,
--     approved -> suspended; set_sha256 changes
--     only with the move to approved.
--   - nobody approves a set they caused unless it is their own (0130's
--     draft_approver rule, for sets): a team never approves its own set, and
--     a person never approves a team's set they requested.
--   - an entry's key, venue, kind, body, hash, day and zone never change. Its
--     media change only while it is neither vetoed nor consumed and its set
--     is pending or approved. A veto, a consumption and an external_ref are
--     each set once and never cleared.
--
-- 🔴 RLS: the managed share class of 0127 (0132's shape): a person reads and
-- writes their own rows; a team's rows are read by its operators and managers
-- and written by its managers.
--
-- Must apply after its predecessor, 0196_plugin_threads_capability (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image reads none of it.
-- The drafts filed for an entry stay, as ordinary outbound drafts). Delete
-- the content-sets tokens first (an older image's narrower CHECK refuses
-- them). api_tokens is under FORCED row-level security, so as 0068, 0095 and
-- 0109 say, run it as the system scope in one transaction, and check the
-- count before committing:
--   BEGIN;
--   SET LOCAL muster.scope = 'all';
--   SELECT count(*) FROM public.api_tokens WHERE scope = 'content-sets';  -- note N
--   DELETE FROM public.api_tokens WHERE scope = 'content-sets';            -- must report DELETE N
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage'));
--   COMMIT;   -- ROLLBACK instead if the DELETE's count is not N
-- Then:
--   ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_content_entry_fkey;
--   DROP TRIGGER IF EXISTS content_entry_fixed ON public.plugin_reply_drafts;
--   DROP FUNCTION IF EXISTS public.muster_draft_content_entry_fixed();
--   ALTER TABLE public.plugin_reply_drafts DROP COLUMN IF EXISTS content_entry_id;
--   DROP TABLE IF EXISTS public.plugin_content_entries;
--   DROP TABLE IF EXISTS public.plugin_content_sets;
--   DROP FUNCTION IF EXISTS public.muster_content_set_guard();
--   DROP FUNCTION IF EXISTS public.muster_content_entry_guard();
--   DELETE FROM schema_migrations WHERE version = 197;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.plugin_content_sets (
    id                    BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id              BIGINT      NOT NULL
                          DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                          REFERENCES public.users (id),
    plugin_id             BIGINT      NOT NULL,
    officer               TEXT        NOT NULL,
    title                 TEXT        NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
    set_sha256            TEXT        NOT NULL CHECK (set_sha256 ~ '^[0-9a-f]{64}$'),
    status                TEXT        NOT NULL DEFAULT 'pending'
                          CHECK (status IN ('pending', 'approved', 'rejected', 'suspended')),
    requested_by_user     BIGINT,
    decided_by_user       BIGINT,
    decided_at            TIMESTAMPTZ,
    decided_via           TEXT        CHECK (char_length(decided_via) <= 200),
    decision_reason       TEXT        CHECK (char_length(decision_reason) <= 500),
    suspended_at          TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at            TIMESTAMPTZ NOT NULL,
    veto_hours            INTEGER     NOT NULL DEFAULT 72 CHECK (veto_hours BETWEEN 0 AND 720),
    max_per_day_per_venue INTEGER     NOT NULL DEFAULT 1 CHECK (max_per_day_per_venue BETWEEN 1 AND 10),
    CONSTRAINT plugin_content_sets_id_owner_key UNIQUE (id, owner_id),
    CONSTRAINT plugin_content_sets_plugin_fkey FOREIGN KEY (plugin_id, owner_id)
        REFERENCES public.plugins (id, owner_id) ON DELETE CASCADE,
    -- officer is checked to be defined when the set is created (Go): not a
    -- foreign key, so an officer's definition can be replaced as ever
    CONSTRAINT plugin_content_sets_officer_shape CHECK (officer ~ '^[a-z0-9]+(-[a-z0-9]+)*:[a-z0-9]+(-[a-z0-9]+)*$'),
    -- 180 days as ABSOLUTE time (4320 hours), as Go computes it: an interval
    -- of '180 days' is calendar days in the SESSION's time zone, an hour short
    -- across a DST change, and refused every default expiry there
    CONSTRAINT plugin_content_sets_expiry CHECK (expires_at > created_at AND expires_at <= created_at + interval '4320 hours'),
    CONSTRAINT plugin_content_sets_decided CHECK ((status = 'pending') = (decided_at IS NULL)),
    CONSTRAINT plugin_content_sets_suspended CHECK ((status = 'suspended') = (suspended_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_plugin_content_sets_officer ON public.plugin_content_sets (owner_id, officer, status);

CREATE TABLE IF NOT EXISTS public.plugin_content_entries (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id          BIGINT      NOT NULL
                      DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                      REFERENCES public.users (id),
    set_id            BIGINT      NOT NULL,
    key               TEXT        NOT NULL CHECK (key ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
    venue             TEXT        NOT NULL CHECK (venue ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
    target_kind       TEXT        NOT NULL CHECK (target_kind = 'post'),
    body              TEXT        NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 16384),
    body_sha256       TEXT        NOT NULL,
    post_on           DATE        NOT NULL,
    tz                TEXT        NOT NULL CHECK (char_length(tz) BETWEEN 1 AND 64),
    media_sha256      TEXT[]      CHECK (cardinality(media_sha256) BETWEEN 1 AND 10),
    -- the set named these hashes when it was created (so the owner approved
    -- them): a binding must be exactly those bytes
    media_pinned      BOOLEAN     NOT NULL DEFAULT false,
    media             JSONB       NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(media) = 'array'),
    media_bound_at    TIMESTAMPTZ,
    media_bound_by    BIGINT,
    vetoed_at         TIMESTAMPTZ,
    veto_reason       TEXT        CHECK (char_length(veto_reason) <= 500),
    consumed_draft_id BIGINT      UNIQUE,
    consumed_at       TIMESTAMPTZ,
    external_ref      TEXT        CHECK (char_length(external_ref) BETWEEN 1 AND 200),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT plugin_content_entries_id_owner_key UNIQUE (id, owner_id),
    CONSTRAINT plugin_content_entries_one_key UNIQUE (set_id, key),
    CONSTRAINT plugin_content_entries_set_fkey FOREIGN KEY (set_id, owner_id)
        REFERENCES public.plugin_content_sets (id, owner_id) ON DELETE CASCADE,
    CONSTRAINT plugin_content_entries_body_hash CHECK (body_sha256 = encode(sha256(convert_to(body, 'UTF8')), 'hex')),
    -- bytes are bound exactly when media_bound_at is set, and then one object per hash
    CONSTRAINT plugin_content_entries_media_bound CHECK (
        (media_bound_at IS NULL) = (jsonb_array_length(media) = 0)
        AND (media_bound_at IS NULL OR (media_sha256 IS NOT NULL AND jsonb_array_length(media) = cardinality(media_sha256)))),
    CONSTRAINT plugin_content_entries_pinned CHECK (NOT media_pinned OR media_sha256 IS NOT NULL),
    CONSTRAINT plugin_content_entries_consumed CHECK ((consumed_draft_id IS NULL) = (consumed_at IS NULL)),
    CONSTRAINT plugin_content_entries_vetoed CHECK (veto_reason IS NULL OR vetoed_at IS NOT NULL),
    CONSTRAINT plugin_content_entries_ref_after_send CHECK (external_ref IS NULL OR consumed_draft_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS idx_plugin_content_entries_due ON public.plugin_content_entries (set_id, post_on)
    WHERE consumed_draft_id IS NULL AND vetoed_at IS NULL;

-- Who created a set, who decided it: the database's word (0127).
DROP TRIGGER IF EXISTS actor_requested_by_user ON public.plugin_content_sets;
CREATE TRIGGER actor_requested_by_user BEFORE INSERT OR UPDATE ON public.plugin_content_sets
    FOR EACH ROW EXECUTE FUNCTION public.muster_actor_column('requested_by_user', '');
DROP TRIGGER IF EXISTS actor_decided_by_user ON public.plugin_content_sets;
CREATE TRIGGER actor_decided_by_user BEFORE INSERT OR UPDATE ON public.plugin_content_sets
    FOR EACH ROW EXECUTE FUNCTION public.muster_actor_column('decided_by_user', 'approved,rejected');

-- A set's terms are fixed; its status moves forward only; nobody approves a
-- set they caused (0130's draft_approver, for sets).
CREATE OR REPLACE FUNCTION public.muster_content_set_guard() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
DECLARE
    actor bigint := nullif(current_setting('muster.uid', true), '')::bigint;
BEGIN
    IF NEW.plugin_id IS DISTINCT FROM OLD.plugin_id OR NEW.officer IS DISTINCT FROM OLD.officer
       OR NEW.title IS DISTINCT FROM OLD.title OR NEW.expires_at IS DISTINCT FROM OLD.expires_at
       OR NEW.veto_hours IS DISTINCT FROM OLD.veto_hours OR NEW.max_per_day_per_venue IS DISTINCT FROM OLD.max_per_day_per_venue
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'plugin_content_sets: a content set''s terms are fixed (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.status IS DISTINCT FROM OLD.status AND NOT (
           (OLD.status = 'pending' AND NEW.status IN ('approved', 'rejected'))
        OR (OLD.status = 'approved' AND NEW.status = 'suspended')) THEN
        RAISE EXCEPTION 'plugin_content_sets: set % cannot move from % to %', OLD.id, OLD.status, NEW.status
            USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.set_sha256 IS DISTINCT FROM OLD.set_sha256 AND NOT (OLD.status = 'pending' AND NEW.status = 'approved') THEN
        RAISE EXCEPTION 'plugin_content_sets: set %''s binding changes only with its approval', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    IF current_user = 'muster_app' AND current_setting('muster.scope', true) IS DISTINCT FROM 'all'
       AND NEW.status = 'approved' AND OLD.status IS DISTINCT FROM 'approved' THEN
        -- users is self_read: the actor reads its OWN row, so a team acting
        -- as itself sees that it is a team.
        IF NEW.owner_id = actor AND EXISTS (SELECT 1 FROM public.users WHERE id = actor AND kind = 'team') THEN
            RAISE EXCEPTION 'content set %: a team never approves its own content set; one of its managers does', NEW.id
                USING ERRCODE = 'insufficient_privilege', HINT = 'muster:draft-approver';
        END IF;
        IF NEW.owner_id IS DISTINCT FROM actor AND NEW.requested_by_user = actor THEN
            RAISE EXCEPTION 'content set %: you requested it, so another manager of its team approves it', NEW.id
                USING ERRCODE = 'insufficient_privilege', HINT = 'muster:draft-approver';
        END IF;
    END IF;
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS content_set_guard ON public.plugin_content_sets;
CREATE TRIGGER content_set_guard BEFORE UPDATE ON public.plugin_content_sets
    FOR EACH ROW EXECUTE FUNCTION public.muster_content_set_guard();

-- An entry's post is fixed; its media change only while it can still be
-- posted; a veto, a consumption and a post's reference are set once.
CREATE OR REPLACE FUNCTION public.muster_content_entry_guard() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
DECLARE
    set_status text;
BEGIN
    IF NEW.set_id IS DISTINCT FROM OLD.set_id OR NEW.key IS DISTINCT FROM OLD.key OR NEW.venue IS DISTINCT FROM OLD.venue
       OR NEW.target_kind IS DISTINCT FROM OLD.target_kind OR NEW.body IS DISTINCT FROM OLD.body
       OR NEW.body_sha256 IS DISTINCT FROM OLD.body_sha256 OR NEW.post_on IS DISTINCT FROM OLD.post_on
       OR NEW.tz IS DISTINCT FROM OLD.tz OR NEW.created_at IS DISTINCT FROM OLD.created_at
       OR NEW.media_pinned IS DISTINCT FROM OLD.media_pinned
       OR (OLD.media_pinned AND NEW.media_sha256 IS DISTINCT FROM OLD.media_sha256) THEN
        RAISE EXCEPTION 'plugin_content_entries: a content entry''s post is fixed (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    IF (OLD.vetoed_at IS NOT NULL AND NEW.vetoed_at IS DISTINCT FROM OLD.vetoed_at)
       OR (OLD.vetoed_at IS NOT NULL AND NEW.veto_reason IS DISTINCT FROM OLD.veto_reason)
       OR (OLD.consumed_draft_id IS NOT NULL AND NEW.consumed_draft_id IS DISTINCT FROM OLD.consumed_draft_id)
       OR (OLD.consumed_at IS NOT NULL AND NEW.consumed_at IS DISTINCT FROM OLD.consumed_at)
       OR (OLD.external_ref IS NOT NULL AND NEW.external_ref IS DISTINCT FROM OLD.external_ref) THEN
        RAISE EXCEPTION 'plugin_content_entries: entry %''s veto, consumption and post reference are set once', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.media_sha256 IS DISTINCT FROM OLD.media_sha256 OR NEW.media IS DISTINCT FROM OLD.media
       OR NEW.media_bound_at IS DISTINCT FROM OLD.media_bound_at OR NEW.media_bound_by IS DISTINCT FROM OLD.media_bound_by THEN
        SELECT status INTO set_status FROM public.plugin_content_sets WHERE id = OLD.set_id;
        IF OLD.vetoed_at IS NOT NULL OR OLD.consumed_draft_id IS NOT NULL OR set_status IS NULL
           OR set_status NOT IN ('pending', 'approved') THEN
            RAISE EXCEPTION 'plugin_content_entries: entry %''s media are fixed (vetoed, consumed, or its set is decided against)', OLD.id
                USING ERRCODE = 'check_violation';
        END IF;
        -- who bound them is the database's word
        IF current_user = 'muster_app' THEN
            NEW.media_bound_by := nullif(current_setting('muster.uid', true), '')::bigint;
        END IF;
    END IF;
    IF NEW.consumed_draft_id IS DISTINCT FROM OLD.consumed_draft_id THEN
        SELECT status INTO set_status FROM public.plugin_content_sets WHERE id = OLD.set_id;
        IF set_status IS DISTINCT FROM 'approved' OR OLD.vetoed_at IS NOT NULL OR OLD.media_bound_at IS NULL THEN
            RAISE EXCEPTION 'plugin_content_entries: entry % is consumed only while its set is approved, unvetoed and its media bound', OLD.id
                USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS content_entry_guard ON public.plugin_content_entries;
CREATE TRIGGER content_entry_guard BEFORE UPDATE ON public.plugin_content_entries
    FOR EACH ROW EXECUTE FUNCTION public.muster_content_entry_guard();

-- The 'content-sets' personal API token scope (internal/apitokens
-- ScopeContentSets): it reaches only the content-set writes and their read
-- back (internal/api tokenScopeRoutes), so a job that builds and binds a set
-- holds no full token. 0109's CHECK, widened by one value.
ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check
    CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets'));

-- The entry an outbound draft was filed for.
ALTER TABLE public.plugin_reply_drafts ADD COLUMN IF NOT EXISTS content_entry_id BIGINT;
ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_content_entry_fkey;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_content_entry_fkey
    FOREIGN KEY (content_entry_id, owner_id) REFERENCES public.plugin_content_entries (id, owner_id) ON DELETE CASCADE;
ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_content_entry_outbound;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_content_entry_outbound
    CHECK (content_entry_id IS NULL OR (message_id IS NULL AND target_kind = 'post'));
CREATE INDEX IF NOT EXISTS idx_plugin_reply_drafts_content_entry
    ON public.plugin_reply_drafts (content_entry_id) WHERE content_entry_id IS NOT NULL;

CREATE OR REPLACE FUNCTION public.muster_draft_content_entry_fixed() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
BEGIN
    IF NEW.content_entry_id IS DISTINCT FROM OLD.content_entry_id THEN
        RAISE EXCEPTION 'plugin_reply_drafts: a draft''s content entry is fixed (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS content_entry_fixed ON public.plugin_reply_drafts;
CREATE TRIGGER content_entry_fixed BEFORE UPDATE OF content_entry_id ON public.plugin_reply_drafts
    FOR EACH ROW EXECUTE FUNCTION public.muster_draft_content_entry_fixed();

-- (again for --rls-on, which re-applies this body after --rls-off set them to 1)
ALTER TABLE public.plugin_content_sets    ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.plugin_content_entries ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

-- 🔴 THE MANAGED SHARE CLASS OF 0127 (0132's exact shape).
DO $rls$
DECLARE t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['plugin_content_sets', 'plugin_content_entries'] LOOP
        EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format('DROP POLICY IF EXISTS owner_isolation ON public.%I', t);
        EXECUTE format('DROP POLICY IF EXISTS team_read ON public.%I', t);
        EXECUTE format('DROP POLICY IF EXISTS team_insert ON public.%I', t);
        EXECUTE format('DROP POLICY IF EXISTS team_update ON public.%I', t);
        EXECUTE format('DROP POLICY IF EXISTS team_delete ON public.%I', t);
        EXECUTE format($p$CREATE POLICY team_read ON public.%I AS PERMISSIVE FOR SELECT TO PUBLIC
                USING (owner_id = nullif(current_setting('muster.uid', true), '')::bigint
                    OR owner_id = ANY (coalesce((SELECT public.muster_team_ids(2)), '{}'))
                    OR current_setting('muster.scope', true) = 'all')$p$, t);
        EXECUTE format($p$CREATE POLICY team_insert ON public.%I AS PERMISSIVE FOR INSERT TO PUBLIC
                WITH CHECK (owner_id = nullif(current_setting('muster.uid', true), '')::bigint
                    OR owner_id = ANY (coalesce((SELECT public.muster_team_ids(3)), '{}'))
                    OR current_setting('muster.scope', true) = 'all')$p$, t);
        EXECUTE format($p$CREATE POLICY team_update ON public.%I AS PERMISSIVE FOR UPDATE TO PUBLIC
                USING (owner_id = nullif(current_setting('muster.uid', true), '')::bigint
                    OR owner_id = ANY (coalesce((SELECT public.muster_team_ids(3)), '{}'))
                    OR current_setting('muster.scope', true) = 'all')
                WITH CHECK (owner_id = nullif(current_setting('muster.uid', true), '')::bigint
                    OR owner_id = ANY (coalesce((SELECT public.muster_team_ids(3)), '{}'))
                    OR current_setting('muster.scope', true) = 'all')$p$, t);
        EXECUTE format($p$CREATE POLICY team_delete ON public.%I AS PERMISSIVE FOR DELETE TO PUBLIC
                USING (owner_id = nullif(current_setting('muster.uid', true), '')::bigint
                    OR owner_id = ANY (coalesce((SELECT public.muster_team_ids(3)), '{}'))
                    OR current_setting('muster.scope', true) = 'all')$p$, t);
        EXECUTE format('DROP TRIGGER IF EXISTS owner_fixed ON public.%I', t);
        EXECUTE format('CREATE TRIGGER owner_fixed BEFORE UPDATE OF owner_id ON public.%I
            FOR EACH ROW EXECUTE FUNCTION public.muster_owner_fixed()', t);
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON public.%I TO muster_app', t);
        EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE public.%I TO muster_app', t || '_id_seq');
    END LOOP;
END
$rls$;
