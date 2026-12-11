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
	"regexp"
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
// `arc-memberships`, `arcs` and `arc-show --outline`, each with arguments this
// code builds. A scope or slug read back from the store is passed on only
// when it is a plain path component (mirror.ValidCairnName).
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
	// cairnRecentProbes bounds how many of the repo's arcs are read for their
	// date in the no-arc fallback; the answer says how many were.
	cairnRecentProbes = 12
	// cairnConcurrency bounds the client processes this host runs at once,
	// across every read.
	cairnConcurrency = 4
	// cairnStdoutMax caps what one call's output is read to.
	cairnStdoutMax = 1 << 20
)

// CairnRunner runs the Cairn client bin with args in dir, bounded by ctx. stdout
// is what it printed (capped); exit is its exit code. err is non-nil only when
// it did not run to an exit: it could not start (exec.ErrNotFound,
// os.ErrNotExist) or ctx ended it.
type CairnRunner func(ctx context.Context, bin string, args []string, dir string) (stdout []byte, exit int, err error)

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
	// CallTimeout bounds one call; 0 is cairnCallTimeout.
	CallTimeout time.Duration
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
func (r *CairnReader) call(ctx context.Context, bin, dir string, args ...string) ([]byte, int, error) {
	r.once.Do(func() { r.sem = make(chan struct{}, cairnConcurrency) })
	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	defer func() { <-r.sem }()
	d := r.CallTimeout
	if d <= 0 {
		d = cairnCallTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	run := r.Run
	if run == nil {
		run = execCairn
	}
	out, code, err := run(cctx, bin, args, dir)
	if err == nil && cctx.Err() != nil {
		err = cctx.Err()
	}
	return out, code, err
}

// execCairn is the real CairnRunner. The client's stderr is discarded: it may
// name a store, and nothing of it is forwarded — the exit code is the answer.
func execCairn(ctx context.Context, bin string, args []string, dir string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var out limitedBuffer
	out.max = cairnStdoutMax
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.Bytes(), ee.ExitCode(), nil
	}
	if err != nil {
		return nil, 0, err
	}
	return out.Bytes(), 0, nil
}

// limitedBuffer keeps the first max bytes written to it and discards the rest
// (still reporting them written, so the process is never blocked on a pipe).
type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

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
	Status string `json:"status"`
	Arcs   []struct {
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
	if r == nil || !r.On {
		return mirror.CairnArc{Status: mirror.CairnDisabled, Detail: "this host's muster-mirror runs without the Cairn arc read (MUSTER_MIRROR_CAIRN)"}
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
		return mirror.CairnArc{Status: mirror.CairnMissing, Detail: "no Cairn client found on this host (MUSTER_MIRROR_CAIRN_BIN, else cairn on the mirror's PATH)"}
	}
	if cwd == "" {
		return mirror.CairnArc{Status: mirror.CairnError, Detail: "the session's working directory could not be read"}
	}
	out, code, err := r.call(ctx, bin, cwd, "arc-memberships", "--session", sessionID, "--repo", cwd, "--json")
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
		a := mirror.CairnArc{Status: mirror.CairnFound}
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
		a := mirror.CairnArc{Status: mirror.CairnNoArc}
		r.recent(ctx, bin, cwd, &a)
		return a
	case cairnRegistrationsUnconfigured:
		return mirror.CairnArc{Status: mirror.CairnError, Detail: "the session's store keeps no arc registrations; nothing was read"}
	}
	return mirror.CairnArc{Status: mirror.CairnError, Detail: "cairn arc-memberships exited 0 with an unknown status"}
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

// The lines of the client's `arcs` and `arc-show --outline` answers this reader
// reads (the only text it parses — the listing has no JSON form). A line that
// does not match is skipped; a listing whose head line is missing is an error.
var (
	arcsHeadRE     = regexp.MustCompile(`^cairn-arcs: status=([a-z-]+) `)
	arcsListRE     = regexp.MustCompile(`^arcs: [0-9]+, `)
	arcsRowRE      = regexp.MustCompile(`^- ([A-Za-z0-9_-]+)/([A-Za-z0-9_-]+) · .*· status ([a-z-]+) · `)
	arcRegisterRE  = regexp.MustCompile(`^registered: (\S+) by .* · reported by the tool at (.+)$`)
	arcSummaryRE   = regexp.MustCompile(`^summary: .* at commit (\S+) \(committed (\S+)\)$`)
	arcsListedWord = "arcs-listed"
)

// recent fills a's fallback: the session's repo's arcs, read for their dates,
// newest first, at most mirror.MaxCairnRecent of them.
func (r *CairnReader) recent(ctx context.Context, bin, cwd string, a *mirror.CairnArc) {
	out, code, err := r.call(ctx, bin, cwd, "arcs", "--repo", cwd)
	if err != nil {
		a.RecentStatus = failed(err).Status
		return
	}
	if code != cairnExitOK {
		a.RecentStatus = byExit("arcs", code).Status
		return
	}
	var listed []mirror.CairnArcItem
	head, inList := "", false
	for _, line := range strings.Split(string(out), "\n") {
		if m := arcsHeadRE.FindStringSubmatch(line); m != nil && head == "" {
			head = m[1]
			continue
		}
		if arcsListRE.MatchString(line) {
			inList = true
			continue
		}
		if !inList {
			continue
		}
		if m := arcsRowRE.FindStringSubmatch(line); m != nil {
			listed = append(listed, mirror.CairnArcItem{Home: m[1], Slug: m[2], Status: m[3]})
		}
	}
	if head == "" {
		a.RecentStatus = mirror.CairnError
		return
	}
	if head != arcsListedWord {
		// The store answered and lists none (no arc registered for the repo).
		return
	}
	a.RecentListed = len(listed)
	probe := listed[:min(len(listed), cairnRecentProbes)]
	var wg sync.WaitGroup
	for i := range probe {
		if !mirror.ValidCairnName(probe[i].Home) || !mirror.ValidCairnName(probe[i].Slug) ||
			strings.HasPrefix(probe[i].Home, "-") || strings.HasPrefix(probe[i].Slug, "-") {
			continue
		}
		wg.Add(1)
		go func(it *mirror.CairnArcItem) {
			defer wg.Done()
			out, code, err := r.call(ctx, bin, cwd, "arc-show", "--scope", it.Home, "--slug", it.Slug, "--outline")
			if err != nil || code != cairnExitOK {
				return
			}
			dateOutline(it, out)
		}(&probe[i])
	}
	wg.Wait()
	var dated []mirror.CairnArcItem
	for _, it := range probe {
		if it.Date != "" {
			dated = append(dated, it)
		}
	}
	a.RecentDated = len(dated)
	sort.SliceStable(dated, func(i, j int) bool { return newer(dated[i].Date, dated[j].Date) })
	a.Recent = dated[:min(len(dated), mirror.MaxCairnRecent)]
}

// dateOutline sets it's date from an `arc-show --outline` answer: the summary's
// commit date when it has one, else the date the registering tool reported,
// else when the store recorded the registration.
func dateOutline(it *mirror.CairnArcItem, out []byte) {
	var reported, registered string
	for _, line := range strings.Split(string(out), "\n") {
		if m := arcSummaryRE.FindStringSubmatch(line); m != nil {
			it.Commit, it.Date, it.DateSource = m[1], m[2], mirror.CairnDateSummaryCommit
			return
		}
		if m := arcRegisterRE.FindStringSubmatch(line); m != nil {
			registered, reported = m[1], m[2]
		}
	}
	// "an unstated time" is what the store prints for a tool that stated none.
	switch {
	case isRFC3339(reported):
		it.Date, it.DateSource = reported, mirror.CairnDateReported
	case isRFC3339(registered):
		it.Date, it.DateSource = registered, mirror.CairnDateRegistered
	}
}

func isRFC3339(s string) bool {
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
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
	notHere := mirror.CairnArc{Status: mirror.CairnNotVisible, Detail: "that window does not run that Claude Code session now"}
	cb, ok := h.claudeBackend()
	if !ok || m.Gen == "" {
		reply(notHere)
		return
	}
	pctx, cancel := context.WithTimeout(h.ctx, 3*time.Second)
	p, ok := h.claudePaneOf(cb, m)(pctx)
	cancel()
	if !ok || p.Gen != m.Gen {
		reply(notHere)
		return
	}
	cwd := ""
	if cr, ok := CwdResolverOf(h.c.cfg.Backend); ok {
		cctx, cancel := context.WithTimeout(h.ctx, 2*time.Second)
		if d, err := cr.WindowCwd(cctx, m.Session, m.Window); err == nil {
			cwd = strings.TrimSuffix(d, deletedSuffix)
		}
		cancel()
	}
	rctx, cancel := context.WithTimeout(h.ctx, cairnReadTimeout)
	defer cancel()
	reply(h.c.cairn.Read(rctx, p.Gen, cwd))
}
