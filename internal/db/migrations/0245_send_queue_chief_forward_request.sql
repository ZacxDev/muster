-- muster 0245 — A CHIEF FORWARD THAT CARRIES THE OWNER'S OWN REQUEST
-- (internal/api host_forward.go; docs/design/chief-dispatch.md 3.10).
--
--   send_queue.chief_forward_request
--       true on a chief-forward row (chief_forward_dispatch set) that carries
--       a request the owner typed in the chief's chat, which the chief sent
--       with route_to_session's text into a window an agent it dispatched
--       runs. false on every other row, task_forward's forwards included, and
--       on every row written before this migration.
--
-- Read by the row's gate at delivery: a task forward is stale after 10
-- minutes (it describes the task as it was), while the owner's request waits
-- as long as a request route would (RequestRouteTimeout) for the agent to go
-- idle. Every other check of a chief forward is the same for both: the
-- dispatch still running, its window and session still the row's, and the
-- host's own tag check on the paste.
--
-- The CHECK keeps the flag to a chief forward. The column inherits the
-- table's row-level security; no policy changes. Must apply after 0244 (the
-- contiguity test refuses a gap). Idempotent. 🔴 RENUMBER IT at merge if main
-- moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column — its column lists are named, never `*` — and reads such a row as a
-- task forward, so a queued request still waiting past 10 minutes then ends
-- as stale):
-- [rollback-sql]
--   ALTER TABLE public.send_queue DROP CONSTRAINT IF EXISTS send_queue_forward_request_is_forward;
--   ALTER TABLE public.send_queue DROP COLUMN IF EXISTS chief_forward_request;
--   DELETE FROM schema_migrations WHERE version = 245;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.send_queue
    ADD COLUMN IF NOT EXISTS chief_forward_request BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE public.send_queue DROP CONSTRAINT IF EXISTS send_queue_forward_request_is_forward;
ALTER TABLE public.send_queue ADD CONSTRAINT send_queue_forward_request_is_forward
    CHECK (NOT chief_forward_request OR chief_forward_dispatch IS NOT NULL);
