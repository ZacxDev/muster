-- muster 0229 — A CONNECTOR GRANT MAY EXPIRE (docs/connectors.md "Expiring
-- grants"; internal/connectors ReconcileGrant, Grant.ExpiredAt).
--
-- Until now an approved grant lasted until its agent was destroyed, it was
-- revoked, or its connector was deleted. Now an approval may carry a time to
-- live, chosen by the approver or asked for by the agent:
--
--   connector_grants.expires_at             when the approval stops authorising
--                                           use; NULL = it does not expire (every
--                                           row before this migration, and every
--                                           approval made without a time to live)
--   connector_grants.requested_ttl_seconds  the time to live the agent asked for
--                                           when it filed the request; NULL = none.
--                                           An approval that names none applies it.
--   status 'expired'                        an approved grant whose expires_at
--                                           passed, marked so at its next use or
--                                           status read. Like 'revoked' it is
--                                           history: it is not live
--                                           (connector_grants_one_live), so the
--                                           agent's next request files a new
--                                           pending grant — the renewal.
--
-- 🔴 BACKWARD COMPATIBLE BY CONSTRUCTION: both columns are nullable with no
-- default and no backfill, so every existing grant keeps working exactly as
-- before. The bounds CHECK states internal/connectors MinGrantTTL (300 s) and
-- MaxGrantTTL (30 days); a NULL passes it.
--
-- Row-level security is unchanged: the columns are on connector_grants, whose
-- owner_isolation policy (0007) covers every column of the row. Not re-applied
-- by db.RLSOn (no policy, grant or default change) and idempotent.
--
-- Must apply after 0228 (the contiguity test refuses a gap).
--
-- ROLLBACK. An image from before 0229 never reads the columns, does not know
-- the 'expired' status, and does NOT enforce an expiry: an approval made with
-- a time to live would become permanent under it. So, BEFORE rolling the image
-- back, end every expiring approval and fold the new status into 'revoked'
-- (the agents ask again, and the owner decides under the old image):
--   UPDATE public.connector_grants SET status = 'revoked', decided_by = 'rollback-0229', decided_at = now(),
--       decided_via = NULL, decided_via_host = NULL, decided_via_session = NULL, standing_grant_id = NULL
--       WHERE status = 'expired' OR (status = 'approved' AND expires_at IS NOT NULL);
--   ALTER TABLE public.connector_grants DROP CONSTRAINT IF EXISTS connector_grants_status_check;
--   ALTER TABLE public.connector_grants ADD CONSTRAINT connector_grants_status_check
--       CHECK (status IN ('pending', 'approved', 'denied', 'revoked'));
-- To remove the schema too (after the above and the image rollback):
--   ALTER TABLE public.connector_grants DROP CONSTRAINT IF EXISTS connector_grants_requested_ttl_check,
--       DROP COLUMN IF EXISTS requested_ttl_seconds, DROP COLUMN IF EXISTS expires_at;
--   DELETE FROM schema_migrations WHERE version = 229;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.connector_grants ADD COLUMN IF NOT EXISTS expires_at            TIMESTAMPTZ;
ALTER TABLE public.connector_grants ADD COLUMN IF NOT EXISTS requested_ttl_seconds INT;

ALTER TABLE public.connector_grants DROP CONSTRAINT IF EXISTS connector_grants_requested_ttl_check;
ALTER TABLE public.connector_grants ADD CONSTRAINT connector_grants_requested_ttl_check
    CHECK (requested_ttl_seconds IS NULL OR requested_ttl_seconds BETWEEN 300 AND 2592000);

ALTER TABLE public.connector_grants DROP CONSTRAINT IF EXISTS connector_grants_status_check;
ALTER TABLE public.connector_grants ADD CONSTRAINT connector_grants_status_check
    CHECK (status IN ('pending', 'approved', 'denied', 'revoked', 'expired'));
