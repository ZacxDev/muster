-- muster 0197 — A TURN TYPED IN AN OPENCODE CHAT'S TERMINAL
-- (internal/agents opencode_terminal.go; cmd/ccd opencode_tui.go).
--
--   chat_messages.terminal_turn   opencode's id of the user message of a turn
--       the operator TYPED INTO the opencode TUI of a chief chat's Terminal
--       view, on that turn's user row and on the rows of its answer. muster
--       reads such turns from the chief's ccd and stores them so the chat log
--       keeps up with the Terminal; the chat draws the user row as typed in
--       the Terminal. Written by one writer (internal/api storeTerminalTurn),
--       NULL for every other row and for every row written before this
--       migration: nothing is backfilled.
--
-- 🔴 UNIQUE PER SESSION ON THE USER ROW: a turn is stored once however many
-- Terminals are open on the chat and however often they poll — the second
-- copy's INSERT ... ON CONFLICT DO NOTHING writes nothing, and the writer
-- then skips that turn's answer rows. A partial index: every other row is
-- NULL and indexes nothing.
--
-- A PLAIN CREATE INDEX, NOT CONCURRENTLY: it holds chat_messages' writes for
-- the build, and the build is short — a live deployment's chat_messages,
-- measured read-only before this shipped, held 10,855 rows (21 MB in all), and
-- the index is partial over a column every existing row has NULL. A table
-- many times that size would want CREATE INDEX CONCURRENTLY, which cannot run
-- in the migrator's per-migration transaction — so every index migration here
-- is plain (0181 says the same).
--
-- Follows 0196_plugin_threads_capability (renumbered from 0196 at merge: main
-- had two 0196 files). Must apply after 0196 (the contiguity test refuses a
-- gap). Not re-applied by db.RLSOn (it changes no policy, grant or default);
-- the column inherits the table's row-level security. Idempotent.
--
-- ROLLBACK. An image from before 0197 never writes or reads the column (its
-- inserts name their columns) and runs against this schema unchanged; the rows
-- a newer image stored stay, drawn as plain rows. To remove it:
--   DROP INDEX IF EXISTS chat_messages_terminal_turn_key;
--   ALTER TABLE chat_messages DROP COLUMN IF EXISTS terminal_turn;
--   DELETE FROM schema_migrations WHERE version = 197;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.chat_messages ADD COLUMN IF NOT EXISTS terminal_turn TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS chat_messages_terminal_turn_key
    ON public.chat_messages (session_id, terminal_turn)
    WHERE terminal_turn IS NOT NULL AND role = 'user';
