-- muster 0234 — AN OFFICER'S ITEM REPORT: THE HEADLINE AND SECTIONS IT WRITES
-- FOR ITS OWNER WHEN IT FINISHES AN ITEM (internal/officers item_report.go;
-- internal/officers/builtin backend.go Complete, activity.go; internal/api
-- officer_activity.go).
--
--   officer_items.headline
--       one plain line (at most 80 characters, officers.MaxItemHeadlineRunes)
--       the officer wrote about what the item came to: the title of the
--       item's row on its Activity tab. Required by a builtin officer's
--       officer_complete for outcome done, no_action and escalated; NULL for
--       every item finished before this migration (and for one muster itself
--       finished), which the row titles by its schedule or kind instead.
--   officer_items.report_checked, report_did, report_proposes, report_needs_you
--       the optional sections of the same report (each at most 600
--       characters, officers.MaxItemSectionRunes): what it looked at, what it
--       did, what it suggests its owner decide and what it needs from them.
--       NULL when not written.
--
-- The item's summary is unchanged: it stays the full report, which the
-- detail shows behind a "Full report" disclosure.
--
-- 🔴 BACKWARD COMPATIBLE BY CONSTRUCTION: the columns are nullable with no
-- default and no backfill, so the ALTER is a catalogue change. Row-level
-- security is unchanged: the columns are on officer_items, whose policies
-- cover every column of the row. Not re-applied by db.RLSOn and idempotent.
--
-- Must apply after its predecessor, 0233 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads them):
--   ALTER TABLE public.officer_items DROP COLUMN IF EXISTS headline,
--     DROP COLUMN IF EXISTS report_checked, DROP COLUMN IF EXISTS report_did,
--     DROP COLUMN IF EXISTS report_proposes, DROP COLUMN IF EXISTS report_needs_you;
--   DELETE FROM schema_migrations WHERE version = 234;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.officer_items
    ADD COLUMN IF NOT EXISTS headline TEXT,
    ADD COLUMN IF NOT EXISTS report_checked TEXT,
    ADD COLUMN IF NOT EXISTS report_did TEXT,
    ADD COLUMN IF NOT EXISTS report_proposes TEXT,
    ADD COLUMN IF NOT EXISTS report_needs_you TEXT;
