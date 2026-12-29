-- muster 0267 — EVERY MIRRORED SESSION MAY USE EVERY MIRROR DOOR TOOL
-- (docs/design/codex-first-class.md, "One tool set"; 0266 did the asker's side).
--
-- opencode and Codex sessions are now offered the operator's tools too, so a
-- decision can come from a session of any runtime. Four CHECKs still held the
-- deciding, asking or sending session to a Claude Code session id. Each takes any
-- session key now, spelled as mirror.SessionKeyPattern is
--
--   ^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$
--
--   attention_asks_answered_via_check (answered_via_session; last written by 0092);
--   connector_grants_decided_via_check (decided_via_session; 0043);
--   officer_items_requested_session_shape (requested_session; 0178);
--   session_routes_from_session_check (from_session; 0240).
--
-- Every other term of each is unchanged. Constraints only, each a superset of the
-- one it replaces, added NOT VALID and then VALIDATEd (0186's pattern). ⚠ The
-- runner applies a migration in ONE transaction, so the ALTERs hold ACCESS
-- EXCLUSIVE on these tables until it commits; every existing row passes.
-- lock_timeout makes it give up rather than queue behind a long reader.
--
-- Must apply after its predecessor (the contiguity test refuses a gap). It may
-- need renumbering at merge. Not re-applied by db.RLSOn (it changes no policy,
-- grant or default), which re-applies 0043 with this file's pattern in it
-- (rlsOnSQL, internal/db/rollback.go: renumber the constant there with the file).
-- Idempotent.
--
-- ROLLBACK. An image from before this migration runs unchanged over it: it never
-- writes such a value. To narrow the CHECKs again, first delete or re-key the rows
-- that hold an "opencode:…" or "codex:…" session in these columns, then re-add
-- each constraint as its last writer above spells it, and
--   DELETE FROM schema_migrations WHERE version = 267;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_answered_via_check;
ALTER TABLE public.attention_asks
    ADD CONSTRAINT attention_asks_answered_via_check CHECK (
        (answered_via IS NULL AND answered_via_host IS NULL AND answered_via_session IS NULL)
        -- 🔴 EVERY TERM IS NULL-SAFE (0034's note): the IS NOT NULLs make each
        -- term TRUE or FALSE, never NULL.
        OR (answered_via IS NOT NULL AND answered_via IN ('browser', 'device')
            AND status = 'answered'
            AND answered_via_host IS NULL AND answered_via_session IS NULL)
        OR (answered_via IS NOT NULL AND answered_via = 'mcp'
            AND status = 'answered'
            AND answered_via_host IS NOT NULL AND answered_via_session IS NOT NULL
            AND answered_via_host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'
            AND answered_via_session ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$'
            -- Never an ask raised on the answering host (any of its sessions).
            AND mirror_host IS DISTINCT FROM answered_via_host)) NOT VALID;
ALTER TABLE public.attention_asks VALIDATE CONSTRAINT attention_asks_answered_via_check;

ALTER TABLE public.connector_grants DROP CONSTRAINT IF EXISTS connector_grants_decided_via_check;
ALTER TABLE public.connector_grants
    ADD CONSTRAINT connector_grants_decided_via_check CHECK (
        (decided_via IS NULL AND decided_via_host IS NULL AND decided_via_session IS NULL
            AND standing_grant_id IS NULL)
        -- 🔴 EVERY TERM IS NULL-SAFE (see 0035): a CHECK passes on NULL.
        OR (decided_via IS NOT NULL AND decided_via = 'mcp'
            AND status IN ('approved', 'denied')
            AND decided_via_host IS NOT NULL AND decided_via_session IS NOT NULL
            AND decided_via_host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'
            AND decided_via_session ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$'
            AND standing_grant_id IS NULL)
        OR (decided_via IS NOT NULL AND decided_via = 'standing'
            AND status = 'approved'
            AND standing_grant_id IS NOT NULL
            AND decided_via_host IS NULL AND decided_via_session IS NULL)) NOT VALID;
ALTER TABLE public.connector_grants VALIDATE CONSTRAINT connector_grants_decided_via_check;

ALTER TABLE public.officer_items DROP CONSTRAINT IF EXISTS officer_items_requested_session_shape;
ALTER TABLE public.officer_items ADD CONSTRAINT officer_items_requested_session_shape CHECK (
    (requested_host = '' AND requested_session = '')
    OR (requested_host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'
        AND requested_session ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$')) NOT VALID;
ALTER TABLE public.officer_items VALIDATE CONSTRAINT officer_items_requested_session_shape;

ALTER TABLE public.session_routes DROP CONSTRAINT IF EXISTS session_routes_from_session_check;
ALTER TABLE public.session_routes ADD CONSTRAINT session_routes_from_session_check
    CHECK (from_session IS NULL OR (
        from_session ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$'
        AND from_host ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'
        AND agent_id IS NULL)) NOT VALID;
ALTER TABLE public.session_routes VALIDATE CONSTRAINT session_routes_from_session_check;
