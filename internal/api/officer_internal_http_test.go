package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// AN OFFICER INSTANCE AT THE internal_http_request DOOR (docs/connectors.md
// "Internal HTTP connectors", docs/officers.md `connectors`): a pod officer
// reaches a bearer-token service only through a connector ITS OFFICER
// DECLARES, only under that connector's path prefix, and never holds the
// token. Two connectors to one fake service, both with an APPROVED grant (the
// stub store), so every refusal below is the declaration's or the path's, not
// a missing grant's.
// ---------------------------------------------------------------------------

const officerIHToken = "fixture-officer-ih-token-5b21c8"

type officerIHFixture struct {
	s    *Server
	ctx  context.Context
	hits atomic.Int32
	got  atomic.Value
}

func newOfficerIHFixture(t *testing.T, declared []string) *officerIHFixture {
	t.Helper()
	f := &officerIHFixture{}
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.got.Store(r.Method + " " + r.URL.RequestURI() + " " + r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(svc.Close)
	var store connectors.Store
	var dest string
	gs := &ihGrantStore{status: connectors.StatusApproved}
	store = gs
	// the same service and prefix, so one recorded destination fits both grants
	for _, name := range []string{"ops-growth", "ops-inbox"} {
		ih, err := connectors.NewInternalHTTP(connectors.InternalHTTPSettings{Name: name, BaseURL: svc.URL, PathPrefix: "/ops/v1/"},
			officerIHToken)
		if err != nil {
			t.Fatal(err)
		}
		dest = ih.Destination()
		store = connectors.WithVirtual(store, ih, authz.IsAdmin)
	}
	gs.repo = dest
	f.s = &Server{logger: log.New(io.Discard, "", 0)}
	f.s.ext.Connectors = store
	f.s.ext.Agents = ihAgents{}
	f.s.connectProxy = &connectors.Proxy{Store: store}
	f.s.officerRT = &officerRuntime{reg: officers.NewRegistry([]officers.Officer{{ID: "growth:zavria", MaxInstances: 1,
		Owner: authz.OperatorUserID, Connectors: declared}})}
	f.ctx = authz.WithPrincipal(context.Background(), authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin,
		Via: authz.ViaSession})
	return f
}

// instance is instance 1 of growth:zavria, as the registry names it.
func (f *officerIHFixture) instance() agents.Agent {
	return agents.Agent{ID: 41, Name: officers.InstanceName("growth:zavria", 1), OwnerID: authz.OperatorUserID}
}

func (f *officerIHFixture) call(a agents.Agent, args string) (map[string]any, string) {
	raw := f.s.toolInternalHTTP(f.ctx, a, args)
	var out map[string]any
	_ = json.Unmarshal([]byte(raw), &out)
	return out, raw
}

// TestAnOfficerReachesOnlyTheInternalHTTPConnectorsItDeclares: an instance of
// an officer declaring ops-growth is refused ops-inbox (approved grant and
// all), naming what it may use, and nothing reaches the service; ops-growth
// is served with the server's token, which the result never carries.
func TestAnOfficerReachesOnlyTheInternalHTTPConnectorsItDeclares(t *testing.T) {
	f := newOfficerIHFixture(t, []string{"ops-growth"})
	a := f.instance()
	want := a.Name + ` is an instance of officer growth:zavria, which may use only the "github" connector and the connectors ` +
		`it declares (ops-growth); "ops-inbox" was refused`
	out, _ := f.call(a, `{"connector":"ops-inbox","method":"GET","path":"/ops/v1/inbox/threads"}`)
	if out["error"] != want {
		t.Fatalf("an undeclared connector: %v\nwant the refusal %q", out, want)
	}
	if n := f.hits.Load(); n != 0 {
		t.Fatalf("the undeclared connector's call reached the service %d times", n)
	}
	// positive control: the declared connector, the same service
	out, raw := f.call(a, `{"connector":"ops-growth","method":"GET","path":"/ops/v1/growth/campaigns"}`)
	if out["status"] != float64(200) || f.hits.Load() != 1 {
		t.Fatalf("the declared connector: %s (hits %d)", raw, f.hits.Load())
	}
	if got := f.got.Load().(string); got != "GET /ops/v1/growth/campaigns Bearer "+officerIHToken {
		t.Fatalf("the service received %q", got)
	}
	if strings.Contains(raw, officerIHToken) {
		t.Fatalf("the officer's result carries the token: %s", raw)
	}
}

// TestAnOfficerDeclaringNoConnectorsIsRefusedEveryInternalHTTPConnector: deny
// by default — an officer with no `connectors` reaches none.
func TestAnOfficerDeclaringNoConnectorsIsRefusedEveryInternalHTTPConnector(t *testing.T) {
	f := newOfficerIHFixture(t, nil)
	a := f.instance()
	want := a.Name + ` is an instance of officer growth:zavria, and an officer may use only the "github" connector ` +
		`(to read its repository); "ops-growth" was refused`
	if out, _ := f.call(a, `{"connector":"ops-growth","method":"GET","path":"/ops/v1/growth/campaigns"}`); out["error"] != want {
		t.Fatalf("an officer with no connectors: %v\nwant %q", out, want)
	}
	if n := f.hits.Load(); n != 0 {
		t.Fatalf("the call reached the service %d times", n)
	}
	// control: the refusal is the officer's — a task agent of the same owner,
	// with the same approved grant, is served
	task := agents.Agent{ID: 42, Name: "worker-7", OwnerID: authz.OperatorUserID}
	if out, raw := f.call(task, `{"connector":"ops-growth","method":"GET","path":"/ops/v1/growth/campaigns"}`); out["status"] != float64(200) {
		t.Fatalf("control: a task agent: %s", raw)
	}
}

// TestAnOfficersCallOutsideThePrefixIsRefused: the declared connector, a path
// outside its /ops/v1/ prefix (or escaping it) is refused [path] and sends
// nothing.
func TestAnOfficersCallOutsideThePrefixIsRefused(t *testing.T) {
	f := newOfficerIHFixture(t, []string{"ops-growth"})
	a := f.instance()
	for _, p := range []string{"/ops/v2/growth/campaigns", "/admin/users", "/ops/v1/../admin", "/ops/", "/ops/v1"} {
		out, raw := f.call(a, `{"connector":"ops-growth","method":"GET","path":"`+p+`"}`)
		if e, _ := out["error"].(string); !strings.HasSuffix(e, "[path]") {
			t.Errorf("path %s: %s, want a [path] refusal", p, raw)
		}
	}
	if n := f.hits.Load(); n != 0 {
		t.Fatalf("paths outside the prefix reached the service %d times", n)
	}
}
