-- muster 0214 — APPROVED MESSAGE TEMPLATES: A CONTENT SET MAY CARRY OPENING
-- DM TEMPLATES THE OWNER APPROVES ONCE (internal/plugins content_templates.go;
-- docs/plugins.md "Approved message templates").
--
--   plugin_content_templates   one template of a content set (0199): its key
--       (unique in the set), venue, target kind (dm only), the template body
--       with its {{slot}} placeholders and the body's SHA-256, and its slots
--       (slots: a JSON object, each slot {max_len} free text or {one_of}
--       values), and its step (1-3: which DM of a scripted opening it is).
--       It is approved with its set (the set's set_sha256 binds it) and
--       stops with it (suspension, expiry); suspended_at is the owner's
--       switch for this one template, set and cleared, never bound.
--   plugin_content_template_uses   one draft a template approved with no
--       click: the template and the draft (draft_id UNIQUE: a draft is
--       approved once), when, and — written by the trigger from the template
--       and the draft, never by a statement — its set, step and person:
--       UNIQUE (set_id, contact_id, step), so a set approves each step to a
--       person at most once. The set's daily cap counts these.
--   plugin_reply_drafts.status gains 'shadow': an outbound draft of an
--       officer in shadow mode (filed while it was, or held at its claim
--       because it is) — what it would have sent; never checked, approved,
--       claimed or sent. It may carry an approval's time (one held at its
--       claim was approved) or none.
--   plugin_reply_drafts.content_template_id, .content_template_vars   the
--       template an outbound DM was filed from (officer_post_draft's
--       template) and the slot values it was rendered with; both or neither,
--       immutable.
--
-- 🔴 WHAT THE TRIGGERS HOLD (the second guard; the store refuses first):
--   - a template never changes but for its suspended_at;
--   - a use is recorded only for a draft filed from that template, while
--     its set is approved and unexpired and the template is not suspended,
--     at most once per (set, person, step); a use never changes;
--   - a draft's template and values never change.
--
-- 🔴 RLS: the managed share class of 0127 (0199's exact shape).
--
-- Must apply after its predecessor, 0213 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image reads none of it.
-- The drafts filed from a template stay, as ordinary outbound drafts).
-- Shadow drafts first (an older image knows no such status):
--   UPDATE public.plugin_reply_drafts SET status = 'expired' WHERE status = 'shadow';
--   then restore 0016's plugin_reply_drafts_status_check and
--   plugin_reply_drafts_approved_has_time exactly as 0016 states them;
--   DROP TRIGGER IF EXISTS content_template_fixed ON public.plugin_reply_drafts;
--   DROP FUNCTION IF EXISTS public.muster_draft_content_template_fixed();
--   ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_content_template_fkey;
--   ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_content_template_dm;
--   ALTER TABLE public.plugin_reply_drafts DROP COLUMN IF EXISTS content_template_vars;
--   ALTER TABLE public.plugin_reply_drafts DROP COLUMN IF EXISTS content_template_id;
--   DROP TABLE IF EXISTS public.plugin_content_template_uses;
--   DROP TABLE IF EXISTS public.plugin_content_templates;
--   DROP FUNCTION IF EXISTS public.muster_content_template_guard();
--   DROP FUNCTION IF EXISTS public.muster_content_template_use_guard();
--   DELETE FROM schema_migrations WHERE version = 214;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.plugin_content_templates (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    set_id      BIGINT      NOT NULL,
    key         TEXT        NOT NULL CHECK (key ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
    venue       TEXT        NOT NULL CHECK (venue ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
    target_kind TEXT        NOT NULL CHECK (target_kind = 'dm'),
    body        TEXT        NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 4096),
    body_sha256 TEXT        NOT NULL,
    slots       JSONB       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(slots) = 'object'),
    step        INTEGER     NOT NULL DEFAULT 1 CHECK (step BETWEEN 1 AND 3),
    suspended_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT plugin_content_templates_id_owner_key UNIQUE (id, owner_id),
    CONSTRAINT plugin_content_templates_one_key UNIQUE (set_id, key),
    CONSTRAINT plugin_content_templates_set_fkey FOREIGN KEY (set_id, owner_id)
        REFERENCES public.plugin_content_sets (id, owner_id) ON DELETE CASCADE,
    CONSTRAINT plugin_content_templates_body_hash CHECK (body_sha256 = encode(sha256(convert_to(body, 'UTF8')), 'hex'))
);

CREATE TABLE IF NOT EXISTS public.plugin_content_template_uses (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    template_id BIGINT      NOT NULL,
    draft_id    BIGINT      NOT NULL UNIQUE,
    used_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- the trigger's word (from the template and the draft), never a statement's
    set_id      BIGINT      NOT NULL,
    step        INTEGER     NOT NULL,
    contact_id  BIGINT      NOT NULL,
    CONSTRAINT plugin_content_template_uses_template_fkey FOREIGN KEY (template_id, owner_id)
        REFERENCES public.plugin_content_templates (id, owner_id) ON DELETE CASCADE,
    CONSTRAINT plugin_content_template_uses_one_step UNIQUE (set_id, contact_id, step)
);
CREATE INDEX IF NOT EXISTS idx_plugin_content_template_uses_template ON public.plugin_content_template_uses (template_id, used_at);

-- A template never changes but for the owner's suspension switch.
CREATE OR REPLACE FUNCTION public.muster_content_template_guard() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
BEGIN
    IF (NEW.id, NEW.owner_id, NEW.set_id, NEW.key, NEW.venue, NEW.target_kind, NEW.body, NEW.body_sha256, NEW.slots, NEW.step, NEW.created_at)
       IS DISTINCT FROM
       (OLD.id, OLD.owner_id, OLD.set_id, OLD.key, OLD.venue, OLD.target_kind, OLD.body, OLD.body_sha256, OLD.slots, OLD.step, OLD.created_at) THEN
        RAISE EXCEPTION 'plugin_content_templates: a content template is fixed (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS content_template_guard ON public.plugin_content_templates;
CREATE TRIGGER content_template_guard BEFORE UPDATE ON public.plugin_content_templates
    FOR EACH ROW EXECUTE FUNCTION public.muster_content_template_guard();

-- A use is recorded only for a draft filed from THAT template while its set
-- is approved and unexpired and the template is not suspended; its set, step
-- and person are written here; a use never changes.
CREATE OR REPLACE FUNCTION public.muster_content_template_use_guard() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
DECLARE
    set_status  text;
    set_expires timestamptz;
    t_set       bigint;
    t_step      integer;
    t_suspended timestamptz;
    filed_from  bigint;
    person      bigint;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        RAISE EXCEPTION 'plugin_content_template_uses: a template use is fixed (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    SELECT s.status, s.expires_at, t.set_id, t.step, t.suspended_at INTO set_status, set_expires, t_set, t_step, t_suspended
      FROM public.plugin_content_templates t JOIN public.plugin_content_sets s ON s.id = t.set_id
     WHERE t.id = NEW.template_id;
    SELECT content_template_id, contact_id INTO filed_from, person FROM public.plugin_reply_drafts WHERE id = NEW.draft_id;
    IF set_status IS DISTINCT FROM 'approved' OR set_expires <= now() THEN
        RAISE EXCEPTION 'plugin_content_template_uses: template %''s set is not approved and unexpired', NEW.template_id
            USING ERRCODE = 'check_violation';
    END IF;
    IF t_suspended IS NOT NULL THEN
        RAISE EXCEPTION 'plugin_content_template_uses: template % is suspended', NEW.template_id
            USING ERRCODE = 'check_violation';
    END IF;
    IF person IS NULL THEN
        RAISE EXCEPTION 'plugin_content_template_uses: draft % names no person', NEW.draft_id
            USING ERRCODE = 'check_violation';
    END IF;
    NEW.set_id := t_set;
    NEW.step := t_step;
    NEW.contact_id := person;
    IF filed_from IS DISTINCT FROM NEW.template_id THEN
        RAISE EXCEPTION 'plugin_content_template_uses: draft % was not filed from template %', NEW.draft_id, NEW.template_id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS content_template_use_guard ON public.plugin_content_template_uses;
CREATE TRIGGER content_template_use_guard BEFORE INSERT OR UPDATE ON public.plugin_content_template_uses
    FOR EACH ROW EXECUTE FUNCTION public.muster_content_template_use_guard();

-- The template an outbound DM was filed from, and its slot values.
ALTER TABLE public.plugin_reply_drafts ADD COLUMN IF NOT EXISTS content_template_id BIGINT;
ALTER TABLE public.plugin_reply_drafts ADD COLUMN IF NOT EXISTS content_template_vars JSONB;
ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_content_template_fkey;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_content_template_fkey
    FOREIGN KEY (content_template_id, owner_id) REFERENCES public.plugin_content_templates (id, owner_id) ON DELETE CASCADE;
ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_content_template_dm;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_content_template_dm
    CHECK ((content_template_id IS NULL) = (content_template_vars IS NULL)
       AND (content_template_id IS NULL OR (message_id IS NULL AND target_kind = 'dm'
            AND jsonb_typeof(content_template_vars) = 'object')));
CREATE INDEX IF NOT EXISTS idx_plugin_reply_drafts_content_template
    ON public.plugin_reply_drafts (content_template_id) WHERE content_template_id IS NOT NULL;

CREATE OR REPLACE FUNCTION public.muster_draft_content_template_fixed() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
BEGIN
    IF NEW.content_template_id IS DISTINCT FROM OLD.content_template_id
       OR NEW.content_template_vars IS DISTINCT FROM OLD.content_template_vars THEN
        RAISE EXCEPTION 'plugin_reply_drafts: a draft''s content template is fixed (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS content_template_fixed ON public.plugin_reply_drafts;
CREATE TRIGGER content_template_fixed BEFORE UPDATE OF content_template_id, content_template_vars ON public.plugin_reply_drafts
    FOR EACH ROW EXECUTE FUNCTION public.muster_draft_content_template_fixed();

-- The shadow status (see the header): 0016's two status CHECKs, widened by
-- one value.
ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_status_check;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_status_check CHECK (status IN
    ('pending', 'approved', 'rejected', 'superseded', 'sent', 'failed', 'unconfirmed', 'expired', 'shadow'));
ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_approved_has_time;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_approved_has_time CHECK (
    (status IN ('approved', 'sent', 'failed', 'unconfirmed') AND approved_at IS NOT NULL)
    OR (status IN ('pending', 'rejected') AND approved_at IS NULL)
    OR status IN ('expired', 'superseded', 'shadow'));
-- a shadow draft is never an outbound draft's message reply
ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_shadow_outbound;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_shadow_outbound
    CHECK (status IS DISTINCT FROM 'shadow' OR (message_id IS NULL AND officer IS NOT NULL AND claimed_at IS NULL));

-- (again for --rls-on, which re-applies this body after --rls-off set them to 1)
ALTER TABLE public.plugin_content_templates     ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.plugin_content_template_uses ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

-- 🔴 THE MANAGED SHARE CLASS OF 0127 (0199's exact shape).
DO $rls$
DECLARE t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['plugin_content_templates', 'plugin_content_template_uses'] LOOP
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
