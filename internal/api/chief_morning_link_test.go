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

// TestTheChiefPanelLinksToThisMorningsReport: with the morning report on and
// today's report written, the chief panel draws "This morning" opening that
// report's page — the way in now that the report is not pushed by default.
// CONTROL: with only yesterday's report, or the report off, no link. RED at
// the base, whose panel had no way into the report at all.
func TestTheChiefPanelLinksToThisMorningsReport(t *testing.T) {
	w := chiefAttachServer(t, 1<<20)
	now := time.Now().UTC()
	today, yesterday := now.Format("2006-01-02"), now.AddDate(0, 0, -1).Format("2006-01-02")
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
		"only yesterday's report": {Store: &panelMornings{dates: map[string]bool{yesterday: true}}, Schedule: sched},
		"the report off":          nil,
	} {
		if body := panel(name, mr); strings.Contains(body, "/morning/") || strings.Contains(body, ">This morning<") {
			t.Errorf("%s: the panel links to a morning report", name)
		}
	}
}
