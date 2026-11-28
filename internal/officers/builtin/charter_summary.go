package builtin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// AN OFFICER TYPE'S CHARTER SUMMARY (migration 0194): two or three sentences
// in plain words, written by a model FROM one charter_version and stored
// beside the version it summarises, so the officer page's head can say what
// the officer does without the person reading the whole charter.
//
// The rules, each pinned by a test (charter_summary_pg_test.go):
//
//   - ONE SUMMARY PER VERSION. A type is due when it has a charter and its
//     charter_summary_version is not its charter_version. A type already
//     summarised at its current version is never summarised again — however
//     often a pass runs or a charter is re-saved unchanged (a re-save does not
//     bump the version: SetCharter, PutType).
//   - A FAILURE KEEPS THE PREVIOUS SUMMARY. The model failing (no key, a
//     refusal, an answer that is not a summary) writes only
//     charter_summary_error; the summary and its version stay as they were.
//   - A SUMMARY IS STORED ONLY FOR THE VERSION IT WAS WRITTEN FROM: if the
//     charter changed while the model was answering, the answer is dropped
//     and the next pass summarises the new version.
//   - CLAIMED, SO TWO REPLICAS DO NOT PAY TWICE: a pass claims a version
//     (charter_summary_attempt_version/_at) before calling the model; another
//     pass skips it until CharterSummaryBackoff has passed. That is also the
//     retry delay after a failure.
//   - BACKFILL IS THE SAME RULE: a type created before 0194 has version 0 for
//     its summary, so it is due like any changed one.
// ---------------------------------------------------------------------------

// MaxCharterSummaryRunes bounds a stored summary (0194's CHECK is 1000; a
// summary longer than this is cut at a sentence end by CleanCharterSummary).
const MaxCharterSummaryRunes = 600

// maxSummaryErrorRunes bounds charter_summary_error (0194's CHECK is 300).
const maxSummaryErrorRunes = 240

// CharterSummaryBackoff is how long a claimed version is left alone: the time
// one attempt may take, and the wait before a failed version is tried again.
const CharterSummaryBackoff = 15 * time.Minute

// CharterSummaryBatch bounds one pass.
const CharterSummaryBatch = 20

// ErrEmptySummary is a model answer with no text in it.
var ErrEmptySummary = errors.New("builtin: the charter summary is empty")

// CharterSummaryJob is one type a pass claimed: whose, which, and the charter
// text and version to summarise.
type CharterSummaryJob struct {
	Owner   int64
	Key     string
	Charter string
	Version int
}

// CharterSummarizeFunc writes a summary of charter for owner (whose model
// key it spends). Its answer is cleaned (CleanCharterSummary) before it is
// stored.
type CharterSummarizeFunc func(ctx context.Context, owner int64, charter string) (string, error)

// CharterSummaryPass is what one SummarizeCharters did.
type CharterSummaryPass struct {
	// Written are the jobs whose summary was stored; Failed those whose model
	// call failed (their error recorded, their previous summary kept); Stale
	// those whose charter changed while the model answered (dropped).
	Written, Failed, Stale []CharterSummaryJob
}

// ClaimCharterSummaries claims at most limit types due a summary (above) at
// now and answers them. ctx must act for every owner (the system scope).
func (s *Store) ClaimCharterSummaries(ctx context.Context, now time.Time, limit int) ([]CharterSummaryJob, error) {
	if limit <= 0 || limit > 200 {
		limit = CharterSummaryBatch
	}
	rows, err := s.pool.Query(ctx, `UPDATE officer_types t
		SET charter_summary_attempt_version = t.charter_version, charter_summary_attempt_at = $1
		WHERE t.id IN (SELECT d.id FROM officer_types d
			WHERE d.charter <> '' AND d.charter_summary_version <> d.charter_version
			  AND (d.charter_summary_attempt_version <> d.charter_version
			       OR d.charter_summary_attempt_at IS NULL OR d.charter_summary_attempt_at <= $2)
			ORDER BY d.updated_at, d.id LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING t.owner_id, t.key, t.charter, t.charter_version`, now, now.Add(-CharterSummaryBackoff), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (CharterSummaryJob, error) {
		var j CharterSummaryJob
		err := r.Scan(&j.Owner, &j.Key, &j.Charter, &j.Version)
		return j, err
	})
}

// RecordCharterSummary stores text as owner's type key's summary of version,
// clearing the last error — only while version is still the type's
// charter_version (stored false otherwise: the charter moved on). ctx must
// act for owner or every owner.
func (s *Store) RecordCharterSummary(ctx context.Context, owner int64, key string, version int, text string, now time.Time) (stored bool, err error) {
	clean, err := CleanCharterSummary(text)
	if err != nil {
		return false, err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE officer_types SET charter_summary = $4, charter_summary_version = $3,
			charter_summary_at = $5, charter_summary_error = NULL
		WHERE owner_id = $1 AND key = $2 AND charter_version = $3`, owner, key, version, clean, now)
	if err != nil {
		return false, classify(err)
	}
	return tag.RowsAffected() == 1, nil
}

// RecordCharterSummaryError records why the attempt at owner's type key's
// version failed, and NOTHING ELSE: the summary it had is kept.
func (s *Store) RecordCharterSummaryError(ctx context.Context, owner int64, key string, version int, why string) error {
	_, err := s.pool.Exec(ctx, `UPDATE officer_types SET charter_summary_error = $4
		WHERE owner_id = $1 AND key = $2 AND charter_summary_attempt_version = $3`, owner, key, version, clampRunes(oneLineText(why), maxSummaryErrorRunes))
	return err
}

// SummarizeCharters is one pass: claim the due types (ClaimCharterSummaries),
// ask fn for each one's summary, and store it or its error. ctx must act for
// every owner; fn is called with it, and acts for the job's owner itself.
func (s *Store) SummarizeCharters(ctx context.Context, now time.Time, limit int, fn CharterSummarizeFunc) (CharterSummaryPass, error) {
	var pass CharterSummaryPass
	jobs, err := s.ClaimCharterSummaries(ctx, now, limit)
	if err != nil {
		return pass, err
	}
	var errs []error
	for _, j := range jobs {
		text, ferr := fn(ctx, j.Owner, j.Charter)
		if ferr == nil {
			var stored bool
			stored, ferr = s.RecordCharterSummary(ctx, j.Owner, j.Key, j.Version, text, now)
			if ferr == nil {
				if stored {
					pass.Written = append(pass.Written, j)
				} else {
					pass.Stale = append(pass.Stale, j)
				}
				continue
			}
		}
		pass.Failed = append(pass.Failed, j)
		if rerr := s.RecordCharterSummaryError(ctx, j.Owner, j.Key, j.Version, ferr.Error()); rerr != nil {
			errs = append(errs, fmt.Errorf("type %s of %d: record its summary error: %w", j.Key, j.Owner, rerr))
		}
	}
	return pass, errors.Join(errs...)
}

// CleanCharterSummary is a model's summary as it is stored: one paragraph
// (its whitespace collapsed), at most MaxCharterSummaryRunes — cut after the
// last full sentence that fits, else at a word, with an ellipsis.
// ErrEmptySummary for an answer with no text.
func CleanCharterSummary(text string) (string, error) {
	t := strings.Join(strings.Fields(text), " ")
	if t == "" {
		return "", ErrEmptySummary
	}
	if !utf8.ValidString(t) {
		return "", fmt.Errorf("%w: the charter summary is not valid text", ErrInvalid)
	}
	r := []rune(t)
	if len(r) <= MaxCharterSummaryRunes {
		return t, nil
	}
	cut := string(r[:MaxCharterSummaryRunes])
	if i := strings.LastIndexAny(cut, ".!?"); i > MaxCharterSummaryRunes/3 {
		return cut[:i+1], nil
	}
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return cut + "…", nil
}

func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }

func clampRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
