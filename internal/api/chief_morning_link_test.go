package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/morning"
)

// panelMornings is the morning store in memory: the dates that have a report.
// Every other read is nil (a call panics).
type panelMornings struct {
	morning.Store
	dates map[string]bool
}

func (m *panelMornings) Get(_ context.Context, date string) (morning.Row, bool, error) {
	if m.dates[date] {
		return morning.Row{Date: date}, true, nil
	}
	return morning.Row{}, false, nil
}

// Latest is the newest date that has a report (the dates sort as strings).
func (m *panelMornings) Latest(context.Context) (morning.Row, bool, error) {
	newest := ""
	for d, ok := range m.dates {
		if ok && d > newest {
			newest = d
		}
	}
	return morning.Row{Date: newest}, newest != "", nil
}

// TestTheChiefPanelLinksToThisMorningsReport: with the morning report on and
// today's report written, the chief panel draws "This morning" opening that
// report's page — the way in now that the report is not pushed by default.
// CONTROL: with the newest report two days old, or the report off, no link.
// RED at the base, whose panel had no way into the report at all.
func TestTheChiefPanelLinksToThisMorningsReport(t *testing.T) {
	w := chiefAttachServer(t, 1<<20)
	now := time.Now().UTC()
	today, older := now.Format("2006-01-02"), now.AddDate(0, 0, -2).Format("2006-01-02")
	link := `href="/morning/` + today + `"`
	panel := func(name string, mr *MorningReport) string {
		t.Helper()
		w.s.ext.MorningReport = mr
		st, body := w.req(t, http.MethodGet, "/ui/chief/panel", nil, "", 0)
		if st != http.StatusOK || !strings.Contains(body, `id="chat-form"`) {
			t.Fatalf("%s: the panel answered %d without its chat", name, st)
		}
		return body
	}
	sched := morning.Schedule{Hour: 8, Loc: time.UTC}
	body := panel("today's report", &MorningReport{Store: &panelMornings{dates: map[string]bool{today: true}}, Schedule: sched})
	if !strings.Contains(body, link) || !strings.Contains(body, ">This morning<") {
		t.Fatalf("with today's report the panel draws no %s labelled \"This morning\"", link)
	}
	for name, mr := range map[string]*MorningReport{
		"only a report two days old": {Store: &panelMornings{dates: map[string]bool{older: true}}, Schedule: sched},
		"the report off":             nil,
	} {
		if body := panel(name, mr); strings.Contains(body, "/morning/") || strings.Contains(body, ">This morning<") {
			t.Errorf("%s: the panel links to a morning report", name)
		}
	}
}

// TestBeforeTheReportTimeThePanelLinksYesterdaysReport: between midnight and
// the report time today's report is not written yet; the panel then links
// the newest one, yesterday's — the report just written, not nothing. Its
// clock is set at 03:00 in the report's zone. CONTROL: TestTheChiefPanelLinksToThisMorningsReport's
// two-day-old report draws no link.
func TestBeforeTheReportTimeThePanelLinksYesterdaysReport(t *testing.T) {
	w := chiefAttachServer(t, 1<<20)
	at := time.Date(2000, 1, 3, 3, 0, 0, 0, time.UTC)
	w.s.now = func() time.Time { return at }
	w.s.ext.MorningReport = &MorningReport{Store: &panelMornings{dates: map[string]bool{"2000-01-01": true, "2000-01-02": true}},
		Schedule: morning.Schedule{Hour: 8, Loc: time.UTC}}
	st, body := w.req(t, http.MethodGet, "/ui/chief/panel", nil, "", 0)
	if st != http.StatusOK || !strings.Contains(body, `href="/morning/2000-01-02"`) || !strings.Contains(body, ">This morning<") {
		t.Fatalf("at 03:00 with yesterday's report the panel (%d) draws no link to /morning/2000-01-02", st)
	}
}
