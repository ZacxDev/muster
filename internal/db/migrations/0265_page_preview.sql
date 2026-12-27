-- muster 0265 — WHAT A PAGE'S LINK PREVIEW SHOWS (internal/pages store.go,
-- preview.go; docs/pages.md "Link previews").
--
--   pages.preview                 '' — every existing page — is the automatic
--       preview: a picture from the page (its cover, or the first image it
--       shows) with its title. 'title' is the plain title card, with nothing
--       from the page in it. 🔴 THE PAGE'S, NOT A VERSION'S: turned off, it is
--       off for every version, so a rollback to one from before does not put
--       its image in front of everyone who sees the link.
--   page_versions.preview_video   the public id of the page's own MP4 asset a
--       preview offers, '' for none. Set only when the page's author picks it.
--   page_versions.preview_video_width, preview_video_height   its size as it
--       is shown, read from the file when it was picked: the preview's tags
--       say it, so opening a link reads no file.
--
-- 🔴 AN EXISTING PAGE WITH A LIVE LINK AND AN IMAGE CHANGES with this: its
-- preview shows that image from the next time an app fetches it.
--
-- The video is beside the summary and the cover, on the version, for the same
-- reason: a rollback brings it back. That the video is one of the page's OWN assets is
-- page_version_assets' foreign key (0164), as for the cover. Columns on an
-- existing tables: their row-level security (0165) covers them.
--
-- Idempotent (IF NOT EXISTS; DROP CONSTRAINT IF EXISTS before the ADD).
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads them, and
-- its previews are the title card again):
--   ALTER TABLE public.pages DROP COLUMN IF EXISTS preview;
--   ALTER TABLE public.page_versions DROP COLUMN IF EXISTS preview_video, DROP COLUMN IF EXISTS preview_video_width,
--     DROP COLUMN IF EXISTS preview_video_height;
--   DELETE FROM schema_migrations WHERE version = 265;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.pages ADD COLUMN IF NOT EXISTS preview TEXT NOT NULL DEFAULT '';

ALTER TABLE public.pages DROP CONSTRAINT IF EXISTS pages_preview_kind;
ALTER TABLE public.pages ADD CONSTRAINT pages_preview_kind CHECK (preview IN ('', 'title'));

ALTER TABLE public.page_versions
    ADD COLUMN IF NOT EXISTS preview_video TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS preview_video_width INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS preview_video_height INTEGER NOT NULL DEFAULT 0;

ALTER TABLE public.page_versions DROP CONSTRAINT IF EXISTS page_versions_preview_video_shape;
ALTER TABLE public.page_versions ADD CONSTRAINT page_versions_preview_video_shape CHECK (
    (preview_video = '' AND preview_video_width = 0 AND preview_video_height = 0)
    OR (preview_video ~ '^[A-Za-z0-9_-]{22}$' AND preview_video_width > 0 AND preview_video_height > 0));
