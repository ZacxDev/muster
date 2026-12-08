package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// THE ACCOUNT PAGE'S SESSIONS SWITCH (route_reply_pref.go), with no database:
// it is drawn ON for an owner who never chose, in plain words; Turn off saves
// it off for that owner and comes back to the switch saying so; Turn on saves
// it on again; a value that is not 1 or 0 is refused. With session routing off
// it is not drawn at all (the control: it would decide nothing).

// routedAccountServer is plainAccountServer with session routing on.
func routedAccountServer(t *testing.T) (*Server, *memNotifyPrefs) {
	t.Helper()
	s := plainAccountServer(t)
	s.ext.Routes, s.ext.Routing = spareRoutes{}, &Routing{}
	return s, s.ext.NotifyPrefs.(*memNotifyPrefs)
}

// postSessionsSwitch POSTs on=v to the switch as user 1.
func postSessionsSwitch(s *Server, v string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/account/sessions/route-reply", strings.NewReader(url.Values{"on": {v}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.handleAccountRouteReplyNoConfirm(rec, r.WithContext(asRole(authz.RoleMember)))
	return rec
}

func TestTheSessionsSwitchRendersOnAndSaves(t *testing.T) {
	s, prefs := routedAccountServer(t)
	page := pageAs(t, s.handleAccountPage, "/account", authz.RoleMember)
	for _, want := range []string{
		`<section id="sessions" data-testid="sessions-settings" data-settings-card`,
		`<h2 class="text-base font-semibold text-fg">Sessions</h2>`,
		`<div id="route-reply-no-confirm" data-testid="route-reply-no-confirm" data-state="on"`,
		`<p class="text-sm font-medium text-fg">Let sessions answer routed requests without confirming: <span id="route-reply-no-confirm-state">On.</span></p>`,
		`<p class="text-sm text-fg2">On, when your chief hands one of your requests or tasks to a session, that session's answer goes straight back to your chief or the task, without asking you first. Another agent on the same computer could answer in a session's place. Replies to people outside muster still wait for you. Off, you confirm each answer.</p>`,
		`<form method="POST" action="/account/sessions/route-reply"><input type="hidden" name="on" value="0">`,
		`aria-label="Turn off: Let sessions answer routed requests without confirming"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the Account page has no %s", want)
		}
	}
	i := strings.Index(page, `<section id="sessions"`)
	if i < 0 {
		t.Fatal("CONTROL: no Sessions section")
	}
	section := page[i : i+strings.Index(page[i:], "</section>")+len("</section>")]
	if n := noJargonInTopLayer(t, "the Sessions switch", section); n == 0 {
		t.Fatal("CONTROL: the Sessions section's top layer has no text")
	}

	// Turn off: saved for user 1, back to the switch saying so.
	rec := postSessionsSwitch(s, "0")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account?notify=sessions-saved#route-reply-no-confirm" {
		t.Fatalf("Turn off: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	if on, err := prefs.RouteReplyNoConfirm(asRole(authz.RoleMember), 1); err != nil || on {
		t.Fatalf("after Turn off the store reads on=%v err=%v", on, err)
	}
	page = pageAs(t, s.handleAccountPage, "/account?notify=sessions-saved", authz.RoleMember)
	for _, want := range []string{
		`data-testid="route-reply-no-confirm" data-state="off"`,
		`<span id="route-reply-no-confirm-state">Off.</span>`,
		`<p role="status" class="text-sm font-semibold text-fg">Saved.</p>`,
		`<input type="hidden" name="on" value="1">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("after Turn off the page has no %s", want)
		}
	}

	// Turn on again.
	if rec := postSessionsSwitch(s, "1"); rec.Code != http.StatusSeeOther {
		t.Fatalf("Turn on: %d %s", rec.Code, rec.Body)
	}
	if on, err := prefs.RouteReplyNoConfirm(asRole(authz.RoleMember), 1); err != nil || !on {
		t.Fatalf("after Turn on the store reads on=%v err=%v", on, err)
	}
	if rec := postSessionsSwitch(s, "yes"); rec.Code != http.StatusBadRequest {
		t.Fatalf("on=yes: %d, want 400", rec.Code)
	}
	if on, _ := prefs.RouteReplyNoConfirm(asRole(authz.RoleMember), 1); !on {
		t.Fatal("a refused value changed the switch")
	}
}

// TestTheSessionsSwitchIsNotDrawnWithRoutingOff: the same server with session
// routing off draws no Sessions section, and its POST is refused.
func TestTheSessionsSwitchIsNotDrawnWithRoutingOff(t *testing.T) {
	s := plainAccountServer(t)
	page := pageAs(t, s.handleAccountPage, "/account", authz.RoleMember)
	if strings.Contains(page, "route-reply-no-confirm") || strings.Contains(page, `id="sessions"`) {
		t.Fatal("the Sessions switch is drawn with session routing off")
	}
	if rec := postSessionsSwitch(s, "0"); rec.Code != http.StatusConflict {
		t.Fatalf("its POST with routing off: %d, want 409", rec.Code)
	}
	// Control: the same page with routing on draws it.
	s.ext.Routes, s.ext.Routing = spareRoutes{}, &Routing{}
	if page := pageAs(t, s.handleAccountPage, "/account", authz.RoleMember); !strings.Contains(page, `id="route-reply-no-confirm"`) {
		t.Fatal("CONTROL: with routing on the switch is not drawn")
	}
}
