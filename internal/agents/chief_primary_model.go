package agents

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// PrimaryModel is the runtime and model the owner chose for the chief's
// PRIMARY chat (migration 0238: agents.chief_primary_runtime and
// agents.chief_primary_model). The zero value is no choice: the chief's own
// default, as before 0238.
type PrimaryModel struct {
	// Runtime is SessionRuntimeClaudeCode or SessionRuntimeOpencode; "" none.
	Runtime string
	// Model is the session model as stored (a Claude model, or
	// "openrouter/<id>"); "" with no Runtime.
	Model string
}

// Set reports whether a choice is stored.
func (p PrimaryModel) Set() bool { return p.Runtime != "" }

// Is reports whether session sess runs on this choice: the same runtime and
// the same model. False for no choice.
func (p PrimaryModel) Is(sess ChatSession) bool {
	return p.Set() && sess.Runtime == p.Runtime && sess.Model == p.Model
}

// OnOpenRouter reports whether the choice is an OpenRouter model (the opencode
// runtime).
func (p PrimaryModel) OnOpenRouter() bool {
	return p.Runtime == SessionRuntimeOpencode && SessionOnOpenRouter(p.Model)
}

// ErrPrimaryModelShape refuses a choice whose runtime is not one muster names,
// or a runtime without a model.
var ErrPrimaryModelShape = errors.New("a primary model is a session runtime (claude-code or opencode) with a model")

// PrimaryModelStore is the chief's primary-model choice (migration 0238).
// PGStore implements it; every statement runs under the caller's principal,
// so the agents table's own row-level security confines it to the caller's
// agents. The CALLER checks the pair a choice may be (internal/api's
// runtimeSessionModel); the store checks only its shape.
type PrimaryModelStore interface {
	// ChiefPrimaryModel is agentID's choice; the zero value for none, and for
	// an agent the caller cannot see.
	ChiefPrimaryModel(ctx context.Context, agentID int64) (PrimaryModel, error)
	// SetChiefPrimaryModel stores agentID's choice; the zero value clears it.
	// pgx.ErrNoRows when the agent is not visible to the caller.
	SetChiefPrimaryModel(ctx context.Context, agentID int64, p PrimaryModel) error
}

// ChiefPrimaryModel implements PrimaryModelStore.
func (s *PGStore) ChiefPrimaryModel(ctx context.Context, agentID int64) (PrimaryModel, error) {
	var rt, model *string
	err := s.pool.QueryRow(ctx, `SELECT chief_primary_runtime, chief_primary_model FROM agents WHERE id = $1`, agentID).Scan(&rt, &model)
	if errors.Is(err, pgx.ErrNoRows) {
		return PrimaryModel{}, nil
	}
	if err != nil {
		return PrimaryModel{}, err
	}
	if rt == nil || model == nil {
		return PrimaryModel{}, nil
	}
	return PrimaryModel{Runtime: *rt, Model: *model}, nil
}

// SetChiefPrimaryModel implements PrimaryModelStore.
func (s *PGStore) SetChiefPrimaryModel(ctx context.Context, agentID int64, p PrimaryModel) error {
	var rt, model *string
	if p.Set() {
		if (p.Runtime != SessionRuntimeClaudeCode && p.Runtime != SessionRuntimeOpencode) || p.Model == "" {
			return ErrPrimaryModelShape
		}
		rt, model = &p.Runtime, &p.Model
	} else if p.Model != "" {
		return ErrPrimaryModelShape
	}
	tag, err := s.pool.Exec(ctx, `UPDATE agents SET chief_primary_runtime = $2, chief_primary_model = $3 WHERE id = $1`,
		agentID, rt, model)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	return nil
}
