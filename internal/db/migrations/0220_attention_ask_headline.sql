-- muster 0220 — AN ASK'S HEADLINE (internal/attention headline.go;
-- internal/api ask_headline.go; docs/attention.md "The headline").
--
--   attention_asks.headline          the ASKER's own one-line headline:
--       attention_ask's or officer_ask_person's `headline` argument, one line,
--       at most 80 characters (attention.CleanHeadline folds and cuts it).
--       '' for none — every row before this one, and every ask whose asker
--       gave none.
--   attention_asks.headline_summary  muster's one-line SUMMARY of the
--       question, made by a model after the ask is filed, only when the asker
--       gave no headline. Written once, by one conditional UPDATE on the ask
--       being open, a question, and carrying no headline of either kind
--       (attention.PGStore.SetHeadlineSummary). '' for none.
--
-- 🔴 TWO COLUMNS, NEVER ONE: the summary is a model's words, untrusted and
-- shown marked as a summary, so it can never be read back as the asker's.
--
-- New columns on a table under FORCE row-level security (0025): its
-- owner_isolation policy covers them and nothing re-applies it here. Not
-- re-applied by db.RLSOn (no policy, grant or default changes). Must apply
-- after 0219 (the contiguity test refuses a gap; 0219 is another pull request's, merged first). Idempotent.
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads or
-- writes the columns, and shows the question as it did):
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS headline_summary;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS headline;
--   DELETE FROM schema_migrations WHERE version = 220;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS headline TEXT NOT NULL DEFAULT '';
ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS headline_summary TEXT NOT NULL DEFAULT '';

ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_headline_check;
ALTER TABLE public.attention_asks
    ADD CONSTRAINT attention_asks_headline_check CHECK (
        char_length(headline) <= 80 AND position(E'\n' IN headline) = 0
        AND char_length(headline_summary) <= 80 AND position(E'\n' IN headline_summary) = 0);
