package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
)

// runtimeSuggestFixture is newSuggestFixture with window w, idle at the fixture's token,
// on a host that sends to opencode and Codex.
func runtimeSuggestFixture(t *testing.T, w mirror.Window, asks ...attention.Ask) *suggestFixture {
	t.Helper()
	return newSuggestFixture(t, func(fm *fakeMirror, ext *Extensions) {
		w.Status, w.StatusSince = mirror.StatusIdle, suggestTok
		fm.windows, fm.openCodeSend, fm.codexSend = []mirror.Window{w}, true, true
		fm.agentState.Runtime = w.AgentRuntime()
		ext.Attention = openAsks{asks: asks}
	})
}

// TestEveryRuntimeMusterSendsToGetsSuggestedReplies: an opencode window and a Codex one
// get the set a Claude Code window gets, and one muster does not send to gets none. A
// session's open ask, stored under its key, keeps them away.
func TestEveryRuntimeMusterSendsToGetsSuggestedReplies(t *testing.T) {
	for _, c := range []struct {
		name    string
		w       mirror.Window
		key     string
		unbound func(*mirror.Window)
	}{
		{"opencode", ocWindows()[0], "opencode:ses_0fixture1a2b", func(w *mirror.Window) { w.AgentSend = false }},
		{"Codex", codexSendWindows()[0], "codex:" + codexThread, func(w *mirror.Window) { w.AgentBind = mirror.AgentBindTitleOther }},
	} {
		f := runtimeSuggestFixture(t, c.w)
		if !f.turnEnd(t) || f.gen.n() != 1 {
			t.Fatalf("%s: %d calls", c.name, f.gen.n())
		}
		if v := f.get(t); len(v.Suggestions) != 1 || v.Suggestions[0].Text != "Go with (a), checkpoint every 500 rows" {
			t.Fatalf("%s: %+v", c.name, v)
		}
		ask := func(session string) attention.Ask {
			return attention.Ask{ID: 7, Question: "Which region?", Asker: attention.Asker{MirrorHost: "ws", MirrorSession: session}}
		}
		if f := runtimeSuggestFixture(t, c.w, ask(c.key)); f.turnEnd(t) || f.gen.n() != 0 {
			t.Errorf("%s: a set beside the session's own open ask", c.name)
		}
		if f := runtimeSuggestFixture(t, c.w, ask("another")); !f.turnEnd(t) {
			t.Errorf("%s: another session's ask kept them away", c.name)
		}
		c.unbound(&c.w)
		if f := runtimeSuggestFixture(t, c.w); f.turnEnd(t) || f.gen.n() != 0 || f.get(t).Reason != "muster does not send to this window" {
			t.Errorf("%s: a set for a window muster does not send to", c.name)
		}
	}
}

// TestASuggestionIsNeverServedToAnotherSession: a set belongs to the conversation it
// answers. The window moved to another one, of the same runtime or not, and even at the
// same status time: nothing is served.
func TestASuggestionIsNeverServedToAnotherSession(t *testing.T) {
	first := codexSendWindows()[0]
	other := first
	other.AgentSession = "00000000-0000-7000-8000-0000000000ff"
	sameID := ocWindows()[0]
	sameID.AgentSession = first.AgentSession
	for name, next := range map[string]mirror.Window{"another Codex conversation": other, "an opencode session of the same id": sameID} {
		f := runtimeSuggestFixture(t, first)
		if !f.turnEnd(t) || len(f.get(t).Suggestions) != 1 {
			t.Fatal("control: no set for the first conversation")
		}
		next.Status, next.StatusSince = mirror.StatusIdle, suggestTok
		f.fm.windows = []mirror.Window{next}
		if v := f.get(t); len(v.Suggestions) != 0 || v.Fingerprint != "" {
			t.Errorf("%s was offered the first one's replies: %+v", name, v)
		}
	}
}
