-- muster 0229 — THE OWNER'S ANSWER TO A CARD THAT PROPOSED AN ACTION
-- (internal/api ask_answer_authority.go; docs/chief.md#an-answer-that-approves-an-action).
--
--   attention_asks.proposes        the ONE action a chief's ask_owner card
--       proposes, and the option that approves it: a JSON object {approve,
--       tool, subject?, target?, task_id?, repo?}. NULL on every other ask.
--       Written only at insert, from the chief's structured arguments; no
--       statement updates it.
--   attention_asks.answered_fresh  the answer was given on a fresh sign-in or
--       the owner's paired phone (an agent start needs one). false otherwise,
--       and on every row an older image answers.
--   agents.answer_turn_ask_id / answer_turn_message_id / answer_turn_claim /
--       answer_turn_lane / answer_turn_expires_at: set while muster delivers
--       the owner's APPROVING answer to such a card as a turn of the chief —
--       from the moment ccd accepts the text until the delivery's turn call
--       returns, whatever it returns — naming the ask, the delivered chat row,
--       the session claim the delivery holds and the ccd lane. Expires after
--       the turn budget, so a crash between set and clear cannot leave it set
--       longer than a turn could last.
--
-- 🔴 WHAT READS IT: owner_asked (ownerSayFor). With no owner-typed turn in
-- flight, a route_to_session or agent_dispatch call whose action is EXACTLY
-- the one the delivered card proposed passes; every other call is refused as
-- before. NULL is the safe value everywhere: no marker, no proposal, no
-- authority.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes these columns):
-- an older replica's delivery sets no marker and its owner_asked never reads
-- one, so a turn it delivers or a call it serves is refused exactly as today;
-- an answer an older replica records is never marked fresh, so it starts no
-- agent. Every mix fails closed. The marker is NOT the owner_turn_* marker
-- (0069) on purpose: an older image reads that as a turn the owner TYPED.
--
-- The columns inherit the tables' row-level security; no policy changes.
-- Must apply after 0228 (the contiguity test refuses a gap). Idempotent.
--
-- ROLLBACK (after rolling the image back; an older image never reads them):
--   ALTER TABLE public.agents DROP COLUMN IF EXISTS answer_turn_ask_id,
--     DROP COLUMN IF EXISTS answer_turn_message_id, DROP COLUMN IF EXISTS answer_turn_claim,
--     DROP COLUMN IF EXISTS answer_turn_lane, DROP COLUMN IF EXISTS answer_turn_expires_at;
--   ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_proposes_shape;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS proposes, DROP COLUMN IF EXISTS answered_fresh;
--   DELETE FROM schema_migrations WHERE version = 229;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS proposes JSONB;
ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS answered_fresh BOOLEAN NOT NULL DEFAULT false;

-- Only an agent's own single-select owner card carries a proposal, as an object.
ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_proposes_shape;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_proposes_shape
    CHECK (proposes IS NULL OR (jsonb_typeof(proposes) = 'object' AND owner_card AND agent_id IS NOT NULL AND NOT multi));

ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS answer_turn_ask_id BIGINT;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS answer_turn_message_id BIGINT;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS answer_turn_claim TEXT;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS answer_turn_lane TEXT;
ALTER TABLE public.agents ADD COLUMN IF NOT EXISTS answer_turn_expires_at TIMESTAMPTZ;
