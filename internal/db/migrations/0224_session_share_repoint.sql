-- muster 0224 — SESSION LINKS: 14 DAYS, RE-POINTING, AND WATCHING A FULL LINK
-- WITHOUT AN ACCOUNT (internal/sessionshare; internal/api session_share.go,
-- session_share_repoint.go; docs/auth.md "Sharing one session",
-- docs/mirroring.md "Sharing a session").
--
--   1. session_shares_window: a link may now last 14 days (and a minute),
--      not 7. The choices are still closed in Go (sessionshare.Lifetimes:
--      1 h, 8 h, 24 h, 7 days, 14 days); this CHECK is the database's bound
--      on them.
--
--   2. session_shares.repointed_at: when the owner pointed this ENDED link
--      at their session's current window (sessionshare.PGStore.Repoint). A
--      link ends (ended_at) only when muster sees its window go away — its
--      host lists it no more, or under another tmux server (a tmux restart, a
--      reboot) — and such a link stays on the session's Share page until it
--      expires, for its owner to re-point.
--
--      🔴 RE-POINTING NEVER CHANGES A ROW'S WINDOW. It writes a NEW row for
--      the new window (same token hash, owner, kind, created_at, expires_at,
--      and the same bound account) and retires the old one in the same
--      transaction: repointed_at set, and its token_sha256 replaced by the
--      hash of a random token nobody holds. Everything keyed by a share's id
--      (a preview hand-off's share_id, the preview gateway's share cookie and
--      its liveness check, open views, audit rows) therefore names one window
--      for good, and nothing minted for the old window can reach the new one.
--      session_shares_binding_fixed refuses any UPDATE of host, session,
--      window_id or tmux_server — the window — whoever runs it.
--
--   3. session_shares.anon_opened_at: the first time a FULL link was watched
--      without an account (its join page's "Watch without an account"):
--      read-only, as a read link's holder watches, and never binding the
--      link (redeemed_by and redeemed_at are untouched). Written once,
--      audited once (session.share.watch), as redeemed_at is for a read link's
--      first open.
--
-- No row-level security change: the new columns sit under 0211's
-- owner_isolation and 0212's guest policies like the rest of the row. The
-- trigger function is not SECURITY DEFINER.
--
-- Inert without its code: an older image never reads the new columns, never
-- re-points, and makes links of 7 days at most. Idempotent (IF NOT EXISTS,
-- DROP … IF EXISTS before each ADD). Must apply after its predecessor,
-- 0223_route_reply_no_confirm (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved: another open change also takes the
-- next number, and whichever merges second takes the one after.
--
-- ROLLBACK (after rolling the image back). A link of more than 7 days fails
-- the old CHECK, so end those first, or re-add the old bound NOT VALID:
--   UPDATE public.session_shares SET revoked_at = now()
--    WHERE expires_at > created_at + interval '7 days 1 minute' AND revoked_at IS NULL;
--   ALTER TABLE public.session_shares DROP CONSTRAINT IF EXISTS session_shares_window;
--   ALTER TABLE public.session_shares ADD CONSTRAINT session_shares_window CHECK (expires_at > created_at
--       AND expires_at <= created_at + interval '7 days 1 minute') NOT VALID;
--   DROP TRIGGER IF EXISTS session_shares_binding_fixed ON public.session_shares;
--   DROP FUNCTION IF EXISTS public.muster_session_share_binding_fixed();
--   ALTER TABLE public.session_shares DROP CONSTRAINT IF EXISTS session_shares_repointed;
--   ALTER TABLE public.session_shares DROP COLUMN IF EXISTS repointed_at, DROP COLUMN IF EXISTS anon_opened_at;
--   DELETE FROM schema_migrations WHERE version = 224;
-- A re-pointed link's retired row stays ended; its successor is an ordinary
-- link to the 0211 code.

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.session_shares DROP CONSTRAINT IF EXISTS session_shares_window;
ALTER TABLE public.session_shares ADD CONSTRAINT session_shares_window CHECK (expires_at > created_at
    AND expires_at <= created_at + interval '14 days 1 minute');

ALTER TABLE public.session_shares ADD COLUMN IF NOT EXISTS repointed_at TIMESTAMPTZ;
ALTER TABLE public.session_shares ADD COLUMN IF NOT EXISTS anon_opened_at TIMESTAMPTZ;

-- Only a link that ended (its window went away) is ever re-pointed, and a
-- re-pointed one stays ended.
ALTER TABLE public.session_shares DROP CONSTRAINT IF EXISTS session_shares_repointed;
ALTER TABLE public.session_shares ADD CONSTRAINT session_shares_repointed
    CHECK (repointed_at IS NULL OR ended_at IS NOT NULL);

-- Only a full link is watched without an account through its join page; a
-- read link's holder is anonymous already (redeemed_at is its first open).
ALTER TABLE public.session_shares DROP CONSTRAINT IF EXISTS session_shares_anon_opened;
ALTER TABLE public.session_shares ADD CONSTRAINT session_shares_anon_opened
    CHECK (anon_opened_at IS NULL OR kind = 'full');

CREATE OR REPLACE FUNCTION public.muster_session_share_binding_fixed() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.host IS DISTINCT FROM OLD.host OR NEW.session IS DISTINCT FROM OLD.session
       OR NEW.window_id IS DISTINCT FROM OLD.window_id OR NEW.tmux_server IS DISTINCT FROM OLD.tmux_server THEN
        RAISE EXCEPTION 'session_shares: a link''s window never changes (re-pointing writes a new row)'
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS session_shares_binding_fixed ON public.session_shares;
CREATE TRIGGER session_shares_binding_fixed BEFORE UPDATE ON public.session_shares
    FOR EACH ROW EXECUTE FUNCTION public.muster_session_share_binding_fixed();
