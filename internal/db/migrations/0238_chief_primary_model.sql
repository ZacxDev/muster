-- muster 0238 — THE CHIEF'S PRIMARY MODEL (internal/api chief_primary_model.go;
-- docs/chief.md "The primary's model").
--
--   agents.chief_primary_runtime, agents.chief_primary_model
--       the session runtime and model the owner chose for the chief's PRIMARY
--       chat ("Primary model" in the primary's ⋯): 'claude-code' with a Claude
--       model ('opus', 'sonnet', 'haiku' or a model id), or 'opencode' with an
--       OpenRouter model ('openrouter/<id>'). Both NULL — every row, until the
--       owner picks one — is the chief's own default, exactly as before this
--       migration: a fresh primary and the automatic rollover open the new
--       primary on sideChatRuntime's runtime with no model.
--
-- Written only by the owner's pick (agents.PGStore.SetChiefPrimaryModel, under
-- the owner's row security), after internal/api checked the pair with the one
-- model predicate every session door uses (runtimeSessionModel), and by
-- "Make primary", which records an OpenRouter chat's model and clears the
-- choice for any other chat.
--
-- 🔴 WHAT READS IT: the fresh primary and the rollover (which runtime and model
-- the new primary opens on), and the chief sessions' spend door, which serves
-- a PRIMARY on OpenRouter only while its model is this choice
-- (internal/api chiefSessionFor).
--
-- The CHECK keeps the two columns together: both NULL, or a runtime muster
-- names with a non-empty model. 🔴 coalesce, not a bare comparison: a NULL
-- operand makes a bare `IN`/`<>` NULL, and a CHECK passes on NULL — a runtime
-- with no model (or a model with no runtime) would be taken.
--
-- The columns inherit the table's row-level security; no policy changes.
-- Must apply after 0237 (the contiguity test refuses a gap). Idempotent.
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- columns — its column lists are named, never `*` — so its fresh primary opens
-- on the default runtime, and its spend door refuses every primary, as before):
-- [rollback-sql]
--   ALTER TABLE public.agents DROP CONSTRAINT IF EXISTS agents_chief_primary_model_shape;
--   ALTER TABLE public.agents DROP COLUMN IF EXISTS chief_primary_model;
--   ALTER TABLE public.agents DROP COLUMN IF EXISTS chief_primary_runtime;
--   DELETE FROM schema_migrations WHERE version = 238;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS chief_primary_runtime TEXT;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS chief_primary_model TEXT;

ALTER TABLE public.agents DROP CONSTRAINT IF EXISTS agents_chief_primary_model_shape;
ALTER TABLE public.agents ADD CONSTRAINT agents_chief_primary_model_shape CHECK (
    (chief_primary_runtime IS NULL AND chief_primary_model IS NULL)
    OR (coalesce(chief_primary_runtime, '') IN ('claude-code', 'opencode') AND coalesce(chief_primary_model, '') <> ''));
