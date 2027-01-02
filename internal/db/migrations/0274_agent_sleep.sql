-- muster 0274 — AGENTS SLEEP WHEN IDLE (internal/api agent_sleep.go,
-- agent_wake.go; docs/provisioner.md, "Sleeping agents").
--
-- An idle agent is stopped by muster itself, through the same Stop a person
-- uses, and started again by the next message to it.
--
--   agents.asleep_at        when muster began putting the agent to sleep. NULL:
--                           awake, or stopped by a person. With status
--                           'stopped' it is ASLEEP; with any other status the
--                           stop is under way, or its process died and the next
--                           pass finishes it.
--   agents.message_at       the last message handed to it. 🔴 THE FENCE: a
--                           message stamps it only while asleep_at is NULL, and
--                           the sleep sets asleep_at only while it is old, so
--                           on one row, at one instant, exactly one of the two
--                           wins (agents.PGStore.NoteMessage, BeginSleep).
--   agents.terminal_at      the last heartbeat of an open terminal
--   agents.wake_wanted_at   something wants it awake; cleared once it runs
--   agents.wake_tried_at,   the last start for that, and how many in a row
--   agents.wake_tries       did not bring it up
--   agents.wake_failed_at   a wake was given up: nothing older than this asks
--                           for another. Cleared once it runs
--   agents.kept_at          files a sleep kept may still have to be put back:
--                           its next start does it, whoever makes it and
--                           whoever stopped it. Set once they are kept, stamped
--                           again by a person's stop, cleared once they are back
--   agents.kept_name        which archive on its volume they are in, '' for
--                           none. 🔴 ONLY THAT ONE EVER GOES TO THE REAL PATHS,
--                           and only in a container made by a start
--   agents.kept_on,         when that archive was made; that its sleep was then
--   agents.kept_off,        called off; and that the agent worked after that,
--   agents.kept_stale       read as it is started: such an archive goes apart
--   agents.restore_seen     the number of the last restore's answer that was said
--                           in the chat
--   agents.restore_at       that start: a stopped agent with files kept was
--                           started. NULL while there is nothing to put back: an
--                           agent that was running all along has live files
--   agents.restore_since    the first try, in this start, to put them back:
--                           tries end a while after it, and a message waits
--                           until none can still be writing
--   agents.keep_fails,      how many times in a row its container gave no
--   agents.keep_tried_at    answer about its files before a sleep, and when last
--   agents.awake_told_at    its chief was told that only a leftover process
--                           keeps it awake
--   agents.unkept_told_at   its chief was told that files which cannot be kept
--                           keep it awake
--
-- 🔴 THE TRIGGER (0045's function, replaced) KEEPS THEM TRUE WHOEVER WRITES THE
-- STATUS: any start of a sleeping agent, a person's too, clears asleep_at and is
-- a wake (its kept files are put back before a message reaches it), and a stop
-- that is not a sleep (asleep_at NULL) clears wake_wanted_at. A person's Stop of
-- an agent that is asleep already moves no status: MarkStopped clears both.
--
-- agent_wake_queue: what waits for a slot or for an agent to be up.
--
--   message    a message to an agent that sleeps: its chat row (message_id),
--              sent once it runs
--   dispatch   a start its chief asked for while every slot was working:
--              payload holds the call, and the owner's typed message it rests on
--   autostart  a plugin's automatic start, the same
--   busy       no work: the owner was told that every slot is working. It is
--              open until slots were free again, so they are told once
--
-- 🔴 NEVER TWICE: a row is claimed waiting -> sending by one conditional
-- update, and a 'sending' row whose process died is settled 'failed' and said
-- in the chat, never sent again. agent_wake_queue_one_open: one open row per
-- dedupe key.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY. rollback/rls_off.sql turns it
-- off with the rest, and --rls-on re-applies this file (db.RLSOn), so every
-- statement is idempotent.
--
-- ROLLBACK. An image from before 0274 reads none of it: a sleeping agent is a
-- stopped one there, and Start brings it back. ⚠ That image's reaper does not
-- know a sleeping agent from a stopped one, so set
-- MUSTER_AGENT_REAP_STOPPED_AFTER=0 on it while agents sleep. Optionally, after
-- re-running 0045's CREATE OR REPLACE FUNCTION:
--   DROP TABLE IF EXISTS public.agent_wake_queue;
--   ALTER TABLE public.agents DROP COLUMN IF EXISTS asleep_at, DROP COLUMN IF EXISTS message_at,
--     DROP COLUMN IF EXISTS terminal_at, DROP COLUMN IF EXISTS wake_wanted_at,
--     DROP COLUMN IF EXISTS wake_tried_at, DROP COLUMN IF EXISTS wake_tries,
--     DROP COLUMN IF EXISTS wake_failed_at, DROP COLUMN IF EXISTS awake_told_at,
--     DROP COLUMN IF EXISTS kept_at, DROP COLUMN IF EXISTS unkept_told_at,
--     DROP COLUMN IF EXISTS kept_name, DROP COLUMN IF EXISTS restore_at,
--     DROP COLUMN IF EXISTS kept_on, DROP COLUMN IF EXISTS kept_off, DROP COLUMN IF EXISTS kept_stale, DROP COLUMN IF EXISTS restore_seen,
--     DROP COLUMN IF EXISTS restore_since, DROP COLUMN IF EXISTS keep_fails,
--     DROP COLUMN IF EXISTS keep_tried_at;
--   DELETE FROM schema_migrations WHERE version = 274;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS asleep_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS message_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS terminal_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS wake_wanted_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS wake_tried_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS wake_tries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS wake_failed_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS awake_told_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS kept_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS kept_name TEXT NOT NULL DEFAULT '';
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS restore_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS kept_on TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS kept_off BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS kept_stale BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS restore_seen TEXT NOT NULL DEFAULT '';
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS unkept_told_at TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS restore_since TIMESTAMPTZ;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS keep_fails INTEGER NOT NULL DEFAULT 0;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS keep_tried_at TIMESTAMPTZ;

CREATE OR REPLACE FUNCTION public.muster_agent_stopped_at() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
BEGIN
    IF NEW.status = 'stopped' AND (TG_OP = 'INSERT' OR OLD.status IS DISTINCT FROM 'stopped') THEN
        NEW.stopped_at := now();
        NEW.reap_claimed_at := NULL;
        IF NEW.asleep_at IS NULL THEN
            NEW.wake_wanted_at := NULL;
        END IF;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF NEW.status IN ('provisioning', 'running') AND OLD.status IS DISTINCT FROM NEW.status THEN
            IF OLD.asleep_at IS NOT NULL OR OLD.kept_at IS NOT NULL THEN
                NEW.wake_wanted_at := coalesce(NEW.wake_wanted_at, now());
                NEW.wake_tried_at := now();
                IF OLD.status = 'stopped' THEN
                    NEW.restore_at := now();
                    -- activity_at is the server's clock: a minute's slack, well
                    -- inside the quiet an agent sleeps after.
                    NEW.kept_stale := OLD.kept_off AND
                        coalesce(greatest(OLD.activity_at, OLD.message_at, OLD.terminal_at) > OLD.kept_on - interval '1 minute', false);
                    NEW.restore_since := NULL;
                END IF;
            END IF;
            NEW.asleep_at := NULL;
        END IF;
        IF OLD.first_started_at IS NOT NULL THEN
            NEW.first_started_at := OLD.first_started_at;
        ELSIF NEW.status IN ('provisioning', 'running') THEN
            NEW.first_started_at := now();
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE INDEX IF NOT EXISTS agents_asleep_idx ON public.agents (id)
    WHERE asleep_at IS NOT NULL OR wake_wanted_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS public.agent_wake_queue (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    kind        TEXT        NOT NULL CHECK (kind IN ('message', 'dispatch', 'autostart', 'busy')),
    -- The agent a message is for, or the chief that asked for a start.
    agent_id    BIGINT      REFERENCES public.agents (id) ON DELETE CASCADE,
    message_id  BIGINT      REFERENCES public.chat_messages (id) ON DELETE CASCADE,
    -- The chat a message is in: one chat's messages keep their order.
    session_id  BIGINT,
    -- Whose words a message is: the person who typed it, else the owner.
    sender_id   BIGINT,
    payload     JSONB       NOT NULL DEFAULT '{}',
    dedupe      TEXT        NOT NULL CHECK (length(dedupe) BETWEEN 1 AND 200),
    state       TEXT        NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'sending', 'done', 'failed')),
    detail      TEXT        NOT NULL DEFAULT '' CHECK (char_length(detail) <= 1000),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- When it was last asked for: a start waits a few hours from here.
    asked_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    tries       INTEGER     NOT NULL DEFAULT 0,
    first_try   TIMESTAMPTZ,
    claimed_at  TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    CONSTRAINT agent_wake_queue_message_names_its_row
        CHECK (kind <> 'message' OR (agent_id IS NOT NULL AND message_id IS NOT NULL AND session_id IS NOT NULL))
);

ALTER TABLE public.agent_wake_queue ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

CREATE UNIQUE INDEX IF NOT EXISTS agent_wake_queue_one_open
    ON public.agent_wake_queue (owner_id, dedupe) WHERE state IN ('waiting', 'sending');
CREATE INDEX IF NOT EXISTS agent_wake_queue_open
    ON public.agent_wake_queue (id) WHERE state IN ('waiting', 'sending');

ALTER TABLE public.agent_wake_queue ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.agent_wake_queue FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.agent_wake_queue;
CREATE POLICY owner_isolation ON public.agent_wake_queue
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.agent_wake_queue TO muster_app;
