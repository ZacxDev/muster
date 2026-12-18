package focus

import (
	"testing"
)

// TestLabelsReadEachSessionsTitleAndNames: against Postgres (labelsSQL). Each
// row's current title and both name halves are read; a row with neither a
// title nor a name is not; another owner's rows are never read.
func TestLabelsReadEachSessionsTitleAndNames(t *testing.T) {
	s, pool := pgStore(t)
	sub := AgentSubject(mustAgent(t, pool, 2, "focus-labels").ID)
	for i, w := range []Write{
		{Title: "Ledger sync backfill", Description: "One.", Nameable: true},
		{Title: "Webhook signature check", Description: "Two."},
	} {
		w.Source = SourceSummarizer
		if _, err := s.Upsert(as(2), sub, w); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}
	named := MirrorSubject("0b2c3d4e-5f60-4718-8a9b-00000000c101")
	if _, err := s.SetManualName(as(2), named, "Invoice rounding repair"); err != nil {
		t.Fatalf("manual name: %v", err)
	}
	if err := s.RecordError(as(2), MirrorSubject("0b2c3d4e-5f60-4718-8a9b-00000000c102"), ReasonFailed); err != nil {
		t.Fatalf("record error: %v", err)
	}
	if _, err := s.Upsert(as(3), AgentSubject(mustAgent(t, pool, 3, "focus-labels-3").ID),
		Write{Title: "Payroll report rebuild", Source: SourceSummarizer}); err != nil {
		t.Fatalf("owner 3 upsert: %v", err)
	}

	got, err := s.Labels(as(2))
	if err != nil {
		t.Fatalf("labels: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("labels: %d rows %+v, want 2 (the agent and the named mirror)", len(got), got)
	}
	by := map[Subject]SessionLabels{}
	for _, l := range got {
		by[l.Subject] = l
	}
	want := map[Subject]SessionLabels{
		sub:   {Subject: sub, Title: "Webhook signature check", NameAuto: "Ledger sync backfill"},
		named: {Subject: named, NameManual: "Invoice rounding repair"},
	}
	for k, w := range want {
		if by[k] != w {
			t.Errorf("%s: %+v, want %+v", k, by[k], w)
		}
	}
	if o, err := s.Labels(as(3)); err != nil || len(o) != 1 || o[0].Title != "Payroll report rebuild" {
		t.Errorf("owner 3: %+v %v; want only its own row", o, err)
	}
}
