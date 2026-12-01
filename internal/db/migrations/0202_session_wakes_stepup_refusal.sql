-- muster 0202 — A CONFIRMED STEP-UP CALL THE TOOL REFUSED TELLS ITS SESSION
-- WHY (internal/api host_stepup.go, session_wake_requests.go, session_wake.go;
-- docs/attention.md "Delivery").
--
-- 0178's stepup_decided wake carries no text: a session whose call the owner
-- confirmed on their phone, and which the tool then refused, was told only
-- that it was refused and to "read why with the list tools", which no list
-- tool shows. It retried blind, and each retry cost the owner another phone
-- confirmation.
--
--   session_wakes.operator_text on a stepup_decided wake   allowed ONLY when
--       the decision is confirmed_failed: the TOOL's refusal (the "error" of
--       its JSON result), one line of at most 300 characters, written only
--       for a tool whose refusals are muster's own words
--       (internal/api stepUpRefusalRelayed). Never the tool's output on
--       success, never the call's arguments. Fenced as untrusted on the line
--       and never treated as the owner's words (no sign-in is asked for it).
--
-- Widens 0191's session_wakes_subject CHECK in place (same name) for that one
-- kind; every other kind's shape is 0191's, restated. Every statement is
-- idempotent. --rls-on re-applies 0177's body (db.RLSOn), whose CHECKs are
-- inline in its CREATE TABLE IF NOT EXISTS, so it never narrows this again.
--
-- Must apply after its predecessor, 0201 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK. An older image renders a confirmed_failed wake without reading its
-- text, so no wake has to be settled first; only the text must go, or 0191's
-- CHECK refuses the rows. Before the older image starts:
--   UPDATE public.session_wakes SET operator_text = '' WHERE kind = 'stepup_decided' AND operator_text <> '';
-- Then restore 0191's subject CHECK (re-run the session_wakes_subject
-- statements of 0191_page_feedback.sql), and
--   DELETE FROM schema_migrations WHERE version = 202;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_subject;
ALTER TABLE public.session_wakes ADD CONSTRAINT session_wakes_subject CHECK (
    (kind IN ('ask_answered', 'ask_dismissed') AND ask_id IS NOT NULL AND draft_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND officer_item_id IS NULL)
    OR (kind IN ('draft_decided', 'draft_outcome') AND draft_id IS NOT NULL AND ask_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND decision NOT IN ('', 'plugin_refused') AND officer_item_id IS NULL)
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
    -- A step-up card: the card, the tool's name, and — only for a confirmed
    -- call the tool refused (0202) — the tool's one-line refusal.
    OR (kind = 'stepup_decided' AND ask_id IS NOT NULL AND draft_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND officer_item_id IS NULL AND decision IN ('confirmed', 'confirmed_failed', 'refused', 'dismissed', 'settled_approved', 'settled_rejected')
        AND component <> '' AND route_id = ''
        AND (operator_text = '' OR (decision = 'confirmed_failed' AND char_length(operator_text) <= 300
            AND strpos(operator_text, chr(10)) = 0 AND strpos(operator_text, chr(13)) = 0)))
    OR (kind = 'page_feedback' AND page_id IS NOT NULL AND response_id IS NOT NULL AND ask_id IS NULL AND draft_id IS NULL
        AND officer_item_id IS NULL AND decision = '' AND component = '' AND route_id = '' AND response_count >= 1
        AND operator_text <> ''));
