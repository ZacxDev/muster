-- muster 0238 — A ROUTE CAN CARRY AN HQ CALL INVITE (internal/api call_invite.go;
-- docs/chief.md#pulling-a-session-into-a-call).
--
--   session_routes.call_invite_id   the HQ call invite a CALL-INVITE route
--       carries: the chief's call_invite asked muster to paste its fixed
--       call-invite prompt into one of the owner's mirrored sessions, and
--       muster checked the invite with HQ before making the route. The paste
--       re-checks it with HQ at the moment it would be made, by this id, and
--       drops the paste when HQ no longer calls it live. NULL on every other
--       route. Written only at insert; no statement updates it.
--
-- 🔴 ONLY A REQUEST ROUTE CARRIES ONE (session_routes_call_invite_check): a
-- call-invite route is a request route (request_text, request_message_id,
-- chief_session_id — 0084's shape), so its answer, deadline and hand-back are
-- a request route's. The invite CODE is never stored in this table: it
-- travels in the send-queue row's body (the paste itself) and, while the
-- owner's approval card waits, in that card's proposal (attention_asks).
--
-- 🔴 ONE ROUTE PER INVITE (session_routes_one_route_per_call_invite): an
-- invite is single-use, so a second route carrying the same owner's invite —
-- a second call_invite with it, or a card approved after it was already
-- routed — is refused (plugins.ErrCallInviteRouted, the tool's
-- invite_already_routed), whatever state the first route is in. Keyed by
-- owner: invite ids are one HQ's, and two owners may use two HQs.
--
-- The CHECK is added NOT VALID, then VALIDATEd (0186's pattern). Every
-- existing row has call_invite_id NULL (the column is new), so the check's
-- scan passes every row and the partial index's build indexes none; both
-- read session_routes, one row per route ever made.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes the column):
-- an older image sees a call-invite route as a plain request route, so its
-- delivery of the queued paste skips the HQ re-check; the paste still carries
-- the invite, which HQ itself refuses once it is no longer live.
--
-- The column inherits the table's row-level security; no policy changes.
-- Must apply after 0237 (the contiguity test refuses a gap). Idempotent.
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
-- [rollback-sql]
--   DROP INDEX IF EXISTS public.session_routes_one_route_per_call_invite;
--   ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_call_invite_check;
--   ALTER TABLE public.session_routes DROP COLUMN IF EXISTS call_invite_id;
--   DELETE FROM schema_migrations WHERE version = 238;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.session_routes ADD COLUMN IF NOT EXISTS call_invite_id BIGINT;

ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_call_invite_check;
ALTER TABLE public.session_routes ADD CONSTRAINT session_routes_call_invite_check
    CHECK (call_invite_id IS NULL OR (call_invite_id > 0 AND request_text IS NOT NULL AND batch_id IS NULL)) NOT VALID;
ALTER TABLE public.session_routes VALIDATE CONSTRAINT session_routes_call_invite_check;

CREATE UNIQUE INDEX IF NOT EXISTS session_routes_one_route_per_call_invite
    ON public.session_routes (owner_id, call_invite_id) WHERE call_invite_id IS NOT NULL;
