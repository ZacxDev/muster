package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/askattempt"
	"github.com/ZacxDev/muster/internal/asklog"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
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
	dismissed []string // the questions dismissed
	answers   bool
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
	if a.Blocked == "" {
		p.Choices, p.Dir, p.Escalated = "once reject", a.Dir, a.Unsandboxed
	}
	p.Summary = a.Command
	return mirror.CleanPending(p), &f
}

// TestACodexApprovalsCardShowsTheWholeCommand, line breaks and all, escaped, with
// Codex's reason under Codex's name; Allow once and Reject and nothing wider; and the
// submit relays the pick for that ask alone, once.
func TestACodexApprovalsCardShowsTheWholeCommand(t *testing.T) {
	m, s, ts := cxAskServer(t, nil, nil)
	m.windows[0].Pending, m.custom = cxApprovalAsk(mirror.CodexApproval{Command: "make a &&\n  rm -rf <b>", Reason: "It is safe, says me.", Dir: "/srv/x", Unsandboxed: true})
	_, card := mirrorGet(t, s, ts, asksPath)
	for _, want := range []string{"Codex is asking", "make a &amp;&amp;\n  rm -rf &lt;b&gt;</pre>", `Codex says: </span><bdi>It is safe, says me.</bdi>`, "Folder, as Codex gives it: /srv/x",
		"It would run outside Codex&#39;s sandbox, with everything the user it runs as can reach.", "Allow this command to run, once?", "Allow once", "Reject", `name="a0" value="1"`,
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
		"unseen": "This command holds characters that are invisible or can&#39;t be shown faithfully here, so it can&#39;t be allowed from muster.",
		"network": "Codex may be asking to open a network connection here (its reason starts with &#34;network-access&#34;), not to run this command. " +
			"muster can&#39;t tell which, so it can&#39;t be allowed from muster.",
		"permissions": "This command may ask for more than Codex tells muster, such as extra permissions, so it can&#39;t be allowed from muster.",
		"dir":         "muster can&#39;t show which folder this command would run in, so it can&#39;t be allowed from muster.",
		"other":       "This isn&#39;t a plain command, and muster can&#39;t show everything it asks for, so it can&#39;t be allowed from muster.",
	} {
		m, s, ts := cxAskServer(t, nil, nil)
		m.windows[0].Pending, m.custom = cxApprovalAsk(mirror.CodexApproval{Command: "x", Blocked: blocked})
		_, card := mirrorGet(t, s, ts, asksPath)
		if !strings.Contains(card, words) || strings.Contains(card, "Allow once") || !strings.Contains(card, "Reject") ||
			strings.Contains(card, "to run, once?") {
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
	m.windows[0].Pending, m.custom = cxApprovalAsk(mirror.CodexApproval{Command: "npm publish", Reason: "to release", Dir: "/srv/x", Unsandboxed: true})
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
	m.windows[0].Pending = &mirror.Pending{Kind: "question", Tool: "question", Summary: "Which?", PromptID: cxAskQuestion, Choices: "answer", Options: "red\nblue"}
	if h := attentionItemsHTML(s.waitingSessions(s.attentionPrincipal(context.Background(), 1)), time.Now()); !strings.Contains(h, `data-opencode-choice="blue"`) {
		t.Fatalf("the question:\n%s", h)
	}
}

// sandboxedWords is what every approval that stays in the sandbox says.
const sandboxedWords = "Codex doesn&#39;t ask to leave its sandbox for this command, and muster isn&#39;t told why it needs your permission. Codex may be trying the command again after a blocked network connection, without telling muster which address."

// TestTheCardSaysWhatMusterIsNotTold, of a command that stays in the sandbox, one that
// cannot be allowed too; not of one that leaves it.
func TestTheCardSaysWhatMusterIsNotTold(t *testing.T) {
	for name, c := range map[string]struct {
		a    mirror.CodexApproval
		says bool
	}{
		"in the sandbox":     {mirror.CodexApproval{Command: "ls", Dir: "/w"}, true},
		"with a reason":      {mirror.CodexApproval{Command: "ls", Dir: "/w", Reason: "to look"}, true},
		"not to be allowed":  {mirror.CodexApproval{Command: "ls", Dir: "/w", Blocked: "permissions"}, true},
		"out of the sandbox": {mirror.CodexApproval{Command: "ls", Dir: "/w", Unsandboxed: true}, false},
		"a connection":       {mirror.CodexApproval{Command: "ls", Dir: "/w", Blocked: "network"}, false},
	} {
		m, s, ts := cxAskServer(t, nil, nil)
		m.windows[0].Pending, m.custom = cxApprovalAsk(c.a)
		if _, card := mirrorGet(t, s, ts, asksPath); strings.Contains(card, sandboxedWords) != c.says {
			t.Errorf("%s:\n%s", name, card)
		}
	}
}

// TestARowThatOffersToAllowSaysEverything: beside the two buttons, unfolded and
// unclamped, stand the command, the folder, what it asks of the sandbox, and Codex's
// whole reason; a focus title, which folds a row's second line away, folds none of it.
// A command whose row cannot say it all has no button.
func TestARowThatOffersToAllowSaysEverything(t *testing.T) {
	for name, c := range map[string]struct {
		a    mirror.CodexApproval
		says []string
	}{
		"out of the sandbox": {mirror.CodexApproval{Command: "npm publish", Reason: "to release", Dir: "/srv/x", Unsandboxed: true},
			[]string{`Folder, as Codex gives it: <bdi dir="ltr">/srv/x</bdi>`, "It would run outside Codex&#39;s sandbox, with everything the user it runs as can reach.", `Codex says: <bdi dir="ltr">to release</bdi>`}},
		"in it": {mirror.CodexApproval{Command: "npm publish", Dir: "/srv/x"},
			[]string{`Folder, as Codex gives it: <bdi dir="ltr">/srv/x</bdi>`, sandboxedWords}},
		"a long folder":              {a: mirror.CodexApproval{Command: "npm publish", Dir: "/" + strings.Repeat("a", 61)}},
		"a long reason":              {a: mirror.CodexApproval{Command: "npm publish", Dir: "/srv/x", Reason: strings.Repeat("a", 121)}},
		"a letter that looks like a": {a: mirror.CodexApproval{Command: "npm run r\u0430w", Dir: "/srv/x"}},
	} {
		m, s, _ := cxAskServer(t, nil, nil)
		m.windows[0].Pending, m.custom = cxApprovalAsk(c.a)
		items := s.waitingSessions(s.attentionPrincipal(context.Background(), 1))
		items[0].Focus = "Release the package"
		for where, h := range map[string]string{"feed": attentionItemsHTML(items, time.Now()), "session page": attentionItemHTML(items[0], time.Now(), "/x")} {
			open, _, _ := strings.Cut(h, "data-asks-card-more")
			if (c.says != nil) != strings.Contains(h, `data-opencode-choice="once"`) {
				t.Fatalf("%s, %s: offers it or not:\n%s", name, where, h)
			}
			for _, want := range c.says {
				if strings.Count(open, want) != 1 {
					t.Errorf("%s, %s: the open row lacks %q:\n%s", name, where, want, h)
				}
			}
			if i := strings.Index(open, ">npm publish</bdi>"); c.says != nil && (i < 0 || strings.Contains(open[strings.LastIndex(open[:i], "<p "):i], "asks-clamp")) {
				t.Errorf("%s, %s: the command is not whole:\n%s", name, where, h)
			}
		}
	}
}

// TestTheCardNamesCharactersThatLookLikeOthers.
func TestTheCardNamesCharactersThatLookLikeOthers(t *testing.T) {
	m, s, ts := cxAskServer(t, nil, nil)
	m.windows[0].Pending, m.custom = cxApprovalAsk(mirror.CodexApproval{Command: "./gr\u0430dlew", Dir: "/srv/x"})
	if _, card := mirrorGet(t, s, ts, asksPath); !strings.Contains(card, "Check these characters. They are not plain English letters or signs, and some look just like one: \u0430 (U+0430)") {
		t.Fatalf("the card:\n%s", card)
	}
}

func (m *cxAskMirror) DismissCodexQuestion(_ context.Context, host, session, window, promptID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dismissed = append(m.dismissed, strings.Join([]string{host, session, window, promptID}, " "))
	return m.err
}

// TestACodexQuestionCanBePutAway, from its card and from Asks, with a sign-in that is no
// longer fresh; one muster has no form for says how to answer it, and names no terminal
// prompt that is gone.
func TestACodexQuestionCanBePutAway(t *testing.T) {
	m, s, ts := cxAskServer(t, &mirror.Pending{Kind: "question", Tool: "question", Summary: "Which?", PromptID: cxAskQuestion, TurnOver: 5}, nil)
	const how = "muster has no form for an answer to this question. Write your answer as a message to this session: in its terminal, or here if this computer lets muster reply to Codex."
	_, card := mirrorGet(t, s, ts, asksPath)
	if !strings.Contains(card, how) || !strings.Contains(card, "data-ask-dismiss") || strings.Contains(card, "Submit answers") {
		t.Fatalf("the card:\n%s", card)
	}
	h := attentionItemsHTML(s.waitingSessions(s.attentionPrincipal(context.Background(), 1)), time.Now())
	if !strings.Contains(h, how) || !strings.Contains(h, "data-codex-dismiss") || strings.Contains(h, "data-opencode-choice") {
		t.Fatalf("the Asks card:\n%s", h)
	}
	stale := staleCookieFor(s)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+ui.MirrorAskCancelPath, strings.NewReader(answerForm(cxAskQuestion).Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", stale)
	req.Header.Set("Origin", ts.URL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), "Dismissed here. Codex was told nothing: you can still answer it with a message.") {
		t.Fatalf("from the card = %d:\n%s", resp.StatusCode, b)
	}
	form := url.Values{"host": {"ws"}, "session": {"main"}, "window": {"@1"}, "prompt": {cxAskQuestion}, "dismiss": {"1"}}
	if resp, body := postOpenCode(t, ts, stale, ts.URL, form); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("from Asks = %d:\n%s", resp.StatusCode, body)
	}
	want := "ws main @1 " + cxAskQuestion
	if calls, _ := m.got(); len(calls) != 0 || len(m.dismissed) != 2 || m.dismissed[0] != want || m.dismissed[1] != want {
		t.Fatalf("answered %v, dismissed %v", calls, m.dismissed)
	}
}

// TestTheQueueSendsPastAQuestionItsTurnLeft: the queue's reading of such a window is
// idle since the turn ended; one that waits otherwise is not.
func TestTheQueueSendsPastAQuestionItsTurnLeft(t *testing.T) {
	for _, over := range []int64{0, 222} {
		failed, limit := &mirror.TurnError{Kind: "usage_limit", At: 222}, &mirror.HostLimit{}
		st := mirror.AgentState{Runtime: "codex", Status: "waiting", Since: 111, TurnOver: over, TurnError: failed, HostLimit: limit}
		if msg, _ := sendNowRefusal(st); (msg == "") != (over > 0) {
			t.Errorf("over %d: Send now says %q", over, msg)
		}
		if q := queueStateOf(st); q.Idle != (over > 0) || (over > 0 && (q.Since != 222 || q.TurnError != failed || q.HostLimit != limit)) {
			t.Errorf("over %d: the queue reads %+v", over, q)
		}
	}
}

// TestWhatCodexAsksInItsTerminalSaysSo: the view says it is answered there, and offers
// nothing.
func TestWhatCodexAsksInItsTerminalSaysSo(t *testing.T) {
	for name, c := range map[string]struct {
		p    *mirror.Pending
		says []string
	}{
		"a command": {&mirror.Pending{Kind: "permission", Tool: "Command", Summary: "npm publish"}, []string{"npm publish", "Codex is asking this in its terminal now, and only the terminal can answer it."}},
		"unnamed":   {&mirror.Pending{Tool: "Command", Summary: "Command: ls", Last: "x"}, []string{"Command: ls", "only the terminal can answer it."}},
		"unknown":   {nil, []string{"Codex is asking in its terminal.", "only the terminal can answer it."}},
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
