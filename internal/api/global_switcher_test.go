package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// barCounts is how many switcher bars a page draws, and how many of them are
// the global one (its fixed container) and its reserved room.
func barCounts(page string) (bars, global, rooms int) {
	return strings.Count(page, `<nav id="`+ui.SwitcherID+`"`), strings.Count(page, `id="global-switcher"`),
		strings.Count(page, `data-switcher-room="fixed"`)
}

// TestTheGlobalBarIsOnEveryNavPageAndOnceOnSessionPages, through the real
// routes: every sidebar page that is not a session page — the shell's tabs,
// the Account and Features pages, the Officers page (here its "none on this
// server" answer, a nav page too), a task's 404 — draws the switcher bar ONCE,
// as the global bar pinned to the window's foot, its room reserved, linking
// the viewer's sessions; a session page (an agent's chat page, its Terminal
// view, a mirrored window's Rendered view and Terminal view) draws its OWN bar
// once and no global one; the sign-in page draws none.
func TestTheGlobalBarIsOnEveryNavPageAndOnceOnSessionPages(t *testing.T) {
	s, ts := queueServer(t, queueMirror(), &memQueue{}, &turnGateway{})
	s.ext.Recents = &memRecents{}
	view := ui.MirrorRef{Host: "ws", Session: "main", Window: "@1"}
	for _, tc := range []struct {
		path   string
		code   int
		global bool
	}{
		{"/tasks", 200, true},
		{"/connectors", 200, true},
		{"/tasks?new=1", 200, true},
		{"/account", 200, true},
		{"/account/features", 200, true},
		{"/officers", 404, true},
		{"/agents/keen-wren?session=41", 200, false},
		{"/agents/keen-wren/terminal", 200, false},
		{view.ViewPath(), 200, false},
		{view.TerminalPath(), 200, false},
	} {
		resp, page := mirrorGet(t, s, ts, tc.path)
		if resp.StatusCode != tc.code {
			t.Errorf("GET %s = %d, want %d", tc.path, resp.StatusCode, tc.code)
			continue
		}
		bars, global, rooms := barCounts(page)
		if bars != 1 {
			t.Errorf("GET %s draws %d switcher bars, want exactly 1", tc.path, bars)
		}
		want := map[bool]int{true: 1, false: 0}[tc.global]
		if global != want || rooms != want {
			t.Errorf("GET %s: %d global bar(s), %d room(s), want %d of each", tc.path, global, rooms, want)
		}
		if tc.global && global == 1 && !strings.Contains(page[strings.Index(page, `id="global-switcher"`):], `href="/agents/keen-wren"`) {
			t.Errorf("GET %s: the global bar links no session", tc.path)
		}
	}

	// The service worker's offline copy of the shell is kept and shown later:
	// no bar of rows that were recent when it was fetched.
	if _, page := mirrorGet(t, s, ts, "/?shell=1"); strings.Contains(page, `id="global-switcher"`) {
		t.Error("the offline shell copy draws the global bar")
	}
	// No signed-in viewer, no bar: the sign-in page.
	resp, err := http.Get(ts.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "<form") {
		t.Fatalf("GET /login = %d (positive control: the sign-in form): %.200s", resp.StatusCode, b)
	}
	if bars, global, _ := barCounts(string(b)); bars != 0 || global != 0 {
		t.Errorf("the sign-in page draws %d bar(s), %d global", bars, global)
	}
}

// navListSlot is the sidebar list's slot element in page: its opening tag and
// what it holds up to the agents slot's end ("" when absent).
func navListSlot(page string) (tag, body string) {
	i := strings.Index(page, `id="`+ui.NavAgentsListID+`"`)
	if i < 0 {
		return "", ""
	}
	i = strings.LastIndex(page[:i], "<")
	end := strings.Index(page[i:], ">")
	rest := page[i+end+1:]
	if j := strings.Index(rest, "</nav>"); j >= 0 {
		rest = rest[:j]
	}
	return page[i : i+end+1], rest
}

// TestANavPageDrawsTheSidebarListFromTheBarsBuild: a sidebar page that is no
// session's builds the entries for its global bar, and draws the sidebar's
// agent list from that SAME build — its rows are in the first response, and
// the slot asks GET ui.NavAgentsPath for nothing on load (its hx-trigger
// carries no load), keeping every later refresh (the agents' events, the
// minute's tick, a drawer open). A session page, whose build is its own
// bar's, keeps the lazy list as before: the control.
func TestANavPageDrawsTheSidebarListFromTheBarsBuild(t *testing.T) {
	s, ts := queueServer(t, queueMirror(), &memQueue{}, &turnGateway{})
	s.ext.Recents = &memRecents{}
	for _, tc := range []struct {
		path  string
		first bool
	}{
		{"/officers", true},
		{"/tasks", true},
		{"/account", true},
		{"/agents/keen-wren?session=41", false},
	} {
		_, page := mirrorGet(t, s, ts, tc.path)
		tag, body := navListSlot(page)
		if tag == "" {
			t.Fatalf("GET %s: no sidebar list slot", tc.path)
		}
		trig := tag[strings.Index(tag, `hx-trigger="`):]
		trig = trig[:strings.Index(trig[len(`hx-trigger="`):], `"`)+len(`hx-trigger="`)]
		// Every later refresh is kept either way (positive control: the
		// trigger was read).
		for _, ev := range []string{ui.NavOpenEvent + " from:document", "agents:changed", "every 60s"} {
			if !strings.Contains(trig, ev) {
				t.Errorf("GET %s: the list's trigger lost %q: %s", tc.path, ev, trig)
			}
		}
		loads := strings.HasPrefix(trig, `hx-trigger="load`)
		rows := strings.Contains(body, `data-nav-agent="agent"`) && strings.Contains(body, `href="/agents/keen-wren`)
		pending := strings.Contains(body, "data-nav-agents-pending")
		if tc.first {
			if loads || !rows || pending {
				t.Errorf("GET %s: loads on load=%v, rows in the first response=%v, pending=%v; want false/true/false (%s)", tc.path, loads, rows, pending, trig)
			}
		} else if !loads || rows || !pending {
			t.Errorf("GET %s (control, a session page): loads on load=%v, rows=%v, pending=%v; want true/false/true", tc.path, loads, rows, pending)
		}
	}
}

// slowListAgents is an agents store whose List answers only when its
// context is done (or after a long while): a store slower than any bound.
type slowListAgents struct{ *sendAgents }

func (s slowListAgents) List(ctx context.Context) ([]agents.Agent, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Second):
		return s.sendAgents.List(ctx)
	}
}

// TestASlowNavBuildDrawsThePageWithoutTheBar: navFeatures' build is bounded
// (navBuildTimeout). With a store that never answers in time, a nav page
// still renders — promptly — with no global bar and the sidebar's lazy list
// (its load trigger and pending line) to fill in later; the same page with a
// prompt store draws the bar (the control).
//
// 🔴 REGRESSION TEST: red at c8d626ea9 (the page waited on the store).
func TestASlowNavBuildDrawsThePageWithoutTheBar(t *testing.T) {
	for _, slow := range []bool{false, true} {
		s, ts := queueServer(t, queueMirror(), &memQueue{}, &turnGateway{})
		s.ext.Recents = &memRecents{}
		if slow {
			s.ext.Agents = slowListAgents{newSendAgents()}
		}
		start := time.Now()
		resp, page := mirrorGet(t, s, ts, "/account/features")
		took := time.Since(start)
		if resp.StatusCode != 200 {
			t.Fatalf("slow=%v: GET /account/features = %d", slow, resp.StatusCode)
		}
		_, global, rooms := barCounts(page)
		tag, body := navListSlot(page)
		lazy := strings.Contains(tag, `hx-trigger="load`) && strings.Contains(body, "data-nav-agents-pending")
		if !slow {
			if global != 1 || lazy {
				t.Errorf("control (a prompt store): %d global bar(s), lazy list %v; want the bar and the rows drawn", global, lazy)
			}
			continue
		}
		if took > 2*time.Second {
			t.Errorf("the page waited %v on the slow store; want it bounded by %v", took, navBuildTimeout)
		}
		if global != 0 || rooms != 0 || !lazy {
			t.Errorf("a slow build: %d global bar(s), %d room(s), lazy list %v; want no bar and the lazy list", global, rooms, lazy)
		}
	}
}

// TestTheNavBuildIsOnlyThePersonsOwnDoor: navFeatures builds the bar and the
// sidebar's first rows only for a person signed in through the browser (a
// session or a paired device); a team acting principal, a token or an agent
// gets neither — no bar, the lazy sidebar.
func TestTheNavBuildIsOnlyThePersonsOwnDoor(t *testing.T) {
	s, _ := queueServer(t, queueMirror(), &memQueue{}, &turnGateway{})
	s.ext.Recents = &memRecents{}
	for _, tc := range []struct {
		name string
		p    authz.Principal
		want bool
	}{
		{"session", authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession}, true},
		{"device", authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaDevice}, true},
		{"team acting", teamActingPrincipal(5, authz.ViaTeamAdmin), false},
		{"token", authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaToken}, false},
		{"agent", authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaAgent}, false},
	} {
		r := httptest.NewRequest("GET", "/officers", nil).WithContext(authz.WithPrincipal(context.Background(), tc.p))
		f := s.navFeatures(r)
		if got := f.Switcher != nil && f.NavFirst != nil; got != tc.want {
			t.Errorf("%s: built the bar and rows = %v, want %v", tc.name, got, tc.want)
		}
	}
}
