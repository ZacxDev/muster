// Package githubapp is muster's GitHub identity when a GitHub App is configured
// (MUSTER_GITHUB_APP_ID + MUSTER_GITHUB_APP_PRIVATE_KEY): the `github`
// connector's credential, the dispatch dialog's repository list, and the
// "is this a connected repository" check behind every dispatch door.
//
// 🔴 ONLY INSTALLATIONS ON ALLOWLISTED ACCOUNTS EXIST (Config.Accounts,
// MUSTER_GITHUB_APP_ACCOUNTS, required). The App must be public ("Any account")
// to be installable on an organization its owner does not own, so ANYONE can
// install it on their own account. An installation on an account that is not
// on the list contributes no repository, mints no token and passes no
// connected-repository check: it is ignored, and logged once by login.
//
// 🔴 THE LIST IS MATCHED ON THE ACCOUNT'S NUMERIC ID, NEVER ITS LOGIN. A login
// is renamable and, once freed, re-registrable: if an allowlisted `acme`
// renames, anyone can register `acme`, install the public App, and — matched by
// login — pass the allowlist. The id never changes and is never reused. The
// login in each entry is a label and a cross-check only: an installation whose
// id matches but whose login differs (a legitimate rename) is still used, and
// the rename is logged once and reported (App.Renames, the boot check line).
//
// 🔴 AN AGENT'S TOKEN IS MINTED FOR THAT AGENT'S ONE REPOSITORY, WITH EXACTLY
// FOUR PERMISSIONS. Each proxied request from an approved agent to its own
// repository is served with an installation access token minted by POST
// /app/installations/{id}/access_tokens with `repositories: [<the agent's
// repo>]` and, in the default write mode (Config.Access, AccessWrite),
// `permissions: {contents: write, pull_requests: write, checks: read, statuses:
// read}`; in read mode (AccessRead, MUSTER_GITHUB_APP_ACCESS=read) every one of
// the four is `read`, so a push or a pull-request write through the proxy is
// refused by GitHub, never upgraded (GitHub adds metadata: read implicitly in
// both). A caller marked ReadOnly (connectors.Caller.ReadOnly — an officer
// instance) is minted in read mode whatever the App's mode (accessFor), and the
// mode is part of the token cache's key. Nothing wider is ever asked for on an
// agent's behalf: the request body is a fixed struct (mintRequest), pinned
// literally by the tests for each mode.
//
// 🔴 THE TOKEN NEVER LEAVES MUSTER. It is injected by the connector proxy
// (internal/connectors, /connect/github/...) on the way out, exactly as a stored
// connector's secret is, and is held only in this process's memory: cached per
// (agent, repository, mode) until refreshBefore of its expiry (GitHub issues them for
// one hour), never written to the database, a log line or a response.
//
// ONE EXCEPTION, READ ONLY: a caller's further read repositories
// (connectors.Caller.ReadRepos — an officer's `read_repos`). A request that
// targets one of them is served with a token minted for THAT one repository,
// always in AccessRead (the four read levels; metadata read implicitly),
// whatever Config.Access and the caller's ReadOnly say. Each is cached under
// its own (agent, repository, mode) key like any other.
//
// 🔴 A REQUEST FOR ANY OTHER REPOSITORY CARRIES NO CREDENTIAL AT ALL. It is
// forwarded anonymously (a public dependency or submodule clones as it would
// for anyone; a private one fails as it would for anyone), and the App token is
// never attached to it. A path whose repository cannot be decided — a `.`/`..`
// or encoded traversal, a leading empty segment, a `repositories/<id>` path —
// is refused outright. See targetRepo.
//
// The App's own credential (a 10-minute RS256 JWT signed with the private key)
// is used only for /app/... calls — listing installations and minting tokens —
// and never leaves muster either.
//
// 🔴 THE APP IS THE ADMIN'S, NOT EVERY USER'S. The OAuth connection it replaced
// (since removed) was one GitHub account per muster user; the App is the
// deployment's. So it is offered only to admin-role principals — and to the
// TEAMS an admin lists in MUSTER_TEAMS_ON_GITHUB_APP, through their own acting
// principal (team sharing slice 4.8) — by ONE predicate, Admits: the `github`
// connector is presented to them alone (connectors.WithVirtual's allow), and
// internal/api's github_source.go gives the App's repositories to them alone. A
// member keeps their stored connectors and has no connected repositories.
package githubapp

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/github"
)

// ConnectorName is the connector the App backs. It is the name ccd's checkout
// and git routing ask for (cmd/ccd: githubConnector) and the GitHub preset's key.
const ConnectorName = "github"

// Defaults for the hosts the connector serves. Config overrides them only in
// tests and the e2e build (a fake GitHub on loopback).
const (
	DefaultGitHost = "github.com"
	DefaultAPIHost = "api.github.com"
)

// refreshBefore is how long before its expiry a cached token is replaced. A
// token handed to a request must outlive it: a clone of a large repository can
// take minutes, and GitHub checks the token per request, not per connection.
const refreshBefore = 5 * time.Minute

// installationsTTL bounds how stale the installation list (which accounts the
// App is installed on) may be. A miss for an owner refreshes it at once.
const installationsTTL = 10 * time.Minute

// reposTTL bounds how stale the installation repository list may be. It is read
// on every repository picker render and every dispatch check, and changes only when the
// owner edits the installation's repository access on GitHub.
const reposTTL = time.Minute

// maxRepoPages caps the repository listing (100 per page).
const maxRepoPages = 30

// Access is what an agent's token may do in its repository: AccessWrite (the
// default) or AccessRead. It is the ONLY input to the agent mint's permission
// levels (agentMintRequest).
type Access string

const (
	// AccessWrite: contents + pull_requests write, checks + statuses read.
	AccessWrite Access = "write"
	// AccessRead: contents, pull_requests, checks and statuses all read.
	AccessRead Access = "read"
)

// ParseAccess reads an access mode as the operator wrote it: "" (unset) is
// AccessWrite, so a deployment that never set it is unchanged; "read" and
// "write" (any case, surrounding space ignored) are themselves; anything else
// is an error — a typo must never fall back to a wider grant.
func ParseAccess(v string) (Access, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", string(AccessWrite):
		return AccessWrite, nil
	case string(AccessRead):
		return AccessRead, nil
	}
	return "", fmt.Errorf("%q is not an access mode: want %q or %q", v, AccessRead, AccessWrite)
}

// Scope is what an agent's installation token may do in its own repository in
// mode m, as every user-visible description of the connector says it (the
// Connectors tab, the approve card, connector_requests_list, the boot banner).
// It is derived from the same permission levels the mint asks for, so the text
// cannot claim a level the token does not carry.
func (m Access) Scope() string {
	p := agentMintRequest("", m).Permissions
	if p.Contents == "read" && p.PullRequests == "read" && p.Checks == "read" && p.Statuses == "read" {
		return "READ ONLY: Contents, Pull requests, Checks and Commit statuses read — no push, no merge, no pull-request write"
	}
	return "Contents and Pull requests " + levelWords(p.Contents) + ", Checks and Commit statuses " + levelWords(p.Checks)
}

func levelWords(level string) string {
	switch level {
	case "write":
		return "read and write"
	case "read":
		return "read"
	}
	return level
}

// Config is what New needs.
type Config struct {
	AppID      int64
	PrivateKey *rsa.PrivateKey
	// Access is the agent tokens' permission mode; "" means AccessWrite. New
	// refuses any other value.
	Access Access
	// Accounts are the GitHub accounts (users or organizations) whose
	// installations are used, matched by ID. REQUIRED: New refuses an empty
	// list or an entry with no ID, because the App is installable by anyone.
	Accounts []Account
	// BaseURL is the REST API base; "" means github's (github.APIBaseURL()).
	BaseURL string
	// GitHost and APIHost are the hosts the connector serves; "" means
	// DefaultGitHost / DefaultAPIHost.
	GitHost, APIHost string
	HTTP             *http.Client
	Now              func() time.Time
	Logger           *log.Logger
}

// App is a configured GitHub App.
type App struct {
	cfg Config

	mintMu sync.Mutex // serialises mints: one token per key at a time

	mu         sync.Mutex
	installs   []installation
	installsAt time.Time
	tokens     map[tokenKey]token
	repos      []github.Repo
	reposAt    time.Time
	ignored    map[string]bool  // logins of non-allowlisted installations, logged once
	renamed    map[int64]string // allowlisted id -> its login on GitHub, when it differs from the listed one
	problems   map[int64]string // per agent: the last mint's failure
	global     string           // the last App-JWT call's failure (auth, rate limit)
}

type installation struct {
	ID      int64 `json:"id"`
	Account struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		// Type is "User" or "Organization" for the accounts the allowlist's
		// ids name; an Enterprise installation's account id is from another
		// numbering space and must never match one (allowed).
		Type string `json:"type"`
	} `json:"account"`
}

// Account is one allowlisted GitHub account: its immutable numeric ID (what is
// matched) and the login it was listed under (a label, and the rename check).
type Account struct {
	Login string
	ID    int64
}

// tokenKey names a cached token: an agent's repository token (agent > 0) in
// one access mode, an installation's listing token (agent == 0, repo ==
// "installation:<id>", access ""), or muster's pull-request read token for one
// repository (agent == 0, repo == "pr-read:<owner>/<name>"). The mode is part of the key, so a write
// token cached for an agent is never served to a read-only request of the same
// agent (an agent that became an officer instance).
type tokenKey struct {
	agent  int64
	repo   string
	access Access
}

type token struct {
	value   string
	expires time.Time
}

// New builds an App. It makes no network call; Check does.
func New(cfg Config) (*App, error) {
	if cfg.AppID <= 0 {
		return nil, errors.New("githubapp: the App ID must be a positive integer")
	}
	if cfg.PrivateKey == nil {
		return nil, errors.New("githubapp: no private key")
	}
	if len(cfg.Accounts) == 0 {
		return nil, errors.New("githubapp: no allowlisted accounts: anyone can install a public App, so the " +
			"accounts whose installations are used must be named")
	}
	for _, acc := range cfg.Accounts {
		if acc.ID <= 0 {
			return nil, fmt.Errorf("githubapp: allowlisted account %q has no numeric ID: a login alone can be "+
				"renamed and re-registered by someone else", acc.Login)
		}
	}
	switch cfg.Access {
	case "":
		cfg.Access = AccessWrite
	case AccessWrite, AccessRead:
	default:
		return nil, fmt.Errorf("githubapp: unknown access mode %q (want %q or %q)", cfg.Access, AccessRead, AccessWrite)
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = github.APIBaseURL()
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.GitHost == "" {
		cfg.GitHost = DefaultGitHost
	}
	if cfg.APIHost == "" {
		cfg.APIHost = DefaultAPIHost
	}
	cfg.GitHost, cfg.APIHost = strings.ToLower(cfg.GitHost), strings.ToLower(cfg.APIHost)
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &App{cfg: cfg, tokens: map[tokenKey]token{}, problems: map[int64]string{}, ignored: map[string]bool{},
		renamed: map[int64]string{}}, nil
}

// AppID is the configured App ID.
func (a *App) AppID() int64 { return a.cfg.AppID }

// Access is the agent tokens' permission mode (never "").
func (a *App) Access() Access { return a.cfg.Access }

// allowed reports whether in's ACCOUNT ID is on the allowlist. A matching id
// under a different login (a rename) is allowed, and recorded once (Renames).
// A matching login under a different id is NOT allowed: that is a different
// account that took a freed name.
func (a *App) allowed(in installation) bool {
	if in.Account.Type != "User" && in.Account.Type != "Organization" {
		return false // an Enterprise (or unknown) account: its id is not a user/org id
	}
	for _, acc := range a.cfg.Accounts {
		if acc.ID != in.Account.ID {
			continue
		}
		if !strings.EqualFold(acc.Login, in.Account.Login) {
			a.mu.Lock()
			first := a.renamed[acc.ID] != in.Account.Login
			a.renamed[acc.ID] = in.Account.Login
			a.mu.Unlock()
			if first && a.cfg.Logger != nil {
				a.cfg.Logger.Printf("github app: allowlisted account %d is listed as %q but is now %q on GitHub "+
					"(renamed); it is still used — update MUSTER_GITHUB_APP_ACCOUNTS to %s:%d", acc.ID, acc.Login,
					in.Account.Login, in.Account.Login, acc.ID)
			}
		}
		return true
	}
	return false
}

// listed reports whether login is the listed label of an allowlisted account
// (for an error message only; never an authorisation).
func (a *App) listed(login string) bool {
	for _, acc := range a.cfg.Accounts {
		if strings.EqualFold(acc.Login, login) {
			return true
		}
	}
	return false
}

// Renames are the allowlisted accounts whose login on GitHub differs from the
// listed one, as "listed→current (id)", sorted.
func (a *App) Renames() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, acc := range a.cfg.Accounts {
		if now, ok := a.renamed[acc.ID]; ok {
			out = append(out, fmt.Sprintf("%s→%s (%d)", acc.Login, now, acc.ID))
		}
	}
	sort.Strings(out)
	return out
}

// --- the connector ---------------------------------------------------------------

// Hosts are the git and API hosts this App's connector serves (lowercase).
// A nil App has none ("" "", which a caller reads as the defaults).
func (a *App) Hosts() (git, api string) {
	if a == nil {
		return "", ""
	}
	return a.cfg.GitHost, a.cfg.APIHost
}

// Describe is the `github` connector's public description: the same hosts and
// auth shape as the GitHub preset (basic, username x-access-token — the one
// shape both git over HTTPS and the REST API accept), with no stored secret.
func (a *App) Describe() connectors.Connector {
	return connectors.Connector{
		Name:      ConnectorName,
		Platform:  "github-app",
		Hosts:     []string{a.cfg.APIHost, a.cfg.GitHost},
		Scheme:    connectors.SchemeBasic,
		Username:  "x-access-token",
		CreatedAt: connectors.VirtualCreatedAt,
		UpdatedAt: connectors.VirtualCreatedAt,
	}
}

// Credential is the installation token for caller's own repository; a request
// for one of caller's read repositories (caller.ReadRepos) gets a READ-ONLY
// token for that repository; a request for ANY OTHER repository is anonymous
// (no credential at all); a request whose repository cannot be decided is
// refused (targetRepo). A path that names no repository (/graphql) is served
// with the own repository's token.
func (a *App) Credential(ctx context.Context, caller connectors.Caller, host, rest string) (string, bool, error) {
	repo := strings.TrimSpace(caller.Repo)
	if repo == "" {
		return "", false, fmt.Errorf("%w: the %s connector is backed by a GitHub App, which mints a token for the "+
			"calling agent's own repository, and agent %s was dispatched without one (an agent with no "+
			"repository, a chief, has no github access while the App is configured)", connectors.ErrTargetRefused,
			ConnectorName, caller.AgentName)
	}
	target, scoped, err := a.targetRepo(host, rest)
	if err != nil {
		return "", false, fmt.Errorf("%w: %v", connectors.ErrTargetRefused, err)
	}
	access := a.accessFor(caller)
	if scoped && !strings.EqualFold(target, repo) {
		read, ok := readRepo(caller, target)
		if !ok {
			return "", true, nil // another repository: anonymous, never the App token
		}
		// One of the caller's read repositories (an officer's read_repos): a
		// token for THAT repository, READ ONLY whatever the App's mode.
		repo, access = read, AccessRead
	}
	tok, err := a.repoToken(ctx, caller.AgentID, repo, access)
	a.mu.Lock()
	if err != nil {
		a.problems[caller.AgentID] = err.Error()
	} else {
		delete(a.problems, caller.AgentID)
	}
	a.mu.Unlock()
	return tok, false, err
}

// readRepo is the entry of caller.ReadRepos that target (as targetRepo decided
// it) names, compared without case or surrounding space as GitHub names are;
// ok false when it names none. 🔴 Its caller mints that entry's token in
// AccessRead and nothing else.
func readRepo(caller connectors.Caller, target string) (string, bool) {
	for _, r := range caller.ReadRepos {
		if r = strings.TrimSpace(r); r != "" && strings.EqualFold(r, target) {
			return r, true
		}
	}
	return "", false
}

// accessFor is the mode caller's token is minted in: AccessRead for a caller
// that asks for read only (connectors.Caller.ReadOnly — an officer instance),
// whatever this App's mode; the App's mode otherwise.
func (a *App) accessFor(caller connectors.Caller) Access {
	if caller.ReadOnly {
		return AccessRead
	}
	return a.cfg.Access
}

// Rejected drops every cached token of caller's: GitHub answered 401 to one
// (revoked, or the installation's access changed), so the next request mints.
func (a *App) Rejected(caller connectors.Caller) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k := range a.tokens {
		if k.agent == caller.AgentID {
			delete(a.tokens, k)
		}
	}
}

// Problem is the operator-facing reason the App cannot currently serve agentID:
// an App-wide failure (its credentials refused, rate limited) first, else that
// agent's last mint failure. "" when nothing is known to be wrong.
func (a *App) Problem(agentID int64) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.global != "" {
		return a.global
	}
	if agentID > 0 {
		return a.problems[agentID]
	}
	return ""
}

// targetRepo is the repository a proxied request is for, decided by
// connectors.GitHubTargetRepo on this App's hosts (the rule, and every path it
// refuses, is documented there; the standing public read decides with it too).
// scoped is false for an API path that names no repository (/graphql,
// /rate_limit, /user …): those carry the agent's token, which can reach only
// the agent's repository anyway.
func (a *App) targetRepo(host, rest string) (repo string, scoped bool, err error) {
	return connectors.GitHubTargetRepo(a.cfg.GitHost, a.cfg.APIHost, host, rest)
}

// mintRequest is the body of every agent token mint. 🔴 IT IS THE WHOLE
// PERMISSION GRANT: a field added here widens what every agent's token can do.
// The tests pin its JSON literally.
type mintRequest struct {
	Repositories []string        `json:"repositories"`
	Permissions  mintPermissions `json:"permissions"`
}

type mintPermissions struct {
	Contents     string `json:"contents"`
	PullRequests string `json:"pull_requests"`
	Checks       string `json:"checks"`
	Statuses     string `json:"statuses"`
}

// agentMintRequest is the agent mint's body for repoName in mode access. 🔴
// ANYTHING BUT AccessWrite GETS READ: the write levels are reachable only by
// naming the write mode, so an unexpected value (New refuses one anyway) can
// never widen a token.
func agentMintRequest(repoName string, access Access) mintRequest {
	p := mintPermissions{Contents: "read", PullRequests: "read", Checks: "read", Statuses: "read"}
	if access == AccessWrite {
		p.Contents, p.PullRequests = "write", "write"
	}
	return mintRequest{Repositories: []string{repoName}, Permissions: p}
}

// OwnToken is a token for repo with every permission THIS App was granted, for
// an App that serves one purpose of muster's own (the Lander's: internal/api
// lander.go), whose grants are that purpose's and nothing more. 🔴 NEVER FOR AN
// AGENT: agentMintRequest is the agents', and names each permission.
func (a *App) OwnToken(ctx context.Context, repo string) (string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", fmt.Errorf("%w: %q is not owner/name", connectors.ErrTargetRefused, repo)
	}
	key := tokenKey{repo: "own:" + strings.ToLower(repo)}
	a.mintMu.Lock()
	defer a.mintMu.Unlock()
	if t, ok := a.cached(key); ok {
		return t, nil
	}
	inst, err := a.installationFor(ctx, owner)
	if err != nil {
		return "", err
	}
	t, err := a.mint(ctx, inst, map[string]any{"repositories": []string{name}}, "minting the App's own token for "+repo)
	if err != nil {
		return "", err
	}
	a.store(key, t)
	return t.value, nil
}

// listingMintRequest is the body of the installation-wide token muster itself
// uses to LIST repositories and read a default branch. Metadata read only: it
// can see which repositories exist, and nothing in them. It is never injected
// into an agent's request.
var listingMintRequest = map[string]any{"permissions": map[string]string{"metadata": "read"}}

// repoToken returns a cached or freshly minted token for agentID's repo, in
// mode access.
func (a *App) repoToken(ctx context.Context, agentID int64, repo string, access Access) (string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", fmt.Errorf("%w: %q is not owner/name", connectors.ErrTargetRefused, repo)
	}
	key := tokenKey{agent: agentID, repo: strings.ToLower(repo), access: access}
	if t, ok := a.cached(key); ok {
		return t, nil
	}
	a.mintMu.Lock()
	defer a.mintMu.Unlock()
	if t, ok := a.cached(key); ok {
		return t, nil
	}
	inst, err := a.installationFor(ctx, owner)
	if err != nil {
		return "", err
	}
	t, err := a.mint(ctx, inst, agentMintRequest(name, access), "minting a token for "+repo)
	if err != nil {
		return "", err
	}
	a.store(key, t)
	return t.value, nil
}

// listingToken is the installation's metadata-read token (see listingMintRequest).
func (a *App) listingToken(ctx context.Context, inst installation) (string, error) {
	key := tokenKey{repo: "installation:" + strconv.FormatInt(inst.ID, 10)}
	if t, ok := a.cached(key); ok {
		return t, nil
	}
	a.mintMu.Lock()
	defer a.mintMu.Unlock()
	if t, ok := a.cached(key); ok {
		return t, nil
	}
	t, err := a.mint(ctx, inst, listingMintRequest, "minting a listing token for "+inst.Account.Login)
	if err != nil {
		return "", err
	}
	a.store(key, t)
	return t.value, nil
}

func (a *App) cached(k tokenKey) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.tokens[k]
	if !ok || !a.cfg.Now().Before(t.expires.Add(-refreshBefore)) {
		return "", false
	}
	return t.value, true
}

// store caches t, and drops every cached token past its expiry, so the map is
// bounded by the agents active in the last hour (a deleted agent's tokens go
// with the rest).
func (a *App) store(k tokenKey, t token) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	for kk, tt := range a.tokens {
		if !now.Before(tt.expires) {
			delete(a.tokens, kk)
		}
	}
	a.tokens[k] = t
}

// mint calls POST /app/installations/{id}/access_tokens with body.
func (a *App) mint(ctx context.Context, inst installation, body any, op string) (token, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return token{}, err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	u := a.cfg.BaseURL + "/app/installations/" + strconv.FormatInt(inst.ID, 10) + "/access_tokens"
	if err := a.appCall(ctx, http.MethodPost, u, raw, &out, op, inst.Account.Login); err != nil {
		return token{}, err
	}
	if out.Token == "" || out.ExpiresAt.IsZero() {
		return token{}, fmt.Errorf("GitHub's answer while %s carried no token or no expiry", op)
	}
	return token{value: out.Token, expires: out.ExpiresAt}, nil
}

// installationFor is the installation on owner's account.
func (a *App) installationFor(ctx context.Context, owner string) (installation, error) {
	for attempt := 0; attempt < 2; attempt++ {
		list, err := a.installations(ctx, attempt > 0)
		if err != nil {
			return installation{}, err
		}
		for _, in := range list {
			if strings.EqualFold(in.Account.Login, owner) {
				return in, nil
			}
		}
	}
	if !a.listed(owner) {
		return installation{}, fmt.Errorf("%s is not on MUSTER_GITHUB_APP_ACCOUNTS (or is not the account "+
			"it lists by id), so the GitHub App does not serve its repositories", owner)
	}
	return installation{}, fmt.Errorf("the GitHub App (ID %d) is not installed on %s: install it there "+
		"(github.com/apps/<app>/installations/new) and give it access to the repository", a.cfg.AppID, owner)
}

// installations lists the App's installations (or the pinned one), cached.
func (a *App) installations(ctx context.Context, force bool) ([]installation, error) {
	a.mu.Lock()
	if !force && a.installs != nil && a.cfg.Now().Sub(a.installsAt) < installationsTTL {
		list := a.installs
		a.mu.Unlock()
		return list, nil
	}
	a.mu.Unlock()
	list := []installation{}
	for page := 1; page <= 10; page++ {
		var batch []installation
		u := a.cfg.BaseURL + "/app/installations?per_page=100&page=" + strconv.Itoa(page)
		if err := a.appCall(ctx, http.MethodGet, u, nil, &batch, "listing the App's installations", ""); err != nil {
			return nil, err
		}
		// 🔴 THE ALLOWLIST IS APPLIED HERE, AT THE ONE SOURCE every reader
		// (repository listing, minting, default branch) takes installations from.
		for _, in := range batch {
			if a.allowed(in) {
				list = append(list, in)
				continue
			}
			a.mu.Lock()
			first := !a.ignored[strings.ToLower(in.Account.Login)]
			a.ignored[strings.ToLower(in.Account.Login)] = true
			a.mu.Unlock()
			if first && a.cfg.Logger != nil {
				a.cfg.Logger.Printf("github app: ignoring the installation on %q: not on MUSTER_GITHUB_APP_ACCOUNTS",
					in.Account.Login)
			}
		}
		if len(batch) < 100 {
			break
		}
	}
	a.mu.Lock()
	a.installs, a.installsAt = list, a.cfg.Now()
	a.mu.Unlock()
	return list, nil
}

// Check lists the (allowlisted) installations, recording the outcome as the
// App-wide problem.
// internal/cmd/server runs it once at boot, in the background.
func (a *App) Check(ctx context.Context) ([]string, error) {
	list, err := a.installations(ctx, true)
	if err != nil {
		return nil, err
	}
	logins := make([]string, 0, len(list))
	for _, in := range list {
		logins = append(logins, in.Account.Login)
	}
	return logins, nil
}

// appCall makes a request authenticated as the App (its JWT) and decodes a 2xx
// answer into out. Its outcome sets or clears the App-wide problem when it is
// one (auth, rate limit), since those affect every agent.
func (a *App) appCall(ctx context.Context, method, u string, body []byte, out any, op, account string) error {
	jwt, err := appJWT(a.cfg.AppID, a.cfg.PrivateKey, a.cfg.Now())
	if err != nil {
		return err
	}
	err = a.do(ctx, method, u, "Bearer "+jwt, body, out, op, account)
	a.mu.Lock()
	var ae *apiError
	switch {
	case err == nil:
		a.global = ""
	case errors.As(err, &ae) && ae.appWide():
		a.global = err.Error()
	}
	a.mu.Unlock()
	return err
}

func (a *App) do(ctx context.Context, method, u, auth string, body []byte, out any, op, account string) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.cfg.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach GitHub while %s: %v", op, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return newAPIError(resp, raw, op, account, a.cfg.AppID, a.cfg.Now())
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("GitHub's answer while %s is not the expected JSON: %v", op, err)
	}
	return nil
}

// --- repositories ---------------------------------------------------------------

// Repos lists every repository the App's installation(s) can access — the Repos
// tab, the dispatch pickers and every connected-repository check.
func (a *App) Repos(ctx context.Context) ([]github.Repo, error) {
	a.mu.Lock()
	if a.repos != nil && a.cfg.Now().Sub(a.reposAt) < reposTTL {
		list := a.repos
		a.mu.Unlock()
		return list, nil
	}
	a.mu.Unlock()
	insts, err := a.installations(ctx, false)
	if err != nil {
		return nil, err
	}
	all := []github.Repo{}
	for _, in := range insts {
		tok, err := a.listingToken(ctx, in)
		if err != nil {
			return nil, err
		}
		got := 0
		for page := 1; page <= maxRepoPages; page++ {
			var batch struct {
				TotalCount   int           `json:"total_count"`
				Repositories []github.Repo `json:"repositories"`
			}
			u := a.cfg.BaseURL + "/installation/repositories?per_page=100&page=" + strconv.Itoa(page)
			if err := a.do(ctx, http.MethodGet, u, "token "+tok, nil, &batch,
				"listing the repositories of the installation on "+in.Account.Login, in.Account.Login); err != nil {
				return nil, err
			}
			all = append(all, batch.Repositories...)
			got += len(batch.Repositories)
			if len(batch.Repositories) < 100 || got >= batch.TotalCount {
				break
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return strings.ToLower(all[i].FullName) < strings.ToLower(all[j].FullName) })
	a.mu.Lock()
	a.repos, a.reposAt = all, a.cfg.Now()
	a.mu.Unlock()
	return all, nil
}

// DefaultBranch reads repo's default branch with the installation's listing token.
func (a *App) DefaultBranch(ctx context.Context, repo string) (string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", fmt.Errorf("%q is not owner/name", repo)
	}
	inst, err := a.installationFor(ctx, owner)
	if err != nil {
		return "", err
	}
	tok, err := a.listingToken(ctx, inst)
	if err != nil {
		return "", err
	}
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := a.do(ctx, http.MethodGet, a.cfg.BaseURL+"/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(name), "token "+tok, nil, &r,
		"reading "+repo, owner); err != nil {
		return "", err
	}
	return r.DefaultBranch, nil
}

// PRState is a pull request's state as GitHub reports it: State "open" or
// "closed", and Merged when a closed one was merged. HeadSHA is its head
// commit ("" when GitHub names none), ClosedAt when it was closed (merged or
// not; zero while open, or when GitHub names no time).
type PRState struct {
	State    string
	Merged   bool
	HeadSHA  string
	ClosedAt time.Time
	// Title is the pull request's title as GitHub has it: text its author
	// wrote, so a reader escapes it and treats it as untrusted.
	Title string
	// HeadRef is the head's branch name (without refs/heads/), HeadRepo the
	// owner/name of the repository that branch is on ("" when GitHub names
	// none: a deleted fork), BaseRepo the pull request's own repository's
	// owner/name. HeadRepo == BaseRepo (case-insensitively) is a pull request
	// from a branch of the same repository. A job's worktree reads them when
	// its pull ref lags (internal/agentprovision, "THE LAGGING PULL REF").
	HeadRef, HeadRepo, BaseRepo string
}

// pullJSON is the part of GitHub's pull-request JSON (GET
// /repos/{owner}/{name}/pulls/{n}) a PRState is read from (prState): the one
// parser for both reads of it, the App's (PullRequestState) and the
// unauthenticated one (PublicPullRequestState).
type pullJSON struct {
	State  string `json:"state"`
	Merged bool   `json:"merged"`
	Head   struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
	ClosedAt *time.Time `json:"closed_at"`
	Title    string     `json:"title"`
}

// prState is r as a PRState, refusing a state other than open or closed.
func prState(r pullJSON, repo string, n int64) (PRState, error) {
	if r.State != "open" && r.State != "closed" {
		return PRState{}, fmt.Errorf("GitHub's answer for %s pull request #%d has state %q", repo, n, r.State)
	}
	st := PRState{State: r.State, Merged: r.Merged, Title: r.Title, HeadRef: r.Head.Ref, BaseRepo: r.Base.Repo.FullName}
	if r.Head.Repo != nil {
		st.HeadRepo = r.Head.Repo.FullName
	}
	if validCommitSHA(r.Head.SHA) {
		st.HeadSHA = r.Head.SHA
	}
	if r.ClosedAt != nil && r.State == "closed" {
		st.ClosedAt = r.ClosedAt.UTC()
	}
	return st, nil
}

// splitPull splits repo into owner and name, refusing a malformed one or n <= 0.
func splitPull(repo string, n int64) (owner, name string, err error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") || n <= 0 {
		return "", "", fmt.Errorf("%q #%d is not owner/name and a pull request number", repo, n)
	}
	return owner, name, nil
}

// pullURL is pull request n of owner/name under the API base.
func pullURL(base, owner, name string, n int64) string {
	return base + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/pulls/" + strconv.FormatInt(n, 10)
}

// PublicPullRequestState reads pull request n of repo from the API at base
// with NO credential, through client, and parses it as PullRequestState does.
// GitHub answers it for a PUBLIC repository only (rate-limited per address);
// every failure is an error. A job's worktree falls back to it when there is no
// App or the App cannot read the repository (internal/cmd/server
// jobPullHeads).
func PublicPullRequestState(ctx context.Context, client *http.Client, base, repo string, n int64) (PRState, error) {
	owner, name, err := splitPull(repo, n)
	if err != nil {
		return PRState{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pullURL(strings.TrimRight(base, "/"), owner, name, n), nil)
	if err != nil {
		return PRState{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := client.Do(req)
	if err != nil {
		return PRState{}, fmt.Errorf("could not reach GitHub while reading %s pull request #%d: %v", repo, n, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return PRState{}, fmt.Errorf("GitHub answered %d reading %s pull request #%d without a credential", resp.StatusCode, repo, n)
	}
	var r pullJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return PRState{}, fmt.Errorf("GitHub's answer for %s pull request #%d is not the expected JSON: %v", repo, n, err)
	}
	return prState(r, repo, n)
}

// prReadMintRequest is the body of the token muster itself uses to read one
// repository's pull requests (PullRequestState): that repository only, metadata
// and pull requests READ. A pull request of a PRIVATE repository is a 404 to a
// metadata-only token (listingMintRequest), so the listing token cannot serve
// this read. It is never injected into an agent's request.
func prReadMintRequest(name string) map[string]any {
	return map[string]any{"repositories": []string{name},
		"permissions": map[string]string{"metadata": "read", "pull_requests": "read"}}
}

// ErrMintBusy is a pull-request read refused because another token is being
// minted: PullRequestState never waits on the mint lock, so its caller's
// deadline bounds the whole read (the caller reads it as "unknown").
var ErrMintBusy = errors.New("githubapp: another token is being minted; not waiting for it")

// prReadToken returns a cached or freshly minted prReadMintRequest token for
// repo. Unlike repoToken and listingToken it does NOT wait for the mint lock:
// a mint in progress (up to the HTTP client's timeout) would otherwise outlast
// the caller's deadline, so a busy lock is ErrMintBusy at once.
func (a *App) prReadToken(ctx context.Context, owner, name string) (string, error) {
	return a.scopedReadToken(ctx, owner, name, "pr-read:", prReadMintRequest(name), "minting a pull-request read token for "+owner+"/"+name)
}

// scopedReadToken is prReadToken's shape for any of muster's own one-repository
// read tokens (the pull-request read): cached under prefix+repo,
// minted with req, never waiting for the mint lock.
func (a *App) scopedReadToken(ctx context.Context, owner, name, prefix string, req map[string]any, op string) (string, error) {
	key := tokenKey{repo: prefix + strings.ToLower(owner+"/"+name)}
	if t, ok := a.cached(key); ok {
		return t, nil
	}
	if !a.mintMu.TryLock() {
		return "", ErrMintBusy
	}
	defer a.mintMu.Unlock()
	if t, ok := a.cached(key); ok {
		return t, nil
	}
	inst, err := a.installationFor(ctx, owner)
	if err != nil {
		return "", err
	}
	t, err := a.mint(ctx, inst, req, op)
	if err != nil {
		return "", err
	}
	a.store(key, t)
	return t.value, nil
}

// PullRequestState reads pull request n of repo with a token limited to that
// repository and pull requests read (prReadToken): muster's own server-side
// read, never handed to an agent. Every failure — a repository whose owner has
// no allowlisted installation, a 404, a 5xx, ctx's deadline, a busy mint lock —
// is an error, which the caller reads as "unknown".
func (a *App) PullRequestState(ctx context.Context, repo string, n int64) (PRState, error) {
	owner, name, err := splitPull(repo, n)
	if err != nil {
		return PRState{}, err
	}
	tok, err := a.prReadToken(ctx, owner, name)
	if err != nil {
		return PRState{}, err
	}
	var r pullJSON
	if err := a.do(ctx, http.MethodGet, pullURL(a.cfg.BaseURL, owner, name, n), "token "+tok, nil, &r,
		"reading "+repo+" pull request #"+strconv.FormatInt(n, 10), owner); err != nil {
		return PRState{}, err
	}
	return prState(r, repo, n)
}

// validCommitSHA reports whether s is a full hex commit id (40 for SHA-1, 64
// for SHA-256): the only head PRState passes on.
func validCommitSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// prCommitPages bounds PullRequestCommits: GitHub lists at most 250 commits of
// a pull request, 100 a page.
const prCommitPages = 3

// PullRequestCommits lists pull request n's commit shas, oldest first, with
// the same repository-limited read token as PullRequestState (pull requests
// read). A force-pushed-away head is not among them. Every failure is an
// error, which the caller reads as "order unknown".
func (a *App) PullRequestCommits(ctx context.Context, repo string, n int64) ([]string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") || n <= 0 {
		return nil, fmt.Errorf("%q #%d is not owner/name and a pull request number", repo, n)
	}
	tok, err := a.prReadToken(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	var out []string
	for page := 1; page <= prCommitPages; page++ {
		var r []struct {
			SHA string `json:"sha"`
		}
		if err := a.do(ctx, http.MethodGet, a.cfg.BaseURL+"/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(name)+"/pulls/"+
			strconv.FormatInt(n, 10)+"/commits?per_page=100&page="+strconv.Itoa(page), "token "+tok, nil, &r,
			"listing "+repo+" pull request #"+strconv.FormatInt(n, 10)+"'s commits", owner); err != nil {
			return nil, err
		}
		for _, c := range r {
			out = append(out, c.SHA)
		}
		if len(r) < 100 {
			break
		}
	}
	return out, nil
}

// ListPullRequests lists agentID's own repository's pull requests with that
// agent's repository token (server-side; the worker tool returns only the list).
func (a *App) ListPullRequests(ctx context.Context, agentID int64, repo, state string) ([]github.PullRequest, error) {
	tok, err := a.repoToken(ctx, agentID, repo, a.cfg.Access)
	if err != nil {
		return nil, err
	}
	return github.ListPullRequestsAt(ctx, a.cfg.BaseURL, tok, repo, state)
}

// Slug reads the App's own slug (GET /app, as the App). The App's bot account
// is `<slug>[bot]`: the identity its pull requests are authored by, which a
// shipping officer's merge gate compares against (internal/officership).
// Read fresh on every call — a renamed App changes its slug.
func (a *App) Slug(ctx context.Context) (string, error) {
	var out struct {
		Slug string `json:"slug"`
	}
	if err := a.appCall(ctx, http.MethodGet, a.cfg.BaseURL+"/app", nil, &out, "reading the App", ""); err != nil {
		return "", err
	}
	if out.Slug == "" {
		return "", errors.New("GitHub's answer for the App carried no slug")
	}
	return out.Slug, nil
}

// BotUserID reads the user id of the App's bot account, `<slug>[bot]` (GET
// /users/<slug>[bot]): the id GitHub's noreply address for the bot carries,
// `<id>+<slug>[bot]@users.noreply.github.com`. The read is PUBLIC and sent
// with no credential (an App's JWT cannot read /users), so it counts against
// the unauthenticated rate limit: call it rarely.
func (a *App) BotUserID(ctx context.Context, slug string) (int64, error) {
	u := a.cfg.BaseURL + "/users/" + url.PathEscape(slug+"[bot]")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := a.cfg.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("could not reach GitHub while reading the App's bot user: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return 0, fmt.Errorf("GitHub answered %d reading the App's bot user %s[bot]", resp.StatusCode, slug)
	}
	var out struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, fmt.Errorf("GitHub's answer for the App's bot user is not the expected JSON: %v", err)
	}
	if out.ID <= 0 || !strings.EqualFold(out.Login, slug+"[bot]") || out.Type != "Bot" {
		return 0, fmt.Errorf("GitHub's answer for %s[bot] is not that bot account (login %q, type %q, id %d)", slug, out.Login, out.Type, out.ID)
	}
	return out.ID, nil
}

// CreatedAt reads when the App was created (GET /app's created_at, as the
// App): no pull request of its bot is older, so a shipping officer's listing
// of them stops there (internal/officership REST.OfficerPRs). An answer
// without it is an error, never a zero time.
func (a *App) CreatedAt(ctx context.Context) (time.Time, error) {
	var out struct {
		CreatedAt time.Time `json:"created_at"`
	}
	if err := a.appCall(ctx, http.MethodGet, a.cfg.BaseURL+"/app", nil, &out, "reading the App", ""); err != nil {
		return time.Time{}, err
	}
	if out.CreatedAt.IsZero() {
		return time.Time{}, errors.New("GitHub's answer for the App carried no created_at")
	}
	return out.CreatedAt, nil
}

// RepoToken is a token for repo minted in the App's own mode, for muster's
// own server-side calls on a shipping officer's behalf (merge, tag). It is
// never injected into an agent's request: the proxy takes its credential from
// Credential (or a connectors.Gate), not from here.
func (a *App) RepoToken(ctx context.Context, repo string) (string, error) {
	return a.repoToken(ctx, 0, repo, a.cfg.Access)
}
