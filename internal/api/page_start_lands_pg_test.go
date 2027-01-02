package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/pages"
)

// WHAT THE OWNER READ ABOUT THE FINISHED WORK IS WHAT HOLDS (page_start.go):
// beside a brief the page says that the merge is theirs, or that the Lander can
// land the work without asking again. The Approve carries which one was read,
// and starts nothing once the other is true.

// operatorStarts is the page-start fixture with its page the operator's own:
// the Lander lands nobody else's work.
func operatorStarts(t *testing.T) *pageStartFixture {
	t.Helper()
	f := newPageStartFixture(t)
	was, as := f.owner, f.asOwner
	f.owner = authz.OperatorUserID
	f.asOwner = authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleAdmin, Via: authz.ViaSession})
	f.hub.mu.Lock()
	f.hub.users[f.owner] = true
	f.hub.mu.Unlock()
	f.id = f.publish(t, startPageBlocks)
	f.signIn(f.owner)
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = f.pool.Exec(sys, `DELETE FROM host_dispatches WHERE owner_id = $1`, f.owner)
		_, _ = f.pool.Exec(sys, `DELETE FROM pages WHERE id = $1`, f.id)
		f.owner, f.asOwner = was, as
	})
	return f
}

// landerServes puts the Lander on repo, "" for off.
func (f *pageStartFixture) landerServes(repo string) {
	f.srv.lander = nil
	if repo != "" {
		f.srv.lander = &landerRuntime{cfg: LanderConfig{Config: lander.Config{Repo: repo}}}
	}
}

var readLands = regexp.MustCompile(`data-muster-lands=\\?"(yes|no)\\?"`)

// drawn is what the page, drawn now, says of its first item, as its script
// sends it back: the value of the decision's lands field.
func (f *pageStartFixture) drawn(t *testing.T) string {
	t.Helper()
	m := readLands.FindStringSubmatch(f.view(t, "/versions/1/content"))
	if m == nil {
		return ""
	}
	return map[string]string{"yes": "true", "no": "false"}[m[1]]
}

func (f *pageStartFixture) pressP1(signedIn time.Time, lands string) *httptest.ResponseRecorder {
	field := ""
	if lands != "" {
		field = `,"lands":` + lands
	}
	return f.save(1, signedIn, `[{"id":"p1","decision":"approve","new":true`+field+`}]`)
}

// TestAnApproveHoldsOnlyWhileWhatWasReadIsTrue: drawn under one rule and pressed
// under the other, in both directions, an Approve is refused in plain words
// before anything is asked, started or recorded, a sign-in to confirm included.
// Drawn again and pressed, it starts, and the agent's rules are the ones read.
func TestAnApproveHoldsOnlyWhileWhatWasReadIsTrue(t *testing.T) {
	for _, c := range []struct {
		name, drawn, pressed string
		lands                bool // true once it is drawn again
	}{
		{"the Lander switched on", "", "acme/widgets", true},
		{"the Lander switched off", "acme/widgets", "", false},
		{"the Lander moved to another repository", "acme/widgets", "acme/other", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := operatorStarts(t)
			t.Cleanup(func() { f.landerServes("") })
			f.landerServes(c.drawn)
			read := f.drawn(t)
			f.landerServes(c.pressed)
			for _, at := range []time.Time{time.Now(), staleStart()} {
				w := f.pressP1(at, read)
				if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), pageStartMoved) || w.Header().Get("X-Muster-Step-Up") != "" {
					t.Fatalf("pressed after it changed: %d %s", w.Code, w.Body)
				}
			}
			if n, r := len(f.m.spawnCalls()), f.recorded(t); n != 0 || len(r) != 0 {
				t.Fatalf("%d agent(s), recorded %+v; want nothing", n, r)
			}
			if w := f.pressP1(time.Now(), f.drawn(t)); w.Code != http.StatusOK {
				t.Fatalf("drawn again and pressed: %d %s", w.Code, w.Body)
			}
			calls := f.m.spawnCalls()
			if len(calls) != 1 || !strings.HasSuffix(calls[0].req.Prompt, pageStartRules(c.lands)) {
				t.Errorf("the agent's rules are not the ones read (lands %v): %+v", c.lands, calls)
			}
			// What the page sent back is not kept.
			rs, err := f.pages.Responses(f.asOwner, f.id, 0, 5)
			if err != nil || len(rs) != 1 || strings.Contains(string(rs[0].Data), "lands") {
				t.Errorf("stored %v %+v", err, rs)
			}
		})
	}
}

// TestAnApproveThatDoesNotSayWhatWasReadIsRefusedTheSame: a page drawn by the
// release before this one sends no such field: the same words, never an error,
// whichever rule holds.
func TestAnApproveThatDoesNotSayWhatWasReadIsRefusedTheSame(t *testing.T) {
	f := operatorStarts(t)
	t.Cleanup(func() { f.landerServes("") })
	for _, repo := range []string{"", "acme/widgets"} {
		f.landerServes(repo)
		if w := f.pressP1(time.Now(), ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), pageStartMoved) {
			t.Errorf("the Lander on %q: %d %s", repo, w.Code, w.Body)
		}
	}
	if n, r := len(f.m.spawnCalls()), f.recorded(t); n != 0 || len(r) != 0 {
		t.Errorf("%d agent(s), recorded %+v; want nothing", n, r)
	}
}

// TestOneItemReadUnderTheOldRuleStartsNone: of two approved in one Save, one
// carries what no longer holds: neither starts.
func TestOneItemReadUnderTheOldRuleStartsNone(t *testing.T) {
	f := operatorStarts(t)
	w := f.save(1, time.Now(), `[{"id":"p1","decision":"approve","new":true,"lands":false},{"id":"p2","decision":"approve","new":true,"lands":true}]`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), pageStartMoved) || len(f.m.spawnCalls()) != 0 || len(f.recorded(t)) != 0 {
		t.Errorf("%d %s, %d agent(s)", w.Code, w.Body, len(f.m.spawnCalls()))
	}
}

// TestOnlyANewApproveSaysWhatWasRead: the field is taken on nothing else.
func TestOnlyANewApproveSaysWhatWasRead(t *testing.T) {
	blocks, _, err := pages.Parse([]byte(startPageBlocks))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{`{"id":"p1","decision":"approve","lands":true}`, `{"id":"p1","decision":"drop","lands":false}`, `{"id":"note","decision":"approve","lands":false}`} {
		if _, err := pages.CheckSubmit(blocks, "work", []byte(`{"decisions":[`+d+`]}`)); err == nil {
			t.Errorf("%s is taken", d)
		}
	}
}
