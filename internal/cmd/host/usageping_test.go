package host

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/usageping"
)

func TestMirrorUsagePingDecision(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	for _, c := range []struct {
		name            string
		flagSet, flagOn bool
		kv              map[string]string
		on              bool
	}{
		{"default", false, false, map[string]string{}, true},
		{"variable off", false, false, map[string]string{envUsagePing: "off"}, false},
		{"DO_NOT_TRACK", false, false, map[string]string{usageping.DoNotTrackEnv: "1"}, false},
		{"malformed variable is OFF, never on by mistake", false, false, map[string]string{envUsagePing: "of"}, false},
		{"-usage-ping=false", true, false, map[string]string{}, false},
		{"DO_NOT_TRACK beats -usage-ping", true, true, map[string]string{usageping.DoNotTrackEnv: "1"}, false},
		{"DO_NOT_TRACK beats the variable on", false, false, map[string]string{envUsagePing: "on", usageping.DoNotTrackEnv: "1"}, false},
		{"-usage-ping alone", true, true, map[string]string{}, true},
	} {
		d := usagePingDecision(c.flagSet, c.flagOn, env(c.kv))
		if d.On != c.on || (!d.On && d.Why == "") {
			t.Errorf("%s: %+v, want on=%v (and a reason when off)", c.name, d, c.on)
		}
	}
}

// TestMirrorUsagePingSendsOnlyWhenOn: off sends nothing; on (the positive
// control) sends one mirror heartbeat, its id kept in the state file.
func TestMirrorUsagePingSendsOnlyWhenOn(t *testing.T) {
	for _, c := range []struct {
		name    string
		kv      map[string]string
		flagSet bool // -usage-ping given (as true) on the command line
		want    int32
	}{
		{"on (positive control)", map[string]string{}, false, 1},
		{"-usage-ping (positive control)", map[string]string{}, true, 1},
		{"variable off", map[string]string{envUsagePing: "off"}, false, 0},
		{"DO_NOT_TRACK", map[string]string{usageping.DoNotTrackEnv: "1"}, false, 0},
		{"DO_NOT_TRACK beside the variable on", map[string]string{envUsagePing: "on", usageping.DoNotTrackEnv: "1"}, false, 0},
		{"DO_NOT_TRACK beside -usage-ping", map[string]string{usageping.DoNotTrackEnv: "1"}, true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var n atomic.Int32
			var last atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				last.Store(string(b))
				n.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			getenv := func(k string) string { return c.kv[k] }
			state := filepath.Join(t.TempDir(), "usage-ping.json")
			p, why := usagePinger(usagePingDecision(c.flagSet, c.flagSet, getenv), srv.URL, state, getenv, log.New(io.Discard, "", 0))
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
			} else if why == "" {
				t.Fatal("off with no reason")
			}
			if got := n.Load(); got != c.want {
				t.Fatalf("requests = %d, want %d", got, c.want)
			}
			if c.want == 0 {
				return
			}
			var pl usageping.Payload
			if err := json.Unmarshal([]byte(last.Load().(string)), &pl); err != nil || pl.Validate() != nil || pl.Kind != usageping.KindMirror || pl.Hosts != "" {
				t.Fatalf("payload %v (%v)", last.Load(), err)
			}
			st, err := (&usageping.File{Path: state}).Load(context.Background())
			if err != nil || st.InstallID != pl.InstallID {
				t.Fatalf("the state file's id %q is not the one sent, %q (%v)", st.InstallID, pl.InstallID, err)
			}
		})
	}
}
