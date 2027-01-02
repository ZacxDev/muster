-- muster 0266 — A CODEX SESSION IS A RUNTIME MUSTER STORES
-- (docs/design/codex-first-class.md; 0052 did the session keys for opencode).
--
-- A Codex window names its session (Window.AgentSession), which muster keys
-- "codex:<id>" with an id of 1-128 characters. mirror.SessionKeyPattern is
-- built from the runtime table, so the Codex runtime's KeyPrefix widened it to
--
--   ^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$
--
-- and this migration widens every CHECK a Codex window or a Codex ask meets.
-- Constraints only, each a superset of the one it replaces:
--
--   the four session keys 0085 last wrote (agent_focus.subject_key,
--       agent_focus_history.subject_key, session_routes.target_key,
--       attention_asks.mirror_session), which a test in internal/db holds to
--       mirror.SessionKeyPattern;
--   session_wakes.mirror_session and via_session (0177: a Claude Code id
--       only): any session key now, opencode's included. The code still wakes
--       Claude Code sessions only (sessionwake);
--   asks.kind: codex_question and codex_permission; asks.runtime,
--       ask_attempts.runtime, host_dispatches.runtime and
--       chief_proposals.target: codex.
--
-- The CHECKs of a chief pod's or a container's runtime (chat_sessions,
-- chief_primary_runtime) and of an agent's kind are not here: Codex runs in
-- none of them yet.
--
-- Each CHECK is added NOT VALID, then VALIDATEd (0186's pattern). ⚠ The runner
-- applies a migration in ONE transaction, so the ALTERs hold ACCESS EXCLUSIVE
-- on these tables until it commits; every existing row passes, since each new
-- expression accepts all the old one did. lock_timeout makes it give up rather
-- than queue behind a long reader.
--
-- Must apply after its predecessor (the contiguity test refuses a gap). It may
-- need renumbering at merge. Not re-applied by db.RLSOn (it changes no policy,
-- grant or default), and none of the files RLSOn re-applies writes these
-- CHECKs on an existing table. Idempotent anyway.
--
-- ROLLBACK. An image from before this migration runs unchanged over it: it
-- never writes a Codex value (it drops an unknown runtime a host names). To
-- narrow the CHECKs again, first delete or re-key the rows that hold one
-- ("codex:…" keys; runtime 'codex'; kinds codex_*; targets ending "/codex"),
-- then re-add each constraint as its last writer spells it (0085; 0089; 0093;
-- 0100; 0113; 0177), and
--   DELETE FROM schema_migrations WHERE version = 266;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.agent_focus DROP CONSTRAINT IF EXISTS agent_focus_subject_check;
ALTER TABLE public.agent_focus
    ADD CONSTRAINT agent_focus_subject_check CHECK (
        (subject_kind = 'agent' AND agent_id IS NOT NULL AND subject_key = agent_id::text)
        OR (subject_kind = 'mirror' AND agent_id IS NULL
            AND subject_key ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$')) NOT VALID;
ALTER TABLE public.agent_focus VALIDATE CONSTRAINT agent_focus_subject_check;

ALTER TABLE public.agent_focus_history DROP CONSTRAINT IF EXISTS agent_focus_history_subject_check;
ALTER TABLE public.agent_focus_history
    ADD CONSTRAINT agent_focus_history_subject_check CHECK (
        (subject_kind = 'agent' AND agent_id IS NOT NULL AND subject_key = agent_id::text)
        OR (subject_kind = 'mirror' AND agent_id IS NULL
            AND subject_key ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$')) NOT VALID;
ALTER TABLE public.agent_focus_history VALIDATE CONSTRAINT agent_focus_history_subject_check;

ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_key_check;
ALTER TABLE public.session_routes
    ADD CONSTRAINT session_routes_key_check
    CHECK (target_key ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$') NOT VALID;
ALTER TABLE public.session_routes VALIDATE CONSTRAINT session_routes_key_check;

ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_mirror_session_check;
ALTER TABLE public.attention_asks
    ADD CONSTRAINT attention_asks_mirror_session_check
    CHECK (mirror_session IS NULL
        OR mirror_session ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$') NOT VALID;
ALTER TABLE public.attention_asks VALIDATE CONSTRAINT attention_asks_mirror_session_check;

ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_mirror_session_check;
ALTER TABLE public.session_wakes
    ADD CONSTRAINT session_wakes_mirror_session_check
    CHECK (mirror_session ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$') NOT VALID;
ALTER TABLE public.session_wakes VALIDATE CONSTRAINT session_wakes_mirror_session_check;

ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_via_session_check;
ALTER TABLE public.session_wakes
    ADD CONSTRAINT session_wakes_via_session_check
    CHECK (via_session = ''
        OR via_session ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$') NOT VALID;
ALTER TABLE public.session_wakes VALIDATE CONSTRAINT session_wakes_via_session_check;

ALTER TABLE public.asks DROP CONSTRAINT IF EXISTS asks_kind_check;
ALTER TABLE public.asks ADD CONSTRAINT asks_kind_check CHECK (kind IN ('plain_text', 'ask_user_question', 'attention_ask',
    'opencode_question', 'opencode_permission', 'codex_question', 'codex_permission')) NOT VALID;
ALTER TABLE public.asks VALIDATE CONSTRAINT asks_kind_check;

ALTER TABLE public.asks DROP CONSTRAINT IF EXISTS asks_runtime_check;
ALTER TABLE public.asks ADD CONSTRAINT asks_runtime_check
    CHECK (runtime IN ('claude-code', 'opencode', 'codex', 'agent')) NOT VALID;
ALTER TABLE public.asks VALIDATE CONSTRAINT asks_runtime_check;

ALTER TABLE public.ask_attempts DROP CONSTRAINT IF EXISTS ask_attempts_runtime_check;
ALTER TABLE public.ask_attempts ADD CONSTRAINT ask_attempts_runtime_check
    CHECK (runtime IN ('claude-code', 'opencode', 'codex')) NOT VALID;
ALTER TABLE public.ask_attempts VALIDATE CONSTRAINT ask_attempts_runtime_check;

ALTER TABLE public.host_dispatches DROP CONSTRAINT IF EXISTS host_dispatches_runtime_check;
ALTER TABLE public.host_dispatches ADD CONSTRAINT host_dispatches_runtime_check
    CHECK (runtime IN ('claude', 'opencode', 'codex')) NOT VALID;
ALTER TABLE public.host_dispatches VALIDATE CONSTRAINT host_dispatches_runtime_check;

ALTER TABLE public.chief_proposals DROP CONSTRAINT IF EXISTS chief_proposals_target_check;
ALTER TABLE public.chief_proposals ADD CONSTRAINT chief_proposals_target_check
    CHECK (target = '' OR target ~ '^host/[a-z0-9-]{1,63}/(claude|opencode|codex)$') NOT VALID;
ALTER TABLE public.chief_proposals VALIDATE CONSTRAINT chief_proposals_target_check;
