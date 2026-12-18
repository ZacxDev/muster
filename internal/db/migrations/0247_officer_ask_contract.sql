-- muster 0247 — THE OFFICER ASK CONTRACT (internal/officers ask_contract.go
-- CheckAskContract; internal/api officer_ask_contract.go; docs/officers-builtin.md
-- "The ask contract").
--
--   attention_asks.contract
--       an officer's ask that met the contract (contract version 1): its kind
--       (decision | opinion | info), recommend + recommend_why (decision),
--       used_for, if_no_answer, on_expiry and option_effects (aligned to
--       options). The rest of the contract is in the columns that already hold
--       it: the decision line is `headline` (0220), why_now is `why`->>'text'
--       (0145), the labels are `options`, the detail is `question`. NULL on
--       every other ask and every row written before this migration: those
--       render exactly as before.
--   attention_asks.contract_violations
--       a WARN-mode officer's ask that broke the contract and was accepted:
--       the problems found, [{code, field, message}]. NULL otherwise.
--
--   The CHECKs below back the validator: a caller that bypasses
--   CheckAskContract cannot store a version-1 ask without its decision line,
--   why, no-answer line and (decision) a recommendation that is one of its
--   options, nor effects that do not line up with its options.
--
--   officer_defs.ask_contract            'warn' (the ask is accepted and its
--       problems recorded and shown to the officer) or 'refuse' (refused).
--   officer_defs.ask_contract_warn_until when warn becomes refuse at the
--       latest: 14 days after this migration for every officer that exists,
--       14 days after its creation for a later one.
--   officer_defs.ask_contract_clean_days, ask_contract_day,
--   ask_contract_day_dirty
--       the early flip's count: consecutive days on which the officer asked
--       with no problem (officers.NextAskContractState). At 3, refuse.
--   officer_defs.apply_no_answer_default
--       THE NO-ANSWER POLICY SWITCH (default off): on, an expired decision
--       ask whose on_expiry names an option (or drop) is settled with it;
--       off, it comes back to the owner as before (with every contract field).
--
-- Columns on existing tables; they inherit the tables' row-level security,
-- no policy changes. Must apply after 0246 (the contiguity test refuses a
-- gap). Idempotent. 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- columns — its column lists are named, never `*` — so officer asks render as
-- before and are never refused):
-- [rollback-sql]
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS contract_violations;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS contract;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS apply_no_answer_default;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_day_dirty;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_day;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_clean_days;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_warn_until;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract;
--   DELETE FROM schema_migrations WHERE version = 247;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks
    ADD COLUMN IF NOT EXISTS contract JSONB,
    ADD COLUMN IF NOT EXISTS contract_violations JSONB;

ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_contract_check;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_contract_check CHECK (contract IS NULL OR (
    jsonb_typeof(contract) = 'object'
    AND kind = 'ask'
    AND contract->>'kind' IN ('decision', 'opinion', 'info')
    AND btrim(headline) <> '' AND char_length(headline) <= 80
    AND coalesce(btrim(why->>'text'), '') <> ''
    AND coalesce(btrim(contract->>'if_no_answer'), '') <> ''
    AND char_length(contract->>'if_no_answer') <= 160
    AND (contract->>'kind' <> 'decision' OR (
        jsonb_array_length(options) BETWEEN 2 AND 4
        AND coalesce(contract->>'recommend', '') <> ''
        AND options ? (contract->>'recommend')
        AND coalesce(btrim(contract->>'recommend_why'), '') <> ''
        AND char_length(contract->>'recommend_why') <= 160))
    AND (contract->>'kind' = 'decision' OR contract->>'recommend' IS NULL)
    AND (contract->>'kind' <> 'opinion' OR coalesce(btrim(contract->>'used_for'), '') <> '')
    AND (contract->'option_effects' IS NULL OR (
        jsonb_typeof(contract->'option_effects') = 'array'
        AND jsonb_array_length(contract->'option_effects') = jsonb_array_length(options)))
));

ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_contract_violations_check;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_contract_violations_check CHECK (
    contract_violations IS NULL OR (jsonb_typeof(contract_violations) = 'array' AND contract IS NULL));

ALTER TABLE public.officer_defs
    ADD COLUMN IF NOT EXISTS ask_contract TEXT NOT NULL DEFAULT 'warn'
        CONSTRAINT officer_defs_ask_contract_check CHECK (ask_contract IN ('warn', 'refuse')),
    ADD COLUMN IF NOT EXISTS ask_contract_warn_until TIMESTAMPTZ NOT NULL DEFAULT (now() + interval '14 days'),
    ADD COLUMN IF NOT EXISTS ask_contract_clean_days INTEGER NOT NULL DEFAULT 0
        CONSTRAINT officer_defs_ask_contract_clean_days_check CHECK (ask_contract_clean_days >= 0),
    ADD COLUMN IF NOT EXISTS ask_contract_day DATE,
    ADD COLUMN IF NOT EXISTS ask_contract_day_dirty BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS apply_no_answer_default BOOLEAN NOT NULL DEFAULT false;
