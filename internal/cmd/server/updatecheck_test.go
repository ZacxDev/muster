package server

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/usageping"
)

// runUpdateCheck builds this binary's update check from env exactly as boot
// does (loadConfig, then buildUpdateChecker) against a fake GitHub, runs it
// with a short first delay for long enough to ask once, and returns how many
// requests the fake received and the release the check kept.
func runUpdateCheck(t *testing.T, env map[string]string) (int32, string) {
	t.Helper()
	var n atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.Redirect(w, r, "/ZacxDev/muster/releases/tag/v0.414.0", http.StatusFound)
	}))
	t.Cleanup(gh.Close)
	env[envUpdateCheckURL] = gh.URL + "/ZacxDev/muster/releases/latest"
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	c := buildUpdateChecker(cfg, log.New(io.Discard, "", 0))
	if c == nil {
		// Nothing to run; give a stray asker the same window to show up.
		time.Sleep(100 * time.Millisecond)
		return n.Load(), ""
	}
	c.FirstDelay, c.Interval = time.Millisecond, time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	deadline := time.Now().Add(3 * time.Second)
	for c.Latest() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-done
	return n.Load(), c.Latest()
}

// TestTheUpdateCheckHonoursItsOffSwitches: unset (the default) and an
// explicit on each ask the fake GitHub EXACTLY once and keep its answer —
// the positive controls; MUSTER_UPDATE_CHECK=off, DO_NOT_TRACK=1 and
// DO_NOT_TRACK beside an explicit on each ask zero times. DO_NOT_TRACK=0 is
// not an opt-out.
func TestTheUpdateCheckHonoursItsOffSwitches(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
		want int32
	}{
		{"default (positive control)", map[string]string{}, 1},
		{"explicit on (positive control)", map[string]string{envUpdateCheck: "on"}, 1},
		{"DO_NOT_TRACK=0 is no opt-out", map[string]string{usageping.DoNotTrackEnv: "0"}, 1},
		{"MUSTER_UPDATE_CHECK=off", map[string]string{envUpdateCheck: "off"}, 0},
		{"DO_NOT_TRACK=1", map[string]string{usageping.DoNotTrackEnv: "1"}, 0},
		{"DO_NOT_TRACK=yes beats an explicit on", map[string]string{envUpdateCheck: "on", usageping.DoNotTrackEnv: "yes"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, latest := runUpdateCheck(t, c.env)
			if got != c.want {
				t.Fatalf("requests to GitHub = %d, want %d", got, c.want)
			}
			if c.want == 1 && latest != "0.414.0" {
				t.Fatalf("the check kept %q, want 0.414.0", latest)
			}
		})
	}
}

// TestTheUpdateCheckIsIndependentOfTheUsagePing: turning the usage ping off
// does not turn the update check off (two switches), and the reverse.
func TestTheUpdateCheckIsIndependentOfTheUsagePing(t *testing.T) {
	if got, _ := runUpdateCheck(t, map[string]string{envUsagePing: "off"}); got != 1 {
		t.Fatalf("with the usage ping off the update check asked %d times, want 1", got)
	}
	cfg, err := loadConfig(func(k string) string { return map[string]string{envUpdateCheck: "off"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.UsagePing.On {
		t.Fatal("MUSTER_UPDATE_CHECK=off turned the usage ping off")
	}
}

func TestUpdateCheckConfigRefusesAMalformedSetting(t *testing.T) {
	for k, v := range map[string]string{envUpdateCheck: "sometimes", envUpdateCheckURL: "ftp://example.com/x"} {
		if _, err := loadConfig(func(n string) string {
			if n == k {
				return v
			}
			return ""
		}); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q booted, or the refusal does not name it: %v", k, v, err)
		}
	}
}

// TestTheBannerAndRegistrySayWhetherTheUpdateCheckRuns: ON naming the host it
// asks and how to turn it off; OFF naming why — and the feature registry
// agrees in each.
func TestTheBannerAndRegistrySayWhetherTheUpdateCheckRuns(t *testing.T) {
	on := renderBannerWithPool(t, config{UpdateCheck: usageping.Decision{On: true}}, api.Extensions{}, nil)
	if !strings.Contains(on, "update check: ON") || !strings.Contains(on, envUpdateCheck+"=off") || !strings.Contains(on, "github.com") {
		t.Errorf("on, the banner does not say ON, where it asks and how to turn it off:\n%s", on)
	}
	if st := updateCheckStatus(config{UpdateCheck: usageping.Decision{On: true}}); st.State != features.On {
		t.Errorf("on, the registry says %v", st)
	}
	for _, why := range []string{envUpdateCheck + "=off", "DO_NOT_TRACK is set"} {
		cfg := config{UpdateCheck: usageping.Decision{Why: why}}
		out := renderBannerWithPool(t, cfg, api.Extensions{}, nil)
		if !strings.Contains(out, "update check: OFF ("+why) || strings.Contains(out, "update check: ON") {
			t.Errorf("%s: the banner does not say OFF and why:\n%s", why, out)
		}
		if st := updateCheckStatus(cfg); st.State != features.Off || !strings.Contains(st.Reason, why) {
			t.Errorf("%s: the registry says %v", why, st)
		}
	}
	// An undecided config (a literal no loadConfig built) is off, never on.
	if updateCheckProblem(config{}) == "" {
		t.Error("an undecided config reads as on")
	}
}
