package builtin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/officers"
)

// --- the ask contract's per-officer state (migration 0247) ---------------------

// AskContractGate is the mode owner's officer's ask, checked at now with or
// without a problem (violated), is judged under — warn or refuse — with the
// officer's warn_until (zero for none). It applies
// officers.NextAskContractState under a lock on the officer's row and stores
// the result, so two asks racing count once each. An officer with no row
// (declared outside the store) is judged under warn and nothing is stored.
func (s *Store) AskContractGate(ctx context.Context, owner int64, officer string, now time.Time, violated bool) (mode string, warnUntil time.Time, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var st officers.AskContractState
	var day *time.Time
	err = tx.QueryRow(ctx, `SELECT ask_contract, ask_contract_warn_until, ask_contract_clean_days, ask_contract_day, ask_contract_day_dirty
		FROM officer_defs WHERE owner_id = $1 AND officer = $2 FOR UPDATE`, owner, officer).
		Scan(&st.Mode, &st.WarnUntil, &st.CleanDays, &day, &st.DayDirty)
	if errors.Is(err, pgx.ErrNoRows) {
		return officers.AskContractWarn, time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	if day != nil {
		st.Day = day.UTC().Format(time.DateOnly)
	}
	next, mode := officers.NextAskContractState(st, now, violated)
	if next != st {
		var nextDay any
		if next.Day != "" {
			nextDay = next.Day
		}
		if _, err := tx.Exec(ctx, `UPDATE officer_defs SET ask_contract = $3, ask_contract_clean_days = $4, ask_contract_day = $5::date, ask_contract_day_dirty = $6
			WHERE owner_id = $1 AND officer = $2`, owner, officer, next.Mode, next.CleanDays, nextDay, next.DayDirty); err != nil {
			return "", time.Time{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", time.Time{}, err
	}
	return mode, next.WarnUntil, nil
}

// AskContractPolicy is an officer's ask contract settings as its owner sees
// and sets them (PUT /api/officers/defs/{officer}/ask-contract).
type AskContractPolicy struct {
	Officer   string    `json:"officer"`
	Mode      string    `json:"mode"`
	WarnUntil time.Time `json:"warn_until"`
	CleanDays int       `json:"clean_days"`
	// ApplyNoAnswerDefault is THE NO-ANSWER POLICY SWITCH: on, an expired
	// decision ask whose on_expiry names an option (or "drop") is settled
	// with it (officers.PlanAskExpiry); off (the default), it comes back to
	// the owner.
	ApplyNoAnswerDefault bool `json:"apply_no_answer_default"`
}

// SetAskContractPolicy sets owner's officer's ask contract mode (nil: kept)
// and no-answer policy switch (nil: kept), and answers the settings. Moving
// back to warn restarts the clean-day count.
func (s *Store) SetAskContractPolicy(ctx context.Context, owner int64, officer string, mode *string, applyDefault *bool) (AskContractPolicy, error) {
	if mode != nil && *mode != officers.AskContractWarn && *mode != officers.AskContractRefuse {
		return AskContractPolicy{}, fmt.Errorf("%w: mode %q is not warn or refuse", ErrInvalid, *mode)
	}
	var p AskContractPolicy
	err := s.pool.QueryRow(ctx, `UPDATE officer_defs SET
			ask_contract = coalesce($3, ask_contract),
			ask_contract_clean_days = CASE WHEN $3 = 'warn' THEN 0 ELSE ask_contract_clean_days END,
			ask_contract_day = CASE WHEN $3 = 'warn' THEN NULL ELSE ask_contract_day END,
			ask_contract_day_dirty = CASE WHEN $3 = 'warn' THEN false ELSE ask_contract_day_dirty END,
			apply_no_answer_default = coalesce($4, apply_no_answer_default), updated_at = now()
		WHERE owner_id = $1 AND officer = $2
		RETURNING officer, ask_contract, ask_contract_warn_until, ask_contract_clean_days, apply_no_answer_default`, owner, officer, mode, applyDefault).
		Scan(&p.Officer, &p.Mode, &p.WarnUntil, &p.CleanDays, &p.ApplyNoAnswerDefault)
	if errors.Is(err, pgx.ErrNoRows) {
		return AskContractPolicy{}, ErrNotFound
	}
	if err != nil {
		return AskContractPolicy{}, classify(err)
	}
	return p, nil
}
