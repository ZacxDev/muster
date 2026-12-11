package connectors

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// A VIRTUAL CONNECTOR is one whose credential is not a stored secret but is
// produced per request by something muster holds — today the GitHub App
// (internal/githubapp), which mints a short-lived installation token limited to
// the calling agent's own repository.
//
// 🔴 IT IS PRESENTED THROUGH THE SAME [Store] AS EVERY OTHER CONNECTOR, AND THAT
// IS THE POINT. Every reader that asks "does connector X exist" — the agent's
// GET /agent/connectors/{name} (which ccd's git routing and clone retry read),
// the operator's request card (Approve vs "Enter credential…"), the approve
// route's existence check, the Connectors tab list — goes through
// GetConnector/ListConnectors. Wrapping the store ([WithVirtual]) answers all of
// them in one place, so a request filed BEFORE the virtual connector existed
// becomes approvable the moment it does, with nothing re-filed and no row edited.
// The grant flow is untouched: a grant names its connector BY NAME
// (connector_grants.connector_name, not a foreign key), and the owner's
// approval is shared by their agents on the SAME repository only (a standing
// grant keyed on SourceApp and the repository: StandingRepo, migration 0043).
//
// 🔴 IT EXISTS ONLY FOR THE PRINCIPALS allow ADMITS. The App is the
// deployment's, so on a multi-user muster it is the admin's — and the listed
// teams' own (internal/cmd/server passes githubapp.Admits: an admin, or the team
// acting principal of a team in MUSTER_TEAMS_ON_GITHUB_APP): every reader runs under the principal of
// the user it acts for — the agent's OWNER on the agent routes and the proxy,
// the approver on the approve route, who row-level security makes the grant's
// owner — and a member sees exactly the store beneath, as if no App were
// configured. A member's agent therefore never gets
// an App token, and its github request is never approvable through the App.
//
// 🔴 A VIRTUAL NAME SHADOWS A STORED ROW OF THE SAME NAME, for an admitted
// principal: its stored `github` (a personal access token) is not listed or
// used, and cannot be created, rotated or deleted while the App is configured.
// Its row is not touched. Grants record which of the two they were approved
// for (Grant.Source), so switching between them re-opens the approval
// ([ReconcileGrant]) rather than silently changing what an approval grants.

// Virtual is a connector whose credential is minted per request.
type Virtual interface {
	// Describe is the connector's public description. Its Name is the name it
	// answers to; its Hosts are the allowlist the proxy enforces BEFORE asking for
	// a credential.
	Describe() Connector
	// Credential returns the secret to inject for caller's request to host/rest
	// (rest as the proxy received it: escaped, no leading slash). host is already
	// on Describe().Hosts. anonymous=true means forward the request with NO
	// credential at all (secret is then ""). A request the connector refuses for
	// this caller is [ErrTargetRefused]; any other error means no credential
	// could be produced, and its text is shown to the agent and the operator, so
	// it must never carry a secret.
	Credential(ctx context.Context, caller Caller, host, rest string) (secret string, anonymous bool, err error)
	// Rejected tells the connector the upstream answered 401 to a request that
	// carried the secret Credential returned for caller, so a cached credential
	// can be dropped.
	Rejected(caller Caller)
	// Problem is the operator-facing reason this connector cannot currently serve
	// agentID (0: any agent), or "" when nothing is known to be wrong.
	Problem(agentID int64) string
}

// ErrTargetRefused is a virtual connector's refusal of one request's target.
var ErrTargetRefused = errors.New("connectors: refused for this agent")

// ErrManaged refuses an operator write to a virtual connector's name.
var ErrManaged = fmt.Errorf("%w: this connector is provided by the server's configuration", ErrInvalid)

// WithVirtual returns s with v presented as a connector named
// v.Describe().Name to the principals allow admits (see the file comment). A
// nil v returns s unchanged; a nil allow admits nobody.
func WithVirtual(s Store, v Virtual, allow func(context.Context) bool) Store {
	if v == nil {
		return s
	}
	if allow == nil {
		allow = func(context.Context) bool { return false }
	}
	return &virtualStore{Store: s, v: v, name: v.Describe().Name, allow: allow}
}

// VirtualOf returns the virtual connector s presents under name to ctx's
// principal, if any. The proxy uses it to take the credential from the
// connector rather than from the sealed-secret table; the UI uses it to mark the
// connector as managed.
//
// Wrappers nest (the GitHub App's, then kube-read's: KubeReadVirtual), so it
// looks through each in turn: the outer one answering for its own name only,
// as every virtualStore method does.
func VirtualOf(ctx context.Context, s Store, name string) (Virtual, bool) {
	for {
		vs, ok := s.(*virtualStore)
		if !ok {
			return nil, false
		}
		if vs.name == name {
			if !vs.allow(ctx) {
				return nil, false
			}
			return vs.v, true
		}
		s = vs.Store
	}
}

// SourceFor is the credential source connector name has for ctx's principal:
// SourceApp when a virtual connector presents it, SourceStored otherwise.
func SourceFor(ctx context.Context, s Store, name string) string {
	if _, ok := VirtualOf(ctx, s, name); ok {
		return SourceApp
	}
	return SourceStored
}

// ReconcileGrant puts an approved grant back to pending when the approval no
// longer describes what the grant would now serve, and says why:
//
//   - its connector's credential source (for ctx's principal, the grant's
//     owner) is no longer the one the approval was about — the GitHub App
//     configured over a stored token, or removed from under one (0033);
//   - the agent's effective repository (repo: connectors.Caller.Repo, the
//     officer's configured `repo` for an officer instance) is not the one the
//     approval was made for (Grant.Repo, 0061) — compared without case or
//     surrounding space, as GitHub names are. An officer approved for one
//     repository and then pointed at another, or approved with none and then
//     given one, asks its owner again. For an officer with `read_repos`, repo
//     is the whole set as RepoScope writes it, so a change to either `repo`
//     or `read_repos` re-opens the grant and a reordering does not. NOT for
//     kube-read (KubeReadVirtual) or an internal_http connector
//     (InternalHTTP): what they reach is the server's configuration, never a
//     repository, so a repository change leaves their grant as it is (its
//     credential source is still compared);
//   - for an internal_http connector, the destination the approval was made
//     for (Grant.Repo holds InternalHTTP.Destination there: GrantScope) is not
//     the connector's destination now — its base URL or path prefix was
//     changed and the server restarted. A grant recorded with none (or a
//     repository) is re-opened too: it fails closed.
//
// Before any of those, an approval whose expiry has passed (Grant.ExpiredAt,
// migration 0229) is marked EXPIRED, not re-opened: nobody is prompted, and the
// agent renews it by asking again (a new request). That is checked first and
// on any role: it only ever takes access away.
//
// reason is "" when the grant is returned unchanged, else the audit line's
// why. The caller prompts the owner when the grant came back PENDING (a
// re-open), never for an expiry.
//
// 🔴 THIS IS THE ONE PLACE THE RULE LIVES; every reader that turns a grant into
// "may this agent use the connector" calls it first (Proxy.CheckAccess, the
// agent's connector status and request routes).
func ReconcileGrant(ctx context.Context, s Store, g Grant, repo string) (Grant, string, error) {
	if g.Status != StatusApproved {
		return g, "", nil
	}
	if now := time.Now(); g.ExpiredAt(now) {
		// The same instant marks it, so the row is marked whenever Usable
		// would refuse it (ONE CLOCK: ExpireGrant).
		ng, expired, err := s.ExpireGrant(ctx, g.ID, now)
		if err != nil {
			return g, "", err
		}
		if !expired {
			// The row changed under us (revoked, re-opened): returned as it now is.
			return ng, "", nil
		}
		return ng, ExpiredReason(*g.ExpiresAt), nil
	}
	// 🔴 NEVER ON A FALLBACK ROLE. When the principal's role could not be read it
	// acts as member, and for an admin that makes the App connector vanish —
	// SourceFor would answer "stored" and this would re-open every App approval
	// over one database blip. The grant is left as it is; the next request with
	// a readable role decides.
	if p, ok := authz.From(ctx); ok && p.RoleUncertain {
		return g, "", nil
	}
	src := g.Source
	if src == "" {
		src = SourceStored
	}
	reason := ""
	switch {
	case src != SourceFor(ctx, s, g.Connector):
		reason = ReopenedSourceChanged
	case !sameDestination(ctx, s, g):
		reason = ReopenedDestinationChanged
	case !SameRepo(g.Repo, repo) && !repoIndependent(ctx, s, g.Connector):
		reason = reopenedRepoChanged(g.Repo, repo)
	default:
		return g, "", nil
	}
	ng, reopened, err := s.ReopenGrant(ctx, g.ID)
	if err != nil || !reopened {
		return ng, "", err
	}
	return ng, reason, nil
}

// repoIndependent reports whether connector name is, for ctx's principal, a
// virtual connector whose grant has nothing to do with a repository: kube-read
// and every internal_http connector (their reach is the server's
// configuration, never the agent's repository).
func repoIndependent(ctx context.Context, s Store, name string) bool {
	v, ok := VirtualOf(ctx, s, name)
	return ok && (IsKubeRead(v) || IsInternalHTTP(v))
}

// GrantScope is what an approval of connector, for an agent whose effective
// repository scope is repo (RepoScope), is recorded as being FOR (Grant.Repo,
// DecideGrantFrom's repo): the connector's Destination for an internal_http
// connector, whose reach is the server's configuration, and repo for every
// other. 🔴 ONE PLACE: the approval writes it and ReconcileGrant compares
// against it (sameDestination).
func GrantScope(ctx context.Context, s Store, connector, repo string) string {
	if ih, ok := InternalHTTPOf(ctx, s, connector); ok {
		return ih.Destination()
	}
	return repo
}

// sameDestination reports whether g, for an internal_http connector, was
// approved for the connector's current destination; true for every other
// connector (it has none).
func sameDestination(ctx context.Context, s Store, g Grant) bool {
	ih, ok := InternalHTTPOf(ctx, s, g.Connector)
	return !ok || strings.TrimSpace(g.Repo) == ih.Destination()
}

// ReopenedDestinationChanged is ReconcileGrant's reason for an internal_http
// grant approved for another destination. It names neither: an address is
// never in an agent-visible line.
const ReopenedDestinationChanged = "re-opened: the connector's configured service (base URL or path prefix) changed"

// ExpiredReason is ReconcileGrant's audit line for a grant it marked expired.
func ExpiredReason(at time.Time) string {
	return "expired: the approval ran until " + at.UTC().Format(time.RFC3339) + "; the agent may ask again to renew it"
}

// ReopenedSourceChanged is ReconcileGrant's reason for a changed credential
// source.
const ReopenedSourceChanged = "re-opened: the connector's credential source changed"

func reopenedRepoChanged(was, now string) string {
	name := func(r string) string {
		if strings.TrimSpace(r) == "" {
			return "no repository"
		}
		return strings.TrimSpace(r)
	}
	return "re-opened: the agent's repository changed (approved for " + name(was) + ", now " + name(now) + ")"
}

// RepoScope is the repository SET a grant is approved for (Grant.Repo, and
// ReconcileGrant's repo): the caller's own repository and its further
// read-only ones (Caller.ReadRepos, an officer's `read_repos`), as ONE
// canonical string.
//
//   - With no read repositories it is repo itself, trimmed — byte-for-byte
//     what every approval before read_repos recorded, so adding this changed
//     no existing grant's key and re-opened nothing.
//   - Otherwise it is "<repo> (+ read: <a>, <b>)", the read repositories
//     trimmed, lowercased, deduplicated and SORTED: declaring the same set in
//     another order or case is the same scope and does not re-open a grant,
//     while adding, removing or changing any entry — or changing repo — does.
//
// 🔴 ONE CANONICAL FORM, ONE PLACE. The approval records it
// (api.decideConnectorGrant) and every reconcile compares against it (the
// proxy's CheckAccess, the agent routes); a door that built it differently
// would re-open every officer grant on its first use.
func RepoScope(repo string, readRepos []string) string {
	repo = strings.TrimSpace(repo)
	if len(readRepos) == 0 {
		return repo
	}
	seen := map[string]bool{}
	set := make([]string, 0, len(readRepos))
	for _, r := range readRepos {
		r = strings.ToLower(strings.TrimSpace(r))
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		set = append(set, r)
	}
	if len(set) == 0 {
		return repo
	}
	sort.Strings(set)
	return repo + " (+ read: " + strings.Join(set, ", ") + ")"
}

// SameRepo reports whether two repository names are the same repository:
// equal without case or surrounding space ("" is no repository).
func SameRepo(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

type virtualStore struct {
	Store
	v     Virtual
	name  string
	allow func(context.Context) bool
}

func (s *virtualStore) ListConnectors(ctx context.Context) ([]Connector, error) {
	list, err := s.Store.ListConnectors(ctx)
	if err != nil || !s.allow(ctx) {
		return list, err
	}
	out := make([]Connector, 0, len(list)+1)
	for _, c := range list {
		if c.Name != s.name {
			out = append(out, c)
		}
	}
	out = append(out, s.v.Describe())
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *virtualStore) GetConnector(ctx context.Context, name string) (Connector, error) {
	if name == s.name && s.allow(ctx) {
		return s.v.Describe(), nil
	}
	return s.Store.GetConnector(ctx, name)
}

func (s *virtualStore) managed(ctx context.Context, name string) error {
	if name != s.name || !s.allow(ctx) {
		return nil
	}
	return fmt.Errorf("%w (%s): it cannot be created, rotated or deleted here — unset the configuration to "+
		"manage a stored connector of that name again", ErrManaged, s.name)
}

func (s *virtualStore) CreateConnector(ctx context.Context, nc NewConnector) (Connector, error) {
	if err := s.managed(ctx, nc.Name); err != nil {
		return Connector{}, err
	}
	return s.Store.CreateConnector(ctx, nc)
}

func (s *virtualStore) RotateSecret(ctx context.Context, name, secret string) error {
	if err := s.managed(ctx, name); err != nil {
		return err
	}
	return s.Store.RotateSecret(ctx, name, secret)
}

func (s *virtualStore) DeleteConnector(ctx context.Context, name string) error {
	if err := s.managed(ctx, name); err != nil {
		return err
	}
	return s.Store.DeleteConnector(ctx, name)
}

// Credential refuses the virtual name for an admitted principal: its secret is
// per request, and only the proxy (through VirtualOf) may ask for it.
func (s *virtualStore) Credential(ctx context.Context, name string) (Connector, string, error) {
	if name == s.name && s.allow(ctx) {
		return Connector{}, "", fmt.Errorf("connectors: %s is minted per request, not stored", s.name)
	}
	return s.Store.Credential(ctx, name)
}

func (s *virtualStore) TouchConnector(ctx context.Context, name string) error {
	if name == s.name && s.allow(ctx) {
		return nil
	}
	return s.Store.TouchConnector(ctx, name)
}

// VirtualCreatedAt is a stable "created" time for a virtual connector's
// description: when this process started.
var VirtualCreatedAt = time.Now()
