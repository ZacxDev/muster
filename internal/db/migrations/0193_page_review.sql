-- muster 0193 — A PAGE'S REVIEW IS SAVED WHOLE
-- (internal/pages review.go; docs/pages.md "Review").
--
-- A page's review block holds up to 200 items, and its Save sends a decision
-- per item, a Change with a note of up to 2000 characters: at most
-- pages.MaxReviewSubmitBytes (1216 KiB) of JSON. 0116's bound on a response's
-- data is far below that, and is widened here, in place (same name):
--
--   page_responses.data   pg_column_size at most 1572864 (1.5 MiB), was 40000:
--       the largest Save (200 notes of 2000 three-byte runes) is 1,220,815
--       bytes of JSON, and jsonb stores it at about that size.
--       Every other component's data is still held to pages.MaxSubmitBytes
--       (32 KiB) by the server, before it is stored.
--
-- A version's size (page_versions.size_bytes, 512 KiB) is NOT changed: a
-- review of 200 items fits it.
--
-- Only widens: every row valid before is valid after. --rls-on re-applies
-- 0116's body (db.RLSOn), whose CHECKs are inline in CREATE TABLE IF NOT
-- EXISTS, so it never narrows this again. Every statement is idempotent.
--
-- Must apply after its predecessor, 0192_push_retract (the contiguity test
-- refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK. 🔴 AN OLDER IMAGE DRAWS NOTHING FOR A REVIEW BLOCK (it reads the
-- stored blocks without checking them, and an unknown type renders as
-- nothing) and refuses its Saves, so a page whose current version holds one
-- loses it silently: publish a version without one first (or delete the
-- page). Then, since the narrow CHECK refuses wider rows, the rows past it go
-- before it comes back — export them first if they matter:
--   SELECT id, page_id FROM public.page_responses WHERE pg_column_size(data) > 40000;
--   DELETE FROM public.page_responses WHERE pg_column_size(data) > 40000;
--   ALTER TABLE public.page_responses DROP CONSTRAINT IF EXISTS page_responses_data_check;
--   ALTER TABLE public.page_responses ADD CONSTRAINT page_responses_data_check CHECK (pg_column_size(data) <= 40000);
--   DELETE FROM schema_migrations WHERE version = 193;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.page_responses DROP CONSTRAINT IF EXISTS page_responses_data_check;
ALTER TABLE public.page_responses ADD CONSTRAINT page_responses_data_check CHECK (pg_column_size(data) <= 1572864);
