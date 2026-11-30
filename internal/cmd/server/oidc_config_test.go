package server

import (
	"strings"
	"testing"
)

func validOIDCConfig() config {
	c := validGoTrueConfig()
	c.PublicURL = "https://muster.example.test"
	c.ConnectorEncKey = []byte(strings.Repeat("k", 32))
	c.OIDC = oidcConfig{Issuer: "https://idp.example.test", ClientID: "muster", ClientSecret: "client-secret",
		RequiredRole: "staff"}
	return c
}

// TestSingleSignOnRefusesToBootUnlessEveryPreconditionHolds: each precondition
// removed on its own from a config that boots, and each refusal names its own
// variable.
func TestSingleSignOnRefusesToBootUnlessEveryPreconditionHolds(t *testing.T) {
	if err := validOIDCConfig().validate(); err != nil {
		t.Fatalf("positive control: the complete single sign-on config is refused: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mut    func(*config)
		naming string
	}{
		{"password mode", func(c *config) { c.AuthMode = "password" }, envAuthMode},
		{"no required role", func(c *config) { c.OIDC.RequiredRole = "" }, envOIDCRequiredRole},
		{"no client id", func(c *config) { c.OIDC.ClientID = "" }, envOIDCClientID},
		{"no client secret", func(c *config) { c.OIDC.ClientSecret = "" }, envOIDCClientSecret},
		{"no issuer, the rest set", func(c *config) { c.OIDC.Issuer = "" }, envOIDCIssuer},
		{"plain-http issuer", func(c *config) { c.OIDC.Issuer = "http://idp.example.test" }, envOIDCIssuer},
		{"plain-http public URL", func(c *config) { c.PublicURL = "http://muster.example.test" }, envPublicURL},
		{"no public URL", func(c *config) { c.PublicURL = "" }, envPublicURL},
		{"no connector key", func(c *config) { c.ConnectorEncKey = nil }, envConnectorEncKey},
		{"a dotted roles claim", func(c *config) { c.OIDC.RolesClaim = "realm.roles" }, envOIDCRolesClaim},
		{"label with single sign-on off", func(c *config) { c.OIDC = oidcConfig{Label: "Example"} }, envOIDCIssuer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := validOIDCConfig()
			tc.mut(&c)
			err := c.validate()
			if err == nil {
				t.Fatalf("%s: booted", tc.name)
			}
			if !strings.Contains(err.Error(), tc.naming) {
				t.Fatalf("%s: the refusal does not name %s: %v", tc.name, tc.naming, err)
			}
		})
	}
	// Off entirely: nothing is required.
	off := validOIDCConfig()
	off.OIDC = oidcConfig{}
	if err := off.validate(); err != nil {
		t.Fatalf("single sign-on off: %v", err)
	}
}

func TestTheCallbackIsOnThePublicURL(t *testing.T) {
	c := validOIDCConfig()
	c.PublicURL = "https://muster.example.test/"
	if got := c.oidcRedirectURL(); got != "https://muster.example.test/auth/oidc/callback" {
		t.Fatalf("redirect = %q", got)
	}
	if got := c.oidcLabel(); got != "idp.example.test" {
		t.Fatalf("default label = %q, want the issuer's host", got)
	}
	c.OIDC.Label = "Example ID"
	if got := c.oidcLabel(); got != "Example ID" {
		t.Fatalf("label = %q", got)
	}
}
