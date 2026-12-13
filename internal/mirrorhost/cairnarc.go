package mirrorhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE HOST'S HALF OF THE ARC READ (mirror/cairnarc.go): which recorded work
// arc(s) one mirrored Claude Code session belongs to, read with THIS HOST's
// own Cairn client, as the user the mirror runs as.
//
// 🔴 THE CLIENT ROUTES, NOT THIS CODE. Every call passes the session's working
// directory as --repo, so the client picks the scope and the store from its
// own routes table exactly as it would for the session itself, and refuses an
// unrouted repo (its exit 11) rather than guessing. Nothing here knows a store
// address or reads a credential.
//
// 🔴 READ VERBS ONLY, FROM A FIXED LIST, NO FREE-FORM ARGV. The request
// carries a session id the host checks against the window's own pane (it must
// be the session that window runs now), and everything else is derived here:
// `arc-memberships --json` and, for a session in no arc, `arcs --json`, each
// with arguments this code builds. Both answers are JSON documents parsed with
// unknown fields ignored; no prose is parsed.
//
// 🔴 THE EXIT CODE DECIDES, NEVER PROSE. The memberships read's legend:
// 0 the store answered (read `status`), 2 usage, 3 nothing was read
// (unreachable, refused credential, unavailable store, a store without the
// route), 5 a malformed answer, 11 the repo is unrouted. 3 becomes
// cairn-unreachable and is never reported as "no arc".
//
// ⚠ The default binary is `cairn` on the mirror's PATH. A service unit's PATH
// is usually narrower than a login shell's, so the binary is configurable
// (MUSTER_MIRROR_CAIRN_BIN); a missing one answers cairn-missing.

// The Cairn client's exit codes this reader acts on (the client's legend).
const (
	cairnExitOK          = 0
	cairnExitUsage       = 2
	cairnExitUnreachable = 3
	cairnExitCorrupt     = 5
	cairnExitUnrouted    = 11
)

// The memberships read's own statuses (exit 0).
const (
	cairnMemberOf                  = "member-of"
	cairnNoMembership              = "no-membership"
	cairnRegistrationsUnconfigured = "registrations-unconfigured"
)

const (
	// DefaultCairnBin is the client run when no binary is configured: looked
	// up on PATH at each read, so installing it needs no restart.
	DefaultCairnBin = "cairn"
	// cairnCallTimeout bounds one client call.
	cairnCallTimeout = 5 * time.Second
	// cairnReadTimeout bounds one whole read (its calls together), inside
	// the hub's wait.
	cairnReadTimeout = 15 * time.Second
	// cairnConcurrency bounds the client processes this host runs at once,
	// across every read.
	cairnConcurrency = 4
	// cairnStdoutMax caps what one call's output is read to.
	cairnStdoutMax = 1 << 20
)

// CairnRunner runs the Cairn client bin with args, bounded by ctx. stdout is
// what it printed (capped); exit is its exit code. err is non-nil only when it
// did not run to an exit: it could not start (exec.ErrNotFound,
// os.ErrNotExist) or ctx ended it.
//
// 🔴 NO WORKING DIRECTORY IS SET: the session's directory reaches the client
// as --repo only. A chdir into a directory that is gone fails with ENOENT,
// which would read as "no client" (cairn-missing); the client reports a bad
// --repo itself.
type CairnRunner func(ctx context.Context, bin string, args []string) (stdout []byte, exit int, err error)

// CairnReader answers arc reads on this host. The zero value is off.
type CairnReader struct {
	// On is MUSTER_MIRROR_CAIRN: off, every read answers cairn-disabled and
	// no client is run.
	On bool
	// Bin is the client to run: a name looked up on PATH or a path; "" is
	// DefaultCairnBin.
	Bin string
	// Run runs it; nil is the real exec (execCairn). A test fakes the client.
	Run CairnRunner
	// LookPath resolves Bin; nil is exec.LookPath.
	LookPath func(string) (string, error)
	// Stat checks the session's working directory; nil is os.Stat.
	Stat func(string) (os.FileInfo, error)
	// CallTimeout bounds one call; 0 is cairnCallTimeout.
	CallTimeout time.Duration
	// RunSearch runs the search's one call (cairnsearch.go); nil is the real
	// exec (execCairnSearch). A test fakes the client.
	RunSearch CairnSearchRunner
	// SearchTimeout bounds the search's call; 0 is cairnSearchCallTimeout.
	SearchTimeout time.Duration
	// Now is time.Now; a test pins it.
	Now func() time.Time

	once sync.Once
	sem  chan struct{}
}

func (r *CairnReader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// call runs the client once with args, bounded by the call timeout and the
// host-wide concurrency bound.
func (r *CairnReader) call(ctx context.Context, bin string, args ...string) (out []byte, code int, err error) {
	run := r.Run
	if run == nil {
		run = execCairn
	}
	err = r.bounded(ctx, r.CallTimeout, cairnCallTimeout, func(cctx context.Context) error {
		var rerr error
		out, code, rerr = run(cctx, bin, args)
		return rerr
	})
	if err != nil {
		return nil, 0, err
	}
	return out, code, nil
}

// bounded runs fn under the host-wide concurrency bound and a timeout of d
// (def when d <= 0). A run that returned no error after its deadline passed
// is the deadline's error: its output is not trusted.
func (r *CairnReader) bounded(ctx context.Context, d, def time.Duration, fn func(context.Context) error) error {
	r.once.Do(func() { r.sem = make(chan struct{}, cairnConcurrency) })
	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.sem }()
	if d <= 0 {
		d = def
	}
	cctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	err := fn(cctx)
	if err == nil && cctx.Err() != nil {
		err = cctx.Err()
	}
	return err
}

// cairnStrippedEnv are the variables the client is NOT handed: a session id
// the mirror's own environment may carry would attribute the client's reads
// to an unrelated session's read ledger.
var cairnStrippedEnv = []string{"CLAUDE_CODE_SESSION_ID", "OPENCODE_SESSION_ID"}

// execCairn is the real CairnRunner. The client's stderr is discarded: it may
// name a store, and nothing of it is forwarded — the exit code is the answer.
// It runs in a process group of its own, so a timeout kills its children too.
func execCairn(ctx context.Context, bin string, args []string) ([]byte, int, error) {
	out, _, code, err := runCairnProcess(ctx, bin, args, io.Discard)
	return out, code, err
}

// runCairnProcess is execCairn with the client's stderr written to stderr
// (io.Discard, or a bounded buffer the caller reads and never forwards).
// truncated reports that stdout passed cairnStdoutMax and was cut.
func runCairnProcess(ctx context.Context, bin string, args []string, stderr io.Writer) (stdout []byte, truncated bool, exit int, err error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	ownProcessGroup(cmd)
	var env []string
	for _, kv := range cmd.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(cairnStrippedEnv, name) {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	var out limitedBuffer
	out.max = cairnStdoutMax
	cmd.Stdout = &out
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, false, 0, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.Bytes(), out.over, ee.ExitCode(), nil
	}
	if err != nil {
		return nil, false, 0, err
	}
	return out.Bytes(), out.over, 0, nil
}

// limitedBuffer keeps the first max bytes written to it and discards the rest
// (still reporting them written, so the process is never blocked on a pipe);
// over records that something was discarded.
//
// 🔴 THE BUFFER IS A FIELD, NOT EMBEDDED: an embedded bytes.Buffer promotes
// its ReadFrom, which io.Copy (and so exec's stdout pipe) prefers to Write —
// reading the child's whole output past the cap, unbounded.
type limitedBuffer struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.max - b.buf.Len()
	if room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	if len(p) > max(room, 0) {
		b.over = true
	}
	return len(p), nil
}

// Bytes is what was kept.
func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }

// failed is the status of a call that did not run to an exit.
func failed(err error) mirror.CairnArc {
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return mirror.CairnArc{Status: mirror.CairnMissing, Detail: "the Cairn client could not be run on this host"}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return mirror.CairnArc{Status: mirror.CairnUnreachable, Detail: "the Cairn client did not answer in time; nothing was read"}
	}
	return mirror.CairnArc{Status: mirror.CairnError, Detail: "the Cairn client could not be run"}
}

// byExit is the status of a call that exited code with no answer to read
// (every code but 0).
func byExit(verb string, code int) mirror.CairnArc {
	switch code {
	case cairnExitUnreachable:
		return mirror.CairnArc{Status: mirror.CairnUnreachable, Detail: fmt.Sprintf("cairn %s exited 3: the store was not read (unreachable, refused, unavailable, or without this read)", verb)}
	case cairnExitUnrouted:
		return mirror.CairnArc{Status: mirror.CairnScopeUnrouted, Detail: fmt.Sprintf("cairn %s exited 11: the session's repo is routed to no store on this host", verb)}
	case cairnExitUsage:
		return mirror.CairnArc{Status: mirror.CairnError, Detail: fmt.Sprintf("cairn %s exited 2: a usage refusal", verb)}
	case cairnExitCorrupt:
		return mirror.CairnArc{Status: mirror.CairnError, Detail: fmt.Sprintf("cairn %s exited 5: the store's answer was malformed", verb)}
	}
	return mirror.CairnArc{Status: mirror.CairnError, Detail: fmt.Sprintf("cairn %s exited %d", verb, code)}
}

// membershipsDoc is the part of `cairn arc-memberships --json` this reader
// relies on. Unknown fields are ignored, so the client may add any.
type membershipsDoc struct {
	Status  string `json:"status"`
	Damaged bool   `json:"damaged"`
	Arcs    []struct {
		Home    string `json:"home"`
		Slug    string `json:"slug"`
		Status  string `json:"status"`
		Role    string `json:"role"`
		Summary *struct {
			CommittedAt    string   `json:"committed_at"`
			Commit         string   `json:"commit"`
			StateNow       []string `json:"state_now"`
			StateNowCount  int      `json:"state_now_count"`
			NextSteps      []string `json:"next_steps"`
			NextStepsCount int      `json:"next_steps_count"`
		} `json:"summary"`
	} `json:"arcs"`
}

// cairnRoleRank orders a session's arcs by its role in them: the arc it
// started first, then one it wrote in, then the rest.
func cairnRoleRank(role string) int {
	switch role {
	case "originated":
		return 0
	case "wrote":
		return 1
	case "earliest-stamped":
		return 2
	case "resumed":
		return 3
	}
	return 4
}

// Read is the arc read of Claude Code session sessionID, whose working
// directory is cwd. It never fails: every outcome is a status.
func (r *CairnReader) Read(ctx context.Context, sessionID, cwd string) mirror.CairnArc {
	return r.read(ctx, sessionID, cwd, true)
}

// ReadMembership is Read WITHOUT the no-arc fallback: a session in no arc
// answers no-arc after its one memberships call, and the repo's arcs are not
// listed. The fleet push's read (cairnpush.go): no fleet line shows them.
func (r *CairnReader) ReadMembership(ctx context.Context, sessionID, cwd string) mirror.CairnArc {
	return r.read(ctx, sessionID, cwd, false)
}

// read is Read; fallback says whether a session in no arc also lists its
// repo's recent arcs.
func (r *CairnReader) read(ctx context.Context, sessionID, cwd string, fallback bool) mirror.CairnArc {
	bin, refused := r.preflight(cwd, "the Cairn arc read")
	if refused != nil {
		return *refused
	}
	out, code, err := r.call(ctx, bin, "arc-memberships", "--session", sessionID, "--repo", cwd, "--json")
	if err != nil {
		return failed(err)
	}
	if code != cairnExitOK {
		return byExit("arc-memberships", code)
	}
	var doc membershipsDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		return mirror.CairnArc{Status: mirror.CairnError, Detail: "cairn arc-memberships exited 0 with an answer that is not JSON"}
	}
	switch doc.Status {
	case cairnMemberOf:
		a := mirror.CairnArc{Status: mirror.CairnFound, Damaged: doc.Damaged}
		for _, m := range doc.Arcs {
			it := mirror.CairnArcItem{Home: m.Home, Slug: m.Slug, Status: m.Status, Role: m.Role}
			if s := m.Summary; s != nil {
				it.StateNow, it.StateNowCount = s.StateNow, s.StateNowCount
				it.NextSteps, it.NextStepsCount = s.NextSteps, s.NextStepsCount
				it.Commit = s.Commit
				if s.CommittedAt != "" {
					it.Date, it.DateSource = s.CommittedAt, mirror.CairnDateSummaryCommit
				}
			}
			a.Arcs = append(a.Arcs, it)
		}
		sort.SliceStable(a.Arcs, func(i, j int) bool {
			ri, rj := cairnRoleRank(a.Arcs[i].Role), cairnRoleRank(a.Arcs[j].Role)
			if ri != rj {
				return ri < rj
			}
			return newer(a.Arcs[i].Date, a.Arcs[j].Date)
		})
		if len(a.Arcs) == 0 {
			return mirror.CairnArc{Status: mirror.CairnError, Detail: "cairn arc-memberships said member-of and named no arc"}
		}
		return a
	case cairnNoMembership:
		a := mirror.CairnArc{Status: mirror.CairnNoArc, Damaged: doc.Damaged}
		if fallback {
			r.recent(ctx, bin, cwd, &a)
		}
		return a
	case cairnRegistrationsUnconfigured:
		return mirror.CairnArc{Status: mirror.CairnError, Detail: "the session's store keeps no arc registrations; nothing was read"}
	}
	return mirror.CairnArc{Status: mirror.CairnError, Detail: "cairn arc-memberships exited 0 with an unknown status"}
}

// preflight is what every Cairn request checks before anything runs: the
// reader is on, the client resolves, and the session's working directory
// exists. bin is the resolved client; refused, when non-nil, is the status to
// answer (what names the request in the disabled detail).
func (r *CairnReader) preflight(cwd, what string) (bin string, refused *mirror.CairnArc) {
	if r == nil || !r.On {
		return "", &mirror.CairnArc{Status: mirror.CairnDisabled, Detail: "this host's muster-mirror runs without " + what + " (MUSTER_MIRROR_CAIRN)"}
	}
	look := r.LookPath
	if look == nil {
		look = exec.LookPath
	}
	name := r.Bin
	if name == "" {
		name = DefaultCairnBin
	}
	bin, err := look(name)
	if err != nil {
		return "", &mirror.CairnArc{Status: mirror.CairnMissing, Detail: "no Cairn client found on this host (MUSTER_MIRROR_CAIRN_BIN, else cairn on the mirror's PATH)"}
	}
	if cwd == "" {
		return "", &mirror.CairnArc{Status: mirror.CairnError, Detail: "the session's working directory could not be read"}
	}
	// A directory that is gone is the SESSION's problem, not a missing client:
	// said here, before anything runs.
	stat := r.Stat
	if stat == nil {
		stat = os.Stat
	}
	if fi, err := stat(cwd); err != nil || !fi.IsDir() {
		return "", &mirror.CairnArc{Status: mirror.CairnError, Detail: "cwd-missing: the session's working directory no longer exists"}
	}
	return bin, nil
}

// newer reports whether date a sorts before b, newest first; a date that does
// not parse sorts after every one that does.
func newer(a, b string) bool {
	ta, ea := time.Parse(time.RFC3339, a)
	tb, eb := time.Parse(time.RFC3339, b)
	switch {
	case ea == nil && eb == nil:
		return ta.After(tb)
	case ea == nil:
		return true
	case eb == nil:
		return false
	}
	return a > b
}

// arcsDoc is the part of `cairn arcs --json` (schema 1) this reader relies on.
// Unknown fields are ignored. The store sorts `arcs` newest registration
// first; this reader keeps that order and takes the head.
type arcsDoc struct {
	Schema  int    `json:"schema"`
	Status  string `json:"status"`
	Damaged bool   `json:"damaged"`
	Arcs    []struct {
		Home         string `json:"home"`
		Slug         string `json:"slug"`
		Status       string `json:"status"`
		RegisteredAt string `json:"registered_at"`
		Summary      *struct {
			CommittedAt string `json:"committed_at"`
		} `json:"summary"`
	} `json:"arcs"`
}

// The listing's own statuses (exit 0).
const (
	cairnArcsListed      = "arcs-listed"
	cairnNoArcRegistered = "no-arc-registered"
	cairnScopeAbsent     = "scope-absent"
)

// recent fills a's fallback with ONE structured call: the session's repo's
// arcs, newest registration first, at most mirror.MaxCairnRecent of them.
//
// 🔴 ONLY no-arc-registered OR scope-absent ON EXIT 0 MAY SAY "NONE". Every
// other outcome — a non-zero exit (3 nothing read, 5 malformed or a store
// that predates the JSON listing, 11 unrouted), an answer that is not the
// document, registrations-unconfigured, or arcs-listed naming no arc — sets
// RecentStatus, which says the repo's arcs were NOT read.
func (r *CairnReader) recent(ctx context.Context, bin, cwd string, a *mirror.CairnArc) {
	out, code, err := r.call(ctx, bin, "arcs", "--repo", cwd, "--json")
	if err != nil {
		a.RecentStatus = failed(err).Status
		return
	}
	if code != cairnExitOK {
		a.RecentStatus = byExit("arcs", code).Status
		return
	}
	var doc arcsDoc
	if err := json.Unmarshal(out, &doc); err != nil || doc.Schema != 1 {
		a.RecentStatus = mirror.CairnError
		return
	}
	a.Damaged = a.Damaged || doc.Damaged
	switch doc.Status {
	case cairnNoArcRegistered, cairnScopeAbsent:
		// Which of the two is kept: scope-absent cannot tell an absent scope
		// from one this credential may not read, so it is not "none".
		a.RecentNone = doc.Status
		return
	case cairnArcsListed:
		if len(doc.Arcs) == 0 {
			a.RecentStatus = mirror.CairnError
			return
		}
	default:
		a.RecentStatus = mirror.CairnError
		return
	}
	for _, x := range doc.Arcs[:min(len(doc.Arcs), mirror.MaxCairnRecent)] {
		it := mirror.CairnArcItem{Home: x.Home, Slug: x.Slug, Status: x.Status}
		switch {
		case x.Summary != nil && x.Summary.CommittedAt != "":
			it.Date, it.DateSource = x.Summary.CommittedAt, mirror.CairnDateSummaryCommit
		case x.RegisteredAt != "":
			it.Date, it.DateSource = x.RegisteredAt, mirror.CairnDateRegistered
		}
		a.Recent = append(a.Recent, it)
	}
}

// cairnArc answers an arc read: the arc(s) of the Claude Code session m.Gen,
// which must be the session m's window runs NOW.
//
// 🔴 ONLY A LISTED SESSION, ONLY ITS CURRENT CONVERSATION: the same allowlist a
// watch passes, and the window's own pane must name m.Gen — so muster cannot
// use one window to read an arbitrary session id's arcs from this host.
func (h *hostSide) cairnArc(m mirror.Msg) {
	reply := func(a mirror.CairnArc) {
		a.ReadAt = h.c.cairn.now().UnixMilli()
		n := mirror.NormalizeCairnArc(a)
		_ = h.send(mirror.Msg{Type: mirror.TypeCairnArced, ID: m.ID, CairnArc: &n})
	}
	if err := h.allowed(m); err != nil {
		h.c.log.Printf("muster-mirror: arc read in %q%s refused: %v", m.Session, windowSuffix(m.Window), err)
		_ = h.send(mirror.Msg{Type: mirror.TypeCairnArced, ID: m.ID, Error: err.Error()})
		return
	}
	if !h.c.cairn.On {
		reply(h.c.cairn.Read(h.ctx, "", ""))
		return
	}
	gen, cwd, ok := h.cairnSessionCwd(m)
	if !ok {
		reply(mirror.CairnArc{Status: mirror.CairnNotVisible, Detail: cairnNotHere})
		return
	}
	rctx, cancel := context.WithTimeout(h.ctx, cairnReadTimeout)
	defer cancel()
	reply(h.c.cairn.Read(rctx, gen, cwd))
}

// cairnNotHere is the host's not-visible detail: the window does not run the
// named session now.
const cairnNotHere = "that window does not run that Claude Code session now"

// cairnSessionCwd is the Claude Code session m's window runs NOW and its
// working directory ("" when it cannot be read) — ok only when that session
// is m.Gen. Both Cairn requests (the arc read, the search) pass it.
func (h *hostSide) cairnSessionCwd(m mirror.Msg) (gen, cwd string, ok bool) {
	cb, ok := h.claudeBackend()
	if !ok || m.Gen == "" {
		return "", "", false
	}
	pctx, cancel := context.WithTimeout(h.ctx, 3*time.Second)
	p, ok := h.claudePaneOf(cb, m)(pctx)
	cancel()
	if !ok || p.Gen != m.Gen {
		return "", "", false
	}
	if cr, ok := CwdResolverOf(h.c.cfg.Backend); ok {
		cctx, cancel := context.WithTimeout(h.ctx, 2*time.Second)
		if d, err := cr.WindowCwd(cctx, m.Session, m.Window); err == nil {
			cwd = strings.TrimSuffix(d, deletedSuffix)
		}
		cancel()
	}
	return p.Gen, cwd, true
}
