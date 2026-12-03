-- muster 0208 — AN OFFICER HANDS ITS TASK TO THE CHIEF
-- (internal/officers/builtin handoffs.go, internal/api officer_task_handoff.go;
-- docs/officers-builtin.md "Handing a task to the chief").
--
--   officer_task_handoffs   one row per task a builtin officer handed to its
--       owner's chief with officer_task_handoff: the officer, the task (one it
--       filed with officer_task_create), the instance that handed it off, the
--       officer's one-line why, when, and chief_turn_at — when muster put it
--       to the chief as a turn. The row is the delivery's record: it is put
--       ONCE (a conditional UPDATE of chief_turn_at takes it), and the
--       attention sweep retries a row whose turn has not been put while the
--       chief is busy, stopped or absent. Nothing here starts anything: the
--       chief's agent_dispatch raises its approval card, and only the owner's
--       tap starts an agent. retired_at is when the sweep gave a row up,
--       undelivered (older than 7 days, or its task no longer open).
--
--   owner_id is the officer's OWNER, which is the task's owner (a person, or
--   a team for a team officer). UNIQUE (owner_id, task_id): a task is handed
--   off at most once. The task's row going removes its hand-off (ON DELETE
--   CASCADE; a dismissed task is soft-deleted and keeps it).
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class (0157's
-- shape): only the officer's owner's principal reads or writes it.
-- rollback/rls_off.sql turns it off with the rest, and --rls-on re-applies
-- this file (db.RLSOn), so every statement is idempotent.
--
-- Must apply after its predecessor, 0206 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.officerTaskHandoffsMigrationVersion) at merge if main
-- moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   DROP TABLE public.officer_task_handoffs;
--   DELETE FROM schema_migrations WHERE version = 208;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.officer_task_handoffs (
    id            BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id      BIGINT      NOT NULL
                  DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                  REFERENCES public.users (id) ON DELETE CASCADE,
    officer       TEXT        NOT NULL CHECK (officer ~ '^[a-z0-9-]+:[a-z0-9-]+$'),
    task_id       BIGINT      NOT NULL REFERENCES public.notes (id) ON DELETE CASCADE,
    instance      TEXT        NOT NULL CHECK (char_length(instance) BETWEEN 1 AND 200),
    why           TEXT        NOT NULL CHECK (char_length(why) BETWEEN 1 AND 500),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    chief_turn_at TIMESTAMPTZ,
    -- When the sweep gave it up, never put to the chief: older than 7 days,
    -- or its task no longer live and open.
    retired_at    TIMESTAMPTZ,
    UNIQUE (owner_id, task_id)
);

CREATE INDEX IF NOT EXISTS officer_task_handoffs_due
    ON public.officer_task_handoffs (owner_id, id) WHERE chief_turn_at IS NULL AND retired_at IS NULL;
CREATE INDEX IF NOT EXISTS officer_task_handoffs_officer_day
    ON public.officer_task_handoffs (owner_id, officer, created_at);

ALTER TABLE public.officer_task_handoffs ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.officer_task_handoffs ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.officer_task_handoffs FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.officer_task_handoffs;
CREATE POLICY owner_isolation ON public.officer_task_handoffs
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.officer_task_handoffs TO muster_app;
