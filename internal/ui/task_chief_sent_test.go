package ui

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/notes"
)

// TestTheTaskPageSaysWhereTheChiefSentIt: the detail shape names the session,
// why and what came of it, as text; the board and a task never sent say
// nothing.
func TestTheTaskPageSaysWhereTheChiefSentIt(t *testing.T) {
	render := func(v TaskCardView) string {
		var b strings.Builder
		if err := noteCard(v).Render(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	n := notes.Note{ID: 7, Title: "Personal keys", Status: "open"}
	sent := &ChiefSentView{Session: "<b>Sign-in</b>", Href: "/mirror/view?host=box", Why: "It did <i>the first</i>.", Outcome: "Waiting for it to answer."}
	got := render(TaskCardView{Note: n, Detail: true, ChiefSent: sent})
	for _, want := range []string{"data-task-chief-sent", "Your chief sent this to ", "&lt;b&gt;Sign-in&lt;/b&gt;", `href="/mirror/view?host=box"`,
		"Why: It did &lt;i&gt;the first&lt;/i&gt;.", "Waiting for it to answer."} {
		if !strings.Contains(got, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for name, v := range map[string]TaskCardView{
		"the board":                   {Note: n, ChiefSent: sent},
		"a task the chief never sent": {Note: n, Detail: true},
	} {
		if strings.Contains(render(v), "data-task-chief-sent") {
			t.Errorf("%s says where the chief sent it", name)
		}
	}
}
