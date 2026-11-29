-- muster 0195 — AN OUTBOUND DRAFT NAMES ITS PROJECT (internal/plugins
-- outbound.go NewOutbound.Project, drafts.go OutboundFields; docs/plugins.md
-- "Outbound drafts: officer_post_draft").
--
--   plugin_reply_drafts.project   the project an officer's OUTBOUND draft
--       belongs to, as the officer named it with officer_post_draft's
--       optional `project`: 1-64 lower-case letters, digits and '-', starting
--       with a letter or digit. Handed to the plugin with the draft (its
--       check listing and its claim), so a plugin serving several projects
--       learns which one a draft is for. NULL for a draft filed without one,
--       for every reply draft, and for every draft filed before 0195 — the
--       wire then carries no `project` key at all, exactly as before.
--
-- muster checks only the shape (plugins.ValidProject; this CHECK spells the
-- same pattern, and only an outbound draft — no message — may carry one).
-- What a project is, is the plugin's.
--
-- 🔴 WRITE-ONCE. The project decides which account the plugin posts from,
-- and the owner approves a draft reading it on the card, so it is set when
-- the draft is filed and never changed: no application path updates it, and
-- 0132's plugin_reply_drafts_outbound_immutable (restated below, its body
-- copied from 0132 with project added to its list) refuses any UPDATE that
-- changes it, whoever runs it. A retry chain's successor carries its root's
-- (the application's insert copies it, as it does reply_context), and 0175's
-- plugin_reply_drafts_retry_successor (restated below, its body copied from
-- 0175 with project added) refuses a successor naming any other. No later
-- migration redefines either function. 🔴 db.RLSOn re-applies 0132 (whose
-- own body of the immutability function names no project), so it re-applies
-- THIS file after it whenever the column exists
-- (db.draftProjectMigrationVersion) — an RLS cycle must not make the project
-- changeable again.
--
-- No row-level security change: the column rides on 0016's table and 0127's
-- team policies. Every statement is idempotent.
--
-- Must apply after its predecessor, 0194_officer_charter_summary (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK. An older image never reads the column (its draft columns are
-- named, never `*`), so roll the image back first. Then FIRST restore the two
-- functions as their own migrations define them — because the bodies below
-- name the column, and with it dropped every UPDATE of a draft would fail.
-- These are 0132's and 0175's statements, copied verbatim:
--   CREATE OR REPLACE FUNCTION public.plugin_reply_drafts_outbound_immutable() RETURNS trigger
--   LANGUAGE plpgsql AS $$
--   BEGIN
--       IF NEW.plugin_id IS DISTINCT FROM OLD.plugin_id
--          OR NEW.venue IS DISTINCT FROM OLD.venue
--          OR NEW.target_kind IS DISTINCT FROM OLD.target_kind
--          OR NEW.target_ref IS DISTINCT FROM OLD.target_ref
--          OR NEW.media_refs IS DISTINCT FROM OLD.media_refs
--          OR NEW.officer IS DISTINCT FROM OLD.officer
--          OR NEW.officer_item_id IS DISTINCT FROM OLD.officer_item_id
--          OR NEW.because_ref IS DISTINCT FROM OLD.because_ref
--          OR NEW.contact_id IS DISTINCT FROM OLD.contact_id
--          OR NEW.outreach_reason IS DISTINCT FROM OLD.outreach_reason THEN
--           RAISE EXCEPTION 'plugin_reply_drafts: an outbound draft''s target and media refs are immutable (id %)', OLD.id
--               USING ERRCODE = 'check_violation';
--       END IF;
--       -- uploaded media: only while pending and unapproved, and only by adding
--       -- entries (an uploaded medium is never replaced or removed)
--       IF NEW.media IS DISTINCT FROM OLD.media
--          AND NOT (OLD.status = 'pending' AND OLD.approved_at IS NULL AND NEW.approved_at IS NULL
--                   AND NEW.media @> OLD.media AND jsonb_array_length(NEW.media) > jsonb_array_length(OLD.media)) THEN
--           RAISE EXCEPTION 'plugin_reply_drafts: an outbound draft''s uploaded media may only be added to while it is pending (id %)', OLD.id
--               USING ERRCODE = 'check_violation';
--       END IF;
--       -- the binding: set by the approval (with approved_at), cleared by a withdrawal
--       IF (NEW.approved_body_sha256 IS DISTINCT FROM OLD.approved_body_sha256
--           OR NEW.approved_media_sha256 IS DISTINCT FROM OLD.approved_media_sha256)
--          AND NOT ((OLD.approved_at IS NULL AND NEW.approved_at IS NOT NULL)
--                   OR (OLD.approved_at IS NOT NULL AND NEW.approved_at IS NULL
--                       AND NEW.approved_body_sha256 IS NULL AND NEW.approved_media_sha256 IS NULL)) THEN
--           RAISE EXCEPTION 'plugin_reply_drafts: an approval''s body and media hashes change only with the approval (id %)', OLD.id
--               USING ERRCODE = 'check_violation';
--       END IF;
--       RETURN NEW;
--   END
--   $$;
--
--   CREATE OR REPLACE FUNCTION public.plugin_reply_drafts_retry_successor() RETURNS trigger
--       LANGUAGE plpgsql
--       SET search_path = pg_catalog
--   AS $$
--   DECLARE
--       root public.plugin_reply_drafts%ROWTYPE;
--   BEGIN
--       SELECT * INTO root FROM public.plugin_reply_drafts WHERE id = NEW.retry_of;
--       IF NOT FOUND OR root.retry_of IS NOT NULL OR root.message_id IS NOT NULL THEN
--           RAISE EXCEPTION 'plugin_reply_drafts: a retry names its chain''s root outbound draft (retry_of %)', NEW.retry_of
--               USING ERRCODE = 'check_violation';
--       END IF;
--       IF NEW.status IS DISTINCT FROM 'approved' OR NEW.claimed_at IS NOT NULL OR NEW.finished_at IS NOT NULL
--          OR NEW.owner_id IS DISTINCT FROM root.owner_id
--          OR NEW.plugin_id IS DISTINCT FROM root.plugin_id
--          OR NEW.body IS DISTINCT FROM root.body
--          OR NEW.venue IS DISTINCT FROM root.venue
--          OR NEW.target_kind IS DISTINCT FROM root.target_kind
--          OR NEW.target_ref IS DISTINCT FROM root.target_ref
--          OR NEW.media_refs IS DISTINCT FROM root.media_refs
--          OR NEW.media IS DISTINCT FROM root.media
--          OR NEW.officer IS DISTINCT FROM root.officer
--          OR NEW.officer_item_id IS DISTINCT FROM root.officer_item_id
--          OR NEW.contact_id IS DISTINCT FROM root.contact_id
--          OR root.approved_body_sha256 IS NULL
--          OR NEW.approved_body_sha256 IS DISTINCT FROM root.approved_body_sha256
--          OR NEW.approved_media_sha256 IS DISTINCT FROM root.approved_media_sha256
--          OR NEW.expires_at > root.expires_at THEN
--           RAISE EXCEPTION 'plugin_reply_drafts: a retry is its root''s approved bytes, approved and unclaimed (retry_of %)', NEW.retry_of
--               USING ERRCODE = 'check_violation';
--       END IF;
--       IF NOT EXISTS (SELECT 1 FROM public.plugin_reply_drafts p
--                       WHERE (p.id = NEW.retry_of OR p.retry_of = NEW.retry_of) AND p.attempt = NEW.attempt - 1
--                         AND p.status = 'failed' AND p.nothing_sent) THEN
--           RAISE EXCEPTION 'plugin_reply_drafts: attempt % of draft % follows only a failed attempt that sent nothing', NEW.attempt, NEW.retry_of
--               USING ERRCODE = 'check_violation';
--       END IF;
--       NEW.decided_by_user := root.decided_by_user;
--       NEW.requested_by_user := root.requested_by_user;
--       RETURN NEW;
--   END
--   $$;
--
-- Then, to remove it:
--   ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_project_shape;
--   ALTER TABLE public.plugin_reply_drafts DROP COLUMN IF EXISTS project;
--   DELETE FROM public.schema_migrations WHERE version = 195;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugin_reply_drafts ADD COLUMN IF NOT EXISTS project TEXT;

ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_project_shape;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_project_shape CHECK (
    project IS NULL OR (
        project ~ '^[a-z0-9][a-z0-9-]{0,63}$'
        AND message_id IS NULL));

-- 0132's immutability, with project in its list (write-once: the header).
CREATE OR REPLACE FUNCTION public.plugin_reply_drafts_outbound_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.plugin_id IS DISTINCT FROM OLD.plugin_id
       OR NEW.venue IS DISTINCT FROM OLD.venue
       OR NEW.target_kind IS DISTINCT FROM OLD.target_kind
       OR NEW.target_ref IS DISTINCT FROM OLD.target_ref
       OR NEW.media_refs IS DISTINCT FROM OLD.media_refs
       OR NEW.officer IS DISTINCT FROM OLD.officer
       OR NEW.officer_item_id IS DISTINCT FROM OLD.officer_item_id
       OR NEW.because_ref IS DISTINCT FROM OLD.because_ref
       OR NEW.contact_id IS DISTINCT FROM OLD.contact_id
       OR NEW.outreach_reason IS DISTINCT FROM OLD.outreach_reason
       OR NEW.project IS DISTINCT FROM OLD.project THEN
        RAISE EXCEPTION 'plugin_reply_drafts: an outbound draft''s target, media refs and project are immutable (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    -- uploaded media: only while pending and unapproved, and only by adding
    -- entries (an uploaded medium is never replaced or removed)
    IF NEW.media IS DISTINCT FROM OLD.media
       AND NOT (OLD.status = 'pending' AND OLD.approved_at IS NULL AND NEW.approved_at IS NULL
                AND NEW.media @> OLD.media AND jsonb_array_length(NEW.media) > jsonb_array_length(OLD.media)) THEN
        RAISE EXCEPTION 'plugin_reply_drafts: an outbound draft''s uploaded media may only be added to while it is pending (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    -- the binding: set by the approval (with approved_at), cleared by a withdrawal
    IF (NEW.approved_body_sha256 IS DISTINCT FROM OLD.approved_body_sha256
        OR NEW.approved_media_sha256 IS DISTINCT FROM OLD.approved_media_sha256)
       AND NOT ((OLD.approved_at IS NULL AND NEW.approved_at IS NOT NULL)
                OR (OLD.approved_at IS NOT NULL AND NEW.approved_at IS NULL
                    AND NEW.approved_body_sha256 IS NULL AND NEW.approved_media_sha256 IS NULL)) THEN
        RAISE EXCEPTION 'plugin_reply_drafts: an approval''s body and media hashes change only with the approval (id %)', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;

-- 0175's successor check, with project compared to its root's.
CREATE OR REPLACE FUNCTION public.plugin_reply_drafts_retry_successor() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog
AS $$
DECLARE
    root public.plugin_reply_drafts%ROWTYPE;
BEGIN
    SELECT * INTO root FROM public.plugin_reply_drafts WHERE id = NEW.retry_of;
    IF NOT FOUND OR root.retry_of IS NOT NULL OR root.message_id IS NOT NULL THEN
        RAISE EXCEPTION 'plugin_reply_drafts: a retry names its chain''s root outbound draft (retry_of %)', NEW.retry_of
            USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.status IS DISTINCT FROM 'approved' OR NEW.claimed_at IS NOT NULL OR NEW.finished_at IS NOT NULL
       OR NEW.owner_id IS DISTINCT FROM root.owner_id
       OR NEW.plugin_id IS DISTINCT FROM root.plugin_id
       OR NEW.body IS DISTINCT FROM root.body
       OR NEW.venue IS DISTINCT FROM root.venue
       OR NEW.target_kind IS DISTINCT FROM root.target_kind
       OR NEW.target_ref IS DISTINCT FROM root.target_ref
       OR NEW.media_refs IS DISTINCT FROM root.media_refs
       OR NEW.media IS DISTINCT FROM root.media
       OR NEW.officer IS DISTINCT FROM root.officer
       OR NEW.officer_item_id IS DISTINCT FROM root.officer_item_id
       OR NEW.contact_id IS DISTINCT FROM root.contact_id
       OR NEW.project IS DISTINCT FROM root.project
       OR root.approved_body_sha256 IS NULL
       OR NEW.approved_body_sha256 IS DISTINCT FROM root.approved_body_sha256
       OR NEW.approved_media_sha256 IS DISTINCT FROM root.approved_media_sha256
       OR NEW.expires_at > root.expires_at THEN
        RAISE EXCEPTION 'plugin_reply_drafts: a retry is its root''s approved bytes, approved and unclaimed (retry_of %)', NEW.retry_of
            USING ERRCODE = 'check_violation';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM public.plugin_reply_drafts p
                    WHERE (p.id = NEW.retry_of OR p.retry_of = NEW.retry_of) AND p.attempt = NEW.attempt - 1
                      AND p.status = 'failed' AND p.nothing_sent) THEN
        RAISE EXCEPTION 'plugin_reply_drafts: attempt % of draft % follows only a failed attempt that sent nothing', NEW.attempt, NEW.retry_of
            USING ERRCODE = 'check_violation';
    END IF;
    NEW.decided_by_user := root.decided_by_user;
    NEW.requested_by_user := root.requested_by_user;
    RETURN NEW;
END
$$;
