-- muster 0213 — A SESSION SHARE'S PREVIEW HAND-OFF
-- (internal/plugins handoffs.go MintShareHandoff; internal/api
-- session_preview.go; docs/previews.md "Previews of a shared session").
--
--   plugin_handoffs.share_id, share_role
--       a hand-off code minted for a session share link's HOLDER — the
--       anonymous holder of a read-only link, or the guest a full-access link
--       bound to — rather than for the owner: which share (session_shares.id,
--       deleted with it) and its role ('read' or 'full'). The redeem answers
--       them to the gateway, which then sets a SHARE cookie bound to that share
--       and window, never an owner cookie, and refuses the code outright when
--       the share is no longer live. Both NULL for the owner's own codes (every
--       row before 0213).
--
-- No row-level security change: the row is still the owner's (0104's
-- owner_isolation), minted for them under the system scope by
-- MintShareHandoff after the share was read live.
-- Must apply after its predecessor, 0212 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never writes the
-- columns, and a share's unredeemed code would then redeem as the owner's —
-- so delete those first):
--   DELETE FROM public.plugin_handoffs WHERE share_id IS NOT NULL;
--   ALTER TABLE public.plugin_handoffs DROP CONSTRAINT IF EXISTS plugin_handoffs_share_purpose;
--   ALTER TABLE public.plugin_handoffs DROP CONSTRAINT IF EXISTS plugin_handoffs_share_pair;
--   ALTER TABLE public.plugin_handoffs DROP COLUMN IF EXISTS share_role;
--   ALTER TABLE public.plugin_handoffs DROP COLUMN IF EXISTS share_id;
--   DELETE FROM schema_migrations WHERE version = 213;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.plugin_handoffs ADD COLUMN IF NOT EXISTS share_id BIGINT
    REFERENCES public.session_shares (id) ON DELETE CASCADE;
ALTER TABLE public.plugin_handoffs ADD COLUMN IF NOT EXISTS share_role TEXT;
ALTER TABLE public.plugin_handoffs DROP CONSTRAINT IF EXISTS plugin_handoffs_share_pair;
ALTER TABLE public.plugin_handoffs ADD CONSTRAINT plugin_handoffs_share_pair CHECK (
    (share_id IS NULL AND share_role IS NULL)
    OR (share_id IS NOT NULL AND share_role IN ('read', 'full'))
);
-- 🔴 A share's code has its OWN purpose, 'share_view', and an owner's code
-- never carries a share: a gateway that predates shares accepts only 'view',
-- so it refuses a share's code rather than reading it as the owner's.
ALTER TABLE public.plugin_handoffs DROP CONSTRAINT IF EXISTS plugin_handoffs_share_purpose;
ALTER TABLE public.plugin_handoffs ADD CONSTRAINT plugin_handoffs_share_purpose CHECK (
    (share_id IS NULL) = (purpose <> 'share_view')
);
