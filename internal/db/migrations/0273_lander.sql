-- muster 0273 — THE LANDER (internal/lander, internal/api lander*.go;
-- docs/lander.md, docs/design/lander.md).
--
--   lander_state    one row per owner: who leads (holder, epoch, lease_until),
--       the owner's switch (mode, '' for "as configured"), the last commit of
--       main it accounted for, the protecting rule as found and as confirmed,
--       the scoreboard's page and the last week it was written for.
--   lander_changes  one row per request to land one pull request at one exact
--       commit. At most one live request per pull request
--       (lander_changes_one_live).
--   lander_batches  one to three changes merged onto main and tested together.
--       At most ONE that has not ended (lander_batches_one_active): the queue
--       is serial, whatever a restart or a second replica does.
--       move_sent_at is written before main is moved: a batch without it never
--       landed.
--   lander_records  one hold, refusal or blocked review, made about one pull
--       request. Open until its owner clears it.
--   lander_matches  that a record reaches a pull request, and how. Never
--       deleted: a later push does not take a pull request out of a record.
--       The rule that writes and reads both is internal/lander/records.go's.
--   lander_reviews  one vendor's verdict on one change. A running one is held
--       by a lease whose secret is stored hashed.
--   lander_events   what the owner is told and the scoreboard counts, once per
--       key.
--
--   session_wakes.kind 'change_outcome'  the session that asked is told how its
--       change ended: component is the outcome's word and response_count the
--       pull request's number. No text of anyone's: it reads the reason with
--       land_status.
--
-- Widens 0191's session_wakes_kind_check and 0202's session_wakes_subject in
-- place (same names) for that one kind; every other kind's shape is restated.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, personal (a team has no
-- Lander). rollback/rls_off.sql turns it off with the rest, and --rls-on
-- re-applies this file (db.RLSOn), so every statement is idempotent.
--
-- Must apply after its predecessor (the contiguity test refuses a gap):
-- 🔴 RENUMBER IT (and db.landerMigrationVersion) at merge if main moved.
--
-- ROLLBACK. An older image reads none of the tables, but cannot read the wakes:
--   UPDATE public.send_queue SET state = 'cancelled', finished_at = now(), detail = 'cancelled: the Lander was removed'
--     WHERE state = 'queued' AND session_wake_id IN (SELECT id FROM public.session_wakes WHERE kind = 'change_outcome');
--   DELETE FROM public.session_wakes WHERE kind = 'change_outcome';
-- Then roll the image back, restore 0191's session_wakes_kind_check and 0202's
-- session_wakes_subject (re-run those statements of the two files), and
--   DROP TABLE public.lander_reviews, public.lander_matches, public.lander_records, public.lander_changes, public.lander_batches, public.lander_events, public.lander_state;
--   DELETE FROM schema_migrations WHERE version = 273;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.lander_state (
    id            BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id      BIGINT      NOT NULL
                  DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                  REFERENCES public.users (id) ON DELETE CASCADE,
    holder        TEXT        NOT NULL DEFAULT '' CHECK (char_length(holder) <= 200),
    epoch         BIGINT      NOT NULL DEFAULT 0 CHECK (epoch >= 0),
    lease_until   TIMESTAMPTZ,
    mode          TEXT        NOT NULL DEFAULT '' CHECK (mode IN ('', 'off', 'shadow', 'on')),
    first_on_at   TIMESTAMPTZ,
    main_sha      TEXT        NOT NULL DEFAULT '' CHECK (main_sha ~ '^([0-9a-f]{40})?$'),
    watched_at    TIMESTAMPTZ,
    rule_pin      TEXT        NOT NULL DEFAULT '' CHECK (char_length(rule_pin) <= 64),
    rule_now      TEXT        NOT NULL DEFAULT '' CHECK (char_length(rule_now) <= 64),
    rule_why      TEXT        NOT NULL DEFAULT '' CHECK (char_length(rule_why) <= 500),
    rule_hidden   BOOLEAN     NOT NULL DEFAULT false,
    rule_since    TIMESTAMPTZ,
    rule_read_at  TIMESTAMPTZ,
    -- what cannot be read on GitHub, since when, and whether the owner knows
    unread        JSONB       NOT NULL DEFAULT '{}',
    page_id       BIGINT      CHECK (page_id > 0),
    week_done     TIMESTAMPTZ,
    publish_now   BOOLEAN     NOT NULL DEFAULT false,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT lander_state_one UNIQUE (owner_id)
);

CREATE TABLE IF NOT EXISTS public.lander_batches (
    id            BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id      BIGINT      NOT NULL
                  DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                  REFERENCES public.users (id) ON DELETE CASCADE,
    state         TEXT        NOT NULL CHECK (state IN ('building', 'testing', 'landing', 'landed', 'would_land', 'red', 'dropped')),
    mode          TEXT        NOT NULL CHECK (mode IN ('shadow', 'on')),
    base_sha      TEXT        NOT NULL CHECK (base_sha ~ '^[0-9a-f]{40}$'),
    head_sha      TEXT        NOT NULL DEFAULT '' CHECK (head_sha ~ '^([0-9a-f]{40})?$'),
    size          INTEGER     NOT NULL DEFAULT 0 CHECK (size BETWEEN 0 AND 3),
    half_of       TEXT        NOT NULL DEFAULT '' CHECK (char_length(half_of) <= 40),
    run_id        BIGINT      NOT NULL DEFAULT 0,
    run_url       TEXT        NOT NULL DEFAULT '' CHECK (char_length(run_url) <= 500),
    rerun_at      TIMESTAMPTZ,
    rerun_asked   BOOLEAN     NOT NULL DEFAULT false,
    errors        INTEGER     NOT NULL DEFAULT 0 CHECK (errors >= 0),
    -- the unguessable end of its branches' names
    nonce         TEXT        NOT NULL CHECK (char_length(nonce) BETWEEN 1 AND 64),
    suspects      TEXT[]      NOT NULL DEFAULT '{}',
    flaky         TEXT[]      NOT NULL DEFAULT '{}',
    detail        TEXT        NOT NULL DEFAULT '' CHECK (char_length(detail) <= 2000),
    cleaned       BOOLEAN     NOT NULL DEFAULT false,
    created_at    TIMESTAMPTZ NOT NULL,
    testing_at    TIMESTAMPTZ,
    move_sent_at  TIMESTAMPTZ,
    ended_at      TIMESTAMPTZ,
    CONSTRAINT lander_batches_owner_id UNIQUE (owner_id, id),
    CONSTRAINT lander_batches_landed_was_sent CHECK (state NOT IN ('landing', 'landed') OR move_sent_at IS NOT NULL),
    -- practice never moves main
    CONSTRAINT lander_batches_practice_never_sent CHECK (mode = 'on' OR move_sent_at IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS lander_batches_one_active
    ON public.lander_batches (owner_id) WHERE state IN ('building', 'testing', 'landing');
CREATE INDEX IF NOT EXISTS lander_batches_head ON public.lander_batches (owner_id, head_sha) WHERE move_sent_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS public.lander_changes (
    id             BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id       BIGINT      NOT NULL
                   DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                   REFERENCES public.users (id) ON DELETE CASCADE,
    pr             INTEGER     NOT NULL CHECK (pr BETWEEN 1 AND 100000),
    head_sha       TEXT        NOT NULL CHECK (head_sha ~ '^[0-9a-f]{40}$'),
    title          TEXT        NOT NULL CHECK (char_length(title) BETWEEN 1 AND 400),
    asked_by       TEXT        NOT NULL DEFAULT '' CHECK (char_length(asked_by) <= 300),
    ask_host       TEXT        NOT NULL DEFAULT '' CHECK (char_length(ask_host) <= 63),
    ask_session    TEXT        NOT NULL DEFAULT '' CHECK (char_length(ask_session) <= 200),
    state          TEXT        NOT NULL DEFAULT 'waiting'
                   CHECK (state IN ('waiting', 'in_batch', 'needs_owner', 'landed', 'would_land', 'rejected', 'moved', 'gone')),
    kind           TEXT        NOT NULL DEFAULT '' CHECK (kind IN ('', 'checks', 'review', 'conflict', 'owner', 'unclear', 'gate', 'unseen', 'size')),
    reason         TEXT        NOT NULL DEFAULT '' CHECK (char_length(reason) <= 1000),
    check_name     TEXT        NOT NULL DEFAULT '' CHECK (char_length(check_name) <= 300),
    check_url      TEXT        NOT NULL DEFAULT '' CHECK (char_length(check_url) <= 500),
    waiting_on     TEXT        NOT NULL DEFAULT '' CHECK (char_length(waiting_on) <= 500),
    -- what the work is recognised by, under this number or another: its
    -- commits ("c:"), whole diff ("d:") and branch ("b:"), and the files it
    -- changes
    tokens         TEXT[]      NOT NULL DEFAULT '{}',
    paths          TEXT[]      NOT NULL DEFAULT '{}',
    diff           TEXT        NOT NULL DEFAULT '' CHECK (char_length(diff) <= 64),
    -- a fingerprint of the lines it changes, never longer than this: what held
    -- work is recognised by in other files (internal/lander/content.go)
    content        BYTEA       CHECK (octet_length(content) <= 32768),
    -- since when it waits for the same thing, and what its asker was told of it
    -- (wait_for; that GitHub cannot be read is not another thing)
    wait_for       TEXT        NOT NULL DEFAULT '',
    wait_since     TIMESTAMPTZ NOT NULL DEFAULT now(),
    wait_told      TEXT        NOT NULL DEFAULT '' CHECK (wait_told IN ('', 'held', 'waits')),
    core           BOOLEAN     NOT NULL DEFAULT false,
    gate_files     TEXT[]      NOT NULL DEFAULT '{}',
    gate_allowed   BOOLEAN     NOT NULL DEFAULT false,
    watched_files  TEXT[]      NOT NULL DEFAULT '{}',
    unseen_allowed BOOLEAN     NOT NULL DEFAULT false,
    has_tests      BOOLEAN     NOT NULL DEFAULT false,
    files          INTEGER     NOT NULL DEFAULT 0 CHECK (files >= 0),
    blocked        BOOLEAN     NOT NULL DEFAULT false,
    round          INTEGER     NOT NULL DEFAULT 1 CHECK (round >= 1),
    owner_allowed  BOOLEAN     NOT NULL DEFAULT false,
    owner_decision TEXT        NOT NULL DEFAULT '' CHECK (owner_decision IN ('', 'allow', 'again', 'turn_down', 'allow_gate')),
    unclear        INTEGER     NOT NULL DEFAULT 0 CHECK (unclear >= 0),
    batch_id       BIGINT,
    pos            INTEGER     NOT NULL DEFAULT 0 CHECK (pos BETWEEN 0 AND 3),
    half_of        TEXT        NOT NULL DEFAULT '' CHECK (char_length(half_of) <= 40),
    merge_sha      TEXT        NOT NULL DEFAULT '' CHECK (merge_sha ~ '^([0-9a-f]{40})?$'),
    reverts_prs    INTEGER[]   NOT NULL DEFAULT '{}',
    reverts_shas   TEXT[]      NOT NULL DEFAULT '{}',
    told           TEXT        NOT NULL DEFAULT '' CHECK (char_length(told) <= 40),
    asked_at       TIMESTAMPTZ NOT NULL,
    ended_at       TIMESTAMPTZ,
    CONSTRAINT lander_changes_owner_id UNIQUE (owner_id, id),
    CONSTRAINT lander_changes_batch_fkey FOREIGN KEY (owner_id, batch_id)
        REFERENCES public.lander_batches (owner_id, id),
    CONSTRAINT lander_changes_in_a_batch CHECK (state <> 'in_batch' OR batch_id IS NOT NULL),
    CONSTRAINT lander_changes_ended CHECK ((ended_at IS NULL) = (state IN ('waiting', 'in_batch', 'needs_owner')))
);
CREATE UNIQUE INDEX IF NOT EXISTS lander_changes_one_live
    ON public.lander_changes (owner_id, pr) WHERE state IN ('waiting', 'in_batch', 'needs_owner');
CREATE INDEX IF NOT EXISTS lander_changes_ended_at ON public.lander_changes (owner_id, ended_at DESC);

CREATE TABLE IF NOT EXISTS public.lander_records (
    id           BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id     BIGINT      NOT NULL
                 DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                 REFERENCES public.users (id) ON DELETE CASCADE,
    kind         TEXT        NOT NULL CHECK (kind IN ('hold', 'refusal', 'review')),
    pr           INTEGER     NOT NULL CHECK (pr BETWEEN 1 AND 100000),
    title        TEXT        NOT NULL CHECK (char_length(title) BETWEEN 1 AND 300),
    -- who made it: the owner on their page, a token, a comment on GitHub, a
    -- comment deleted there unread, or the reviewers
    made_by      TEXT        NOT NULL CHECK (made_by IN ('owner', 'token', 'comment', 'deleted', 'reviewers')),
    -- the comment on GitHub, or its deletion: each makes one record, once
    comment      TEXT        NOT NULL DEFAULT '' CHECK (char_length(comment) <= 300),
    comment_gone BOOLEAN     NOT NULL DEFAULT false,
    at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    cleared_at   TIMESTAMPTZ,
    CONSTRAINT lander_records_owner_id UNIQUE (owner_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS lander_records_one_per_comment
    ON public.lander_records (owner_id, comment) WHERE comment <> '';

CREATE TABLE IF NOT EXISTS public.lander_matches (
    id           BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id     BIGINT      NOT NULL
                 DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                 REFERENCES public.users (id) ON DELETE CASCADE,
    record_id    BIGINT      NOT NULL,
    pr           INTEGER     NOT NULL CHECK (pr BETWEEN 1 AND 100000),
    how          TEXT        NOT NULL CHECK (how IN ('origin', 'commit', 'diff', 'branch', 'files', 'text')),
    at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- the owner let ONE request of this pull request go from this record: the
    -- one at exactly this commit with exactly this diff. (For a counted review:
    -- that the owner answered it.)
    freed_at     TIMESTAMPTZ,
    freed_head   TEXT        NOT NULL DEFAULT '' CHECK (char_length(freed_head) <= 64),
    freed_diff   TEXT        NOT NULL DEFAULT '' CHECK (char_length(freed_diff) <= 64),
    CONSTRAINT lander_matches_one UNIQUE (owner_id, record_id, pr),
    CONSTRAINT lander_matches_record_fkey FOREIGN KEY (owner_id, record_id)
        REFERENCES public.lander_records (owner_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS public.lander_reviews (
    id           BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id     BIGINT      NOT NULL
                 DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                 REFERENCES public.users (id) ON DELETE CASCADE,
    change_id    BIGINT      NOT NULL,
    vendor       TEXT        NOT NULL CHECK (vendor IN ('claude', 'codex')),
    head_sha     TEXT        NOT NULL CHECK (head_sha ~ '^[0-9a-f]{40}$'),
    state        TEXT        NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'approve', 'block')),
    attempts     INTEGER     NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    retry_at     TIMESTAMPTZ,
    lease_sha256 TEXT        NOT NULL DEFAULT '' CHECK (lease_sha256 ~ '^([0-9a-f]{64})?$'),
    lease_until  TIMESTAMPTZ,
    summary      TEXT        NOT NULL DEFAULT '' CHECK (char_length(summary) <= 5000),
    findings     JSONB       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(findings) = 'array'),
    error        TEXT        NOT NULL DEFAULT '' CHECK (char_length(error) <= 1000),
    queued_at    TIMESTAMPTZ NOT NULL,
    done_at      TIMESTAMPTZ,
    CONSTRAINT lander_reviews_one_per_vendor UNIQUE (owner_id, change_id, vendor),
    CONSTRAINT lander_reviews_change_fkey FOREIGN KEY (owner_id, change_id)
        REFERENCES public.lander_changes (owner_id, id) ON DELETE CASCADE,
    CONSTRAINT lander_reviews_running_has_lease CHECK (state <> 'running' OR (lease_sha256 <> '' AND lease_until IS NOT NULL)),
    CONSTRAINT lander_reviews_decided CHECK ((state IN ('approve', 'block')) = (done_at IS NOT NULL))
);

CREATE TABLE IF NOT EXISTS public.lander_events (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id) ON DELETE CASCADE,
    kind        TEXT        NOT NULL CHECK (kind IN ('direct', 'rule', 'refused', 'mode', 'review', 'owner', 'rerun', 'hold', 'let', 'health', 'wait')),
    key         TEXT        NOT NULL CHECK (char_length(key) BETWEEN 1 AND 200),
    text        TEXT        NOT NULL DEFAULT '' CHECK (char_length(text) <= 2000),
    count       INTEGER     NOT NULL DEFAULT 1 CHECK (count >= 0),
    reverts     TEXT[]      NOT NULL DEFAULT '{}',
    detail      TEXT        NOT NULL DEFAULT '' CHECK (char_length(detail) <= 2000),
    tell        BOOLEAN     NOT NULL DEFAULT false,
    told_at     TIMESTAMPTZ,
    at          TIMESTAMPTZ NOT NULL,
    CONSTRAINT lander_events_once UNIQUE (owner_id, key)
);

-- Stated again outside CREATE TABLE so re-applying this body (db.RLSOn, after
-- the rls_off rollback set it to 1) restores the principal default.
ALTER TABLE public.lander_state   ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.lander_batches ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.lander_changes ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.lander_records ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.lander_matches ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.lander_reviews ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;
ALTER TABLE public.lander_events  ALTER COLUMN owner_id SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

DO $rls$
DECLARE t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['lander_state', 'lander_batches', 'lander_changes', 'lander_records', 'lander_matches', 'lander_reviews', 'lander_events'] LOOP
        EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format('DROP POLICY IF EXISTS owner_isolation ON public.%I', t);
        EXECUTE format($p$CREATE POLICY owner_isolation ON public.%I
            AS PERMISSIVE FOR ALL TO PUBLIC
            USING (
                owner_id = nullif(current_setting('muster.uid', true), '')::bigint
                OR current_setting('muster.scope', true) = 'all'
            )
            WITH CHECK (
                owner_id = nullif(current_setting('muster.uid', true), '')::bigint
                OR current_setting('muster.scope', true) = 'all'
            )$p$, t);
        EXECUTE format('GRANT SELECT, INSERT, UPDATE ON public.%I TO muster_app', t);
        EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE public.%I TO muster_app', t || '_id_seq');
    END LOOP;
END
$rls$;

ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_kind_check;
ALTER TABLE public.session_wakes ADD CONSTRAINT session_wakes_kind_check CHECK (kind IN ('ask_answered', 'ask_dismissed',
    'draft_decided', 'draft_outcome', 'page_own_response', 'page_responses',
    'officer_draft_decided', 'officer_draft_outcome', 'stepup_decided', 'page_feedback', 'change_outcome'));

ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_subject;
ALTER TABLE public.session_wakes ADD CONSTRAINT session_wakes_subject CHECK (
    (kind IN ('ask_answered', 'ask_dismissed') AND ask_id IS NOT NULL AND draft_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND officer_item_id IS NULL)
    OR (kind IN ('draft_decided', 'draft_outcome') AND draft_id IS NOT NULL AND ask_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND decision NOT IN ('', 'plugin_refused') AND officer_item_id IS NULL)
    OR (kind = 'page_own_response' AND page_id IS NOT NULL AND response_id IS NOT NULL AND ask_id IS NULL AND draft_id IS NULL
        AND officer_item_id IS NULL)
    OR (kind = 'page_responses' AND page_id IS NOT NULL AND response_id IS NULL AND ask_id IS NULL AND draft_id IS NULL
        AND response_count >= 1 AND officer_item_id IS NULL)
    OR (kind = 'officer_draft_decided' AND draft_id IS NOT NULL AND officer_item_id IS NOT NULL AND ask_id IS NULL
        AND page_id IS NULL AND response_id IS NULL AND decision IN ('approved', 'rejected', 'plugin_refused') AND route_id = ''
        AND component = '')
    OR (kind = 'officer_draft_outcome' AND draft_id IS NOT NULL AND officer_item_id IS NOT NULL AND ask_id IS NULL
        AND page_id IS NULL AND response_id IS NULL AND decision IN ('sent', 'failed', 'unconfirmed') AND route_id = ''
        AND component = '' AND operator_text = '' AND response_count >= 1)
    OR (kind = 'stepup_decided' AND ask_id IS NOT NULL AND draft_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND officer_item_id IS NULL AND decision IN ('confirmed', 'confirmed_failed', 'refused', 'dismissed', 'settled_approved', 'settled_rejected')
        AND component <> '' AND route_id = ''
        AND (operator_text = '' OR (decision = 'confirmed_failed' AND char_length(operator_text) <= 300
            AND strpos(operator_text, chr(10)) = 0 AND strpos(operator_text, chr(13)) = 0)))
    OR (kind = 'page_feedback' AND page_id IS NOT NULL AND response_id IS NOT NULL AND ask_id IS NULL AND draft_id IS NULL
        AND officer_item_id IS NULL AND decision = '' AND component = '' AND route_id = '' AND response_count >= 1
        AND operator_text <> '')
    -- How a change the session asked to land ended (0273): the outcome's word
    -- and the pull request's number, and nobody's text.
    OR (kind = 'change_outcome' AND ask_id IS NULL AND draft_id IS NULL AND page_id IS NULL AND response_id IS NULL
        AND officer_item_id IS NULL AND decision = '' AND component <> '' AND route_id = '' AND response_count >= 1
        AND operator_text = ''));
