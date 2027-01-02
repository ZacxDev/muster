package builtin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/officers"
)

// --- the ask contract's per-officer state (migration 0251) ---------------------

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

// The no-answer default's override (officer_defs.apply_no_answer_default):
// automatic (NULL — applied NoAnswerShowFor after the officer's first contract
// ask, officers.NoAnswerDefaultFrom), forced on, or forced off (a rollback).
const (
	NoAnswerDefaultAuto = "auto"
	NoAnswerDefaultOn   = "on"
	NoAnswerDefaultOff  = "off"
)

// AskContractPolicy is an officer's ask contract settings as its owner sees
// and sets them (PUT /api/officers/defs/{officer}/ask-contract).
type AskContractPolicy struct {
	Officer   string    `json:"officer"`
	Mode      string    `json:"mode"`
	WarnUntil time.Time `json:"warn_until"`
	CleanDays int       `json:"clean_days"`
	// NoAnswerDefault is the override: auto, on or off.
	NoAnswerDefault string `json:"no_answer_default"`
	// FirstShown is when the officer's first contract ask was filed (zero:
	// none yet); DefaultsApplyFrom when its no-answer defaults apply (zero
	// with DefaultsNever: not until then).
	FirstShown        time.Time `json:"first_shown,omitzero"`
	DefaultsApplyFrom time.Time `json:"defaults_apply_from,omitzero"`
	DefaultsNever     bool      `json:"defaults_never,omitempty"`
}

// SetAskContractPolicy sets owner's officer's ask contract mode (nil: kept)
// and no-answer default override (nil: kept; NoAnswerDefaultAuto clears it),
// and answers the settings. Moving back to warn restarts the clean-day count
// and opens a new 14-day warn window (or it would flip straight back).
func (s *Store) SetAskContractPolicy(ctx context.Context, owner int64, officer string, mode, noAnswer *string) (AskContractPolicy, error) {
	if mode != nil && *mode != officers.AskContractWarn && *mode != officers.AskContractRefuse {
		return AskContractPolicy{}, fmt.Errorf("%w: mode %q is not warn or refuse", ErrInvalid, *mode)
	}
	keep, override := true, (*bool)(nil)
	if noAnswer != nil {
		keep = false
		switch *noAnswer {
		case NoAnswerDefaultAuto:
		case NoAnswerDefaultOn, NoAnswerDefaultOff:
			on := *noAnswer == NoAnswerDefaultOn
			override = &on
		default:
			return AskContractPolicy{}, fmt.Errorf("%w: no_answer_default %q is not auto, on or off", ErrInvalid, *noAnswer)
		}
	}
	var p AskContractPolicy
	var ov *bool
	var first *time.Time
	err := s.pool.QueryRow(ctx, `UPDATE officer_defs SET
			ask_contract = coalesce($3, ask_contract),
			-- back to warn is a NEW warn window, so the rollback sticks
			ask_contract_warn_until = CASE WHEN $3 = 'warn' THEN now() + interval '14 days' ELSE ask_contract_warn_until END,
			ask_contract_clean_days = CASE WHEN $3 = 'warn' THEN 0 ELSE ask_contract_clean_days END,
			ask_contract_day = CASE WHEN $3 = 'warn' THEN NULL ELSE ask_contract_day END,
			ask_contract_day_dirty = CASE WHEN $3 = 'warn' THEN false ELSE ask_contract_day_dirty END,
			apply_no_answer_default = CASE WHEN $4 THEN apply_no_answer_default ELSE $5 END, updated_at = now()
		WHERE owner_id = $1 AND officer = $2
		RETURNING officer, ask_contract, ask_contract_warn_until, ask_contract_clean_days, apply_no_answer_default, ask_contract_first_shown`,
		owner, officer, mode, keep, override).
		Scan(&p.Officer, &p.Mode, &p.WarnUntil, &p.CleanDays, &ov, &first)
	if errors.Is(err, pgx.ErrNoRows) {
		return AskContractPolicy{}, ErrNotFound
	}
	if err != nil {
		return AskContractPolicy{}, classify(err)
	}
	p.NoAnswerDefault = NoAnswerDefaultAuto
	if ov != nil {
		p.NoAnswerDefault = map[bool]string{true: NoAnswerDefaultOn, false: NoAnswerDefaultOff}[*ov]
	}
	if first != nil {
		p.FirstShown = *first
	}
	p.DefaultsApplyFrom, p.DefaultsNever = officers.NoAnswerDefaultFrom(ov, p.FirstShown)
	return p, nil
}

// ContractState is what a new ask's no-answer snapshot is taken from, READ
// ONLY (officers.DefaultSnapshot): owner's officer's override as it is now
// and its first contract ask's time (zero: none yet). Nothing is recorded:
// ContractShown does that once the ask is filed. An officer with no row:
// override off (never).
func (s *Store) ContractState(ctx context.Context, owner int64, officer string) (override *bool, firstShown time.Time, err error) {
	off := false
	var first *time.Time
	err = s.pool.QueryRow(ctx, `SELECT apply_no_answer_default, ask_contract_first_shown FROM officer_defs WHERE owner_id = $1 AND officer = $2`,
		owner, officer).Scan(&override, &first)
	if errors.Is(err, pgx.ErrNoRows) {
		return &off, time.Time{}, nil
	}
	if err != nil {
		return &off, time.Time{}, err
	}
	if first != nil {
		firstShown = *first
	}
	return override, firstShown, nil
}

// ContractShown records that owner's officer filed a contract ask at now —
// the first one starts its show-only period (ask_contract_first_shown,
// never moved again) — and answers what a new ask's no-answer snapshot is
// taken from (officers.DefaultSnapshot): the override as it is now and the
// first contract ask's time. An officer with no row: override off (never).
func (s *Store) ContractShown(ctx context.Context, owner int64, officer string, now time.Time) (override *bool, firstShown time.Time, err error) {
	off := false
	err = s.pool.QueryRow(ctx, `UPDATE officer_defs SET ask_contract_first_shown = coalesce(ask_contract_first_shown, $3)
		WHERE owner_id = $1 AND officer = $2 RETURNING apply_no_answer_default, ask_contract_first_shown`, owner, officer, now).Scan(&override, &firstShown)
	if errors.Is(err, pgx.ErrNoRows) {
		return &off, time.Time{}, nil
	}
	if err != nil {
		return &off, time.Time{}, err
	}
	return override, firstShown, nil
}

// NoAnswerDefaultsOff is which of owner's officers ids have their no-answer
// defaults switched OFF now (apply_no_answer_default false): what a card of
// an ask filed before the switch reads (officers.ApplyAtExpiry).
func (s *Store) NoAnswerDefaultsOff(ctx context.Context, owner int64, ids []string) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT officer FROM officer_defs WHERE owner_id = $1 AND officer = ANY($2) AND apply_no_answer_default = false`, owner, ids)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}
