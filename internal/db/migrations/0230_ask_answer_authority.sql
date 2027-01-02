-- muster 0230 — A CARD THAT PROPOSES A ROUTE, MADE BY MUSTER ON THE OWNER'S
-- ANSWER (internal/api ask_answer_authority.go;
-- docs/chief.md#an-answer-that-approves-a-route).
--
--   attention_asks.proposes          the ONE route a chief's ask_owner card
--       proposes, and the option that approves it: a JSON object {approve,
--       tool, subject, subject_name, subject_where, text} — the session and
--       the text from the chief's structured arguments; the session's name,
--       its host's place and the approve label muster's own. NULL on every other ask. Written only at insert; no
--       statement updates it.
--   attention_asks.proposal_outcome  muster's ONE use of an approved proposal:
--       NULL until used, 'routing' while muster makes the route (the claim:
--       one conditional UPDATE from NULL), then 'routed:<route id>' or
--       'refused:<why>'. The delivered answer tells the chief which.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes these
-- columns): an older replica's ask_owner refuses the proposes argument, so it
-- files no proposal; an answer it records to a card a newer replica filed
-- routes nothing (the card stays a plain question, its answer delivered as
-- today). A newer replica routes only on an answer it recorded itself. Every
-- mix fails closed: at most no route, never a second one.
--
-- The columns inherit the table's row-level security; no policy changes.
-- Must apply after 0228 (the contiguity test refuses a gap). Idempotent.
--
-- ROLLBACK (after rolling the image back; an older image never reads them):
--   ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_proposes_shape,
--     DROP CONSTRAINT IF EXISTS attention_asks_proposal_outcome_shape;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS proposes, DROP COLUMN IF EXISTS proposal_outcome;
--   DELETE FROM schema_migrations WHERE version = 230;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS proposes JSONB;
ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS proposal_outcome TEXT;

-- Only an agent's own single-select owner card carries a proposal, as an object.
ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_proposes_shape;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_proposes_shape
    CHECK (proposes IS NULL OR (jsonb_typeof(proposes) = 'object' AND owner_card AND agent_id IS NOT NULL AND NOT multi));

-- An outcome only on a card with a proposal, bounded (attention.MaxProposalOutcomeRunes).
ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_proposal_outcome_shape;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_proposal_outcome_shape
    CHECK (proposal_outcome IS NULL OR (proposes IS NOT NULL AND char_length(proposal_outcome) BETWEEN 1 AND 600));
