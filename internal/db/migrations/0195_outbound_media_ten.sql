-- muster 0195 — AN OUTBOUND DRAFT MAY CARRY UP TO 10 MEDIA
-- (internal/plugins venue_rules.go MaxMediaRefsFor; docs/plugins.md "Venue
-- rules").
--
--   plugin_reply_drafts_outbound_shape   0132's shape, with ONE bound
--       widened: cardinality(media_refs) <= 10 (was 4). An instagram or a
--       facebook post takes up to 10 images (a carousel, or a post's attached
--       photos). The bound per venue lives in Go (MaxMediaRefsFor: 10 on those
--       two venues, 4 elsewhere) and is checked when a draft is filed; this is
--       the widest bound any venue has, so the schema never refuses a draft
--       the venue rules allow.
--
-- Must apply after its predecessor, 0194_officer_charter_summary (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back, and only once no outbound draft
-- carries more than 4 media: the narrower CHECK refuses to validate over one):
--   ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_outbound_shape;
--   <re-run 0132's ADD CONSTRAINT plugin_reply_drafts_outbound_shape statement as written>
--   DELETE FROM schema_migrations WHERE version = 195;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_outbound_shape;
ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_outbound_shape CHECK (
    (message_id IS NOT NULL AND plugin_id IS NULL AND venue IS NULL AND target_kind IS NULL AND target_ref IS NULL
        AND cardinality(media_refs) = 0 AND media = '[]'::jsonb AND officer IS NULL AND officer_item_id IS NULL
        AND approved_body_sha256 IS NULL AND approved_media_sha256 IS NULL
        AND because_ref IS NULL AND contact_id IS NULL AND outreach_reason IS NULL)
    -- coalesce: a NULL venue or ref must make this branch FALSE, not NULL (a
    -- CHECK passes on NULL).
    OR coalesce(message_id IS NULL AND plugin_id IS NOT NULL AND officer IS NOT NULL
        AND venue ~ '^[a-z0-9][a-z0-9._-]{0,63}$'
        AND ((target_kind = 'post' AND target_ref IS NULL)
             OR (target_kind IN ('reply', 'dm', 'follow', 'like') AND octet_length(target_ref) BETWEEN 1 AND 200))
        AND cardinality(media_refs) <= 10
        AND jsonb_typeof(media) = 'array' AND jsonb_array_length(media) <= cardinality(media_refs)
        -- media only on a post or a reply; a follow or a like is no text at all
        AND (target_kind IN ('post', 'reply') OR cardinality(media_refs) = 0)
        AND (target_kind NOT IN ('follow', 'like') OR body = '')
        -- a dm, a follow and a like name the person and the engagement that motivates them
        AND (target_kind NOT IN ('dm', 'follow', 'like') OR (because_ref IS NOT NULL AND contact_id IS NOT NULL))
        AND (because_ref IS NULL OR octet_length(because_ref) BETWEEN 1 AND 200)
        AND (outreach_reason IS NULL OR char_length(outreach_reason) BETWEEN 1 AND 200), false));
