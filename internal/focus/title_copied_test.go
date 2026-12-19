package focus

import (
	"context"
	"errors"
	"testing"
)

// The copied-label rule (copied.go). Fixtures: "chief" is the session whose
// summary is judged; "worker" and "other" are two more live sessions of the
// same owner.
var (
	chiefSub  = MirrorSubject("0b2c3d4e-5f60-4718-8a9b-00000000c001")
	workerSub = MirrorSubject("0b2c3d4e-5f60-4718-8a9b-00000000c002")
	otherSub  = AgentSubject(41)
)

const copiedTail = "user: what is waiting on me\n" +
	"assistant: Billing export retry worker is waiting on a review, and Invoice rounding repair is busy."

// labelsFixture: worker is NAMED "Billing export retry worker" (auto) and
// titled "Ledger sync backfill"; other is MANUALLY named "Invoice rounding
// repair" and titled "Webhook signature check"; chief is named "Fleet triage
// desk" and titled "Morning fleet review".
func labelsFixture() []Focus {
	return []Focus{
		{Subject: workerSub, Title: "Ledger sync backfill", Name: Name{Auto: "Billing export retry worker"}},
		{Subject: otherSub, Title: "Webhook signature check", Name: Name{Manual: "Invoice rounding repair"}},
		{Subject: chiefSub, Title: "Morning fleet review", Name: Name{Auto: "Fleet triage desk"}},
	}
}

func allLive() []Candidate {
	return []Candidate{{Subject: chiefSub}, {Subject: workerSub}, {Subject: otherSub}}
}

// TestATitleThatIsAnotherSessionsLabelIsRefused: a candidate that is another
// live session's auto name, manual name or current title — in any case,
// spacing, backticks or trailing punctuation — is refused with ErrTitleCopied
// (wrapping ErrTitleRule), its description kept. Each fixture passes every
// OTHER rule (CheckTitle nil, not a cut-off copy), so only this rule can
// refuse it.
func TestATitleThatIsAnotherSessionsLabelIsRefused(t *testing.T) {
	others := NewTaken(labelsFixture(), allLive()).For(chiefSub)
	for _, title := range []string{
		"Billing export retry worker",    // worker's auto name
		"Invoice rounding repair",        // other's manual name
		"Ledger sync backfill",           // worker's current title
		"Webhook signature check",        // other's current title
		"billing  EXPORT retry WORKER",   // case and spacing
		"`Billing export retry worker`.", // backticks, trailing punctuation
		"\tLedger   sync\u00a0backfill ", // tabs, a no-break space
	} {
		if err := CheckTitle(trimTitle(plainTitle(title))); err != nil || cutOffCopy(title, copiedTail) {
			t.Fatalf("instrument check: %q is refused by another rule (%v, cut %t)", title, err, cutOffCopy(title, copiedTail))
		}
		got, err := AcceptAmong(Summary{Title: title, Description: "Checking what waits on review."}, copiedTail, "", "", others)
		if !errors.Is(err, ErrTitleCopied) || !errors.Is(err, ErrTitleRule) {
			t.Errorf("AcceptAmong(%q) = %v, want ErrTitleCopied", title, err)
		}
		if got.Description != "Checking what waits on review." {
			t.Errorf("AcceptAmong(%q) lost the description: %q", title, got.Description)
		}
		// Accept knows no other session: the same title passes it.
		if _, err := Accept(Summary{Title: title, Description: "x."}, copiedTail, "", ""); err != nil {
			t.Errorf("control: Accept(%q) = %v, want nil", title, err)
		}
	}
	// The other side is normalised the same way: a manual name typed with
	// backticks and a trailing full stop still matches the plain title.
	typed := NewTaken([]Focus{{Subject: workerSub, Name: Name{Manual: "`Payroll report rebuild`."}}}, allLive())
	if _, err := AcceptAmong(Summary{Title: "Payroll report rebuild", Description: "x."}, copiedTail, "", "", typed.For(chiefSub)); !errors.Is(err, ErrTitleCopied) {
		t.Errorf("a typed name with backticks and a full stop: %v, want ErrTitleCopied", err)
	}
	if got := Reason(ErrTitleCopied); got != "the summarizer's title was another session's name or title" {
		t.Errorf("Reason(ErrTitleCopied) = %q", got)
	}
}

// TestATitleThatIsNotAnotherSessionsLabelPasses: the session's OWN name and
// title, a title that only contains another's label or differs from it in
// inner punctuation, and a label of a session that is not live all pass.
func TestATitleThatIsNotAnotherSessionsLabelPasses(t *testing.T) {
	rows := append(labelsFixture(), Focus{Subject: MirrorSubject("0b2c3d4e-5f60-4718-8a9b-00000000c009"),
		Title: "Payroll report rebuild", Name: Name{Auto: "Payroll report rebuild"}})
	others := NewTaken(rows, allLive()).For(chiefSub)
	for _, title := range []string{
		"Fleet triage desk",                  // its own name
		"Morning fleet review",               // its own title
		"Billing export retry worker review", // contains another's name
		"Billing export: retry worker",       // inner punctuation differs
		"Payroll report rebuild",             // a session not live
	} {
		if _, err := AcceptAmong(Summary{Title: title, Description: "x."}, copiedTail, "", "", others); err != nil {
			t.Errorf("AcceptAmong(%q) = %v, want nil", title, err)
		}
	}
	// The zero Others refuses nothing.
	if _, err := AcceptAmong(Summary{Title: "Billing export retry worker", Description: "x."}, copiedTail, "", "", Others{}); err != nil {
		t.Errorf("zero Others = %v, want nil", err)
	}
}

// TestAKeptTitleIsNotJudgedACopy: the rule judges NEW candidates only. A
// stored title that is another session's label, echoed back, is kept as the
// session's previous title; a different candidate equal to another session's
// label is still refused.
func TestAKeptTitleIsNotJudgedACopy(t *testing.T) {
	others := NewTaken(labelsFixture(), allLive()).For(chiefSub)
	got, err := AcceptAmong(Summary{Title: "ledger sync backfill", Description: "x."}, copiedTail, "Ledger sync backfill", "", others)
	if err != nil || got.Title != "Ledger sync backfill" {
		t.Errorf("echo of the stored title = (%q, %v), want it kept", got.Title, err)
	}
	if _, err := AcceptAmong(Summary{Title: "Webhook signature check", Description: "x."}, copiedTail, "Ledger sync backfill", "",
		others); !errors.Is(err, ErrTitleCopied) {
		t.Errorf("another label over a stored one = %v, want ErrTitleCopied", err)
	}
}

// copiedFixture is a refresher whose chief session is titled stored ("" =
// none) while worker is named "Billing export retry worker", all three
// sessions live.
func copiedFixture(stored string, sm *fakeSummarizer) (*Refresher, *memStore) {
	st := newMem()
	st.rows[workerSub] = Focus{Subject: workerSub, Title: "Ledger sync backfill", Source: SourceSummarizer,
		Name: Name{Auto: "Billing export retry worker"}}
	st.rows[otherSub] = Focus{Subject: otherSub, Title: "Webhook signature check", Source: SourceSummarizer}
	if stored != "" {
		st.rows[chiefSub] = Focus{Subject: chiefSub, Title: stored, Description: "Earlier step.",
			Source: SourceSummarizer, Fingerprint: "an-older-tail"}
	}
	tail := []Entry{{Role: "user", Text: "what is waiting on me"},
		{Role: "assistant", Text: "Billing export retry worker is waiting on a review."}}
	src := &fakeSource{tails: map[Subject][]Entry{chiefSub: tail},
		cands: []Candidate{{Subject: chiefSub}, {Subject: workerSub}, {Subject: otherSub}}}
	return &Refresher{Store: st, Sessions: src, Summarizer: sm}, st
}

// TestACopiedTitleIsRefusedThroughTheRefresher: a session with no title gets
// nothing stored and the reason recorded; one with a title keeps it, stores
// the new description and records the reason.
func TestACopiedTitleIsRefusedThroughTheRefresher(t *testing.T) {
	sm := &fakeSummarizer{sum: Summary{Title: "Billing export retry worker", Description: "Checking what waits on review."}}
	r, st := copiedFixture("", sm)
	if o, err := r.Refresh(context.Background(), 1, chiefSub); o != OutcomeFailed || !errors.Is(err, ErrTitleCopied) {
		t.Fatalf("untitled: %s %v, want failed ErrTitleCopied", o, err)
	}
	if got := st.rows[chiefSub]; got.Has() {
		t.Errorf("untitled: stored %q", got.Title)
	}
	if got := st.errs[chiefSub]; got != "the summarizer's title was another session's name or title" {
		t.Errorf("untitled: recorded %q", got)
	}

	r, st = copiedFixture("Morning fleet review", sm)
	if o, err := r.Refresh(context.Background(), 1, chiefSub); o != OutcomeUpdated || err != nil {
		t.Fatalf("titled: %s %v, want updated", o, err)
	}
	if got := st.rows[chiefSub]; got.Title != "Morning fleet review" || got.Description != "Checking what waits on review." {
		t.Errorf("titled: stored (%q, %q), want (\"Morning fleet review\", \"Checking what waits on review.\")", got.Title, got.Description)
	}
	if got := st.errs[chiefSub]; got != "the summarizer's title was another session's name or title" {
		t.Errorf("titled: recorded %q", got)
	}
}

// TestTheRuleAddsNoStoreRead: the labels come from the rows a pass already
// lists — one List per pass, a pass that refreshes three sessions and an idle
// one alike.
func TestTheRuleAddsNoStoreRead(t *testing.T) {
	st := newMem()
	subs := []Subject{chiefSub, workerSub, otherSub}
	src := &fakeSource{tails: map[Subject][]Entry{}}
	for _, s := range subs {
		src.tails[s] = []Entry{{Role: "user", Text: "fix the build for " + s.Key}, {Role: "assistant", Text: "patching"}}
		src.cands = append(src.cands, Candidate{Subject: s})
	}
	sm := &fakeSummarizer{sum: Summary{Title: "Fixing the build", Description: "Patching the Makefile."}}
	r := &Refresher{Store: st, Sessions: src, Summarizer: sm}
	res, err := r.RefreshOwner(context.Background(), 1)
	if err != nil || sm.calls != 3 {
		t.Fatalf("first pass: %v %v, %d calls; want 3", res, err, sm.calls)
	}
	if st.listReads != 1 {
		t.Errorf("a pass of three refreshes listed %d times, want 1", st.listReads)
	}
	// Nothing moved: the fingerprint skip, no call.
	res, err = r.RefreshOwner(context.Background(), 1)
	if err != nil || sm.calls != 3 {
		t.Fatalf("second pass: %v %v, %d calls; want none more", res, err, sm.calls)
	}
	if st.listReads != 2 {
		t.Errorf("two passes listed %d times, want 2", st.listReads)
	}
}

// passFixture is copiedFixture's untitled chief run by whole passes
// (RefreshOwner), with the candidates cands.
func passFixture(sm *fakeSummarizer, cands ...Subject) (*Refresher, *memStore, *fakeSource) {
	r, st := copiedFixture("", sm)
	src := r.Sessions.(*fakeSource)
	src.cands = nil
	for _, c := range cands {
		src.cands = append(src.cands, Candidate{Subject: c})
	}
	return r, st, src
}

// TestACopyRefusalIsAskedAgainOnceTheBlockerLeaves: an untitled session whose
// answer is another live session's name is refused; once that session is no
// longer a candidate, the next pass asks again over the SAME tail and stores
// the title. Red before: the refusal was remembered like a content refusal,
// so the unchanged tail was never sent again.
func TestACopyRefusalIsAskedAgainOnceTheBlockerLeaves(t *testing.T) {
	sm := &fakeSummarizer{sum: Summary{Title: "Billing export retry worker", Description: "Checking what waits on review."}}
	r, st, src := passFixture(sm, chiefSub, workerSub)
	if _, err := r.RefreshOwner(context.Background(), 1); err != nil || sm.calls != 1 {
		t.Fatalf("first pass: %v, %d calls; want 1", err, sm.calls)
	}
	if got := st.rows[chiefSub]; got.Has() || st.errs[chiefSub] != "the summarizer's title was another session's name or title" {
		t.Fatalf("first pass: stored %q, recorded %q; want refused", got.Title, st.errs[chiefSub])
	}
	src.cands = []Candidate{{Subject: chiefSub}}
	if _, err := r.RefreshOwner(context.Background(), 1); err != nil || sm.calls != 2 {
		t.Fatalf("second pass: %v, %d calls; want the unchanged tail asked again (2)", err, sm.calls)
	}
	if got := st.rows[chiefSub].Title; got != "Billing export retry worker" {
		t.Errorf("second pass stored %q, want \"Billing export retry worker\"", got)
	}
	// Control: a content refusal over an unchanged tail is still remembered.
	sm2 := &fakeSummarizer{sum: Summary{Title: "Billing Status Update", Description: "x."}}
	r2, _, _ := passFixture(sm2, chiefSub)
	_, _ = r2.RefreshOwner(context.Background(), 1)
	_, _ = r2.RefreshOwner(context.Background(), 1)
	if sm2.calls != 1 {
		t.Errorf("control: a status-update refusal was asked %d times over one tail, want 1", sm2.calls)
	}
}

// TestASessionThatIsNotACandidateNeverBlocks: through a whole pass, a row the
// store lists whose session is not among the pass's candidates (an ended
// conversation, or a row shared with the caller that is not one of theirs)
// does not block its name; the same row as a candidate does.
func TestASessionThatIsNotACandidateNeverBlocks(t *testing.T) {
	sm := &fakeSummarizer{sum: Summary{Title: "Billing export retry worker", Description: "Checking what waits on review."}}
	r, st, _ := passFixture(sm, chiefSub)
	if _, err := r.RefreshOwner(context.Background(), 1); err != nil {
		t.Fatalf("pass: %v", err)
	}
	if got := st.rows[chiefSub].Title; got != "Billing export retry worker" {
		t.Errorf("not a candidate: stored %q (recorded %q), want the title", got, st.errs[chiefSub])
	}
	sm2 := &fakeSummarizer{sum: sm.sum}
	r2, st2, _ := passFixture(sm2, chiefSub, workerSub)
	_, _ = r2.RefreshOwner(context.Background(), 1)
	if got := st2.rows[chiefSub]; got.Has() {
		t.Errorf("control: a candidate's name was not refused: stored %q", got.Title)
	}
}
