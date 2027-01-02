package attention

import (
	"strings"
	"testing"
)

// TestCleanHeadline: one line, invisible characters replaced, cut to 80 with
// "…" — never refused.
func TestCleanHeadline(t *testing.T) {
	for in, want := range map[string]string{
		"  Deploy\n the importer\ttonight?  ": "Deploy the importer tonight?",
		"Approve\u202e it":                    "Approve\uFFFD it",
		strings.Repeat("é", 80):               strings.Repeat("é", 80),
		strings.Repeat("é", 81):               strings.Repeat("é", 79) + "…",
		"   ":                                 "",
	} {
		if got := CleanHeadline(in); got != want {
			t.Errorf("CleanHeadline(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAHeadlineIsStoredAndASummaryNeverReplacesIt: the asker's headline is
// stored cleaned and read back; a summary is written once, only on an open
// question with no headline of either kind; a settled ask, a notice and an
// ask with the asker's own headline are left as they are; another owner's
// ask is not found.
func TestAHeadlineIsStoredAndASummaryNeverReplacesIt(t *testing.T) {
	s, _, _ := pgStore(t)
	with := mustAsk(t, s, 2, New{Asker: session, Question: "A long question.", Headline: "  Which\nbucket?  "})
	if with.Headline != "Which bucket?" || with.HeadlineSummary != "" {
		t.Fatalf("created %q / %q", with.Headline, with.HeadlineSummary)
	}
	if got, err := s.Get(as(2), with.ID); err != nil || got.Headline != "Which bucket?" {
		t.Fatalf("read back %q (%v)", got.Headline, err)
	}
	if got, ok, err := s.SetHeadlineSummary(as(2), with.ID, "A summary"); err != nil || ok || got.HeadlineSummary != "" {
		t.Fatalf("a summary over the asker's headline: ok %v %q (%v)", ok, got.HeadlineSummary, err)
	}

	bare := mustAsk(t, s, 2, New{Asker: session, Question: "Another long question."})
	got, ok, err := s.SetHeadlineSummary(as(2), bare.ID, " Pick\nthe bucket ")
	if err != nil || !ok || got.HeadlineSummary != "Pick the bucket" || got.Headline != "" {
		t.Fatalf("CONTROL: the first summary: ok %v %+v (%v)", ok, got, err)
	}
	if _, ok, err := s.SetHeadlineSummary(as(2), bare.ID, "Again"); err != nil || ok {
		t.Fatalf("a second summary: ok %v (%v)", ok, err)
	}
	if _, ok, err := s.SetHeadlineSummary(as(3), bare.ID, "Theirs"); ok || err == nil {
		t.Fatalf("another owner's summary: ok %v (%v)", ok, err)
	}

	settled := mustAsk(t, s, 2, New{Asker: session, Question: "Settled question."})
	if _, err := s.Answer(as(2), settled.ID, "yes"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.SetHeadlineSummary(as(2), settled.ID, "Late"); err != nil || ok {
		t.Fatalf("a settled ask's summary: ok %v (%v)", ok, err)
	}

	notice := mustAsk(t, s, 2, New{Asker: Asker{System: true, Label: SystemAskerLabel}, Question: "A notice.", Notice: true})
	if _, ok, err := s.SetHeadlineSummary(as(2), notice.ID, "No"); err != nil || ok {
		t.Fatalf("a notice's summary: ok %v (%v)", ok, err)
	}
}
