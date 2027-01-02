package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
)

// TestAnOfficersHandOffWithNoChiefIsPutToTheOwner: with no chief on, an
// officer's hand-off — untargeted, and with a target — is no longer refused:
// each records its hand-off row stamped delivered (never "due" for a chief
// that is off) and raises ONE owner start card of muster's own on the task,
// whose row names the hand-off and, for the targeted one, its target. (That
// such a card's Start agent starts the officer's task is
// TestAnOfficersHandOffCardStartsItsTask.)
func TestAnOfficersHandOffWithNoChiefIsPutToTheOwner(t *testing.T) {
	w := officerTaskWorld(t, false)
	w.setAsideChiefs(t)
	w.srv.ext.ChiefDispatch = plugins.NewPG(w.f.pool)
	sys := authz.System(context.Background())
	t.Cleanup(func() { _, _ = w.f.pool.Exec(sys, `DELETE FROM officer_task_handoffs`) })
	for _, c := range []struct{ name, target string }{{"untargeted", ""}, {"targeted", "pod/claude-code"}} {
		task := w.fileTask(w.workItem("officer-handoff-osc-"+c.name), "officer-task-fixture osc "+c.name, "no chief").TaskID
		args := map[string]any{"task_id": task, "why": "needs a shell"}
		if c.target != "" {
			args["target"] = c.target
		}
		b, _ := json.Marshal(args)
		out := w.call("officer_task_handoff", string(b))
		if isToolErr(out) || !strings.Contains(out, "card filed for your owner") {
			t.Fatalf("%s hand-off with no chief: %s", c.name, out)
		}
		var due int
		if err := w.f.pool.QueryRow(sys, `SELECT count(*) FROM officer_task_handoffs WHERE task_id = $1 AND chief_turn_at IS NULL`, task).Scan(&due); err != nil || due != 0 {
			t.Fatalf("%s: %d hand-off(s) still due for a chief (%v), want none", c.name, due, err)
		}
		var askID int64
		if err := w.f.pool.QueryRow(sys, `SELECT id FROM attention_asks WHERE task_id = $1 AND status = 'open'`, task).Scan(&askID); err != nil {
			t.Fatalf("%s: the owner's card: %v", c.name, err)
		}
		a, err := w.srv.ext.Attention.Get(asUser(1), askID)
		if err != nil || !a.Asker.System || len(a.Options) != 2 || a.Options[0] != ownerStartAgentOption {
			t.Fatalf("%s: card %+v (%v), want muster's with Start agent", c.name, a, err)
		}
		card, ok, err := plugins.NewPG(w.f.pool).OwnerStartCardByAsk(asUser(1), askID)
		want := c.target
		if want == "" {
			want = "pod/claude-code" // fixed when the card is raised: muster's first target
		}
		if err != nil || !ok || card.TaskID != task || card.Handoff <= 0 || card.Target != want {
			t.Fatalf("%s: card row %+v %v %v, want the task, the hand-off and the target %q", c.name, card, ok, err, want)
		}
	}
}
