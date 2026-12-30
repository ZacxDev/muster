-- muster 0272 — MANAGED SESSIONS (internal/managed, internal/api
-- managed_sessions.go; docs/managed-sessions.md).
--
-- managed_sessions: one row per session its owner asked their chief to keep
-- going — the prompt they saved for it, the least time between two prompts,
-- the most a day — and where it stands. session_key names the CONVERSATION (a
-- Claude session id, or "opencode:<id>" / "codex:<id>"), never the window;
-- mirror_host/_session/_window are only where it was last seen. At most one row
-- per conversation is current (ended_at NULL).
--
--   authorized_at  the sign-in the prompt was saved (or resumed) under: a
--                  sign-out everywhere or a password reset after it stops the
--                  prompts, as it does a queued message
--   rev            moves on every change by the owner; a prompt decided under
--                  an older rev is not typed
--   run            moves on Resume: the rounds before it no longer count
--   progress_due   a prompt was sent and what it brought is not judged yet
--   no_progress    the prompts in a row that brought none
--   wait_streak    the idle stretch wait_until is about
--   failed_checks  the tries in a row that came to nothing: a check that could
--                  not be made or read, a prompt that could not be typed
--   told_key       the question or usage limit holding it now that its owner
--                  has been told of: once per occurrence
--   ok_streak      the idle stretch the owner saw when they pressed Resume: an
--                  error it ended in no longer stops it
--
-- managed_rounds: one row per check, with what the chief picked and what became
-- of it. 🔴 managed_rounds_one_send: AT MOST ONE prompt per idle stretch (of
-- one run) that is on its way or was sent, whatever a restart or a second replica does.
--
-- send_queue.managed_round_id marks the queued message that carries a round's
-- prompt. Like chief_nudge_id it exempts the row from the per-message sign-in
-- gate; its delivery is gated on its round instead (sendQueueManagedGate).
-- 🔴 send_queue_one_per_managed_round: one message per round, ever.
--
-- session_episodes.quiet gains 'managed': the ordinary stop of a managed
-- session, which is neither pushed nor marked stalled.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, personal (a team's session is
-- never managed). rollback/rls_off.sql turns it off with the rest, and --rls-on
-- re-applies this file (db.RLSOn), so every statement is idempotent.
--
-- Must apply after its predecessor (the contiguity test refuses a gap); it may
-- need renumbering at merge.
--
-- ROLLBACK. An image from before 0272 reads none of it, but would type a managed
-- prompt still queued as the owner's own message: so first turn
-- MUSTER_MANAGED_SESSIONS off and cancel those rows, then roll the image back
-- and, optionally:
--   UPDATE public.send_queue SET state = 'cancelled', finished_at = now(), detail = 'cancelled: managed sessions were removed'
--     WHERE managed_round_id IS NOT NULL AND state = 'queued';
--   UPDATE public.session_episodes SET quiet = '' WHERE quiet = 'managed';
--   ALTER TABLE public.session_episodes DROP CONSTRAINT IF EXISTS session_episodes_quiet;
--   ALTER TABLE public.session_episodes ADD CONSTRAINT session_episodes_quiet
--     CHECK (quiet IN ('', 'left', 'nudged', 'owner_last', 'repush_floor'));
--   ALTER TABLE public.send_queue DROP CONSTRAINT IF EXISTS send_queue_one_origin;
--   ALTER TABLE public.send_queue ADD CONSTRAINT send_queue_one_origin
--     CHECK (num_nonnulls(route_id, chief_nudge_id, chief_forward_dispatch, fleet_action_id, session_wake_id) <= 1);
--   ALTER TABLE public.send_queue DROP COLUMN IF EXISTS managed_round_id;
--   DROP TABLE IF EXISTS public.managed_rounds;
--   DROP TABLE IF EXISTS public.managed_sessions;
--   DELETE FROM schema_migrations WHERE version = 272;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.managed_sessions (
    id             BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id       BIGINT      NOT NULL
                   DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                   REFERENCES public.users (id),
    session_key    TEXT        NOT NULL CHECK (length(session_key) BETWEEN 1 AND 200),
    mirror_host    TEXT        NOT NULL CHECK (length(mirror_host) BETWEEN 1 AND 200),
    mirror_session TEXT        NOT NULL CHECK (length(mirror_session) BETWEEN 1 AND 200),
    mirror_window  TEXT        NOT NULL DEFAULT '' CHECK (length(mirror_window) <= 32),
    prompt         TEXT        NOT NULL CHECK (char_length(prompt) BETWEEN 1 AND 4000),
    gap_minutes    INTEGER     NOT NULL CHECK (gap_minutes BETWEEN 30 AND 10080),
    daily_limit    INTEGER     NOT NULL CHECK (daily_limit BETWEEN 1 AND 24),
    time_zone      TEXT        NOT NULL CHECK (length(time_zone) BETWEEN 1 AND 64),
    authorized_at  TIMESTAMPTZ NOT NULL,
    rev            INTEGER     NOT NULL DEFAULT 1,
    run            INTEGER     NOT NULL DEFAULT 1,
    status         TEXT        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused')),
    pause_reason   TEXT        NOT NULL DEFAULT '' CHECK (pause_reason IN ('', 'owner', 'no_progress', 'stopped', 'failing',
                                                          'error', 'waited', 'changed', 'gone', 'signed_out', 'cancelled')),
    pause_line     TEXT        NOT NULL DEFAULT '' CHECK (char_length(pause_line) <= 300),
    progress_due   BOOLEAN     NOT NULL DEFAULT false,
    no_progress    INTEGER     NOT NULL DEFAULT 0 CHECK (no_progress >= 0),
    wait_until     TIMESTAMPTZ,
    wait_streak    TEXT        NOT NULL DEFAULT '' CHECK (length(wait_streak) <= 100),
    failed_checks  INTEGER     NOT NULL DEFAULT 0 CHECK (failed_checks >= 0),
    retry_at       TIMESTAMPTZ,
    ok_streak      TEXT        NOT NULL DEFAULT '' CHECK (length(ok_streak) <= 100),
    missed_passes  INTEGER     NOT NULL DEFAULT 0 CHECK (missed_passes >= 0),
    notice_ask_id  BIGINT,
    told_key       TEXT        NOT NULL DEFAULT '' CHECK (length(told_key) <= 200),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at       TIMESTAMPTZ,
    CONSTRAINT managed_sessions_owner_id UNIQUE (owner_id, id),
    CONSTRAINT managed_sessions_paused_says_why CHECK ((status = 'paused') = (pause_reason <> ''))
);

CREATE TABLE IF NOT EXISTS public.managed_rounds (
    id            BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id      BIGINT      NOT NULL
                  DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                  REFERENCES public.users (id),
    managed_id    BIGINT      NOT NULL,
    rev           INTEGER     NOT NULL,
    run           INTEGER     NOT NULL,
    streak_key    TEXT        NOT NULL CHECK (length(streak_key) BETWEEN 1 AND 100),
    decision      TEXT        NOT NULL CHECK (decision IN ('send', 'wait', 'stop', 'invalid')),
    -- What the round before it brought, when this check judged one.
    progress      BOOLEAN,
    line          TEXT        NOT NULL DEFAULT '' CHECK (char_length(line) <= 300),
    wait_until    TIMESTAMPTZ,
    outcome       TEXT        NOT NULL CHECK (outcome IN ('queued', 'sent', 'not_sent', 'superseded', 'cancelled',
                                                          'waited', 'stopped', 'failed')),
    detail        TEXT        NOT NULL DEFAULT '' CHECK (char_length(detail) <= 500),
    send_queue_id BIGINT,
    decided_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at       TIMESTAMPTZ,
    CONSTRAINT managed_rounds_managed_fkey FOREIGN KEY (owner_id, managed_id)
        REFERENCES public.managed_sessions (owner_id, id) ON DELETE CASCADE,
    CONSTRAINT managed_rounds_sent_has_time CHECK ((outcome = 'sent') = (sent_at IS NOT NULL)),
    CONSTRAINT managed_rounds_only_a_send_is_sent CHECK (outcome NOT IN ('queued', 'sent', 'not_sent', 'superseded', 'cancelled')
                                                         OR decision = 'send')
);

ALTER TABLE public.managed_sessions ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.managed_rounds ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

CREATE UNIQUE INDEX IF NOT EXISTS managed_sessions_one_current
    ON public.managed_sessions (owner_id, session_key) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS managed_rounds_one_send
    ON public.managed_rounds (managed_id, run, streak_key) WHERE outcome IN ('queued', 'sent');
CREATE INDEX IF NOT EXISTS managed_rounds_newest ON public.managed_rounds (managed_id, id DESC);
CREATE INDEX IF NOT EXISTS managed_rounds_queued ON public.managed_rounds (id) WHERE outcome = 'queued';

ALTER TABLE public.managed_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.managed_sessions FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.managed_sessions;
CREATE POLICY owner_isolation ON public.managed_sessions
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

ALTER TABLE public.managed_rounds ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.managed_rounds FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.managed_rounds;
CREATE POLICY owner_isolation ON public.managed_rounds
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.managed_sessions, public.managed_rounds TO muster_app;

ALTER TABLE public.send_queue ADD COLUMN IF NOT EXISTS managed_round_id BIGINT;
ALTER TABLE public.send_queue DROP CONSTRAINT IF EXISTS send_queue_one_origin;
ALTER TABLE public.send_queue ADD CONSTRAINT send_queue_one_origin
    CHECK (num_nonnulls(route_id, chief_nudge_id, chief_forward_dispatch, fleet_action_id, session_wake_id, managed_round_id) <= 1);
CREATE UNIQUE INDEX IF NOT EXISTS send_queue_one_per_managed_round
    ON public.send_queue (managed_round_id) WHERE managed_round_id IS NOT NULL;

ALTER TABLE public.session_episodes DROP CONSTRAINT IF EXISTS session_episodes_quiet;
ALTER TABLE public.session_episodes ADD CONSTRAINT session_episodes_quiet
    CHECK (quiet IN ('', 'left', 'nudged', 'owner_last', 'repush_floor', 'managed'));
