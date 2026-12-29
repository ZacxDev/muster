package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
)

// ONE TOOL SET FOR EVERY RUNTIME AT THE MIRROR DOOR (mirror_mcp.go).

// everyRuntimeTools and claudeCodeOnlyTools are every tool the mirror door can
// list, each considered for every runtime.
var everyRuntimeTools = []string{
	"attention_ask", "attention_wait", "attention_cancel", "attention_answer",
	"tasks_list", "task_get", "task_comment", "task_set_status", "task_attach", "track_task",
	"agents_list", "agent_destroy", "agent_report_done", "chief_ask", "chief_restart", "notify_owner",
	"connector_requests_list", "connector_request_decide",
	"dispatch_request", "dispatch_approve", "session_route", "session_route_answers",
	"fleet_view", "fleet_search", "fleet_focus_history", "officer_item_enqueue",
	"page_create", "page_update", "page_get", "page_list", "page_share_request", "page_capabilities_request", "page_data_put",
	"page_responses", "page_link_revoke", "page_asset_upload", "page_asset_delete",
	"plugin_drafts_list", "plugin_draft_decide", "plugin_draft_retry", "plugin_outbound_batch_get", "plugin_outbound_batch_decide",
	"plugin_requests_list", "plugin_request_decide", "plugin_messages_list", "plugin_message_route",
	"plugin_content_sets_get", "plugin_content_set_decide", "plugin_content_entry_veto", "plugin_content_set_suspend",
	"plugin_content_template_suspend",
}

var claudeCodeOnlyTools = []string{
	// Muster routes messages into Claude Code sessions only.
	"route_reply",
	// An officer's instance on a host is a Claude Code window muster started.
	"officer_ask_person", "officer_brief", "officer_claim", "officer_complete", "officer_contact_get", "officer_contact_note",
	"officer_contacts_list", "officer_content_due", "officer_engagement_by_post", "officer_heartbeat", "officer_items",
	"officer_page_publish", "officer_post_draft", "officer_post_metrics", "officer_post_readback", "officer_release",
	"officer_scoreboard", "officer_task_create", "officer_task_handoff",
	"connectors_list", "connector_request", "connector_status", "postgres_query", "internal_http_request",
}

// TestEveryMirrorToolIsConsideredForEveryRuntime: every tool the door can list
// is in exactly one of the two lists above, and the door offers it as they say.
// A new tool fails here until somebody decides which runtimes get it.
func TestEveryMirrorToolIsConsideredForEveryRuntime(t *testing.T) {
	var door []string
	for _, defs := range mirrorToolDefFuncs {
		for _, d := range defs() {
			door = append(door, d.Name)
		}
	}
	slices.Sort(door)
	want := slices.Sorted(slices.Values(append(slices.Clone(everyRuntimeTools), claudeCodeOnlyTools...)))
	if !slices.Equal(door, want) {
		for _, n := range door {
			if !slices.Contains(want, n) {
				t.Errorf("%s: decide whether opencode and Codex sessions get it, and add it to everyRuntimeTools or claudeCodeOnlyTools", n)
			}
		}
		t.Fatalf("the door's tools are\n%v\nconsidered\n%v", door, want)
	}
	for _, n := range door {
		if why := claudeCodeOnly(n); (why != "") != slices.Contains(claudeCodeOnlyTools, n) {
			t.Errorf("%s: the door's reason to keep it from other runtimes is %q", n, why)
		}
	}
}

const (
	cxHere  = "01900000-0000-7000-8000-00000000000a" // one window of ws
	cxTwice = "01900000-0000-7000-8000-00000000000b" // two windows of ws
	cxOther = "01900000-0000-7000-8000-00000000000c" // a window of another host of the owner's
	cxTheir = "01900000-0000-7000-8000-00000000000d" // a window of another owner's
	cxNone  = "01900000-0000-7000-8000-00000000000e" // no window's
)

func codexWindow(id, thread string) mirror.Window {
	return mirror.Window{Session: "cx", ID: id, Index: 1, Active: true, Runtime: "codex", AgentSession: thread, Activity: 1_700_000_000}
}

// perOwnerMirror is the fixture's hub with the member's own host, also named "ws",
// which user 1 never sees.
type perOwnerMirror struct {
	*fakeMirror
	member int64
}

func (m *perOwnerMirror) Hosts(ctx context.Context) []mirror.HostView {
	if p, _ := authz.From(ctx); p.UserID == m.member {
		return []mirror.HostView{{Host: "ws", Online: true, Windows: []mirror.Window{codexWindow("@20", cxTheir)}}}
	}
	return m.fakeMirror.Hosts(ctx)
}

type codexFixture struct{ *decideFixture }

func newCodexMirrorFixture(t *testing.T) *codexFixture {
	t.Helper()
	f := &codexFixture{newDecideFixture(t)}
	f.mirror.mu.Lock()
	f.mirror.windows = append(append(f.mirror.windows, codexWindow("@20", cxHere), codexWindow("@21", cxTwice), codexWindow("@22", cxTwice)), ocMirrorWindows()...)
	f.mirror.others[0].Windows = append(f.mirror.others[0].Windows, codexWindow("@20", cxOther))
	f.mirror.mu.Unlock()
	f.srv.ext.Mirror = &perOwnerMirror{fakeMirror: f.mirror, member: f.member}
	prev := mirrorBindWait
	mirrorBindWait = 100 * time.Millisecond
	t.Cleanup(func() { mirrorBindWait = prev })
	return f
}

// as calls name as hdr's caller: the tool's text and whether it is an error.
func (f *codexFixture) as(t *testing.T, hdr map[string]string, name string, args map[string]any) (string, bool) {
	t.Helper()
	code, r, body := f.mirrorRPC(t, hdr, mcpToolCall(name, args))
	if code != http.StatusOK || r == nil || r.Error != nil {
		t.Fatalf("%s: HTTP %d %s", name, code, body)
	}
	return toolText(t, r)
}

// asCodex is what muster-mirror forwards for a Codex caller.
func asCodex(token, thread string) map[string]string {
	h := map[string]string{"Authorization": "Bearer " + token, "X-Muster-Client": "codex"}
	if thread != "" {
		h["X-Muster-Agent-Session"] = "codex:" + thread
	}
	return h
}

// TestTheThreeRuntimesAreListedTheSameTools: what the door lists to a Claude Code
// session it lists to an opencode and a Codex one, whichever of the header and the
// key names the runtime. (At the base opencode got nine of them, and a Codex
// caller was read as Claude Code's.)
func TestTheThreeRuntimesAreListedTheSameTools(t *testing.T) {
	f := newCodexMirrorFixture(t)
	ws := f.ws
	want := f.toolList(t, mirrorAs(ws, focusSID))
	for _, n := range []string{"attention_answer", "agent_destroy", "plugin_draft_decide", "connector_request_decide", "chief_ask", "fleet_view"} {
		if !strings.Contains(" "+want+" ", " "+n+" ") {
			t.Fatalf("CONTROL: the Claude Code list has no %s: %s", n, want)
		}
	}
	for name, hdr := range map[string]map[string]string{
		"opencode's marker":     mirrorAsOpenCode(ws, ""),
		"opencode's key":        {"Authorization": "Bearer " + ws, "X-Muster-Agent-Session": "opencode:ses_launch"},
		"Codex's marker":        asCodex(ws, ""),
		"Codex's marker, cased": {"Authorization": "Bearer " + ws, "X-Muster-Client": " Codex "},
		"Codex's key":           {"Authorization": "Bearer " + ws, "X-Muster-Agent-Session": "codex:" + cxHere},
	} {
		if got := f.toolList(t, hdr); got != want {
			t.Errorf("%s: tools = %s\nwant %s", name, got, want)
		}
	}
	_, r, _ := f.mirrorRPC(t, asCodex(ws, ""), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if got, want := instructionsOf(t, r), "muster's tools for a mirrored Codex session. "+wantMirrorCodexAttention; got != want {
		t.Errorf("Codex's instructions:\n  %q\nwant\n  %q", got, want)
	}
	_, r, _ = f.mirrorRPC(t, mirrorAsOpenCode(ws, ""), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if got, want := instructionsOf(t, r), "muster's tools for a mirrored opencode session. "+wantMirrorOpenCodeAttention; got != want {
		t.Errorf("opencode's instructions:\n  %q\nwant\n  %q", got, want)
	}
	// Codex gives up on a call after a minute, so its sessions are told a wait
	// that ends before that.
	_, r, _ = f.mirrorRPC(t, asCodex(ws, ""), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if !strings.Contains(string(r.Result), "default 50, which ends before Codex's own limit") {
		t.Errorf("Codex's attention_wait does not say its wait: %s", r.Result)
	}
	_, r, _ = f.mirrorRPC(t, mirrorAs(ws, focusSID), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if !strings.Contains(string(r.Result), "default 240") || strings.Contains(string(r.Result), "default 50, which ends") {
		t.Error("Claude Code's attention_wait changed with it")
	}
}

// TestACodexCallIsBoundToItsOwnHostsOneWindow: a thread no window shows, one two
// windows show, one of the owner's other host, one of ANOTHER OWNER's host of the
// same name, a malformed one, none, and a Claude session beside or in place of it
// each get a plain refusal, and nothing is asked. The thread's own window is bound.
func TestACodexCallIsBoundToItsOwnHostsOneWindow(t *testing.T) {
	f := newCodexMirrorFixture(t)
	ws := f.ws
	beside := asCodex(ws, cxHere)
	beside[mirrorSessionHeader] = focusSID
	crossed := asCodex(ws, "")
	crossed["X-Muster-Agent-Session"] = "opencode:" + cxHere
	const none = "lists no one window running Codex session"
	ask := mcpToolCall("attention_ask", map[string]any{"question": "smuggled by Codex?"})
	for name, c := range map[string]struct {
		hdr map[string]string
		why string
	}{
		"a thread no window shows":          {asCodex(ws, cxNone), none},
		"two windows":                       {asCodex(ws, cxTwice), none},
		"another host's":                    {asCodex(ws, cxOther), none},
		"another owner naming this window":  {asCodex(f.members, cxHere), none},
		"this owner naming another's":       {asCodex(ws, cxTheir), none},
		"a malformed thread":                {asCodex(ws, "../x"), none},
		"no thread":                         {asCodex(ws, ""), "is bound by its Codex session"},
		"beside a Claude session":           {beside, "is bound by its Codex session"},
		"under opencode's key":              {crossed, "is bound by its Codex session"},
		"the key in the Claude header":      {mirrorAs(ws, "codex:"+cxHere), "is not a Claude session id"},
		"the bare thread as Claude session": {mirrorAs(ws, cxHere), "lists no window running Claude session"},
	} {
		_, r, body := f.mirrorRPC(t, c.hdr, ask)
		if r == nil {
			t.Errorf("%s: %s", name, body)
			continue
		}
		if text, isErr := toolText(t, r); !isErr || !strings.Contains(text, c.why) {
			t.Errorf("%s: %s; want %q", name, text, c.why)
		}
	}
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks WHERE question = 'smuggled by Codex?'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d smuggled asks (%v)", n, err)
	}
	for name, hdr := range map[string]map[string]string{"its own window": asCodex(ws, cxHere), "the other host's": asCodex(f.laptop, cxOther),
		"the other owner's": asCodex(f.members, cxTheir)} {
		if text, isErr := f.as(t, hdr, "attention_ask", map[string]any{"question": "mine"}); isErr || !strings.Contains(text, `"status":"pending"`) {
			t.Fatalf("CONTROL: %s: %s", name, text)
		}
	}
}

// TestACodexSessionsAskIsShownUnderItAndItsWaitGetsTheAnswer: the ask is filed
// under the session's key and shown under its window; the answer comes back
// through attention_wait, and is never typed into the session. Another session of
// the host cannot read it.
func TestACodexSessionsAskIsShownUnderItAndItsWaitGetsTheAnswer(t *testing.T) {
	f := newCodexMirrorFixture(t)
	ws := f.ws
	_, r, _ := f.mirrorRPC(t, asCodex(ws, cxHere), mcpToolCall("attention_ask", map[string]any{"question": "Ship the Codex door?", "options": []string{"yes", "no"}}))
	text, _ := toolText(t, r)
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.ID == 0 {
		t.Fatalf("ask: %s", text)
	}
	a, err := f.attn.Get(asUser(1), out.ID)
	if err != nil || a.Asker.MirrorHost != "ws" || a.Asker.MirrorSession != "codex:"+cxHere {
		t.Fatalf("%v %+v", err, a)
	}
	if ref, ok := claudeSessionWindow(f.mirror.Hosts(asUser(1)), "ws", a.Asker.MirrorSession); !ok || ref.Window != "@20" {
		t.Fatalf("the ask opens %+v, want its window @20", ref)
	}
	rd, hdr := form(url.Values{"option": {"yes"}})
	if w := f.call(t, http.MethodPost, "/asks/asks/"+strconv.FormatInt(out.ID, 10)+"/answer", rd, merge(f.operator(), hdr)); w.Code != http.StatusSeeOther {
		t.Fatalf("answer: %d", w.Code)
	}
	a, _ = f.attn.Get(asUser(1), out.ID)
	if n, ok := wakeForAnswer(a); ok {
		t.Fatalf("the answer would be typed into a Codex session, which muster does not send to: %+v", n)
	}
	wait := mcpToolCall("attention_wait", map[string]any{"id": out.ID, "wait_seconds": 5})
	_, r, _ = f.mirrorRPC(t, mirrorAs(ws, focusSID), wait)
	if text, isErr := toolText(t, r); !isErr || !strings.Contains(text, "no such ask") {
		t.Fatalf("another session read the ask: %s", text)
	}
	// Late, and again: the answer is there whenever the session comes back.
	for range 2 {
		_, r, _ = f.mirrorRPC(t, asCodex(ws, cxHere), wait)
		if text, _ := toolText(t, r); !strings.Contains(text, `"answer":"yes"`) {
			t.Fatalf("wait: %s", text)
		}
	}
}

// TestAWaitThatNamesNoTimeEndsBeforeCodexGivesUp: an unanswered attention_wait
// with no wait_seconds answers "pending" within Codex's own minute.
func TestAWaitThatNamesNoTimeEndsBeforeCodexGivesUp(t *testing.T) {
	codex, _ := mirror.LookupRuntime("codex")
	if codex.DefaultWait != 50*time.Second {
		t.Fatalf("a Codex session waits %s by default, want 50s: under its 60s limit on a call", codex.DefaultWait)
	}
	for _, n := range []string{"claude", "opencode"} {
		if rt, _ := mirror.LookupRuntime(n); rt.DefaultWait != 0 {
			t.Errorf("%s: %s", n, rt.DefaultWait)
		}
	}
}

// TestACodexSessionAnswersAsTheOperatorAndIsNamed: an operator's tool called by a
// Codex session does what it does for a Claude Code one, is recorded with the
// session that did it, and is told to the asker as a Codex session's. An ask of
// its own host is still refused.
func TestACodexSessionAnswersAsTheOperatorAndIsNamed(t *testing.T) {
	f := newCodexMirrorFixture(t)
	ask := f.askAs(t, attention.Asker{MirrorHost: "laptop", MirrorSession: laptopSID, Label: "lap:1 @ laptop"}, "Deploy the importer?")
	if text, isErr := f.as(t, asCodex(f.ws, cxHere), "attention_answer", map[string]any{"id": ask.ID, "answer": "tonight"}); isErr {
		t.Fatalf("answer: %s", text)
	}
	a := f.askStatus(t, ask.ID)
	if a.Answer != "tonight" || a.AnsweredVia.Host != "ws" || a.AnsweredVia.Session != "codex:"+cxHere {
		t.Fatalf("%+v", a)
	}
	if got, want := answeredViaLine(a.AnsweredVia), " — answered by the operator via MCP from ws/codex:"+cxHere+", their mirrored Codex session, not on the Attention view"; got != want {
		t.Errorf("the asker reads %q, want %q", got, want)
	}
	// The Claude Code session that asked is still told, by a line that says who
	// answered.
	n, ok := wakeForAnswer(a)
	if err := n.Valid(); !ok || err != nil || n.ViaSession != "codex:"+cxHere {
		t.Errorf("the asker's line: %+v, %v, %v", n, ok, err)
	}
	own := f.askAs(t, attention.Asker{MirrorHost: "ws", MirrorSession: "codex:" + cxHere, Label: "cx:1 @ ws"}, "Mine to answer?")
	if text, isErr := f.as(t, asCodex(f.ws, cxHere), "attention_answer", map[string]any{"id": own.ID, "answer": "yes"}); !isErr {
		t.Fatalf("a session answered an ask of its own host: %s", text)
	}
}

// TestEveryRuntimesOwnerDecisionStillNeedsTheOwnersTap: on a machine the step-up
// covers, a connector decision by an opencode or a Codex session decides nothing
// and files a card; the phone's confirm then runs it once, as that session.
func TestEveryRuntimesOwnerDecisionStillNeedsTheOwnersTap(t *testing.T) {
	for name, c := range map[string]struct{ client, key string }{
		"opencode": {"opencode", "opencode:ses_launch"}, "Codex": {"codex", "codex:" + cxHere},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodexMirrorFixture(t)
			declareHostOfficerOn(t, f.srv, 1, "ws")
			id := f.request(t, f.opTok, "svc", "to read the widget API")
			hdr := map[string]string{"Authorization": "Bearer " + f.ws, "X-Muster-Client": c.client, "X-Muster-Agent-Session": c.key}
			text, _ := f.as(t, hdr, "connector_request_decide", map[string]any{"id": id, "decision": "approve"})
			card := stepUpCardOf(t, text)
			if g := f.grantRow(t, id); g.status != "pending" {
				t.Fatalf("decided with no tap: %+v", g)
			}
			if _, err := f.srv.answerAskFrom(asUser(1), card, hostDecisionConfirm, attention.AnswerSource{}); !errors.Is(err, errHostDecisionNeedsPhone) {
				t.Fatalf("a browser's answer to the card: %v", err)
			}
			if _, err := f.srv.answerAskFrom(asDevice(1), card, hostDecisionConfirm, attention.AnswerSource{}); err != nil {
				t.Fatalf("the phone's confirm: %v", err)
			}
			if g := f.grantRow(t, id); g.status != "approved" || g.via != "mcp" || g.host != "ws" || g.session != c.key {
				t.Fatalf("after the confirm: %+v", g)
			}
		})
	}
}

// TestACodexSessionMusterStartedHasNoOwnersPowers: a thread muster's own record
// names as a session it started is refused every owner tool, as a Claude Code one
// is, though its window shows no dispatch.
func TestACodexSessionMusterStartedHasNoOwnersPowers(t *testing.T) {
	f := newCodexMirrorFixture(t)
	f.srv.ext.ChiefDispatch = f.plugins
	sys := authz.System(context.Background())
	t.Cleanup(func() { _, _ = f.pool.Exec(sys, `DELETE FROM host_dispatches WHERE owner_id = 1 AND host = 'ws'`) })
	list := func() (string, bool) { return f.as(t, asCodex(f.ws, cxHere), "agents_list", map[string]any{}) }
	if text, isErr := list(); isErr {
		t.Fatalf("CONTROL: the owner's own session: %s", text)
	}
	if _, err := f.pool.Exec(sys, `INSERT INTO host_dispatches (owner_id, host, runtime, repo, reservation_id, status, agent_session)
		VALUES (1, 'ws', 'codex', 'o/r', 990001, 'running', $1)`, cxHere); err != nil {
		t.Fatal(err)
	}
	if text, isErr := list(); !isErr || !strings.Contains(text, "a session muster started for the chief cannot use it") {
		t.Fatalf("a session muster started listed the owner's agents: %s", text)
	}
}

// TestARemoteCallOfAnyRuntimeIsNamedByItsSessionKey: a muster that does not mirror
// the caller's host takes a runtime's key as it takes a Claude session id.
func TestARemoteCallOfAnyRuntimeIsNamedByItsSessionKey(t *testing.T) {
	f := newCodexMirrorFixture(t)
	f.tokens[mirrorTok('d')] = mirror.Token{ID: 9, OwnerID: 1, Host: "elsewhere"}
	call := func(sid string) (string, bool) {
		return f.as(t, map[string]string{"Authorization": "Bearer " + mirrorTok('d'), "X-Muster-Client": "remote", "X-Muster-Remote-Session": sid},
			"agents_list", map[string]any{})
	}
	for _, sid := range []string{laptopSID, "opencode:ses_a", "codex:" + cxHere} {
		if text, isErr := call(sid); isErr {
			t.Errorf("%s: %s", sid, text)
		}
	}
	if text, isErr := call("gemini:abc"); !isErr || !strings.Contains(text, "is not a session id") {
		t.Errorf("a key no runtime has: %s", text)
	}
}
