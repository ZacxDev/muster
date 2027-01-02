-- muster 0268 — WHAT THE CHIEF AND AN OFFICER ON A MACHINE RUN AS
-- (docs/design/codex-first-class.md, "The chief, officers and the update agent").
--
-- Both were always Claude Code windows, so no record said so. A person can choose
-- Codex now, and what a window was started as must outlive the choice: it says how
-- the window is matched, how a turn reaches it and which caller is it.
--
--   chief_preferences.spawn_runtime   what the owner's chief on a machine was last
--                     started as, and is started as again. With another runtime
--                     than Claude Code, spawn_session holds that runtime's session
--                     KEY ("codex:<id>").
--   officer_host_spawns.runtime       what this spawn was started as; agent_session
--                     holds the key likewise.
--   officer_defs.agent_cli            what a DB-declared officer's instances run as
--                     on a machine. Never beside runtime 'pod': a container runs
--                     Claude Code only.
--
-- Every column defaults to 'claude', which is what every existing row is. An agent
-- the chief starts has had its own column since 0085 (host_dispatches.runtime), and
-- an update agent is one of those rows.
--
-- lock_timeout makes it give up rather than queue behind a long reader. Must apply
-- after its predecessor (the contiguity test refuses a gap); it may need
-- renumbering at merge. Not re-applied by db.RLSOn (it changes no policy, grant or
-- default of another file's), and none of the files RLSOn re-applies writes these
-- columns. Idempotent.
--
-- ROLLBACK. An image from before this migration never reads the columns, and takes
-- every row for Claude Code: so first choose Claude Code for the chief and for every
-- officer that runs as Codex, and close their windows. Then roll the image back and,
-- optionally:
--   ALTER TABLE public.officer_defs DROP CONSTRAINT IF EXISTS officer_defs_agent_cli_check,
--     DROP COLUMN IF EXISTS agent_cli;
--   ALTER TABLE public.officer_host_spawns DROP CONSTRAINT IF EXISTS officer_host_spawns_runtime_check,
--     DROP COLUMN IF EXISTS runtime;
--   ALTER TABLE public.chief_preferences DROP CONSTRAINT IF EXISTS chief_preferences_spawn_runtime_check,
--     DROP COLUMN IF EXISTS spawn_runtime;
--   DELETE FROM schema_migrations WHERE version = 268;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chief_preferences ADD COLUMN IF NOT EXISTS spawn_runtime TEXT NOT NULL DEFAULT 'claude';
ALTER TABLE public.chief_preferences DROP CONSTRAINT IF EXISTS chief_preferences_spawn_runtime_check;
ALTER TABLE public.chief_preferences ADD CONSTRAINT chief_preferences_spawn_runtime_check
    CHECK (spawn_runtime IN ('claude', 'codex'));

ALTER TABLE public.officer_host_spawns ADD COLUMN IF NOT EXISTS runtime TEXT NOT NULL DEFAULT 'claude';
ALTER TABLE public.officer_host_spawns DROP CONSTRAINT IF EXISTS officer_host_spawns_runtime_check;
ALTER TABLE public.officer_host_spawns ADD CONSTRAINT officer_host_spawns_runtime_check
    CHECK (runtime IN ('claude', 'codex'));

ALTER TABLE public.officer_defs ADD COLUMN IF NOT EXISTS agent_cli TEXT NOT NULL DEFAULT 'claude';
ALTER TABLE public.officer_defs DROP CONSTRAINT IF EXISTS officer_defs_agent_cli_check;
ALTER TABLE public.officer_defs ADD CONSTRAINT officer_defs_agent_cli_check
    CHECK (agent_cli = 'claude' OR (agent_cli = 'codex' AND runtime IN ('host', 'auto')));
