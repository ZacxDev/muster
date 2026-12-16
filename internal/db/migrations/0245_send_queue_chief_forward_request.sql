-- muster 0245 — A CHIEF FORWARD THAT CARRIES THE OWNER'S OWN REQUEST
-- (internal/api host_forward.go; docs/design/chief-dispatch.md 3.10).
--
--   send_queue.chief_forward_request_message
--       on a chief-forward row (chief_forward_dispatch set) that carries a
--       request the owner typed in the chief's chat — route_to_session's text
--       into a window an agent the chief dispatched runs — the id of that
--       chat message (chat_messages.id, the turn that passed the owner_asked
--       check). NULL on every other row, task_forward's forwards included,
--       and on every row written before this migration. A plain id, not a
--       foreign key: the row is a record of what was sent, and a chat's
--       deletion must not turn it into a task forward.
--
-- Read by the row's gate at delivery: a task forward is stale after 10
-- minutes (it describes the task as it was), while the owner's request waits
-- as long as a request route would (RequestRouteTimeout) for the agent to go
-- idle. Every other check of a chief forward is the same for both.
--
-- send_queue_forward_request_is_forward keeps the id to a chief forward.
-- send_queue_one_request_forward is the dedupe: ONE queued, sending or sent
-- forward per owner, dispatch and owner message — a second forward of the
-- same request to the same agent is refused (internal/sendqueue
-- ErrRequestForwarded), as a second request route is (already_routed). A
-- failed or cancelled one does not count, so the chief can send it again.
--
-- The column inherits the table's row-level security; no policy changes. Must
-- apply after 0244 (the contiguity test refuses a gap). Idempotent. 🔴
-- RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column — its column lists are named, never `*` — and reads such a row as a
-- task forward, so a queued request still waiting past 10 minutes then ends
-- as stale):
-- [rollback-sql]
--   DROP INDEX IF EXISTS public.send_queue_one_request_forward;
--   ALTER TABLE public.send_queue DROP CONSTRAINT IF EXISTS send_queue_forward_request_is_forward;
--   ALTER TABLE public.send_queue DROP COLUMN IF EXISTS chief_forward_request_message;
--   DELETE FROM schema_migrations WHERE version = 245;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.send_queue
    ADD COLUMN IF NOT EXISTS chief_forward_request_message BIGINT;

ALTER TABLE public.send_queue DROP CONSTRAINT IF EXISTS send_queue_forward_request_is_forward;
ALTER TABLE public.send_queue ADD CONSTRAINT send_queue_forward_request_is_forward
    CHECK (chief_forward_request_message IS NULL OR chief_forward_dispatch IS NOT NULL);

CREATE UNIQUE INDEX IF NOT EXISTS send_queue_one_request_forward
    ON public.send_queue (owner_id, chief_forward_dispatch, chief_forward_request_message)
    WHERE chief_forward_request_message IS NOT NULL AND state IN ('queued', 'sending', 'sent');
