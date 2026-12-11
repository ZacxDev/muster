package mirror_test

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// THE ARC READ over the wire (cairnarc.go): a REAL muster-mirror, its Cairn
// client faked at the runner seam, answering a real Service — bound to the
// host's owner, to the session the window runs now, and never asked of a host
// that does not advertise it.

const arcWireSID = "0b1e5c2a-7777-4a4a-8b8b-00000000bb02"

// arcWireRunner answers the memberships read with one member-of arc and
// records that it ran.
func arcWireRunner(ran *atomic.Int32) mirrorhost.CairnRunner {
	return func(_ context.Context, _ string, args []string) ([]byte, int, error) {
		ran.Add(1)
		if args[0] != "arc-memberships" {
			return nil, 3, nil
		}
		return []byte(`{"status":"member-of","arcs":[{"home":"alpha","slug":"wire-arc","status":"open","role":"originated",` +
			`"summary":{"committed_at":"2000-01-02T00:00:00Z","commit":"abc1234","state_now":["it works"],"state_now_count":1,` +
			`"next_steps":["ship it"],"next_steps_count":1}}]}`), 0, nil
	}
}

func connectArc(t *testing.T, r *rig, host, token string, b mirrorhost.Backend, cr *mirrorhost.CairnReader) {
	t.Helper()
	c, err := mirrorhost.New(mirrorhost.Config{URL: r.srv.URL, Token: token, Host: host, Backend: b, Interactive: true,
		AllowHTTP: true, Refresh: 30 * time.Millisecond, Logger: log.New(io.Discard, "", 0), Cairn: cr})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = c.RunOnce(ctx) }()
	t.Cleanup(cancel)
}

func arcBackend(gen string) cwdBackend {
	b := newClaudeBackend("main")
	b.setPane("main", mirrorhost.ClaudePane{Pane: "%3", PID: 42, Transcript: "/nonexistent/t.jsonl", Gen: gen})
	// A directory that exists: the host checks the cwd before it runs anything.
	return cwdBackend{b, os.TempDir()}
}

// TestARealHostAnswersItsSessionsArcToItsOwnerOnly: the owner's read of the
// session its window runs is found; another owner's view of the same host is
// ErrHostOffline and asks nothing; a session id the window does not run now
// is the host's own not-visible, with nothing run.
func TestARealHostAnswersItsSessionsArcToItsOwnerOnly(t *testing.T) {
	r := newRig(t)
	var ran atomic.Int32
	tok, _ := r.store.mint(t, 1, "arc")
	connectArc(t, r, "arc", tok, arcBackend(arcWireSID), &mirrorhost.CairnReader{On: true, Run: arcWireRunner(&ran),
		LookPath: func(n string) (string, error) { return "/opt/" + n, nil }})
	r.online(t, 1, "arc", "main")

	a, err := r.svc.CairnArc(asUser(1), "arc", "main", "", arcWireSID)
	if err != nil || a.Status != mirror.CairnFound || len(a.Arcs) != 1 || a.Arcs[0].Slug != "wire-arc" ||
		a.Arcs[0].Date != "2000-01-02T00:00:00Z" || a.ReadAt == 0 {
		t.Fatalf("owner's read: %v %+v", err, a)
	}
	if ran.Load() != 1 {
		t.Fatalf("the client ran %d times, want 1", ran.Load())
	}
	if _, err := r.svc.CairnArc(asUser(2), "arc", "main", "", arcWireSID); !errors.Is(err, mirror.ErrHostOffline) {
		t.Fatalf("another owner: %v, want ErrHostOffline", err)
	}
	a, err = r.svc.CairnArc(asUser(1), "arc", "main", "", "0b1e5c2a-7777-4a4a-8b8b-00000000cc03")
	if err != nil || a.Status != mirror.CairnNotVisible {
		t.Fatalf("a session the window does not run: %v %+v", err, a)
	}
	if ran.Load() != 1 {
		t.Fatalf("the client ran %d times after the refusals, want 1", ran.Load())
	}
}

// TestAHostWithTheReadOffSaysSo: a current host without -cairn answers
// cairn-disabled (it advertises the read), and runs nothing.
func TestAHostWithTheReadOffSaysSo(t *testing.T) {
	r := newRig(t)
	var ran atomic.Int32
	tok, _ := r.store.mint(t, 1, "off")
	connectArc(t, r, "off", tok, arcBackend(arcWireSID), &mirrorhost.CairnReader{On: false, Run: arcWireRunner(&ran)})
	r.online(t, 1, "off", "main")
	a, err := r.svc.CairnArc(asUser(1), "off", "main", "", arcWireSID)
	if err != nil || a.Status != mirror.CairnDisabled || ran.Load() != 0 {
		t.Fatalf("off host: %v %+v ran=%d", err, a, ran.Load())
	}
}

// TestAnOlderHostIsNeverAskedForAnArc: a host whose hello does not advertise
// the read is refused with ErrCairnUnsupported and SENT NOTHING; the positive
// control, the same raw host advertising it, IS sent a request.
func TestAnOlderHostIsNeverAskedForAnArc(t *testing.T) {
	r := newRig(t)
	for _, advertise := range []bool{false, true} {
		host := map[bool]string{false: "arcold", true: "arcnew"}[advertise]
		tok, _ := r.store.mint(t, 1, host)
		hl := hello(host, true, "main")
		hl.Claude = []string{"main"}
		hl.CairnReport = advertise
		raw, err := r.rawConnect(t, tok, hl)
		if err != nil {
			t.Fatal(err)
		}
		r.online(t, 1, host, "main")
		ctx, cancel := context.WithTimeout(asUser(1), 300*time.Millisecond)
		_, err = r.svc.CairnArc(ctx, host, "main", "", arcWireSID)
		cancel()
		asked := false
		raw.mu.Lock()
		for _, m := range raw.text {
			if m.Type == mirror.TypeCairnArc && m.Gen == arcWireSID {
				asked = true
			}
		}
		raw.mu.Unlock()
		if advertise != asked {
			t.Fatalf("advertise=%v: asked=%v (err %v)", advertise, asked, err)
		}
		if !advertise && !errors.Is(err, mirror.ErrCairnUnsupported) {
			t.Fatalf("an older raw host: %v, want ErrCairnUnsupported", err)
		}
	}
}

// TestNormalizeCairnArcKeepsWhatTheWireMayCarry: an unknown status is an
// error; a bad key, a bad date and a control character are dropped; a found
// answer naming no arc is not found; a recent list is kept for no-arc only
// and dropped when its listing failed.
func TestNormalizeCairnArcKeepsWhatTheWireMayCarry(t *testing.T) {
	if got := mirror.NormalizeCairnArc(mirror.CairnArc{Status: "fine"}); got.Status != mirror.CairnError {
		t.Fatalf("unknown status: %+v", got)
	}
	if got := mirror.NormalizeCairnArc(mirror.CairnArc{Status: mirror.CairnFound}); got.Status != mirror.CairnError {
		t.Fatalf("found with no arc: %+v", got)
	}
	got := mirror.NormalizeCairnArc(mirror.CairnArc{Status: mirror.CairnFound, Recent: []mirror.CairnArcItem{{Home: "a", Slug: "b"}},
		Arcs: []mirror.CairnArcItem{
			{Home: "bad/home", Slug: "x"},
			{Home: "ok", Slug: "kept", StateNow: []string{"line\x1b[31m‮one\nnext"}, Date: "yesterday", DateSource: mirror.CairnDateSummaryCommit},
		}})
	if len(got.Arcs) != 1 || got.Arcs[0].Slug != "kept" || got.Arcs[0].StateNow[0] != "line [31m one next" ||
		got.Arcs[0].Date != "" || got.Recent != nil {
		t.Fatalf("normalised: %+v", got)
	}
	nr := mirror.NormalizeCairnArc(mirror.CairnArc{Status: mirror.CairnNoArc, RecentStatus: mirror.CairnUnreachable,
		Recent: []mirror.CairnArcItem{{Home: "a", Slug: "b"}}})
	if nr.Recent != nil || nr.RecentStatus != mirror.CairnUnreachable {
		t.Fatalf("a failed listing kept its arcs: %+v", nr)
	}
}
