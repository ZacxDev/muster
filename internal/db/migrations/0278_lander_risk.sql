-- muster 0278 — WHICH CHANGES TO THE CHECKS THE OWNER IS ASKED ABOUT
-- (docs/lander.md, "Changes to the checks themselves"; internal/lander/risk.go).
--
--   lander_changes.gate_rule  what the short list that always asks says of it, ''
--       for nothing. 🔴 NULL is "nobody looked": a request from before this file, or
--       one an older server took. Its owner is asked.
--   lander_reviews.risk       what the reviewer called a change to the checks:
--       'routine', 'sensitive', or '' for no answer that can be read. 🔴 '' is not
--       routine: its owner is asked.
--   lander_reviews.risk_why   its one sentence.
--
-- Idempotent and additive. No table is new, so nothing changes about row-level
-- security.
--
-- Must apply after its predecessor (the contiguity test refuses a gap):
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK. An older image needs nothing undone: it reads none of the three, and
-- asks its owner about every change to the checks that is not being tested yet. To
-- take the file back:
--   ALTER TABLE public.lander_changes DROP COLUMN gate_rule;
--   ALTER TABLE public.lander_reviews DROP COLUMN risk, DROP COLUMN risk_why;
--   DELETE FROM schema_migrations WHERE version = 278;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.lander_changes ADD COLUMN IF NOT EXISTS gate_rule TEXT
    CONSTRAINT lander_changes_gate_rule_check CHECK (char_length(gate_rule) <= 500);

ALTER TABLE public.lander_reviews ADD COLUMN IF NOT EXISTS risk TEXT NOT NULL DEFAULT ''
    CONSTRAINT lander_reviews_risk_check CHECK (risk IN ('', 'routine', 'sensitive'));
ALTER TABLE public.lander_reviews ADD COLUMN IF NOT EXISTS risk_why TEXT NOT NULL DEFAULT ''
    CONSTRAINT lander_reviews_risk_why_check CHECK (char_length(risk_why) <= 500);
