-- muster 0271 — MAY THE CHIEF CHOOSE THE SESSION FOR A PLUGIN'S MESSAGES
-- (docs/plugins.md#letting-the-chief-choose-for-a-plugins-messages;
-- internal/plugins chief_judges.go).
--
--   plugins.chief_judges_since   when its owner last turned that on; NULL, the
--       default for every plugin, is off. The time and not a flag, because a
--       message that reached the chief before it is not the chief's to judge.
--
-- 🔴 ONLY THE OWNER'S SIGNED-IN BROWSER WRITES IT (SetChiefJudges refuses every
-- principal but authz.ViaSession). A plugin's token acts as its owner under
-- row-level security, so the Go store's refusal is the rule, as for 0154's
-- auto-start columns.
--
-- No new table or policy: 0015's owner policy and grants on plugins cover the
-- column, so db.RLSOn re-applies nothing for it. Idempotent.
--
-- 🔴 RENUMBER IT if another migration takes 0271 first.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   ALTER TABLE public.plugins DROP COLUMN IF EXISTS chief_judges_since;
--   DELETE FROM schema_migrations WHERE version = 271;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugins ADD COLUMN IF NOT EXISTS chief_judges_since TIMESTAMPTZ;
