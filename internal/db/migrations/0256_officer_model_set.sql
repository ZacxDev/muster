-- muster 0256 — AN OFFICER'S MODEL, CHOSEN ON ITS PAGE (internal/officers
-- config.go WithModelSet; internal/officers/builtin model_set.go;
-- internal/api officer_model.go; docs/officers-builtin.md "An officer's page").
--
--   officer_defs.model_set   the model its owner (or a manager of its team)
--       chose on the page of an officer this server's own settings declare
--       (MUSTER_OFFICERS: its def has no runtime). NULL: none chosen, so the
--       declared `model` applies, as before. '' is the account's default; any
--       other value is a model name (an alias such as sonnet, or a model id),
--       which takes precedence over the declared one. Every reader of an env
--       officer's model — the roster the pods are built from, the pages, the
--       admin API — applies it through officers.Officer.WithModelSet: ONE rule.
--
--   A database-declared officer has no use for it: its model is its own
--   declaration's `model` column (0136), which the page writes directly.
--   officer_defs_model_set_env_only keeps it that way.
--
--   officer_defs_model_set is a partial index for the roster's one probe of
--   "is any model chosen?" (internal/api loadDeclaredRoster), run on every
--   refresh of a server that has no database-declared officer.
--
-- No row-level security change: one nullable column on 0118's owned def (its
-- policies and 0127's share class: a team's officer's model is its managers'
-- to set). db.RLSOn re-applies 0118's body, which creates the table only if
-- it is missing, so it never drops this column.
--
-- Every statement is idempotent. Must apply after its predecessor, 0255 (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column, so each officer goes back to its declared model at its next start):
--   DROP INDEX IF EXISTS public.officer_defs_model_set;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS model_set;
--   DELETE FROM schema_migrations WHERE version = 256;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_defs ADD COLUMN IF NOT EXISTS model_set TEXT
    CONSTRAINT officer_defs_model_set_check CHECK (model_set IS NULL OR length(model_set) <= 200);

ALTER TABLE public.officer_defs DROP CONSTRAINT IF EXISTS officer_defs_model_set_env_only;
ALTER TABLE public.officer_defs ADD CONSTRAINT officer_defs_model_set_env_only
    CHECK (model_set IS NULL OR runtime IS NULL);

CREATE INDEX IF NOT EXISTS officer_defs_model_set
    ON public.officer_defs (owner_id, officer) WHERE model_set IS NOT NULL;
