package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ccfailover"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE POD CHIEF AT ITS CLAUDE ACCOUNT'S LIMIT (chief_limit.go): moved and sent
// again ONCE, or answered with the limit card and a notice. The turn's failure
// is ccd's own: a 429 whose body is what cmd/ccd failure.go writes for a usage
// limit, its message the CLI's line from the real transcript fixture
// (cmd/ccd/testdata/turn_rate_limited.jsonl), parsed by the real client
// (agents.RunToolLoop), never a hand-built RuntimeError.
// ---------------------------------------------------------------------------

// limitFixtureLine is the CLI's usage-limit line from ccd's real fixture.
func limitFixtureLine(t *testing.T) string {
	t.Helper()
	f, err := os.Open("../../cmd/ccd/testdata/turn_rate_limited.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var rec struct {
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		for _, c := range rec.Message.Content {
			if cctranscript.IsLimitText(c.Text) {
				return c.Text
			}
		}
	}
	t.Fatal("the fixture holds no usage-limit line")
	return ""
}

// ccdTurns is a fake ccd /v1/responses: each call answers the next of its
// script — a usage-limit 429 (ccd's body), a transient 429, or a reply.
type ccdTurns struct {
	mu     sync.Mutex
	script []string // "limit", "throttle" or a reply text
	calls  int
	texts  []string
	limit  string
}

func (c *ccdTurns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Input []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &body)
	c.mu.Lock()
	step := "?"
	if c.calls < len(c.script) {
		step = c.script[c.calls]
	}
	c.calls++
	if len(body.Input) > 0 {
		c.texts = append(c.texts, body.Input[0].Content)
	}
	c.mu.Unlock()
	switch step {
	case "limit":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "rate_limited", "code": "rate_limit",
			"upstream_status": 429, "message": c.limit, "usage_limit": true}})
	case "tool":
		// The chief calls a tool: the turn ACTED before what comes next.
		w.Header().Set("Content-Type", "text/event-stream")
		ev := map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed",
			"output": []any{map[string]any{"type": "function_call", "call_id": "call-limit-1", "name": "tasks_list", "arguments": "{}"}}}}
		eb, _ := json.Marshal(ev)
		_, _ = io.WriteString(w, "event: response.completed\ndata: "+string(eb)+"\n\n")
	case "throttle":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "rate_limited", "code": "rate_limit",
			"upstream_status": 429, "message": "API Error: Request rate limited"}})
	default:
		w.Header().Set("Content-Type", "text/event-stream")
		ev := map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": step}}}}}}
		eb, _ := json.Marshal(ev)
		_, _ = io.WriteString(w, "event: response.completed\ndata: "+string(eb)+"\n\n")
	}
}

// ccdGateway is api.Gateway over a ccdTurns server, through the real client.
type ccdGateway struct{ url string }

func (g ccdGateway) Chat(context.Context, agents.Agent, string, string, func(string)) (string, error) {
	return "", agents.ErrResponsesUnsupported
}

func (g ccdGateway) ChatWithTools(ctx context.Context, _ agents.Agent, key, instr, text string, tools []agents.ToolDef, d agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	return agents.RunToolLoop(ctx, http.DefaultClient, g.url, "bearer", key, "m", instr, text, tools, d, emit)
}

// limitFailover is api.AccountFailover answering one Result.
type limitFailover struct {
	AccountFailover
	mu      sync.Mutex
	res     ccfailover.Result
	allowed bool
	asked   []string
	awaited int
}

func (f *limitFailover) AccountFailed(_ context.Context, _ int64, account, failure, _ string) ccfailover.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, account+"/"+failure)
	r := f.res
	r.From = account
	return r
}

func (f *limitFailover) AwaitRebound(context.Context, ccfailover.Result) error {
	f.mu.Lock()
	f.awaited++
	f.mu.Unlock()
	return nil
}

func (f *limitFailover) Allowed(agents.Agent) (bool, string) { return f.allowed, "" }

// limitKinds is api.AgentKinds with two accounts and their states.
type limitKinds struct {
	stubKinds
	names  []string
	states map[string]ccpool.AccountState
}

func (k limitKinds) ClaudeAccounts(context.Context, int64) ([]string, error) { return k.names, nil }
func (k limitKinds) ClaudeAccountStates(context.Context, int64) (map[string]ccpool.AccountState, error) {
	return k.states, nil
}

// noticeStore is attention.Store recording Create, answering Get.
type noticeStore struct {
	attention.Store
	mu      sync.Mutex
	created []attention.New
	open    map[int64]bool
}

func (n *noticeStore) Create(ctx context.Context, in attention.New) (attention.Ask, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.created = append(n.created, in)
	id := int64(500 + len(n.created))
	if n.open == nil {
		n.open = map[int64]bool{}
	}
	n.open[id] = true
	pr, _ := authz.From(ctx)
	return attention.Ask{ID: id, Kind: attention.KindNotice, Owner: pr.UserID, Question: in.Question, Asker: in.Asker, Status: attention.Open}, nil
}

func (n *noticeStore) Get(_ context.Context, id int64) (attention.Ask, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	st := attention.Expired
	if n.open[id] {
		st = attention.Open
	}
	return attention.Ask{ID: id, Status: st}, nil
}

// limitServer is the smallest Server a chief turn and its recovery need.
func limitServer(t *testing.T, turns *ccdTurns, f *limitFailover, k AgentKinds, n *noticeStore) *Server {
	t.Helper()
	srv := httptest.NewServer(turns)
	t.Cleanup(srv.Close)
	ext := Extensions{Gateway: ccdGateway{url: srv.URL + "/v1/responses"}, Kinds: k}
	if f != nil {
		ext.AccountFailover = f
	}
	if n != nil {
		ext.Attention = n
	}
	return &Server{logger: log.New(io.Discard, "", 0), ext: ext, now: func() time.Time { return limitNow }}
}

// limitNow is the tests' clock: the fixture's limit names 9:45pm UTC.
var limitNow = time.Date(2000, 1, 1, 18, 0, 0, 0, time.UTC)

var limitChief = agents.Agent{ID: 41, Name: "chief", Kind: agents.KindClaudeCode, CCAccount: "acct-north", OwnerID: 1}

// runLimited runs one chief turn that ccd answers per turns' script, and the
// recovery runEnteredTurn runs on its failure.
func runLimited(t *testing.T, s *Server) chiefLimitOutcome {
	t.Helper()
	const text = "what is blocked on the release?"
	pc := &agents.PartCollector{}
	reply, err := s.chatTurn(context.Background(), limitChief, "sess-limit", text, pc.Observe)
	if err == nil {
		return chiefLimitOutcome{reply: reply}
	}
	return s.recoverChiefLimit(context.Background(), limitChief, err, partsCallTools(pc.Parts()), func(ctx context.Context, next agents.Agent) (string, error) {
		return s.chatTurn(ctx, next, "sess-limit", text, nil)
	})
}

// TestALimitedChiefTurnIsMovedAndSentAgainOnce: a usage limit moves the
// chief (the failover's answer) and the SAME text is sent again, once; the
// chat gets the note naming the account by its place, never by its name.
func TestALimitedChiefTurnIsMovedAndSentAgainOnce(t *testing.T) {
	turns := &ccdTurns{script: []string{"limit", "the release waits on two reviews"}, limit: limitFixtureLine(t)}
	f := &limitFailover{res: ccfailover.Result{Moved: true, To: "acct-south", AgentName: "chief"}, allowed: true}
	s := limitServer(t, turns, f, limitKinds{names: []string{"acct-north", "acct-south"}}, nil)
	out := runLimited(t, s)
	if out.err != nil || out.final || out.reply != "the release waits on two reviews" {
		t.Fatalf("outcome %+v, want the resend's reply", out)
	}
	if turns.calls != 2 || turns.texts[0] != turns.texts[1] {
		t.Fatalf("ccd got %d turns %q, want the same text twice", turns.calls, turns.texts)
	}
	if len(f.asked) != 1 || f.asked[0] != "acct-north/"+ccpool.FailureRateLimited || f.awaited != 1 {
		t.Fatalf("failover asked %q, awaited %d; want one rate_limited for acct-north and one wait", f.asked, f.awaited)
	}
	if len(out.lead) != 1 || out.lead[0].Kind != ui.ChatKindAccountMoved || !strings.Contains(out.lead[0].Content, "Claude account 2") ||
		strings.Contains(out.lead[0].Content, "acct-south") {
		t.Fatalf("lead %+v, want one note naming Claude account 2 and not the account's name", out.lead)
	}
}

// TestALimitedTurnThatActedIsNotSentAgain: the limit hit after the chief had
// run a tool call (ccd answered the call, then the next request hit the
// limit). The chief is still moved, but the text is NOT sent again — it could
// act twice — and the note says so.
func TestALimitedTurnThatActedIsNotSentAgain(t *testing.T) {
	turns := &ccdTurns{script: []string{"tool", "limit", "a resend that must never be asked for"}, limit: limitFixtureLine(t)}
	f := &limitFailover{res: ccfailover.Result{Moved: true, To: "acct-south", AgentName: "chief"}, allowed: true}
	s := limitServer(t, turns, f, limitKinds{names: []string{"acct-north", "acct-south"}}, nil)
	out := runLimited(t, s)
	if turns.calls != 2 {
		t.Fatalf("ccd got %d requests, want 2 (the tool call's turn and its follow-up): the text must not be sent again", turns.calls)
	}
	if !out.final || len(out.lead) != 1 || out.lead[0].Kind != ui.ChatKindAccountMoved ||
		!strings.Contains(out.lead[0].Content, "NOT sent again") || !strings.Contains(out.lead[0].Content, "Claude account 2") {
		t.Fatalf("outcome %+v, want the move's note saying the message was not sent again", out)
	}
	if len(f.asked) != 1 {
		t.Fatalf("failover asked %q, want the move all the same", f.asked)
	}
}

// TestALimitedResendIsNotSentAThirdTime: the account it moved to is at its
// limit too — the turn ends with the card, and ccd sees exactly two turns.
func TestALimitedResendIsNotSentAThirdTime(t *testing.T) {
	turns := &ccdTurns{script: []string{"limit", "limit", "a third answer that must never be asked for"}, limit: limitFixtureLine(t)}
	f := &limitFailover{res: ccfailover.Result{Moved: true, To: "acct-south", AgentName: "chief"}, allowed: true}
	n := &noticeStore{}
	s := limitServer(t, turns, f, limitKinds{names: []string{"acct-north", "acct-south"}}, n)
	out := runLimited(t, s)
	if turns.calls != 2 {
		t.Fatalf("ccd got %d turns, want 2: the resend is ONE, never a loop", turns.calls)
	}
	if !out.final || len(out.lead) != 2 || out.lead[0].Kind != ui.ChatKindAccountMoved || out.lead[1].Kind != ui.ChatKindClaudeLimit {
		t.Fatalf("outcome %+v, want the note then the limit card, final", out)
	}
	if len(n.created) != 1 {
		t.Fatalf("%d notices, want 1", len(n.created))
	}
}

// TestEveryAccountAtItsLimitAnswersWithTheCardAndANotice: no account to move
// to — the card states the pool's earliest STATED reset, and one notice is
// filed for the owner (a second limit while it is open files none).
func TestEveryAccountAtItsLimitAnswersWithTheCardAndANotice(t *testing.T) {
	turns := &ccdTurns{script: []string{"limit", "limit"}, limit: limitFixtureLine(t)}
	f := &limitFailover{res: ccfailover.Result{NoTarget: true, Why: "no other Claude account is usable"}, allowed: true}
	early := limitNow.Add(150 * time.Minute)
	k := limitKinds{names: []string{"acct-north", "acct-south"}, states: map[string]ccpool.AccountState{
		"acct-north": {CoolingUntil: limitNow.Add(5 * time.Hour), ResetStated: true},
		"acct-south": {CoolingUntil: early, ResetStated: true},
	}}
	n := &noticeStore{}
	s := limitServer(t, turns, f, k, n)
	out := runLimited(t, s)
	if !out.final || len(out.lead) != 1 || out.lead[0].Kind != ui.ChatKindClaudeLimit {
		t.Fatalf("outcome %+v, want the limit card alone", out)
	}
	var c ui.ClaudeLimitCard
	if err := json.Unmarshal([]byte(out.lead[0].Content), &c); err != nil || !c.ResetsAt.Equal(early) || c.Pinned {
		t.Fatalf("card %s (%v), want the earliest stated reset %s", out.lead[0].Content, err, early)
	}
	if turns.calls != 1 {
		t.Fatalf("ccd got %d turns, want 1: with nowhere to move, nothing is sent again", turns.calls)
	}
	if len(n.created) != 1 || !n.created[0].Notice || !n.created[0].Asker.System ||
		!strings.Contains(n.created[0].Question, "Jan 1, 20:30 UTC") {
		t.Fatalf("notices %+v, want one system notice naming the reset", n.created)
	}
	runLimited(t, s)
	if len(n.created) != 1 {
		t.Fatalf("%d notices after a second limit, want still 1 while the first is open", len(n.created))
	}
}

// TestAPinnedChiefCardsItsOwnAccountsReset: a chief the failover may not move
// gets the card with ITS account's reset, marked pinned.
func TestAPinnedChiefCardsItsOwnAccountsReset(t *testing.T) {
	turns := &ccdTurns{script: []string{"limit"}, limit: limitFixtureLine(t)}
	f := &limitFailover{res: ccfailover.Result{Why: "pinned"}, allowed: false}
	own := limitNow.Add(7 * time.Hour)
	k := limitKinds{names: []string{"acct-north", "acct-south"}, states: map[string]ccpool.AccountState{
		"acct-north": {CoolingUntil: own, ResetStated: true},
		"acct-south": {CoolingUntil: limitNow.Add(time.Hour), ResetStated: true},
	}}
	out := runLimited(t, limitServer(t, turns, f, k, &noticeStore{}))
	var c ui.ClaudeLimitCard
	if len(out.lead) != 1 || json.Unmarshal([]byte(out.lead[0].Content), &c) != nil || !c.Pinned || !c.ResetsAt.Equal(own) {
		t.Fatalf("outcome %+v, want a pinned card at its own account's reset %s", out, own)
	}
}

// TestATransientRateLimitIsNotAUsageLimit: a 429 ccd does not mark
// usage_limit is the turn's failure as it was — no move, no resend, no card.
func TestATransientRateLimitIsNotAUsageLimit(t *testing.T) {
	turns := &ccdTurns{script: []string{"throttle", "must not be asked"}}
	f := &limitFailover{res: ccfailover.Result{Moved: true, To: "acct-south"}, allowed: true}
	out := runLimited(t, limitServer(t, turns, f, limitKinds{}, nil))
	if out.err == nil || out.final || len(out.lead) != 0 || turns.calls != 1 || len(f.asked) != 0 {
		t.Fatalf("outcome %+v, %d turns, failover %q: a transient 429 must come back as it was", out, turns.calls, f.asked)
	}
}

// TestTheChiefLimitRecoveryHasOneDoor is a STRUCTURAL guard (an invariant, not
// regression coverage of a behaviour): the recovery runs from the one way a
// typed line becomes a turn (runEnteredTurn), so every chat door has it; the
// behaviour through that door is TestAChiefChatTurnAtItsLimitIsSentAgainThroughTheChatDoor
// (Postgres).
func TestTheChiefLimitRecoveryHasOneDoor(t *testing.T) {
	assertCallers(t, ".", "recoverChiefLimit", []string{"agents.go:runEnteredTurn"})
	// The third: an OpenRouter primary the spend door no longer serves moved
	// to Claude (chief_primary_model.go), which carries the conversation from
	// the stored messages the same way, since that chat cannot write one.
	assertCallers(t, ".", "carryConversation", []string{"chief_limit.go:handleChiefFallback", "chief_limit.go:handleChiefSwitchBack",
		"chief_primary_model.go:fallBackPrimary"})
}
