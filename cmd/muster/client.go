package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// buildVersion is the muster SERVER version this CLI was built against. The
// linker overrides it (-ldflags "-X main.buildVersion=1.2.3").
//
// 🔴 ONLY THE GITHUB RELEASE BUILD STAMPS IT. scripts/release-build.sh links the
// published CLI archives with `-X main.buildVersion=<X.Y.Z>` (the release's
// semver, the same value the release image's server reports on /health), so a
// released CLI against a released server of the same version is silent.
// Everything else ships the default "dev": Dockerfile's build stage stamps only
// the SERVER (`-X …/internal/api.BuildVersion=${VERSION}`) and builds the
// in-image agent CLI with no `-X`; flake.nix links buildRevision ONLY; `make
// build` and `make verb-ledger` stamp nothing. warnSkew compares THIS literal
// against /health, so any of those against a released server — /health
// answering a real semver — prints the note on every command.
//
// ⚠ WHAT THE DEFAULT PIN STILL BUYS, since it cannot be the release story:
// TestTheCLIBuildVersionDefaultMatchesTheServers holds this literal equal to
// api.BuildVersion's own default, so an UNSTAMPED server — `make run`,
// `go run ./cmd/muster-server`, the whole local loop — stays silent instead of
// reporting skew against a client that matches it. That import is TEST-ONLY:
// the shipped binary does not link the server.
//
// 🔴 ITS VALUE NAMESPACE IS THE SERVER'S — A SEMVER — AND A GIT REVISION MUST
// NEVER BE STAMPED HERE. This is the variable warnSkew COMPARES against
// /health, and it is the unlabelled first half of what cliVersion() renders. A
// revision in it is therefore both a comparison that cannot be made — "0.2.2"
// against "ba6698e" is not older, newer, or equal — and a git rev printed
// where a reader expects a server version, with no "rev" label to say so.
// buildRevision below exists so provenance has its own variable instead of
// borrowing this one.
var buildVersion = "dev"

// buildRevision is the git revision of the source tree THIS BINARY was linked
// from — provenance, NOT a version, and deliberately a second variable.
//
// 🔴 IT ANSWERS A DIFFERENT QUESTION FROM buildVersion AND IS NEVER COMPARED TO
// THE SERVER. "Which muster is installed here?" is asked during incidents by
// someone holding the artefact and not the nix store, and before this existed
// the only answer was `readlink -f` on the binary: flake.nix records the
// revision in the DERIVATION NAME (`muster-cli-ba6698e`), which the program
// could not reach. flake.nix now stamps it here instead
// (-ldflags "-X main.buildRevision=<rev>"), cliVersion composes it into what
// ALL THREE human-facing surfaces print — `--version`, the route-absent 404 and
// the skew note — and tests/cli-version-stamp.sh asserts it against the built
// artefact's own output.
//
// ⚠ NEVER COMPARED does not mean never PRINTED. It is printed beside the
// server's version on two of those three surfaces, which is why it is printed
// LABELLED; see cliVersion below.
//
// ⚠ EMPTY IS THE SUPPORTED DEFAULT, not a defect: a plain `go build` — which is
// what `make build`, `make verb-ledger` and every CI job on a runner with no nix
// produce — stamps nothing, and cliVersion omits the clause rather than printing
// an empty one.
var buildRevision = ""

// cliVersion is the string EVERY human-facing surface renders: cobra's
// `--version`, the route-absent 404, and the skew note. It is the ONE place the
// two values above are allowed to meet, and it LABELS them rather than letting
// one stand in for the other.
//
// 🔴 THE LABEL IS THE POINT, AND IT IS WHY LABELLING — NOT OMITTING — IS THE
// ANSWER ON ALL THREE SURFACES. `muster version dev (rev ba6698e)` says which
// server version the client was built against AND which tree produced the
// binary; `muster version ba6698e` — this field carrying whichever value the
// build system happened to stamp — reproduces inside `--version` exactly the
// ambiguity the split above removes. The same arithmetic applies to the two
// operator surfaces: printing buildVersion ALONE there renders a bare "dev",
// from which an operator can conclude nothing, where the labelled form hands
// them a revision they can `git log` to establish staleness. The revision is
// strictly more actionable, and the label is what stops it being mistaken for
// the server version sitting beside it.
//
// ⚠ IT CAN RETURN "", AND NOTHING IN THIS PACKAGE PREVENTS THAT. cobra DISABLES
// the --version flag entirely when Version is empty, so an empty return deletes
// the flag rather than printing nothing. This used to be written here as an
// invariant — "it must never return the empty string" — justified by "a build
// that blanks buildVersion still leaves the (rev …) clause", which is an
// ASSUMPTION, not a guarantee: nothing requires a blanking build to also stamp
// a revision. Measured at 8ad413e: `go build -ldflags="-X main.buildVersion="`
// with no revision produces a binary whose `--version` answers
// `muster: unknown flag: --version` and exits 2.
//
// No in-process test can refuse that, because every Go test in this package
// compiles without release ldflags and observes the defaults. What DOES refuse
// it is the nix derivation's installCheckPhase: tests/cli-version-stamp.sh.
//
// ⚠ THE GUARD THAT ACTUALLY FIRES IS NOT THE ONE THIS COMMENT USED TO NAME, AND
// THE EXIT CODE ABOVE IS THE EVIDENCE. A binary with no --version flag exits
// NON-ZERO — the paragraph above measures it as 2 — so
// the script's FIRST guard — the `|| { … }` on `"$BIN" --version` — catches it
// and exits 1 reporting `'<bin> --version' exited non-zero. Output was: <bin>:
// unknown flag: --version`. The `<name> version <value>` marker control just
// below it is NEVER REACHED in this case; that control pins the script's
// dependency on cobra's version TEMPLATE, which is a different hazard — a binary
// that exits 0 while printing a line the parser cannot read. Measured at
// e1d711b, both branches, with the blanked binary above and with a stub that
// exits 0 printing `muster rev ba6698e`.
//
// Either way the script exits 1 and the derivation fails, which is the property
// that matters: the hazard is created by ldflags, and that script is the only
// reader in the project that sees a linked artefact.
func cliVersion() string {
	if buildRevision == "" {
		return buildVersion
	}
	return buildVersion + " (rev " + buildRevision + ")"
}

// emptyPathParamMsg is the guard's own error text. Tests assert on this exact
// string so that a mutation which removes the guard fails with THIS error and
// cannot be mistaken for some other check firing.
const emptyPathParamMsg = "refusing to build a request path"

// expandPath substitutes {name} placeholders in a route template and REFUSES to
// produce a path when any placeholder resolves to empty.
//
// 🔴 This guard is the fix for a whole class of HTTP 301. net/http.ServeMux
// redirects any request path that differs from its cleaned form, and an empty
// shell variable interpolated into "/api/tasks/$ID/status" produces
// "/api/tasks//status", which cleans to "/api/tasks/status" — hence 301 Moved
// Permanently, from a request that was malformed before it left the caller.
// Normalising the path client-side would be the WRONG fix: it would silently
// address SOME OTHER resource. The right behaviour is to never emit the request
// at all and exit 2.
func expandPath(tmpl string, params map[string]string) (string, error) {
	var b strings.Builder
	rest := tmpl
	for {
		i := strings.IndexByte(rest, '{')
		if i < 0 {
			b.WriteString(rest)
			break
		}
		j := strings.IndexByte(rest[i:], '}')
		if j < 0 {
			return "", failf(exitUsage, "%s: malformed route template %q", emptyPathParamMsg, tmpl)
		}
		name := rest[i+1 : i+j]
		b.WriteString(rest[:i])
		v, ok := params[name]
		if !ok || strings.TrimSpace(v) == "" {
			return "", failf(exitUsage,
				"%s: path parameter {%s} is empty (route %q). An empty value here would produce a doubled slash and a 301 redirect to a DIFFERENT route, so no request was sent.",
				emptyPathParamMsg, name, tmpl)
		}
		// PathEscape also escapes "/", so a value can never inject extra path
		// segments into the route.
		b.WriteString(url.PathEscape(strings.TrimSpace(v)))
		rest = rest[i+j+1:]
	}
	return b.String(), nil
}

// client is the HTTP surface. It never follows redirects: a session-gated route
// behind an SSO proxy answers with a redirect toward a login page, and
// following it would land the CLI on HTML which it must never try to parse as
// data.
type client struct {
	cfg    config
	http   *http.Client
	stderr io.Writer
	// progName is the name this process was invoked as, so the skew note names
	// the command the reader actually typed. Empty falls back in warnSkew.
	progName string
	// tenantNote names the tenant ("tenant: work (host)") when this host has
	// more than one; "" otherwise, and then every message is exactly as it was
	// before tenants. envFile is the selected file the auth error points at.
	tenantNote string
	envFile    string

	skewOnce sync.Once
}

func newClient(cfg config, hc *http.Client, stderr io.Writer) *client {
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client{cfg: cfg, http: hc, stderr: stderr}
}

// request describes one call. Path is already expanded (see expandPath).
type request struct {
	method string
	path   string
	query  url.Values
	body   any
	// headers carries route-specific request headers. It exists for the
	// provenance set (see taskHeaders), which is how the server derives a
	// comment's author — the value is deliberately NOT in the body, so that a
	// producer cannot impersonate `user`/`operator` by sending an author field.
	headers map[string]string
	// cred names WHICH credential to present.
	cred credential
	// raw, when set, is the request body as it is sent (body unset), typed
	// by contentType: a JSON file passed through unparsed, or a multipart
	// upload.
	raw         []byte
	contentType string
}

// credential names one of muster's caller-side credentials.
//
// 🔴 IT IS AN ENUM, NOT A BOOL, AND THE THIRD VALUE IS WHY. Most verbs present
// the hook credential; the /health skew probe presents none; `agent create`
// presents MUSTER_AGENT_CREATE_TOKEN and never the ordinary token. Spelled as
// booleans the states could both be set, both be unset, or disagree, and a
// request that presented the WRONG credential reads as "the surface is broken"
// rather than "I sent the full token to a route that refuses it".
type credential int

const (
	// credNone sends no Authorization header. The /health skew probe only.
	credNone credential = iota
	// credHook sends MUSTER_HOOK_TOKEN. On a host that is the shared hook
	// secret; inside a managed agent pod the same variable carries that pod's
	// own row token, which is what the /agent/task* routes resolve.
	credHook
	// credAgentCreate sends MUSTER_AGENT_CREATE_TOKEN (agent_create.go) and
	// NEVER the ordinary token: POST /api/agents admits only a token of scope
	// agent-create, and this keeps the CLI's full token off that route.
	credAgentCreate
	// credContentAuthor sends MUSTER_AGENT_TOKEN when set — the launch token
	// of a host hand-off session — else what credHook sends (a pod agent's
	// own row token): the agent door of content sets (`agent content-set`).
	credContentAuthor
)

// do performs the call and returns the raw JSON body. The body is returned
// VERBATIM (never re-marshalled) so unknown fields from a newer server pass
// straight through to stdout — enforced structurally rather than by remembering
// not to use DisallowUnknownFields.
func (c *client) do(ctx context.Context, req request) ([]byte, error) {
	// The URL is assembled by string concatenation on purpose: url.JoinPath
	// cleans the path, which would paper over exactly the malformed paths the
	// expandPath guard exists to reject.
	raw := c.cfg.apiURL + req.path
	if len(req.query) > 0 {
		raw += "?" + req.query.Encode()
	}

	var bodyReader io.Reader
	if req.body != nil {
		buf, err := json.Marshal(req.body)
		if err != nil {
			return nil, wrapf(exitUsage, err, "could not encode request body")
		}
		bodyReader = bytes.NewReader(buf)
	} else if req.raw != nil {
		bodyReader = bytes.NewReader(req.raw)
	}

	httpReq, err := http.NewRequestWithContext(ctx, req.method, raw, bodyReader)
	if err != nil {
		return nil, wrapf(exitUsage, err, "could not build request for %s %s", req.method, req.path)
	}
	httpReq.Header.Set("Accept", "application/json")
	if req.body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	} else if req.raw != nil {
		httpReq.Header.Set("Content-Type", req.contentType)
	}
	// Applied before Authorization so that a future caller cannot displace the
	// token through this map. ⚠ No current caller sets an Authorization key, so
	// the ordering is not observable today — TestRouteHeadersDoNotClobberTheToken
	// is an INVARIANT GUARD and says so; it survives this loop being moved.
	for k, v := range req.headers {
		httpReq.Header.Set(k, v)
	}
	// 🔴 THE CREDENTIAL IS CHOSEN HERE AND NOWHERE ELSE, so a verb cannot pick a
	// secret by writing a header. A missing token is not an error HERE: the
	// request goes out without one and the server's own 401 (exit 3, "fix your
	// token") says so — or, on a route that also takes a personal token, it is
	// that token's job.
	if req.cred == credHook && c.cfg.token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.token)
	}
	if req.cred == credContentAuthor {
		switch {
		case c.cfg.contentTok != "":
			httpReq.Header.Set("Authorization", "Bearer "+c.cfg.contentTok)
		case c.cfg.token != "":
			httpReq.Header.Set("Authorization", "Bearer "+c.cfg.token)
		}
	}
	if req.cred == credAgentCreate && c.cfg.createTok != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.createTok)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		// 🔴 A DEADLINE IS NOT AN UNREACHABLE NETWORK. http.Client.Timeout and a
		// cancelled context both surface here as a *url.Error, and both satisfy
		// errors.Is(err, context.DeadlineExceeded) / context.Canceled; a refused
		// connection satisfies neither. Reporting an abort as exitNetwork tells the
		// caller the network is down when the request in fact arrived.
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, wrapf(exitAborted, err,
				"%s %s: THIS CLIENT stopped waiting. The request left this process and its outcome is "+
					"UNKNOWN here — it is NOT a network failure and NOT a denial. Raise --timeout rather "+
					"than retrying blindly, because a write that already landed would be repeated.",
				req.method, req.path)
		}
		// The token is never in the URL, so the wrapped transport error cannot
		// leak it.
		return nil, wrapf(exitNetwork, err, "%s %s failed", req.method, req.path)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, wrapf(exitNetwork, err, "reading response body from %s %s", req.method, req.path)
	}
	envFile := defaultEnvFile
	if c.tenantNote != "" {
		envFile = c.envFile
	}
	out, err := classify(req, resp, body, envFile)
	var ce *cliError
	if err != nil && c.tenantNote != "" && errors.As(err, &ce) && (ce.code == exitAuth || ce.code == exitRouteAbsent) {
		// "401 from which server?" is the first question with several.
		ce.msg += " [" + c.tenantNote + "]"
	}
	return out, err
}

// classify turns an HTTP response into either a JSON body or a cliError with
// the right exit code.
//
// envFile is the file the auth error tells the operator to check: today's
// default, or the selected tenant's file when the host has several.
func classify(req request, resp *http.Response, body []byte, envFile string) ([]byte, error) {
	ct := resp.Header.Get("Content-Type")
	isJSON := strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "application/json")

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		loc := resp.Header.Get("Location")
		if crossHost(resp.Request, loc) {
			return nil, failf(exitNonJSON,
				"%s %s was redirected off-host to %q and the redirect was NOT followed. That is the "+
					"signature of an SSO proxy in front of muster: a session-gated login page cannot be "+
					"scripted. Point --api-url at the service directly rather than through the proxy.",
				req.method, req.path, loc)
		}
		return nil, failf(exitNonJSON,
			"%s %s returned %d %s (Location: %q); this CLI does not follow redirects because a redirect body is not data",
			req.method, req.path, resp.StatusCode, http.StatusText(resp.StatusCode), loc)

	case (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && !isJSON:
		// 🔴 THE DISCRIMINATOR IS THE BODY, NOT THE STATUS, AND THAT IS A MEASURED
		// CORRECTION RATHER THAN A PREFERENCE. An SSO proxy does not always bounce
		// with a 3xx: given `Accept: application/json` (which this CLI sends) one
		// answers 401 + Content-Type: text/html + a cross-host Location, so the
		// "3xx with a cross-host Location" rule never fires for it.
		//
		// muster's own rejection is application/json; an edge gate's is not. A
		// non-JSON 401/403 therefore means something in FRONT of muster answered,
		// and the useful advice is to bypass the proxy — not "check your token",
		// which sends the caller hunting a credential that is fine.
		return nil, failf(exitNonJSON,
			"%s %s: %d with a non-JSON body (Content-Type %q) — an auth gate in FRONT of muster "+
				"answered, not muster. muster's own refusals are application/json. A session-gated "+
				"portal cannot be scripted; point --api-url at the service directly.",
			req.method, req.path, resp.StatusCode, ct)

	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return nil, failf(exitAuth,
			"%s %s: %d %s — the server rejected the credential this request presented. Check %s in %s (the value is never printed).",
			req.method, req.path, resp.StatusCode, http.StatusText(resp.StatusCode), envToken, envFile)

	case resp.StatusCode == http.StatusNotFound:
		// A handler's 404 is JSON ({"error":"task not found"}); the router's own
		// 404 is text/plain "404 page not found". That difference is how a missing
		// RESOURCE (exit 4) is told apart from a missing ROUTE (exit 7, this CLI
		// being newer than the server).
		//
		// 🔴 AND A THIRD KIND: the route exists and its FEATURE is off on this
		// server. The server says so with a typed body ({"error":
		// "feature_disabled", "feature", "enable"}; internal/api
		// writeFeatureDisabled), and that is reported as what it is — with the
		// line that turns the feature on — not as version skew (exit 12). A
		// server that predates the typed body answered text/plain here and still
		// gets the route-absent message below.
		if isJSON {
			if fd, ok := featureDisabled(body); ok {
				return nil, failf(exitFeatureDisabled, "%s %s: %s", req.method, req.path, fd)
			}
			return nil, failf(exitNotFound, "%s %s: not found — %s", req.method, req.path, serverError(body))
		}
		// 🔴 cliVersion(), NOT buildVersion. This is the surface the file's own
		// comments call the one where an operator is reasoning about
		// compatibility, and buildVersion alone renders a bare "dev" here on
		// every artefact this tree produces — a string from which nothing
		// follows. The labelled form names the revision too, which an operator
		// can `git log` to decide whether this client predates the route or the
		// server does. The label is what keeps it from reading as a version.
		return nil, failf(exitRouteAbsent,
			"route %s %s not found on this server; it may predate the route — this client was built against %s",
			req.method, req.path, cliVersion())

	case resp.StatusCode == http.StatusConflict:
		// A typed 409 the server marks page_full (a rolling page with no
		// version to drop) is its own code: a retry does not cure it.
		if serverErrorCode(body) == pageFullErrorCode {
			return nil, failf(exitPageFull, "%s %s: the page is full — %s", req.method, req.path, serverError(body))
		}
		return nil, failf(exitConflict, "%s %s: conflict — %s", req.method, req.path, serverError(body))

	case resp.StatusCode == http.StatusServiceUnavailable && unarmedHookSurface(body):
		// 🔴 MOST 503s ON THE HOOK TIER ARE OUTAGES; THIS ONE IS NOT, AND THE
		// DISCRIMINATOR IS THE MARKER, NOT THE STATUS. A hook-tier route never
		// answers 503 for configuration (an unconfigured hook tier answers 401), so
		// an unmarked 503 there really is a sick backend (exitServerError below).
		// A fail-closed surface that marks its refusal with api.HookUnarmedField
		// (the service tier, the approval relay, the connector store) is the
		// exception: its refusal is a CONFIGURATION fact with a different remedy —
		// arm the server.
		return nil, failf(exitUnarmed,
			"%s %s: the muster SERVER refuses to serve this write — %s.\n"+
				"This route is fail-CLOSED on purpose while the rest of the hook tier serves when "+
				"unconfigured. Arm it by setting %s on the muster deployment (an empty or missing "+
				"value produces this state), then re-run. Your own credential was not the problem "+
				"and was not checked.",
			// envTokenAlias, NOT envToken: this names the SERVER's variable
			// (MUSTER_HOOK_TOKEN on the deployment), which is not this client's.
			req.method, req.path, serverError(body), envTokenAlias)

	case resp.StatusCode >= 500:
		return nil, failf(exitServerError, "%s %s: %d %s — %s", req.method, req.path, resp.StatusCode, http.StatusText(resp.StatusCode), serverError(body))

	case resp.StatusCode >= 400:
		e := failf(exitUsage, "%s %s: %d %s — %s", req.method, req.path, resp.StatusCode, http.StatusText(resp.StatusCode), serverError(body))
		e.status = resp.StatusCode
		return nil, e
	}

	if !isJSON {
		return nil, failf(exitNonJSON,
			"%s %s returned %d with Content-Type %q, not JSON. If there is an SSO proxy in front of "+
				"muster, its session-gated pages cannot be scripted — point --api-url at the service directly.",
			req.method, req.path, resp.StatusCode, ct)
	}
	if !json.Valid(body) {
		return nil, failf(exitNonJSON, "%s %s claimed %s but the body is not valid JSON", req.method, req.path, ct)
	}
	return body, nil
}

// crossHost reports whether loc points at a different host than the request —
// the structural signature of an auth-portal bounce.
func crossHost(req *http.Request, loc string) bool {
	if loc == "" || req == nil || req.URL == nil {
		return false
	}
	u, err := url.Parse(loc)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Host != req.URL.Host
}

// browserListenerRefusedField is the JSON key muster's browser listener sets
// to true on its refusal. The server owns the spelling as
// api.BrowserListenerRefusedField; TestTheBrowserListenerMarkerMatchesTheServer
// pins the two together.
const browserListenerRefusedField = "browser_listener_refused"

// browserListenerRefusal reports whether body is that refusal.
func browserListenerRefusal(body []byte) bool {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return false
	}
	v, _ := m[browserListenerRefusedField].(bool)
	return v
}

// hookUnarmedField is the JSON key a fail-closed server surface sets on its 503.
// The server owns the spelling as api.HookUnarmedField; this binary does not
// import internal/api, so the two are pinned together by a test rather than by
// a shared constant — see TestTheUnarmedMarkerMatchesTheServer.
const hookUnarmedField = "unarmed"

// unarmedHookSurface reports whether a 503 body is the hook tier's ARMING
// refusal rather than an outage.
//
// 🔴 IT IS A *bool, NOT A bool. With a plain bool "the key is absent" and "the
// key said false" are the same value — and while that direction happens to be
// safe here, the inverse mistake (treating a missing key as present) would
// report a sick server as merely unarmed and send an operator to edit a
// deployment that is already correct.
func unarmedHookSurface(body []byte) bool {
	var out struct {
		Unarmed *bool `json:"unarmed"`
	}
	if json.Unmarshal(body, &out) != nil {
		return false
	}
	return out.Unarmed != nil && *out.Unarmed
}

// serverError pulls the server's {"error": "..."} message out of a JSON error
// body, falling back to a truncated raw body.
// pageFullErrorCode is the publish API's error_code for a rolling page that
// can drop no version (internal/api page_publish_api.go).
const pageFullErrorCode = "page_full"

// serverErrorCode is a JSON error body's "error_code", or "".
func serverErrorCode(body []byte) string {
	var e struct {
		Code string `json:"error_code"`
	}
	_ = json.Unmarshal(body, &e)
	return e.Code
}

func serverError(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return e.Error
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	if s == "" {
		return "(empty body)"
	}
	return s
}

type healthResponse struct {
	Status  string  `json:"status"`
	Version string  `json:"version"`
	Uptime  float64 `json:"uptime"`
}

// warnSkew probes the open /health route once per process and, when the server
// version differs from the version this CLI was built against, prints ONE note.
//
// 🔴 ONE PROBE AGAINST ONE SERVER IS THE WHOLE CLAIM, AND IT IS SOUND ONLY
// BECAUSE OF THE TWO-BINARY SPLIT. The upstream CLI had this same single probe
// while its verbs were about to straddle two services, which would have made
// the note a statement about whichever one happened to answer /health. Every
// verb here talks to the one base URL in config.apiURL — checked, not assumed,
// by TestEveryWiredRouteIsServedByThisProject — so the probe's subject and the
// verbs' subject are the same process.
//
// 🔴 The note goes to STDERR. stdout carries JSON and nothing else, so a
// pipeline into `jq` is never corrupted. A probe failure is SILENT: it must
// never turn a working command into a failing one.
func (c *client) warnSkew(ctx context.Context) {
	c.skewOnce.Do(func() {
		body, err := c.do(ctx, request{method: http.MethodGet, path: "/health", cred: credNone})
		if err != nil {
			return
		}
		// 🔴 THE COMPARISON IS buildVersion; THE RENDER IS cliVersion(). They are
		// deliberately different values and the split is load-bearing in both
		// directions. Comparing cliVersion() would make every nix-built client
		// — which always carries a revision — differ from EVERY server forever,
		// so the note would fire on every command on every host: the exact noise
		// this whole check exists to avoid. Rendering buildVersion alone would
		// print a bare "dev" beside the server's real semver, which tells an
		// operator nothing about which client they are holding.
		var h healthResponse
		if json.Unmarshal(body, &h) != nil || h.Version == "" || h.Version == buildVersion {
			return
		}
		name := c.progName
		if name == "" {
			name = defaultProgName
		}
		if c.tenantNote != "" {
			fmt.Fprintf(c.stderr, "note: server %s, %s built for %s [%s]\n", h.Version, name, cliVersion(), c.tenantNote)
			return
		}
		fmt.Fprintf(c.stderr, "note: server %s, %s built for %s\n", h.Version, name, cliVersion())
	})
}

// featureDisabledError is the server's typed "this route's feature is off"
// error (internal/api.FeatureDisabledError).
const featureDisabledError = "feature_disabled"

// featureDisabled reads a typed feature-off 404 body and returns the sentence
// to print — "feature dictation is disabled on this server — enable with: set …"
// — and whether body was one.
func featureDisabled(body []byte) (string, bool) {
	var b struct {
		Error   string `json:"error"`
		Feature string `json:"feature"`
		Enable  string `json:"enable"`
		Reason  string `json:"reason"`
		State   string `json:"state"`
		Docs    string `json:"docs"`
	}
	if json.Unmarshal(body, &b) != nil || b.Error != featureDisabledError || b.Feature == "" {
		return "", false
	}
	word := "disabled"
	if b.State == "misconfigured" {
		word = "misconfigured"
	}
	msg := "feature " + b.Feature + " is " + word + " on this server"
	if b.Reason != "" {
		msg += " (" + b.Reason + ")"
	}
	switch {
	case b.Enable != "":
		msg += " — enable with: " + b.Enable
	case b.Docs != "":
		msg += " — see " + b.Docs
	}
	return msg, true
}
