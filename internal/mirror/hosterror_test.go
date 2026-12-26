package mirror_test

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// TestAHostsErrorReachesTheErrorLogHookWithItsVersions: a REAL muster-mirror
// keeps an error from before it connected (its failed connect), and once the
// hub's welcome says it takes reports, sends it; the hub hands the hook the
// report with the host's name and the hello's muster-mirror and Claude Code
// versions. Red with the welcome's ErrorReport forced false (mutation-checked:
// the host then sends nothing, and the wait times out) — the same path an
// older muster, which never sets it, takes.
func TestAHostsErrorReachesTheErrorLogHookWithItsVersions(t *testing.T) {
	r := newRig(t)
	var mu sync.Mutex
	var got []mirror.HostErrorReport
	var hosts []string
	r.svc.SetHostErrorNotify(func(owner int64, host string, rep mirror.HostErrorReport) {
		mu.Lock()
		defer mu.Unlock()
		if owner == 1 {
			got, hosts = append(got, rep), append(hosts, host)
		}
	})
	tok, _ := r.store.mint(t, 1, "ws")
	b := &fakeBackend{}
	b.set("main")
	c, err := mirrorhost.New(mirrorhost.Config{URL: r.srv.URL, Token: tok, Host: "ws", Backend: b, AllowHTTP: true,
		Refresh: 30 * time.Millisecond, Logger: log.New(io.Discard, "", 0), Version: "v1.2.3",
		ClaudeVersion: func() string { return "2.1.300" }})
	if err != nil {
		t.Fatal(err)
	}
	c.ReportError("tunnel.connect", "mirrorhost.(*Client).Run", errors.New("dial: connection refused"))
	c.ReportError("tunnel.connect", "mirrorhost.(*Client).Run", errors.New("dial: connection refused"))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = c.RunOnce(ctx) }()
	r.online(t, 1, "ws", "main")
	eventually(t, "the kept report reaches the hook", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) > 0
	})
	mu.Lock()
	rep, host := got[0], hosts[0]
	mu.Unlock()
	if rep.Kind != "tunnel.connect" || rep.Message != "dial: connection refused" || rep.Count != 2 || host != "ws" ||
		rep.MirrorVersion != "v1.2.3" || rep.ClaudeVersion != "2.1.300" || rep.Where != "mirrorhost.(*Client).Run" {
		t.Fatalf("the hook got %+v from %q", rep, host)
	}
	if mv, cv := r.svc.HostVersions(1, "ws"); mv != "v1.2.3" || cv != "2.1.300" {
		t.Errorf("HostVersions = %q, %q", mv, cv)
	}
	// The SAME hello field is the host's release in its HostView (Build),
	// what the sidebar's "older muster-mirror" count reads (internal/api
	// updates.go): one field, two readers.
	var build string
	for _, v := range r.svc.Hub().Hosts(1) {
		if v.Host == "ws" {
			build = v.Build
		}
	}
	if build != "v1.2.3" {
		t.Errorf("HostView.Build = %q, want the hello's muster-mirror version v1.2.3", build)
	}
	// A report made while connected is sent at once.
	c.ReportError("paste.failed", "mirrorhost.(*hostSide).paste", errors.New("tmux: paste-buffer failed"))
	eventually(t, "a live report reaches the hook", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) == 2 && got[1].Kind == "paste.failed"
	})
}

// TestCleanHostErrorBoundsAReport: a malformed kind is refused; the message is
// cut, the count clamped, a future time replaced by now.
func TestCleanHostErrorBoundsAReport(t *testing.T) {
	now := time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, ok := mirror.CleanHostError(&mirror.HostErrorReport{Kind: "Not A Kind"}, now); ok {
		t.Error("a malformed kind was taken")
	}
	if _, ok := mirror.CleanHostError(nil, now); ok {
		t.Error("nil was taken")
	}
	r, ok := mirror.CleanHostError(&mirror.HostErrorReport{Kind: "paste.failed", Message: strings.Repeat("é", mirror.MaxHostErrorMessage+3),
		Count: -4, At: now.Add(time.Hour), ClaudeVersion: "two words"}, now)
	if !ok || len([]rune(r.Message)) != mirror.MaxHostErrorMessage || r.Count != 1 || !r.At.Equal(now) || r.ClaudeVersion != "" {
		t.Errorf("cleaned %+v", r)
	}
	// A time older than MaxHostErrorAge is the receive time too; one inside
	// it is kept.
	if r, _ := mirror.CleanHostError(&mirror.HostErrorReport{Kind: "k", At: now.Add(-48 * time.Hour)}, now); !r.At.Equal(now) {
		t.Errorf("an old At kept: %v", r.At)
	}
	if r, _ := mirror.CleanHostError(&mirror.HostErrorReport{Kind: "k", At: now.Add(-time.Hour)}, now); !r.At.Equal(now.Add(-time.Hour)) {
		t.Errorf("a recent At replaced: %v", r.At)
	}
}
