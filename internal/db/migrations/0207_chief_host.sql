-- muster 0207 — THE CHIEF ON A HOST: WHICH MACHINE, AND ITS SPAWN RECORD
-- (internal/chiefpref host.go; internal/api chief_host.go;
-- docs/design/three-components.md, "The chief on a host", PR 5a).
--
--   chief_preferences.host
--       the mirror host (the name its mirror token was minted for) the owner
--       chose for their chief to run on, '' for none. Set only with
--       MUSTER_CHIEF_RUNTIME=host; an install without it never writes it.
--   chief_preferences.spawn_id, spawn_window, spawn_session, spawn_refusal,
--   spawned_at
--       THE SPAWN RECORD: the latest agent-spawn muster sent that host for the
--       chief (its id travels as the spawn's `dispatch`), and what the host's
--       reply named — the tmux window id and the Claude session id it chose —
--       or its refusal. A mirrored call is the chief's ONLY when it comes from
--       this host, from this window, running this session: the window is the
--       chief because muster started it, never because a pane says so.
--
-- 🔴 spawn_id IS DRAWN FROM host_dispatches' OWN SEQUENCE (0093), as
-- officer_host_spawns' id is (0125): it becomes the window's
-- @muster-dispatch and the scratch directory's name on the host, and the
-- chief's host-dispatch reconciler reads every window's dispatch, so it can
-- never equal a chief dispatch's or an officer spawn's id. muster_app already
-- has USAGE on the sequence (0125).
--
-- No row-level security change: columns on an owned table under 0060's
-- owner_isolation, so one owner never reads or writes another's designation
-- or record. Every statement is idempotent. Must apply after its predecessor,
-- 0206 (the contiguity test refuses a gap).
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- columns, and the host chief's agent row is then an ordinary stopped
-- gateway agent row it never provisions, agents_runs_on_host_check):
--   ALTER TABLE public.chief_preferences DROP CONSTRAINT IF EXISTS chief_preferences_host_shape;
--   ALTER TABLE public.chief_preferences DROP COLUMN IF EXISTS host, DROP COLUMN IF EXISTS spawn_id,
--     DROP COLUMN IF EXISTS spawn_window, DROP COLUMN IF EXISTS spawn_session,
--     DROP COLUMN IF EXISTS spawn_refusal, DROP COLUMN IF EXISTS spawned_at;
--   DELETE FROM schema_migrations WHERE version = 207;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chief_preferences
    ADD COLUMN IF NOT EXISTS host          TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS spawn_id      BIGINT,
    ADD COLUMN IF NOT EXISTS spawn_window  TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS spawn_session TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS spawn_refusal TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS spawned_at    TIMESTAMPTZ;

ALTER TABLE public.chief_preferences DROP CONSTRAINT IF EXISTS chief_preferences_host_shape;
ALTER TABLE public.chief_preferences ADD CONSTRAINT chief_preferences_host_shape CHECK (
    (host = '' OR host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$')
    AND (spawn_window = '' OR spawn_window ~ '^@[0-9]+$')
    AND char_length(spawn_session) <= 200
    AND char_length(spawn_refusal) <= 500
    -- a spawn is always on the chosen host: no record without a host
    AND (spawn_id IS NULL OR host <> '')
);
