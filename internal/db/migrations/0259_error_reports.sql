-- muster 0259 — OPT-IN ERROR REPORTS AND THEIR INTAKE (internal/errlog
-- report.go and intake.go; internal/api error_reports.go; docs/errors.md).
--
--   error_report_state   one row, or none, for the whole server: the random
--       install id this server's reports carry (32 hex digits, made once,
--       used for nothing else — not the usage ping's), sent_through (the
--       newest last_seen the last successful report carried), when a report
--       last succeeded and was last tried, and why the last try failed. Only
--       a server with MUSTER_ERROR_REPORT_URL set ever writes it.
--
--   error_reports   an INTAKE's table: the reports other installs sent to
--       POST /api/error-reports, one row per (install_id, fingerprint,
--       version, mirror_version, claude_version), its count the install's
--       latest total (a re-sent report is the same row). Each error's kind,
--       source, code location and message NORMALISED (no id, number, path,
--       address, URL, email or quoted value) and redacted again on arrival.
--       At most 50000 rows (errlog.IntakeMaxRows), 1000 per install
--       (errlog.IntakeInstallRows); a row is deleted 90 days after it was last
--       received, and 180 days after it was first (created_at), however often
--       it is re-sent.
--
-- 🔴 NO NAME, ADDRESS OR CONTENT. An install sends its random id, versions
-- and the normalised errors; never a host's or user's name, an address, an
-- email, a prompt or a message. The intake keeps no request address either.
--
-- 🔴 NOT OWNED. Both belong to the server, not to a user: no owner_id, under
-- FORCED row-level security with one policy, scope_all (0105's shape).
-- internal/errlog reads and writes them as authz.System; the admin page
-- checks the caller is an admin. rls_off.sql does not touch them and
-- db.RLSOn does not re-apply them.
--
--   api_tokens.scope 'error-report'
--       a key that reaches ONE route, POST /api/error-reports, and nothing
--       else; a full key does not reach that route. Minted in the browser by
--       an intake's admin, and set as MUSTER_ERROR_REPORT_TOKEN on the
--       installs that report to it. 0250's CHECK widened by one value
--       (db.RLSOn widens 0199's list to it, errorReportScopeMigrationVersion);
--       not phone-approvable (api_tokens_approved_scope is unchanged).
--
-- Every statement is idempotent. Must apply after its predecessor (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved (and
-- errorReportScopeMigrationVersion in internal/db/rollback.go with it).
--
-- ROLLBACK (after rolling the image back, which reads such a key as an
-- unknown scope that reaches nothing), as the system scope in one transaction:
--   SET LOCAL muster.scope = 'all';
--   DELETE FROM public.api_tokens WHERE scope = 'error-report';
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks', 'officer-relay', 'officer-items-read'));
--   DROP TABLE IF EXISTS public.error_reports;
--   DROP TABLE IF EXISTS public.error_report_state;
--   DELETE FROM schema_migrations WHERE version = 259;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.error_report_state (
    singleton       BOOLEAN     PRIMARY KEY DEFAULT true CHECK (singleton),
    install_id      TEXT        NOT NULL CHECK (install_id ~ '^[0-9a-f]{32}$'),
    sent_through    TIMESTAMPTZ,
    last_success_at TIMESTAMPTZ,
    last_attempt_at TIMESTAMPTZ,
    -- The newest written_at a pass read: a cursor stays an overlap behind
    -- it only for the pass that first saw it.
    seen_through    TIMESTAMPTZ,
    last_error      TEXT        NOT NULL DEFAULT '' CHECK (char_length(last_error) <= 2000)
);

ALTER TABLE public.error_report_state ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.error_report_state FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS scope_all ON public.error_report_state;
CREATE POLICY scope_all ON public.error_report_state AS PERMISSIVE FOR ALL TO PUBLIC
    USING (current_setting('muster.scope', true) = 'all')
    WITH CHECK (current_setting('muster.scope', true) = 'all');

GRANT SELECT, INSERT, UPDATE, DELETE ON public.error_report_state TO muster_app;

CREATE TABLE IF NOT EXISTS public.error_reports (
    id             BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    install_id     TEXT        NOT NULL CHECK (install_id ~ '^[0-9a-f]{32}$'),
    fingerprint    TEXT        NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{16}$'),
    source         TEXT        NOT NULL CHECK (source IN ('server', 'mirror', 'browser', 'job')),
    kind           TEXT        NOT NULL CHECK (kind ~ '^[a-z][a-z0-9_.-]{0,63}$'),
    location       TEXT        NOT NULL DEFAULT '' CHECK (char_length(location) <= 200),
    message        TEXT        NOT NULL DEFAULT '' CHECK (char_length(message) <= 2000),
    version        TEXT        NOT NULL DEFAULT '' CHECK (char_length(version) <= 64),
    mirror_version TEXT        NOT NULL DEFAULT '' CHECK (char_length(mirror_version) <= 64),
    claude_version TEXT        NOT NULL DEFAULT '' CHECK (char_length(claude_version) <= 64),
    count          BIGINT      NOT NULL DEFAULT 1 CHECK (count >= 1),
    first_seen     TIMESTAMPTZ NOT NULL,
    last_seen      TIMESTAMPTZ NOT NULL,
    received_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- When the row was FIRST received: a re-send never moves it, and the
    -- row is deleted 180 days after it however often it is re-sent.
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT error_reports_one_row UNIQUE (install_id, fingerprint, version, mirror_version, claude_version)
);

CREATE INDEX IF NOT EXISTS error_reports_received_at ON public.error_reports (received_at);
-- The hourly budget's count (errlog.IntakeBudget: new rows and installs).
CREATE INDEX IF NOT EXISTS error_reports_created_at ON public.error_reports (created_at);

ALTER TABLE public.error_reports ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.error_reports FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS scope_all ON public.error_reports;
CREATE POLICY scope_all ON public.error_reports AS PERMISSIVE FOR ALL TO PUBLIC
    USING (current_setting('muster.scope', true) = 'all')
    WITH CHECK (current_setting('muster.scope', true) = 'all');

GRANT SELECT, INSERT, UPDATE, DELETE ON public.error_reports TO muster_app;

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check
    CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks', 'officer-relay', 'officer-items-read', 'error-report'));
