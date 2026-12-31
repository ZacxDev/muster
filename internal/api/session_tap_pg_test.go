package api

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
)

// A SESSION THAT ASKS BEFORE IT ACTS (session_tap.go), at the mirror door over a real
// Postgres: opencode and Codex on every machine, and any caller that is not the
// Claude Code session it names.

// What each mirror door tool needs of an opencode or Codex session, literally. A tool
// is in exactly one list.
var (
	tapNever = []string{
		"attention_ask", "attention_wait", "attention_cancel", "chief_ask", "notify_owner", "track_task", "agent_report_done",
		"task_attach", "tasks_list", "task_get",
		"page_create", "page_update", "page_get", "page_list", "page_data_put", "page_responses", "page_share_request",
		"page_capabilities_request", "page_link_revoke", "page_asset_upload", "page_asset_delete",
		"agents_list", "connector_requests_list", "plugin_drafts_list", "plugin_outbound_batch_get", "plugin_requests_list",
		"plugin_messages_list", "plugin_content_sets_get", "session_route_answers", "fleet_view", "fleet_search", "fleet_focus_history",
		"dispatch_request",
		// Asking lands nothing: the tests and two reviewers decide.
		"land_request", "land_status",
	}
	// Claude Code sessions ask for these too, on a machine the step-up gate covers.
	tapAlways = []string{
		"attention_answer", "agent_destroy", "connector_request_decide", "dispatch_approve", "officer_item_enqueue",
		"plugin_draft_decide", "plugin_message_route", "plugin_request_decide", "plugin_outbound_batch_decide", "plugin_content_set_decide",
		// But for an answer that stays with the owner's own sessions, and the owner's
		// switch for one that stays in muster (routeReplySpared).
		"route_reply",
	}
	// Claude Code sessions never ask for these.
	tapOthersOnly = []string{
		"session_route", "chief_restart", "plugin_draft_retry", "plugin_content_entry_veto", "plugin_content_set_suspend", "plugin_content_template_suspend",
	}
	tapOnOutsideTask = []string{"task_comment", "task_set_status"}
)

// TestEveryMirrorToolsTapIsDecided: every tool the door can list is in exactly one of
// the lists above, and the rule says what they say. A new tool fails here until
// somebody decides; until then it asks.
func TestEveryMirrorToolsTapIsDecided(t *testing.T) {
	want := slices.Concat(tapNever, tapAlways, tapOthersOnly, tapOnOutsideTask, officerInstanceTools)
	slices.Sort(want)
	var door []string
	for _, defs := range mirrorToolDefFuncs {
		for _, d := range defs() {
			door = append(door, d.Name)
			if !slices.Contains(want, d.Name) {
				t.Errorf("%s: decide whether an opencode or Codex session needs its owner's tap for it, and list it here", d.Name)
			}
		}
	}
	slices.Sort(door)
	if !slices.Equal(door, want) {
		t.Fatalf("the door's tools are\n%v\ndecided\n%v", door, want)
	}
	for _, n := range door {
		if slices.Contains(officerInstanceTools, n) {
			continue
		}
		what, asks := stepUpAsks(n, true)
		if asks == slices.Contains(tapNever, n) || (asks && what == "") {
			t.Errorf("%s: asks %v (%q)", n, asks, what)
		}
		if _, claude := stepUpAsks(n, false); claude != slices.Contains(tapAlways, n) {
			t.Errorf("%s: a Claude Code session on a covered machine asks: %v", n, claude)
		}
	}
	if what, asks := stepUpAsks("a_tool_nobody_listed", true); !asks || what != "run a_tool_nobody_listed as you" {
		t.Errorf("a tool nobody decided about runs without a tap (%q, %v)", what, asks)
	}
	if got := slices.Sorted(maps.Keys(tapTools)); !slices.Equal(got, slices.Sorted(slices.Values(slices.Concat(tapOthersOnly, tapOnOutsideTask)))) {
		t.Errorf("tapTools = %v", got)
	}
}

// TestOnlyClaudeCodeActsUnasked: a runtime added to the table asks unless it says
// otherwise, and only Claude Code does.
func TestOnlyClaudeCodeActsUnasked(t *testing.T) {
	for _, r := range mirror.Runtimes() {
		if r.ActsUnasked != (r.Name == "claude") {
			t.Errorf("%s: ActsUnasked %v", r.Name, r.ActsUnasked)
		}
	}
	if (mirror.RuntimeSpec{}).ActsUnasked {
		t.Error("the zero value is the looser rule")
	}
	for name, c := range map[string]struct {
		c    toolCaller
		want bool
	}{
		"Claude Code":                         {toolCaller{asker: attention.Asker{MirrorSession: focusSID}}, false},
		"opencode":                            {toolCaller{asker: attention.Asker{MirrorSession: "opencode:ses_a"}}, true},
		"Codex":                               {toolCaller{asker: attention.Asker{MirrorSession: "codex:" + cxHere}}, true},
		"somebody naming Claude Code's":       {toolCaller{asker: attention.Asker{MirrorSession: focusSID}, unproven: true}, true},
		"Codex, mirrored to another instance": {toolCaller{asker: attention.Asker{MirrorSession: "codex:" + cxHere}, remote: true}, true},
	} {
		if got := c.c.asksBeforeActing(); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// phoneStore is an owner's devices: one phone that can confirm a card, or none.
type phoneStore struct {
	devices.Store
	phones int
	err    error
}

func (s phoneStore) List(context.Context) ([]devices.Device, error) {
	if s.phones == 0 {
		return []devices.Device{{ID: 1}}, s.err // paired, and with no confirmation key
	}
	return []devices.Device{{ID: 1, HasStepUpKey: true}}, s.err
}

func newTapFixture(t *testing.T) *codexFixture {
	t.Helper()
	f := newCodexMirrorFixture(t)
	f.srv.ext.Devices = phoneStore{phones: 1}
	f.clearCards(t)
	t.Cleanup(func() { f.clearCards(t) })
	return f
}

// tapCallers is each caller of ws the strict rule is for, and what its header set is.
func (f *codexFixture) tapCallers() map[string]map[string]string {
	unproven := mirrorAs(f.ws, focusSID)
	unproven["X-Muster-Caller-Unproven"] = "1"
	return map[string]map[string]string{
		"opencode":                               mirrorAsOpenCode(f.ws, "opencode:ses_launch"),
		"Codex":                                  asCodex(f.ws, cxHere),
		"a program naming a Claude Code session": unproven,
	}
}

// clearCards takes the owner's open cards away (they hold at most 50 open asks), and
// newTapFixture leaves none for the next test.
func (f *codexFixture) clearCards(t *testing.T) {
	t.Helper()
	if _, err := f.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE owner_id = 1 AND asker_label = 'step-up'`); err != nil {
		t.Fatal(err)
	}
}

func (f *codexFixture) cards(t *testing.T) (n int) {
	t.Helper()
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks WHERE status = 'open' AND asker_label = 'step-up'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAnotherRuntimesOwnerDecisionNeedsATapOnEveryMachine: a connector decision, on a
// machine the step-up gate covers and on one it does not, files a card and decides
// nothing; a browser cannot confirm it, the phone can, and then it runs once as that
// session. A Claude Code session on the uncovered machine decides at once, as before.
func TestAnotherRuntimesOwnerDecisionNeedsATapOnEveryMachine(t *testing.T) {
	for _, covered := range []bool{false, true} {
		for _, name := range []string{"opencode", "Codex", "a program naming a Claude Code session"} {
			t.Run(name+", covered "+strconv.FormatBool(covered), func(t *testing.T) {
				f := newTapFixture(t)
				if covered {
					declareHostOfficerOn(t, f.srv, 1, "ws")
				}
				id := f.request(t, f.opTok, "svc", "to read the widget API")
				hdr := f.tapCallers()[name]
				text, _ := f.as(t, hdr, "connector_request_decide", map[string]any{"id": id, "decision": "approve"})
				card := stepUpCardOf(t, text)
				if g := f.grantRow(t, id); g.status != "pending" {
					t.Fatalf("decided with no tap: %+v", g)
				}
				if _, err := f.srv.answerAskFrom(asUser(1), card, hostDecisionConfirm, attention.AnswerSource{}); !errors.Is(err, errHostDecisionNeedsPhone) {
					t.Fatalf("a browser's answer: %v", err)
				}
				if text, isErr := f.as(t, mirrorAs(f.laptop, laptopSID), "attention_answer", map[string]any{"id": card, "answer": "Confirm"}); !isErr {
					t.Fatalf("a session confirmed the card: %s", text)
				}
				if _, err := f.srv.answerAskFrom(asDevice(1), card, hostDecisionConfirm, attention.AnswerSource{}); err != nil {
					t.Fatal(err)
				}
				want := strings.TrimSpace(hdr[mirrorAgentSessionHeader] + hdr[mirrorSessionHeader])
				if g := f.grantRow(t, id); g.status != "approved" || g.session != want {
					t.Fatalf("after the confirm: %+v, want %s's", g, want)
				}
			})
		}
	}
	f := newTapFixture(t)
	id := f.request(t, f.opTok, "svc", "control")
	if text, isErr := f.as(t, mirrorAs(f.ws, focusSID), "connector_request_decide", map[string]any{"id": id, "decision": "approve"}); isErr || f.grantRow(t, id).status != "approved" {
		t.Fatalf("Claude Code on an uncovered machine no longer decides at once: %s", text)
	}
}

// TestEveryToolThatActsForTheOwnerFilesACard: each tool of the two lists, by each
// strict caller, on both kinds of machine, answers with a card (or its own check of
// the call) and has done nothing. A Claude Code session is not asked for the ones only
// others are. The gate is called as the door calls it: a tool whose feature this
// server lacks is listed nowhere, but its rule must hold the day it is.
func TestEveryToolThatActsForTheOwnerFilesACard(t *testing.T) {
	args := map[string]string{
		"session_route": `{"subjects":["mirror:` + laptopSID + `"],"text":"stop work"}`,
		"chief_restart": `{"force":true}`,
	}
	for _, covered := range []bool{false, true} {
		f := newTapFixture(t)
		if covered {
			declareHostOfficerOn(t, f.srv, 1, "ws")
		}
		ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
		gate := func(session string, unproven bool, tool string) (string, bool) {
			a, ok := args[tool]
			if !ok {
				a = `{"id":7,"set_id":7,"decision":"approve"}`
			}
			window := map[string]string{focusSID: "@1", "opencode:ses_launch": "@5", "codex:" + cxHere: "@20"}[session]
			c := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: session, Label: "x"}, mirrorWindow: window, unproven: unproven}
			return f.srv.hostStepUpGate(ctx, "ws", c, tool, a)
		}
		for _, tool := range slices.Concat(tapAlways, tapOthersOnly) {
			if tool == "dispatch_approve" || tool == "attention_answer" || tool == "plugin_draft_retry" {
				continue // each reads what it names first: their own tests, below and above
			}
			for name, c := range map[string]struct {
				session  string
				unproven bool
			}{"opencode": {"opencode:ses_launch", false}, "Codex": {"codex:" + cxHere, false}, "a program naming a Claude Code session": {focusSID, true}} {
				text, held := gate(c.session, c.unproven, tool)
				f.clearCards(t)
				if !held || !strings.Contains(text, `"status":"awaiting_owner_confirmation"`) {
					t.Errorf("covered %v, %s by %s: held %v, %s", covered, tool, name, held, text)
				}
			}
			text, held := gate(focusSID, false, tool)
			f.clearCards(t)
			if want := covered && slices.Contains(tapAlways, tool); held != want {
				t.Errorf("covered %v, %s by Claude Code: held %v, want %v (%s)", covered, tool, held, want, text)
			}
		}
		for _, tool := range tapNever {
			for _, session := range []string{"opencode:ses_launch", "codex:" + cxHere} {
				if text, held := gate(session, false, tool); held {
					t.Errorf("covered %v: %s by %s is held: %s", covered, tool, session, text)
				}
			}
		}
	}
}

// TestAnsweringAnAskNeedsATapToo: attention_answer by a strict caller leaves the ask
// open behind a card.
func TestAnsweringAnAskNeedsATapToo(t *testing.T) {
	f := newTapFixture(t)
	ask := f.askAs(t, attention.Asker{MirrorHost: "laptop", MirrorSession: laptopSID}, "Deploy?")
	for name, hdr := range f.tapCallers() {
		text, _ := f.as(t, hdr, "attention_answer", map[string]any{"id": ask.ID, "answer": "tonight"})
		stepUpCardOf(t, text)
		if got := f.askStatus(t, ask.ID); got.Status != attention.Open {
			t.Fatalf("%s answered it: %+v", name, got)
		}
	}
}

// TestWithNobodyToConfirmTheCallIsRefused: no phone that can confirm and no passkeys,
// or phones that cannot be read: a plain refusal, no card, nothing done. Ordinary work
// goes on, and Claude Code is not asked.
func TestWithNobodyToConfirmTheCallIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		store devices.Store
		want  string
	}{
		"a phone with no confirmation key": {phoneStore{}, "they have no way to give it yet: no paired phone, and no passkeys on this server"},
		"no phones at all":                 {nil, "they have no way to give it yet"},
		"phones that cannot be read":       {phoneStore{phones: 1, err: errors.New("db down")}, "muster could not check how they would give it"},
	} {
		f := newTapFixture(t)
		f.srv.ext.Devices = c.store
		id := f.request(t, f.opTok, "svc", "to read the widget API")
		for who, hdr := range f.tapCallers() {
			text, isErr := f.as(t, hdr, "connector_request_decide", map[string]any{"id": id, "decision": "approve"})
			if !isErr || !strings.Contains(text, c.want) {
				t.Errorf("%s, %s: %s", name, who, text)
			}
			if text, isErr := f.as(t, hdr, "attention_ask", map[string]any{"question": "May I?"}); isErr {
				t.Errorf("%s, %s cannot ask: %s", name, who, text)
			}
		}
		if g := f.grantRow(t, id); g.status != "pending" || f.cards(t) != 0 {
			t.Errorf("%s: %+v, %d card(s)", name, g, f.cards(t))
		}
		if text, isErr := f.as(t, mirrorAs(f.ws, focusSID), "connector_request_decide", map[string]any{"id": id, "decision": "approve"}); isErr {
			t.Errorf("%s: Claude Code: %s", name, text)
		}
	}
}

// refTask makes task id an outside tracker's.
func (f *codexFixture) refTask(t *testing.T, title string) int64 {
	t.Helper()
	sys := authz.System(context.Background())
	var plugin int64
	if err := f.pool.QueryRow(sys, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities)
		VALUES (1, 'tracker-' || substr(md5(random()::text), 1, 8), 'Example tracker', md5(random()::text), 'example', '{tasks}') RETURNING id`).Scan(&plugin); err != nil {
		t.Fatal(err)
	}
	n, err := f.srv.ext.Notes.UpsertReference(asUser(1), notes.RefUpsertIn{Key: "example:" + strconv.FormatInt(plugin, 10), PluginID: plugin, Create: true,
		Snapshot: notes.RefSnapshot{Title: title, Status: notes.StatusOpen, Rev: "1", UpdatedAt: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(sys, `DELETE FROM notes WHERE id = $1`, n.Note.ID)
	})
	return n.Note.ID
}

// TestAWriteToAnOutsideTrackersTaskNeedsATapAndALocalOneDoesNot: a comment and a
// status change on a task an outside tracker owns wait for the owner; on muster's own
// they run at once. A Claude Code session writes to both at once.
func TestAWriteToAnOutsideTrackersTaskNeedsATapAndALocalOneDoesNot(t *testing.T) {
	f := newTapFixture(t)
	outside := f.refTask(t, "Upstream bug")
	if n, err := f.srv.ext.Notes.Get(asUser(1), outside); err != nil || !n.IsReference() {
		t.Fatalf("CONTROL: the fixture's task is no reference: %+v (%v)", n.Ref, err)
	}
	local, err := f.srv.ext.Notes.Create(asUser(1), notes.Note{Title: "Local", Body: "Local"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM notes WHERE id = $1`, local.ID)
	})
	calls := map[string]func(id int64) map[string]any{
		"task_comment":    func(id int64) map[string]any { return map[string]any{"id": id, "body": "looked at it"} },
		"task_set_status": func(id int64) map[string]any { return map[string]any{"id": id, "status": "in_progress"} },
	}
	writes := func() (n int) {
		if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM task_ref_writes WHERE note_id = $1`, outside).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for name, hdr := range f.tapCallers() {
		for tool, args := range calls {
			if text, isErr := f.as(t, hdr, tool, args(local.ID)); isErr || strings.Contains(text, "awaiting_owner") {
				t.Errorf("%s, %s on a local task: %s", name, tool, text)
			}
			text, _ := f.as(t, hdr, tool, args(outside))
			card := stepUpCardOf(t, text)
			// The task by its title and tracker, from muster's own record.
			about := "Task #" + strconv.FormatInt(outside, 10) + " in Example tracker. Its title, from muster's record: “Upstream bug”"
			if a, err := f.attn.Get(asUser(1), card); err != nil || a.StepUp.About != about || !strings.Contains(a.Question, about) {
				t.Errorf("%s, %s: the card says %+v (%v), want %q", name, tool, a.StepUp, err, about)
			}
			if writes() != 0 {
				t.Fatalf("%s, %s reached the outside tracker with no tap", name, tool)
			}
			if _, err := f.srv.answerAskFrom(asDevice(1), card, hostDecisionRefuse, attention.AnswerSource{}); err != nil {
				t.Fatal(err)
			}
			if text, isErr := f.as(t, hdr, tool, args(999999)); !isErr || !strings.Contains(text, "no such task") {
				t.Errorf("%s, %s on no task: %s", name, tool, text)
			}
		}
	}
	text, _ := f.as(t, asCodex(f.ws, cxHere), "task_comment", calls["task_comment"](outside))
	if _, err := f.srv.answerAskFrom(asDevice(1), stepUpCardOf(t, text), hostDecisionConfirm, attention.AnswerSource{}); err != nil || writes() != 1 {
		t.Fatalf("a confirmed comment: %d writes (%v)", writes(), err)
	}
	if text, isErr := f.as(t, mirrorAs(f.ws, focusSID), "task_comment", calls["task_comment"](outside)); isErr || writes() != 2 {
		t.Fatalf("Claude Code's comment no longer goes at once: %s", text)
	}
	// A task an outside tracker took over after the check is not written to.
	ctx := context.WithValue(asUser(1), localTaskOnlyKey{}, true)
	if _, _, err := f.srv.addTaskComment(ctx, commentByActor, notes.Comment{NoteID: outside, Author: "x", Body: "late"}); !errors.Is(err, errTaskWentUpstream) || writes() != 2 {
		t.Fatalf("a local-only write to it: %v, %d writes", err, writes())
	}
}

// TestAConfirmedRestartOrRouteRuns: the two tools the card's runner did not know are
// run by it, not answered "unknown tool".
func TestAConfirmedRestartOrRouteRuns(t *testing.T) {
	f := newTapFixture(t)
	c := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: "codex:" + cxHere}, mirrorWindow: "@20"}
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	for _, tool := range slices.Concat(tapAlways, tapOthersOnly, tapOnOutsideTask) {
		if tool == "dispatch_approve" {
			continue // needs the chief's dispatch store; the runner's before this
		}
		if out := f.srv.runStepUpTool(ctx, "ws", c, tool, `{}`); strings.Contains(out, "unknown tool") {
			t.Errorf("%s, confirmed: %s", tool, out)
		}
	}
}

// TestACardSaysWhoAsksAndWhat: the owner reads the text that will be sent, and why
// they are asked, in plain words.
func TestACardSaysWhoAsksAndWhat(t *testing.T) {
	f := newTapFixture(t)
	c := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: "codex:" + cxHere, Label: "cx:1 @ ws"}, mirrorWindow: "@20"}
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	args, _ := json.Marshal(map[string]any{"subjects": []string{"mirror:" + laptopSID}, "text": "delete the old branch"})
	text, _ := f.srv.hostStepUpGate(ctx, "ws", c, "session_route", string(args))
	a, err := f.attn.Get(asUser(1), stepUpCardOf(t, text))
	if err != nil || a.StepUp.Title != "Send this to your other sessions?" || a.StepUp.Preview != "delete the old branch" ||
		!strings.Contains(a.StepUp.Details, "muster asks you before a Codex session does this, on every machine — so this needs you") {
		t.Fatalf("%+v (%v)", a.StepUp, err)
	}
	if n, ok := wakeForStepUp(a, "refused", ""); !ok || n.Session != "codex:"+cxHere {
		t.Errorf("the session would not hear how it was decided: %+v %v", n, ok)
	}
}

// TestAnUnprovenCallsCardSaysSoFirst: the card of a call that names a Claude Code
// session and did not come from it warns in its why, never says that session asked, and
// its outcome is told to nobody. The proven control names the session and is told.
func TestAnUnprovenCallsCardSaysSoFirst(t *testing.T) {
	f := newTapFixture(t)
	declareHostOfficerOn(t, f.srv, 1, "ws")
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	const warn = "⚠ muster could not confirm who asks: the call names your Claude Code session work:1, but another program on that machine may have made it"
	for _, tool := range []string{"connector_request_decide", "plugin_draft_decide"} {
		for _, unproven := range []bool{true, false} {
			c := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: focusSID, Label: "work:1 @ ws"}, mirrorWindow: "@1", unproven: unproven}
			text, _ := f.srv.hostStepUpGate(ctx, "ws", c, tool, `{"id":7,"decision":"approve"}`)
			a, err := f.attn.Get(asUser(1), stepUpCardOf(t, text))
			if err != nil {
				t.Fatal(err)
			}
			html := stepUpCardHTML(a.StepUp)
			_, wakes := wakeForStepUp(a, "refused", "")
			if (a.StepUp.Why == warn) != unproven || strings.Contains(a.Question, warn) != unproven {
				t.Errorf("%s, unproven %v: why %q, question %q", tool, unproven, a.StepUp.Why, a.Question)
			}
			if strings.Contains(html+a.Question, "Asked by work:1") == unproven || strings.Contains(html, "Asked by a program muster could not identify") != unproven {
				t.Errorf("%s, unproven %v: who asked: %s", tool, unproven, html)
			}
			if wakes == unproven || (a.StepUp.RaisedBySession == "") != unproven || (a.StepUp.RaisedByHost == "") != unproven {
				t.Errorf("%s, unproven %v: raised by %q on %q, wakes it: %v", tool, unproven, a.StepUp.RaisedBySession, a.StepUp.RaisedByHost, wakes)
			}
			if strings.Contains(a.StepUp.Details, "(not confirmed; it names work:1 @ ws)") != unproven {
				t.Errorf("%s, unproven %v: details %q", tool, unproven, a.StepUp.Details)
			}
			if tool == "plugin_draft_decide" && unproven && a.StepUp.About == "" {
				t.Errorf("the draft's own why is lost: %+v", a.StepUp)
			}
		}
	}
	// Off a covered machine the reason is that, and with nobody to confirm so is the refusal.
	f = newTapFixture(t)
	c := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: focusSID, Label: "work:1 @ ws"}, mirrorWindow: "@1", unproven: true}
	text, _ := f.srv.hostStepUpGate(ctx, "ws", c, "chief_restart", `{}`)
	a, err := f.attn.Get(asUser(1), stepUpCardOf(t, text))
	if err != nil || !strings.Contains(a.StepUp.Details, "names a Claude Code session, and muster could not confirm it came from there") {
		t.Errorf("details %q (%v)", a.StepUp.Details, err)
	}
	f.srv.ext.Devices = phoneStore{}
	if text, _ := f.srv.hostStepUpGate(ctx, "ws", c, "chief_restart", `{}`); !strings.Contains(text, "from a caller muster could not match to the Claude Code session it names needs") {
		t.Errorf("with nobody to confirm: %s", text)
	}
}
