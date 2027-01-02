package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// A CHIEF-CHAT LINE TYPED FROM ONE SESSION'S VIEW SPEAKS FOR THAT SESSION ONLY
// (chief_chat_quotes.go, nudgeChiefChat; docs/design/session-state.md,
// decision 10 as amended). A line the owner typed to the chief from a
// session's view carries that session's key (chat_messages.about, migration
// 0098, written by the view's door through runEnteredTurn). It is shown to,
// quoted for and counted as in view for THAT session's stall check only; a
// line typed in the Chief chat itself counts for every session.
//
// 🔴 Every tagged line here is typed through the view's real door (POST
// /mirror/view/chief), never inserted with a hand-written key, so the key the
// check compares against is the one production stores. The crowding case
// copies a door-written row's key, it does not invent one.
//
// These use only names that exist at the base, so each regression test is
// shown red there by running this file unchanged.

// scopeOtherSID is another Claude Code session of the owner's (invented): the
// session a tagged line is ABOUT when it must not count for the candidate.
const scopeOtherSID = "6c1f0e2a-3b4d-4e5f-8a9b-0c1d2e3f4a5b"

// scopeOtherWindow is scopeOtherSID's window (tmux "main", @7).
func scopeOtherWindow() mirror.Window {
	return mirror.Window{Session: "main", ID: "@7", Index: 7, Claude: true, ClaudeSession: scopeOtherSID,
		Status: mirror.StatusBusy, StatusSince: nudgeSince}
}

// scopeOpencodeWindow is an opencode pane (tmux "oc", @2) whose key is
// "opencode:"+ocSID.
func scopeOpencodeWindow() mirror.Window {
	return mirror.Window{Session: "oc", ID: "@2", Index: 2, Active: true, Runtime: mirror.RuntimeOpenCode,
		AgentSession: ocSID, Status: mirror.StatusIdle, StatusSince: nudgeSince}
}

// typeFromView is the owner TYPING text to the chief from the view of window w
// (the view's door, POST /mirror/view/chief, as the signed-in owner's browser
// script), the turn waited for: the row it stores carries w's session key. w is
// listed for the send only when it is not already one of the fixture's
// windows, and the fixture's windows are restored after, so a session the line
// is about is never itself a stall candidate.
func (f *nudgeFixture) typeFromView(t *testing.T, w mirror.Window, text string) int64 {
	t.Helper()
	f.mirror.mu.Lock()
	before := append([]mirror.Window(nil), f.mirror.windows...)
	listed := false
	for _, x := range before {
		listed = listed || (x.Session == w.Session && x.ID == w.ID)
	}
	if !listed {
		f.mirror.windows = append(f.mirror.windows, w)
	}
	f.mirror.mu.Unlock()
	defer func() {
		f.mirror.mu.Lock()
		f.mirror.windows = before
		f.mirror.mu.Unlock()
	}()
	rd, hdr := form(url.Values{"host": {"ws"}, "session": {w.Session}, "window": {w.ID}, "text": {text},
		"nonce": {"chief-chat-view-" + strconv.FormatInt(time.Now().UnixNano(), 36)}})
	if rec := f.call(t, http.MethodPost, ui.MirrorChiefPath, rd, merge(f.operator(), hdr)); rec.Code != http.StatusNoContent {
		t.Fatalf("the owner's send from the view of %s: %d %s", w.ID, rec.Code, rec.Body)
	}
	f.chiefIdle(t)
	return f.chiefChatRow(t, text)
}

// aboutOf is row id's stored chat_messages.about ("" for NULL).
func (f *nudgeFixture) aboutOf(t *testing.T, id int64) string {
	t.Helper()
	var about string
	if err := f.pool.QueryRow(authz.System(context.Background()),
		`SELECT coalesce(about, '') FROM chat_messages WHERE id = $1`, id).Scan(&about); err != nil {
		t.Fatal(err)
	}
	return about
}

// mustBeAbout is the instrument check: the door stored key on row id, so the
// case really is a tagged line (a door that stored nothing would make every
// "not shown" below pass for the wrong reason).
func (f *nudgeFixture) mustBeAbout(t *testing.T, id int64, key string) {
	t.Helper()
	if got := f.aboutOf(t, id); got != key {
		t.Fatalf("instrument: row %d is about %q, want %q (the view's door did not tag it)", id, got, key)
	}
}

// TestAChiefChatLineAboutAnotherSessionNeverCountsForThisOne (regression): the
// owner types a line to the chief from ANOTHER session's view, and the
// candidate session stalls.
//
//   - Its quote: the chief quotes that line for the candidate, naming the Chief
//     chat. The line is not in the candidate's prompt, and the quote meets the
//     quote guard (suppressed:quote_unverified, source chief_chat), with the
//     owner on every list, so a line that wrongly counted would be queued.
//   - The decision's mode: the chief quotes the candidate's OWN session
//     message. The other session's line was not in view, so the decision is
//     not shadowed by the Chief-chat gate: live and queued for an owner on the
//     old list only, chief_chat_in_view false.
//
// RED at the base: the line was shown for every session of the owner's, so the
// quote passed (queued) and the session-quote decision was shadow, with the
// chat recorded in view.
func TestAChiefChatLineAboutAnotherSessionNeverCountsForThisOne(t *testing.T) {
	t.Run("its quote is refused", func(t *testing.T) {
		f := chiefChatFixture(t, true)
		needsYouLive(f.nudgeFixture, authz.OperatorUserID)
		chiefChatQuotesLive(f.nudgeFixture, authz.OperatorUserID)
		id := f.typeFromView(t, scopeOtherWindow(), chiefChatTyped)
		f.mustBeAbout(t, id, scopeOtherSID)
		f.gw.set(chiefChatReply(id, "chief_chat", chiefChatQuote))
		queued0 := f.queuedRows(t)
		f.judge(t)
		d := f.one(t)
		if p := f.lastPrompt(t); strings.Contains(p, chiefChatTyped) || strings.Contains(p, "chief:"+strconv.FormatInt(id, 10)) {
			t.Errorf("SCOPE/PROMPT: the candidate's prompt shows a line typed about another session:\n%s", p)
		}
		if d.Decision != chiefnudge.DecisionNudge || d.Outcome != chiefnudge.Suppressed(chiefnudge.GuardQuote) ||
			quoteSourceOf(d) != "chief_chat" {
			t.Errorf("SCOPE/QUOTE: decision %+v\nwant suppressed:quote_unverified from chief_chat (the line is another session's)", d)
		}
		if chiefChatInViewOf(d) {
			t.Errorf("SCOPE/IN-VIEW: the decision records the Chief chat in view; its only line is another session's")
		}
		if q := f.queuedRows(t) - queued0; q != 0 {
			t.Errorf("SCOPE/QUEUE: send_queue rows written: %d", q)
		}
	})
	t.Run("it does not shadow a session quote", func(t *testing.T) {
		f := chiefChatFixture(t, true) // the old list only
		id := f.typeFromView(t, scopeOtherWindow(), chiefChatTyped)
		f.mustBeAbout(t, id, scopeOtherSID)
		f.judge(t) // the fixture's reply quotes the SESSION's own message
		d := f.one(t)
		if chiefChatInViewOf(d) {
			t.Errorf("SCOPE/IN-VIEW: decision %+v records the Chief chat in view; its only line is another session's", d)
		}
		if d.Decision != chiefnudge.DecisionNudge || d.QuoteID != nudgeOwnerID || quoteSourceOf(d) != "session" ||
			d.Mode != chiefnudge.ModeLive || d.Outcome != chiefnudge.OutcomeQueued {
			t.Errorf("SCOPE/MODE: decision %+v\nwant a live, queued session quote (nothing of this session's was in view)", d)
		}
	})
}

// TestAChiefChatLineAboutThisSessionCounts — an INVARIANT GUARD for the fix's
// other half (green at the base too, which counted every line): a line typed
// from the candidate's OWN view is shown in its prompt, recorded in view, and
// its quote passes (would_send: shadow, the owner on the old list only).
func TestAChiefChatLineAboutThisSessionCounts(t *testing.T) {
	f := chiefChatFixture(t, true)
	f.mirror.mu.Lock()
	own := f.mirror.windows[0]
	f.mirror.mu.Unlock()
	id := f.typeFromView(t, own, chiefChatTyped)
	f.mustBeAbout(t, id, nudgeSID)
	f.gw.set(chiefChatReply(id, "chief_chat", chiefChatQuote))
	f.judge(t)
	d := f.one(t)
	if p := f.lastPrompt(t); !strings.Contains(p, "[id chief:"+strconv.FormatInt(id, 10)) || !strings.Contains(p, chiefChatTyped) {
		t.Errorf("OWN/PROMPT: the prompt does not show the line typed about this session:\n%s", p)
	}
	if d.Decision != chiefnudge.DecisionNudge || d.Outcome != chiefnudge.OutcomeWouldSend || quoteSourceOf(d) != "chief_chat" ||
		d.QuoteID != "chief:"+strconv.FormatInt(id, 10) || !chiefChatInViewOf(d) {
		t.Errorf("OWN/QUOTE: decision %+v\nwant a shadow would_send quoting chief:%d from chief_chat, in view", d, id)
	}
}

// TestChiefChatLinesAreScopedForEachRuntimesKey (regression for the "other"
// line; the plain and own lines are invariant): for a Claude Code candidate
// (key: its session id) and an opencode candidate (key: "opencode:<ses_…>"),
// the owner types three lines — one in the Chief chat itself, one from the
// candidate's own view, one from another session's view. The candidate's
// prompt shows the plain line and its own line and NOT the other session's,
// and the decision records the chat in view. RED at the base: the other
// session's line was shown to both.
func TestChiefChatLinesAreScopedForEachRuntimesKey(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *stateFixture) mirror.Window // the candidate's window
		key   string
		other mirror.Window
		about string
	}{
		{"a Claude Code session", func(f *stateFixture) mirror.Window {
			f.mirror.mu.Lock()
			defer f.mirror.mu.Unlock()
			return f.mirror.windows[0]
		}, nudgeSID, scopeOtherWindow(), scopeOtherSID},
		{"an opencode session", func(f *stateFixture) mirror.Window {
			w := scopeOpencodeWindow()
			f.mirror.mu.Lock()
			defer f.mirror.mu.Unlock()
			f.mirror.windows = []mirror.Window{w}
			f.mirror.agentState = &mirror.AgentState{Runtime: mirror.RuntimeOpenCode, Status: mirror.StatusIdle, Since: nudgeSince,
				Observed: f.srv.now().Add(-20 * time.Minute)}
			return w
		}, "opencode:" + ocSID, mirror.Window{Session: "main", ID: "@1", Index: 1, Claude: true, ClaudeSession: nudgeSID,
			Status: mirror.StatusBusy, StatusSince: nudgeSince}, nudgeSID},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := chiefChatFixture(t, true)
			own := c.setup(f)
			const plain, mine, theirs = "plain chief chat: keep the changelog short",
				"about this session: rebase it onto main first", "about another session: drop the feature flag"
			plainID := f.typeToChief(t, plain)
			mineID := f.typeFromView(t, own, mine)
			theirsID := f.typeFromView(t, c.other, theirs)
			f.mustBeAbout(t, plainID, "")
			f.mustBeAbout(t, mineID, c.key)
			f.mustBeAbout(t, theirsID, c.about)
			f.judge(t)
			d := f.one(t)
			if d.Key != c.key {
				t.Fatalf("instrument: the decision is about %q, want the candidate %q", d.Key, c.key)
			}
			p := f.lastPrompt(t)
			if !strings.Contains(p, plain) {
				t.Errorf("PLAIN: the prompt for %s does not show the line typed in the Chief chat itself:\n%s", c.key, p)
			}
			if !strings.Contains(p, mine) {
				t.Errorf("OWN: the prompt for %s does not show the line typed about it:\n%s", c.key, p)
			}
			if strings.Contains(p, theirs) {
				t.Errorf("SCOPE/PROMPT: the prompt for %s shows a line typed about %s:\n%s", c.key, c.about, p)
			}
			if !chiefChatInViewOf(d) {
				t.Errorf("IN-VIEW: decision %+v does not record the Chief chat in view", d)
			}
		})
	}
}

// TestLinesAboutOtherSessionsCannotCrowdOutThePlainChiefChat (regression): the
// owner types one plain line in the Chief chat, then MORE than
// MaxOwnerMessages (20) lines from another session's view. The chief quotes
// the plain line for the candidate: it is shown, and the quote passes
// (would_send). RED at the base: the newest 20 rows were all the other
// session's (shown for every session), so the plain line was never read and
// its quote was suppressed. The other session's rows copy the key the door
// wrote on the first of them.
func TestLinesAboutOtherSessionsCannotCrowdOutThePlainChiefChat(t *testing.T) {
	f := chiefChatFixture(t, true)
	plainID := f.typeToChief(t, chiefChatTyped)
	first := f.typeFromView(t, scopeOtherWindow(), "about another session: line 0")
	f.mustBeAbout(t, first, scopeOtherSID)
	more := chiefnudge.MaxOwnerMessages // with first, MaxOwnerMessages+1 newer than the plain line
	if _, err := f.pool.Exec(authz.System(context.Background()), `INSERT INTO chat_messages (agent_id, owner_id, session_id, role, content, typed_by, about)
		SELECT agent_id, owner_id, session_id, 'user', 'about another session: line ' || g, typed_by, about
		FROM chat_messages, generate_series(1, $2) g WHERE id = $1`, first, more); err != nil {
		t.Fatal(err)
	}
	var tagged int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM chat_messages
		WHERE agent_id = $1 AND typed_by IS NOT NULL AND about = $2 AND id > $3`, f.boss.ID, scopeOtherSID, plainID).Scan(&tagged); err != nil {
		t.Fatal(err)
	}
	if tagged <= chiefnudge.MaxOwnerMessages {
		t.Fatalf("instrument: %d typed lines about another session after the plain one, want more than %d", tagged, chiefnudge.MaxOwnerMessages)
	}
	f.gw.set(chiefChatReply(plainID, "chief_chat", chiefChatQuote))
	f.judge(t)
	d := f.one(t)
	if !strings.Contains(f.lastPrompt(t), chiefChatTyped) {
		t.Errorf("CROWD/PROMPT: the plain Chief-chat line was pushed out of the prompt by %d lines about another session", tagged)
	}
	if d.Outcome != chiefnudge.OutcomeWouldSend || quoteSourceOf(d) != "chief_chat" {
		t.Errorf("CROWD/QUOTE: decision %+v\nwant would_send from chief_chat (the plain line counts for every session)", d)
	}
}
