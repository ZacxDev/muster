package api

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
)

// TestAMessageToAnotherRuntimesSessionAnswersItsAsks: what the owner writes to an opencode
// or Codex session answers the question it asked, as for Claude Code. It leaves alone the
// question of a session with the same id under another runtime, and the card on which the
// owner confirms what the session may do, which muster files itself (an invariant).
func TestAMessageToAnotherRuntimesSessionAnswersItsAsks(t *testing.T) {
	for _, c := range []struct {
		w          mirror.Window
		key, other string
	}{
		{ocWindows()[0], "opencode:ses_0fixture1a2b", "codex:ses_0fixture1a2b"},
		{codexSendWindows()[0], "codex:" + codexThread, codexThread},
	} {
		f := newAttnFixture(t)
		f.mirror.windows, f.mirror.openCodeSend, f.mirror.codexSend = []mirror.Window{c.w}, true, true
		asker := attention.Asker{MirrorHost: "ws", MirrorSession: c.key, Label: "main:1 @ ws"}
		ask := f.askAs(t, asker, "Run the migration?")
		foreign := f.askAs(t, attention.Asker{MirrorHost: "ws", MirrorSession: c.other, Label: "x"}, "Not this one's?")
		card, err := f.attn.Create(asUser(1), attention.New{Asker: attention.Asker{System: true, Label: hostDecisionLabel}, Options: []string{hostDecisionConfirm, hostDecisionRefuse},
			StepUp: &attention.StepUpCard{Tool: chiefRestartTool, Title: "Restart your chief?", Why: "It is stuck", Details: "A session asks.", Asker: "main:1"}})
		if err != nil {
			t.Fatal(err)
		}
		rd, hdr := form(url.Values{"host": {"ws"}, "session": {"main"}, "window": {"@1"}, "agent_session": {c.w.AgentSession}, "text": {"yes"}})
		if w := f.call(t, http.MethodPost, "/mirror/view/send", rd, merge(f.operator(), hdr)); w.Code != http.StatusNoContent {
			t.Fatalf("%s: send: %d %s", c.key, w.Code, w.Body)
		}
		if st := f.askStatus(t, ask.ID); st.Status != attention.AnsweredInSession || st.Answer != "yes" {
			t.Errorf("%s: its question is %s", c.key, st.Status)
		}
		for what, id := range map[string]int64{"another session's question": foreign.ID, "its confirmation card": card.ID} {
			if st := f.askStatus(t, id); st.Status != attention.Open {
				t.Errorf("%s: %s is %s", c.key, what, st.Status)
			}
			if _, err := f.attn.Cancel(asUser(1), id); err != nil {
				t.Fatal(err)
			}
		}
	}
}
