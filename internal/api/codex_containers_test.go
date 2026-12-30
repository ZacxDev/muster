package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/codexspend"
	"github.com/ZacxDev/muster/internal/llmproxy"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// codexFakeKey is shaped like an OpenAI key and is none.
const codexFakeKey = "sk-proj-" + "FAKEfakeFAKEfake9876"

const (
	keyCodex        = "agent:zesty-stoat:side:codex"
	keyCodexUnknown = "agent:zesty-stoat:side:codex-old-model"
	keyClaudeSide   = "agent:zesty-stoat:side:claude"
	keyMemberCodex  = "agent:member-chief:side:codex"
	keyMisfiled     = "agent:zesty-stoat:side:misfiled"
)

// codexAgents is chiefLLMAgents with chats: the admin's chief is agent 10, the member's 20.
type codexAgents struct {
	*chiefLLMAgents
	chats   map[string]agents.ChatSession
	readErr error
	moved   int64
}

func (s *codexAgents) SessionByKey(_ context.Context, agentID int64, key string) (agents.ChatSession, error) {
	if s.readErr != nil {
		return agents.ChatSession{}, s.readErr
	}
	c, ok := s.chats[key]
	if !ok || c.AgentID != agentID && key != keyMisfiled {
		return agents.ChatSession{}, pgx.ErrNoRows
	}
	return c, nil
}

func (s *codexAgents) GetSession(_ context.Context, id int64) (agents.ChatSession, error) {
	for _, c := range s.chats {
		if c.ID == id {
			return c, nil
		}
	}
	return agents.ChatSession{}, pgx.ErrNoRows
}

func (s *codexAgents) CreateSessionOn(_ context.Context, agentID int64, _, runtime, model string) (agents.ChatSession, error) {
	return agents.ChatSession{ID: 99, AgentID: agentID, Runtime: runtime, Model: model}, nil
}

func (s *codexAgents) DefaultSession(context.Context, int64, string) (agents.ChatSession, error) {
	return agents.ChatSession{}, pgx.ErrNoRows
}

func (s *codexAgents) SetDefaultSession(_ context.Context, _, id int64) error {
	s.moved = id
	return nil
}

// roomyLedger holds and settles whatever it is asked, and remembers for whom.
type roomyLedger struct {
	mu   *sync.Mutex
	held *[]string
	who  string
}

func (roomyLedger) Room(context.Context, llmproxy.ResponsesAsk) (string, error) { return "", nil }

func (l roomyLedger) Hold(_ context.Context, a llmproxy.ResponsesAsk) (llmproxy.ResponsesHold, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.held = append(*l.held, l.who+" "+a.Model)
	return llmproxy.ResponsesHold{MaxOutput: a.MaxOutput, USD: 1, ID: 1}, nil
}

func (roomyLedger) Settle(context.Context, int64, llmproxy.ResponsesUsage) error { return nil }

type codexRig struct {
	*chiefLLMRig
	chats *codexAgents
	held  []string
	spent codexspend.Spent
	sent  []http.Header
	mem   *memAttention
}

// newCodexRig is the chief rig with Codex on, unless off.
func newCodexRig(t *testing.T, off bool, chiefOff map[int64]bool) *codexRig {
	t.Helper()
	r := &codexRig{chiefLLMRig: newChiefLLMRig(t, chiefLLMOpts{off: chiefOff}), mem: newMemAttention()}
	chat := func(id, agent int64, key, runtime, model string) agents.ChatSession {
		return agents.ChatSession{ID: id, AgentID: agent, SessionKey: key, Runtime: runtime, Model: model}
	}
	r.chats = &codexAgents{chiefLLMAgents: r.ag, chats: map[string]agents.ChatSession{
		keyCodex:        chat(1, 10, keyCodex, agents.SessionRuntimeCodex, "gpt-6.2-sol"),
		keyCodexUnknown: chat(2, 10, keyCodexUnknown, agents.SessionRuntimeCodex, "gpt-9-dear"),
		keyClaudeSide:   chat(3, 10, keyClaudeSide, agents.SessionRuntimeClaudeCode, "opus"),
		keyMemberCodex:  chat(4, 20, keyMemberCodex, agents.SessionRuntimeCodex, "gpt-6.2-sol"),
		keyMisfiled:     chat(5, 20, keyMisfiled, agents.SessionRuntimeCodex, "gpt-6.2-sol"),
	}}
	r.s.ext.Agents = r.chats
	r.s.ext.Attention, r.s.ext.Devices, r.s.officerStore = answerable{r.mem}, phoneStore{phones: 1}, &builtin.Store{}
	if off {
		r.h = r.s.Handler()
		return r
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if strings.HasSuffix(q.URL.Path, llmproxy.ResponsesCountPath) {
			http.NotFound(w, q)
			return
		}
		r.sent = append(r.sent, q.Header.Clone())
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"id":"r","usage":{"input_tokens":1,"output_tokens":1}}}`+"\n\n")
	}))
	t.Cleanup(up.Close)
	px, err := llmproxy.New(llmproxy.Config{Upstream: up.URL, Logger: r.s.logger, Audit: r.s.llmAuditAt(up.URL, "/v1/responses")})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	r.s.codex = &codexContainers{px: px, key: codexFakeKey, limits: codexspend.Limits{DailyUSD: 20}, now: time.Now,
		spent: func(context.Context, string, time.Time) (codexspend.Spent, error) { return r.spent, nil },
		ledger: func(a agents.Agent, session string) llmproxy.ResponsesLedger {
			return roomyLedger{mu: &mu, held: &r.held, who: a.Name + " " + session}
		}}
	r.h = r.s.Handler()
	return r
}

// ask is one request of tok's container at the model door; session "-" names none.
func (r *codexRig) ask(t *testing.T, tok, session string) (int, string) {
	t.Helper()
	h := map[string]string{"X-Muster-Token": tok}
	if session != "-" {
		h[agents.HeaderCodexSession] = session
	}
	w := serveCall(t, r.h, http.MethodPost, "/llm/v1/responses", strings.NewReader(`{"stream":true,"model":"gpt-6.3-astra","input":"hi"}`), h)
	return w.Code, w.Body.String()
}

func TestOnlyAnAgentsOwnCodexChatReachesTheModel(t *testing.T) {
	r := newCodexRig(t, false, nil)
	for name, c := range map[string]struct{ tok, session, why string }{
		"a chat in Claude Code":           {tokAdminChief, keyClaudeSide, "does not run in Codex"},
		"no chat":                         {tokAdminChief, "-", "names no Codex chat"},
		"an empty name":                   {tokAdminChief, "", "names no Codex chat"},
		"another agent's chat":            {tokAdminChief, keyMemberCodex, "not one of this agent's"},
		"another's chat that is read":     {tokAdminChief, keyMisfiled, "not one of this agent's"},
		"a chat of the owner's chief's":   {tokAdminWorker, keyCodex, "not one of this agent's"},
		"a model with no price":           {tokAdminChief, keyCodexUnknown, "does not know what the model"},
		"an agent that is not the admins": {tokMemberChief, keyMemberCodex, "admin's agents only"},
	} {
		if st, out := r.ask(t, c.tok, c.session); st != http.StatusBadRequest || !strings.Contains(out, c.why) || !strings.Contains(out, "nothing was sent") {
			t.Errorf("%s: %d %s", name, st, out)
		}
	}
	if st, _ := r.ask(t, "not-a-token", keyCodex); st != http.StatusUnauthorized {
		t.Errorf("a wrong token: %d", st)
	}
	r.chats.readErr = errors.New("down")
	if st, out := r.ask(t, tokAdminChief, keyCodex); st != http.StatusBadRequest || !strings.Contains(out, "try again shortly") {
		t.Errorf("a chat that could not be read: %d %s", st, out)
	}
	r.chats.readErr = nil
	if len(r.held)+len(r.sent) != 0 {
		t.Fatalf("a refused request was held or sent: %v %d", r.held, len(r.sent))
	}
	st, out := r.ask(t, tokAdminChief, keyCodex)
	if st != 200 || len(r.sent) != 1 || r.sent[0].Get("Authorization") != "Bearer "+codexFakeKey {
		t.Fatalf("its own: %d %s", st, out)
	}
	if !slices.Equal(r.held, []string{"zesty-stoat " + keyCodex + " gpt-6.2-sol"}) {
		t.Errorf("held for %v", r.held)
	}
	for _, e := range r.audit.entries() {
		out += e.Detail
	}
	if strings.Contains(out+r.logs.String(), codexFakeKey) {
		t.Error("the key is in an answer, a log line or an audit row")
	}
}

func TestTheCodexDoorsAreShutWhenItIsOffOrTheChiefIs(t *testing.T) {
	r := newCodexRig(t, true, nil)
	if st, out := r.ask(t, tokAdminChief, keyCodex); st != http.StatusBadRequest || !strings.Contains(out, "is off on this server") {
		t.Errorf("off: %d %s", st, out)
	}
	if out := r.s.codexToolCall(context.Background(), r.ag.rows[0], keyCodex, "tasks_list", "{}"); !isToolErr(out) || !strings.Contains(out, "is off") {
		t.Errorf("a tool call while it is off: %s", out)
	}
	r = newCodexRig(t, false, map[int64]bool{1: true})
	if st, out := r.ask(t, tokAdminChief, keyCodex); st != http.StatusBadRequest || !strings.Contains(out, "turned the chief off") || len(r.sent) != 0 {
		t.Errorf("the chief is off: %d %s", st, out)
	}
}

// A Codex chat is offered to the admin's chief once it is on, whatever else is; its model
// is one with a price; and it is never made the primary.
func TestWhereACodexChatIsOffered(t *testing.T) {
	ctx := chiefHostAs(1)
	admin, member := chiefRowByID(t, 10), chiefRowByID(t, 20)
	on, off := newCodexRig(t, false, nil), newCodexRig(t, true, nil)
	if got := on.s.sessionRuntimesFor(ctx, admin); !slices.Equal(got, []string{agents.SessionRuntimeCodex}) {
		t.Errorf("on: %v", got)
	}
	if got := on.s.sessionRuntimesFor(ctx, member); len(got) != 0 {
		t.Errorf("a member's chief: %v", got)
	}
	off.s.ext.SessionRuntimes = []string{agents.SessionRuntimeClaudeCode, agents.SessionRuntimeCodex}
	if got := off.s.sessionRuntimesFor(ctx, admin); !slices.Equal(got, []string{agents.SessionRuntimeClaudeCode}) {
		t.Errorf("off, though the runtimes' list names it: %v", got)
	}
	if m, err := on.s.sideChatModel(ctx, admin, agents.SessionRuntimeCodex, "gpt-6.1-terra"); err != nil || m != "gpt-6.1-terra" {
		t.Errorf("a priced model: %q %v", m, err)
	}
	for _, m := range []string{"", "gpt-9-dear", "opus"} {
		if _, err := on.s.sideChatModel(ctx, admin, agents.SessionRuntimeCodex, m); err == nil {
			t.Errorf("a chat was opened on %q", m)
		}
	}
	if _, err := off.s.sideChatModel(ctx, admin, agents.SessionRuntimeCodex, "gpt-6.2-sol"); err == nil {
		t.Error("a chat was opened while it is off")
	}
	h, _ := agents.TurnRouteFrom(withSessionRoute(ctx, admin, on.chats.chats[keyCodex]))
	if h.Runtime != agents.SessionRuntimeCodex || h.Header.Get(agents.HeaderCodexSession) != keyCodex || h.Header.Get(agents.HeaderCodexModel) != "gpt-6.2-sol" || len(h.Header) != 2 {
		t.Errorf("its turns are routed by %v", h)
	}
}

func chiefRowByID(t *testing.T, id int64) agents.Agent {
	t.Helper()
	for _, a := range chiefLLMRows() {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no agent %d", id)
	return agents.Agent{}
}

func TestACodexChatAtItsLimitIsAnsweredWithTheCard(t *testing.T) {
	r := newCodexRig(t, false, nil)
	sess := r.chats.chats[keyCodex]
	if _, ok := r.s.chiefSessionCapBefore(chiefHostAs(1), sess); ok {
		t.Error("a card with room left")
	}
	r.spent = codexspend.Spent{Day: 20.5, Session: 3}
	parts, ok := r.s.chiefSessionCapBefore(chiefHostAs(1), sess)
	if !ok || len(parts) != 1 || parts[0].Kind != ui.ChatKindSpendCap {
		t.Fatalf("no card: %v", parts)
	}
	var c ui.SpendCapCard
	if json.Unmarshal([]byte(parts[0].Content), &c) != nil || !c.Codex || c.DaySpentUSD != 20.5 || c.DailyCapUSD != 20 || c.ResetsAt.Before(time.Now()) {
		t.Errorf("the card: %s", parts[0].Content)
	}
	if _, ok := r.s.chiefSessionCapAfter(chiefHostAs(1), sess, errors.New("x")); !ok {
		t.Error("no card after a turn the limit ended")
	}
	if _, ok := r.s.chiefSessionCapBefore(chiefHostAs(1), r.chats.chats[keyClaudeSide]); ok {
		t.Error("a Claude Code chat was stopped by Codex's limit")
	}
}

// Every tool a container's agent may be offered is decided about by name. A tool added
// later is in none of these lists, and asks.
func TestEveryContainerToolsTapIsDecided(t *testing.T) {
	never := []string{"agent_report_done", "attention_ask", "attention_cancel", "attention_wait", "browser_flow_request", "browser_flow_status",
		"connector_request", "connector_status", "connectors_list", "internal_http_request", "notify_owner",
		"page_capabilities_request", "page_create", "page_data_put", "page_get", "page_link_revoke", "page_list", "page_responses",
		"page_share_request", "page_update", "postgres_query", "task_attach", "task_get", "tasks_list"}
	always := []string{"task_comment", "task_set_status"}
	s := &Server{}
	var got []string
	for _, defs := range [][]agents.ToolDef{{agentReportDoneToolDef(), taskAttachToolDef(true), notifyOwnerToolDef()}, connectorToolDefs(), flowToolDefs(),
		s.attentionToolDefs(), taskToolDefs(), pageToolDefs()} {
		for _, d := range defs {
			got = append(got, d.Name)
		}
	}
	slices.Sort(got)
	want := slices.Sorted(slices.Values(slices.Concat(never, always)))
	if !slices.Equal(got, want) {
		t.Fatalf("a container's agent's tools are\n%v\ndecided\n%v", got, want)
	}
	for _, n := range want {
		if what, tap := containerTapAsks(n, false); tap != slices.Contains(always, n) || tap && strings.HasPrefix(what, "run ") {
			t.Errorf("%s: asks %v (%q)", n, tap, what)
		}
	}
	for _, chiefOnly := range []bool{true, false} {
		if _, tap := containerTapAsks("a_tool_nobody_listed", chiefOnly); !tap {
			t.Errorf("a tool nobody decided about runs without a tap (chief's %v)", chiefOnly)
		}
	}
}

// mcpCall is tok's container calling a tool, from a Codex chat unless session is "-".
func (r *codexRig) mcpCall(t *testing.T, tok, session, name, args string) string {
	t.Helper()
	h := map[string]string{"X-Muster-Token": tok, "Content-Type": "application/json"}
	if session != "-" {
		h[agents.HeaderCodexSession] = session
	}
	w := serveCall(t, r.h, http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`), h)
	var a struct {
		Result struct{ Content []struct{ Text string } }
		Error  struct{ Message string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(a.Result.Content) == 0 {
		return a.Error.Message
	}
	return a.Result.Content[0].Text
}

func TestACodexChatAsksBeforeItActs(t *testing.T) {
	// Refused by the tool before it reads its (empty) store, once it RUNS.
	const tool, args, ran = "chief_officer_message", `{"officer":""}`, "officer"
	file := func(t *testing.T, r *codexRig) int64 {
		t.Helper()
		out := r.mcpCall(t, tokAdminChief, keyCodex, tool, args)
		var got struct {
			Status string `json:"status"`
			Card   int64  `json:"card"`
		}
		if json.Unmarshal([]byte(out), &got) != nil || got.Status != "awaiting_owner_confirmation" || got.Card == 0 {
			t.Fatalf("answered %s", out)
		}
		return got.Card
	}
	confirm := func(r *codexRig, card int64, answer string) (string, error) {
		before := len(r.logs.String())
		_, err := r.s.answerAskFrom(asDevice(1), card, answer, attention.AnswerSource{})
		return r.logs.String()[before:], err
	}
	r := newCodexRig(t, false, nil)
	card := file(t, r)
	if q := r.mem.asks[card].Question; !strings.HasPrefix(q, "Send a message to one of your officers?") || !strings.Contains(q, ChiefDisplayName) {
		t.Errorf("the card says %q", q)
	}
	log, err := confirm(r, card, hostDecisionConfirm)
	if err != nil || !strings.Contains(log, "confirmed") || !strings.Contains(log, "ran and was refused") || !strings.Contains(log, ran) || strings.Contains(log, "nothing was done") {
		t.Errorf("confirmed: %v\n%s", err, log)
	}
	if n := r.mem.created(); n != 1 {
		t.Errorf("%d cards for one call", n)
	}

	r = newCodexRig(t, false, nil)
	if log, err := confirm(r, file(t, r), hostDecisionRefuse); err != nil || strings.Contains(log, "ran and") {
		t.Errorf("refused: %v\n%s", err, log)
	}

	// The chat is gone by the time its owner confirms.
	r = newCodexRig(t, false, nil)
	card = file(t, r)
	delete(r.chats.chats, keyCodex)
	if log, err := confirm(r, card, hostDecisionConfirm); err != nil || !strings.Contains(log, "nothing was done") {
		t.Errorf("a chat that is gone: %v\n%s", err, log)
	}

	r = newCodexRig(t, false, nil)
	r.s.ext.Devices = phoneStore{}
	if out := r.mcpCall(t, tokAdminChief, keyCodex, tool, args); !isToolErr(out) || !strings.Contains(out, "they have no way to give it yet") || r.mem.created() != 0 {
		t.Errorf("nobody to confirm: %s", out)
	}

	// A name that is no Codex chat of its own is refused, not taken for Claude Code's.
	r = newCodexRig(t, false, nil)
	for key, why := range map[string]string{"": "names no Codex chat", keyClaudeSide: "does not run in Codex", keyMemberCodex: "not one of this agent's"} {
		if out := r.mcpCall(t, tokAdminChief, key, tool, args); !isToolErr(out) || !strings.Contains(out, why) {
			t.Errorf("named %q: %s", key, out)
		}
	}
	// Claude Code beside it, unchanged: no card, and the tool runs.
	if out := r.mcpCall(t, tokAdminChief, "-", tool, args); !strings.Contains(out, ran) || r.mem.created() != 0 {
		t.Errorf("Claude Code's: %s, %d cards", out, r.mem.created())
	}
}

// What it is to spend is on the boot log, and the key is not.
func TestTheBootLogSaysWhatCodexMaySpend(t *testing.T) {
	r := newCodexRig(t, true, nil)
	for _, c := range []struct {
		l    codexspend.Limits
		want string
	}{{codexspend.Limits{DailyUSD: 7.5, SessionUSD: 2}, "$7.50 a UTC day, $2.00 a chat"}, {codexspend.Limits{DailyUSD: 20}, "$20.00 a UTC day, no limit on one chat"}} {
		before := len(r.logs.String())
		if err := r.s.EnableCodexContainers(CodexContainers{Key: codexFakeKey, Limits: c.l, Store: codexspend.New(nil)}); err != nil {
			t.Fatal(err)
		}
		if log := r.logs.String()[before:]; !strings.Contains(log, c.want) || strings.Contains(log, codexFakeKey) {
			t.Errorf("%s", log)
		}
	}
	for name, c := range map[string]CodexContainers{
		"no key":      {Limits: codexspend.Limits{DailyUSD: 1}, Store: codexspend.New(nil)},
		"no limit":    {Key: codexFakeKey, Store: codexspend.New(nil)},
		"no database": {Key: codexFakeKey, Limits: codexspend.Limits{DailyUSD: 1}},
	} {
		if err := r.s.EnableCodexContainers(c); err == nil || strings.Contains(err.Error(), codexFakeKey) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
