-- muster 0237 — THE CHIEF'S SLOTS CARD (internal/api chief_slots_card.go;
-- docs/attention.md "The chief's slots card").
--
--   attention_asks.chief_slots   true on the ONE notice muster raises when the
--       chief's live-agent cap refuses a start (or the chief raises it with
--       chief_slots_card): a card listing the agents that hold the chief's
--       slots, each with a Stop the owner taps. false on every other ask.
--       Written only at insert; no statement updates it.
--   attention_asks.chief_slots_agents   the agents the card LISTS, in the
--       order they were added: its occupants when it was raised, and the new
--       ones each later live-cap refusal adds while it is open (the card's one
--       update). A listed agent stays listed once stopped (its row reads
--       "Stopped"); the card closes when none of them is still running. '{}'
--       on every other ask.
--
-- 🔴 ONE OPEN CARD PER OWNER: the partial unique index refuses a second open
-- card, so a burst of refused dispatches refreshes the open card (the
-- insert's conflict is the dedupe) and never stacks cards or pushes.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes the column):
-- an older image draws the card as a plain notice (its stored sentence, with
-- Dismiss) and raises none of its own. Nothing it does can stop an agent.
--
-- The column inherits the table's row-level security; no policy changes.
-- Must apply after 0236 (the contiguity test refuses a gap). Idempotent.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
-- [rollback-sql]
--   DROP INDEX IF EXISTS public.attention_asks_one_open_chief_slots;
--   ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_chief_slots_shape;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS chief_slots_agents;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS chief_slots;
--   DELETE FROM schema_migrations WHERE version = 237;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS chief_slots BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS chief_slots_agents BIGINT[] NOT NULL DEFAULT '{}';

-- Only muster's own notice is a slots card.
ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_chief_slots_shape;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_chief_slots_shape
    CHECK ((NOT chief_slots OR (system_asker AND kind = 'notice')) AND (chief_slots OR cardinality(chief_slots_agents) = 0));

CREATE UNIQUE INDEX IF NOT EXISTS attention_asks_one_open_chief_slots
    ON public.attention_asks (owner_id) WHERE chief_slots AND status = 'open';
