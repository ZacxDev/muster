-- muster 0240 — A REQUEST ROUTE CAN COME FROM ONE OF THE OWNER'S OWN MIRRORED
-- SESSIONS (internal/plugins routes.go CreateSessionRequestRoute; internal/api
-- session_route_tools.go; docs/chief.md#routing-from-your-own-session).
--
--   session_routes.from_host      the mirror host of the session that sent the
--       request (the caller's token's host), NULL on every other route.
--   session_routes.from_session   that session's Claude session id, NULL on
--       every other route.
--
-- A session's request route is a request route (request_text set, 0084) whose
-- provenance is the SENDING SESSION instead of the owner's chief chat: it names
-- no owner message and no chief session (request_message_id and
-- chief_session_id NULL) and no chief (agent_id NULL). Everything after the
-- route is the request route's (the send-queue paste, route_reply, the
-- deadline, the audit); its answer stays on the row (reply_body), where the
-- sending session reads it with session_route_answers — it never goes to the
-- chief, and the route owes no hand-back.
--
-- 🔴 EXACTLY ONE PROVENANCE PER REQUEST ROUTE (session_routes_request_check,
-- replacing 0084's): a request route names the owner's message and the chief
-- session (the chief's route), or the sending host and session (this one),
-- never both and never neither; no other route names either.
-- 🔴 A BATCH MEMBER IS A REQUEST ROUTE OF EITHER PROVENANCE
-- (session_routes_batch_is_request, replacing 0137's, which named the owner's
-- message): a session's request is sent as a batch too.
-- 🔴 A SESSION'S ROUTE HAS NO CHIEF (session_routes_from_session_check): no
-- chief's delivery path can take it for its own. It is MADE as a batch member
-- (its answers are read by batch: the store refuses one without), but the
-- CHECK does not require batch_id: SealBatch takes a route the call made and
-- then refused out of its batch (batch_id NULL), as it does a chief's.
--
-- The CHECKs are added NOT VALID, then VALIDATEd (0186's pattern). Every
-- existing row has both new columns NULL, so the new request check reads as
-- 0084's on them, and every existing batch member is the chief's (0137's check
-- held), so the wider batch check passes them; each scan reads session_routes,
-- one row per route ever made.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes the columns):
-- an older image reads a session's route as a route carrying neither a plugin
-- message nor a task nor the owner's message, and its relay of an answer to one
-- fails (the route stays answered); the rollback below deletes them first.
--
-- The columns inherit the table's row-level security; no policy changes.
-- Must apply after 0239 (the contiguity test refuses a gap). Idempotent.
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back):
-- [rollback-sql]
--   DELETE FROM public.session_routes WHERE from_session IS NOT NULL;
--   ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_from_session_check;
--   ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_batch_is_request;
--   ALTER TABLE public.session_routes ADD CONSTRAINT session_routes_batch_is_request
--       CHECK (batch_id IS NULL OR request_message_id IS NOT NULL);
--   ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_request_check;
--   ALTER TABLE public.session_routes ADD CONSTRAINT session_routes_request_check
--       CHECK ((request_text IS NOT NULL) = (request_message_id IS NOT NULL)
--          AND (request_text IS NOT NULL) = (chief_session_id IS NOT NULL));
--   ALTER TABLE public.session_routes DROP COLUMN IF EXISTS from_session, DROP COLUMN IF EXISTS from_host;
--   DELETE FROM schema_migrations WHERE version = 240;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.session_routes ADD COLUMN IF NOT EXISTS from_host TEXT;
ALTER TABLE public.session_routes ADD COLUMN IF NOT EXISTS from_session TEXT;

ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_request_check;
ALTER TABLE public.session_routes ADD CONSTRAINT session_routes_request_check
    CHECK ((request_message_id IS NOT NULL) = (chief_session_id IS NOT NULL)
       AND (from_session IS NOT NULL) = (from_host IS NOT NULL)
       AND NOT (request_message_id IS NOT NULL AND from_session IS NOT NULL)
       AND (request_text IS NOT NULL) = (request_message_id IS NOT NULL OR from_session IS NOT NULL)) NOT VALID;
ALTER TABLE public.session_routes VALIDATE CONSTRAINT session_routes_request_check;

ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_batch_is_request;
ALTER TABLE public.session_routes ADD CONSTRAINT session_routes_batch_is_request
    CHECK (batch_id IS NULL OR request_text IS NOT NULL) NOT VALID;
ALTER TABLE public.session_routes VALIDATE CONSTRAINT session_routes_batch_is_request;

ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_from_session_check;
ALTER TABLE public.session_routes ADD CONSTRAINT session_routes_from_session_check
    CHECK (from_session IS NULL OR (
        from_session ~ '^[0-9A-Za-z][0-9A-Za-z_-]{0,63}$'
        AND from_host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'
        AND agent_id IS NULL)) NOT VALID;
ALTER TABLE public.session_routes VALIDATE CONSTRAINT session_routes_from_session_check;
