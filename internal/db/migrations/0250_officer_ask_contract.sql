-- muster 0250 — THE OFFICER ASK CONTRACT (internal/officers ask_contract.go
-- CheckAskContract; internal/api officer_ask_contract.go; docs/officers-builtin.md
-- "The ask contract").
--
--   attention_asks.contract
--       an officer's ask that met the contract: its kind (decision | opinion
--       | info), recommend + recommend_why (decision), used_for,
--       if_no_answer, on_expiry (a decision's no-answer default: one of its
--       options), option_effects (aligned to options) and, as it stood when
--       it was filed, when its officer's no-answer defaults apply
--       (default_from / default_never). The rest of the contract is in the
--       columns that already hold it: the decision line is `headline`
--       (0220), why_now is `why`->>'text' (0145), the labels are `options`,
--       the detail is `question`. NULL on every other ask — a warn-mode
--       officer's ask that broke the contract included (its problems went
--       back to the officer in its tool's answer) — and on every row written
--       before this migration: those render exactly as before.
--
--   The CHECK below backs the validator: a caller that bypasses
--   CheckAskContract cannot store a contract ask without its decision line
--   and why; a decision without 2-4 options, a recommendation that is one of
--   them, its reason and an on_expiry that is one of them; an opinion or
--   info ask without its no-answer line or with an on_expiry; an opinion
--   without used_for; effects that do not line up with the options.
--
--   officer_defs.ask_contract            'warn' (the ask is accepted, its
--       problems shown to the officer) or 'refuse' (refused).
--   officer_defs.ask_contract_warn_until when warn becomes refuse at the
--       latest: 14 days after this migration for every officer that exists,
--       14 days after its creation for a later one.
--   officer_defs.ask_contract_clean_days, ask_contract_day,
--   ask_contract_day_dirty
--       the early flip's count: consecutive days on which the officer asked
--       with no problem (officers.NextAskContractState). At 3, refuse.
--   officer_defs.ask_contract_first_shown
--       when the officer's first contract ask was filed (NULL: none yet).
--       Its no-answer defaults are SHOWN only until 14 days after it, then
--       an expired decision is settled with its on_expiry option
--       (officers.NoAnswerDefaultFrom).
--   officer_defs.apply_no_answer_default
--       the override of that rule, for a rollback: NULL (automatic, the
--       default), true (applied now), false (never applied).
--
-- Columns on existing tables; they inherit the tables' row-level security,
-- no policy changes. Must apply after 0249 (the contiguity test refuses a
-- gap). Idempotent. 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- columns — its column lists are named, never `*` — so officer asks render as
-- before and are never refused):
-- [rollback-sql]
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS contract;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS apply_no_answer_default;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_first_shown;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_day_dirty;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_day;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_clean_days;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_warn_until;
--   ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract;
--   DELETE FROM schema_migrations WHERE version = 250;
-- [/rollback-sql]

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS contract JSONB;

ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_contract_check;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_contract_check CHECK (contract IS NULL OR (
    jsonb_typeof(contract) = 'object'
    AND kind = 'ask'
    AND contract->>'kind' IN ('decision', 'opinion', 'info')
    AND btrim(headline) <> '' AND char_length(headline) <= 80
    AND coalesce(btrim(why->>'text'), '') <> ''
    AND char_length(coalesce(contract->>'if_no_answer', '')) <= 160
    AND (contract->>'kind' <> 'decision' OR (
        jsonb_array_length(options) BETWEEN 2 AND 4
        AND coalesce(contract->>'recommend', '') <> ''
        AND options ? (contract->>'recommend')
        AND coalesce(btrim(contract->>'recommend_why'), '') <> ''
        AND char_length(contract->>'recommend_why') <= 160
        AND coalesce(contract->>'on_expiry', '') <> ''
        AND options ? (contract->>'on_expiry')))
    AND (contract->>'kind' = 'decision' OR (
        contract->>'recommend' IS NULL
        AND contract->>'on_expiry' IS NULL
        AND coalesce(btrim(contract->>'if_no_answer'), '') <> ''))
    AND (contract->>'kind' <> 'opinion' OR coalesce(btrim(contract->>'used_for'), '') <> '')
    AND (contract->'option_effects' IS NULL OR (
        jsonb_typeof(contract->'option_effects') = 'array'
        AND jsonb_array_length(contract->'option_effects') = jsonb_array_length(options)))
));

ALTER TABLE public.officer_defs
    ADD COLUMN IF NOT EXISTS ask_contract TEXT NOT NULL DEFAULT 'warn'
        CONSTRAINT officer_defs_ask_contract_check CHECK (ask_contract IN ('warn', 'refuse')),
    ADD COLUMN IF NOT EXISTS ask_contract_warn_until TIMESTAMPTZ NOT NULL DEFAULT (now() + interval '14 days'),
    ADD COLUMN IF NOT EXISTS ask_contract_clean_days INTEGER NOT NULL DEFAULT 0
        CONSTRAINT officer_defs_ask_contract_clean_days_check CHECK (ask_contract_clean_days >= 0),
    ADD COLUMN IF NOT EXISTS ask_contract_day DATE,
    ADD COLUMN IF NOT EXISTS ask_contract_day_dirty BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS ask_contract_first_shown TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS apply_no_answer_default BOOLEAN;
