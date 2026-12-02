-- muster 0204 — SCHEDULED HOST JOBS: PAUSE, EXPECTED FAILURES, WAITING ON SETUP
-- (internal/hostjobs; internal/api hostjobs.go, hostjobs_notice.go;
-- docs/host-jobs.md).
--
--   host_jobs.paused          the owner paused the job from its notice (its
--       Pause this job button): the scheduler (hostjobs.Store.FireDue) skips
--       it, and Resume computes its next fire from the time of the resume, so
--       a resumed job does not fire at once for the time it was paused. It is
--       MUSTER'S, not the host's: a host's jobs message (Report) never
--       changes it. A run by hand (Run again, `muster job run`) still runs.
--   host_jobs.expect_failure  the host declared the job with
--       "expectFailure": true (a test job that fails on purpose): a failed
--       run of it is recorded as failed and raises NO Attention item and no
--       push. Written from the host's report, like every other declared
--       field.
--   host_job_runs.status 'waiting'  the command exited 75 (EX_TEMPFAIL):
--       it is waiting on setup (its prerequisites are missing), which is not
--       a failure. Only the first waiting run after a run that was not
--       waiting raises an item; a run that succeeds withdraws it.
--
-- No row-level security change: two columns on an owned table and a wider
-- CHECK, read and written under 0166's policies. --rls-on re-applies 0166's
-- body (db.RLSOn), which creates the tables only if they are missing, so it
-- never drops these columns or narrows the CHECK back.
--
-- Every statement is idempotent. Must apply after its predecessor, 0203 (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- columns, and would fail to record a run it cannot name as 'waiting' — it
-- never writes one):
--   UPDATE host_job_runs SET status = 'failed' WHERE status = 'waiting';
--   ALTER TABLE public.host_job_runs DROP CONSTRAINT host_job_runs_status_check;
--   ALTER TABLE public.host_job_runs ADD CONSTRAINT host_job_runs_status_check
--     CHECK (status IN ('running', 'ok', 'failed', 'timeout', 'invalid', 'offline', 'skipped', 'refused', 'lost'));
--   ALTER TABLE public.host_jobs DROP COLUMN paused, DROP COLUMN expect_failure;
--   DELETE FROM schema_migrations WHERE version = 204;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.host_jobs ADD COLUMN IF NOT EXISTS paused BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE public.host_jobs ADD COLUMN IF NOT EXISTS expect_failure BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE public.host_job_runs DROP CONSTRAINT IF EXISTS host_job_runs_status_check;
ALTER TABLE public.host_job_runs ADD CONSTRAINT host_job_runs_status_check
    CHECK (status IN ('running', 'ok', 'failed', 'timeout', 'invalid', 'offline', 'skipped', 'refused', 'lost', 'waiting'));
