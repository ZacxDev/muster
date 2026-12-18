package focus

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
// The labels come from the rows a pass already reads (Store.List: every row
// the caller may read, title and name halves included), so the rule adds no
// store read. Only the pass's candidates — the owner's live sessions — are
// kept: a row row-level security shows the caller for another reason (a
// teammate's shared session) blocks nothing unless it is one of them.
//
// ⚠ A REFUSAL BY THIS RULE IS NOT REMEMBERED (refusedForContent). It depends
// on OTHER sessions, so the same tail can pass once the blocking session is
// gone: an untitled session refused by it is asked again on the next pass.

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

// NewTaken is the labels — title, auto name, manual name — of rows whose
// subject is one of cands. A session that is not a candidate — a mirrored
// conversation that ended, kept by the retention — is not compared against:
// work picked up again in a NEW conversation is named as the old one was, and
// that is not a copy.
func NewTaken(rows []Focus, cands []Candidate) *Taken {
	live := make(map[Subject]bool, len(cands))
	for _, c := range cands {
		live[c.Subject] = true
	}
	t := &Taken{by: map[string][]Subject{}}
	for _, r := range rows {
		if !live[r.Subject] {
			continue
		}
		for _, text := range []string{r.Title, r.Name.Auto, r.Name.Manual} {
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
