package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/usageping"
)

// usagePingStub is a collector counting the heartbeats it receives, and the
// last body.
func usagePingStub(t *testing.T) (*httptest.Server, *atomic.Int32, *atomic.Value) {
	t.Helper()
	var n atomic.Int32
	var last atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last.Store(string(b))
		n.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, &n, &last
}

// runUsagePing builds this binary's heartbeat from env exactly as boot does
// (loadConfig, then buildUsagePinger over a store) and, when there is one,
// runs it with no start delay for long enough to send; it returns how many
// requests the stub received and the last body.
func runUsagePing(t *testing.T, env map[string]string, withStore bool) (int32, string) {
	t.Helper()
	srv, n, last := usagePingStub(t)
	env[envUsagePingURL] = srv.URL
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	var store usageping.Store
	if withStore {
		store = &usageping.File{Path: filepath.Join(t.TempDir(), "state.json")}
	}
	p := buildUsagePinger(cfg, store, nil, log.New(io.Discard, "", 0))
	if p != nil {
		p.Delay = func() time.Duration { return time.Millisecond }
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { p.Run(ctx); close(done) }()
		deadline := time.Now().Add(2 * time.Second)
		for n.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		cancel()
		<-done
	} else {
		// Nothing to run; give a stray sender the same window to show up.
		time.Sleep(50 * time.Millisecond)
	}
	s, _ := last.Load().(string)
	return n.Load(), s
}

// TestUsagePingOptOut: MUSTER_USAGE_PING=off and DO_NOT_TRACK=1 each send
// nothing, and so does DO_NOT_TRACK=1 beside an explicit on; unset (the
// default) and an explicit on alone each send one heartbeat — the positive
// controls. No database: nothing.
func TestUsagePingOptOut(t *testing.T) {
	for _, c := range []struct {
		name  string
		env   map[string]string
		store bool
		want  int32
	}{
		{"default (positive control)", map[string]string{}, true, 1},
		{"MUSTER_USAGE_PING=off", map[string]string{envUsagePing: "off"}, true, 0},
		{"DO_NOT_TRACK=1", map[string]string{usageping.DoNotTrackEnv: "1"}, true, 0},
		{"DO_NOT_TRACK=1 beats an explicit on", map[string]string{envUsagePing: "on", usageping.DoNotTrackEnv: "1"}, true, 0},
		{"explicit on (positive control)", map[string]string{envUsagePing: "on"}, true, 1},
		{"no database", map[string]string{}, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := runUsagePing(t, c.env, c.store); got != c.want {
				t.Fatalf("requests = %d, want %d", got, c.want)
			}
		})
	}
}

// TestTheServerHeartbeatIsValidAndBanded: what the server sends decodes to a
// valid server payload, with the compose deploy mode from the variable the
// Compose file sets, and bands of zero with no mirror.
func TestTheServerHeartbeatIsValidAndBanded(t *testing.T) {
	n, body := runUsagePing(t, map[string]string{envUsagePingDeploy: "compose"}, true)
	if n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
	var p usageping.Payload
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	if p.Kind != usageping.KindServer || p.Deploy != usageping.DeployCompose || p.Hosts != "0" || p.Agents != "0" || p.Version != api.BuildVersion {
		t.Fatalf("payload %+v", p)
	}
}

// TestUsagePingDeployMode: MUSTER_DEPLOY_MODE=compose (what the Compose file
// sets) reads as compose, any other value or none as binary, and a pod's
// KUBERNETES_SERVICE_HOST as kubernetes whatever the marker says.
func TestUsagePingDeployMode(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, usageping.DeployBinary},
		{map[string]string{envUsagePingDeploy: "compose"}, usageping.DeployCompose},
		{map[string]string{envUsagePingDeploy: "something"}, usageping.DeployBinary},
		{map[string]string{envUsagePingDeploy: "compose", "KUBERNETES_SERVICE_HOST": "192.0.2.10"}, usageping.DeployKubernetes},
	} {
		cfg, err := loadConfig(func(k string) string { return c.env[k] })
		if err != nil {
			t.Fatal(err)
		}
		if cfg.UsagePingDeploy != c.want {
			t.Errorf("%v: deploy %q, want %q", c.env, cfg.UsagePingDeploy, c.want)
		}
	}
}

func TestUsagePingConfigRefusesAMalformedSetting(t *testing.T) {
	for k, v := range map[string]string{envUsagePing: "sometimes", envUsagePingURL: "ftp://example.com/x"} {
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

// TestTheBannerAndRegistrySayWhetherTheUsagePingRuns: ON naming how to turn
// it off; OFF naming the switch, DO_NOT_TRACK, or the missing database — and
// the feature registry agrees in each.
func TestTheBannerAndRegistrySayWhetherTheUsagePingRuns(t *testing.T) {
	pool := &pgxpool.Pool{}
	on := renderBannerWithPool(t, config{UsagePing: usageping.Decision{On: true}, UsagePingDeploy: "compose"}, api.Extensions{}, pool)
	if !strings.Contains(on, "usage ping: ON") || !strings.Contains(on, envUsagePing+"=off") || !strings.Contains(on, "ping.musterchief.com") {
		t.Errorf("on, the banner does not say ON and how to turn it off:\n%s", on)
	}
	for why, cfg := range map[string]config{
		envUsagePing + "=off":  {UsagePing: usageping.Decision{Why: envUsagePing + "=off"}},
		"DO_NOT_TRACK is set":  {UsagePing: usageping.Decision{Why: "DO_NOT_TRACK is set"}},
		"there is no database": {UsagePing: usageping.Decision{On: true}},
	} {
		p := pool
		if why == "there is no database" {
			p = nil
		}
		out := renderBannerWithPool(t, cfg, api.Extensions{}, p)
		if !strings.Contains(out, "usage ping: OFF ("+why) || strings.Contains(out, "usage ping: ON") {
			t.Errorf("%s: the banner does not say OFF and why:\n%s", why, out)
		}
		if st := usagePingStatus(cfg, p != nil); st.State != features.Off || !strings.HasPrefix(st.Reason, why) {
			t.Errorf("%s: registry %+v", why, st)
		}
	}
	if st := usagePingStatus(config{UsagePing: usageping.Decision{On: true}, UsagePingURL: "https://collector.example/v1/ping?k=v"}, true); st.State != features.On ||
		!strings.Contains(st.Reason, "collector.example") || strings.Contains(st.Reason, "k=v") {
		t.Errorf("on with a self-hosted collector: %+v (want its host, never its query)", st)
	}
}
