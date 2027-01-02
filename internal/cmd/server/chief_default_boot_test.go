package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/features"
)

// TestABootedServerSaysWhereTheChiefRuns (three components PR 5c), booted
// the way main() boots it and read through /api/doctor: with no agent
// provisioner and the runtime unset, the chief is ON on a machine and says it
// is the default (with mirroring on, which it is reached through); with
// mirroring off it is OFF and names MUSTER_MIRROR; with none it is OFF and
// names none. Beside the noop provisioner, unset is none: not the chief on a
// machine. The boot line says HOST exactly when the host chief is wired.
func TestABootedServerSaysWhereTheChiefRuns(t *testing.T) {
	dsn := dbtest.DSN(t)
	chief := func(extra map[string]string) (string, string, bool) {
		t.Helper()
		env := map[string]string{envDatabase: dsn, envUIPassword: "a-synthetic-operator-password",
			envHookToken: "a-synthetic-hook-token-0123456789", envStandalone: "1"}
		for k, v := range extra {
			env[k] = v
		}
		cfg, err := loadConfig(func(k string) string { return env[k] })
		if err != nil {
			t.Fatal(err)
		}
		logs := &bytes.Buffer{}
		a, err := buildApp(context.Background(), cfg, log.New(logs, "", 0))
		if err != nil {
			t.Fatalf("buildApp: %v", err)
		}
		defer a.Close()
		req := httptest.NewRequest(http.MethodGet, api.DoctorPath, nil)
		req.Header.Set("Authorization", "Bearer "+env[envHookToken])
		w := httptest.NewRecorder()
		a.srv.Handler().ServeHTTP(w, req)
		var rep struct {
			Features []struct{ ID, State, Reason string } `json:"features"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rep) != nil {
			t.Fatalf("/api/doctor: %d %s", w.Code, w.Body)
		}
		for _, f := range rep.Features {
			if f.ID == features.Chief {
				// The host chief's store is wired exactly when buildApp logs
				// its runtime line.
				return f.State, f.Reason, strings.Contains(logs.String(), "chief runtime: HOST")
			}
		}
		t.Fatal("/api/doctor reports no chief feature")
		return "", "", false
	}
	for _, c := range []struct {
		name     string
		env      map[string]string
		state    string
		says     string
		hostWire bool
	}{
		{"unset, mirroring on", map[string]string{envMirror: "1"}, string(features.On), "the default with no agent provisioner", true},
		{"unset, mirroring off", nil, string(features.Off), envMirror + " is off", true},
		{"none", map[string]string{envMirror: "1", envChiefRuntime: "none"}, string(features.Off), envChiefRuntime + "=none", false},
		{"unset, beside the noop provisioner", map[string]string{envMirror: "1", envAgentProvisioner: "noop"}, "", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, why, wired := chief(c.env)
			if wired != c.hostWire || (c.state != "" && (st != c.state || !strings.Contains(why, c.says))) {
				t.Fatalf("chief %s %q, the host chief wired %v; want %s saying %q, wired %v", st, why, wired, c.state, c.says, c.hostWire)
			}
		})
	}
}
