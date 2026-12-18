-- muster 0248 — ENGAGEMENT SNAPSHOTS OF SENT POSTS, READ BY THE PLUGIN THAT
-- SENT THEM (internal/plugins post_metrics.go, internal/api
-- plugin_post_metrics.go; docs/plugins.md "Post metrics: engagement
-- snapshots of sent posts").
--
--   plugin_post_metrics   one row per (sent post draft, offset): muster
--       SCHEDULES it — for every draft with target_kind 'post' that a plugin
--       holding 0247's post_metrics capability reported sent WITH A post_id
--       (0247) — at the draft's finished_at + 24h, + 72h and + 7d. A draft
--       sent with no post_id (before its plugin reported one; a story, whose
--       send reports none) is never read. post_id is what the plugin reads
--       by; post_ref is the draft's external_ref, as it is. The plugin claims due rows (POST /plugin/v1/post-metrics/
--       claim, leased) and answers each once (…/{id}/answer): 'answered'
--       with its counters and the time it read them, or 'unavailable' (the
--       venue has no such post or no metrics for it) with NO counters. A row
--       nobody answers is settled 'missing' by muster itself MissingAfter
--       (24 h) past its due time, never while a lease is live. Nothing here
--       posts: a metric read is a read.
--
--   counters   a CLOSED key set (likes, comments, shares, saves, reach,
--       views, interactions, replies), every key present, each a
--       non-negative integer or JSON null. 🔴 NULL IS "THE VENUE DID NOT
--       REPORT IT", NEVER 0, and a row that is not 'answered' carries no
--       counters at all — so a missing or unavailable read can never be
--       summed as a zero. An 'answered' row reports at least one number.
--
--   owner_id is the plugin's owner (the draft's); officer is the draft's
--   officer (NULL for a reply-draft-era row, which is never scheduled). The
--   plugin routes read and answer only rows with their own plugin_id.
--
-- 🔴 OWNED AND UNDER FORCED ROW-LEVEL SECURITY, PERSONAL share class (0210's
-- shape): only the owner's principal reads or writes it. rollback/rls_off.sql
-- turns it off with the rest, and --rls-on re-applies this file (db.RLSOn),
-- so every statement is idempotent.
--
-- Must apply after its predecessor, 0247 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT (and db.pluginPostMetricsMigrationVersion) at merge if main
-- moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   DROP TABLE IF EXISTS public.plugin_post_metrics;
--   DROP FUNCTION IF EXISTS public.muster_post_metric_counters_ok(jsonb);
--   DELETE FROM schema_migrations WHERE version = 248;

SET LOCAL lock_timeout = '3s';

-- The counters' shape, as internal/plugins ValidatePostMetricAnswer writes
-- it: an object of the closed keys only, each a non-negative integer or
-- null, at least one of them a number.
CREATE OR REPLACE FUNCTION public.muster_post_metric_counters_ok(c jsonb) RETURNS boolean
    LANGUAGE sql IMMUTABLE AS $fn$
    SELECT jsonb_typeof(c) = 'object'
       AND NOT EXISTS (
           SELECT 1 FROM jsonb_each(c) e
            WHERE e.key NOT IN ('likes', 'comments', 'shares', 'saves', 'reach', 'views', 'interactions', 'replies')
               OR jsonb_typeof(e.value) NOT IN ('number', 'null')
               OR (jsonb_typeof(e.value) = 'number'
                   AND ((e.value)::numeric < 0 OR (e.value)::numeric <> trunc((e.value)::numeric))))
       AND EXISTS (SELECT 1 FROM jsonb_each(c) e WHERE jsonb_typeof(e.value) = 'number')
$fn$;

CREATE TABLE IF NOT EXISTS public.plugin_post_metrics (
    id            BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id      BIGINT      NOT NULL
                  DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                  REFERENCES public.users (id) ON DELETE CASCADE,
    plugin_id     BIGINT      NOT NULL REFERENCES public.plugins (id) ON DELETE CASCADE,
    draft_id      BIGINT      NOT NULL REFERENCES public.plugin_reply_drafts (id) ON DELETE CASCADE,
    officer       TEXT        CHECK (officer ~ '^[a-z0-9-]+:[a-z0-9-]+$'),
    venue         TEXT        NOT NULL CHECK (char_length(venue) BETWEEN 1 AND 64),
    post_id       TEXT        NOT NULL CHECK (post_id ~ '^[A-Za-z0-9_.:-]{1,200}$'),
    post_ref      TEXT        NOT NULL CHECK (octet_length(post_ref) <= 200),
    sent_at       TIMESTAMPTZ NOT NULL,
    offset_label  TEXT        NOT NULL CHECK (offset_label IN ('24h', '72h', '7d')),
    due_at        TIMESTAMPTZ NOT NULL,
    state         TEXT        NOT NULL DEFAULT 'pending'
                  CHECK (state IN ('pending', 'claimed', 'answered', 'unavailable', 'missing')),
    attempts      INT         NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease_until   TIMESTAMPTZ,
    -- When the plugin read the counters (its own clock, bounded by muster to
    -- the answer's minutes): 'answered' rows only.
    observed_at   TIMESTAMPTZ,
    counters      JSONB,
    source        TEXT        CHECK (source ~ '^[a-z0-9][a-z0-9_.-]{0,63}$'),
    detail        TEXT        NOT NULL DEFAULT '' CHECK (octet_length(detail) <= 1000),
    settled_at    TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT plugin_post_metrics_one_per_offset UNIQUE (draft_id, offset_label),
    CONSTRAINT plugin_post_metrics_lease CHECK ((state = 'claimed') = (lease_until IS NOT NULL)),
    CONSTRAINT plugin_post_metrics_settled CHECK (
        (state IN ('answered', 'unavailable', 'missing')) = (settled_at IS NOT NULL)),
    -- 🔴 Counters ONLY on an answered row, and an answered row has them and
    -- the time they were read: an unavailable or missing read is never a 0.
    CONSTRAINT plugin_post_metrics_counters CHECK (
        (state = 'answered') = (counters IS NOT NULL)
        AND (state = 'answered') = (observed_at IS NOT NULL)
        AND (counters IS NULL OR public.muster_post_metric_counters_ok(counters)))
);

CREATE INDEX IF NOT EXISTS plugin_post_metrics_open
    ON public.plugin_post_metrics (plugin_id, due_at) WHERE state IN ('pending', 'claimed');
CREATE INDEX IF NOT EXISTS plugin_post_metrics_officer_sent
    ON public.plugin_post_metrics (owner_id, officer, sent_at);

ALTER TABLE public.plugin_post_metrics ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

ALTER TABLE public.plugin_post_metrics ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.plugin_post_metrics FORCE  ROW LEVEL SECURITY;
DROP POLICY IF EXISTS owner_isolation ON public.plugin_post_metrics;
CREATE POLICY owner_isolation ON public.plugin_post_metrics
    AS PERMISSIVE FOR ALL TO PUBLIC
    USING (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    )
    WITH CHECK (
        owner_id = nullif(current_setting('muster.uid', true), '')::bigint
        OR current_setting('muster.scope', true) = 'all'
    );

GRANT SELECT, INSERT, UPDATE, DELETE ON public.plugin_post_metrics TO muster_app;
