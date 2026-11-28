-- muster 0193 — A PAGE MAY HOLD A REVIEW OF HUNDREDS OF ITEMS
-- (internal/pages review.go; docs/pages.md "Review").
--
-- A page's review block holds up to 500 items, each a markdown body in up to
-- six variants (two languages), and its Save sends a decision per item, a
-- Change with a note of up to 2000 characters. Two of 0116's bounds were
-- below that, and both are widened here, in place (same constraint names):
--
--   page_versions.size_bytes   at most 2097152 (pages.MaxVersionBytes, 2 MiB),
--       was 524288 (512 KiB): a review of 500 items of ~1.5 KB in two
--       variants is about 1.5 MiB as stored.
--   page_responses.data        pg_column_size at most 3145728 (3 MiB), was
--       40000: a review's submit is at most pages.MaxReviewSubmitBytes
--       (2.5 MiB of JSON). Every other component's data is still held to
--       pages.MaxSubmitBytes (32 KiB) by the server, before it is stored.
--
-- Only widens: every row valid before is valid after. --rls-on re-applies
-- 0116's body (db.RLSOn), whose CHECKs are inline in CREATE TABLE IF NOT
-- EXISTS, so it never narrows these again. Every statement is idempotent.
--
-- Must apply after its predecessor, 0192_push_retract (the contiguity test
-- refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK. 🔴 AN OLDER IMAGE DRAWS NOTHING FOR A REVIEW BLOCK (it reads the
-- stored blocks without checking them, and an unknown type renders as
-- nothing) and refuses its Saves, so a page whose current version holds one
-- loses it silently: publish a version without one first (or delete the
-- page). Then, since the narrow CHECKs refuse wider rows, the rows past them
-- go before the CHECKs come back — export them first if they matter:
--   SELECT page_id, version FROM public.page_versions WHERE size_bytes > 524288;
--   SELECT id, page_id FROM public.page_responses WHERE pg_column_size(data) > 40000;
--   DELETE FROM public.page_responses WHERE pg_column_size(data) > 40000;
--   DELETE FROM public.pages WHERE id IN (SELECT page_id FROM public.page_versions WHERE size_bytes > 524288);
--   ALTER TABLE public.page_versions DROP CONSTRAINT IF EXISTS page_versions_size_bytes_check;
--   ALTER TABLE public.page_versions ADD CONSTRAINT page_versions_size_bytes_check CHECK (size_bytes BETWEEN 0 AND 524288);
--   ALTER TABLE public.page_responses DROP CONSTRAINT IF EXISTS page_responses_data_check;
--   ALTER TABLE public.page_responses ADD CONSTRAINT page_responses_data_check CHECK (pg_column_size(data) <= 40000);
--   DELETE FROM schema_migrations WHERE version = 193;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.page_versions DROP CONSTRAINT IF EXISTS page_versions_size_bytes_check;
ALTER TABLE public.page_versions ADD CONSTRAINT page_versions_size_bytes_check CHECK (size_bytes BETWEEN 0 AND 2097152);

ALTER TABLE public.page_responses DROP CONSTRAINT IF EXISTS page_responses_data_check;
ALTER TABLE public.page_responses ADD CONSTRAINT page_responses_data_check CHECK (pg_column_size(data) <= 3145728);
