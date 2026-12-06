-- muster 0218 — A GUEST ACCOUNT IS REMOVED ONCE ITS LINKS HAVE ENDED
-- (internal/sessionshare guests.go; internal/api session_guest_cleanup.go;
-- docs/auth.md "Full-access links and guest accounts").
--
--   users.removed_at   when muster removed this GUEST account: every
--       full-access link bound to it (session_shares.redeemed_by) had ended —
--       expired, revoked, or its window closed — at least an hour before.
--       NULL for every other account, and for a guest still in use.
--
-- 🔴 A REMOVED GUEST IS A TOMBSTONE, NOT A DELETED ROW. Its sign-in is gone
-- (gotrue_sub and email NULL; muster deletes the GoTrue user as well), it is
-- disabled, and its sessions' cutoff is the moment of removal, so no browser
-- signed in as it is let in again. The row itself stays, with the name the
-- guest gave, because the OWNER's history names it: session_shares.redeemed_by
-- (which link that person held), the owner's audit rows ("guest": id), and
-- answered_by_user on the questions it answered. Deleting it would blank the
-- first (ON DELETE SET NULL) and be refused by the guest's own audit rows
-- (audit_log.user_id, NO ACTION).
--
-- users_removed_guest is the structural half of "only guests are ever
-- removed": a removed row is a guest's, with no sign-in left and disabled. A
-- person or a team is refused removal here whatever the code does, and a
-- removed guest cannot be enabled again.
--
-- No row-level security change. Every statement is idempotent. Must apply
-- after its predecessor, 0217 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- column, and a removed guest stays unable to sign in: it has no sign-in):
--   ALTER TABLE public.users DROP CONSTRAINT IF EXISTS users_removed_guest;
--   ALTER TABLE public.users DROP COLUMN IF EXISTS removed_at;
--   DELETE FROM schema_migrations WHERE version = 218;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.users ADD COLUMN IF NOT EXISTS removed_at TIMESTAMPTZ;

ALTER TABLE public.users DROP CONSTRAINT IF EXISTS users_removed_guest;
ALTER TABLE public.users ADD CONSTRAINT users_removed_guest CHECK (
    removed_at IS NULL
    OR (kind = 'guest' AND gotrue_sub IS NULL AND email IS NULL AND disabled_at IS NOT NULL)
);
