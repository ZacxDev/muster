package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/llmproxy"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE CHIEF'S PRIMARY MODEL (chief_primary_model.go), in memory: the rollover
// fixture's chief (a claude-code chief here) and its chats, with the 0238
// choice, a store switch that records what it was asked to open, and a spend
// book whose day is whatever the test says. The spend door's half is
// chief_primary_model_pg_test.go.
// ---------------------------------------------------------------------------

const pmLuna = "openrouter/openai/gpt-6-luna"

// pmAgents is rollAgents with the primary-model choice, a FreshPrimary that
// records the (runtime, model) it opens and stores the model, and a
// SetDefaultSession that moves the default.
type pmAgents struct {
	*rollAgents
	pmu   sync.Mutex
	pm    agents.PrimaryModel
	opens [][2]string
	// readErr, when set, fails every ChiefPrimaryModel read.
	readErr error
}

func (p *pmAgents) ChiefPrimaryModel(context.Context, int64) (agents.PrimaryModel, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if p.readErr != nil {
		return agents.PrimaryModel{}, p.readErr
	}
	return p.pm, nil
}

func (p *pmAgents) SetChiefPrimaryModel(_ context.Context, _ int64, m agents.PrimaryModel) error {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	p.pm = m
	return nil
}

func (p *pmAgents) choice() agents.PrimaryModel {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	return p.pm
}

func (p *pmAgents) FreshPrimary(ctx context.Context, agentID, expectOld int64, name, runtime, model string) (agents.ChatSession, agents.ChatSession, error) {
	p.pmu.Lock()
	p.opens = append(p.opens, [2]string{runtime, model})
	p.pmu.Unlock()
	old, fresh, err := p.rollAgents.FreshPrimary(ctx, agentID, expectOld, name, runtime, model)
	if err != nil {
		return old, fresh, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.sessions {
		if p.sessions[i].ID == fresh.ID {
			p.sessions[i].Model = model
			fresh = p.sessions[i]
		}
	}
	return old, fresh, nil
}

func (p *pmAgents) SetDefaultSession(_ context.Context, _ int64, sid int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.sessions {
		p.sessions[i].IsDefault = p.sessions[i].ID == sid
	}
	return nil
}

func (p *pmAgents) opened() [][2]string {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	return append([][2]string(nil), p.opens...)
}

// setPrimary puts the current primary on (runtime, model).
func (p *pmAgents) setPrimary(runtime, model string) agents.ChatSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.sessions {
		if p.sessions[i].IsDefault {
			p.sessions[i].Runtime, p.sessions[i].Model = runtime, model
			return p.sessions[i]
		}
	}
	return agents.ChatSession{}
}

// addChat adds a side chat on (runtime, model).
func (p *pmAgents) addChat(id int64, runtime, model string) agents.ChatSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := agents.ChatSession{ID: id, AgentID: rollChiefID, SessionKey: "brisk-heron-side-" + strconv.FormatInt(id, 10),
		Runtime: runtime, Model: model}
	p.sessions = append(p.sessions, s)
	return s
}

// pmSpend is the chief sessions' spend book: the day spent is days[i] on the
// i-th read (the last one ever after).
type pmSpend struct {
	chiefusage.SessionLLMStore
	mu   sync.Mutex
	days []float64
	n    int
}

func (s *pmSpend) Spend(context.Context, int64, time.Time) (chiefusage.SessionSpend, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.days[min(s.n, len(s.days)-1)]
	s.n++
	return chiefusage.SessionSpend{DaySpent: d}, nil
}

type pmFixture struct {
	*rollFixture
	pa    *pmAgents
	spend *pmSpend
}

// newPMFixture is the rollover fixture on a claude-code chief, both session
// runtimes offered, the spend door on ($20 a day, spent per daySpent), and
// OpenRouter's catalogue holding gpt-6-luna.
func newPMFixture(t *testing.T, threshold int64, daySpent ...float64) *pmFixture {
	t.Helper()
	if len(daySpent) == 0 {
		daySpent = []float64{0}
	}
	rf := newRollFixture(t, threshold)
	rf.ag.chief.Kind = agents.KindClaudeCode
	pa := &pmAgents{rollAgents: rf.ag}
	f := &pmFixture{rollFixture: rf, pa: pa, spend: &pmSpend{days: daySpent}}
	f.s.UseExtensions(Extensions{
		Notes:                      stubNotesStore{},
		Agents:                     pa,
		Gateway:                    rf.gw,
		ChiefUsage:                 rf.usage,
		Plugins:                    rf.plug,
		ChiefPrimaryRolloverTokens: threshold,
		SessionRuntimes:            []string{agents.SessionRuntimeClaudeCode, agents.SessionRuntimeOpencode},
		ModelCatalog: agedCatalog{at: time.Now(), cat: []CatalogModel{
			{ID: "openai/gpt-6-luna", Name: "OpenAI: GPT-6 Luna", Pricing: CatalogPricing{Prompt: "0.0000001", Completion: "0.0000004"}}}},
	})
	f.s.chiefSessions = &chiefSessionsRuntime{key: "test-sessions-key", dailyUSD: 20, store: f.spend, now: time.Now}
	return f
}

func (f *pmFixture) ownerCtx() context.Context {
	return f.s.attentionPrincipal(context.Background(), rollOwner)
}

// waitHold waits for the chief's fresh-primary hold (the handover) to end.
func (f *pmFixture) waitHold(t *testing.T) {
	t.Helper()
	eventuallyAPI(t, "the fresh-primary hold to be released", func() bool {
		_, held := f.s.freshPrimaries.Load(int64(rollChiefID))
		return !held
	})
}

// TestFreshPrimaryOpensOnTheStoredPrimaryModel: the owner's Fresh primary
// opens the new primary on the stored choice; with none, on the chief's
// default exactly as before (claude-code, no model); with a choice the chief
// may no longer have (an OpenRouter model whose day is spent), on the default.
func TestFreshPrimaryOpensOnTheStoredPrimaryModel(t *testing.T) {
	for _, c := range []struct {
		name     string
		choice   agents.PrimaryModel
		daySpent float64
		want     [2]string
	}{
		{"no choice: the default, as before", agents.PrimaryModel{}, 0, [2]string{agents.SessionRuntimeClaudeCode, ""}},
		{"a Claude model", agents.PrimaryModel{Runtime: agents.SessionRuntimeClaudeCode, Model: "opus"}, 0, [2]string{agents.SessionRuntimeClaudeCode, "opus"}},
		{"an OpenRouter model", agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}, 0, [2]string{agents.SessionRuntimeOpencode, pmLuna}},
		{"an OpenRouter model, budget spent: the default", agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}, 25, [2]string{agents.SessionRuntimeClaudeCode, ""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPMFixture(t, 150_000, c.daySpent)
			f.pa.pm = c.choice
			_, fresh, err := f.s.startFreshPrimary(f.ownerCtx(), f.ag.chief, 0, FreshPrimaryHandoverPrompt, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			f.waitHold(t)
			if got := f.pa.opened(); len(got) != 1 || got[0] != c.want {
				t.Fatalf("FreshPrimary opened %v, want [%v]", got, c.want)
			}
			if fresh.Runtime != c.want[0] || fresh.Model != c.want[1] {
				t.Errorf("the fresh primary is %s/%q, want %v", fresh.Runtime, fresh.Model, c.want)
			}
		})
	}
}

// TestTheRolloverOpensOnTheStoredPrimaryModel: a primary on the owner's choice
// that is over the threshold rolls over onto the same choice (not back to the
// default); with no choice, onto the default as before.
func TestTheRolloverOpensOnTheStoredPrimaryModel(t *testing.T) {
	for _, c := range []struct {
		name   string
		choice agents.PrimaryModel
		want   [2]string
	}{
		{"no choice", agents.PrimaryModel{}, [2]string{agents.SessionRuntimeClaudeCode, ""}},
		{"opus", agents.PrimaryModel{Runtime: agents.SessionRuntimeClaudeCode, Model: "opus"}, [2]string{agents.SessionRuntimeClaudeCode, "opus"}},
		{"gpt-6-luna", agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}, [2]string{agents.SessionRuntimeOpencode, pmLuna}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPMFixture(t, 150_000)
			f.pa.pm = c.choice
			old := f.pa.setPrimary(c.want[0], c.want[1])
			f.usage.fill[old.ID] = 918_000
			if n := f.pass(t); n != 1 {
				t.Fatalf("the pass rolled %d primaries, want 1", n)
			}
			if got := f.pa.opened(); len(got) != 1 || got[0] != c.want {
				t.Fatalf("the rollover opened %v, want [%v]", got, c.want)
			}
			if !strings.Contains(f.logs.String(), "rolled over to fresh primary") {
				t.Errorf("not logged as a rollover:\n%s", f.logs.String())
			}
		})
	}
}

// TestThePrimaryMovesBackOntoItsModelOnceItCanRun: a primary on the default
// while the owner's choice is gpt-6-luna (the fall back while the day was
// spent) is moved back onto it by the sweep once the day has room — under
// the rollover's gate, with its own handover prompt — and left alone while the
// day is still spent, and with no choice at all.
func TestThePrimaryMovesBackOntoItsModelOnceItCanRun(t *testing.T) {
	luna := agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	t.Run("the day has room: back", func(t *testing.T) {
		f := newPMFixture(t, 150_000, 3)
		f.pa.pm = luna
		old := f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "")
		if n := f.pass(t); n != 1 {
			t.Fatalf("the pass switched %d primaries, want 1", n)
		}
		if got := f.pa.opened(); len(got) != 1 || got[0] != [2]string{agents.SessionRuntimeOpencode, pmLuna} {
			t.Fatalf("opened %v, want the choice", got)
		}
		keys, texts := f.gw.turns()
		if len(keys) == 0 || keys[0] != old.SessionKey || texts[0] != FreshPrimaryReturnHandoverPrompt {
			t.Errorf("the old primary's last turn: %q %q, want the return prompt", keys, texts)
		}
		if !strings.Contains(f.logs.String(), "moved back onto its primary model opencode \""+pmLuna+"\"") {
			t.Errorf("not logged:\n%s", f.logs.String())
		}
	})
	t.Run("the day is still spent: stays", func(t *testing.T) {
		f := newPMFixture(t, 150_000, 25)
		f.pa.pm = luna
		f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "")
		if n := f.pass(t); n != 0 || len(f.pa.opened()) != 0 {
			t.Fatalf("switched (%d, %v) while the day is spent", n, f.pa.opened())
		}
	})
	t.Run("no choice: stays", func(t *testing.T) {
		f := newPMFixture(t, 150_000)
		f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "")
		if n := f.pass(t); n != 0 || len(f.pa.opened()) != 0 {
			t.Fatalf("switched (%d, %v) with no choice", n, f.pa.opened())
		}
	})
	t.Run("not idle: stays (the rollover's gate)", func(t *testing.T) {
		f := newPMFixture(t, 150_000, 0)
		f.pa.pm = luna
		f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "")
		f.ag.setPrimaryCreated(time.Now())
		if n := f.pass(t); n != 0 || len(f.pa.opened()) != 0 {
			t.Fatalf("switched (%d, %v) a primary under an hour old", n, f.pa.opened())
		}
	})
}

// TestADeliveryToASpentOpenRouterPrimaryIsNotStranded: a turn to the
// OpenRouter primary whose day is spent is NOT SENT (agentgateway.Unsent reads
// it, so every deliverer queues it again), nothing reaches the old primary,
// the primary moves to Claude with a note and the carried conversation, and
// the next turn is delivered there. The control: with room, the turn is
// served in the OpenRouter primary and nothing moves.
func TestADeliveryToASpentOpenRouterPrimaryIsNotStranded(t *testing.T) {
	luna := agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	t.Run("spent", func(t *testing.T) {
		f := newPMFixture(t, 150_000, 25)
		f.pa.pm = luna
		old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
		_, _ = f.pa.AddChatMessage(context.Background(), agents.ChatMessage{SessionID: old.ID, Role: "user", Content: "deploy the fix"})
		_, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, old.SessionKey, "[plugin mail]", nil)
		if reason := agentgateway.Unsent(err); reason != agentgateway.UnsentNotReady {
			t.Fatalf("the turn's error %v reads as unsent %q, want %q (queued again)", err, reason, agentgateway.UnsentNotReady)
		}
		if !strings.Contains(err.Error(), "today's OpenRouter budget has $0.00 left") {
			t.Errorf("the refusal does not say why: %v", err)
		}
		f.waitHold(t)
		fresh := f.ag.primary()
		if fresh.ID == old.ID || fresh.Runtime != agents.SessionRuntimeClaudeCode || fresh.Model != "" {
			t.Fatalf("the primary is %+v, want a fresh one on the chief's default", fresh)
		}
		keys, texts := f.gw.turns()
		for _, k := range keys {
			if k == old.SessionKey {
				t.Fatalf("a turn was sent to the spent OpenRouter primary: %v", keys)
			}
		}
		if len(keys) != 1 || keys[0] != fresh.SessionKey || !strings.HasPrefix(texts[0], fallBackPrimaryPreface) ||
			!strings.Contains(texts[0], "deploy the fix") {
			t.Fatalf("the carry turn: %q %q, want the old chat's messages carried to the Claude primary", keys, texts)
		}
		msgs, _ := f.pa.ListRecentChatMessages(context.Background(), fresh.ID, 50)
		noted := false
		for _, m := range msgs {
			if m.Kind == ui.ChatKindAccountMoved && strings.Contains(m.Content, "Moved to Claude: today's OpenRouter budget has $0.00 left") {
				noted = true
			}
		}
		if !noted {
			t.Errorf("no note in the Claude primary: %+v", msgs)
		}
		if f.pa.choice() != luna {
			t.Errorf("the owner's choice changed to %+v; the fall back is muster's, not theirs", f.pa.choice())
		}
		// The delivery queued again now lands in the Claude primary.
		if _, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, fresh.SessionKey, "[plugin mail]", nil); err != nil {
			t.Fatalf("the redelivery to the Claude primary: %v", err)
		}
	})
	t.Run("control: room", func(t *testing.T) {
		f := newPMFixture(t, 150_000, 0)
		f.pa.pm = luna
		old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
		if _, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, old.SessionKey, "[plugin mail]", nil); err != nil {
			t.Fatalf("served turn: %v", err)
		}
		if keys, _ := f.gw.turns(); len(keys) != 1 || keys[0] != old.SessionKey {
			t.Fatalf("turns %v, want one in the OpenRouter primary", keys)
		}
		if f.ag.primary().ID != old.ID || len(f.pa.opened()) != 0 {
			t.Fatal("the primary moved though the door serves it")
		}
	})
	t.Run("a primary that is not the owner's choice", func(t *testing.T) {
		f := newPMFixture(t, 150_000, 0)
		old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna) // made primary by hand, no choice stored
		_, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, old.SessionKey, "[plugin mail]", nil)
		if agentgateway.Unsent(err) == "" {
			t.Fatalf("err %v, want not sent", err)
		}
		f.waitHold(t)
		if p := f.ag.primary(); p.ID == old.ID || p.Runtime != agents.SessionRuntimeClaudeCode {
			t.Fatalf("the primary is %+v, want moved to Claude", p)
		}
	})
	t.Run("a side chat is not the primary: untouched", func(t *testing.T) {
		f := newPMFixture(t, 150_000, 25)
		side := f.pa.addChat(900, agents.SessionRuntimeOpencode, pmLuna)
		if _, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, side.SessionKey, "hi", nil); err != nil {
			t.Fatalf("side chat turn: %v", err)
		}
		if len(f.pa.opened()) != 0 {
			t.Fatal("a side chat's spent budget moved the primary")
		}
	})
}

// TestAfterAMidTurnCapTheNextDeliveryLandsOnClaude: the day had room when
// the turn started and is spent when it fails (the door refused a later
// request). That turn's failure is returned as it was — not read as unsent,
// so it is not sent again (it may have acted). The NEXT delivery to the
// primary meets the pre-turn check: not sent there, the primary moved to
// Claude, and the delivery, queued again, lands on the Claude primary.
func TestAfterAMidTurnCapTheNextDeliveryLandsOnClaude(t *testing.T) {
	f := newPMFixture(t, 150_000, 0, 25)
	f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
	_, _ = f.pa.AddChatMessage(context.Background(), agents.ChatMessage{SessionID: old.ID, Role: "user", Content: "[plugin mail 1]"})
	cut := errors.New("responses HTTP 502: the opencode turn failed: muster llm proxy: today's cap")
	f.gw.mu.Lock()
	f.gw.fail[old.SessionKey] = cut
	f.gw.mu.Unlock()
	_, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, old.SessionKey, "[plugin mail 1]", nil)
	if !errors.Is(err, cut) || agentgateway.Unsent(err) != "" {
		t.Fatalf("err %v, want the turn's own failure (not read as unsent)", err)
	}
	// The next delivery picks the primary (still the OpenRouter one) and is
	// refused before anything is sent.
	_, err = f.s.chatTurn(f.ownerCtx(), f.ag.chief, f.ag.primary().SessionKey, "[plugin mail 2]", nil)
	if agentgateway.Unsent(err) != agentgateway.UnsentNotReady {
		t.Fatalf("the next delivery: %v, want not sent (queued again)", err)
	}
	f.waitHold(t)
	fresh := f.ag.primary()
	if fresh.ID == old.ID || fresh.Runtime != agents.SessionRuntimeClaudeCode {
		t.Fatalf("the primary is %+v, want moved to Claude", fresh)
	}
	if keys, texts := f.gw.turns(); len(keys) != 2 || keys[0] != old.SessionKey || keys[1] != fresh.SessionKey ||
		!strings.HasPrefix(texts[1], fallBackPrimaryPreface) || !strings.Contains(texts[1], "[plugin mail 1]") {
		t.Fatalf("turns %q %.200q, want the cut turn in the old primary, then only the carry in the Claude one", keys, texts)
	}
	// Queued again, it is delivered to the Claude primary.
	if _, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, f.ag.primary().SessionKey, "[plugin mail 2]", nil); err != nil {
		t.Fatalf("the redelivery: %v", err)
	}
	if keys, texts := f.gw.turns(); keys[len(keys)-1] != fresh.SessionKey || texts[len(texts)-1] != "[plugin mail 2]" {
		t.Fatalf("the redelivery went to %q (%q), want the Claude primary", keys[len(keys)-1], texts[len(texts)-1])
	}
}

// pmPost runs handleChiefPrimaryModel with form.
func (f *pmFixture) pmPost(t *testing.T, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, ui.ChiefPrimaryModelPath(rollChiefID), strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", strconv.Itoa(rollChiefID))
	r = r.WithContext(f.ownerCtx())
	w := httptest.NewRecorder()
	f.s.handleChiefPrimaryModel(w, r)
	return w
}

// TestThePrimaryModelPickIsCheckedStoredAndStartsAFreshPrimary: the route
// takes the "+" menu's fields, checks them with the one model predicate
// (sideChatModel → runtimeSessionModel), stores the choice and starts a fresh
// primary on it; a refused pick stores nothing and switches nothing; a pick
// the primary is already on switches nothing; Default clears.
func TestThePrimaryModelPickIsCheckedStoredAndStartsAFreshPrimary(t *testing.T) {
	f := newPMFixture(t, 150_000)
	for _, bad := range []url.Values{
		{"model": {"not a model!"}},
		{"runtime": {agents.SessionRuntimeOpencode}, "model": {"openai/no-such-model"}},
		{"runtime": {"legacy"}, "model": {"opus"}},
	} {
		if w := f.pmPost(t, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%v: %d %s, want 400", bad, w.Code, w.Body)
		}
	}
	if f.pa.choice().Set() || len(f.pa.opened()) != 0 {
		t.Fatalf("a refused pick stored %+v / switched %v", f.pa.choice(), f.pa.opened())
	}
	w := f.pmPost(t, url.Values{"runtime": {agents.SessionRuntimeOpencode}, "model": {"openai/gpt-6-luna"}})
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") == "" {
		t.Fatalf("luna: %d %s", w.Code, w.Body)
	}
	f.waitHold(t)
	if got := f.pa.choice(); got != (agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}) {
		t.Errorf("stored %+v, want luna in its stored form", got)
	}
	if got := f.pa.opened(); len(got) != 1 || got[0] != [2]string{agents.SessionRuntimeOpencode, pmLuna} {
		t.Fatalf("opened %v, want a fresh primary on luna", got)
	}
	// The same pick again: already there, nothing switched.
	if w := f.pmPost(t, url.Values{"runtime": {agents.SessionRuntimeOpencode}, "model": {pmLuna}}); w.Code != http.StatusOK {
		t.Fatalf("repeat: %d %s", w.Code, w.Body)
	}
	if n := len(f.pa.opened()); n != 1 {
		t.Errorf("a pick the primary is already on switched it (%d fresh primaries)", n)
	}
	// Default: cleared, and a fresh primary on the default.
	if w := f.pmPost(t, url.Values{}); w.Code != http.StatusOK {
		t.Fatalf("default: %d %s", w.Code, w.Body)
	}
	f.waitHold(t)
	if f.pa.choice().Set() {
		t.Errorf("Default left %+v stored", f.pa.choice())
	}
	if got := f.pa.opened(); len(got) != 2 || got[1] != [2]string{agents.SessionRuntimeClaudeCode, ""} {
		t.Fatalf("opened %v, want the default second", got)
	}
}

// TestAnOpenRouterPickOnASpentDayIsStoredWithoutASwitch: picking an OpenRouter
// model while the day's budget is spent stores the choice but starts no fresh
// primary (it would open on the default the primary is already on); the
// sweep moves it once the day has room.
// 🔴 A CODEX PICK IS REFUSED, though a side chat may have it: the primary takes every
// message, and Codex in a container is billed by use.
func TestThePrimaryIsNeverPutOnCodex(t *testing.T) {
	f := newPMFixture(t, 0, 0)
	f.s.codex = &codexContainers{}
	was, opened := f.pa.choice(), len(f.pa.opened())
	w := f.pmPost(t, url.Values{"runtime": {agents.SessionRuntimeCodex}, "model": {"gpt-6.2-sol"}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cannot be the primary chat") {
		t.Errorf("answered %d %s", w.Code, w.Body)
	}
	if f.pa.choice() != was || len(f.pa.opened()) != opened {
		t.Errorf("stored %+v, opened %v", f.pa.choice(), f.pa.opened())
	}
}

func TestAnOpenRouterPickOnASpentDayIsStoredWithoutASwitch(t *testing.T) {
	f := newPMFixture(t, 150_000, 25)
	f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "")
	if w := f.pmPost(t, url.Values{"runtime": {agents.SessionRuntimeOpencode}, "model": {pmLuna}}); w.Code != http.StatusOK {
		t.Fatalf("luna on a spent day: %d %s", w.Code, w.Body)
	}
	if got := f.pa.choice(); got != (agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}) {
		t.Errorf("stored %+v, want luna", got)
	}
	if got := f.pa.opened(); len(got) != 0 {
		t.Errorf("a fresh primary was started (%v) though it would open on the default it is on", got)
	}
}

// TestThePrimaryModelPickIsTheOneWriterOfTheChoice: "Make primary" on an
// OpenRouter chat is refused (400, pointing at Primary model) with nothing
// moved and nothing stored; on a Claude chat it moves the primary and CLEARS
// a stored choice, so the rollover does not pull the primary back.
func TestThePrimaryModelPickIsTheOneWriterOfTheChoice(t *testing.T) {
	f := newPMFixture(t, 150_000)
	before := f.ag.primary()
	side := f.pa.addChat(901, agents.SessionRuntimeOpencode, pmLuna)
	post := func(sid int64) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/agents/x/sessions/y/default", nil)
		r.SetPathValue("id", strconv.Itoa(rollChiefID))
		r.SetPathValue("sid", strconv.FormatInt(sid, 10))
		r = r.WithContext(f.ownerCtx())
		w := httptest.NewRecorder()
		f.s.handleAgentSessionDefault(w, r)
		return w
	}
	w := post(side.ID)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "choose Primary model") {
		t.Fatalf("make primary on an OpenRouter chat: %d %s, want 400 pointing at Primary model", w.Code, w.Body)
	}
	if f.ag.primary().ID != before.ID || f.pa.choice().Set() {
		t.Fatalf("a refused Make primary moved the primary (%d) or stored %+v", f.ag.primary().ID, f.pa.choice())
	}
	f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	claude := f.pa.addChat(902, agents.SessionRuntimeClaudeCode, "sonnet")
	if w := post(claude.ID); w.Code != http.StatusOK {
		t.Fatalf("make primary: %d %s", w.Code, w.Body)
	}
	if f.ag.primary().ID != claude.ID {
		t.Fatalf("the primary is %d, want %d", f.ag.primary().ID, claude.ID)
	}
	if f.pa.choice().Set() {
		t.Fatalf("a Claude chat made primary left %+v stored", f.pa.choice())
	}
}

// TestAnOpencodePrimaryTurnIsPinned: a turn of the PRIMARY on opencode
// carries agents.HeaderOCPinned (ccd keeps its lane, as a Claude Code
// primary's is kept); a side chat on opencode does not, and a check route
// never does.
func TestAnOpencodePrimaryTurnIsPinned(t *testing.T) {
	a := agents.Agent{ID: rollChiefID, Name: "brisk-heron", Kind: agents.KindClaudeCode}
	route := func(sess agents.ChatSession, check bool) http.Header {
		r, ok := agents.TurnRouteFrom(withRoute(context.Background(), a, sess, check))
		if !ok {
			t.Fatalf("no route for %+v", sess)
		}
		return r.Header
	}
	primary := agents.ChatSession{SessionKey: "p", Runtime: agents.SessionRuntimeOpencode, Model: pmLuna, IsDefault: true}
	if h := route(primary, false); h.Get(agents.HeaderOCPinned) != "1" || h.Get(agents.HeaderOCSession) != "p" {
		t.Errorf("the opencode primary's route: %v, want pinned", h)
	}
	side := agents.ChatSession{SessionKey: "s", Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	if h := route(side, false); h.Get(agents.HeaderOCPinned) != "" {
		t.Errorf("a side chat's route is pinned: %v", h)
	}
	if h := route(primary, true); h.Get(agents.HeaderOCPinned) != "" {
		t.Errorf("a check's route is pinned: %v", h)
	}
}

// TestATypedLineToASpentOpenRouterPrimaryMovesIt: the owner's own line (the
// chat door, runUserTurn) to the OpenRouter primary whose day is spent is not
// answered with the budget card — which would leave every delivery on a chat
// that cannot answer — but moves the primary to Claude, says so, and carries
// the line there. A side chat on OpenRouter still gets the card.
func TestATypedLineToASpentOpenRouterPrimaryMovesIt(t *testing.T) {
	f := newPMFixture(t, 150_000, 25)
	f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
	got, err := f.s.runUserTurn(f.ownerCtx(), f.ag.chief, old, "what is in flight?", nil)
	if err == nil || !strings.Contains(err.Error(), "moved it to Claude") {
		t.Fatalf("err %v (parts %+v), want the move said", err, got)
	}
	f.waitHold(t)
	fresh := f.ag.primary()
	if fresh.ID == old.ID || fresh.Runtime != agents.SessionRuntimeClaudeCode {
		t.Fatalf("the primary is %+v, want moved to Claude", fresh)
	}
	if keys, texts := f.gw.turns(); len(keys) != 1 || keys[0] != fresh.SessionKey || !strings.Contains(texts[0], "what is in flight?") {
		t.Fatalf("turns %q %q, want the typed line carried to the Claude primary", keys, texts)
	}
	side := f.pa.addChat(903, agents.SessionRuntimeOpencode, pmLuna)
	parts, err := f.s.runUserTurn(f.ownerCtx(), f.ag.chief, side, "hi", nil)
	if err != nil || len(parts) != 1 || parts[0].Kind != ui.ChatKindSpendCap {
		t.Fatalf("a spent side chat: %+v %v, want the budget card", parts, err)
	}
}

// doorRefuses makes the fixture's runtime, on a turn of session key, reach the
// spend door as a real one does: admitted requests first (admitFirst of them),
// then one of bodyBytes the door's budget refuses — recorded exactly as
// chiefSessionLedger.Admit records a PRIMARY's — and the turn fails as ccd
// fails it.
func (f *pmFixture) doorRefuses(key string, sessionID int64, admitFirst, bodyBytes int) {
	cs := f.s.chiefSessions
	f.gw.mu.Lock()
	f.gw.fail[key] = errors.New("responses HTTP 502: the opencode turn failed: muster llm proxy: today's cap")
	f.gw.mu.Unlock()
	f.gw.onTurn = func(k string) {
		if k != key {
			return
		}
		now := cs.now()
		for i := 0; i < admitFirst; i++ {
			cs.recordPrimaryDoor(rollChiefID, sessionID, llmproxy.Day(now), 40<<10, "", now)
		}
		cs.recordPrimaryDoor(rollChiefID, sessionID, llmproxy.Day(now), bodyBytes, "your chief's OpenRouter sessions have spent ...", cs.now())
	}
}

// TestADoorRefusalJustUnderTheCapMovesThePrimary — PR #1420 round 1 F1: at
// $19.90 of a $20 day, the pre-turn estimate still admits (the floor body fits
// the room), and the door refuses the primary's real 200 KB request. That
// turn reached no model, so it is answered NOT SENT (queued again) and the
// primary moves to Claude; the queued delivery then lands there. Before the
// fix the turn failed as a turn — settled, never delivered — and the primary
// stayed on OpenRouter, refusing every delivery until 00:00 UTC.
func TestADoorRefusalJustUnderTheCapMovesThePrimary(t *testing.T) {
	f := newPMFixture(t, 150_000, 19.90)
	f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
	f.doorRefuses(old.SessionKey, old.ID, 0, 200<<10)
	_, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, old.SessionKey, "[plugin mail]", nil)
	if agentgateway.Unsent(err) != agentgateway.UnsentNotReady {
		t.Fatalf("the refused turn: %v, want NOT SENT (queued again)", err)
	}
	f.waitHold(t)
	fresh := f.ag.primary()
	if fresh.ID == old.ID || fresh.Runtime != agents.SessionRuntimeClaudeCode {
		t.Fatalf("the primary is %+v, want moved to Claude", fresh)
	}
	if _, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, fresh.SessionKey, "[plugin mail]", nil); err != nil {
		t.Fatalf("the redelivery to the Claude primary: %v", err)
	}
}

// TestADoorRefusalAfterAnAdmittedRequestKeepsTheTurnsError: the door admitted
// a request of the turn before refusing one — the turn may have acted — so
// its own error stands (not sent again), and the primary moves for the next
// delivery, which the pre-turn check (the door's recorded refusal) answers.
func TestADoorRefusalAfterAnAdmittedRequestKeepsTheTurnsError(t *testing.T) {
	f := newPMFixture(t, 150_000, 19.90)
	f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
	f.doorRefuses(old.SessionKey, old.ID, 1, 200<<10)
	_, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, old.SessionKey, "[plugin mail]", nil)
	if err == nil || agentgateway.Unsent(err) != "" {
		t.Fatalf("err %v, want the turn's own failure", err)
	}
	f.waitHold(t)
	if p := f.ag.primary(); p.ID == old.ID || p.Runtime != agents.SessionRuntimeClaudeCode {
		t.Fatalf("the primary is %+v, want moved to Claude", p)
	}
}

// TestThePreTurnCheckPricesTheSessionsRealRequest: with the door having seen
// a 200 KB request of the primary today (admitted), $19.90 of $20 leaves no
// room for the next one at the door's own arithmetic, so the pre-turn check
// refuses; with a 40 KB request seen, the floor (128 KiB) still fits and the
// turn goes on.
func TestThePreTurnCheckPricesTheSessionsRealRequest(t *testing.T) {
	for _, c := range []struct {
		name   string
		body   int
		refuse bool
	}{{"200 KB seen", 200 << 10, true}, {"40 KB seen: the floor", 40 << 10, false}} {
		t.Run(c.name, func(t *testing.T) {
			f := newPMFixture(t, 150_000, 19.90)
			p := agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
			f.pa.pm = p
			old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
			now := time.Now()
			f.s.chiefSessions.recordPrimaryDoor(rollChiefID, old.ID, llmproxy.Day(now), c.body, "", now)
			why := f.s.openRouterPrimaryUnserved(f.ownerCtx(), f.ag.chief, p, old.ID)
			if (why != "") != c.refuse {
				t.Fatalf("unserved = %q, want refused %v", why, c.refuse)
			}
		})
	}
}

// TestTheMoveBackIsPricedAtTheChiefsRealRequests — round 2 Y3: the rollover's
// move back (a primary not opened yet, session 0) is priced at the largest
// request this chief's primaries sent today, never below the 128 KiB floor —
// not a whole context window. At $19.80 of $20 with no large request seen it
// moves back (room for a fresh chat's requests); with a 400 KB request seen
// today it stays (the next real request would be refused); at $19.95 the
// floor alone does not fit, and it stays.
func TestTheMoveBackIsPricedAtTheChiefsRealRequests(t *testing.T) {
	luna := agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	for _, c := range []struct {
		name  string
		spent float64
		seen  int
		back  bool
	}{
		{"$19.80, nothing large seen: back", 19.80, 0, true},
		{"$19.80, a 400 KB request seen today: stays", 19.80, 400 << 10, false},
		{"$19.95, the floor does not fit: stays", 19.95, 0, false},
		{"$5: back", 5, 400 << 10, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPMFixture(t, 150_000, c.spent)
			f.pa.pm = luna
			f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "")
			if c.seen > 0 {
				now := time.Now()
				f.s.chiefSessions.recordPrimaryDoor(rollChiefID, 9999, llmproxy.Day(now), c.seen, "", now)
			}
			n := f.pass(t)
			if (n == 1) != c.back {
				t.Errorf("switched %d (%v), want back %v", n, f.pa.opened(), c.back)
			}
		})
	}
}

// TestARecordedRefusalWinsOverAnEstimateThatFits — round 2 Y1: the door
// refused a small (10 KB) request of the primary today; at $19.90 the estimate
// (the 128 KiB floor) fits the room, but the door's own refusal is the
// answer: unserved. The control: the same request admitted, served.
func TestARecordedRefusalWinsOverAnEstimateThatFits(t *testing.T) {
	for _, c := range []struct {
		name    string
		refusal string
		want    bool
	}{{"refused", "cap", true}, {"control: admitted", "", false}} {
		t.Run(c.name, func(t *testing.T) {
			f := newPMFixture(t, 150_000, 19.90)
			p := agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
			f.pa.pm = p
			old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
			now := time.Now()
			f.s.chiefSessions.recordPrimaryDoor(rollChiefID, old.ID, llmproxy.Day(now), 10<<10, c.refusal, now)
			if why := f.s.openRouterPrimaryUnserved(f.ownerCtx(), f.ag.chief, p, old.ID); (why != "") != c.want {
				t.Fatalf("unserved = %q, want refused %v", why, c.want)
			}
		})
	}
}

// TestARequeuedTurnIsNotRecordedAsFailed — round 2 Y2: a turn the door refused
// before admitting any request is re-queued, so the chief's usage recorder
// records no turn for it and the outcome tracker does not count it as a
// failure; the control (the door admitted one request first, the turn kept its
// error) is recorded.
func TestARequeuedTurnIsNotRecordedAsFailed(t *testing.T) {
	turnsOf := func(f *pmFixture, sid int64) int {
		f.usage.mu.Lock()
		defer f.usage.mu.Unlock()
		n := 0
		for _, tr := range f.usage.turns {
			if tr.SessionID == sid {
				n++
			}
		}
		return n
	}
	for _, c := range []struct {
		name       string
		admitFirst int
		recorded   int
	}{{"re-queued: not recorded", 0, 0}, {"control: cut after an admitted request", 1, 1}} {
		t.Run(c.name, func(t *testing.T) {
			f := newPMFixture(t, 150_000, 19.90)
			f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
			old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
			f.doorRefuses(old.SessionKey, old.ID, c.admitFirst, 200<<10)
			_, err := f.s.chatTurn(f.ownerCtx(), f.ag.chief, old.SessionKey, "[plugin mail]", nil)
			f.waitHold(t)
			if n := turnsOf(f, old.ID); n != c.recorded {
				t.Errorf("usage rows for the turn: %d, want %d (err %v)", n, c.recorded, err)
			}
			if _, counts := turnFailureCounts(context.Background(), err); counts != (c.admitFirst > 0) {
				t.Errorf("counted as a failed turn: %v (err %v)", counts, err)
			}
		})
	}
}

// TestAPickThatCannotLandSaysWhy — round 2 Y3: an OpenRouter pick on a day
// whose budget cannot pay for one request of the primary keeps the Claude
// primary, saves the choice, and says so in that chat in plain words; under a
// per-chat limit smaller than one request it says that limit is the reason
// (a setting, not the day).
func TestAPickThatCannotLandSaysWhy(t *testing.T) {
	for _, c := range []struct {
		name       string
		spent      float64
		sessionUSD float64
		want       string
	}{
		{"the day", 19.97, 0, "today's OpenRouter budget has $0.03 left"},
		{"a per-chat limit", 0, 0.05, "each OpenRouter chat may spend at most $0.05"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPMFixture(t, 150_000, c.spent)
			f.s.chiefSessions.sessionUSD = c.sessionUSD
			cur := f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "")
			if w := f.pmPost(t, url.Values{"runtime": {agents.SessionRuntimeOpencode}, "model": {pmLuna}}); w.Code != http.StatusOK {
				t.Fatalf("pick: %d %s", w.Code, w.Body)
			}
			if len(f.pa.opened()) != 0 || f.ag.primary().ID != cur.ID {
				t.Fatalf("the primary moved (%v)", f.pa.opened())
			}
			if f.pa.choice().Model != pmLuna {
				t.Errorf("the choice was not saved: %+v", f.pa.choice())
			}
			msgs, _ := f.pa.ListRecentChatMessages(context.Background(), cur.ID, 20)
			var note string
			for _, m := range msgs {
				if m.Kind == ui.ChatKindAccountMoved {
					note = m.Content
				}
			}
			if !strings.HasPrefix(note, "Your chief's primary chat stays on Claude for now: ") || !strings.Contains(note, c.want) {
				t.Fatalf("the chat's note is %q, want the plain reason %q", note, c.want)
			}
		})
	}
}

// TestARefusedSwitchWithAnUnreadableChoiceDoesNotClearIt — G3: when the
// previous choice could not be read, a refused switch does not "put back" a
// zero choice over the one just stored.
func TestARefusedSwitchWithAnUnreadableChoiceDoesNotClearIt(t *testing.T) {
	f := newPMFixture(t, 150_000)
	f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "opus") // not on the default: the pick tries to switch
	f.pa.readErr = errors.New("connection reset")
	f.s.freshPrimaries.Store(int64(rollChiefID), struct{}{})
	defer f.s.freshPrimaries.Delete(int64(rollChiefID))
	if w := f.pmPost(t, url.Values{"model": {"haiku"}}); w.Code != http.StatusConflict {
		t.Fatalf("a pick during another fresh primary: %d %s, want 409", w.Code, w.Body)
	}
	if got := f.pa.choice(); got != (agents.PrimaryModel{Runtime: agents.SessionRuntimeClaudeCode, Model: "haiku"}) {
		t.Fatalf("the choice is %+v; a rollback with an unreadable previous choice must not clear it", got)
	}
}

// TestMusterChiefAskMeetsTheSameCheck — round 1 F2: `muster chief ask`'s turn
// (gatewayTurn, not chatTurn) to an OpenRouter primary whose day is spent is
// refused NOT SENT and moves the primary, as every chat door's.
func TestMusterChiefAskMeetsTheSameCheck(t *testing.T) {
	f := newPMFixture(t, 150_000, 25)
	f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
	_, err := f.s.gatewayTurn(f.ownerCtx(), f.ag.chief, old.SessionKey, "what is in flight?", authz.ViaAgentMessage)
	if agentgateway.Unsent(err) != agentgateway.UnsentNotReady {
		t.Fatalf("chief ask: %v, want NOT SENT", err)
	}
	f.waitHold(t)
	if p := f.ag.primary(); p.ID == old.ID || p.Runtime != agents.SessionRuntimeClaudeCode {
		t.Fatalf("the primary is %+v, want moved to Claude", p)
	}
}

// TestARequeuedRowIsNotCarriedTwice — round 1 F3: a route's note is stored in
// the primary before its turn, and removed and delivered again when the turn
// is not sent. The fall back's carry leaves THAT row out (it arrives again on
// its own) and carries the rest; a typed line, which is not delivered again,
// is carried (TestATypedLineToASpentOpenRouterPrimaryMovesIt).
func TestARequeuedRowIsNotCarriedTwice(t *testing.T) {
	f := newPMFixture(t, 150_000, 25)
	f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: pmLuna}
	old := f.pa.setPrimary(agents.SessionRuntimeOpencode, pmLuna)
	_, _ = f.pa.AddChatMessage(context.Background(), agents.ChatMessage{SessionID: old.ID, Role: "user", Content: "earlier: deploy the fix"})
	row, _ := f.pa.AddChatMessage(context.Background(), agents.ChatMessage{SessionID: old.ID, Role: "user", Content: "[route note]"})
	ctx := withTurnRowRequeued(withTurnInput(f.ownerCtx(), row.ID))
	if _, err := f.s.chatTurn(ctx, f.ag.chief, old.SessionKey, "[route note]", nil); agentgateway.Unsent(err) == "" {
		t.Fatalf("err %v, want not sent", err)
	}
	f.waitHold(t)
	keys, texts := f.gw.turns()
	if len(keys) != 1 || !strings.Contains(texts[0], "earlier: deploy the fix") || strings.Contains(texts[0], "[route note]") {
		t.Fatalf("the carry %q, want the earlier line and not the route's own row", texts)
	}
}

// TestTheMoveBackComparesTheModelToo — round 1 F6: a Claude-model choice
// (sonnet) and a primary on the same runtime with the default model: the
// sweep moves it onto sonnet.
func TestTheMoveBackComparesTheModelToo(t *testing.T) {
	f := newPMFixture(t, 150_000)
	f.pa.pm = agents.PrimaryModel{Runtime: agents.SessionRuntimeClaudeCode, Model: "sonnet"}
	f.pa.setPrimary(agents.SessionRuntimeClaudeCode, "")
	if n := f.pass(t); n != 1 {
		t.Fatalf("the pass switched %d primaries, want 1", n)
	}
	if got := f.pa.opened(); len(got) != 1 || got[0] != [2]string{agents.SessionRuntimeClaudeCode, "sonnet"} {
		t.Fatalf("opened %v, want sonnet", got)
	}
}

// TestARefusedSwitchLeavesTheChoiceAsItWas — round 1 F7: a pick whose fresh
// primary is refused (409: another one under way) puts the previous choice
// back.
func TestARefusedSwitchLeavesTheChoiceAsItWas(t *testing.T) {
	f := newPMFixture(t, 150_000)
	prev := agents.PrimaryModel{Runtime: agents.SessionRuntimeClaudeCode, Model: "opus"}
	f.pa.pm = prev
	f.s.freshPrimaries.Store(int64(rollChiefID), struct{}{})
	defer f.s.freshPrimaries.Delete(int64(rollChiefID))
	if w := f.pmPost(t, url.Values{"model": {"haiku"}}); w.Code != http.StatusConflict {
		t.Fatalf("a pick during another fresh primary: %d %s, want 409", w.Code, w.Body)
	}
	if got := f.pa.choice(); got != prev {
		t.Fatalf("the choice is %+v after a refused switch, want %+v", got, prev)
	}
}
