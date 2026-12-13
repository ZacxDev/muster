-- muster 0236 — WHAT A PAIRED PHONE'S APP CAN SHOW (internal/push
-- capabilities.go; docs/push.md "Paired phones (payload v2)").
--
--   push_subscriptions.capabilities   the capability names the app sent with
--       its PUT /api/device/push registration (today only `draft_media`: it
--       draws an officer draft's image and whole text, and signs the hashes
--       it drew). Written by every native registration (replaced, never
--       merged: an app downgraded and registered again advertises less).
--       Empty for a browser subscription and for an app that predates it.
--
-- 🔴 SIDE BY SIDE WITH AN OLDER IMAGE (it never reads or writes the column):
-- a NEW endpoint an older replica registers gets the default, empty (that
-- phone gets the review fallback, as before), and its re-registration of an
-- existing endpoint leaves the column as it was. The one case that leaves a
-- phone advertising MORE than its app can do is an app DOWNGRADED inside the
-- rollout window and re-registered through an older replica; even then
-- nothing is approved that the phone did not show: a card filed for a
-- draft_media phone takes its Approve only with the signed hashes the phone
-- drew (internal/api phone_decisions.go, PhoneDecision.Shown), which an older
-- app never sends, so its Approve is refused and the draft stays pending.
--
-- The column inherits the table's row-level security; no policy changes.
-- Must apply after 0235 (the contiguity test refuses a gap). Idempotent.
--
-- ROLLBACK (after rolling the image back; an older image never reads it):
--   ALTER TABLE public.push_subscriptions DROP CONSTRAINT IF EXISTS push_subscriptions_capabilities_shape;
--   ALTER TABLE public.push_subscriptions DROP COLUMN IF EXISTS capabilities;
--   DELETE FROM schema_migrations WHERE version = 236;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.push_subscriptions ADD COLUMN IF NOT EXISTS capabilities TEXT[] NOT NULL DEFAULT '{}';

-- A browser's subscription advertises nothing; a phone's at most a short list.
ALTER TABLE public.push_subscriptions DROP CONSTRAINT IF EXISTS push_subscriptions_capabilities_shape;
ALTER TABLE public.push_subscriptions ADD CONSTRAINT push_subscriptions_capabilities_shape
    CHECK (cardinality(capabilities) <= 16 AND (kind = 'android' OR cardinality(capabilities) = 0));
