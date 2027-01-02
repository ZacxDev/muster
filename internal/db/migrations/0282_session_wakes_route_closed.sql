-- muster 0282 — A ROUTE_REPLY CARD WHOSE ROUTE STOPPED WAITING IS CLOSED, AND
-- ITS SESSION TOLD (internal/api stepup_route_cards.go, session_wake.go;
-- docs/attention.md "Delivery").
--
-- A route_reply call on a machine the step-up gate covers files a card and
-- runs nothing until the owner confirms it. Its route can stop waiting for an
-- answer meanwhile (its deadline passes and it goes back to the chief, it
-- fails, it is answered or settled another way), and a Confirm after that
-- could only be refused. muster now closes such a card (the route sweep, and
-- again when a Confirm arrives) and tells the session whose call raised it:
--
--   session_wakes.decision 'route_closed'   on a stepup_decided wake only:
--       the card was closed, its call never run, because its route is no
--       longer waiting. It is the ONE step-up wake that names its route
--       (route_id, never '' on it); every other step-up wake keeps route_id ''.
--       It carries no text: the call never ran, so there is no tool refusal.
--
-- Widens 0183's session_wakes_decision_check and 0273's session_wakes_subject
-- in place (same names). 🔴 The subject CHECK is 0273's, restated whole with
-- route_closed added: 0202's step-up refusal-text clause and 0273's
-- change_outcome are kept as they are. Every statement is idempotent.
--
-- 🔴 db.RLSOn (--rls-on) RE-APPLIES 0273, whose body restates the subject CHECK
-- without route_closed and would fail on a route_closed wake already stored: on
-- a schema that recorded this file it re-applies 0273 with this widening in it
-- (db.sessionWakesRouteClosedMigrationVersion, rlsOnSQL).
--
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.sessionWakesRouteClosedMigrationVersion) at merge if
-- main moved.
--
-- ROLLBACK. 🔴 SETTLE THE NEW WAKES FIRST: an older image's renderWake has no
-- case for route_closed and would paste an empty line. Before the older image
-- starts:
--   UPDATE public.send_queue SET state = 'cancelled', finished_at = now(),
--       detail = 'cancelled: session wakes rolled back', held_until = NULL, hold_token = NULL
--     WHERE state = 'queued' AND session_wake_id IN (SELECT id FROM public.session_wakes WHERE decision = 'route_closed');
--   DELETE FROM public.session_wakes WHERE decision = 'route_closed';
-- Then restore 0183's decision CHECK (its session_wakes_decision_check
-- statements) and 0273's subject CHECK (re-run its session_wakes_subject
-- statements; NOT 0202's, which would drop 0273's change_outcome), and
--   DELETE FROM schema_migrations WHERE version = 282;
-- The cards themselves are attention asks answered with a line of their own
-- ("Closed: route … is no longer waiting …"), which an older image reads and
-- draws like any answered step-up card.

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_decision_check;
ALTER TABLE public.session_wakes ADD CONSTRAINT session_wakes_decision_check CHECK (decision IN ('', 'approved', 'rejected',
    'sent', 'failed', 'unconfirmed', 'confirmed', 'confirmed_failed', 'refused', 'dismissed', 'settled_approved', 'settled_rejected',
    'plugin_refused', 'route_closed'));

ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_subject;
ALTER TABLE public.session_wakes ADD CONSTRAINT session_wakes_subject CHECK (
    (kind IN ('ask_answered', 'ask_dismissed') AND ask_id IS NOT NULL AND draft_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND officer_item_id IS NULL)
    OR (kind IN ('draft_decided', 'draft_outcome') AND draft_id IS NOT NULL AND ask_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND decision NOT IN ('', 'plugin_refused', 'route_closed') AND officer_item_id IS NULL)
    OR (kind = 'page_own_response' AND page_id IS NOT NULL AND response_id IS NOT NULL AND ask_id IS NULL AND draft_id IS NULL
        AND officer_item_id IS NULL)
    OR (kind = 'page_responses' AND page_id IS NOT NULL AND response_id IS NULL AND ask_id IS NULL AND draft_id IS NULL
        AND response_count >= 1 AND officer_item_id IS NULL)
    OR (kind = 'officer_draft_decided' AND draft_id IS NOT NULL AND officer_item_id IS NOT NULL AND ask_id IS NULL
        AND page_id IS NULL AND response_id IS NULL AND decision IN ('approved', 'rejected', 'plugin_refused') AND route_id = ''
        AND component = '')
    OR (kind = 'officer_draft_outcome' AND draft_id IS NOT NULL AND officer_item_id IS NOT NULL AND ask_id IS NULL
        AND page_id IS NULL AND response_id IS NULL AND decision IN ('sent', 'failed', 'unconfirmed') AND route_id = ''
        AND component = '' AND operator_text = '' AND response_count >= 1)
    OR (kind = 'stepup_decided' AND ask_id IS NOT NULL AND draft_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND officer_item_id IS NULL AND decision IN ('confirmed', 'confirmed_failed', 'refused', 'dismissed', 'settled_approved', 'settled_rejected', 'route_closed')
        AND component <> '' AND (route_id = '') = (decision <> 'route_closed')
        AND (operator_text = '' OR (decision = 'confirmed_failed' AND char_length(operator_text) <= 300
            AND strpos(operator_text, chr(10)) = 0 AND strpos(operator_text, chr(13)) = 0)))
    OR (kind = 'page_feedback' AND page_id IS NOT NULL AND response_id IS NOT NULL AND ask_id IS NULL AND draft_id IS NULL
        AND officer_item_id IS NULL AND decision = '' AND component = '' AND route_id = '' AND response_count >= 1
        AND operator_text <> '')
    -- How a change the session asked to land ended (0273): the outcome's word
    -- and the pull request's number, and nobody's text.
    OR (kind = 'change_outcome' AND ask_id IS NULL AND draft_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND officer_item_id IS NULL AND decision = '' AND component <> '' AND route_id = '' AND response_count >= 1
        AND operator_text = ''));
