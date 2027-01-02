package api

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SIDEBAR'S ASKS TAB (nav_asks.go) lists THE ONE OPEN SET — the asks the
// one open count counts — never a set of its own.

// navAsksFixture is an attention store whose open asks are, newest first: a
// question put to the chief (never the reader's), the reader's own two-line
// question, a team's ask the reader only watches (owner 2: the reader holds no
// operator role in it), and the reader's own older ask. Every id, owner and
// time is distinct, so a list that kept the wrong one cannot pass by count.
type navAsksFixture struct{ emptyAttention }

func (navAsksFixture) Open(context.Context) ([]attention.Ask, error) {
	now := navAsksNow
	return []attention.Ask{
		{ID: 13, Owner: authz.OperatorUserID, ToChief: true, Asker: attention.Asker{System: true, Label: "a window"}, Question: "For the chief only", CreatedAt: now.Add(-1 * time.Minute)},
		{ID: 11, Owner: authz.OperatorUserID, Asker: attention.Asker{System: true, Label: "Release desk"}, Question: "Which branch\nshould the rebase target?", CreatedAt: now.Add(-5 * time.Minute)},
		{ID: 12, Owner: 2, Asker: attention.Asker{System: true, Label: "Team desk"}, Question: "A team's question", CreatedAt: now.Add(-7 * time.Minute)},
		{ID: 14, Owner: authz.OperatorUserID, Asker: attention.Asker{System: true, Label: "Docs desk"}, Question: "Ship the guide?", CreatedAt: now.Add(-3 * time.Hour)},
	}, nil
}

var navAsksNow = time.Date(2030, 1, 2, 15, 0, 0, 0, time.UTC)

// navAsksServer is the real mux over the fixture store, on navAsksNow's clock.
func navAsksServer(t *testing.T, store attention.Store) (*Server, http.Handler) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Attention: store})
	s.now = func() time.Time { return navAsksNow }
	return s, s.Handler()
}

// navAskKeys is the Asks tab's rows' keys in a GET ui.NavAsksPath answer.
func navAskKeys(body string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-nav-ask="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestTheAsksTabListsWhatTheCountCounts: over ONE fixture, the Asks tab's
// rows (GET ui.NavAsksPath) are exactly the asks the one open count counts
// (GET ui.AttentionBadgePath, the tab's badge) — the same number, and the
// literal set: the reader's own two, newest first; never the chief's question
// (attentionItemsWith) nor the team's ask the reader only watches
// (waitingOnReader). 🔴 A SEAM TEST: the list and the count are each green on
// their own; it pins the relationship, so a list that grew a visibility rule
// of its own — or lost the count's — is red here.
func TestTheAsksTabListsWhatTheCountCounts(t *testing.T) {
	s, h := navAsksServer(t, navAsksFixture{})
	list := getOwed(t, s, h, ui.NavAsksPath).Body.String()
	badge := getOwed(t, s, h, ui.AttentionBadgePath).Body.String()
	keys := navAskKeys(list)
	if want := []string{"ask-11", "ask-14"}; !slices.Equal(keys, want) {
		t.Fatalf("the Asks tab lists %v, want %v:\n%s", keys, want, list)
	}
	m := regexp.MustCompile(`data-count="(\d+)"`).FindStringSubmatch(badge)
	if m == nil || m[1] != "2" {
		t.Fatalf("the badge counts %v, want 2 — the tab's rows: %s", m, badge)
	}
	// The same through the functions, over the same context: one set.
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin, Via: authz.ViaSession})
	n, err := s.asksPendingCount(ctx)
	rows, err2 := s.navAsks(ctx)
	if err != nil || err2 != nil || n != len(rows) || n != 2 {
		t.Errorf("the count is %d (%v), the list %d rows (%v); want the same 2", n, err, len(rows), err2)
	}
}

// TestTheAsksTabsRowsAreTheAsksPages: each row says who asks (the card's
// head), the question's first line, its age in the Asks page's words, and
// opens the ask's own page — where the Asks page's card head links it; the
// answer is private and never stored.
func TestTheAsksTabsRowsAreTheAsksPages(t *testing.T) {
	s, h := navAsksServer(t, navAsksFixture{})
	rec := getOwed(t, s, h, ui.NavAsksPath)
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin, Via: authz.ViaSession})
	rows, err := s.navAsks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(rows))
	for _, r := range rows {
		got = append(got, strings.Join([]string{r.Key, r.Who, r.Text, r.Href, r.Age}, " | "))
	}
	want := []string{
		"ask-11 | Release desk | Which branch | /asks/asks/11 | 5m ago",
		"ask-14 | Docs desk | Ship the guide? | /asks/asks/14 | 3h ago",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the rows are\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// TestNoQueueNoAsksTab: with no attention queue the route answers 404, as the
// Asks badge's does (the tab is not drawn then).
func TestNoQueueNoAsksTab(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	h := s.Handler()
	req := httptest.NewRequest(http.MethodGet, ui.NavAsksPath, nil)
	admit(s, req)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET %s with no queue = %d, want 404", ui.NavAsksPath, rec.Code)
	}
}

// navAsksFailing is a store whose open asks cannot be read.
type navAsksFailing struct{ emptyAttention }

func (navAsksFailing) Open(context.Context) ([]attention.Ask, error) {
	return nil, errors.New("the queue is unreachable")
}

// TestAFailedAsksReadIsNotAnEmptyQueue: the asks read fails, and the tab says
// the Asks page's "could not be read" line — never "Nothing is waiting on
// you". CONTROL: the same route over a store that reads, empty, says nothing
// waits.
func TestAFailedAsksReadIsNotAnEmptyQueue(t *testing.T) {
	s, h := navAsksServer(t, navAsksFailing{})
	body := getOwed(t, s, h, ui.NavAsksPath).Body.String()
	if !strings.Contains(body, ui.NavAsksUnreadText) || strings.Contains(body, "Nothing is waiting") {
		t.Errorf("a failed read: %s", body)
	}
	s, h = navAsksServer(t, emptyAttention{})
	if body := getOwed(t, s, h, ui.NavAsksPath).Body.String(); !strings.Contains(body, "Nothing is waiting on you") || strings.Contains(body, ui.NavAsksUnreadText) {
		t.Errorf("CONTROL: an empty read: %s", body)
	}
}

// TestTheListPartialBuildsForTheTabsItsRequestNames: GET ui.NavAgentsPath
// builds for the tabs the requesting sidebar drew (ui.NavTabsParam), not for
// the tabs the server would draw now. This server serves the queue and keeps
// no officers, so its own set is Agents and Asks: a request naming only
// Agents (a sidebar drawn with one list) gets no out-of-band part; one with an
// Officers section (drawn while an officer was visible) gets its list — saying
// none is left — its head and the Agents count; an old document's, with an
// Officers TAB, that list and both tabs' counts; and one naming nothing takes
// the server's own set (the Agents count only).
func TestTheListPartialBuildsForTheTabsItsRequestNames(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Agents: mirrorAgents{}, Attention: emptyAttention{}})
	h := s.Handler()
	oob := func(query string) []string {
		body := getOwed(t, s, h, ui.NavAgentsPath+query).Body.String()
		if !strings.Contains(body, "data-nav-agent=") && !strings.Contains(body, "data-nav-agents-empty") {
			t.Fatalf("%q: not the list partial: %.300s", query, body)
		}
		var out []string
		for _, m := range regexp.MustCompile(`<[a-z]+ id="([^"]+)"[^>]*hx-swap-oob=`).FindAllStringSubmatch(body, -1) {
			out = append(out, m[1])
		}
		return out
	}
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"?" + ui.NavTabsParam + "=agents", nil},
		{"?" + ui.NavTabsParam + "=agents,officers,asks", []string{"sidebar-tab-count-agents", ui.NavOfficersListID, "sidebar-tab-count-officers"}},
		{"?" + ui.NavTabsParam + "=agents,asks,officers-section", []string{"sidebar-tab-count-agents", ui.NavOfficersListID, "sidebar-officers-count", "sidebar-officers-need"}},
		{"", []string{"sidebar-tab-count-agents"}},
	} {
		if got := oob(c.query); !slices.Equal(got, c.want) {
			t.Errorf("%q: out of band %v, want %v", c.query, got, c.want)
		}
	}
}
