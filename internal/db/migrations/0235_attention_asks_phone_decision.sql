-- muster 0235 — A PHONE DECISION CARD: an ask whose options DO the decision
-- (internal/api phone_decisions.go; docs/push.md "Buttons on the phone").
--
--   attention_asks.phone_decision   the one decision a card's options take,
--       bound to what its notification showed: a JSON object {kind, subject,
--       officer, verbs, body_sha256, media_sha256, batch_sha256, approve,
--       agent} — muster's own, from the draft, the batch or the officer it is
--       filed for. NULL on every other ask. Written only at insert; no
--       statement updates it.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes the column):
-- an older replica answers such a card as a plain question — the answer is
-- recorded and nothing is decided; the draft, the batch or the officer stays
-- waiting on its own card. Every mix fails closed: at most no decision, never
-- a second one.
--
-- The column inherits the table's row-level security; no policy changes.
-- Must apply after 0234 (the contiguity test refuses a gap). Idempotent.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_phone_decision_shape;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS phone_decision;
--   DELETE FROM schema_migrations WHERE version = 235;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS phone_decision JSONB;

-- Only muster's own single-select question carries one, as an object.
ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_phone_decision_shape;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_phone_decision_shape
    CHECK (phone_decision IS NULL OR (jsonb_typeof(phone_decision) = 'object' AND system_asker AND NOT multi AND NOT owner_card));
