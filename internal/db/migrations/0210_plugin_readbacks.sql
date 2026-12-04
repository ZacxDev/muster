-- muster 0210 — AN OFFICER ASKS ITS BOUND PLUGIN TO READ A POST BACK
-- (internal/plugins readbacks.go, internal/api plugin_readbacks.go;
-- docs/plugins.md "Read-backs: is a post live?").
--
--   plugin_readbacks   one row per officer_post_readback call: a builtin
--       officer asks the plugin bound to it whether a post is live upstream
--       (by the draft it filed, a post reference or the exact text) and which
--       account the plugin's venue session is signed in to. The plugin
--       collects it (POST /plugin/v1/readbacks/claim, leased), reads, and
--       answers found / absent / unknown (POST /plugin/v1/readbacks/{id}/
--       answer); muster puts the answer in the officer's queue as one
--       plugin.readback item, in the answer's transaction. A row the plugin
--       never answers is answered unknown by muster itself (too many
--       hand-outs, or no claim from its plugin for the request's time to
--       live; never while a lease is live), on a timer, so the officer
--       always hears back. NOTHING HERE POSTS: a read-back is a read.
--
--   owner_id is the officer's OWNER, which is the plugin's owner: the tool
--   refuses a plugin that is not its owner's and bound to that officer, and
--   the plugin routes read only rows with their own plugin_id.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class (0157's
-- shape): only the owner's principal reads or writes it. rollback/rls_off.sql
-- turns it off with the rest, and --rls-on re-applies this file (db.RLSOn),
-- so every statement is idempotent.
--
-- Must apply after its predecessor, 0209 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.pluginReadbacksMigrationVersion) at merge if main
-- moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   DROP TABLE public.plugin_readbacks;
--   DELETE FROM schema_migrations WHERE version = 210;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.plugin_readbacks (
    id             BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id       BIGINT      NOT NULL
                   DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                   REFERENCES public.users (id) ON DELETE CASCADE,
    plugin_id      BIGINT      NOT NULL REFERENCES public.plugins (id) ON DELETE CASCADE,
    officer        TEXT        NOT NULL CHECK (officer ~ '^[a-z0-9-]+:[a-z0-9-]+$'),
    instance       TEXT        NOT NULL CHECK (char_length(instance) BETWEEN 1 AND 200),
    -- What to read (venue, account, project, post_ref, text, parent_ref,
    -- draft): validated by the tool, handed to the plugin as it is.
    request        JSONB       NOT NULL,
    state          TEXT        NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'claimed', 'answered')),
    attempts       INT         NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease_until    TIMESTAMPTZ,
    -- The plugin's last read-back claim while this row was open (every claim
    -- stamps every open row of its plugin): muster gives up on the row
    -- ReadbackTTL after the later of this and created_at, so a claim never
    -- gives a row up for time (the claim stamps this before it sweeps).
    last_claim_at  TIMESTAMPTZ,
    -- The answer (status, post_ref, url, account_seen, detail, by): set once,
    -- with answered_at and the item it became.
    answer         JSONB,
    answered_at    TIMESTAMPTZ,
    answer_item_id BIGINT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((state = 'answered') = (answer IS NOT NULL AND answered_at IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS plugin_readbacks_open
    ON public.plugin_readbacks (plugin_id, id) WHERE state <> 'answered';
CREATE INDEX IF NOT EXISTS plugin_readbacks_officer_day
    ON public.plugin_readbacks (owner_id, officer, created_at);

ALTER TABLE public.plugin_readbacks ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.plugin_readbacks ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.plugin_readbacks FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.plugin_readbacks;
CREATE POLICY owner_isolation ON public.plugin_readbacks
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.plugin_readbacks TO muster_app;
