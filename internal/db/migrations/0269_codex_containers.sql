-- muster 0269 — CODEX IN A CONTAINER: ITS CHATS, AND WHAT THEY SPEND
-- (docs/codex-containers.md; internal/codexspend).
--
--   codex_llm_requests   one row per model request the LLM proxy served for a
--       container's Codex on muster's OpenAI key. Written BEFORE the request is
--       sent, with held_usd, the most it can cost; settled once after it, with
--       cost_usd and its tokens. A row that is never settled (muster died
--       mid-request) counts at held_usd for good, because the request may have
--       been charged. The day's limit is the sum over (owner, day), the optional
--       limit on one chat the sum over (owner, session_key).
--
--   chat_sessions.runtime 'codex'   a chat its container runs in Codex, on an
--       OpenAI model. It always names its model; the application checks that the
--       model has a price. 0184's CHECK is replaced whole, with every clause it
--       had, and the trigger that keeps a session's runtime and model for its life
--       is untouched.
--
-- 🔴 NUMBERS ONLY. No column can hold a prompt, an answer, a header or the key.
--
-- 🔴 THE BOOK ONLY GROWS, BY TRIGGER: a row cannot be deleted, moved, unsettled or
-- settled twice (muster_app holds DELETE on every table, approle.go). agent_id and
-- session_key have no foreign key, so deleting a chat or an agent does not give the
-- day's money back.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class.
-- rollback/rls_off.sql turns it off with the rest, and --rls-on re-applies this file
-- (db.RLSOn), so every statement is idempotent.
--
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.codexContainersMigrationVersion) if main takes 0269 first.
--
-- 🔴 ROLLBACK: THE CODEX CHATS GO BEFORE THE IMAGE DOES. An older image does not know the
-- runtime and does not refuse it: it sends what is written in such a chat, or to it, to the
-- chief's PRIMARY Claude Code conversation. Nothing here can make it refuse, since it reads
-- a chat's row and runs the turn with no check of the runtime.
--   1. Unset MUSTER_CODEX_CONTAINERS, MUSTER_CODEX_OPENAI_API_KEY, MUSTER_CODEX_DAILY_USD
--      and MUSTER_CODEX_CHAT_USD (any of the last three without the first refuses to boot),
--      and restart, so no new chat is opened.
--   2. As the role that owns the tables, in one transaction. 🔴 THE CHATS' MESSAGES GO WITH
--      THEM. Without the scope row security hides the chats, from their tables' owner too,
--      and the DELETE says "DELETE 0". The CHECK is 0184's: from here no such chat can be
--      written, by any image.
--      BEGIN;
--      SET LOCAL muster.scope = 'all';
--      DELETE FROM public.chat_sessions WHERE runtime = 'codex';
--      ALTER TABLE public.chat_sessions DROP CONSTRAINT chat_sessions_runtime_check;
--      ALTER TABLE public.chat_sessions ADD CONSTRAINT chat_sessions_runtime_check CHECK (
--          runtime IN ('', 'claude-code', 'gateway', 'opencode')
--          AND (runtime <> '' OR model = '')
--          AND (runtime <> 'opencode' OR model LIKE 'openrouter/_%')
--          AND char_length(model) <= 200);
--      COMMIT;
--   3. Roll the image back.
-- The rest can wait; an older image never reads it:
--   DROP TABLE IF EXISTS public.codex_llm_requests;
--   DROP FUNCTION IF EXISTS public.codex_llm_requests_only_grow();
--   DELETE FROM schema_migrations WHERE version = 269;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.codex_llm_requests (
    id                 BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id           BIGINT NOT NULL
                       DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                       REFERENCES public.users (id),
    agent_id           BIGINT NOT NULL CHECK (agent_id >= 1),
    session_key        TEXT   NOT NULL CHECK (char_length(session_key) BETWEEN 1 AND 200),
    model              TEXT   NOT NULL CHECK (char_length(model) BETWEEN 1 AND 100),
    day                DATE   NOT NULL,
    held_usd           NUMERIC(16, 9) NOT NULL CHECK (held_usd > 0),
    -- NULL until settled, with settled_at.
    cost_usd           NUMERIC(16, 9) CHECK (cost_usd >= 0),
    -- cost_usd is the hold, because what the request cost is not known.
    estimated          BOOLEAN NOT NULL DEFAULT false,
    -- As OpenAI counts them: input includes both cache counts.
    input_tokens       BIGINT NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    cached_tokens      BIGINT NOT NULL DEFAULT 0 CHECK (cached_tokens >= 0),
    cache_write_tokens BIGINT NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
    output_tokens      BIGINT NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    settled_at         TIMESTAMPTZ,
    CONSTRAINT codex_llm_requests_settled CHECK ((cost_usd IS NULL) = (settled_at IS NULL))
);

ALTER TABLE public.codex_llm_requests ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

CREATE INDEX IF NOT EXISTS codex_llm_requests_owner_day ON public.codex_llm_requests (owner_id, day);
CREATE INDEX IF NOT EXISTS codex_llm_requests_session ON public.codex_llm_requests (owner_id, session_key);

ALTER TABLE public.codex_llm_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.codex_llm_requests FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.codex_llm_requests;
CREATE POLICY owner_isolation ON public.codex_llm_requests
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE ON public.codex_llm_requests TO muster_app;
GRANT USAGE, SELECT ON SEQUENCE public.codex_llm_requests_id_seq TO muster_app;

CREATE OR REPLACE FUNCTION public.codex_llm_requests_only_grow() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'codex_llm_requests only grows: a request cannot be deleted (id %)', OLD.id
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF OLD.settled_at IS NOT NULL OR NEW.settled_at IS NULL
       OR NEW.owner_id IS DISTINCT FROM OLD.owner_id OR NEW.agent_id IS DISTINCT FROM OLD.agent_id
       OR NEW.session_key IS DISTINCT FROM OLD.session_key OR NEW.model IS DISTINCT FROM OLD.model
       OR NEW.day IS DISTINCT FROM OLD.day OR NEW.held_usd IS DISTINCT FROM OLD.held_usd THEN
        RAISE EXCEPTION 'codex_llm_requests only grows: a request is settled once and never moved (id %)', OLD.id
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS codex_llm_requests_only_grow ON public.codex_llm_requests;
CREATE TRIGGER codex_llm_requests_only_grow BEFORE UPDATE OR DELETE ON public.codex_llm_requests
    FOR EACH ROW EXECUTE FUNCTION public.codex_llm_requests_only_grow();

ALTER TABLE public.chat_sessions DROP CONSTRAINT IF EXISTS chat_sessions_runtime_check;
ALTER TABLE public.chat_sessions ADD CONSTRAINT chat_sessions_runtime_check CHECK (
    runtime IN ('', 'claude-code', 'gateway', 'opencode', 'codex')
    AND (runtime <> '' OR model = '')
    AND (runtime <> 'opencode' OR model LIKE 'openrouter/_%')
    AND (runtime <> 'codex' OR model LIKE 'gpt-_%')
    AND char_length(model) <= 200);
