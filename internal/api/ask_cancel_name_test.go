package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/askq"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// The cancel tests' fixture: window main@1 (Claude session "sess-1") whose
// host labels it "vellumtide:1", and whose conversation the VIEWER (user 1)
// named cancelStable. The stable name, the codename and the tmux session
// ("main") are pairwise distinct, so a dialog built from the wrong one
// cannot pass.
const cancelStable = "Quarterly tax filing"

// cancelDialog is the markup "Cancel question"'s dialog names a window by.
func cancelDialog(name string) string {
	return `Send Esc to <span data-ask-cancel-name="">` + name + `</span>? The question is dismissed.`
}

// namedAskServer is askServer with the fixture's label and stored name.
func namedAskServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	am, s, ts := askServer(t, true)
	am.mu.Lock()
	am.windows[0].Label = "vellumtide:1"
	am.mu.Unlock()
	s.ext.Focus = &memFocus{rows: map[focus.Subject]focus.Focus{
		focus.MirrorSubject("sess-1"): {Subject: focus.MirrorSubject("sess-1"), Title: "Filing the Q3 return",
			UpdatedAt: time.Now(), Name: focus.Name{Auto: cancelStable}},
	}}
	return s, ts
}

// TestCancelQuestionsDialogNamesTheWindowByItsStableName: a question card's
// "Cancel question" dialog calls the window by its stable name — the name its
// Rendered view's header draws (mirrorWindowName) — not by its codename. The
// operator asked for the readable name wherever an agent is shown.
//
// REGRESSION TEST: red at cca67dd57 (the dialog read "Send Esc to
// vellumtide?": e.DisplayTitle()). The window with no name still reads its
// codename: TestCancelQuestionIsOneConfirmedEscape ("main").
func TestCancelQuestionsDialogNamesTheWindowByItsStableName(t *testing.T) {
	s, ts := namedAskServer(t)
	register(t, ts)
	card := region(t, s, ts, `data-ask-state="pending"`)
	if !strings.Contains(card, "data-ask-cancel-dialog") {
		t.Fatalf("CONTROL: the pending card offers no Cancel dialog:\n%s", card)
	}
	if want := cancelDialog(cancelStable); !strings.Contains(card, want) {
		t.Errorf("the Cancel dialog lacks %q:\n%s", want, card)
	}
	for _, raw := range []string{"vellumtide</span>", ">main</span>"} {
		if strings.Contains(card, raw) {
			t.Errorf("the Cancel dialog still names the window by a technical name (%q)", raw)
		}
	}
}

// TestATeamSessionsCancelDialogKeepsItsCodename: on a TEAM host's window the
// viewer's own stored name for a conversation is NOT the team's name for it
// (G4: names are keyed per viewer; mirrorNameUnlessTeamCtx), so the dialog
// names the window by its codename — while the same window viewed as the
// owner's own (the positive control) reads the stored name. Kills a
// mirrorNameUnlessTeamCtx that forgets the team-host rule.
func TestATeamSessionsCancelDialogKeepsItsCodename(t *testing.T) {
	s, _ := namedAskServer(t)
	own := operatorCtx()
	var h mirror.HostView
	var e mirror.SessionView
	found := false
	for _, hv := range s.ext.Mirror.Hosts(own) {
		for _, ev := range mirror.Ordered([]mirror.HostView{hv}) {
			if ev.Session == "main" {
				h, e, found = hv, ev, true
			}
		}
	}
	if !found {
		t.Fatal("CONTROL: the fixture's window main@1 is not listed")
	}
	x := askq.Entry{Key: askq.Key{ToolUseID: "toolu_team1"}, Questions: gateQs(t), State: askq.Pending}
	render := func(v ui.MirrorAskLiveView) string {
		var b strings.Builder
		if err := ui.MirrorAsksLive([]ui.MirrorAskLiveView{v}).Render(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if got := render(s.questionCard(own, h, e, x)); !strings.Contains(got, cancelDialog(cancelStable)) {
		t.Fatalf("CONTROL: the owner's own window's dialog does not read its stored name:\n%s", got)
	}
	team := mirror.ForOwner(own, askTeamOwner)
	got := render(s.questionCard(team, h, e, x))
	if strings.Contains(got, cancelStable) {
		t.Errorf("a team session's Cancel dialog names it by the viewer's own stored name %q:\n%s", cancelStable, got)
	}
	if !strings.Contains(got, cancelDialog("vellumtide")) {
		t.Errorf("a team session's Cancel dialog does not name it by its codename:\n%s", got)
	}
}

// TestARenameFromTheViewRenamesItsInfoSheetAsAReloadWould: through the real
// route, a rename posted from the Rendered view answers the header's ⓘ — its
// trigger and its sheet's heading — out of band, each EXACTLY what a reload of
// the page draws, and carries the new name in its settle event for the
// question cards' Cancel dialogs. Red at 786447690 (the answer had no ⓘ, so
// the sheet kept the old name until a reload).
func TestARenameFromTheViewRenamesItsInfoSheetAsAReloadWould(t *testing.T) {
	const renamed = "Vendor invoice triage"
	store := &memFocus{rows: map[focus.Subject]focus.Focus{}}
	fm := &fakeMirror{online: true, v2: &fakeMirrorV2{}, windows: namedWindows()}
	s, ts := focusMirrorServer(t, fm, store, nil)
	view := ref("main", "@1").ViewPath()
	rec := postFrom(t, s, ui.SessionNamePath, renameForm(renamed), view)
	expectNoReload(t, "rename", rec)
	body := rec.Body.String()
	_, page := mirrorGet(t, s, ts, view)
	for _, el := range []struct{ open, close string }{
		{`<p id="` + ui.MirrorPlaceSheetID + `-title"`, `</p>`},
		{`<button type="button" id="` + ui.MirrorPlaceSheetID + `-open"`, `</button>`},
	} {
		got, want := elementOf(body, el.open, el.close), elementOf(page, el.open, el.close)
		if want == "" {
			t.Fatalf("CONTROL: the page draws no %s", el.open)
		}
		if !strings.Contains(got, `hx-swap-oob="outerHTML"`) {
			t.Errorf("the answer does not swap %s out of band:\n%s", el.open, body)
		}
		if withoutOOBAttr(got) != want {
			t.Errorf("the answer's %s is not the page's:\n answer %s\n page   %s", el.open, got, want)
		}
		if !strings.Contains(want, renamed) {
			t.Errorf("control: the page's %s does not name %q:\n%s", el.open, renamed, want)
		}
	}
	raw := rec.Header().Get("HX-Trigger-After-Settle")
	var ev map[string]map[string]string
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatal(err)
	}
	if got := ev[ui.RenameEvent]["name"]; got != renamed {
		t.Errorf("the settle event's name = %q; want %q (the Cancel dialogs')", got, renamed)
	}
}
