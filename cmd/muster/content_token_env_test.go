package main

import (
	"io"
	"net/http"
	"net/http/httptest"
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
