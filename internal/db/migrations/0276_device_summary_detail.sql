-- muster 0276 — WHAT A PAIRED PHONE'S SUMMARY MAY SAY (internal/api
-- phone_summary.go; docs/push.md "The phone's summary").
--
--   devices.summary_detail   'summary' (the default: names, and the first line
--       of each question) or 'numbers' (counts alone), for the summary this one
--       phone reads with its device credential (GET /api/device/state). It is
--       written only by the signed-in web page (Account → Devices,
--       internal/devices SetSummaryDetail): the credential itself can neither
--       raise nor lower it, so a stolen one cannot turn the names back on.
--
-- The column inherits the table's row-level security and its grants; no policy
-- changes. It is not one of the columns 0190's trigger watches.
--
-- Must apply after 0275 (the contiguity test refuses a gap). 🔴 RENUMBER IT at
-- merge if main moved. Idempotent.
--
-- ROLLBACK. An older image never reads the column and serves no summary. To
-- remove it, after rolling the image back:
--   ALTER TABLE public.devices DROP CONSTRAINT IF EXISTS devices_summary_detail_check;
--   ALTER TABLE public.devices DROP COLUMN IF EXISTS summary_detail;
--   DELETE FROM schema_migrations WHERE version = 276;
-- 🔴 That forgets every phone set to numbers only: after a later roll forward
-- each is back at the default, names and questions.

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.devices ADD COLUMN IF NOT EXISTS summary_detail TEXT NOT NULL DEFAULT 'summary';
ALTER TABLE public.devices DROP CONSTRAINT IF EXISTS devices_summary_detail_check;
ALTER TABLE public.devices ADD CONSTRAINT devices_summary_detail_check CHECK (summary_detail IN ('summary', 'numbers'));
