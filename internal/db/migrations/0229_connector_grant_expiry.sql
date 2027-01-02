-- muster 0229 — A CONNECTOR GRANT MAY EXPIRE (docs/connectors.md "Expiring
-- grants"; internal/connectors ReconcileGrant, Grant.ExpiredAt).
--
-- Until now an approved grant lasted until its agent was destroyed, it was
-- revoked, or its connector was deleted. Now the APPROVER may give an approval
-- a time to live (an agent never sets one):
--
--   connector_grants.expires_at   when the approval stops authorising use;
--                                 NULL = it does not expire (every row before
--                                 this migration, and every approval made
--                                 without a time to live). Set and compared on
--                                 muster-server's clock, never the database's.
--   status 'expired'              an approved grant whose expires_at passed,
--                                 marked so at its next use or status read.
--                                 Like 'revoked' it is history: it is not live
--                                 (connector_grants_one_live), so the agent's
--                                 next request files a new pending grant — the
--                                 renewal. Unlike 'revoked' it is not a "no":
--                                 a standing grant may approve that renewal
--                                 (MatchStandingGrant counts only 'revoked'
--                                 and 'denied').
--
-- 🔴 BACKWARD COMPATIBLE BY CONSTRUCTION: the column is nullable with no
-- default and no backfill, so every existing grant keeps working exactly as
-- before.
--
-- Row-level security is unchanged: the column is on connector_grants, whose
-- owner_isolation policy (0007) covers every column of the row. Not re-applied
-- by db.RLSOn (no policy, grant or default change) and idempotent.
--
-- Must apply after 0228 (the contiguity test refuses a gap).
--
-- ROLLBACK. An image from before 0229 never reads expires_at, does not know
-- the 'expired' status, and does NOT enforce an expiry: an approval made with
-- a time to live would become permanent under it. So, BEFORE rolling the image
-- back:
-- 1. Put every expiring approval back to PENDING (exactly what ReopenGrant
--    writes), so the owner decides it again under the old image. Not
--    'revoked': a revocation dated after a standing grant counts as the owner's
--    "no" for that agent (MatchStandingGrant), and these were never refused.
-- 2. DELETE the expired rows. They are history only (the connector audit trail
--    keeps each approval and expiry line); folding them into 'revoked' would
--    make each a "no" that keeps a standing grant from approving that agent
--    again, and no status the old image knows is both history and not a "no".
-- [rollback-sql]
--   UPDATE public.connector_grants SET status = 'pending', decided_by = '', decided_at = NULL, source = 'stored',
--       decided_via = NULL, decided_via_host = NULL, decided_via_session = NULL, standing_grant_id = NULL,
--       repo = NULL, expires_at = NULL
--       WHERE status = 'approved' AND expires_at IS NOT NULL;
--   DELETE FROM public.connector_grants WHERE status = 'expired';
--   ALTER TABLE public.connector_grants DROP CONSTRAINT IF EXISTS connector_grants_status_check;
--   ALTER TABLE public.connector_grants ADD CONSTRAINT connector_grants_status_check
--       CHECK (status IN ('pending', 'approved', 'denied', 'revoked'));
-- [/rollback-sql]
--    (TestMigration0229RollbackRunsAsWritten runs this block verbatim.)
-- To remove the schema too (after the above and the image rollback):
--   ALTER TABLE public.connector_grants DROP COLUMN IF EXISTS expires_at;
--   DELETE FROM schema_migrations WHERE version = 229;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.connector_grants ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;

ALTER TABLE public.connector_grants DROP CONSTRAINT IF EXISTS connector_grants_status_check;
ALTER TABLE public.connector_grants ADD CONSTRAINT connector_grants_status_check
    CHECK (status IN ('pending', 'approved', 'denied', 'revoked', 'expired'));
