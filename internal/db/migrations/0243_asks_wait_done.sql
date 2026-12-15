-- muster 0243 — A WAITING WINDOW'S DONE ON THE ASKS PAGE (internal/waitdone,
-- internal/api asks_inline.go; docs/attention.md).
--
--   asks_wait_done   one row per mirrored window its owner marked Done on
--       the Asks page: the window's address (host, tmux session, tmux window
--       id — the address its card links by, ui.MirrorRef) and the wait it
--       was Done for: wait_since, Claude Code's own time for the window's
--       waiting status (statusUpdatedAt, Unix ms on the HOST's clock, through
--       the host). The card stays off the page while the window waits THAT
--       wait; a window that waits again reports a new status time, so its
--       card comes back. Marking Done again replaces the row.
--
--   Before this table the Done was in the server's memory: a restart showed
--   every still-waiting window again.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class (0157's
-- shape): only the owner's principal reads or writes it. rollback/rls_off.sql
-- turns it off with the rest, and --rls-on re-applies this file (db.RLSOn),
-- so every statement is idempotent.
--
-- Must apply after its predecessor, 0242 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   DROP TABLE public.asks_wait_done;
--   DELETE FROM schema_migrations WHERE version = 243;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.asks_wait_done (
    owner_id       BIGINT      NOT NULL
                   DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                   REFERENCES public.users (id) ON DELETE CASCADE,
    -- The wire's own bounds (internal/mirror ValidHost / ValidSession /
    -- ValidWindowID); the store validates the spelling first.
    mirror_host    TEXT        NOT NULL CHECK (char_length(mirror_host) BETWEEN 1 AND 63),
    mirror_session TEXT        NOT NULL CHECK (octet_length(mirror_session) BETWEEN 1 AND 128),
    mirror_window  TEXT        NOT NULL CHECK (mirror_window = '' OR mirror_window ~ '^@[0-9]{1,10}$'),
    wait_since     BIGINT      NOT NULL CHECK (wait_since >= 0),
    done_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_id, mirror_host, mirror_session, mirror_window)
);

ALTER TABLE public.asks_wait_done ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.asks_wait_done ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.asks_wait_done FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.asks_wait_done;
CREATE POLICY owner_isolation ON public.asks_wait_done
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.asks_wait_done TO muster_app;
