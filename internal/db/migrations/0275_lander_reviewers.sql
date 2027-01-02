-- muster 0275 — THE LANDER'S REVIEWERS ARE A SETTING (docs/lander.md, "The
-- reviewers"; MUSTER_LANDER's "reviewers").
--
--   lander_reviews.vendor   takes one more name, 'claude-b': a second Claude, on
--       another sign-in and another model. 🔴 A NAME OF ITS OWN and never a row
--       under 'codex': a server from before this file counts an approval under
--       'codex' as Codex's.
--   lander_reviews.trouble  what kind of reason the last run gave for having no
--       verdict: 'sign_in' (refused: only the owner can mend that), 'allowance'
--       (none left for now), '' for anything else.
--   lander_batches.recount  its changes were not approved by Claude and Codex, the
--       two that a server from before this file requires, so only one that counts
--       the approvals again may land it. 🔴 THAT IS WHAT lander_batches_recounted
--       IS FOR: a newer server clears the mark in the statement that begins the
--       landing, an older one does not know it and is refused.
--
-- Idempotent. No table is new, so nothing changes about row-level security.
--
-- Must apply after its predecessor (the contiguity test refuses a gap):
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK. 🔴 PRESS STOP ON THE LANDER'S PAGE FIRST, then take "reviewers" out of
-- MUSTER_LANDER: an older image refuses to start with it. Such an image needs
-- nothing undone here. It reads neither the name nor the columns, asks Claude and
-- Codex, and counts only those two. Without the Stop, changes that other reviewers
-- approved and that were being tested at that moment meet an error, are tried a few
-- times and set aside for their owner ("Check it again" asks its own two). Only a
-- landing that had begun already goes on.
--
-- To take the file itself back, all of this at once. It refuses while anything is
-- being tested, because the mark that keeps an older server from landing it would
-- go too:
--   BEGIN;
--   SET LOCAL muster.scope = 'all';
--   LOCK TABLE public.lander_batches, public.lander_reviews IN ACCESS EXCLUSIVE MODE;
--   DO $$ BEGIN
--     IF EXISTS (SELECT 1 FROM public.lander_batches WHERE ended_at IS NULL) THEN
--       RAISE EXCEPTION 'the Lander is testing a change: press Stop on its page, wait a minute, and run this again';
--     END IF;
--   END $$;
--   DELETE FROM public.lander_reviews WHERE vendor = 'claude-b';
--   ALTER TABLE public.lander_reviews DROP CONSTRAINT lander_reviews_vendor_check;
--   ALTER TABLE public.lander_reviews ADD CONSTRAINT lander_reviews_vendor_check CHECK (vendor IN ('claude', 'codex'));
--   ALTER TABLE public.lander_reviews DROP COLUMN trouble;
--   ALTER TABLE public.lander_batches DROP COLUMN recount;
--   DELETE FROM schema_migrations WHERE version = 275;
--   COMMIT;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.lander_reviews DROP CONSTRAINT IF EXISTS lander_reviews_vendor_check;
ALTER TABLE public.lander_reviews ADD CONSTRAINT lander_reviews_vendor_check CHECK (vendor IN ('claude', 'claude-b', 'codex'));

ALTER TABLE public.lander_reviews ADD COLUMN IF NOT EXISTS trouble TEXT NOT NULL DEFAULT ''
    CONSTRAINT lander_reviews_trouble_check CHECK (trouble IN ('', 'sign_in', 'allowance'));

ALTER TABLE public.lander_batches ADD COLUMN IF NOT EXISTS recount BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE public.lander_batches DROP CONSTRAINT IF EXISTS lander_batches_recounted;
ALTER TABLE public.lander_batches ADD CONSTRAINT lander_batches_recounted CHECK (state <> 'landing' OR NOT recount);
