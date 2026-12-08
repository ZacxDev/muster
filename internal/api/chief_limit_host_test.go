package api

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON A MACHINE AT ITS CLAUDE ACCOUNT'S LIMIT (chief_limit_host.go),
// over the host chief's rig (chief_host_test.go). The limit is the HOST's own
// reading of ccd's real transcript fixture (cmd/ccd/testdata/
// turn_rate_limited.jsonl, through mirrorhost.TurnEndOf), whose refused prompt
// is the fixture's own text — pasted here first, as the owner's Send would.
// ---------------------------------------------------------------------------

// The fixture's refused prompt, exactly as its transcript holds it.
const limitFixturePrompt = "para one\n\npara two with \"quotes\" and $HOME"

// Tokens: distinct from every name, so a leak of one is seen wherever it goes.
const (
	tokSouth = "tok-SOUTH-fixture-credential-77"
	tokWest  = "tok-WEST-fixture-credential-88"
)

// fixtureTurnError is the host's reading of the fixture's transcript.
func fixtureTurnError(t *testing.T) *mirror.TurnError {
	t.Helper()
	b, err := os.ReadFile("../../cmd/ccd/testdata/turn_rate_limited.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	e := mirrorhost.TurnEndOf(bytes.NewReader(b), int64(len(b)))
	if e == nil || e.Kind != mirror.TurnErrorLimit || !e.Rejected || e.Prompt != mirror.PromptDigest(limitFixturePrompt) || e.ResetsAt == 0 {
		t.Fatalf("the fixture reads as %+v, want a rejected usage limit of the fixture's prompt with its reset", e)
	}
	return e
}

// chiefSwitchKinds is ChiefAccountSwitch over three accounts.
type chiefSwitchKinds struct {
	limitKinds
	mu     sync.Mutex
	marked []string
	target string
	ok     bool
	tokens map[string]string
}

func (k *chiefSwitchKinds) MarkClaudeLimit(_ context.Context, _ int64, account, detail string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.marked = append(k.marked, account+"|"+detail)
	return nil
}

func (k *chiefSwitchKinds) ClaudeFailoverTarget(context.Context, int64, string) (string, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.target, k.ok, nil
}

func (k *chiefSwitchKinds) ClaudeAccountToken(_ context.Context, _ int64, account string) (string, error) {
	return k.tokens[account], nil
}

func (k *chiefSwitchKinds) set(target string, ok bool) {
	k.mu.Lock()
	k.target, k.ok = target, ok
	k.mu.Unlock()
}

// limitHostRig is the host chief's rig with an account pool, a notice store,
// and (accountReady) a muster-mirror that takes an account.
func limitHostRig(t *testing.T, accountReady bool) (*hostChiefRig, chiefpref.HostChief, *chiefSwitchKinds, *noticeStore) {
	t.Helper()
	r := newHostChiefRig(t)
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady.ChiefAccount = accountReady })
	k := &chiefSwitchKinds{limitKinds: limitKinds{names: []string{"acct-north", "acct-south", "acct-west"}},
		tokens: map[string]string{"acct-south": tokSouth, "acct-west": tokWest}}
	n := &noticeStore{}
	r.s.ext.Kinds, r.s.ext.Attention = k, n
	rec := r.started(t)
	return r, rec, k, n
}

// limited reports rec's window idle after a turn that ended in e.
func limited(r *hostChiefRig, rec chiefpref.HostChief, e *mirror.TurnError) {
	upAndIdle(r, rec)
	r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince + 5, TurnError: e})
}

// spawnsNow is the rig's spawn calls so far.
func (r *hostChiefRig) spawnsNow() []spawnCall {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	return append([]spawnCall(nil), r.m.spawns...)
}

// awaitAccount waits until the host chief's record names account.
func awaitAccount(t *testing.T, r *hostChiefRig, account string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if rec, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner); rec.Account == account {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	rec, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner)
	t.Fatalf("the chief's account is %q, want %q", rec.Account, account)
}

// relaunched waits for the next spawn and returns it.
func relaunched(t *testing.T, r *hostChiefRig) spawnCall {
	t.Helper()
	select {
	case <-r.m.spawned:
	case <-time.After(5 * time.Second):
		t.Fatal("no relaunch reached the host")
	}
	got := r.spawnsNow()
	return got[len(got)-1]
}

// TestAHostChiefAtItsLimitIsRestartedOnTheNextAccount: the reconciler sees the
// window's usage limit, and the host is asked to restart the chief IN PLACE —
// the same spawn, resuming the same conversation — on the next account's
// token, carrying the refused message once; the record moves to that account.
// A second listing of the same limit does nothing; a new limit on the new
// account marks it and moves again, without carrying the message a second
// time.
func TestAHostChiefAtItsLimitIsRestartedOnTheNextAccount(t *testing.T) {
	r, rec, k, _ := limitHostRig(t, true)
	a := r.chiefRow(t)
	upAndIdle(r, rec)
	if err := r.s.hostChiefTurn(chiefHostAs(chiefHostOwner), a, limitFixturePrompt); err != nil {
		t.Fatalf("paste the owner's line: %v", err)
	}
	e := fixtureTurnError(t)
	limited(r, rec, e)
	k.set("acct-south", true)
	before := len(r.spawnsNow())

	r.s.reconcileHostChief(context.Background(), chiefHostOwner)
	got := relaunched(t, r)
	q := got.req
	switch {
	case got.host != rec.Host || got.dispatch != rec.SpawnID:
		t.Fatalf("relaunch sent to %s dispatch %d, want %s %d (the same spawn)", got.host, got.dispatch, rec.Host, rec.SpawnID)
	case !q.Relaunch || q.Resume != rec.Session || !q.Scratch || q.Runtime != mirror.SpawnRuntimeClaude:
		t.Fatalf("request %v, want a scratch claude relaunch resuming %s", q, rec.Session)
	case q.Credential != tokSouth:
		t.Fatalf("the relaunch carries the wrong credential (set: %v)", q.Credential != "")
	case !strings.HasPrefix(q.Prompt, mirror.ChiefSpawnPreface) || !strings.Contains(q.Prompt, limitFixturePrompt):
		t.Fatalf("prompt %q, want the chief preface and the refused message", q.Prompt)
	case !strings.Contains(q.Prompt, "Claude account 2") || strings.Contains(q.Prompt, "acct-"):
		t.Fatalf("prompt %q, want the account by its place, never its name", q.Prompt)
	}
	awaitAccount(t, r, "acct-south")
	if len(k.marked) != 0 {
		t.Fatalf("marked %q: the machine's own login is no pool account", k.marked)
	}
	if strings.Contains(r.logs.String(), tokSouth) || strings.Contains(q.String(), tokSouth) {
		t.Fatal("the token reached a log line or the request's String")
	}

	// The same limit listed again: nothing.
	r.s.reconcileHostChief(context.Background(), chiefHostOwner)
	time.Sleep(50 * time.Millisecond)
	if n := len(r.spawnsNow()); n != before+1 {
		t.Fatalf("%d spawns after the same limit was listed again, want %d", n, before+1)
	}

	// A new limit, now on acct-south: marked with its reset, moved to
	// acct-west, and the message is NOT carried again.
	rec2, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner)
	e2 := *e
	e2.At += 60_000
	limited(r, rec2, &e2)
	k.set("acct-west", true)
	r.s.reconcileHostChief(context.Background(), chiefHostOwner)
	got2 := relaunched(t, r)
	if got2.req.Credential != tokWest || strings.Contains(got2.req.Prompt, limitFixturePrompt) {
		t.Fatalf("second relaunch: credential set %v, prompt %q; want acct-west's and no message carried twice",
			got2.req.Credential == tokWest, got2.req.Prompt)
	}
	if len(k.marked) != 1 || !strings.HasPrefix(k.marked[0], "acct-south|") || !strings.Contains(k.marked[0], "resets ") {
		t.Fatalf("marked %q, want acct-south once with its stated reset", k.marked)
	}
	awaitAccount(t, r, "acct-west")

	// A later chief window on that machine starts on the recorded account.
	if _, err := r.s.startHostChief(r.s.hostDispatchPrincipal(context.Background(), chiefHostOwner), chiefHostOwner, rec.Host); err != nil {
		t.Fatal(err)
	}
	got3 := relaunched(t, r)
	if got3.req.Credential != tokWest || got3.req.Relaunch {
		t.Fatalf("a new chief spawn: credential set %v, relaunch %v; want acct-west's, a fresh spawn", got3.req.Credential == tokWest, got3.req.Relaunch)
	}
}

// TestAHostChiefWithNoAccountLeftTellsItsOwner: every account at its limit —
// no restart, one notice saying when Claude is back.
func TestAHostChiefWithNoAccountLeftTellsItsOwner(t *testing.T) {
	r, rec, k, n := limitHostRig(t, true)
	limited(r, rec, fixtureTurnError(t))
	k.set("", false)
	before := len(r.spawnsNow())
	r.s.reconcileHostChief(context.Background(), chiefHostOwner)
	time.Sleep(50 * time.Millisecond)
	if len(r.spawnsNow()) != before {
		t.Fatal("the chief was restarted with no account to move to")
	}
	if len(n.created) != 1 || !n.created[0].Notice || !strings.Contains(n.created[0].Question, "Claude is back Jan 1, 21:45 UTC") {
		t.Fatalf("notices %+v, want one naming the fixture's reset", n.created)
	}
}

// TestAnOlderMirrorIsNeverSentACredential: a machine whose muster-mirror does
// not take an account (no SpawnReadiness.ChiefAccount) is neither relaunched
// nor sent a token — an older host would ignore both and start the chief on
// its own login — and the notice says to update it.
func TestAnOlderMirrorIsNeverSentACredential(t *testing.T) {
	r, rec, k, n := limitHostRig(t, false)
	limited(r, rec, fixtureTurnError(t))
	k.set("acct-south", true)
	before := len(r.spawnsNow())
	r.s.reconcileHostChief(context.Background(), chiefHostOwner)
	time.Sleep(50 * time.Millisecond)
	if len(r.spawnsNow()) != before {
		t.Fatal("an older muster-mirror was sent a relaunch")
	}
	if len(n.created) != 1 || !strings.Contains(n.created[0].Question, "update it there") {
		t.Fatalf("notices %+v, want one saying to update muster on the machine", n.created)
	}
}
