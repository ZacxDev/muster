package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestTheContentTokenVariableIsTheOneTheHostExports: the CLI reads the very
// variable a spawned host session is launched with (the shipped binary does
// not import internal/mirror, so the two constants are pinned here).
func TestTheContentTokenVariableIsTheOneTheHostExports(t *testing.T) {
	if envContentToken != mirror.ContentTokenEnv {
		t.Fatalf("envContentToken %q, the host exports %q", envContentToken, mirror.ContentTokenEnv)
	}
}

// TestTheAgentDoorSendsTheLaunchTokenFirst: credContentAuthor sends
// MUSTER_AGENT_TOKEN when set, else the hook token; credHook never sends the
// launch token.
func TestTheAgentDoorSendsTheLaunchTokenFirst(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	for _, c := range []struct {
		cfg  config
		cred credential
		want string
	}{
		{config{apiURL: srv.URL, token: "hook-tok", contentTok: "mca_launch"}, credContentAuthor, "Bearer mca_launch"},
		{config{apiURL: srv.URL, token: "hook-tok"}, credContentAuthor, "Bearer hook-tok"},
		{config{apiURL: srv.URL, token: "hook-tok", contentTok: "mca_launch"}, credHook, "Bearer hook-tok"},
	} {
		got = nil
		cl := newClient(c.cfg, srv.Client(), io.Discard)
		if _, err := cl.do(t.Context(), request{method: http.MethodGet, path: "/x", cred: c.cred}); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("cred %d with %+v sent %q; want %q", c.cred, c.cfg, got, c.want)
		}
	}
}

// TestTheLaunchTokenReachesTheAgentDoorOnEveryConfigPath: MUSTER_AGENT_TOKEN
// from the process environment is what `agent content-set put` sends, on the
// one-tenant (zero-touch) path AND on the paired path (more than one tenant,
// implicit or --tenant). The paired path used to drop it and send the env
// file's hook token, which the agent door refuses (401 "invalid agent
// token"). Every env file also carries a decoy MUSTER_AGENT_TOKEN: the launch
// token is read from the environment only, never a file, so the decoy must
// never be sent and a file token alone sends the hook token.
func TestTheLaunchTokenReachesTheAgentDoorOnEveryConfigPath(t *testing.T) {
	const (
		launchTok = "mca_launch-0123456789abcdef"
		fileTok   = "mca_from-file-0123456789ab"
		route     = "POST /agent/content-sets/example-relay"
	)
	for _, tc := range []struct {
		name    string
		tenants bool
		args    []string
		own     func(f *leakFixture) *harness
		hookTok string
	}{
		{"one tenant (zero-touch)", false, nil, func(f *leakFixture) *harness { return f.dflt }, defaultTok},
		{"paired, implicit default", true, nil, func(f *leakFixture) *harness { return f.dflt }, defaultTok},
		{"paired, --tenant work", true, []string{"--tenant", "work"}, func(f *leakFixture) *harness { return f.work }, workTok},
	} {
		for _, exported := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/exported=%v", tc.name, exported), func(t *testing.T) {
				f := newLeakFixture(t)
				f.write(".muster/muster.env", "MUSTER_API_URL="+f.dflt.srv.URL+"\nMUSTER_TOKEN="+defaultTok+
					"\nMUSTER_AGENT_TOKEN="+fileTok+"\n", 0o600)
				if tc.tenants {
					f.write(".muster/tenants/work.env", "MUSTER_API_URL="+f.work.srv.URL+"\nMUSTER_TOKEN="+workTok+
						"\nMUSTER_AGENT_TOKEN="+fileTok+"\n", 0o600)
				}
				for _, h := range []*harness{f.dflt, f.work, f.alien} {
					h.json(route, http.StatusCreated, `{"id":1}`)
				}
				f.write("set.json", `{"entries":[]}`, 0o600)
				env := map[string]string{}
				want := "Bearer " + tc.hookTok
				if exported {
					env["MUSTER_AGENT_TOKEN"] = launchTok
					want = "Bearer " + launchTok
				}
				args := append(append([]string{}, tc.args...), "agent", "content-set", "put", "example-relay",
					"--file", f.path("set.json"))
				got := f.run(env, args...)
				if got.code != exitOK {
					t.Fatalf("exit = %d, stderr=%q", got.code, got.stderr)
				}
				var auths []string
				for _, r := range tc.own(f).requests() {
					if r.method+" "+r.uri == route {
						auths = append(auths, r.auth)
					}
				}
				if len(auths) != 1 || auths[0] != want {
					t.Errorf("the agent door received %q, want %q once", auths, want)
				}
				for _, h := range []*harness{f.dflt, f.work, f.alien} {
					for _, r := range h.requests() {
						if strings.Contains(r.auth, fileTok) {
							t.Errorf("🔴 %s %s carried the env FILE's MUSTER_AGENT_TOKEN", r.method, r.uri)
						}
					}
				}
			})
		}
	}
}
