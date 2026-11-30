package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/oidc"
	"github.com/ZacxDev/muster/internal/users"
)

// oidcConfig is MUSTER_OIDC_* as read.
type oidcConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RequiredRole string
	RolesClaim   string
	Label        string
}

// on reports whether single sign-on is configured at all: the issuer turns it
// on, and validateOIDC then requires the rest.
func (o oidcConfig) on() bool {
	return o.Issuer != "" || o.ClientID != "" || o.ClientSecret != "" || o.RequiredRole != ""
}

// oidcCallbackPath is where the provider sends the browser back: registered
// with the provider exactly as MUSTER_PUBLIC_URL + this.
const oidcCallbackPath = api.OIDCCallbackPath

// oidcRedirectURL is the callback on the public address.
func (c config) oidcRedirectURL() string {
	return strings.TrimRight(c.PublicURL, "/") + oidcCallbackPath
}

// oidcLabel is the provider's name on the buttons: MUSTER_OIDC_LABEL, else the
// issuer's host.
func (c config) oidcLabel() string {
	if c.OIDC.Label != "" {
		return c.OIDC.Label
	}
	if u, err := url.Parse(c.OIDC.Issuer); err == nil && u.Host != "" {
		return u.Host
	}
	return "single sign-on"
}

// validateOIDC refuses a single sign-on configuration that would boot unsafe
// or not work.
//
// 🔴 gotrue MODE ONLY. Password mode has one account, the operator's (user 1,
// the admin), so a sign-in there could only ever be that admin — a provider
// account would become muster's admin, which no provider role may grant. It
// is refused at boot, not served.
//
// 🔴 A REQUIRED ROLE IS REQUIRED. Without one, every account the provider has
// would be admitted (and given a member account on its first sign-in).
//
// The rest is what the flow needs: an https issuer (pinned exactly; the
// discovery check is at boot, oidcWiring), the client id and secret, an
// https MUSTER_PUBLIC_URL to put the callback on (and the `__Host-` flow
// cookie), a database for the links, and MUSTER_CONNECTOR_ENCRYPTION_KEY to
// seal the provider refresh tokens the daily role re-check uses.
func (c config) validateOIDC() error {
	o := c.OIDC
	if !o.on() {
		if o.RolesClaim != "" || o.Label != "" {
			return fmt.Errorf("%s / %s are set but %s is not: single sign-on is off, so they do nothing. Set %s or unset them",
				envOIDCRolesClaim, envOIDCLabel, envOIDCIssuer, envOIDCIssuer)
		}
		return nil
	}
	if api.AuthMode(c.AuthMode) != api.AuthModeGoTrue {
		return fmt.Errorf("%s is set, but single sign-on needs %s=gotrue: password mode has one account, the admin's, "+
			"and no outside sign-in may become it", envOIDCIssuer, envAuthMode)
	}
	for _, v := range []struct{ name, val string }{
		{envOIDCIssuer, o.Issuer}, {envOIDCClientID, o.ClientID}, {envOIDCClientSecret, o.ClientSecret},
		{envOIDCRequiredRole, o.RequiredRole},
	} {
		if v.val == "" {
			return fmt.Errorf("single sign-on needs %s (and %s, %s, %s): %s is not set",
				envOIDCIssuer, envOIDCClientID, envOIDCClientSecret, envOIDCRequiredRole, v.name)
		}
	}
	u, err := url.Parse(o.Issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("%s=%q is not an https URL (the provider's issuer, exactly as its discovery document names it)", envOIDCIssuer, o.Issuer)
	}
	pu, err := url.Parse(c.PublicURL)
	if err != nil || pu.Scheme != "https" || pu.Host == "" {
		return fmt.Errorf("single sign-on needs an https %s: the provider sends the browser back to %s on it", envPublicURL, oidcCallbackPath)
	}
	if len(c.ConnectorEncKey) == 0 {
		return fmt.Errorf("single sign-on needs %s: the provider refresh tokens the daily role re-check uses are sealed with it", envConnectorEncKey)
	}
	if strings.ContainsAny(o.RolesClaim, " \t.") {
		return fmt.Errorf("%s=%q is not a claim name (one top-level userinfo claim, an array of strings)", envOIDCRolesClaim, o.RolesClaim)
	}
	return nil
}

// oidcWiring builds single sign-on and checks the provider's discovery
// document. A document naming another issuer is a boot refusal (the issuer is
// pinned exactly); a provider that cannot be reached now is logged, and the
// first sign-in tries again — muster's own sign-in must not depend on the
// provider being up.
func oidcWiring(ctx context.Context, cfg config, pool *pgxpool.Pool, logger *log.Logger) (api.OIDCWiring, error) {
	p, err := oidc.New(oidc.Config{Issuer: cfg.OIDC.Issuer, ClientID: cfg.OIDC.ClientID, ClientSecret: cfg.OIDC.ClientSecret,
		RedirectURL: cfg.oidcRedirectURL()})
	if err != nil {
		return api.OIDCWiring{}, err
	}
	sealer, err := oidc.NewSealer(cfg.ConnectorEncKey)
	if err != nil {
		return api.OIDCWiring{}, err
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := p.Discover(dctx); errors.Is(err, oidc.ErrIssuerMismatch) {
		return api.OIDCWiring{}, fmt.Errorf("%s: %w", envOIDCIssuer, err)
	} else if err != nil {
		logger.Printf("oidc: the provider's discovery failed at boot (%v); single sign-on tries again on the first sign-in", err)
	}
	return api.OIDCWiring{Provider: p, Store: users.NewPG(pool), Sealer: sealer, Label: cfg.oidcLabel(),
		RequiredRole: cfg.OIDC.RequiredRole, RolesClaim: cfg.OIDC.RolesClaim}, nil
}
