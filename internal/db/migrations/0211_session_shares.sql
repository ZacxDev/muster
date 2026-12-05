-- muster 0211 — A MIRRORED SESSION'S SHARE LINKS
-- (internal/sessionshare; internal/api session_share.go;
-- docs/auth.md "Sharing one session", docs/mirroring.md "Sharing a session").
--
--   session_shares   one row per link its owner made to ONE mirrored session:
--       the window it names (host, tmux session, tmux window id; window ''
--       for a per-session host's entry) and the tmux SERVER it is in
--       (tmux_server, "<pid>:<start time>" as the host reports it): tmux
--       numbers window ids from @0 again in a new server, so the window id
--       names one window only together with it. The link follows the WINDOW,
--       not the conversation in it: a /clear or a restart of Claude Code
--       there keeps it. A link whose window has closed — its host is online
--       and lists it no more, or lists it under another tmux server — is over
--       (ended_at), whatever its expiry.
--
--       kind 'read' is a bearer link: anyone holding it watches, with no
--       account, until it expires or is revoked. kind 'full' (the guest
--       accounts' change) binds to the FIRST account that redeems it
--       (redeemed_by), so every keystroke is one person's.
--
--       🔴 ONLY THE TOKEN'S SHA-256 IS STORED (token_sha256, the lookup, as
--       page_links'): the token is shown once, to the owner who made it, and
--       is in no column, so reading this table yields no live link.
--
--       expires_at is chosen when the link is made (1 h, 8 h, 24 h or 7
--       days; the CHECK allows no more than 7 days and a minute), revoked_at
--       when its owner revokes it, ended_at when muster saw its window close.
--       A link is live while all three say so; the lookup reads them all.
--       redeemed_at is the first open (a read link) or the binding (a full
--       one); redeemed_by is the account a full link bound to, NULL for a
--       read link (its holder is anonymous).
--
--   owner_id is the session's OWNER (the host's token owner). created_by is
--   the person who made it: today always the owner (a team's session is not
--   shared this way; the route refuses it).
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class: only
-- the owner's principal reads or writes it. The link's own lookup runs under
-- the system principal on the token's hash alone (sessionshare.PGStore.ByToken,
-- a System ledger entry), as a page link's does. rollback/rls_off.sql turns it
-- off with the rest, and --rls-on re-applies this file (db.RLSOn), so every
-- statement is idempotent.
--
-- Must apply after its predecessor, 0210 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.sessionSharesMigrationVersion) at merge if main
-- moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it, and
-- every link stops working at once):
--   DROP TABLE public.session_shares;
--   DELETE FROM schema_migrations WHERE version = 211;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.session_shares (
    id           BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id     BIGINT      NOT NULL
                 DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                 REFERENCES public.users (id) ON DELETE CASCADE,
    host         TEXT        NOT NULL CHECK (host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    session      TEXT        NOT NULL CHECK (octet_length(session) BETWEEN 1 AND 128),
    -- tmux's window id ('@<n>'), '' for a per-session host's entry.
    window_id    TEXT        NOT NULL DEFAULT '' CHECK (window_id = '' OR window_id ~ '^@[0-9]{1,10}$'),
    -- The host's tmux server when the link was made (mirror.CleanTmuxServer).
    tmux_server  TEXT        NOT NULL CHECK (tmux_server ~ '^[0-9]{1,10}:[0-9]{1,20}$'),
    kind         TEXT        NOT NULL CHECK (kind IN ('read', 'full')),
    token_sha256 TEXT        NOT NULL CHECK (token_sha256 ~ '^[0-9a-f]{64}$'),
    created_by   BIGINT      NOT NULL
                 DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                 REFERENCES public.users (id) ON DELETE CASCADE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL,
    revoked_at   TIMESTAMPTZ,
    ended_at     TIMESTAMPTZ,
    redeemed_at  TIMESTAMPTZ,
    redeemed_by  BIGINT      REFERENCES public.users (id) ON DELETE SET NULL,
    CONSTRAINT session_shares_window CHECK (expires_at > created_at
        AND expires_at <= created_at + interval '7 days 1 minute'),
    -- Only a full link binds an account, and only once it is redeemed.
    CONSTRAINT session_shares_redeemed CHECK (redeemed_by IS NULL OR (kind = 'full' AND redeemed_at IS NOT NULL))
);

CREATE UNIQUE INDEX IF NOT EXISTS session_shares_token_sha256_key ON public.session_shares (token_sha256);
CREATE INDEX IF NOT EXISTS session_shares_window_idx
    ON public.session_shares (owner_id, host, session, window_id, created_at DESC);
CREATE INDEX IF NOT EXISTS session_shares_redeemed_by_idx
    ON public.session_shares (redeemed_by) WHERE redeemed_by IS NOT NULL;

ALTER TABLE public.session_shares ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.session_shares ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.session_shares FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.session_shares;
CREATE POLICY owner_isolation ON public.session_shares
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.session_shares TO muster_app;
