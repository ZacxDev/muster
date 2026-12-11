-- muster 0233 — A CHIEF TURN THAT FAILED ON THE MODEL'S CONTEXT WINDOW
-- (internal/chiefusage Turn.ContextOverflow; internal/api
-- chief_primary_rollover.go; docs/chief.md "Automatic primary rollover").
--
--   chief_turn_usage.context_overflow  true when the turn FAILED because its
--       request did not fit the model's context window (the provider's 400,
--       recognised by chiefusage.IsContextOverflow). Such a turn reports no
--       usage, so context_tokens cannot say the session is full; this column
--       does, and the primary rollover sweep rolls a primary whose newest turn
--       carries it. false for every other row, and for every row before this
--       migration.
--
-- Must apply after 0232 (the contiguity test refuses a gap). One new column on
-- an owned table: its row-level security covers it; not re-applied by
-- db.RLSOn. Idempotent.
--
-- ROLLBACK. An older image neither writes nor reads the column (its INSERT
-- names its columns, so the default fills this one); it may stay. To drop it:
--   ALTER TABLE chief_turn_usage DROP COLUMN IF EXISTS context_overflow;
--   DELETE FROM schema_migrations WHERE version = 233;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chief_turn_usage ADD COLUMN IF NOT EXISTS context_overflow BOOLEAN NOT NULL DEFAULT false;
