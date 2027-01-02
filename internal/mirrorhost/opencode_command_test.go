package mirrorhost

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/opencodehost/opencodetest"
)

// OPENCODE'S SLASH COMMANDS, HOST HALF: the menu's list and the run.

// TestASlashCommandIsRunNotSentAsText: a message that is one of the session's
// commands is run once as that command, with what follows it as its
// arguments, and no prompt is posted.
func TestASlashCommandIsRunNotSentAsText(t *testing.T) {
	for _, c := range []struct{ name, text, args string }{
		{"with arguments", "/review the branch", "the branch"},
		{"alone", "/review", ""},
		{"after a space", " /review", ""},
		{"after a newline and a tab", "\n\t/review now", "now"},
		{"after a no-break space", "\u00a0/review now", "now"},
		{"followed by a tab", "/review\tx", "x"},
		{"with more lines", "/review a\n\nb  c", "a\n\nb  c"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, src := sendFixture(t)
			d, wb := runSendHost(t, src, true, true)
			d.send(t, ocPaste(1, c.text, windowOf(t, d).StatusSince, "msg_fixtureone"))
			if m := pastedOf(t, d, 1); m.Error != "" {
				t.Fatalf("refused: %+v", m)
			}
			runs := srv.CommandRuns()
			if len(runs) != 1 || runs[0] != (opencodetest.CommandRun{Session: "ses_fixtureS", Name: "review", Text: c.args, Delivery: "queue"}) {
				t.Fatalf("ran %+v", runs)
			}
			if p := srv.PromptPosts(); p != 0 {
				t.Fatalf("%d prompts were posted too", p)
			}
			wb.mu.Lock()
			defer wb.mu.Unlock()
			if len(wb.pasted) != 0 {
				t.Fatal("keys were typed into a pane")
			}
		})
	}
}

// TestACommandInASubdirectoryIsRunAndAPathIsNot: a command's name may hold a
// "/"; text whose first word is no listed command is a message.
func TestACommandInASubdirectoryIsRunAndAPathIsNot(t *testing.T) {
	srv, src := sendFixture(t)
	srv.SetCommands([2]string{"git/commit", "commit"})
	d, _ := runSendHost(t, src, true, true)
	d.send(t, ocPaste(1, "/git/commit now", windowOf(t, d).StatusSince, "msg_fixtureone"))
	if m := pastedOf(t, d, 1); m.Error != "" {
		t.Fatalf("refused: %+v", m)
	}
	d2, _ := runSendHost(t, src, true, true)
	d2.send(t, ocPaste(2, "/git/config is wrong", windowOf(t, d2).StatusSince, "msg_fixturetwo"))
	if m := pastedOf(t, d2, 2); m.Error != "" {
		t.Fatalf("refused: %+v", m)
	}
	runs, prompts := srv.CommandRuns(), srv.Prompts()
	if len(runs) != 1 || runs[0].Name != "git/commit" || runs[0].Text != "now" || len(prompts) != 1 || prompts[0].Text != "/git/config is wrong" {
		t.Fatalf("ran %+v, sent %+v", runs, prompts)
	}
}

// TestACommandPassesEveryCheckOfASend: a command is refused where a message
// is, with the same words, and nothing runs.
func TestACommandPassesEveryCheckOfASend(t *testing.T) {
	for _, c := range []struct {
		name, refusal, words string
		send                 bool
		paste                func(mirror.Msg) mirror.Msg
		prep                 func(*testing.T, *opencodetest.Server, *OpenCodeSource)
	}{
		{"the flag off", "opencode-off", mirror.PasteRefusedOpenCodeOffText, false, nil, nil},
		{"a stale status time", "opencode-not-idle", mirror.PasteRefusedOpenCodeUnknownText, true,
			func(m mirror.Msg) mirror.Msg { m.Since--; return m }, nil},
		{"busy", "opencode-not-idle", mirror.PasteRefusedOpenCodeBusyText, true, nil, func(t *testing.T, srv *opencodetest.Server, src *OpenCodeSource) {
			srv.SetStatus("ses_fixtureS", "busy")
			waitUntil(t, "busy", func() bool { s, _ := src.status("ses_fixtureS"); return s == mirror.StatusBusy })
		}},
		{"another session named", "opencode-moved", mirror.PasteRefusedOpenCodeMovedText, true,
			func(m mirror.Msg) mirror.Msg { m.AgentSession = "ses_fixtureOther"; return m }, nil},
		{"an unbound pane", "opencode-unbound", mirror.PasteRefusedOpenCodeUnboundText, true, nil, func(_ *testing.T, srv *opencodetest.Server, src *OpenCodeSource) {
			src.SetLaunches("", "")
			srv.PutSession("ses_fixtureTwin", "Bound session", "")
			src.sessionsChanged()
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, src := sendFixture(t)
			d, _ := runSendHost(t, src, true, c.send)
			p := ocPaste(1, "/review the branch", windowOf(t, d).StatusSince, "msg_fixtureone")
			if c.prep != nil {
				c.prep(t, srv, src)
			}
			if c.paste != nil {
				p = c.paste(p)
			}
			d.send(t, p)
			if m := pastedOf(t, d, 1); m.Refusal != c.refusal || m.Error != c.words {
				t.Fatalf("answered %+v; want %q saying %q", m, c.refusal, c.words)
			}
			if runs := srv.CommandRuns(); len(runs) != 0 || srv.PromptPosts() != 0 {
				t.Fatalf("ran %+v, %d prompts", runs, srv.PromptPosts())
			}
		})
	}
}

// TestAnUnansweredCommandIsUnconfirmedAndNeverRunAgain: 🔴 a command has no
// idempotency key. One opencode ran but did not answer in time, or that failed
// part way, is reported unconfirmed (never "not sent"), and the host posts it
// once.
func TestAnUnansweredCommandIsUnconfirmedAndNeverRunAgain(t *testing.T) {
	was := openCodeSendTimeout
	openCodeSendTimeout = 300 * time.Millisecond
	t.Cleanup(func() { openCodeSendTimeout = was })
	for _, c := range []struct {
		name string
		prep func(*opencodetest.Server)
		says string
	}{
		{"no answer", func(s *opencodetest.Server) { s.HangCommandAnswers(3 * time.Second) }, "Sent to opencode, but it did not confirm it: "},
		{"it failed part way", func(s *opencodetest.Server) { s.FailCommandRuns(true) },
			"Sent to opencode, but it did not confirm it: opencode answered HTTP 500: the fixture template failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, src := sendFixture(t)
			d, _ := runSendHost(t, src, true, true)
			c.prep(srv)
			d.send(t, ocPaste(1, "/review the branch", windowOf(t, d).StatusSince, "msg_fixtureone"))
			if m := pastedOf(t, d, 1); m.Refusal != "opencode-unconfirmed" || !strings.HasPrefix(m.Error, c.says) {
				t.Fatalf("answered %+v", m)
			}
			// Long enough for a retry on any backoff under the send's own bound.
			time.Sleep(2 * openCodeSendTimeout)
			if n := len(srv.CommandRuns()); n != 1 {
				t.Fatalf("the command ran %d times, want 1", n)
			}
		})
	}
}

// catalogOf asks d's host for window @7's catalog.
func catalogOf(t *testing.T, d *drivenMuster, id uint32) mirror.Msg {
	t.Helper()
	d.send(t, mirror.Msg{Type: mirror.TypeCatalog, ID: id, Session: "o", Window: "@7"})
	var out mirror.Msg
	waitUntil(t, "the catalog", func() bool {
		for _, m := range d.of(mirror.TypeCataloged) {
			if m.ID == id {
				out = m
				return true
			}
		}
		return false
	})
	return out
}

// TestAnOpenCodeWindowsCatalogIsOpenCodesOwn: the menu of an opencode window
// is what the opencode server lists for the session's directory, naming its
// runtime; a server that cannot answer is an error, never another list.
func TestAnOpenCodeWindowsCatalogIsOpenCodesOwn(t *testing.T) {
	srv, src := sendFixture(t)
	d, _ := runSendHost(t, src, true, true)
	m := catalogOf(t, d, 1)
	if m.Error != "" || m.Catalog == nil || m.Catalog.Runtime != "opencode" || len(m.Catalog.Commands) != 2 {
		t.Fatalf("answered %+v (%+v)", m, m.Catalog)
	}
	if got := m.Catalog.Commands[0]; got != (mirror.CatalogEntry{Name: "init", Description: "guided AGENTS.md setup", Source: "runtime", Kind: "command"}) {
		t.Fatalf("the first command: %+v", got)
	}
	if m.Catalog.Commands[1].Name != "review" {
		t.Fatalf("the second command: %+v", m.Catalog.Commands[1])
	}
	srv.FailCommands(true)
	if m := catalogOf(t, d, 2); m.Catalog != nil || !strings.HasPrefix(m.Error, "read opencode's commands: ") {
		t.Fatalf("with no list to read: %+v", m)
	}
	srv.FailCommands(false)
	srv.Rotate("rotated-fixture-password")
	if m := catalogOf(t, d, 3); m.Catalog != nil || m.Error == "" {
		t.Fatalf("with the token refused: %+v", m)
	}
}

// TestAHostListsCommandsExactlyWhereTheServerOffersThem: a runtime other than
// Claude Code (whose files CatalogScanner reads) lists its commands on the
// host exactly when the server's table gives its windows a host menu.
func TestAHostListsCommandsExactlyWhereTheServerOffersThem(t *testing.T) {
	for name, r := range hostRuntimesBySpec(t) {
		spec, _ := mirror.LookupRuntime(name)
		if _, ok := r.(commandLister); ok != (spec.HostMenu && spec.OnWire) {
			t.Errorf("%s: a host command list %v, the server's HostMenu %v", name, ok, spec.HostMenu)
		}
	}
}
