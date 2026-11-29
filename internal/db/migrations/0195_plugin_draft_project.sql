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
-- No row-level security change: the column rides on 0016's table and 0127's
-- team policies. A retry chain's successor carries its root's (the
-- application's insert copies it, as it does reply_context; 0175's trigger
-- does not compare it). Every statement is idempotent.
--
-- Must apply after its predecessor, 0194_officer_charter_summary (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK. An older image never reads the column (its draft columns are
-- named, never `*`), so roll the image back first; then, to remove it:
--   ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_project_shape;
--   ALTER TABLE public.plugin_reply_drafts DROP COLUMN IF EXISTS project;
--   DELETE FROM public.schema_migrations WHERE version = 195;

ALTER TABLE public.plugin_reply_drafts ADD COLUMN IF NOT EXISTS project TEXT;

ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_project_shape;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_project_shape CHECK (
    project IS NULL OR (
        project ~ '^[a-z0-9][a-z0-9-]{0,63}$'
        AND message_id IS NULL));
