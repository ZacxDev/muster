-- muster 0258 — THE ERROR LOG (internal/errlog; docs/errors.md).
--
--   error_events   one row per error FINGERPRINT at one set of versions and
--       one origin, with how many times it was seen and when first and last:
--       a repeat is a count, never another row. A fingerprint is the error's
--       kind, its message with ids, numbers, paths and quoted values
--       stripped, and its code location (errlog.Fingerprint), so the same
--       failure on another request or window is the same row.
--
--       source        'server', 'mirror' (a host's muster-mirror), 'browser'
--                     (one of muster's own pages) or 'job'
--       kind          a stable code ('http.panic', 'http.500', ...)
--       location      where in the code: a function, a route pattern
--       message       the LATEST occurrence's text, redacted and capped
--       version       this muster's build; mirror_version and claude_version
--                     the host's muster-mirror and Claude Code, when known
--       origin        the mirror host's name for a mirror row, the poster
--                     ('user <id>') for a browser row, else ''
--
-- 🔴 NO CONTENT. An error's own text only — never a prompt, a transcript, a
-- question or an answer, a token or a request body — and that text REDACTED
-- (redact.Secrets) and capped at 2000 characters by the store, the one
-- writer, before it is written (errlog.prepare).
--
-- 🔴 BOUNDED. At most 5000 rows (errlog.MaxRows), with a share per source
-- (errlog.SourceRows: the browser's and the mirrors' can never crowd out the
-- server's) and per origin (errlog.OriginRows): past those a new row is
-- counted into its source's overflow row instead. A row is deleted 30 days after it
-- was LAST seen (errlog.PG.Prune, from the attention sweep).
--
-- 🔴 NOT OWNED. The log belongs to the install, not to a user, so there is
-- no owner_id and no owner_isolation policy. It is under FORCED row-level
-- security with one policy, scope_all — instance_branding's shape (0105):
-- muster.scope = 'all' only. internal/errlog reads and writes it as
-- authz.System; the pages that show it check first that the caller is an
-- admin. rollback/rls_off.sql does not touch it and db.RLSOn does not
-- re-apply it. Idempotent.
--
-- Must apply after its predecessor (the contiguity test refuses a gap). The
-- number was the next free one on main when written; it may need renumbering
-- at merge.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   DROP TABLE IF EXISTS public.error_events;
--   DELETE FROM schema_migrations WHERE version = 258;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.error_events (
    id             BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    fingerprint    TEXT        NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{16}$'),
    source         TEXT        NOT NULL CHECK (source IN ('server', 'mirror', 'browser', 'job')),
    kind           TEXT        NOT NULL CHECK (kind ~ '^[a-z][a-z0-9_.-]{0,63}$'),
    location       TEXT        NOT NULL DEFAULT '' CHECK (char_length(location) <= 200),
    message        TEXT        NOT NULL DEFAULT '' CHECK (char_length(message) <= 2000),
    version        TEXT        NOT NULL DEFAULT '' CHECK (char_length(version) <= 64),
    mirror_version TEXT        NOT NULL DEFAULT '' CHECK (char_length(mirror_version) <= 64),
    claude_version TEXT        NOT NULL DEFAULT '' CHECK (char_length(claude_version) <= 64),
    origin         TEXT        NOT NULL DEFAULT '' CHECK (char_length(origin) <= 200),
    count          BIGINT      NOT NULL DEFAULT 1 CHECK (count >= 1),
    first_seen     TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen      TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- When the row was last WRITTEN, by the server's clock (never an
    -- event's, which a host reports): what an opt-in report's cursor reads.
    written_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT error_events_one_row UNIQUE (fingerprint, version, mirror_version, claude_version, origin)
);

-- The page's read (newest first) and the retention sweep's (by age).
CREATE INDEX IF NOT EXISTS error_events_last_seen ON public.error_events (last_seen);

ALTER TABLE public.error_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.error_events FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS scope_all ON public.error_events;
CREATE POLICY scope_all ON public.error_events AS PERMISSIVE FOR ALL TO PUBLIC
    USING (current_setting('muster.scope', true) = 'all')
    WITH CHECK (current_setting('muster.scope', true) = 'all');

GRANT SELECT, INSERT, UPDATE, DELETE ON public.error_events TO muster_app;
