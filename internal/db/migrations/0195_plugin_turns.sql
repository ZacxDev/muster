-- muster 0195 — THE `turns` PLUGIN CAPABILITY: a plugin delivers a turn into
-- one of its owner's agents (docs/plugins.md "Delivering a turn to an agent").
--
--   plugins.capabilities 'turns'   the plugin may list its owner's agents that
--       can take a turn (GET /plugin/v1/agents) and deliver one turn to one of
--       them (POST /plugin/v1/agents/{id}/turns). OFF for every existing
--       token: no row is migrated. Turned on only by the owner, signed in,
--       behind a fresh sign-in (internal/plugins turnsWriter, internal/api
--       plugin_turns.go). NOT pairable: plugin_pair_requests' check is left
--       as 0167 set it. NOT a server app's: 0172's plugins_server_caps admits
--       app and tasks alone.
--   plugin_turns       one row per turn a plugin asked to deliver: whose
--       plugin, which agent, its state and why, how big. The plugin's
--       per-hour limits count these rows.
--   plugin_turn_keys   the plugin's idempotency keys a turn carries, unique
--       per (plugin, agent, key): a key is delivered to an agent at most once.
--       A turn that provably reached nothing (state 'unsent') gives its keys
--       back (the store deletes them), so the plugin can try again.
--
-- 🔴 THE TURN'S OWNER IS THE PLUGIN'S, BY THE COMPOSITE FOREIGN KEY onto
-- plugins (id, owner_id) (0015's plugins_id_owner_key, which plugin_handoffs
-- already references). The agent's owner is checked in the INSERT itself
-- (internal/plugins ReserveTurn joins agents on owner_id): a composite key
-- onto agents (id, owner_id) would depend on agents_id_owner_key, which 0006's
-- re-runnable body drops and re-creates (0014's reason).
--
-- Both tables are OWNED under forced row-level security in 0015's
-- owner_isolation shape and are NOT in 0127's team list: a team member's
-- principal reads no other member's turns.
--
-- 🔴 plugins_capabilities_known IS A WHOLE LIST (0167's warning): it lists
-- every capability, and the ROLLBACK block restores 0168's list exactly
-- (internal/db TestPluginCapabilityChecksMatchGo).
--
-- Must apply after 0194 (the contiguity test refuses a gap). 🔴 RENUMBER IT at
-- merge if another migration takes 0195 first. Idempotent.
--
-- ROLLBACK (roll the image back first; an older image does not know the
-- capability):
--   DROP TABLE IF EXISTS public.plugin_turn_keys;
--   DROP TABLE IF EXISTS public.plugin_turns;
--   UPDATE public.plugins SET revoked_at = now() WHERE capabilities = '{turns}' AND revoked_at IS NULL;
--   UPDATE public.plugins SET capabilities = '{messages}' WHERE capabilities = '{turns}';
--   UPDATE public.plugins SET capabilities = array_remove(capabilities, 'turns') WHERE 'turns' = ANY (capabilities);
--   ALTER TABLE public.plugins DROP CONSTRAINT IF EXISTS plugins_capabilities_known;
--   ALTER TABLE public.plugins ADD CONSTRAINT plugins_capabilities_known
--     CHECK (capabilities <@ ARRAY['messages', 'viewer', 'draft_checks', 'chief_extension', 'tasks', 'app']::text[]);
--   DELETE FROM schema_migrations WHERE version = 195;
-- (A plugin whose only capability was turns cannot keep an empty set,
-- plugins_capabilities_nonempty: it is revoked first, and its revoked row then
-- names messages, which a revoked token never opens.)

SET LOCAL lock_timeout = '3s';

-- Replaced only while the live CHECK does not yet admit 'turns', so a
-- re-application (or a later, wider list) is left alone.
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'plugins_capabilities_known'
                   AND conrelid = 'public.plugins'::regclass AND pg_get_constraintdef(oid) LIKE '%''turns''%') THEN
    ALTER TABLE public.plugins DROP CONSTRAINT IF EXISTS plugins_capabilities_known;
    ALTER TABLE public.plugins ADD CONSTRAINT plugins_capabilities_known
        CHECK (capabilities <@ ARRAY['messages', 'viewer', 'draft_checks', 'chief_extension', 'tasks', 'app', 'turns']::text[]);
  END IF;
END $$;

CREATE TABLE IF NOT EXISTS public.plugin_turns (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    plugin_id   BIGINT      NOT NULL,
    agent_id    BIGINT      NOT NULL REFERENCES public.agents (id) ON DELETE CASCADE,
    -- delivering: muster holds the agent's session claim and is sending it.
    -- delivered: the turn completed. unconfirmed: it may have been pasted and
    -- is never sent again. unsent: it provably reached nothing.
    state       TEXT        NOT NULL DEFAULT 'delivering'
                CHECK (state IN ('delivering', 'delivered', 'unconfirmed', 'unsent')),
    reason      TEXT        CHECK (char_length(reason) <= 200),
    bytes       INTEGER     NOT NULL CHECK (bytes BETWEEN 1 AND 16384),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    settled_at  TIMESTAMPTZ,
    CONSTRAINT plugin_turns_id_owner_key UNIQUE (id, owner_id),
    CONSTRAINT plugin_turns_plugin_owner_fkey FOREIGN KEY (plugin_id, owner_id)
        REFERENCES public.plugins (id, owner_id) ON DELETE CASCADE,
    CONSTRAINT plugin_turns_settled_shape CHECK ((settled_at IS NULL) = (state = 'delivering'))
);

CREATE INDEX IF NOT EXISTS plugin_turns_by_plugin ON public.plugin_turns (plugin_id, created_at);
CREATE INDEX IF NOT EXISTS plugin_turns_by_agent ON public.plugin_turns (plugin_id, agent_id, created_at);

CREATE TABLE IF NOT EXISTS public.plugin_turn_keys (
    turn_id     BIGINT      NOT NULL,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    plugin_id   BIGINT      NOT NULL,
    agent_id    BIGINT      NOT NULL,
    key         TEXT        NOT NULL CHECK (octet_length(key) BETWEEN 1 AND 200),
    PRIMARY KEY (plugin_id, agent_id, key),
    CONSTRAINT plugin_turn_keys_turn_owner_fkey FOREIGN KEY (turn_id, owner_id)
        REFERENCES public.plugin_turns (id, owner_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS plugin_turn_keys_by_turn ON public.plugin_turn_keys (turn_id);

ALTER TABLE public.plugin_turns ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.plugin_turn_keys ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.plugin_turns ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.plugin_turns FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.plugin_turns;
CREATE POLICY owner_isolation ON public.plugin_turns
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

ALTER TABLE public.plugin_turn_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.plugin_turn_keys FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.plugin_turn_keys;
CREATE POLICY owner_isolation ON public.plugin_turn_keys
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.plugin_turns TO muster_app;
GRANT USAGE, SELECT, UPDATE ON SEQUENCE public.plugin_turns_id_seq TO muster_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON public.plugin_turn_keys TO muster_app;
