package focus

import (
	"context"
)

// ANOTHER SESSION'S NAME OR TITLE, COPIED WHOLE (docs/focus.md#what-the-summarizer-must-answer).
//
// A session that reads the fleet — the chief, through its fleet tools — talks
// about other sessions by name, so their names and titles land in its tail,
// and the summarizer has taken one as the session's own title: a whole copy
// of another session's current title, or of its name. A whole copy passes
// every other title rule (cutOffCopy catches only one cut mid-word). This
// file is the rule that refuses it: a NEW candidate title that IS, after
// copyKey, the current name (manual or auto) or current focus title of
// another live session of the same owner.
//
// ⚠ IT JUDGES NEW CANDIDATES ONLY. A title already stored that copies another
// session's label is kept, fed back and held as any other stored title is; it
// changes when the summarizer words the session's work differently.
//
// The refresher reads the owner's labels ONCE per pass (Store.Labels, one
// query), keeps the live sessions' (Candidates), and every refresh of that
// pass looks titles up in the result (Taken, a map).

// SessionLabels is what one session of the caller's is called now: its focus
// title and its stored name halves ("" for none).
type SessionLabels struct {
	Subject    Subject
	Title      string
	NameAuto   string
	NameManual string
}

// copyKey is the form two labels are compared in: the title rules' own
// normalisation — plainTitle (backticks and a leading list marker removed),
// trimTitle (trailing punctuation and ellipsis), then foldText (lower-cased,
// whitespace collapsed). Punctuation inside the text is NOT ignored: "Billing
// export: retry" and "Billing export retry" are two labels.
func copyKey(s string) string { return foldText(trimTitle(plainTitle(s))) }

// Taken is the labels of an owner's live sessions, by copyKey, with the
// sessions that carry each. Lookups are one map read plus the sessions that
// share that exact label (almost always one). A nil Taken holds nothing, so it
// refuses nothing.
type Taken struct {
	by map[string][]Subject
}

// NewTaken is the labels of rows whose subject is in live (nil live: every
// row). A session that is not live — a mirrored conversation that ended, kept
// by the retention — is not compared against: work picked up again in a NEW
// conversation is named as the old one was, and that is not a copy.
func NewTaken(rows []SessionLabels, live map[Subject]bool) *Taken {
	t := &Taken{by: map[string][]Subject{}}
	for _, r := range rows {
		if live != nil && !live[r.Subject] {
			continue
		}
		for _, text := range []string{r.Title, r.NameAuto, r.NameManual} {
			if k := copyKey(text); k != "" {
				t.by[k] = append(t.by[k], r.Subject)
			}
		}
	}
	return t
}

// For is t as seen by session self: every label but self's own.
func (t *Taken) For(self Subject) Others { return Others{t: t, self: self} }

// Others is the labels of every live session of an owner but one (self).
// The zero Others holds none.
type Others struct {
	t    *Taken
	self Subject
}

// Copies reports whether title is, after copyKey, the current name or focus
// title of a session other than self. Self's own name or title is never a
// copy.
func (o Others) Copies(title string) bool {
	if o.t == nil {
		return false
	}
	k := copyKey(title)
	if k == "" {
		return false
	}
	for _, s := range o.t.by[k] {
		if s != o.self {
			return true
		}
	}
	return false
}

// taken reads owner's labels (Store.Labels) and keeps the sessions in cands.
func (r *Refresher) taken(ctx context.Context, cands []Candidate) (*Taken, error) {
	rows, err := r.Store.Labels(ctx)
	if err != nil {
		return nil, err
	}
	live := make(map[Subject]bool, len(cands))
	for _, c := range cands {
		live[c.Subject] = true
	}
	return NewTaken(rows, live), nil
}

// labelsSQL is the caller's sessions' labels (Store.Labels): one row per
// agent_focus row that carries a title or a name.
const labelsSQL = `SELECT subject_kind, subject_key, title, name_auto, name_manual FROM agent_focus
	WHERE title <> '' OR name_auto <> '' OR name_manual <> ''`

// Labels is every name and title the caller's sessions carry now
// (SessionLabels), under the caller's principal.
func (s *PGStore) Labels(ctx context.Context) ([]SessionLabels, error) {
	rows, err := s.pool.Query(ctx, labelsSQL)
	if err != nil {
		return nil, errf("labels: %w", err)
	}
	defer rows.Close()
	var out []SessionLabels
	for rows.Next() {
		var l SessionLabels
		var kind string
		if err := rows.Scan(&kind, &l.Subject.Key, &l.Title, &l.NameAuto, &l.NameManual); err != nil {
			return nil, errf("labels: %w", err)
		}
		l.Subject.Kind = Kind(kind)
		out = append(out, l)
	}
	return out, rows.Err()
}
