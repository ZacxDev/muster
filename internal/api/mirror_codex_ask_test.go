package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/askattempt"
	"github.com/ZacxDev/muster/internal/asklog"
	"github.com/ZacxDev/muster/internal/mirror"
)

// A CODEX WINDOW'S ASK, THROUGH THE REAL ROUTES (ask_words.go, mirror_opencode_ask.go):
// the card shows the whole command and whose words the reason is, and its submit relays
// exactly that ask's answer.
//
// 🔴 REGRESSION TEST. Before, a Codex approval was one waiting line with no answer.

var (
	cxAskApproval = "cxa_" + strings.Repeat("0a", 16)
	cxAskQuestion = "cxq_" + strings.Repeat("0b", 16)
)

const cxAskThread = "01900000-0000-7000-8000-0000000000e9"

// cxAskMirror is ocFormMirror's host "ws" whose window @1 runs Codex, waiting on p.
type cxAskMirror struct {
	*ocFormMirror
	answers bool
}

func (m *cxAskMirror) Hosts(ctx context.Context) []mirror.HostView {
	hs := m.fakeMirror.Hosts(ctx)
	for i := range hs {
		hs[i].CodexAnswer = m.answers
	}
	return hs
}

func (m *cxAskMirror) OpenCodeForm(_ context.Context, _, _, _, promptID string) (mirror.OpenCodeForm, error) {
	if m.custom == nil || m.custom.PromptID != promptID {
		return mirror.OpenCodeForm{}, mirror.ErrOpenCodeAskGone
	}
	return *m.custom, nil
}

func cxAskServer(t *testing.T, p *mirror.Pending, f *mirror.OpenCodeForm) (*cxAskMirror, *Server, *httptest.Server) {
	t.Helper()
	m := &cxAskMirror{ocFormMirror: newOCFormMirror(false), answers: true}
	m.windows = []mirror.Window{{Session: "main", ID: "@1", Active: true, Command: "codex", Runtime: "codex", AgentSession: cxAskThread,
		AgentBind: "verified", Status: "waiting", StatusSince: 1792000001111, Pending: p}}
	m.custom = f
	s, ts := viewServer(t, m.fakeMirror)
	s.UseExtensions(Extensions{Mirror: m, Notes: stubNotesStore{}, Agents: mirrorAgents{}, SessionLiveness: stubLiveness{}, Provisioner: newFakeTerminal(), Attention: emptyAttention{}})
	return m, s, ts
}

func cxApprovalAsk(a mirror.CodexApproval) (*mirror.Pending, *mirror.OpenCodeForm) {
	f := mirror.CodexApprovalForm(cxAskApproval, a)
	p := &mirror.Pending{Kind: "permission", Tool: "Command", Summary: mirror.OneLine(a.Command, 120), Detail: a.Reason, PromptID: cxAskApproval}
	if a.Blocked == "" && p.Summary == a.Command {
		p.Choices = "once reject"
	}
	return p, &f
}

// TestACodexApprovalsCardShowsTheWholeCommand, line breaks and all, escaped, with
// Codex's reason under Codex's name; Allow once and Reject and nothing wider; and the
// submit relays the pick for that ask alone, once.
func TestACodexApprovalsCardShowsTheWholeCommand(t *testing.T) {
	m, s, ts := cxAskServer(t, nil, nil)
	m.windows[0].Pending, m.custom = cxApprovalAsk(mirror.CodexApproval{Command: "make a &&\n  rm -rf <b>", Reason: "It is safe, says me.", Dir: "/srv/x", Unsandboxed: true})
	_, card := mirrorGet(t, s, ts, asksPath)
	for _, want := range []string{"Codex is asking", "make a &amp;&amp;\n  rm -rf &lt;b&gt;</pre>", `Codex says: </span><bdi>It is safe, says me.</bdi>`, "In /srv/x",
		"It asks to run outside Codex&#39;s sandbox", "Allow this command to run, once?", "Allow once", "Reject", `name="a0" value="1"`,
		"Codex&#39;s terminal is waiting for your answer here. Press any key there (not Esc, which stops the turn) and it asks in the terminal instead."} {
		if !strings.Contains(card, want) {
			t.Errorf("the card lacks %q:\n%s", want, card)
		}
	}
	for _, no := range []string{"Type your own answer", "always", "Always", "don't ask again", "opencode", "Claude"} {
		if strings.Contains(card, no) {
			t.Errorf("the card holds %q", no)
		}
	}
	for i := range 2 { // a double submit
		if resp, body := answerReq(t, s, ts, answerForm(cxAskApproval, "a0", "0"), "", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Answered here — Codex has it.") ||
			!strings.Contains(body, "rm -rf") {
			t.Fatalf("submit %d = %d:\n%s", i, resp.StatusCode, body)
		}
	}
	calls, picks := m.got()
	if len(calls) != 1 || calls[0] != "ws main @1 "+cxAskApproval || picks[0][0].Key != "decision" || len(picks[0][0].Picks) != 1 || picks[0][0].Picks[0] != 0 {
		t.Fatalf("relayed %v %+v", calls, picks)
	}
}

// TestACodexCommandThatCannotBeAllowedSaysWhy: only Reject is offered, in the view; the
// Asks card sends there. An Allow that is not on the card is refused.
func TestACodexCommandThatCannotBeAllowedSaysWhy(t *testing.T) {
	for blocked, words := range map[string]string{
		"long":   "This command is too long to show here in full, so it can&#39;t be allowed from muster.",
		"hidden": "Part of this command looks like a password or a key and is hidden here, so it can&#39;t be allowed from muster.",
		"unseen": "This command holds characters that can&#39;t be shown faithfully here, so it can&#39;t be allowed from muster.",
		"other":  "This isn&#39;t a plain command, and muster can&#39;t show everything it asks for, so it can&#39;t be allowed from muster.",
	} {
		m, s, ts := cxAskServer(t, nil, nil)
		m.windows[0].Pending, m.custom = cxApprovalAsk(mirror.CodexApproval{Command: "x", Blocked: blocked})
		_, card := mirrorGet(t, s, ts, asksPath)
		if !strings.Contains(card, words) || strings.Contains(card, "Allow once") || !strings.Contains(card, "Reject") {
			t.Errorf("%s:\n%s", blocked, card)
		}
		if resp, _ := answerReq(t, s, ts, answerForm(cxAskApproval, "a0", "1"), "", ""); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: an Allow it does not offer = %d", blocked, resp.StatusCode)
		}
		items := s.waitingSessions(s.attentionPrincipal(context.Background(), 1))
		if len(items) != 1 || answerableItem(items[0]) {
			t.Fatalf("%s: items %+v", blocked, items)
		}
		if h := attentionItemsHTML(items, time.Now()); !strings.Contains(h, "Open the session to answer it: its view shows the whole command.") || strings.Contains(h, "data-opencode-choice") {
			t.Errorf("%s: the Asks card:\n%s", blocked, h)
		}
		if calls, _ := m.got(); len(calls) != 0 {
			t.Errorf("%s: relayed %v", blocked, calls)
		}
	}
}

// TestACodexAskIsAnsweredFromTheAsksPage: an approval whose line is the whole command
// has its two buttons, a question its options; the push names only "Command". The
// answer says who took it, and a late one that nothing was answered.
func TestACodexAskIsAnsweredFromTheAsksPage(t *testing.T) {
	m, s, ts := cxAskServer(t, nil, nil)
	m.windows[0].Pending, m.custom = cxApprovalAsk(mirror.CodexApproval{Command: "npm publish", Reason: "to release"})
	items := s.waitingSessions(s.attentionPrincipal(context.Background(), 1))
	if len(items) != 1 || items[0].Text != "npm publish" || items[0].Detail != "Codex says: to release" || !answerableItem(items[0]) {
		t.Fatalf("items %+v", items)
	}
	if n := attentionNotification(items[0], false); strings.Contains(n.Title+n.Body, "publish") || !strings.Contains(n.Body, "Command") {
		t.Fatalf("the push says %q %q", n.Title, n.Body)
	}
	form := url.Values{"host": {"ws"}, "session": {"main"}, "window": {"@1"}, "prompt": {cxAskApproval}, "choice": {"once"}}
	resp, _ := postOpenCode(t, ts, sessionCookieFor(s), ts.URL, form)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/asks?answered=codex" {
		t.Fatalf("answer = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if calls, _ := m.got(); len(calls) != 1 || calls[0] != "ws main @1 "+cxAskApproval+" once" {
		t.Fatalf("relayed %v", calls)
	}
	m.err = mirror.ErrOpenCodeAskGone
	if resp, body := postOpenCode(t, ts, sessionCookieFor(s), ts.URL, form); resp.StatusCode != http.StatusConflict || !strings.Contains(body, "Codex is no longer waiting on that here") {
		t.Fatalf("a late answer = %d:\n%s", resp.StatusCode, body)
	}
	m.windows[0].Pending = &mirror.Pending{Kind: "question", Tool: "question", Summary: "Which?", PromptID: cxAskQuestion, Options: "red\nblue"}
	if h := attentionItemsHTML(s.waitingSessions(s.attentionPrincipal(context.Background(), 1)), time.Now()); !strings.Contains(h, `data-opencode-choice="blue"`) {
		t.Fatalf("the question:\n%s", h)
	}
}

// TestWhatCodexAsksInItsTerminalSaysSo: the view says it is answered there, and offers
// nothing.
func TestWhatCodexAsksInItsTerminalSaysSo(t *testing.T) {
	for name, c := range map[string]struct {
		p    *mirror.Pending
		says []string
	}{
		"a command":  {&mirror.Pending{Kind: "permission", Tool: "Command", Summary: "npm publish"}, []string{"npm publish", "Codex is asking this in its terminal now, and only the terminal can answer it."}},
		"unnamed":    {&mirror.Pending{Tool: "Command", Summary: "Command: ls", Last: "x"}, []string{"Command: ls", "only the terminal can answer it."}},
		"unknown":    {nil, []string{"Codex is asking in its terminal.", "only the terminal can answer it."}},
		"a question": {&mirror.Pending{Kind: "question", Tool: "question", Summary: "Which?"}, []string{"Which?", "muster can&#39;t pass an answer to this Codex"}},
	} {
		_, s, ts := cxAskServer(t, c.p, nil)
		_, card := mirrorGet(t, s, ts, asksPath)
		for _, want := range c.says {
			if !strings.Contains(card, want) {
				t.Errorf("%s: the card lacks %q:\n%s", name, want, card)
			}
		}
		if strings.Contains(card, "data-ask-submit") || strings.Contains(card, "waiting for your answer here") {
			t.Errorf("%s: the card offers an answer:\n%s", name, card)
		}
		if n := len(s.waitingSessions(s.attentionPrincipal(context.Background(), 1))); n != 1 {
			t.Errorf("%s: %d items", name, n)
		}
	}
}

// TestTheLogsKnowACodexAskAsCodexs, by the names their tables take (migration 0266).
func TestTheLogsKnowACodexAskAsCodexs(t *testing.T) {
	rt, _ := mirror.LookupRuntime("codex")
	if k, r := askLogOpenCodeKind(rt, "permission"); k != "codex_permission" || r != "codex" {
		t.Errorf("an approval is %s of %s", k, r)
	}
	if k, r := askLogOpenCodeKind(rt, "question"); k != "codex_question" || r != "codex" {
		t.Errorf("a question is %s of %s", k, r)
	}
	if askWordsOf("codex").attempt != askattempt.RuntimeCodex || asklog.KindCodexQuestion != "codex_question" {
		t.Error("the attempt log")
	}
	for _, r := range mirror.Runtimes() {
		if _, ok := runtimeAskWords[r.Name]; ok != r.PendingNamesAsk {
			t.Errorf("%s names its asks (%v) and has words for them: %v", r.Name, r.PendingNamesAsk, ok)
		}
	}
}
