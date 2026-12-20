-- muster 0255 — THE PUSH LOG, AND WHO SETTLED AN ASK THROUGH WHICH CHANNEL
-- (internal/push ledger.go; internal/api push_log.go; docs/push.md "What is
-- recorded").
--
--   push_log   one row per logical push muster handed to the push service
--       for one person: a new notification (type 'send'), a replacement of
--       one already shown under the same tag ('update'), or a withdrawal
--       ('withdraw'). Written by internal/api sendPush, the one caller of
--       push.Service.SendTo, BEFORE the send (so a tap can never arrive
--       ahead of its row), and settled after it with how many of the
--       owner's devices were attempted (devices) and accepted it
--       (delivered; NULL while the send is in flight or when it never
--       settled). It names the push by its tag, its event (the /account
--       switch, or 'test' / 'security' for the two pushes no switch mutes),
--       its kind (push.Kinds, the badge it is drawn with; 'resolved' for a
--       withdrawal) and, when its tag names one, the item it is about
--       (item_type, item_id: an ask, a session episode, a page, a task, ...).
--       open_key is the random marker its tap URL carries
--       (?via=push&p=<open_key>); opened_at is the FIRST time its owner's
--       signed-in session opened that URL (NULL: never opened through it).
--
-- 🔴 NO MESSAGE TEXT. Tag, event, kind, type, item reference, counts and
-- times only: never a title, a body, an option or a URL.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class: a push
-- is sent to one person (a team's push is fanned out to its members first),
-- and only that person's principal may mark it opened — the open is an
-- UPDATE under their own principal, filtered on owner and open_key. The send
-- path and the retention prune run as System, filtered by owner (internal/
-- push sys). rollback/rls_off.sql turns it off with the rest, and --rls-on
-- re-applies this file (db.RLSOn), so every statement is idempotent.
--
-- RETENTION: rows older than 90 days are deleted by the task retention pass
-- (internal/api pushLogRetention, chatRetention's horizon).
--
--   attention_asks.answered_channel   where the owner's answer came from,
--       finer than answered_via (which is unchanged): 'shade_button' (a
--       signed button on the paired phone's notification), 'app' (the paired
--       phone's app itself: a draft it drew in full, or any other device
--       answer), 'web' (a signed-in browser or the app's web view, on the ask
--       itself), 'web_shade' (a browser notification's own button: the
--       service worker's X-Muster-Push-Answer post), 'mcp'
--       (attention_answer from a mirrored session), 'in_session' (a message
--       to the asker). NULL for an answer recorded before 0255, the chief's
--       answer to a question put to it, and a team member's answer to a team
--       page card (muster_answer_team_page_card, 0165).
--   attention_asks.cancelled_by / cancel_reason   who withdrew a cancelled
--       ask: 'owner' (the owner's own door: the Asks page's Dismiss, the
--       phone's), 'asker' (attention_cancel, or the asker's own key),
--       'superseded' (the asker asked again about the same subject) or
--       'system' (muster's own sweeps and settlements); cancel_reason is the
--       code path that did it (a short identifier, never text). NULL for a
--       cancel recorded before 0255 and a team page card's
--       (muster_cancel_team_page_card, 0165).
--
-- Columns on an existing table: they inherit attention_asks' row-level
-- security and share class. An older image never reads or writes them.
--
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.pushLogMigrationVersion) at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads either):
--   DROP TABLE IF EXISTS public.push_log;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS answered_channel,
--       DROP COLUMN IF EXISTS cancelled_by, DROP COLUMN IF EXISTS cancel_reason;
--   DELETE FROM schema_migrations WHERE version = 255;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.push_log (
    id        BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id  BIGINT      NOT NULL
              DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
              REFERENCES public.users (id) ON DELETE CASCADE,
    tag       TEXT        NOT NULL CHECK (char_length(tag) BETWEEN 1 AND 200),
    event     TEXT        NOT NULL CHECK (event ~ '^[a-z_]{1,32}$'),
    kind      TEXT        NOT NULL CHECK (kind ~ '^[a-z_]{0,32}$'),
    type      TEXT        NOT NULL CHECK (type IN ('send', 'update', 'withdraw')),
    item_type TEXT        CHECK (item_type ~ '^[a-z_]{1,32}$'),
    item_id   BIGINT      CHECK (item_id > 0),
    open_key  TEXT        NOT NULL UNIQUE CHECK (open_key ~ '^[A-Za-z0-9_-]{16}$'),
    sent_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    devices   INTEGER     CHECK (devices >= 0),
    delivered INTEGER     CHECK (delivered >= 0 AND delivered <= devices),
    opened_at TIMESTAMPTZ,
    CONSTRAINT push_log_item_ref CHECK ((item_type IS NULL) = (item_id IS NULL))
);

CREATE INDEX IF NOT EXISTS push_log_owner_sent ON public.push_log (owner_id, sent_at);
CREATE INDEX IF NOT EXISTS push_log_sent ON public.push_log (sent_at);

ALTER TABLE public.push_log ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.push_log ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.push_log FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.push_log;
CREATE POLICY owner_isolation ON public.push_log
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.push_log TO muster_app;

ALTER TABLE public.attention_asks
    ADD COLUMN IF NOT EXISTS answered_channel TEXT
        CONSTRAINT attention_asks_answered_channel_known
        CHECK (answered_channel IN ('shade_button', 'app', 'web', 'web_shade', 'mcp', 'in_session')),
    ADD COLUMN IF NOT EXISTS cancelled_by TEXT
        CONSTRAINT attention_asks_cancelled_by_known
        CHECK (cancelled_by IN ('owner', 'asker', 'system', 'superseded')),
    ADD COLUMN IF NOT EXISTS cancel_reason TEXT
        CONSTRAINT attention_asks_cancel_reason_shape
        CHECK (cancel_reason ~ '^[A-Za-z0-9_.]{1,80}$');
