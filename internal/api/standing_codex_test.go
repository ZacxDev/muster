package api

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/redact"
	"github.com/ZacxDev/muster/internal/usageping"
)

// THE CHIEF AND AN OFFICER ON A MACHINE AS CODEX (docs/design/codex-first-class.md, "The
// chief, officers and the update agent"): the same rigs as Claude Code's, whose tests are
// in chief_host_test.go, chief_host_turns_test.go and officer_host_test.go.

const (
	cxChiefKey  = "codex:" + hostOffSess // what the fake host's reply names, as a key
	cxChiefKey2 = "codex:" + chiefHostSess2
)

// codexReadyHost marks a fake host able to run the chief, an officer and an update agent
// as Codex too.
func codexReadyHost(v *mirror.HostView) {
	v.AgentSpawn, v.CodexSend = []string{"claude", "codex"}, true
	v.SpawnReady = &mirror.SpawnReadiness{Claude: mirror.ClaudeFound, Scratch: true, Chief: true, Update: true, Repos: []string{hostOffRepo},
		Standing: map[string]string{"codex": mirror.LoginYes}}
}

func (r *hostChiefRig) chooseAs(t *testing.T, host, runsAs string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, accountChiefHostPath, strings.NewReader(url.Values{"host": {host}, "runs_as": {runsAs}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
	rec := httptest.NewRecorder()
	r.s.handleAccountChiefHost(rec, req)
	return rec.Header().Get("Location")
}

// codexChief is a rig whose chief runs as Codex on hostOffHost, and its record.
func codexChief(t *testing.T) (*hostChiefRig, chiefpref.HostChief) {
	t.Helper()
	r := newHostChiefRig(t)
	r.m.setHost(hostOffHost, codexReadyHost)
	if back := r.chooseAs(t, hostOffHost, "codex"); !strings.Contains(back, "chief=hostsaved") {
		t.Fatalf("choosing Codex: %s", back)
	}
	<-r.m.spawned
	return r, r.awaitRecord(t, func(h chiefpref.HostChief) bool { return h.Window != "" })
}

func (r *hostChiefRig) awaitRecord(t *testing.T, ok func(chiefpref.HostChief) bool) chiefpref.HostChief {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h, _ := r.host.HostChief(chiefHostAs(chiefHostOwner), chiefHostOwner); ok(h) {
			return h
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the record never became what was awaited")
	return chiefpref.HostChief{}
}

func hostChiefAgentRow() agents.Agent {
	return agents.Agent{ID: 74, Name: agents.ChiefNameFor(chiefHostOwner), DisplayName: ChiefDisplayName, OwnerID: chiefHostOwner, RunsOnHost: hostOffHost, Kind: agents.KindGateway}
}

func codexWin(id, key string, dispatch int64) mirror.Window {
	return mirror.Window{ID: id, Session: mirror.AgentSpawnSession, Dispatch: dispatch, Runtime: "codex", AgentSession: strings.TrimPrefix(key, "codex:")}
}

// TestAPersonChoosesWhatTheChiefRunsAs: Codex only where the machine says it runs it for
// the chief, and never anything else; without a choice, Claude Code.
func TestAPersonChoosesWhatTheChiefRunsAs(t *testing.T) {
	r, rec := codexChief(t)
	if req := r.m.spawns[0].req; req.Runtime != "codex" || !req.Scratch || req.Model != "" {
		t.Fatalf("asked the host for %+v", req)
	}
	if rec.Runtime != "codex" || rec.Session != cxChiefKey {
		t.Fatalf("recorded %+v, want the conversation's key", rec)
	}
	for _, c := range []struct {
		runsAs, back string
		host         func(*mirror.HostView)
	}{
		// It starts Codex for the chief's agents, and does not say it does for the chief.
		{"codex", "hostbadcli", func(v *mirror.HostView) { codexReadyHost(v); v.SpawnReady.Standing = nil }},
		{"codex", "hostbadcli", chiefReadyHost},
		{"codex", "hostbad", func(v *mirror.HostView) {
			codexReadyHost(v)
			v.SpawnReady.Chief, v.SpawnReady.ChiefNoMCP = false, true
		}},
		{"codex", "hostbadcli", func(v *mirror.HostView) { codexReadyHost(v); v.SpawnReady.Standing["codex"] = mirror.LoginNo }},
		{"opencode", "hostbadcli", func(v *mirror.HostView) { codexReadyHost(v); v.AgentSpawn = append(v.AgentSpawn, "opencode") }},
		{"sh", "hostbadcli", codexReadyHost},
	} {
		r := newHostChiefRig(t)
		r.m.setHost(hostOffHost, c.host)
		if back := r.chooseAs(t, hostOffHost, c.runsAs); !strings.Contains(back, "chief="+c.back+"#") {
			t.Errorf("%s: %s, want %s", c.runsAs, back, c.back)
		}
		if n, _, _ := r.m.counts(); n != 0 {
			t.Errorf("%s: %d spawns", c.runsAs, n)
		}
	}
	// A machine with Codex alone runs the chief as Codex.
	r = newHostChiefRig(t)
	r.m.setHost(hostOffHost, func(v *mirror.HostView) {
		codexReadyHost(v)
		v.AgentSpawn, v.SpawnReady.Claude = []string{"codex"}, mirror.ClaudeMissing
	})
	if back := r.chooseAs(t, hostOffHost, "codex"); !strings.Contains(back, "chief=hostsaved") {
		t.Errorf("a machine with Codex alone: %s", back)
	}
}

// TestTheAccountPageOffersCodexOnlyWhereItRuns: with no such machine the form is what it
// was, with no choice on it.
func TestTheAccountPageOffersCodexOnlyWhereItRuns(t *testing.T) {
	block := func(r *hostChiefRig) string {
		req := httptest.NewRequest(http.MethodGet, accountPath, nil)
		return r.s.accountChiefHostBlock(req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession})), chiefHostOwner)
	}
	r := newHostChiefRig(t)
	if page := block(r); !strings.Contains(page, `id="chief-host-select"`) || strings.Contains(page, "Codex") || strings.Contains(page, runsAsField) {
		t.Fatalf("without Codex: %s", page)
	}
	r, _ = codexChief(t)
	page := block(r)
	for _, want := range []string{`<option value="claude">Claude Code</option><option value="codex" selected>Codex</option>`, ChiefCodexNote, "On " + hostOffHost + ", as Codex, in window"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q:\n%s", want, page)
		}
	}
}

// TestOnlyTheCodexMusterStartedIsTheChief: a call is the chief's by the thread muster
// recorded, in the window it recorded, made by that window's own Codex.
func TestOnlyTheCodexMusterStartedIsTheChief(t *testing.T) {
	r, rec := codexChief(t)
	ctx := chiefHostAs(chiefHostOwner)
	r.m.list(hostOffHost, codexWin(rec.Window, cxChiefKey, rec.SpawnID), codexWin(chiefHostWinElse, cxChiefKey2, 0))
	ask := func(host string, c toolCaller) string {
		out, ok := r.s.hostChiefMirrorTool(ctx, host, false, c, askOwnerTool, chiefAskArgs)
		if !ok {
			t.Fatal("ask_owner is not the chief's")
		}
		return out
	}
	if out := ask(hostOffHost, chiefCaller(hostOffHost, cxChiefKey, rec.Window)); isToolErr(out) {
		t.Fatalf("the chief: %s", out)
	}
	unproven, remote := chiefCaller(hostOffHost, cxChiefKey, rec.Window), chiefCaller(hostOffHost, cxChiefKey, rec.Window)
	unproven.unproven, remote.remote = true, true
	for name, c := range map[string]toolCaller{
		"another program naming its thread": unproven,
		"from another muster":               remote,
		"its thread in another window":      chiefCaller(hostOffHost, cxChiefKey, chiefHostWinElse),
		"another thread in its window":      chiefCaller(hostOffHost, cxChiefKey2, rec.Window),
		"the id as Claude Code's":           chiefCaller(hostOffHost, hostOffSess, rec.Window),
		"the id as opencode's":              chiefCaller(hostOffHost, "opencode:"+hostOffSess, rec.Window),
	} {
		if out := ask(hostOffHost, c); !isToolErr(out) || !strings.Contains(out, "served only to the window muster started") {
			t.Errorf("%s: %s", name, out)
		}
	}
	// Its tools are listed to Codex sessions there, and to no Claude Code one.
	codex, _ := mirror.LookupRuntime("codex")
	claude, _ := mirror.LookupRuntime("claude")
	if len(r.s.hostChiefToolDefs(ctx, hostOffHost, codex)) == 0 || len(r.s.hostChiefToolDefs(ctx, hostOffHost, claude)) != 0 {
		t.Error("the chief's tools are listed to the wrong runtime")
	}
}

// What each chief tool needs of a chief that asks before it acts, literally.
var (
	chiefTapNever = []string{
		"ask_owner", "task_create_gated", "reply_draft", "plugin_message_settle", "routing_rule_propose", "fleet_list", "focus_search", "fleet_find",
		"sessions_overview", "session_context", "session_arc", "session_cairn_search", "user_messages", "fleet_report", "agent_dispatch",
		"task_route_attention", "repos_list", "chief_slots_card", "succession_propose", "end_session_propose", "attention_list",
		"answer_session_question", "chief_officers_list", "chief_officer_read", "chief_officer_confirm_card",
	}
	chiefTapAlways = []string{
		"officer_spawn_share", "session_rename", "route_to_session", "route_many", "call_invite", "task_forward",
		"chief_officer_message", "chief_officer_control", "chief_officer_schedule",
	}
)

// TestEveryChiefToolsTapIsDecided: every chief-only tool is in exactly one list, and the
// rule says what they say. One added later asks until somebody decides.
func TestEveryChiefToolsTapIsDecided(t *testing.T) {
	want := slices.Sorted(slices.Values(slices.Concat(chiefTapNever, chiefTapAlways)))
	if got := slices.Sorted(maps.Keys(hostChiefStepUpExempt)); !slices.Equal(got, want) {
		t.Fatalf("the chief's tools are\n%v\ndecided\n%v", got, want)
	}
	for _, n := range want {
		what, tap := chiefStepUpAsks(n)
		if tap != slices.Contains(chiefTapAlways, n) || tap && strings.HasPrefix(what, "run ") {
			t.Errorf("%s: asks %v (%q)", n, tap, what)
		}
	}
	if what, tap := chiefStepUpAsks("a_tool_nobody_listed"); !tap || what != "run a_tool_nobody_listed as your chief" {
		t.Errorf("a tool nobody decided about runs without a tap (%q, %v)", what, tap)
	}
}

// answerable is memAttention with an owner who answers.
type answerable struct{ *memAttention }

func (m answerable) Answer(_ context.Context, id int64, answer string) (attention.Ask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.asks[id]
	if !ok || a.Status != attention.Open {
		return a, attention.ErrNotOpen
	}
	a.Status, a.Answer = attention.Answered, answer
	m.asks[id] = a
	return a, nil
}

// TestACodexChiefAsksBeforeItActs: a tool that acts files a card and runs nothing; the
// owner's phone runs it once, as the chief; a chief replaced or turned off meanwhile runs
// nothing; with nobody to ask it is refused. Claude Code's chief runs it at once.
func TestACodexChiefAsksBeforeItActs(t *testing.T) {
	// Arguments the tool refuses before it reads its (empty) store, once it RUNS.
	const args, ran = `[]`, "the arguments are not the tool's"
	setup := func(t *testing.T) (*hostChiefRig, chiefpref.HostChief, *memAttention, func() string) {
		r, rec := codexChief(t)
		mem := newMemAttention()
		r.s.ext.Attention, r.s.ext.Devices, r.s.officerStore = answerable{mem}, phoneStore{phones: 1}, &builtin.Store{}
		return r, rec, mem, func() string {
			out, _ := r.s.hostChiefMirrorTool(chiefHostAs(chiefHostOwner), hostOffHost, false, chiefCaller(hostOffHost, cxChiefKey, rec.Window), "chief_officer_message", args)
			return out
		}
	}
	confirm := func(r *hostChiefRig, card int64, answer string) (string, error) {
		r.logs.Reset()
		_, err := r.s.answerAskFrom(asDevice(chiefHostOwner), card, answer, attention.AnswerSource{})
		return r.logs.String(), err
	}
	r, rec, mem, call := setup(t)
	out := call()
	var got struct {
		Status string `json:"status"`
		Card   int64  `json:"card"`
	}
	if json.Unmarshal([]byte(out), &got) != nil || got.Status != "awaiting_owner_confirmation" {
		t.Fatalf("answered %s", out)
	}
	if q := mem.asks[got.Card].Question; q != "Send a message to one of your officers?\nAsked by "+ChiefDisplayName {
		t.Errorf("the card says %q", q)
	}
	log, err := confirm(r, got.Card, hostDecisionConfirm)
	if err != nil || strings.Count(log, ran) != 1 {
		t.Fatalf("confirmed: %v\n%s\nwant the tool's own answer once", err, log)
	}
	if n := mem.created(); n != 1 {
		t.Errorf("%d cards for one call", n)
	}

	r, _, _, call = setup(t)
	_ = json.Unmarshal([]byte(call()), &got)
	if log, err := confirm(r, got.Card, hostDecisionRefuse); err != nil || strings.Contains(log, ran) {
		t.Errorf("refused: %v\n%s", err, log)
	}

	r, _, _, call = setup(t)
	_ = json.Unmarshal([]byte(call()), &got)
	next, _ := r.host.BeginChiefSpawn(chiefHostAs(chiefHostOwner), chiefHostOwner, hostOffHost, "codex")
	_, _ = r.host.RecordChiefSpawnWindow(chiefHostAs(chiefHostOwner), chiefHostOwner, next.SpawnID, hostOffHost, "@77", cxChiefKey2)
	if log, err := confirm(r, got.Card, hostDecisionConfirm); err != nil || strings.Contains(log, ran) || !strings.Contains(log, "ran and was refused") {
		t.Errorf("a chief replaced before the confirm: %v\n%s", err, log)
	}

	r, _, mem, call = setup(t)
	_ = r.prefs.SetEnabled(chiefHostAs(chiefHostOwner), chiefHostOwner, false)
	if out := call(); !strings.Contains(out, "your owner turned the chief off") || mem.created() != 0 {
		t.Errorf("the chief off: %s, %d cards", out, mem.created())
	}

	r, _, mem, call = setup(t)
	r.s.ext.Devices = phoneStore{}
	if out := call(); !isToolErr(out) || !strings.Contains(out, "they have no way to give it yet") || mem.created() != 0 {
		t.Errorf("nobody to confirm: %s, %d cards", out, mem.created())
	}

	// A request it says its owner typed, when they typed none, is refused at once: a
	// card for it could only be confirmed into the same refusal.
	r, rec, mem, _ = setup(t)
	r.s.ext.SendQueue, r.s.ext.Routes, r.s.ext.Focus = nil, nil, nil
	a, _ := r.s.hostChiefCaller(chiefHostAs(chiefHostOwner), hostOffHost, chiefCaller(hostOffHost, cxChiefKey, rec.Window))
	for args, refused := range map[string]bool{`{"owner_asked":true,"text":"x"}`: true, `{"message_id":7}`: false, `[]`: false} {
		if got := r.s.chiefHasNoTurnFor(context.Background(), a, "route_to_session", args); got != refused {
			t.Errorf("%s: refused at once %v", args, got)
		}
	}
	if r.s.chiefHasNoTurnFor(context.Background(), a, "chief_officer_message", `{"owner_asked":true}`) || mem.created() != 0 {
		t.Error("a tool that rests on no typed turn was refused for want of one")
	}

	// Claude Code's chief, unchanged.
	r = newHostChiefRig(t)
	rec = r.started(t)
	mem = newMemAttention()
	r.s.ext.Attention, r.s.officerStore = answerable{mem}, &builtin.Store{}
	out, _ = r.s.hostChiefMirrorTool(chiefHostAs(chiefHostOwner), hostOffHost, false, chiefCaller(hostOffHost, rec.Session, rec.Window), "chief_officer_message", args)
	if !strings.Contains(out, ran) || mem.created() != 0 {
		t.Errorf("Claude Code's chief: %s, %d cards", out, mem.created())
	}
}

// TestATurnReachesACodexChiefThroughItsQueue: the paste names the conversation, which a
// gated send demands, and Claude Code's still names none. A window that waits only on
// what a finished turn asked takes one. A message Codex can never take is refused for
// good, so that it holds up nothing.
func TestATurnReachesACodexChiefThroughItsQueue(t *testing.T) {
	r, rec := codexChief(t)
	r.m.list(hostOffHost, codexWin(rec.Window, cxChiefKey, rec.SpawnID))
	turn := func() error { return r.s.hostChiefTurn(context.Background(), r.chiefRow(t), "a message") }
	for name, c := range map[string]struct {
		st  mirror.AgentState
		not bool
	}{
		"idle":                            {mirror.AgentState{Status: "idle", Key: cxChiefKey, Since: 100}, false},
		"waiting on a finished turn's":    {mirror.AgentState{Status: "waiting", Key: cxChiefKey, Since: 90, TurnOver: 100}, false},
		"waiting on an approval":          {mirror.AgentState{Status: "waiting", Key: cxChiefKey, Since: 100}, true},
		"working":                         {mirror.AgentState{Status: "busy", Key: cxChiefKey, Since: 100}, true},
		"in another conversation":         {mirror.AgentState{Status: "idle", Key: cxChiefKey2, Since: 100}, true},
		"with a message on its way there": {mirror.AgentState{Status: "waiting", Key: cxChiefKey, Since: 90, TurnOver: 100, Pasted: 100}, true},
	} {
		r.setState(rec, c.st)
		before := len(r.pastes())
		if err := turn(); (hostNotSent(err) != "") != c.not || (len(r.pastes()) == before) != c.not {
			t.Errorf("%s: %v, %d pastes", name, err, len(r.pastes())-before)
		}
	}
	for _, shown := range r.m.shown {
		if shown != hostOffSess {
			t.Errorf("a paste named the conversation %q", shown)
		}
	}
	r.setState(rec, mirror.AgentState{Status: "idle", Key: cxChiefKey, Since: 100})
	for kind, good := range map[string]bool{mirror.PasteRefusalCodexSecret: true, mirror.PasteRefusalCodexSlash: true, mirror.PasteRefusalCodexNotIdle: false} {
		r.s.ext.Mirror = pasteErrMirror{r.m, &mirror.PasteRefusedError{Why: "no", Refusal: kind}}
		if err := turn(); errors.Is(err, plugins.ErrTurnRefused) != good || (hostNotSent(err) == "") != good {
			t.Errorf("%s: %v", kind, err)
		}
	}

	c := newHostChiefRig(t)
	rec = c.started(t)
	upAndIdle(c, rec)
	if err := c.s.hostChiefTurn(context.Background(), c.chiefRow(t), "a message"); err != nil || len(c.m.shown) != 1 || c.m.shown[0] != "" {
		t.Errorf("Claude Code's chief: %v, named %q", err, c.m.shown)
	}
}

// TestACodexChiefsConversationIsFollowed: one the window shows only later (Codex waited
// at a first screen), then another (/new); never one of another window, or of Claude
// Code. Gone, it is started again as Codex.
func TestACodexChiefsConversationIsFollowed(t *testing.T) {
	r, clock := reconcileRig(t)
	r.m.setHost(hostOffHost, codexReadyHost)
	ctx := chiefHostAs(chiefHostOwner)
	rec, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffHost, "codex")
	r.rows.rows = append(r.rows.rows, hostChiefAgentRow())
	_ = r.prefs.SetEnabled(ctx, chiefHostOwner, true)
	// Not listed yet: the reply still names the window it started.
	r.s.applyChiefSpawnReply(context.Background(), chiefHostOwner, hostOffHost, mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: rec.SpawnID,
		Refusal: mirror.SpawnNotListed, Error: "not yet", Spawned: &mirror.AgentSpawned{Session: "agents", Window: "@81"}})
	got := func() chiefpref.HostChief { h, _ := r.host.HostChief(ctx, chiefHostOwner); return h }
	if h := got(); h.Window != "@81" || h.Session != "" {
		t.Fatalf("recorded %+v", h)
	}
	claude := mirror.Window{ID: "@81", Session: "agents", Dispatch: rec.SpawnID, Claude: true, ClaudeSession: chiefHostSess2}
	for _, step := range []struct {
		ws   []mirror.Window
		want string
	}{
		{[]mirror.Window{codexWin("@81", "", rec.SpawnID), codexWin("@82", cxChiefKey2, rec.SpawnID)}, ""},
		{[]mirror.Window{claude}, ""},
		{[]mirror.Window{codexWin("@81", cxChiefKey, rec.SpawnID)}, cxChiefKey},
		{[]mirror.Window{codexWin("@81", cxChiefKey2, rec.SpawnID)}, cxChiefKey2},
	} {
		r.m.list(hostOffHost, step.ws...)
		r.s.reconcileHostChief(context.Background(), chiefHostOwner)
		if h := got(); h.Session != step.want || h.Window != "@81" {
			t.Fatalf("listing %+v: recorded %+v, want %q", step.ws, h, step.want)
		}
	}
	r.m.list(hostOffHost)
	r.s.reconcileHostChief(context.Background(), chiefHostOwner)
	clock.Add(hostChiefRestartBase + hostPendingCountdown)
	if out := r.s.reconcileHostChief(context.Background(), chiefHostOwner); out != hostChiefRestarted {
		t.Fatalf("gone: %s", out)
	}
	r.awaitSpawns(t, 1)
	if req := r.m.spawns[0].req; req.Runtime != "codex" {
		t.Errorf("started again as %s", req.Runtime)
	}
}

// TestChoosingAnotherCLIReplacesTheRunningChief: only an idle one, closed first, in the
// conversation recorded; choosing what it runs as already changes nothing.
func TestChoosingAnotherCLIReplacesTheRunningChief(t *testing.T) {
	r := newHostChiefRig(t)
	r.m.setHost(hostOffHost, codexReadyHost)
	rec := r.started(t)
	upAndIdle(r, rec)
	for _, c := range []struct {
		runsAs, status, back string
	}{{"claude", "idle", "hostrunning"}, {"codex", "busy", "movebusy"}} {
		r.setState(rec, mirror.AgentState{Status: c.status, Session: rec.Session, Since: turnSince})
		if back := r.chooseAs(t, hostOffHost, c.runsAs); !strings.Contains(back, "chief="+c.back+"#") {
			t.Errorf("%+v: %s", c, back)
		}
		if spawns, closes, _ := r.m.counts(); spawns != 1 || closes != 0 {
			t.Fatalf("%+v: %d spawns, %d closes", c, spawns, closes)
		}
	}
	r.setState(rec, mirror.AgentState{Status: "idle", Session: rec.Session, Since: turnSince})
	if back := r.chooseAs(t, hostOffHost, "codex"); !strings.Contains(back, "chief=hostsaved") {
		t.Fatalf("an idle chief: %s", back)
	}
	<-r.m.spawned
	if len(r.m.closes) != 1 || r.m.closes[0].Window != rec.Window || r.m.closes[0].Key != rec.Session {
		t.Errorf("closed %+v", r.m.closes)
	}
	if h := r.awaitRecord(t, func(h chiefpref.HostChief) bool { return h.SpawnID != rec.SpawnID && h.Window != "" }); h.Runtime != "codex" {
		t.Errorf("recorded %+v", h)
	}
}

// TestNoTypedTurnStartsAnAgentForACodexChief: the say-so of its owner's typed turn is
// never looked for.
func TestNoTypedTurnStartsAnAgentForACodexChief(t *testing.T) {
	r, _ := codexChief(t)
	if _, why := r.s.dispatchTurnFor(withOwnersCardOnly(context.Background()), r.chiefRow(t)); why != chiefReleaseCardOnly {
		t.Errorf("refused %q", why)
	}
}

// --- an officer ---------------------------------------------------------------------

func codexOfficerRig(t *testing.T) *hostOfficerRig {
	t.Helper()
	r := newHostOfficerRig(t, false)
	r.host.AgentCLI = "codex"
	rec, err := r.s.EnableOfficers(OfficersConfig{Officers: []officers.Officer{r.host}, Now: r.now, HostSpawns: r.spawns})
	if err != nil {
		t.Fatal(err)
	}
	r.rec = rec
	r.m.setHost(hostOffHost, codexReadyHost)
	return r
}

// TestAnOfficerRunsAsCodex: started as it only where the machine runs officers as it;
// re-prompted in its own conversation, and closed by that conversation's key.
func TestAnOfficerRunsAsCodex(t *testing.T) {
	r := codexOfficerRig(t)
	ctx := context.Background()
	f := officerFleet{r.s}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady.Standing = nil })
	if err := f.Start(ctx, r.host, 1, "work"); err == nil || !strings.Contains(err.Error(), "it does not run Codex for this") {
		t.Fatalf("a machine that does not say it can: %v", err)
	}
	r.m.setHost(hostOffHost, codexReadyHost)
	if err := f.Start(ctx, r.host, 1, "work"); err != nil {
		t.Fatal(err)
	}
	h := r.waitSpawned(t)
	if req := r.m.spawns[0].req; req.Runtime != "codex" || h.Runtime != "codex" || h.AgentSession != cxChiefKey {
		t.Fatalf("asked for %+v, recorded %+v", req, h)
	}
	r.m.list(hostOffHost, codexWin(h.Window, cxChiefKey2, h.ID))
	in, err := f.Instances(ctx, r.host)
	if err != nil || len(in) != 1 || !in[0].Up {
		t.Fatalf("listed: %+v, %v", in, err)
	}
	// /new in it: the instance is that window still.
	if h, _ = r.spawns.HostSpawnByID(ctx, h.ID); h.AgentSession != cxChiefKey2 {
		t.Fatalf("after /new: %+v", h)
	}
	state := func(status, key string) {
		r.m.mu.Lock()
		defer r.m.mu.Unlock()
		r.m.state[hostOffHost+"/"+h.Window] = mirror.AgentState{Status: status, Key: key, Since: 7}
	}
	state("busy", cxChiefKey2)
	if err := f.Reprompt(ctx, r.host, 1, "more"); !errors.Is(err, officers.ErrInstanceBusy) {
		t.Errorf("a working instance: %v", err)
	}
	state("idle", cxChiefKey2)
	if err := f.Reprompt(ctx, r.host, 1, "more"); err != nil || !slices.Equal(r.m.shown, []string{chiefHostSess2}) || r.m.pastes[0].dispatch != h.ID {
		t.Errorf("re-prompted: %v, %q, %+v", err, r.m.shown, r.m.pastes)
	}
	if err := f.Stop(ctx, r.host, 1); err != nil {
		t.Fatal(err)
	}
	r.waitCloses(t, 1)
	if c := r.m.closes[0]; c.Window != h.Window || c.Key != cxChiefKey2 {
		t.Errorf("closed %+v", c)
	}
}

// TestACodexOfficersToolsAreItsOwn: served to its own thread, in its own window, by its
// own process, with no tap; and nothing of its owner's.
func TestACodexOfficersToolsAreItsOwn(t *testing.T) {
	r := codexOfficerRig(t)
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: hostOffOwner, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	if _, err := r.s.ensureHostInstanceRow(ctx, r.host, 1); err != nil {
		t.Fatal(err)
	}
	h, _ := r.spawns.InsertHostSpawn(ctx, offB, officers.InstanceName(offB, 1), hostOffHost, "codex")
	_, _ = r.spawns.RecordHostSpawnWindow(ctx, h.ID, hostOffHost, "@91", cxChiefKey)
	r.hq.Charters[offB] = "# Triage\nLook at each one."
	call := func(c toolCaller, tool string) string {
		out, ok := r.s.hostOfficerMirrorTool(ctx, hostOffHost, c, tool, `{}`)
		if !ok {
			return "not routed"
		}
		return out
	}
	own := chiefCaller(hostOffHost, cxChiefKey, "@91")
	if out := call(own, officers.ToolBrief); !strings.Contains(out, "Triage") {
		t.Fatalf("its brief: %s", out)
	}
	for _, tool := range []string{"plugin_draft_decide", "connector_request_decide", "session_route", "chief_ask", "agent_dispatch"} {
		if out := call(own, tool); !isToolErr(out) || !strings.Contains(out, "not one of your owner's sessions") {
			t.Errorf("%s: %s", tool, out)
		}
	}
	other := own
	other.unproven = true
	if out := call(other, officers.ToolBrief); !strings.Contains(out, "could not confirm that its Codex made it") {
		t.Errorf("another program naming it: %s", out)
	}
	for name, c := range map[string]toolCaller{
		"another thread": chiefCaller(hostOffHost, cxChiefKey2, "@91"),
		"another window": chiefCaller(hostOffHost, cxChiefKey, "@92"),
		"Claude Code":    chiefCaller(hostOffHost, hostOffSess, "@91"),
	} {
		if out := call(c, officers.ToolBrief); !isToolErr(out) || !strings.Contains(out, "is an officer tool") {
			t.Errorf("%s: %s", name, out)
		}
	}
	// Listed to Codex sessions because an officer runs as it, and to opencode's never.
	for name, want := range map[string]bool{"codex": true, "opencode": false} {
		rt, _ := mirror.LookupRuntime(name)
		if on := r.s.runtimeToolOff(rt, officers.ToolBrief) == ""; on != want {
			t.Errorf("%s sessions are listed an officer's tools: %v", name, on)
		}
	}
	codex, _ := mirror.LookupRuntime("codex")
	if newHostOfficerRig(t, false).s.runtimeToolOff(codex, officers.ToolBrief) == "" {
		t.Error("Codex sessions are listed officer tools while every officer is Claude Code")
	}
}

// TestAMachineIsJudgedByWhatTheOfficerRunsAs: Claude Code's login says nothing of
// Codex's, and the reasons are said in words.
func TestAMachineIsJudgedByWhatTheOfficerRunsAs(t *testing.T) {
	r := codexOfficerRig(t)
	r.m.setHost(hostOffOther, chiefReadyHost)
	ctx := context.Background()
	why := func(cli string) map[string]string {
		out := map[string]string{}
		for _, h := range r.s.ownerHostOptions(ctx, hostOffOwner, cli, "") {
			out[h.Host] = map[bool]string{true: "ready"}[h.Qualifies]
			if !h.Qualifies {
				out[h.Host] = hostReasonWords(h.Reason)
			}
		}
		return out
	}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady.Login = mirror.LoginNo })
	if got := why("codex"); got[hostOffHost] != "ready" || got[hostOffOther] != "can't run Codex officers" {
		t.Errorf("Codex: %v", got)
	}
	if got := why("claude"); got[hostOffHost] != "needs Claude Code signed in" || got[hostOffOther] != "ready" {
		t.Errorf("Claude Code: %v", got)
	}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady.Standing = map[string]string{"codex": "no"} })
	if got := why("codex"); got[hostOffHost] != "needs Codex signed in" {
		t.Errorf("Codex, not signed in: %v", got)
	}
	// "auto" goes to the machine that runs it, never to a container.
	r.m.setHost(hostOffHost, codexReadyHost)
	o := r.s.runtimeOptionsFor(ctx, hostOffOwner, "codex", "")
	if o.Auto.Runtime != "host" || o.Auto.Host != hostOffHost || strconv.Itoa(len(o.Hosts)) != "2" {
		t.Errorf("auto: %+v", o.Auto)
	}
}

// TestAReplacedCodexChiefsWindowIsClosed: its late reply names the window and its bare
// id; the host closes a conversation by its key.
func TestAReplacedCodexChiefsWindowIsClosed(t *testing.T) {
	r, _ := codexChief(t)
	r.s.hostChiefSpawnSent(chiefHostOwner, 8100, hostOffHost, "codex")
	if !r.s.applyChiefSpawnReply(context.Background(), chiefHostOwner, hostOffHost, mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: 8100,
		Spawned: &mirror.AgentSpawned{Session: "agents", Window: "@61", AgentSession: chiefHostSess2}}) {
		t.Fatal("the reply was not taken for the chief's")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, n, _ := r.m.counts(); n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	if len(r.m.closes) != 1 || r.m.closes[0].Window != "@61" || r.m.closes[0].Key != cxChiefKey2 {
		t.Fatalf("closed %+v", r.m.closes)
	}
}

// TestMustersOwnFirstMessagesCanBeGivenToCodex: a host refuses a first message, and a
// turn, that looks as if it held a secret (mirrorhost's codexExposes). None of muster's
// own may, or nothing would start.
func TestMustersOwnFirstMessagesCanBeGivenToCodex(t *testing.T) {
	if !redact.HasSecretValue("ghp_" + strings.Repeat("a1B2", 9)) {
		t.Fatal("control: a token is not seen")
	}
	o := officers.Officer{ID: "marketing:example", MaxInstances: 1, Owner: 1, Backend: officers.BackendBuiltin, Runtime: officers.RuntimeHost, Host: hostOffHost, Repo: hostOffRepo}
	for name, text := range map[string]string{
		"the chief's":              hostChiefSpawnPrompt(),
		"an officer's":             officerSpawnPrompt(officers.KickoffTextWith(o, 1, officers.KickoffGrants{OutboundDrafts: true, Contacts: true})),
		"an update's (Compose)":    updateSpawnPrompt(hostOffHost, "codex", usageping.DeployCompose, "0.413.0", "0.414.0", "https://muster.example.test", false),
		"an update's (Kubernetes)": updateSpawnPrompt(hostOffHost, "codex", usageping.DeployKubernetes, "0.413.0", "0.414.0", "https://muster.example.test", false),
	} {
		if redact.HasSecretValue(text) || len(text) > mirror.MaxSpawnPrompt {
			t.Errorf("%s first message, %d bytes, would be refused", name, len(text))
		}
	}
}

// TestATaskTurnOnAMachineIsOverWhenItsWindowIsIdle: the delivery to a chief on a
// machine is only a paste, so what it did with a task is judged once its window is
// idle again, or after hostTaskTurnMax; a turn its window refused is over at once.
func TestATaskTurnOnAMachineIsOverWhenItsWindowIsIdle(t *testing.T) {
	r, rec := codexChief(t)
	r.m.list(hostOffHost, codexWin(rec.Window, cxChiefKey, rec.SpawnID))
	chief := r.chiefRow(t)
	idle := mirror.AgentState{Status: "idle", Key: cxChiefKey, Since: 100}
	busy := mirror.AgentState{Status: "busy", Key: cxChiefKey, Since: 100}
	for _, c := range []struct {
		name   string
		ago    time.Duration
		st     mirror.AgentState
		status plugins.Status
		over   bool
	}{
		{"just pasted", 10 * time.Second, idle, plugins.StatusDelivered, false},
		{"still at it", 10 * time.Minute, busy, plugins.StatusDelivered, false},
		{"idle again", 10 * time.Minute, idle, plugins.StatusDelivered, true},
		{"at it for too long", hostTaskTurnMax, busy, plugins.StatusDelivered, true},
		{"refused by its window", 0, busy, plugins.StatusRefused, true},
	} {
		r.setState(rec, c.st)
		at := r.s.now().Add(-c.ago)
		m := plugins.Message{ID: 1, OwnerID: chiefHostOwner, AgentID: &chief.ID, Status: c.status, LastAttemptAt: &at}
		if got := r.s.hostTaskTurnOver(chiefHostAs(chiefHostOwner), m); got != c.over {
			t.Errorf("%s: over %v, want %v", c.name, got, c.over)
		}
	}
}
