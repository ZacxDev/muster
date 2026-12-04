-- muster 0212 — GUEST ACCOUNTS AND FULL-ACCESS SESSION LINKS
-- (internal/api session_guest.go; docs/auth.md "Guest accounts").
--
--   users.kind 'guest'   a person who joined muster through ONE full-access
--       session link (session_shares.kind = 'full'), with a sign-in of their
--       own (GoTrue), and nothing else: no tasks, agents, tokens, hosts,
--       plugins, pages, devices or links of their own. A guest is never a
--       team member (0126's team_members trigger admits persons only) and
--       never an admin (users_guest_member).
--
--   What a person holding a LIVE full-access grant reaches, in Postgres —
--   the grant is a session_shares row of kind 'full', redeemed_by them, not
--   revoked, not ended, not expired:
--     session_shares   their own grants (guest_read: redeemed_by = muster.uid);
--     send_queue       rows THEY queued (queued_by, which 0127's trigger forces
--                      to muster.uid) into the granted window (guest_grant);
--     attention_asks   the asks the granted session raised (its host and
--                      conversation: mirror_host + mirror_session), read
--                      (guest_read) and answered (guest_answer; never filed);
--                      answered_by_user is stamped by 0127's trigger.
--   Both arms are decided by muster_grant_window / muster_grant_asks, which
--   read session_shares as the definer, keyed on muster.uid alone.
--
-- 🔴 A GUEST WRITES NONE OF THE ESTATE TABLES (guest_none, RESTRICTIVE, FOR
-- INSERT): api_tokens, devices, mirror_tokens, agents, notes, plugins, pages
-- and session_shares refuse an INSERT whose muster.uid is a guest, whatever
-- door or route it came through. The routes refuse first (internal/api
-- guestRoutes); this is the second, structural, half.
--
-- Every statement is idempotent; db.RLSOn re-applies this file.
-- Must apply after its predecessor, 0211 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.guestAccountsMigrationVersion) at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image reads a guest's
-- users row as a person's, so first disable every guest):
--   UPDATE public.users SET disabled_at = now() WHERE kind = 'guest' AND disabled_at IS NULL;
--   DO $$ DECLARE t text; BEGIN
--     FOREACH t IN ARRAY ARRAY['api_tokens','devices','mirror_tokens','agents','notes','plugins','pages','session_shares'] LOOP
--       EXECUTE format('DROP POLICY IF EXISTS guest_none ON public.%I', t);
--     END LOOP; END $$;
--   DROP POLICY IF EXISTS guest_read ON public.session_shares;
--   DROP POLICY IF EXISTS guest_grant ON public.send_queue;
--   DROP POLICY IF EXISTS guest_read ON public.attention_asks;
--   DROP POLICY IF EXISTS guest_answer ON public.attention_asks;
--   DROP FUNCTION IF EXISTS public.muster_grant_window(bigint, text, text, text);
--   DROP FUNCTION IF EXISTS public.muster_grant_asks(bigint, text, text);
--   DROP FUNCTION IF EXISTS public.muster_is_guest();
--   ALTER TABLE public.users DROP CONSTRAINT IF EXISTS users_guest_member;
--   (and, once no guest row is left, 0126's users_kind_check and users_team_no_login)
--   DELETE FROM schema_migrations WHERE version = 211;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.users DROP CONSTRAINT IF EXISTS users_kind_check;
ALTER TABLE public.users ADD CONSTRAINT users_kind_check CHECK (kind IN ('person', 'team', 'guest'));

ALTER TABLE public.users DROP CONSTRAINT IF EXISTS users_team_no_login;
ALTER TABLE public.users ADD CONSTRAINT users_team_no_login CHECK (
    kind IN ('person', 'guest')
    OR (gotrue_sub IS NULL AND email IS NULL AND role = 'member' AND disabled_at IS NULL
        AND char_length(btrim(display_name)) BETWEEN 1 AND 64)
);

-- A guest is a member, never an admin.
ALTER TABLE public.users DROP CONSTRAINT IF EXISTS users_guest_member;
ALTER TABLE public.users ADD CONSTRAINT users_guest_member CHECK (kind <> 'guest' OR role = 'member');

-- muster_is_guest: whether the acting principal (muster.uid) is a guest.
CREATE OR REPLACE FUNCTION public.muster_is_guest() RETURNS boolean
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog
AS $$
    SELECT EXISTS (SELECT 1 FROM public.users
                   WHERE id = nullif(current_setting('muster.uid', true), '')::bigint AND kind = 'guest')
$$;

-- muster_grant_window: whether muster.uid holds a LIVE full-access grant on
-- owner's window (host, session, window id; '' for a per-session host).
CREATE OR REPLACE FUNCTION public.muster_grant_window(p_owner bigint, p_host text, p_session text, p_window text) RETURNS boolean
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog
AS $$
    SELECT EXISTS (SELECT 1 FROM public.session_shares g
                   WHERE g.redeemed_by = nullif(current_setting('muster.uid', true), '')::bigint
                     AND g.kind = 'full' AND g.owner_id = p_owner
                     AND g.host = p_host AND g.session = p_session AND g.window_id = p_window
                     AND g.revoked_at IS NULL AND g.ended_at IS NULL AND g.expires_at > now())
$$;

-- muster_grant_asks: whether muster.uid holds a LIVE full-access grant on the
-- session owner's host that shows conversation p_key (the asks it raised).
CREATE OR REPLACE FUNCTION public.muster_grant_asks(p_owner bigint, p_host text, p_key text) RETURNS boolean
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog
AS $$
    SELECT p_key IS NOT NULL AND p_key <> '' AND EXISTS (SELECT 1 FROM public.session_shares g
                   WHERE g.redeemed_by = nullif(current_setting('muster.uid', true), '')::bigint
                     AND g.kind = 'full' AND g.owner_id = p_owner
                     AND g.host = p_host AND g.session_key = p_key
                     AND g.revoked_at IS NULL AND g.ended_at IS NULL AND g.expires_at > now())
$$;

-- EXECUTE stays PUBLIC's (the default): the policies that call these run as
-- whatever role reads the table (muster_app, the table's owner under FORCE),
-- and each answers only about muster.uid's own account and grants.

DROP POLICY IF EXISTS guest_read ON public.session_shares;
CREATE POLICY guest_read ON public.session_shares
    AS PERMISSIVE FOR SELECT TO PUBLIC
    USING (redeemed_by = nullif(current_setting('muster.uid', true), '')::bigint);

DROP POLICY IF EXISTS guest_grant ON public.send_queue;
CREATE POLICY guest_grant ON public.send_queue
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (queued_by = nullif(current_setting('muster.uid', true), '')::bigint
           AND public.muster_grant_window(owner_id, mirror_host, mirror_session, mirror_window))
    WITH CHECK (queued_by = nullif(current_setting('muster.uid', true), '')::bigint
           AND public.muster_grant_window(owner_id, mirror_host, mirror_session, mirror_window));

-- Read and answer only: a guest never files an ask (no INSERT arm).
DROP POLICY IF EXISTS guest_grant ON public.attention_asks;
DROP POLICY IF EXISTS guest_read ON public.attention_asks;
CREATE POLICY guest_read ON public.attention_asks
    AS PERMISSIVE FOR SELECT TO PUBLIC
    USING (kind = 'ask' AND public.muster_grant_asks(owner_id, mirror_host, mirror_session));
DROP POLICY IF EXISTS guest_answer ON public.attention_asks;
CREATE POLICY guest_answer ON public.attention_asks
    AS PERMISSIVE FOR UPDATE TO PUBLIC
    USING (kind = 'ask' AND public.muster_grant_asks(owner_id, mirror_host, mirror_session))
    WITH CHECK (kind = 'ask' AND public.muster_grant_asks(owner_id, mirror_host, mirror_session));

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['api_tokens', 'devices', 'mirror_tokens', 'agents', 'notes', 'plugins', 'pages', 'session_shares'] LOOP
        EXECUTE format('DROP POLICY IF EXISTS guest_none ON public.%I', t);
        EXECUTE format($p$CREATE POLICY guest_none ON public.%I
            AS RESTRICTIVE FOR INSERT TO PUBLIC
            WITH CHECK (NOT public.muster_is_guest())$p$, t);
    END LOOP;
END $$;
