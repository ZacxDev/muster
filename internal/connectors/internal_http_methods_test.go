package connectors_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/connectors"
)

// ---------------------------------------------------------------------------
// An internal_http connector's `methods`: a declaration may narrow the methods
// a call may use (e.g. a read-only service takes GET only). A narrowed method
// is refused before anything is sent, exactly as PUT always is.
// ---------------------------------------------------------------------------

// TestANarrowedConnectorRefusesTheOtherMethods: with methods ["GET"], POST and
// DELETE are refused (class "method") and reach nothing; GET is served.
func TestANarrowedConnectorRefusesTheOtherMethods(t *testing.T) {
	svc := newIHService(t)
	ih := newIH(t, svc.srv.URL, connectors.InternalHTTPSettings{PathPrefix: "/ops/v1/", Methods: []string{"GET"}})
	ctx := context.Background()
	for _, c := range []connectors.InternalHTTPRequest{{Method: "POST", Path: "/ops/v1/x", Body: json.RawMessage(`{}`)},
		{Method: "DELETE", Path: "/ops/v1/x"}, {Method: "delete", Path: "/ops/v1/x"}} {
		_, err := ih.Do(ctx, nil, ihCaller, c)
		if ihClass(err) != "method" {
			t.Errorf("%s under methods [GET]: %v, want a method refusal", c.Method, err)
		}
		if err != nil && !strings.Contains(err.Error(), `is not one of GET`) {
			t.Errorf("%s: the refusal %q does not name the connector's methods", c.Method, err)
		}
	}
	if n := svc.hits.Load(); n != 0 {
		t.Fatalf("refused methods reached the service %d times", n)
	}
	// positive control: the allowed method is served
	if _, err := ih.Do(ctx, nil, ihCaller, connectors.InternalHTTPRequest{Method: "GET", Path: "/ops/v1/x"}); err != nil || svc.hits.Load() != 1 {
		t.Fatalf("GET under methods [GET]: %v (hits %d)", err, svc.hits.Load())
	}
}

// TestMethodsAreCanonical: case and order do not matter, and the connector
// names them in GET, POST, DELETE order.
func TestMethodsAreCanonical(t *testing.T) {
	ih := newIH(t, "http://svc.example.test:8080", connectors.InternalHTTPSettings{Methods: []string{"delete", " get "}})
	if got := strings.Join(ih.Methods(), ","); got != "GET,DELETE" {
		t.Fatalf("Methods() = %s, want GET,DELETE", got)
	}
	if got := ih.MethodsText(); got != "GET and DELETE" {
		t.Fatalf("MethodsText() = %q", got)
	}
	all := newIH(t, "http://svc.example.test:8080", connectors.InternalHTTPSettings{})
	if got := all.MethodsText(); got != "GET, POST and DELETE" {
		t.Fatalf("default MethodsText() = %q", got)
	}
	one := newIH(t, "http://svc.example.test:8080", connectors.InternalHTTPSettings{Methods: []string{"POST"}})
	if got := one.MethodsText(); got != "POST" {
		t.Fatalf("one method's MethodsText() = %q", got)
	}
}

// TestABadMethodsDeclarationIsRefused: an empty list, an unknown method and a
// method named twice each stop the declaration.
func TestABadMethodsDeclarationIsRefused(t *testing.T) {
	for _, tc := range []struct {
		methods []string
		want    string
	}{
		{[]string{}, "methods is one or more of GET, POST, DELETE"},
		{[]string{"PUT"}, `method "PUT" is not one of GET, POST, DELETE`},
		{[]string{"GET", "get"}, "method GET is named twice"},
	} {
		_, err := connectors.NewInternalHTTP(connectors.InternalHTTPSettings{Name: "ops", BaseURL: "http://svc.example.test:8080",
			Methods: tc.methods}, ihToken)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("methods %q: %v, want %q", tc.methods, err, tc.want)
		}
	}
	// and through the environment variable's parser
	_, err := connectors.ParseInternalHTTP(`[{"name":"ops","base_url":"http://svc.example.test:8080","methods":["PATCH"]}]`,
		func(string) string { return ihToken })
	if err == nil || !strings.Contains(err.Error(), `"PATCH"`) {
		t.Fatalf("ParseInternalHTTP with methods [PATCH]: %v", err)
	}
	got, err := connectors.ParseInternalHTTP(`[{"name":"ops","base_url":"http://svc.example.test:8080","methods":["GET"]}]`,
		func(string) string { return ihToken })
	if err != nil || len(got) != 1 || got[0].MethodsText() != "GET" {
		t.Fatalf("ParseInternalHTTP with methods [GET]: %v", err)
	}
}

// TestDestinationNamesNarrowedMethodsOnly: a declaration WITHOUT methods keeps
// the exact fingerprint it had before the field existed (pinned literally: no
// approved grant re-opens on the upgrade), and narrowing the methods changes
// it (the owner approved reaching the service with THOSE methods).
func TestDestinationNamesNarrowedMethodsOnly(t *testing.T) {
	const base = "http://svc.example.test:8080"
	plain := newIH(t, base, connectors.InternalHTTPSettings{PathPrefix: "/ops/v1/"})
	if got := plain.Destination(); got != "internal_http:27626384ad0d783c7f0d996d" {
		t.Fatalf("Destination without methods = %s, want the pre-methods fingerprint", got)
	}
	get := newIH(t, base, connectors.InternalHTTPSettings{PathPrefix: "/ops/v1/", Methods: []string{"GET"}})
	if got := get.Destination(); got != "internal_http:0822c2e3d85430ae7cac7a5c" {
		t.Fatalf("Destination with methods [GET] = %s", got)
	}
	a := newIH(t, base, connectors.InternalHTTPSettings{PathPrefix: "/ops/v1/", Methods: []string{"POST", "GET"}})
	b := newIH(t, base, connectors.InternalHTTPSettings{PathPrefix: "/ops/v1/", Methods: []string{"get", "post"}})
	if a.Destination() != b.Destination() || a.Destination() == get.Destination() || a.Destination() == plain.Destination() {
		t.Fatalf("fingerprints: [POST GET] %s, [get post] %s, [GET] %s, none %s", a.Destination(), b.Destination(),
			get.Destination(), plain.Destination())
	}
}
