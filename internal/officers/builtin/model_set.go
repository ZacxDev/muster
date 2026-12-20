package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S MODEL, CHOSEN ON ITS PAGE (officer_defs.model_set, 0256; the
// declared officer's own officer_defs.model, 0136)
//
// Its owner — or, for a team's officer, a manager of the team (the def's own
// row-level security and share class decide) — chooses the model its
// instances run:
//
//   - an officer this server's own settings declare (its def has no runtime):
//     model_set, which takes precedence over the declared `model`
//     (MUSTER_OFFICERS) until it is cleared. Readers apply it through
//     officers.Officer.WithModelSet.
//   - an officer declared in the database: its declaration's own model, the
//     column its edit form writes — one value, not a second one beside it.
// ---------------------------------------------------------------------------

// ModelAuditAction is the audit_log action of a change of an officer's model.
const ModelAuditAction = "officer.model"

// ModelSetResult is what SetModel changed.
type ModelSetResult struct {
	// Declared: the officer is declared in the database, so its declaration's
	// own model was written (not model_set).
	Declared bool
	// Changed: the stored value moved (a write of what is already stored
	// changes nothing and writes no audit row).
	Changed bool
}

// SetModel sets owner's officer's model to model, as ctx's principal —
// row-level security and the def's share class decide who may (its owner; a
// manager of its team). For an officer this server's settings declare it is
// model_set (nil: none, so the declared model applies again); for one
// declared in the database it is its declaration's model (nil: the account's
// default, as ""). A value that is not a model name is ErrInvalid; an officer
// with no def the principal may write, ErrNotFound. For a personal officer
// (audit) a change appends the audit_log row naming via in the same
// transaction.
func (s *Store) SetModel(ctx context.Context, owner int64, officer string, model *string, via string, audit bool) (ModelSetResult, error) {
	var res ModelSetResult
	if model != nil {
		m := strings.TrimSpace(*model)
		if m != "" {
			if err := officers.ValidModel(m); err != nil || len(m) > 200 {
				return res, fmt.Errorf("%w: that is not a model this officer can run", ErrInvalid)
			}
		}
		model = &m
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var declModel string
	var oldSet *string
	if err := tx.QueryRow(ctx, `SELECT runtime IS NOT NULL, model, model_set FROM officer_defs WHERE owner_id = $1 AND officer = $2 FOR UPDATE`,
		owner, officer).Scan(&res.Declared, &declModel, &oldSet); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, ErrNotFound
		}
		return res, classify(err)
	}
	var old, next any
	var update string
	if res.Declared {
		m := ""
		if model != nil {
			m = *model
		}
		old, next, res.Changed = declModel, m, declModel != m
		update = `UPDATE officer_defs SET model = $3, updated_at = now() WHERE owner_id = $1 AND officer = $2`
	} else {
		old, next = oldSet, model
		res.Changed = (oldSet == nil) != (model == nil) || (oldSet != nil && *oldSet != *model)
		update = `UPDATE officer_defs SET model_set = $3, updated_at = now() WHERE owner_id = $1 AND officer = $2`
	}
	if !res.Changed {
		return res, nil
	}
	tag, err := tx.Exec(ctx, update, owner, officer, next)
	if err != nil {
		return res, classify(err)
	}
	if tag.RowsAffected() == 0 {
		return res, ErrNotFound
	}
	if audit {
		detail, _ := json.Marshal(map[string]any{"officer": officer, "officer_owner": owner, "declared_in_database": res.Declared, "old_model": old, "new_model": next})
		if _, err := tx.Exec(ctx, `INSERT INTO audit_log (user_id, via, action, object, detail) VALUES ($1, $2, $3, $4, $5::jsonb)`,
			owner, via, ModelAuditAction, "officer_def:"+officer, detail); err != nil {
			return res, err
		}
	}
	return res, tx.Commit(ctx)
}

// ModelSets is every model chosen on the page of an officer this server's
// settings declare, read under ctx's principal (the roster reads it as the
// system): its owner and id to the model ("" the account's default). An
// officer absent from the map runs its declared model.
func (s *Store) ModelSets(ctx context.Context) (map[OfficerRef]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT owner_id, officer, model_set FROM officer_defs WHERE model_set IS NOT NULL AND runtime IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[OfficerRef]string{}
	for rows.Next() {
		var ref OfficerRef
		var m string
		if err := rows.Scan(&ref.Owner, &ref.Officer, &m); err != nil {
			return nil, err
		}
		out[ref] = m
	}
	return out, rows.Err()
}
