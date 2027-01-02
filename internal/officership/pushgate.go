package officership

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/officers"
)

// PushGate is a shipping officer's connectors.Gate: the write filter every one
// of its instance's GitHub requests passes through in muster's connector
// proxy, and the source of the (write-capable) credential an admitted request
// carries.
//
// 🔴 IT IS AN ALLOWLIST. A read (GET, HEAD) is forwarded. A write is forwarded
// only when it is one of these, in the officer's own repository:
//
//   - git push (POST …/git-receive-pack) whose EVERY ref update targets
//     refs/heads/<prefix>… — so never the base branch, never a tag;
//   - git fetch (POST …/git-upload-pack), which writes nothing;
//   - POST /repos/{repo}/pulls with head <prefix>… and base = the base branch;
//   - PATCH /repos/{repo}/pulls/{n} of the officer's OWN pull request (its
//     App's bot authored it, its head is <prefix>…), title/body/state only —
//     never `draft`, which REST PATCH does not take: draft -> ready is the
//     officer_mark_ready tool (GraphQL, after the same own-PR gates);
//   - POST /repos/{repo}/issues/{n}/comments on its OWN pull request.
//
// Every other method, path and host shape is refused — the merge endpoint, the
// git/refs and git/tags endpoints, releases, the contents API (which commits to
// any branch), the merges API, GraphQL (which can do all of those), and every
// DELETE. Merges and tags are made by officer_merge_pr and officer_tag_release
// in muster-server, after their gates.
type PushGate struct {
	// Repo is the officer's repository (owner/name): the one a request naming
	// no repository is served for.
	Repo string
	// Ship is the officer's policy (Base, BranchPrefix; Repos for a draft
	// officer shipping to several repositories, each with its own base and
	// prefix: officers.Ship.RepoList).
	Ship *officers.Ship
	// OfficerID is the officer's id: a draft officer's branch shape, body
	// contract and notices name it.
	OfficerID string
	// GitHost and APIHost are the hosts served (github.com, api.github.com).
	GitHost, APIHost string
	// Cred mints the credential for an admitted request to a SHIP repository
	// (the officer App's connectors.Virtual Credential: its token for
	// caller.Repo, anonymous elsewhere).
	Cred func(ctx context.Context, caller connectors.Caller, host, rest string) (string, bool, error)
	// ReadCred, when set, mints the READ-ONLY credential for a request to one
	// of the caller's read repositories (caller.ReadRepos): the deployment
	// App's, never the officer's. nil: such a request goes anonymously. Admit
	// forwards no write to a repository outside the ship repositories, so
	// ReadCred only ever serves reads.
	ReadCred func(ctx context.Context, caller connectors.Caller, host, rest string) (string, bool, error)
	// OnRejected drops a cached credential after a 401.
	OnRejected func(caller connectors.Caller)
	// GH reads a pull request (PATCH's own-PR check) and the App's slug, for
	// Repo. GHFor, when set, is the GitHub of each ship repository, keyed by
	// its lower-cased owner/name (a draft officer with several); Repo's entry,
	// when missing, is GH.
	GH    GitHub
	GHFor map[string]GitHub
	// Announce posts a draft officer's content refusal (a forbidden path, a
	// removed manifest kind, a secret shape) to HQ. A failure is logged by
	// Logf; the refusal stands either way.
	Announce func(ctx context.Context, n officers.Notice) error
	Logf     func(format string, args ...any)
	// Now is the clock the daily limit reads (time.Now when nil).
	Now func() time.Time
	// ItemClaimed answers whether HQ shows instance (the agent's name)
	// holding item of this officer under a live lease: a draft officer's new
	// pull request names its item in its branch, and the item must be one the
	// instance claimed. nil: every new pull request is refused (fail closed).
	ItemClaimed func(ctx context.Context, instance string, item int) (officers.Item, error)
	// PublicBranches is a draft officer's record of its branches in the ship
	// repositories marked public (officers.PublicBranchStore, bound to this
	// officer): which item each is for. 🔴 It is the ONLY proof that a public
	// branch is the officer's (the name carries no officer id and no item).
	// nil: no public branch is the officer's — every push, pull request and
	// body edit there is refused (fail closed).
	PublicBranches PublicBranchRecord
	// FixItems are the pull-request fix items (kind *.pr_fix) HQ shows
	// instance holding under a live lease (fixpush.go). nil: no push is
	// looked up.
	FixItems func(ctx context.Context, instance string) ([]officers.Item, error)
	// Loops is a draft officer's review-loop record (fixpush.go): which of its
	// pull requests HQ put in a loop (their writes then need a held fix
	// item), and the announcements that never got HQ's 200 (the sweep
	// re-announces those). nil: no loop rule, no re-announcement.
	Loops PRLoops
	// OfficerShadow and Shadowed are this officer's ShadowRule (a write under
	// a fix item in shadow is refused and recorded).
	OfficerShadow func(ctx context.Context) (bool, error)
	Shadowed      func(item officers.Item, line string)
	// PROpened tells HQ a draft officer opened pull request p (POST
	// /officers/{id}/pr-opened, with the officer's own token), so HQ can start
	// its review loop. Called by muster only — never an instance's tool — and
	// only on the clean branch of the create re-check (afterCreate). nil: HQ
	// is not told.
	PROpened func(ctx context.Context, p officers.PROpened) (officers.PROpenedAnswer, error)
	// PROpenedBackoff replaces DefaultPROpenedBackoff (tests); Async runs an
	// announcement off the create request (nil: a goroutine; tests run it
	// inline).
	PROpenedBackoff []time.Duration
	// SettleBackoff replaces DefaultSettleBackoff (tests).
	SettleBackoff []time.Duration
	Async         func(func())
	// CreateWait bounds how long a draft officer's new pull request waits for
	// another one of its creates to finish (DefaultCreateWait when 0).
	CreateWait time.Duration
	// Shepherd is a shepherd-stage officer's rules (shepherd.go). nil on a
	// shepherd: every write is refused (fail closed).
	Shepherd *Shepherd
	// Queue is a draft officer's queue of creates the open cap held back
	// (prqueue.go): with one, such a create is queued (202) and the sweep
	// opens it once a slot frees. nil: the open cap refuses, as before.
	Queue PRQueue
	// ItemGone answers whether item is GONE from HQ — listed in no status
	// (cancelled or removed) — so its queued pull request is moot: the drain
	// reads it before it opens a queued create (prqueue.go); gone true says
	// why. An item that is open, waiting, escalated, claimed (by anyone) or
	// COMPLETED (done or no_action) is not gone: the officer may complete its
	// item once its create is queued. An error (a list unreadable, or not
	// read to its end) means not known: the drain waits. nil: the drain opens
	// nothing (fail closed). An item not gone is answered as HQ listed it:
	// its CreatedAt bounds the drain's per-item count (limitCounts).
	ItemGone func(ctx context.Context, item int) (it officers.Item, gone bool, why string, err error)

	// createSem serialises a draft officer's creates (draftCreate holds it
	// from the rate-limit read until afterCreate); built once by createOnce.
	createOnce sync.Once
	createSem  chan struct{}
	// mu guards checked and misses, the re-check state (draftgate.go), and
	// shepherdBusy, the shepherd's per-(repository, branch) push lock
	// (shepherd.go lockBranch).
	mu           sync.Mutex
	checked      map[string]string
	misses       map[string]int
	shepherdBusy map[string]bool
}

// ghFor is the GitHub of ship repository repo.
func (g *PushGate) ghFor(repo string) GitHub {
	if gh, ok := g.GHFor[strings.ToLower(repo)]; ok {
		return gh
	}
	if strings.EqualFold(repo, g.Repo) {
		return g.GH
	}
	return nil
}

// shipRepo is the ship repository owner/name names (".git" stripped), ok
// false when the officer does not ship to it.
func (g *PushGate) shipRepo(owner, name string) (officers.ShipRepo, bool) {
	return g.Ship.RepoFor(g.Repo, owner+"/"+strings.TrimSuffix(name, ".git"))
}

var _ connectors.Gate = (*PushGate)(nil)

// Connector implements connectors.Gate.
func (g *PushGate) Connector() string { return officers.GitHubConnector }

// Describe implements connectors.Gate: the GitHub preset's shape.
func (g *PushGate) Describe() connectors.Connector {
	return connectors.Connector{Name: officers.GitHubConnector, Platform: "github-app", Hosts: []string{g.APIHost, g.GitHost},
		Scheme: connectors.SchemeBasic, Username: "x-access-token", CreatedAt: connectors.VirtualCreatedAt, UpdatedAt: connectors.VirtualCreatedAt}
}

// Credential implements connectors.Gate.
//
// 🔴 THE OFFICER APP'S TOKEN IS MINTED FOR A SHIP REPOSITORY ONLY. A request
// that names a ship repository is served for that one (caller.Repo); a request
// naming none for g.Repo; a request naming one of the caller's read
// repositories by ReadCred (the deployment App, read-only); any other
// repository anonymously. The officer App never sees caller.ReadRepos.
func (g *PushGate) Credential(ctx context.Context, caller connectors.Caller, host, rest string) (string, bool, error) {
	target, named := g.targetRepo(host, rest)
	readRepos := caller.ReadRepos
	caller.Repo, caller.ReadOnly, caller.ReadRepos = g.Repo, false, nil
	if named {
		if r, ok := g.Ship.RepoFor(g.Repo, target); ok {
			caller.Repo = r.Repo
			return g.Cred(ctx, caller, host, rest)
		}
		for _, rr := range readRepos {
			if strings.EqualFold(rr, target) {
				if g.ReadCred == nil {
					return "", true, nil
				}
				caller.Repo, caller.ReadOnly = rr, true
				return g.ReadCred(ctx, caller, host, rest)
			}
		}
		return "", true, nil
	}
	return g.Cred(ctx, caller, host, rest)
}

// targetRepo is the owner/name a request names (git host: the first two
// segments; API host: /repos/{owner}/{name}/…), named false when it names
// none or does not decode (Admit has refused a write of that shape already).
func (g *PushGate) targetRepo(host, rest string) (string, bool) {
	segs, err := cleanSegments(rest)
	if err != nil {
		return "", false
	}
	switch {
	case host == g.GitHost && len(segs) >= 2:
		return segs[0] + "/" + strings.TrimSuffix(segs[1], ".git"), true
	case host == g.APIHost && len(segs) >= 3 && strings.EqualFold(segs[0], "repos"):
		return segs[1] + "/" + segs[2], true
	}
	return "", false
}

// Rejected implements connectors.Gate.
func (g *PushGate) Rejected(caller connectors.Caller) {
	if g.OnRejected != nil {
		g.OnRejected(caller)
	}
}

// conflict is a refusal answered 409 (connectors.ErrGateConflict): the
// write's content conflicts with the policy.
func conflict(format string, args ...any) error {
	return fmt.Errorf("%w: %s", connectors.ErrGateConflict, fmt.Sprintf(format, args...))
}

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: %s (merging and tagging go through the %s and %s tools; nothing else merges or tags)",
		connectors.ErrGateRefused, fmt.Sprintf(format, args...), officers.ToolMergePR, officers.ToolTagRelease)
}

// methodOverrideHeaders are refused on every request: an upstream that
// honoured one would turn an admitted read into a write.
var methodOverrideHeaders = []string{"X-HTTP-Method-Override", "X-HTTP-Method", "X-Method-Override"}

// maxPreamble bounds the receive-pack command section read before forwarding.
const maxPreamble = 1 << 20

// maxJSONBody bounds an admitted REST write's body.
const maxJSONBody = 1 << 20

// Admit implements connectors.Gate.
func (g *PushGate) Admit(r *http.Request, host, rest string) (*http.Request, error) {
	for _, h := range methodOverrideHeaders {
		if r.Header.Get(h) != "" {
			return nil, refused("the %s header is not forwarded", h)
		}
	}
	segs, err := cleanSegments(rest)
	if err != nil {
		return nil, refused("%v", err)
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
	if read {
		return r, nil
	}
	if r.URL.RawQuery != "" {
		return nil, refused("a write with a query string")
	}
	switch host {
	case g.GitHost:
		return g.admitGit(r, segs)
	case g.APIHost:
		return g.admitAPI(r, segs)
	}
	return nil, refused("host %s", host)
}

// cleanSegments decodes rest once and refuses every shape the upstream could
// resolve differently from this check: a second encoding, a backslash, an
// empty, `.` or `..` segment.
func cleanSegments(rest string) ([]string, error) {
	p, err := url.PathUnescape(rest)
	if err != nil {
		return nil, errors.New("the request path does not decode")
	}
	if strings.ContainsAny(p, "%\\") {
		return nil, errors.New("the request path is encoded more than once or holds a backslash")
	}
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, errors.New("the request path has an empty, '.' or '..' segment")
		}
	}
	return segs, nil
}

// admitGit: github.com/<owner>/<repo>[.git]/git-upload-pack (fetch) or
// /git-receive-pack (push, every ref under the prefix).
func (g *PushGate) admitGit(r *http.Request, segs []string) (*http.Request, error) {
	if r.Method != http.MethodPost || len(segs) != 3 {
		return nil, refused("%s on github.com/%s", r.Method, strings.Join(segs, "/"))
	}
	switch segs[2] {
	case "git-upload-pack":
		return r, nil
	case "git-receive-pack":
	default:
		return nil, refused("POST github.com/%s", strings.Join(segs, "/"))
	}
	sr, ok := g.shipRepo(segs[0], segs[1])
	if !ok {
		return nil, refused("a push to %s/%s, which is not one of this officer's repositories (%s)", segs[0], segs[1], g.repoNames())
	}
	return g.admitReceivePack(r, sr)
}

// admitReceivePack reads the pkt-line command section of a push (it ends at
// the first flush-pkt), refuses it unless every command updates a ref under
// refs/heads/<prefix>, and forwards the request with the bytes it read put
// back in front of the rest of the body.
//
// A draft officer's push also carries the push re-check (afterPush), which
// the connector proxy runs once GitHub has answered it.
//
// A gzip-encoded body is decoded and forwarded decoded (git accepts either);
// any other encoding is refused, since the commands could not be read.
func (g *PushGate) admitReceivePack(r *http.Request, sr officers.ShipRepo) (*http.Request, error) {
	body := r.Body
	if body == nil {
		body = http.NoBody
	}
	out := r.Clone(r.Context())
	var src io.Reader = body
	switch enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc {
	case "", "identity":
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			return nil, refused("a gzip push body that does not decode")
		}
		src = zr
		out.Header.Del("Content-Encoding")
		out.Header.Del("Content-Length")
		out.ContentLength = -1
	default:
		return nil, refused("a push body with Content-Encoding %q", enc)
	}
	br := bufio.NewReaderSize(src, 64<<10)
	var pre bytes.Buffer
	cmds, err := readPushCommands(br, &pre)
	if err != nil {
		return nil, refused("%v", err)
	}
	for _, c := range cmds {
		if err := g.allowedRef(r.Context(), sr, c.ref); err != nil {
			return nil, err
		}
		// 🔴 A DRAFT OFFICER DELETES NO BRANCH: an abandoned one is listed by
		// the daily orphan report, and a human removes it.
		if g.Ship.IsDraft() && strings.Trim(c.newOID, "0") == "" {
			return nil, refused("deleting %s: a draft officer never deletes a branch (the daily orphan report lists abandoned ones for a human)", c.ref)
		}
	}
	// A push under a held pull-request fix item (fixpush.go): its pull
	// request is the officer's own and open, and it is not in shadow —
	// checked before anything is forwarded.
	if g.Ship.IsDraft() {
		if err := g.admitFixPush(r.Context(), sr, cmds); err != nil {
			return nil, err
		}
	}
	head := pre.Bytes()
	var shep *shepherdPush
	if g.Ship.IsShepherd() && len(cmds) > 0 {
		if g.Shepherd == nil {
			return nil, shepherdRefused("this shepherd's rules are not loaded")
		}
		if shep, head, err = g.admitShepherdPush(r.Context(), sr, cmds, pre.Bytes()); err != nil {
			return nil, err
		}
		// The command section changed length: the body is sent chunked.
		out.Header.Del("Content-Length")
		out.ContentLength = -1
	}
	out.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), br), body}
	if shep != nil {
		// 🔴 A SHEPHERD'S PUSH LANDS ONLY VERIFIED (shepherd.go): GitHub stores
		// it at a scratch ref; on GitHub's answer, before the client hears
		// anything, it is verified and the branch moved by compare-and-swap.
		// The after-forward hook deletes the scratch ref and releases the
		// branch lock on every path out of the proxy.
		out = connectors.WithResponseRewrite(out, func(ctx context.Context, resp *http.Response) error {
			return g.landShepherdPush(ctx, sr, shep, resp)
		})
		out = connectors.WithAfterForward(out, func(ctx context.Context, _ connectors.ForwardResult) {
			g.endShepherdPush(ctx, sr, shep)
		})
	}
	if g.Ship.IsDraft() && len(cmds) > 0 {
		// 🔴 THE PUSH RE-CHECK (draftgate.go): once GitHub has the push, every
		// open pull request from a pushed branch is checked again.
		out = connectors.WithAfterForward(out, func(ctx context.Context, res connectors.ForwardResult) { g.afterPush(ctx, sr, cmds, res) })
	}
	return out, nil
}

// allowedRef is THE ref rule: refs/heads/<prefix><valid suffix> of ship
// repository sr — and, for a draft officer, one of its own branches
// (branchItem): <prefix><officer slug>/<item>-<slug> in a private repository,
// a branch muster minted for it (officers.NewPublicBranch, recorded in
// PublicBranches) in a public one.
func (g *PushGate) allowedRef(ctx context.Context, sr officers.ShipRepo, ref string) error {
	branch, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok {
		return refused("a push to %s: only branches under refs/heads/%s may be pushed (no tags, no other refs)", ref, sr.BranchPrefix)
	}
	suffix, ok := strings.CutPrefix(branch, sr.BranchPrefix)
	if !ok || !officers.ValidRefSuffix(suffix) || !officers.ValidRefSuffix(branch) {
		return refused("a push to %s: only branches under refs/heads/%s may be pushed (never %s)", ref, sr.BranchPrefix, sr.Base)
	}
	// 🔴 A PUBLIC REPOSITORY'S BRANCH NAME IS PUBLIC THE MOMENT GITHUB HAS IT,
	// and the pull request page keeps showing it after the branch is deleted,
	// so it is scanned BEFORE the push is forwarded: no after-the-fact check
	// can take it back. The refusal names the pattern's line, never the name
	// (which is the leak). Patterns that cannot be read refuse.
	if why := g.publicTextWhy(sr, "the branch name", branch); why != "" {
		return refused("a push to a branch of %s: %s", sr.Repo, why)
	}
	// The same for this officer's own id or slug (public repositories only):
	// a hand-named branch must not name it even before ownership is asked.
	if why := g.officerNamedWhy(sr, "the branch name", branch); why != "" {
		return refused("a push to a branch of %s: %s", sr.Repo, why)
	}
	if g.Ship.IsDraft() {
		if _, ok, err := g.branchItem(ctx, sr, branch); !ok {
			return refused("a push to %s: %s", ref, g.notOwnBranch(sr, err))
		}
	}
	return nil
}

// branchItem is THE rule for which HQ item a draft officer's branch in sr is
// for; ok false when the branch is not the officer's own. In a repository
// NOT marked public, the item is in the name (officers.BranchItem); in a
// public one the name carries neither officer nor item, and muster's own
// record (PublicBranches) is the only answer — no record, or a record that
// cannot be read (err set), is not the officer's (fail closed).
func (g *PushGate) branchItem(ctx context.Context, sr officers.ShipRepo, branch string) (int, bool, error) {
	if !sr.Public {
		n, ok := officers.BranchItem(sr.BranchPrefix, g.OfficerID, branch)
		return n, ok, nil
	}
	if g.PublicBranches == nil {
		return 0, false, errors.New("muster keeps no record of this officer's public branches")
	}
	n, ok, err := g.PublicBranches.Item(ctx, sr.Repo, branch)
	if err != nil {
		return 0, false, fmt.Errorf("muster's record of this officer's public branches could not be read: %v", err)
	}
	return n, ok && n > 0, nil
}

// notOwnBranch is why a branch is not the draft officer's in sr, for a
// refusal: the shape it must have (and, for a public repository, where the
// name comes from), and the record's error when it could not be read.
func (g *PushGate) notOwnBranch(sr officers.ShipRepo, err error) string {
	if !sr.Public {
		return fmt.Sprintf("a draft officer's branches are %s%s/<item>-<slug> (the HQ item number, then a slug)", sr.BranchPrefix, officers.Slug(g.OfficerID))
	}
	why := fmt.Sprintf("%s is a PUBLIC repository: a draft officer's branch there is the one muster names for the item with %s (it carries no officer id and no item number)",
		sr.Repo, officers.ToolPublicBranch)
	if err != nil {
		why += ": " + err.Error()
	}
	return why
}

// PublicBranchRecord is a draft officer's record of its public branches
// (officers.PublicBranchStore, bound to the officer and acting as its owner).
type PublicBranchRecord interface {
	// Item is the item the officer's branch in repo is for; ok false when
	// muster holds no record of it.
	Item(ctx context.Context, repo, branch string) (int, bool, error)
	// Branches lists the officer's branches in repo.
	Branches(ctx context.Context, repo string) ([]string, error)
	// Mint records branch as the officer's for item in repo and returns it,
	// or returns the branch already recorded for item in repo.
	Mint(ctx context.Context, repo string, item int, branch string) (string, error)
}

// repoNames lists the ship repositories for a refusal.
func (g *PushGate) repoNames() string {
	var out []string
	for _, r := range g.Ship.RepoList(g.Repo) {
		out = append(out, r.Repo)
	}
	return strings.Join(out, ", ")
}

// pushCommand is one ref update of a push.
type pushCommand struct{ oldOID, newOID, ref string }

// readPushCommands reads pkt-lines from br into pre up to and including the
// first flush-pkt, and returns the ref of every update command. Shallow lines
// are skipped; a push certificate (whose commands sit inside the certificate)
// is refused. Zero commands is allowed: git's probe request is a bare
// flush-pkt and updates nothing.
func readPushCommands(br *bufio.Reader, pre *bytes.Buffer) ([]pushCommand, error) {
	var refs []pushCommand
	for first := true; ; first = false {
		var lenHex [4]byte
		if _, err := io.ReadFull(br, lenHex[:]); err != nil {
			return nil, errors.New("a push whose command section ends early")
		}
		pre.Write(lenHex[:])
		n, err := strconv.ParseUint(string(lenHex[:]), 16, 16)
		if err != nil {
			return nil, errors.New("a push with a malformed pkt-line length")
		}
		if n == 0 {
			return refs, nil
		}
		if n < 4 {
			return nil, errors.New("a push with a delimiter or malformed pkt-line in its command section")
		}
		if pre.Len()+int(n) > maxPreamble {
			return nil, errors.New("a push command section over 1 MiB")
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(br, line); err != nil {
			return nil, errors.New("a push whose command section ends early")
		}
		pre.Write(line)
		s := strings.TrimSuffix(string(line), "\n")
		if first && strings.HasPrefix(s, "push-cert") {
			return nil, errors.New("a signed push (push certificate) is not forwarded")
		}
		if strings.HasPrefix(s, "shallow ") {
			continue
		}
		if i := strings.IndexByte(s, 0); i >= 0 {
			s = s[:i] // capabilities follow the first command
		}
		f := strings.Split(s, " ")
		if len(f) != 3 || !isOID(f[0]) || !isOID(f[1]) || f[2] == "" {
			return nil, fmt.Errorf("a push command that is not `<old> <new> <ref>`")
		}
		refs = append(refs, pushCommand{oldOID: f[0], newOID: f[1], ref: f[2]})
	}
}

func isOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// admitAPI: the three REST writes of the allowlist.
func (g *PushGate) admitAPI(r *http.Request, segs []string) (*http.Request, error) {
	path := strings.Join(segs, "/")
	if len(segs) < 4 || !strings.EqualFold(segs[0], "repos") || strings.HasSuffix(segs[2], ".git") {
		return nil, refused("%s api.github.com/%s", r.Method, path)
	}
	sr, ok := g.shipRepo(segs[1], segs[2])
	if !ok {
		return nil, refused("%s api.github.com/%s", r.Method, path)
	}
	gh := g.ghFor(sr.Repo) // nil until a rule needs a read (ownPR, the draft gate)
	tail := make([]string, len(segs)-3)
	for i, s := range segs[3:] {
		tail[i] = strings.ToLower(s)
	}
	if g.Ship.IsShepherd() {
		// 🔴 A SHEPHERD'S REST WRITES ARE ITS OWN ALLOWLIST (shepherd.go): a
		// comment and update-branch, on a pull request it shepherds. None of
		// the cases below — create, edit (so close and reopen), own-PR comment —
		// is reachable for it.
		if g.Shepherd == nil {
			return nil, shepherdRefused("this shepherd's rules are not loaded")
		}
		return g.admitShepherdAPI(r, sr, gh, tail, path)
	}
	switch {
	case r.Method == http.MethodPost && len(tail) == 1 && tail[0] == "pulls":
		draftHead := "" // set once a draft officer's create holds its create lock
		out, err := g.admitJSON(r, map[string]bool{"title": true, "body": true, "head": true, "base": true, "draft": true,
			"maintainer_can_modify": true}, func(m map[string]json.RawMessage) error {
			head, base := jsonString(m["head"]), jsonString(m["base"])
			owner, _, _ := strings.Cut(sr.Repo, "/")
			if o, b, ok := strings.Cut(head, ":"); ok {
				if !strings.EqualFold(o, owner) {
					return refused("a pull request from another account's fork (%s)", head)
				}
				head = b
			}
			if err := g.allowedRef(r.Context(), sr, "refs/heads/"+head); err != nil {
				return err
			}
			if base != sr.Base {
				return refused("a pull request into %q: the base must be %s", base, sr.Base)
			}
			if g.Ship.IsDraft() {
				if err := g.draftCreate(r.Context(), sr, gh, head, m); err != nil {
					return err
				}
				draftHead = head
			}
			return nil
		})
		if draftHead != "" && err != nil {
			g.releaseCreate()
		}
		if draftHead != "" && err == nil {
			// 🔴 THE CREATE RE-CHECK (draftgate.go afterCreate): once GitHub has
			// created the pull request, its comparison is read again at the head
			// GitHub created it on. The hook also releases the create lock.
			out = connectors.WithAfterForward(out, func(ctx context.Context, res connectors.ForwardResult) {
				g.afterCreate(ctx, sr, draftHead, res)
			})
		}
		return out, err
	case r.Method == http.MethodPatch && len(tail) == 2 && tail[0] == "pulls" && isNumber(tail[1]):
		n, _ := strconv.Atoi(tail[1])
		return g.admitJSON(r, map[string]bool{"title": true, "body": true, "state": true, "draft": true}, func(m map[string]json.RawMessage) error {
			if _, ok := m["draft"]; ok && g.Ship.IsDraft() {
				return refused("the field \"draft\": a draft officer's pull requests stay drafts; a human marks one ready")
			}
			if _, ok := m["draft"]; ok {
				// Before the own-PR read: refused whatever the PR, value or
				// other fields, and the refusal says how to do it instead.
				return refused("the field \"draft\": GitHub's REST PATCH pulls does not convert a draft; mark your own draft ready "+
					"for review with the %s{pr} tool (there is no ready -> draft)", officers.ToolMarkReady)
			}
			if g.Ship.IsDraft() && strings.EqualFold(jsonString(m["state"]), "open") {
				// Before the own-PR read, as draft: reopening is a human's.
				return refused("the state \"open\": a draft officer never reopens a pull request (a human does)")
			}
			pr, err := g.ownPR(r.Context(), sr, gh, n)
			if err != nil || !g.Ship.IsDraft() {
				return err
			}
			if err := g.draftEdit(r.Context(), sr, gh, pr, m); err != nil {
				return err
			}
			var fields []string
			for _, f := range []string{"title", "body"} {
				if _, ok := m[f]; ok {
					fields = append(fields, f)
				}
			}
			closing := strings.EqualFold(jsonString(m["state"]), "closed")
			return g.loopWrite(r.Context(), sr, gh, pr, callerInstance(r.Context()), editWould(sr.Repo, n, closing, fields))
		})
	case r.Method == http.MethodPost && len(tail) == 3 && tail[0] == "issues" && isNumber(tail[1]) && tail[2] == "comments":
		n, _ := strconv.Atoi(tail[1])
		return g.admitJSON(r, map[string]bool{"body": true}, func(m map[string]json.RawMessage) error {
			pr, err := g.ownPR(r.Context(), sr, gh, n)
			if err != nil || !g.Ship.IsDraft() {
				return err
			}
			body := jsonString(m["body"])
			if err := g.draftComment(r.Context(), sr, pr, body); err != nil {
				return err
			}
			return g.loopWrite(r.Context(), sr, gh, pr, callerInstance(r.Context()), commentWould(sr.Repo, n, body))
		})
	}
	return nil, refused("%s api.github.com/%s", r.Method, path)
}

func isNumber(s string) bool {
	if s == "" || len(s) > 9 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s[0] != '0'
}

func jsonString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// ownPR refuses unless pull request n is the officer's own — THE rule the
// gated tools use ([owner.ownPR]: into the base, from a prefix branch of the
// repository, authored by the App's bot typed Bot). A read failure is not a
// refusal (the proxy answers 502: the policy could not decide). Pushes never
// come here: a branch is pushed before any pull request exists.
func (g *PushGate) ownPR(ctx context.Context, sr officers.ShipRepo, gh GitHub, n int) (PR, error) {
	if gh == nil {
		return PR{}, fmt.Errorf("no GitHub reader for %s", sr.Repo)
	}
	pr, err := gh.PR(ctx, n)
	if err != nil {
		return PR{}, fmt.Errorf("could not read pull request #%d: %v", n, err)
	}
	err = owner{repo: sr.Repo, ship: g.Ship.ForRepo(sr), gh: gh}.ownPR(ctx, pr, func(string) {})
	if r, ok := AsRefusal(err); ok {
		return PR{}, refused("editing pull request #%d, which is not this officer's own: %s", n, r.Reason)
	}
	return pr, err
}

// admitJSON reads a bounded JSON object body with no duplicate key and only
// allowed keys, runs check on it, and forwards the same bytes.
func (g *PushGate) admitJSON(r *http.Request, allowed map[string]bool, check func(map[string]json.RawMessage) error) (*http.Request, error) {
	if enc := strings.TrimSpace(r.Header.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
		return nil, refused("a request body with Content-Encoding %q", enc)
	}
	var raw []byte
	if r.Body != nil {
		b, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
		if err != nil {
			return nil, fmt.Errorf("reading the request body: %v", err)
		}
		raw = b
	}
	if len(raw) > maxJSONBody {
		return nil, refused("a request body over 1 MiB")
	}
	m, err := strictObject(raw)
	if err != nil {
		return nil, refused("%v", err)
	}
	for k := range m {
		if !allowed[k] {
			return nil, refused("the field %q", k)
		}
	}
	if check != nil {
		if err := check(m); err != nil {
			return nil, err
		}
	}
	out := r.Clone(r.Context())
	out.Body = io.NopCloser(bytes.NewReader(raw))
	out.ContentLength = int64(len(raw))
	out.Header.Set("Content-Length", strconv.Itoa(len(raw)))
	return out, nil
}

// strictObject parses a JSON object whose keys are unique. Two parsers can
// disagree on which of two equal keys wins; refusing the duplicate means the
// value checked is the value GitHub reads.
func strictObject(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	t, err := dec.Token()
	if err != nil || t != json.Delim('{') {
		return nil, errors.New("a request body that is not a JSON object")
	}
	m := map[string]json.RawMessage{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, errors.New("a request body that is not valid JSON")
		}
		k, _ := kt.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, errors.New("a request body that is not valid JSON")
		}
		if _, dup := m[k]; dup {
			return nil, fmt.Errorf("a request body naming %q twice", k)
		}
		m[k] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, errors.New("a request body that is not valid JSON")
	}
	if dec.More() {
		return nil, errors.New("a request body with data after the object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("a request body with data after the object")
	}
	return m, nil
}

// BotLogin is a GitHub App's bot account login.
func BotLogin(slug string) string { return slug + "[bot]" }

// BotNoreplyEmail is THE noreply address of a GitHub App's bot (slug), for a
// commit or tag it authors: `<userID>+<slug>[bot]@users.noreply.github.com`
// when the bot account's user id is known (userID > 0) — the form GitHub
// documents for attributing a commit to an account — else the id-less
// `<slug>[bot]@users.noreply.github.com`. "" for a slug that cannot be an
// App's (empty, or anything but [A-Za-z0-9-]): it is written into git
// identities and tag objects, so nothing else may pass through it.
//
// 🔴 ONE HELPER, TWO CALLERS: a shipping officer's release tagger (gates.go)
// and the claude-code pods' git author email (internal/cmd/server
// gitauthor.go). Each built the address by hand before.
func BotNoreplyEmail(slug string, userID int64) string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return ""
	}
	for _, r := range slug {
		if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return ""
		}
	}
	if userID > 0 {
		return strconv.FormatInt(userID, 10) + "+" + BotLogin(slug) + "@users.noreply.github.com"
	}
	return BotLogin(slug) + "@users.noreply.github.com"
}
