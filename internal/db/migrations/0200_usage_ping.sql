-- muster 0200 — THE USAGE PING'S INSTALL ID (internal/usageping;
-- docs/usage-ping.md).
--
-- One row, or none, for the whole server: the random install id muster-server
-- sends in its daily anonymous heartbeat, and when it last tried to send one.
-- No row means no heartbeat was ever attempted; the first one writes it.
--
--   singleton     always true, the primary key: a second row cannot exist.
--   install_id    16 random bytes, hex (usageping.NewInstallID): derived from
--                 nothing on the machine.
--   last_sent_at  the last attempt, NULL before the first; a restart waits
--                 until a day after it, so a server sends at most once a day.
--   created_at    when the id was made.
--
-- 🔴 NOT OWNED, like instance_branding (0105): the row is the server's, so it
-- has no owner_id and one policy, scope_all. internal/usageping reads and
-- writes it as authz.System, from a background loop; a user's principal reads
-- and writes nothing here.
--
-- rollback/rls_off.sql does not touch it and db.RLSOn does not re-apply it,
-- as for instance_branding: they turn the OWNED tables' security off and on,
-- and an image older than this migration never reads this table either way
-- (TestRLSOffAndOnRoundTrip passes with it in place). Idempotent.
--
-- Must apply after its predecessor, 0199 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   DROP TABLE IF EXISTS public.usage_ping;
--   DELETE FROM schema_migrations WHERE version = 200;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.usage_ping (
    singleton     BOOLEAN     PRIMARY KEY DEFAULT true CHECK (singleton),
    install_id    TEXT        NOT NULL CHECK (install_id ~ '^[0-9a-f]{32}$'),
    last_sent_at  TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE public.usage_ping ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.usage_ping FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS scope_all ON public.usage_ping;
CREATE POLICY scope_all ON public.usage_ping AS PERMISSIVE FOR ALL TO PUBLIC
    USING (current_setting('muster.scope', true) = 'all')
    WITH CHECK (current_setting('muster.scope', true) = 'all');

GRANT SELECT, INSERT, UPDATE ON public.usage_ping TO muster_app;
