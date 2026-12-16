package plugins

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// A POLICY'S TRUSTED HOST AND AUTO-START (migration 0245; docs/plugins.md
// "Auto-approval policies"): the owner may name ONE host whose hand-off
// sessions muster launched may file a set the policy approves, and may let
// the authoring officer's hand-offs to that host start with no tap.
//
// 🔴 THE LAUNCH TOKEN NAMES A ROW MUSTER WROTE. MintContentAuthorToken runs
// when muster itself launches a host dispatch for an officer's hand-off: it
// mints a random token, stores only its sha256 on THAT host_dispatches row,
// and the caller sends it in the spawn request alone, which the host
// delivers into the launched session's environment. A request carrying it
// is resolved back to the row (ContentAuthorByToken), and the row to its
// task and the task's hand-off — muster's own records, never a session id a
// caller names. It is valid only while the dispatch is live (pending or
// running) and its task open: a closed task's token files nothing.
//
// ⚠ THE SAME-HOST LIMIT, ACCEPTED BY THE OWNER: the launched session runs as
// the machine's user, so any other process of that user on that host can
// read the token (its environment, its process's environ). The policy names
// the host so the owner accepts that for that host alone, and the Enable page
// says so.

// ContentTokenPrefix begins every launch token.
const ContentTokenPrefix = "mca_"

// ErrContentTokenInvalid: unknown, or its dispatch ended or its task closed.
var ErrContentTokenInvalid = errors.New("plugins: the content-author token is unknown, or its dispatch or task has ended")

// HashContentToken is the stored form of a launch token.
func HashContentToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// LooksLikeContentToken reports whether tok has a launch token's prefix.
func LooksLikeContentToken(tok string) bool { return strings.HasPrefix(tok, ContentTokenPrefix) && len(tok) > len(ContentTokenPrefix) }

// TrustsHostFor reports whether the principal has an ENABLED, unexpired
// policy whose authoring officer is officer and whose trusted host is host.
func (s *PGStore) TrustsHostFor(ctx context.Context, officer, host string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_content_policies
		WHERE owner_id = `+principalOwner+` AND author_officer = $1 AND trusted_host = $2 AND status = 'enabled' AND expires_at > now())`,
		officer, host).Scan(&ok)
	return ok, err
}

// MintContentAuthorToken mints the launch token of host dispatch id, which
// muster is launching on host for officer's hand-off of task taskID, when an
// enabled policy of the principal trusts that host for that officer ("" and
// no error when none does: nothing is minted). Only the hash is stored, once
// (a row that has one keeps it).
func (s *PGStore) MintContentAuthorToken(ctx context.Context, id, taskID int64, officer, host string) (string, error) {
	trusted, err := s.TrustsHostFor(ctx, officer, host)
	if err != nil || !trusted {
		return "", err
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	tok := ContentTokenPrefix + base64.RawURLEncoding.EncodeToString(b[:])
	tag, err := s.pool.Exec(ctx, `UPDATE host_dispatches SET content_token_hash = $2
		WHERE id = $1 AND owner_id = `+principalOwner+` AND host = $3 AND task_id = $4 AND content_token_hash IS NULL`,
		id, HashContentToken(tok), host, taskID)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errors.New("plugins: the dispatch row for the launch token was not found")
	}
	return tok, nil
}

// HostContentAuthor is a launch token resolved to its row.
type HostContentAuthor struct {
	Owner      int64
	DispatchID int64
	Host       string
	TaskID     int64
}

// ContentAuthorByToken resolves launch token tok (call it as authz.System:
// it runs before any principal exists, as an agent token's lookup does) to
// its live dispatch: ErrContentTokenInvalid for an unknown token, one whose
// dispatch ended, or one whose task is closed or deleted.
func (s *PGStore) ContentAuthorByToken(ctx context.Context, tok string) (HostContentAuthor, error) {
	if !LooksLikeContentToken(tok) {
		return HostContentAuthor{}, ErrContentTokenInvalid
	}
	var a HostContentAuthor
	err := s.pool.QueryRow(ctx, `SELECT d.owner_id, d.id, d.host, d.task_id FROM host_dispatches d
		JOIN notes n ON n.id = d.task_id AND n.owner_id = d.owner_id
		WHERE d.content_token_hash = $1 AND d.status IN ('pending', 'running') AND n.deleted_at IS NULL AND n.status <> 'complete'`,
		HashContentToken(tok)).Scan(&a.Owner, &a.DispatchID, &a.Host, &a.TaskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return HostContentAuthor{}, ErrContentTokenInvalid
	}
	return a, err
}

// ClaimHandoffAutoStart takes, for hand-off handoffID (officer's, to host
// in repo), the principal's ENABLED auto-start policy for that officer, host
// and repository, under the policy's row lock: when its weekly cap
// (max_starts_per_week in the last 7 days) is not reached, the hand-off is
// marked started by it and its id answered; 0 when no policy admits it (the
// owner's card then, as ever).
func (s *PGStore) ClaimHandoffAutoStart(ctx context.Context, handoffID int64, officer, host, repo string) (int64, error) {
	var pid int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var max int
		err := tx.QueryRow(ctx, `SELECT id, max_starts_per_week FROM plugin_content_policies
			WHERE owner_id = `+principalOwner+` AND author_officer = $1 AND trusted_host = $2 AND auto_start AND lower(auto_start_repo) = lower($3)
			  AND status = 'enabled' AND expires_at > now()
			ORDER BY id LIMIT 1 FOR UPDATE`, officer, host, repo).Scan(&pid, &max)
		if errors.Is(err, pgx.ErrNoRows) {
			pid = 0
			return nil
		}
		if err != nil {
			return err
		}
		var used int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM officer_task_handoffs
			WHERE auto_started_policy_id = $1 AND auto_started_at > now() - interval '7 days'`, pid).Scan(&used); err != nil {
			return err
		}
		if used >= max {
			pid = 0
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE officer_task_handoffs SET auto_started_policy_id = $2, auto_started_at = now()
			WHERE id = $1 AND owner_id = `+principalOwner+` AND officer = $3 AND auto_started_policy_id IS NULL`, handoffID, pid, officer)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			pid = 0
			return nil
		}
		return audit(ctx, tx, "officer.task.auto_start_claimed", ContentPolicyObject(pid), map[string]any{
			"handoff_id": handoffID, "officer": officer, "host": host, "repo": repo, "used_this_week": used + 1, "max_starts_per_week": max})
	})
	return pid, err
}

// ReleaseHandoffAutoStart gives hand-off handoffID's claim back (the start it
// was for did not happen: the owner's card is filed instead).
func (s *PGStore) ReleaseHandoffAutoStart(ctx context.Context, handoffID int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE officer_task_handoffs SET auto_started_policy_id = NULL, auto_started_at = NULL
		WHERE id = $1 AND owner_id = `+principalOwner, handoffID)
	return err
}

// HandoffAutoStartHolds re-reads, at the start itself, that hand-off
// handoffID was claimed by policy pid and that pid is STILL enabled,
// unexpired, auto-starting, and names officer, host and repo: the start
// believes muster's rows, never the context that carried the claim.
func (s *PGStore) HandoffAutoStartHolds(ctx context.Context, handoffID, pid int64, officer, host, repo string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM officer_task_handoffs h JOIN plugin_content_policies p ON p.id = h.auto_started_policy_id
		WHERE h.id = $1 AND h.owner_id = `+principalOwner+` AND p.id = $2 AND h.officer = $3 AND p.author_officer = $3 AND p.trusted_host = $4
		  AND p.auto_start AND lower(p.auto_start_repo) = lower($5) AND p.status = 'enabled' AND p.expires_at > now()
		  AND h.auto_started_at > now() - interval '1 hour')`, handoffID, pid, officer, host, repo).Scan(&ok)
	return ok, err
}

