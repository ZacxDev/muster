package codexspend

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/llmproxy"
	"github.com/ZacxDev/muster/internal/openaiprice"
)

var day = time.Date(2031, 3, 14, 0, 0, 0, 0, time.UTC)

func ask(in, perOut float64) llmproxy.ResponsesAsk {
	return llmproxy.ResponsesAsk{Day: day, Model: "gpt-6.2-sol", InputUSD: in, USDPerOutput: perOut, MaxOutput: 64_000}
}

func TestARequestHoldsTheMostItCanCostOrIsRefused(t *testing.T) {
	for _, c := range []struct {
		name  string
		l     Limits
		s     Spent
		ask   llmproxy.ResponsesAsk
		out   int64
		usd   float64
		words string
	}{
		{"room for all of it", Limits{DailyUSD: 20}, Spent{Day: 5}, ask(0.5, 1e-5), 64_000, 1.14, ""},
		{"a shorter answer when there is less", Limits{DailyUSD: 20}, Spent{Day: 19}, ask(0.5, 1e-5), 50_000, 1, ""},
		{"not one too short to be of use", Limits{DailyUSD: 20}, Spent{Day: 19.49}, ask(0.5, 1e-5), 0, 0, "$0.51 is left of the $20.00 for today, and muster first sets aside the most a message could cost, here $0.53. What it does not use is given back"},
		{"over the day already", Limits{DailyUSD: 20}, Spent{Day: 25}, ask(0.5, 1e-5), 0, 0, "Codex has used $25.00 of the $20.00 it may spend today, so this message was not answered"},
		{"over the chat's own", Limits{DailyUSD: 20, SessionUSD: 2}, Spent{Day: 3, Session: 1.9}, ask(0.5, 1e-5), 0, 0, "$0.10 is left of the $2.00 for this chat"},
		{"the chat's own used up", Limits{DailyUSD: 20, SessionUSD: 2}, Spent{Day: 3, Session: 2}, ask(0.5, 1e-5), 0, 0, "$2.00 of the $2.00 a Codex chat may spend"},
		{"a request with no price", Limits{DailyUSD: 20}, Spent{}, ask(0.5, 0), 0, 0, "not known"},
	} {
		h := c.l.decide(c.s, c.ask)
		if h.MaxOutput < c.out-1 || h.MaxOutput > c.out || math.Abs(h.USD-c.usd) > 1e-4 || !strings.Contains(h.Refusal, c.words) || (h.Refusal == "") != (c.words == "") {
			t.Errorf("%s: %+v", c.name, h)
		}
	}
}

func as(uid int64) context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: authz.RoleMember, Via: authz.ViaAgent})
}

func book(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	dsn := dbtest.DSN(t)
	pool, err := db.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dbtest.OwnerExec(t, dsn, `TRUNCATE codex_llm_requests`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO users (id, role) OVERRIDING SYSTEM VALUE VALUES (2, 'member'), (3, 'member') ON CONFLICT (id) DO NOTHING`)
	return New(pool), pool
}

func TestTheBookCountsWhatIsInFlightAndWhatWasNeverSettled(t *testing.T) {
	s, _ := book(t)
	l := Ledger{Store: s, Limits: Limits{DailyUSD: 20}, AgentID: 7, Session: "agent:a:x"}
	h, err := l.Hold(as(2), ask(0.5, 1e-5))
	if err != nil || h.ID == 0 {
		t.Fatalf("%+v, %v", h, err)
	}
	// Room is what Hold would say, and holds nothing.
	for _, c := range []struct {
		ask     llmproxy.ResponsesAsk
		refused bool
	}{{ask(0.5, 1e-5), false}, {ask(18.85, 1e-5), true}} {
		if why, err := l.Room(as(2), c.ask); err != nil || (why != "") != c.refused {
			t.Errorf("room for $%v: %q %v", c.ask.InputUSD, why, err)
		}
	}
	spent := func(uid int64, session string, d time.Time) Spent {
		t.Helper()
		sp, err := s.Spent(as(uid), session, d)
		if err != nil {
			t.Fatal(err)
		}
		return sp
	}
	if sp := spent(2, "agent:a:x", day); math.Abs(sp.Day-1.14) > 1e-6 || math.Abs(sp.Session-1.14) > 1e-6 {
		t.Errorf("in flight, it counts as %+v", sp)
	}
	if err := l.Settle(as(3), h.ID, llmproxy.ResponsesUsage{}); err == nil {
		t.Error("another owner settled it")
	}
	if err := l.Settle(as(2), h.ID, llmproxy.ResponsesUsage{USD: 0.139, Tokens: openaiprice.Tokens{Input: 100, Output: 9}}); err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(as(2), h.ID, llmproxy.ResponsesUsage{}); err == nil {
		t.Error("it was settled twice")
	}
	if sp := spent(2, "agent:a:x", day); math.Abs(sp.Day-0.139) > 1e-9 {
		t.Errorf("settled, it counts as %+v", sp)
	}
	// Another chat shares the day; the next day shares only the chat; another owner nothing.
	if sp := spent(2, "agent:b:y", day); sp.Session != 0 || sp.Day == 0 {
		t.Errorf("another chat reads %+v", sp)
	}
	if sp := spent(2, "agent:a:x", day.AddDate(0, 0, 1)); sp.Day != 0 || sp.Session == 0 {
		t.Errorf("the next day reads %+v", sp)
	}
	if sp := spent(3, "agent:a:x", day); sp != (Spent{}) {
		t.Errorf("another owner reads %+v", sp)
	}
}

func TestRequestsAtOnceCannotPassTheLimitTogether(t *testing.T) {
	s, _ := book(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	held, usd := 0, 0.0
	for i := range 24 {
		wg.Go(func() {
			l := Ledger{Store: s, Limits: Limits{DailyUSD: 5}, AgentID: 7, Session: "agent:a:" + string(rune('a'+i%5))}
			h, err := l.Hold(as(2), ask(0.36, 1e-5))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			} else if h.Refusal == "" {
				held, usd = held+1, usd+h.USD
			}
		})
	}
	wg.Wait()
	if held < 5 || usd > 5 {
		t.Errorf("%d held $%v of $5", held, usd)
	}
}

func TestTheBookOnlyGrows(t *testing.T) {
	s, pool := book(t)
	l := Ledger{Store: s, Limits: Limits{DailyUSD: 20}, AgentID: 7, Session: "agent:a:x"}
	open, err := l.Hold(as(2), ask(0.5, 1e-5))
	if err != nil {
		t.Fatal(err)
	}
	done, err := l.Hold(as(2), ask(0.5, 1e-5))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(as(2), done.ID, llmproxy.ResponsesUsage{USD: 1}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		sql string
		id  int64
	}{
		{`DELETE FROM codex_llm_requests WHERE id = $1`, done.ID},
		{`DELETE FROM codex_llm_requests WHERE id = $1`, open.ID},
		{`UPDATE codex_llm_requests SET cost_usd = 0 WHERE id = $1`, done.ID},
		{`UPDATE codex_llm_requests SET cost_usd = NULL, settled_at = NULL WHERE id = $1`, done.ID},
		{`UPDATE codex_llm_requests SET held_usd = 0.01 WHERE id = $1`, open.ID},
		{`UPDATE codex_llm_requests SET day = '2031-03-15', cost_usd = 1, settled_at = now() WHERE id = $1`, open.ID},
	} {
		if _, err := pool.Exec(as(2), c.sql, c.id); err == nil || !strings.Contains(err.Error(), "only grows") {
			t.Errorf("%s: %v", c.sql, err)
		}
	}
}
