package attention

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/fence"
)

// AN ASK'S HEADLINE (migration 0220; docs/attention.md "The headline"): one
// plain-text line of at most MaxHeadlineRunes that says what the ask needs,
// drawn above the options on the Asks card, the top of the ask page and the
// notification's first line, with the full question behind "Read more".
//
// TWO COLUMNS, NEVER ONE, so an AI's words are never shown as the asker's:
//
//   - Headline is the ASKER's own: attention_ask's or officer_ask_person's
//     `headline` argument (New.Headline).
//   - HeadlineSummary is muster's one-line SUMMARY of the question, made by a
//     model after the ask is filed (internal/api ask_headline.go), only when
//     the asker gave none. It is untrusted text: every surface escapes it and
//     marks it as a summary. Written by one conditional UPDATE
//     (SetHeadlineSummary), only while the ask is open and has no headline of
//     either kind.

// MaxHeadlineRunes bounds both columns (0220's CHECKs).
const MaxHeadlineRunes = 80

// CleanHeadline is s as an ask stores it: one line (every run of space and
// line breaks folded to one space), control and invisible characters
// replaced (fence.Sanitize), trimmed, and cut to MaxHeadlineRunes with "…"
// when longer. "" for a blank one.
//
// A long headline is CUT, not refused: a missing or over-long one must never
// cost the asker its question (the tool says it is required, and accepts the
// question without it).
func CleanHeadline(s string) string {
	// Folded BEFORE it is sanitised: Sanitize draws a line break as " ⏎ ".
	s = strings.TrimSpace(fence.Sanitize(strings.Join(strings.Fields(s), " ")))
	if utf8.RuneCountInString(s) <= MaxHeadlineRunes {
		return s
	}
	// fence.Cut keeps n runes and adds "…": n+1 in all.
	return fence.Cut(s, MaxHeadlineRunes-1)
}

// SetHeadlineSummary implements Store under the caller's principal
// (row-level security: another owner's ask is not found, as a missing one
// is).
//
// 🔴 ONE CONDITIONAL UPDATE: the ask must still be open and unexpired, a
// question (never a notice), and carry NO headline of either kind — a summary
// never replaces the asker's own words, and is written once. ok is false,
// with nothing written, otherwise (or when nothing is left once cleaned).
func (s *PGStore) SetHeadlineSummary(ctx context.Context, id int64, summary string) (Ask, bool, error) {
	summary = CleanHeadline(summary)
	if summary == "" {
		cur, err := s.Get(ctx, id)
		return cur, false, err
	}
	a, err := scan(s.pool.QueryRow(ctx, `UPDATE attention_asks SET headline_summary = $2
		WHERE id = $1 AND status = 'open' AND expires_at > now() AND kind = 'ask' AND headline = '' AND headline_summary = ''
		RETURNING `+cols, id, summary))
	if errors.Is(err, pgx.ErrNoRows) {
		cur, gerr := s.Get(ctx, id)
		return cur, false, gerr
	}
	if err != nil {
		return Ask{}, false, err
	}
	return a, true, nil
}
