package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// A TYPE MANAGED IN GIT (migration 0195; docs/officers-builtin.md "A type
// managed in git").
//
// A type can be MARKED MANAGED, with a managed_source (free text: where its
// charter lives, e.g. a repository path). While it is, its charter, name and
// policy are its RECONCILER's to write and nobody else's: the person editing
// it on its page, `muster officer type put` with an ordinary token, a team's
// type form, a declared officer's edit — every one is refused with
// ManagedError, naming the source, so the edit is made in git.
//
// 🔴 THE LOCK IS THE DATABASE'S (0195's officer_types_managed_lock), NOT A
// CHECK EACH WRITER REMEMBERS. Every statement that changes a managed row's
// charter, name, policy, key or owner, or deletes it, is refused by
// Postgres, so a writer added later is refused the day it is written. The
// statements that pass do so only inside a transaction unlockTx opened, and
// unlockTx is called from exactly two methods here:
//
//   - ReconcileType: the reconciler's put (internal/api admits it only for a
//     personal token of scope officer-reconcile), which may also mark the
//     type managed, or re-point its source;
//   - UnmanageType: unmarking, which internal/api admits only for that same
//     token. There is no other way out of the lock — not the owner's page,
//     not a full token (operator decision: muster never holds an edit git
//     does not).
//
// managed_ledger_test.go's ledger pins both sets.
//
// Marking and unmarking are audited in the same transaction as the change
// (audit_log officer.type.manage / officer.type.unmanage), so neither is
// ever without its record.
// ---------------------------------------------------------------------------

// MaxManagedSourceRunes bounds a managed_source (0195's CHECK).
const MaxManagedSourceRunes = 500

// Audit actions of a type's managed state.
const (
	AuditTypeManage   = "officer.type.manage"
	AuditTypeUnmanage = "officer.type.unmanage"
)

// ErrManaged is a write a managed type refuses (ManagedError says where it is
// managed).
var ErrManaged = errors.New("builtin: the officer type is managed in git")

// ErrManageRefused is a write that would mark, re-point or unmark a type's
// managed state without the reconciler's unlock.
var ErrManageRefused = errors.New("builtin: only the officer type's reconciler marks or unmarks it managed")

// ManagedError is a write refused because the type is managed in git at
// Source. errors.Is(err, ErrManaged) holds for it.
type ManagedError struct {
	Key, Source string
}

func (e *ManagedError) Error() string {
	return fmt.Sprintf("officer type %s is managed in git at %s; change it there", e.Key, e.Source)
}

// Is makes a ManagedError an ErrManaged.
func (e *ManagedError) Is(target error) bool { return target == ErrManaged }

// The lock's SQLSTATEs (0195).
const (
	sqlstateManaged       = "MU423"
	sqlstateManageRefused = "MU403"
)

// classifyManaged is the lock's refusal as the store's error, ok false for
// any other error.
func classifyManaged(err error) (error, bool) {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return nil, false
	}
	switch pg.Code {
	case sqlstateManaged:
		return &ManagedError{Key: pg.Hint, Source: pg.Detail}, true
	case sqlstateManageRefused:
		return fmt.Errorf("%w: %s", ErrManageRefused, pg.Hint), true
	}
	return nil, false
}

// CheckManagedSource is the store's rule for a managed_source: trimmed, 1 to
// MaxManagedSourceRunes characters of valid text on one line. It answers the
// trimmed source.
func CheckManagedSource(src string) (string, error) {
	src = strings.TrimSpace(src)
	switch {
	case src == "":
		return "", fmt.Errorf("%w: managed_source is empty: say where the type is managed", ErrInvalid)
	case !utf8.ValidString(src):
		return "", fmt.Errorf("%w: managed_source is not valid text", ErrInvalid)
	case strings.ContainsAny(src, "\r\n"):
		return "", fmt.Errorf("%w: managed_source is one line", ErrInvalid)
	case utf8.RuneCountInString(src) > MaxManagedSourceRunes:
		return "", fmt.Errorf("%w: managed_source is over %d characters", ErrInvalid, MaxManagedSourceRunes)
	}
	return src, nil
}

// unlockSetting is the transaction-local setting 0195's lock reads. Spelled
// once in Go: here.
const unlockSetting = "muster.officer_type_unlock"

// unlockTx opens a transaction in which 0195's lock lets a managed type be
// written and its managed state changed. 🔴 THE ONLY PLACE THE LOCK IS
// OPENED: ReconcileType and UnmanageType are its only callers (the ledger in
// managed_ledger_test.go), and each is reached only behind internal/api's check of
// who is asking. set_config(…, true) holds for this transaction only.
func (s *Store) unlockTx(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('`+unlockSetting+`', 'on', true)`); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, err
	}
	return tx, nil
}

// auditManaged writes action's audit_log row for owner's type key inside tx,
// as the acting principal (a team's row names the team as well).
func auditManaged(ctx context.Context, tx pgx.Tx, owner int64, action, key string, detail map[string]any) error {
	p := authz.MustFrom(ctx)
	by := users.Actor{UserID: p.UserID, Via: p.Via}
	detail["key"], detail["owner"] = key, owner
	if owner != p.UserID {
		return users.AuditTeamTx(ctx, tx, by, owner, action, "officer_type:"+key, detail)
	}
	return users.AuditTx(ctx, tx, by, action, "officer_type:"+key, detail)
}

// ReconcileType is the RECONCILER'S put of owner's type t: PutType's write
// (a changed charter bumps charter_version; identical content keeps it),
// allowed on a managed type. A non-empty source also marks the type managed
// at source (CheckManagedSource), or re-points it there — audited
// (AuditTypeManage) when the source changes, and only then; "" leaves its
// managed state as it is. Answers the stored type.
//
// 🔴 internal/api calls it only for a personal token of scope
// officer-reconcile (the ledger in managed_ledger_test.go).
func (s *Store) ReconcileType(ctx context.Context, owner int64, t Type, source string) (TypeInfo, error) {
	if source != "" {
		var err error
		if source, err = CheckManagedSource(source); err != nil {
			return TypeInfo{}, err
		}
	}
	policy := t.Policy
	if len(policy) == 0 {
		policy = json.RawMessage(`{}`)
	}
	tx, err := s.unlockTx(ctx)
	if err != nil {
		return TypeInfo{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, putTypeSQL, owner, t.Key, t.Name, t.Charter, policy); err != nil {
		return TypeInfo{}, classify(err)
	}
	if source != "" {
		var prev *string
		err := tx.QueryRow(ctx, `UPDATE officer_types t SET managed_source = $3, managed_at = now(), managed_by = $4
			FROM (SELECT managed_source FROM officer_types WHERE owner_id = $1 AND key = $2 FOR UPDATE) old
			WHERE t.owner_id = $1 AND t.key = $2 AND t.managed_source IS DISTINCT FROM $3
			RETURNING old.managed_source`, owner, t.Key, source, authz.MustFrom(ctx).UserID).Scan(&prev)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// Already managed at source: nothing to record.
		case err != nil:
			return TypeInfo{}, classify(err)
		default:
			detail := map[string]any{"source": source}
			if prev != nil {
				detail["previous_source"] = *prev
			}
			if err := auditManaged(ctx, tx, owner, AuditTypeManage, t.Key, detail); err != nil {
				return TypeInfo{}, err
			}
		}
	}
	got, err := getType(ctx, tx, owner, t.Key)
	if err != nil {
		return TypeInfo{}, err
	}
	return got, tx.Commit(ctx)
}

// UnmanageType unmarks owner's type key: it is an ordinary type again, which
// any writer may change. Audited (AuditTypeUnmanage, with the source it was
// managed at) when it was managed; a type that is not is answered as it is,
// with nothing recorded. ErrNotFound for a type owner does not have.
//
// 🔴 internal/api calls it only for a personal token of scope
// officer-reconcile (the ledger in managed_ledger_test.go): unmarking is how
// "unlock, edit, relock" would bypass the lock, so it is never an ordinary
// token's, and no page offers it.
func (s *Store) UnmanageType(ctx context.Context, owner int64, key string) (TypeInfo, error) {
	tx, err := s.unlockTx(ctx)
	if err != nil {
		return TypeInfo{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var prev string
	err = tx.QueryRow(ctx, `UPDATE officer_types t SET managed_source = NULL, managed_at = NULL, managed_by = NULL
		FROM (SELECT managed_source FROM officer_types WHERE owner_id = $1 AND key = $2 FOR UPDATE) old
		WHERE t.owner_id = $1 AND t.key = $2 AND t.managed_source IS NOT NULL
		RETURNING old.managed_source`, owner, key).Scan(&prev)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return TypeInfo{}, classify(err)
	default:
		if err := auditManaged(ctx, tx, owner, AuditTypeUnmanage, key, map[string]any{"source": prev}); err != nil {
			return TypeInfo{}, err
		}
	}
	got, err := getType(ctx, tx, owner, key)
	if err != nil {
		return TypeInfo{}, err
	}
	return got, tx.Commit(ctx)
}
