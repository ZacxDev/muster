-- muster 0222 — "LET SESSIONS ANSWER ROUTED REQUESTS WITHOUT CONFIRMING"
-- (docs/sending-and-step-up.md, docs/mirroring.md; internal/notifypref).
--
--   notify_preferences.route_reply_no_confirm   each owner's own switch, on
--       Account: ON, a route_reply from the very session (and host) the chief
--       routed a request to files NO step-up card when its answer stays
--       inside muster — the chief's chat (a request or a one-way route) or a
--       comment on a task that is not a reference (internal/api host_stepup.go
--       routeReplySpared) — even on a machine the step-up gate covers. Every
--       skip writes an audit_log row (stepup.route_reply_auto_confirmed).
--       OFF, such a reply is carded as before.
--   session_routes.answered_unconfirmed   set with an answer that switch let
--       through without a card (plugins.Route.AnsweredUnconfirmed). A task
--       route's relay reads it: if the task became a REFERENCE (synced from a
--       tracker) after the gate looked, the answer is kept on the task in muster
--       only and the owner gets a card to send it upstream — it is never queued
--       upstream unconfirmed. false for every existing route.
--
-- 🔴 ON FOR EVERY OWNER, NEW AND EXISTING: NOT NULL DEFAULT true, so an
-- existing row reads true once this applies, and a person with NO row reads on
-- in the code (notifypref.PG.RouteReplyNoConfirm). (The operator's decision:
-- on by default.) 🔴 A TEAM OWNER ALWAYS READS OFF, whatever is stored:
-- nobody signs in as a team to turn it off.
--
-- A new column on 0094's owned table: its forced owner_isolation policy
-- covers it, and rollback/rls_off.sql + --rls-on re-apply 0094 unchanged.
-- Must apply after its predecessor, 0221 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and its test's version constant) at merge if main moved.
-- Idempotent.
--
-- Inert without its code: an older image reads no such column, and cards
-- every such reply as before.
--
-- ROLLBACK (after rolling the image back: an older image never reads it):
--   ALTER TABLE public.notify_preferences DROP COLUMN IF EXISTS route_reply_no_confirm;
--   ALTER TABLE public.session_routes DROP COLUMN IF EXISTS answered_unconfirmed;
--   DELETE FROM schema_migrations WHERE version = 222;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.notify_preferences
    ADD COLUMN IF NOT EXISTS route_reply_no_confirm BOOLEAN NOT NULL DEFAULT true;

ALTER TABLE public.session_routes
    ADD COLUMN IF NOT EXISTS answered_unconfirmed BOOLEAN NOT NULL DEFAULT false;
