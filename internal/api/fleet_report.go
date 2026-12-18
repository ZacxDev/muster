package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/textscreen"
)

// ---------------------------------------------------------------------------
// THE FLEET REPORT: every session of the owner's with focus activity in a
// window — ended ones included — built in CODE from muster's own rows, never by
// a model. Two doors, one collector (collectFleet) and one encoder per door
// (encodeFleetReport), joined by buildFleetReport:
//
//	the chief's fleet_report tool {since, until?}        ──▶ the report (32 KiB)
//	the owner's own reads, no chief turn: GET
//	   /api/fleet-report and the /fleet-report page
//	   (fleet_report_read.go)                            ──▶ the tool's report
//	a NEW message from a sender on
//	   MUSTER_FLEET_REPORT_SENDERS, VERIFIED by a plugin
//	   with trusted_senders, whose whole
//	   body is a fleet_report_request (answerFleetReport) ──▶ muster files the
//	   report as the message's reply draft, ALREADY APPROVED, and hands the
//	   message to the chief without a turn (16 KiB: a reply draft's cap)
//
// docs/plugins.md#a-fleet-report-request has the contract.
//
// 🔴 OWNERSHIP IS sessions_overview's. Every read runs under the request's
// principal — the owner the plugin token acts as — on tables under FORCE
// row-level security. The request's `member` is echoed nowhere and checked
// nowhere (operator decision): it never selects whose rows are read, and the
// asking side binds a reply to its request by its own target, sender and
// thread. What differs from sessions_overview is only the liveness filter
// (none: an ended session is exactly what a standup needs) and the window
// (the caller's, at most focus.MaxWindowSpan).
//
// 🔴 WHAT LEAVES MUSTER (the MAIL door, fleetMail; operator decision). The
// reply goes to an outside service and from there to an LLM provider, so:
//   - ONLY sessions whose working directory is under a configured prefix
//     (MUSTER_FLEET_REPORT_PATHS) are described. The directory is the one the
//     session's transcript last named, stored with its focus
//     (focus.Focus.Cwd, migration 0065), and is used for this decision only —
//     it is never written into the reply. A session whose directory is
//     unknown — a dispatched agent, an opencode window, a session whose focus was
//     written before 0065 or by a host that predates it, one past the focus
//     retention — is LEFT OUT and counted in the coverage's gaps; one outside
//     the prefixes is left out and not mentioned at all.
//   - Titles, names and repos go UNSCREENED by the agent-text screen, except
//     that credential- and token-shaped runs are cut out
//     (textscreen.StripSecretShaped) and counted.
//   - NO HOST LABELS: every session's host is "", its name is the window's
//     UNQUALIFIED title (never DisplayTitle, which adds " · <host>" when two
//     hosts' titles clash), coverage.hosts is empty, and an offline host is a
//     counted gap, unnamed. The other free-text fields come from the focus
//     summarizer (titles) and the host's repo chip (a directory's basename).
//   - Focus titles only: no description, transcript text, command or tool
//     output — and, with MUSTER_FLEET_CAIRN on (operator decision), each
//     described session's one arc line (fleet_arc.go), screened like every
//     other free-text field.
// The chief's TOOL shows the owner everything, hosts included, unfiltered: its
// answer never leaves muster. The owner's own reads (fleet_report_read.go) add
// one thing the tool leaves out to keep its 32 KiB for sessions: each
// session's latest stored focus, description included (fleetEncodeOpts).
// ---------------------------------------------------------------------------

const (
	fleetReportToolName = "fleet_report"
	// fleetReportRequestType and fleetReportType are the request's and the
	// reply's `type`. The mail's subject is not read: the body decides.
	fleetReportRequestType = "fleet_report_request"
	fleetReportType        = "fleet_report"
	fleetReportVersion     = 1
	// fleetReportMaxIDBytes bounds a request_id.
	fleetReportMaxIDBytes = 64
	// fleetWithheld replaces a free-text field holding a character nobody
	// could see (textscreen.HiddenCharRefusal).
	fleetWithheld = "(withheld by muster: it holds an invisible character)"
	// fleetMaxPRs bounds a session's prs in a reply: the asking side drops a
	// session that lists more.
	fleetMaxPRs = 50
	// fleetReportVia names this door on audit rows and the settle reason.
	fleetReportVia = "fleet_report"
)

func fleetReportToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: fleetReportToolName,
		Description: "A report of EVERY session of your owner's — running agents and mirrored Claude Code windows, ENDED ones included — " +
			"that had focus activity between since and until (RFC 3339; until defaults to now; at most 4 days apart), most recently " +
			"active first: id, kind, name, host, repo (a window's checkout folder name), github_repo (a window's GitHub owner/name, when " +
			"its host reported it), repository (the repository it works in), officer ({project} on an officer's session; " +
			"the Work report groups those as '<project> officers'), state (waiting: something waits on your owner; active: live now; ended), first " +
			"and last seen, the distinct focus titles of the window with their times, and the pull requests it created or pushed. " +
			"Use it for a standup or a 'what was worked on' question; sessions_overview is what live sessions are doing now. " +
			"Size-capped; coverage says what was left out." + focusUntrustedTail,
		Parameters: objSchema(map[string]any{
			"since": strProp("The window's start, RFC 3339."),
			"until": strProp("The window's end, RFC 3339; default now."),
		}, "since")}
}

// FleetReport is the fleet-report request's configuration
// (MUSTER_FLEET_REPORT_SENDERS, MUSTER_FLEET_REPORT_PATHS) and the store that
// files muster's own reply. nil — the senders unset — is OFF: every such mail
// is handed on exactly as before. The fleet_report TOOL needs none of it.
type FleetReport struct {
	Senders plugins.SenderList
	Paths   plugins.FleetReportPaths
	Replies plugins.MusterReplier
}

// fleetReportOn reports whether the request door is on. No prefixes is OFF
// too, never "describe everything" (the boot refuses that configuration; this
// holds whatever wires the struct).
func (s *Server) fleetReportOn() bool {
	return s.ext.FleetReport != nil && len(s.ext.FleetReport.Senders) > 0 && len(s.ext.FleetReport.Paths) > 0 &&
		s.ext.FleetReport.Replies != nil
}

// --- the report -------------------------------------------------------------

type fleetFocus struct {
	Title string `json:"title"`
	At    string `json:"at"`
}

type fleetSession struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	Host string `json:"host"`
	// Where is a listed window's exact tmux target (mirror.Where) — the
	// chief's door only: it names a host, so the mail door never carries it.
	Where string  `json:"where,omitempty"`
	Repo  *string `json:"repo"`
	// GitHubRepo is a mirrored window's GitHub owner/name, as its host
	// reported it (mirror.SessionView.GitHubRepo): the repository a window
	// in a worktree or a folder named unlike its repository really works in,
	// where repo is only the folder's name. The chief's door and the owner's
	// reads only: the mail's shape is the contract's, exactly.
	GitHubRepo *string `json:"github_repo,omitempty"`
	// Repository is the repository the session works in by THE ONE
	// repository rule (focus.RepoOf, via repository): a vote among its pull
	// requests IN THE WINDOW plus one for its checkout, else github_repo,
	// else an agent's <owner>/<name> repo (never a folder's name: none, the
	// page's Other) — what the page groups by. The same rule and key as
	// fleet_list's and focus_search's `repository`, but NOT always the same
	// value: those have no window and weigh the session's newest
	// focus.RepoRecentPRs pull requests, so a session whose older work in the
	// window was in one repository and whose latest pull requests are in
	// another can be named differently by the two. repo and github_repo keep their
	// meanings (the folder or agent repo; the window's origin). The chief's
	// door and the owner's reads only: the mail's shape is the contract's.
	Repository *string `json:"repository,omitempty"`
	// Current is the session's latest stored focus — title, description and
	// when it was written — for the OWNER'S reads only (fleetEncodeOpts):
	// the tool leaves it out to keep its 32 KiB for sessions, and the mail
	// carries no description at all.
	Current *fleetCurrentFocus `json:"current,omitempty"`
	// Officer is set on an officer's session only (fleetOfficerFact): the
	// chief's door and the owner's reads, never the mail. Its presence says
	// "this session is an officer's instance"; its project is the officer's
	// area; what it is on now and its last finished item are the owner's
	// reads only (fleetEncodeOpts.Current), as the current focus is.
	Officer   *fleetOfficer `json:"officer,omitempty"`
	State     string        `json:"state"`
	FirstSeen string        `json:"first_seen"`
	LastSeen  string        `json:"last_seen"`
	Focus     []fleetFocus  `json:"focus"`
	PRs       []string      `json:"prs"`
	// prRepos is the collector's fleetFact.PRRepos (never encoded): the
	// repository rule's pull requests newest first, nil when unknown.
	prRepos []string
}

// fleetOfficer is an officer's session as the report carries it. Project is
// the officer's area (officers.Officer.Area: `inbox:acme` → "acme"). Now is
// the item its instance has claimed, Last the officer's last finished item
// (the officer's, not the instance's: fleetOfficerOf): the owner's reads
// only.
type fleetOfficer struct {
	Project string            `json:"project,omitempty"`
	Now     *fleetOfficerItem `json:"now,omitempty"`
	Last    *fleetOfficerItem `json:"last,omitempty"`
}

// fleetOfficerItem is one officer item in words: its title (the officer
// page's rule, itemTitle) and when it was picked up (Now) or finished
// (Last).
type fleetOfficerItem struct {
	Title string `json:"title"`
	At    string `json:"at"`
}

// prReposNewest is prs' repositories, one per pull request, most recently
// seen first (PRSession.LastSeen; pull requests seen at the same instant keep
// prs' own order): the repository rule's prRepos, whose tie goes to the
// newest pull request's repository. nil for none.
func prReposNewest(prs []plugins.PRSession) []string {
	if len(prs) == 0 {
		return nil
	}
	byTime := slices.Clone(prs)
	slices.SortStableFunc(byTime, func(a, b plugins.PRSession) int { return b.LastSeen.Compare(a.LastSeen) })
	out := make([]string, len(byTime))
	for i, p := range byTime {
		out[i] = p.Repo
	}
	return out
}

// fleetCurrentFocus is a session's latest stored focus (focus.Focus): its
// title, its one-to-three-sentence description and when it was written.
type fleetCurrentFocus struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	At          string `json:"at"`
}

type fleetCoverage struct {
	Sessions int      `json:"sessions"`
	Omitted  int      `json:"omitted"`
	Hosts    []string `json:"hosts"`
	Gaps     []string `json:"gaps"`
}

// fleetWindow is the window as the request spelled it (echoed), or as the
// tool read it.
type fleetWindow struct {
	Since string `json:"since"`
	Until string `json:"until"`
	Zone  string `json:"zone,omitempty"`
}

// fleetReport is the reply (and the tool's answer). Untrusted is the tool's
// only: the mail's shape is the contract's, exactly.
type fleetReport struct {
	Type        string         `json:"type"`
	V           int            `json:"v"`
	RequestID   *string        `json:"request_id,omitempty"`
	GeneratedAt string         `json:"generated_at"`
	Window      fleetWindow    `json:"window"`
	Coverage    fleetCoverage  `json:"coverage"`
	Sessions    []fleetSession `json:"sessions"`
	// Arcs is the sessions' arc lines, one fenced block (fleet_arc.go), and
	// ArcsOmitted how many of the listed sessions' lines the size cap left
	// out. Both absent without MUSTER_FLEET_CAIRN, and when no listed session
	// has one.
	Arcs        string `json:"arcs,omitempty"`
	ArcsOmitted int    `json:"arcs_omitted,omitempty"`
	Untrusted   string `json:"untrusted,omitempty"`
}

// fleetError is an error reply: no data.
type fleetError struct {
	Type      string `json:"type"`
	V         int    `json:"v"`
	RequestID string `json:"request_id"`
	Error     string `json:"error"`
}

// errFleetReport is a report that could not be built, in words the reply
// carries.
type errFleetReport string

func (e errFleetReport) Error() string { return string(e) }

// fleetMail is how the MAIL door narrows the report (see the file comment);
// nil is the chief's tool, which shows the owner everything.
type fleetMail struct {
	paths plugins.FleetReportPaths
}

// --- the collector ----------------------------------------------------------
//
// 🔴 ONE COLLECTOR, DOORS ENCODE. collectFleet reads muster's rows into typed,
// UNNARROWED facts — hosts, the host-qualified name, the stored working
// directory and every pull request included — and is the only reader of the
// window history for a report. What leaves muster is decided ONLY by an
// encoder (encodeFleetReport): the mail door's prefix filter, host blanking,
// unqualified name, secret cut and per-session PR cap all live there. A field
// added to fleetFact reaches no output until an encoder writes it.

// fleetFact is one session as muster's rows describe it, before any door
// narrows or encodes it. Free text is RAW: not normalised, not screened.
type fleetFact struct {
	Subject focus.Subject
	// Name is the session's stable name (internal/sessionname), as the
	// owner's own views call it — with no human name, an agent's slug or a
	// window's DisplayTitle (which appends " · <host>" when two listed
	// entries share a title). Title is a window's UNQUALIFIED title (an
	// agent's: its Name). Both "" when the hub or agent list no longer knows
	// the session.
	Name, Title string
	Host        string // a mirrored window's host; "" for an agent or an unknown window
	Where       string // a listed window's mirror.Where; "" otherwise
	Repo        string // the agent's Repo or the window's repo chip; "" none
	// GitHubRepo is a listed window's GitHub owner/name (the host's word,
	// mirror.SessionView.GitHubRepo); "" for an agent or when unknown.
	GitHubRepo string
	State      string // "waiting", "active" or "ended"
	FirstAt    time.Time
	LastAt     time.Time
	Titles     []focus.TitleAt
	// TitlesOmitted counts the window's older titles past focus.MaxWindowTitles.
	TitlesOmitted int
	PRs           []string // every pull request recorded for it, uncapped; nil none
	// PRRepos is PRs' repositories, one per pull request, most recently seen
	// first (prReposNewest), for the repository rule; nil for none.
	PRRepos []string
	// Cwd is the working directory stored with its focus, as stored (raw;
	// focus.CleanCwd decides whether it is known). "" unknown.
	Cwd string
	// Arc is a listed online window's cached arc (SessionView.Arc), set only
	// with the arc lines on (fleetArcsOn); nil otherwise.
	Arc *mirror.WindowArc
	// Current is the session's latest stored focus (its focus row, whenever
	// it was written), raw; nil when it has none.
	Current *fleetCurrent
	// Officer is set when the session is an officer's instance
	// (fleetOfficerOf); nil for every other session.
	Officer *fleetOfficerFact
}

// fleetOfficerFact is an officer's instance as muster's rows describe it.
// Project is its declared officer's area (officers.Officer.Area). Now is the
// item this instance holds, Last its officer's newest finished item, both
// read from the built-in officer store (nil when it has none, or the officer
// is HQ-served): raw, unscreened.
type fleetOfficerFact struct {
	Project   string
	Now, Last *fleetOfficerItemFact
}

// fleetOfficerItemFact is one officer item: its title in words (itemTitle)
// and when it was picked up or finished.
type fleetOfficerItemFact struct {
	Title string
	At    time.Time
}

// fleetCurrent is a session's latest stored focus as its row holds it.
type fleetCurrent struct {
	Title, Description string
	At                 time.Time
}

// fleetOffline is a mirror host that is offline, and since when (zero:
// unknown).
type fleetOffline struct {
	Host  string
	Since time.Time
}

// fleetCollected is one collection: the sessions with focus activity in the
// window, most recently active first, the chief left out, and what could not
// be read. The gap fields are typed, not worded, so each door words — or
// withholds — them itself (the mail door never names a host).
type fleetCollected struct {
	Facts []fleetFact
	// Omitted counts sessions active in the window past the read's limit.
	Omitted int
	// Online is the online mirror hosts, sorted; Offline the offline ones,
	// sorted by host.
	Online  []string
	Offline []fleetOffline
	// AgentsUnread says why agents' names and liveness are unknown ("" when
	// they are known); MirrorOff that there is no mirrored-session registry;
	// PRsUnread why sessions' pull requests are unknown ("" when known);
	// CwdUnread that the stored working directories could not be read.
	AgentsUnread string
	MirrorOff    bool
	PRsUnread    string
	CwdUnread    bool
	// ArcNonce is the arcs block's fence nonce, drawn by collectFleet with
	// the arc lines on ("" off: no fact carries an arc then).
	ArcNonce string
}

// collectFleet is ctx's principal's sessions with focus activity in [since,
// until], the chief (exclude) left out, reading at most limit sessions from
// the window history. It reads under ctx's principal on tables under FORCE
// row-level security, exactly as sessions_overview does. officerItems reads
// officers' work items too (fleetReadsOfficerItems: only a door that writes
// them asks).
func (s *Server) collectFleet(ctx context.Context, exclude int64, since, until time.Time, limit int, officerItems bool) (fleetCollected, error) {
	var c fleetCollected
	if s.ext.Focus == nil {
		return c, errFleetReport("session focus is off on this muster, so it keeps no session history to report")
	}
	wr, err := s.ext.Focus.WindowHistory(ctx, since, until, limit)
	if err != nil {
		s.logger.Printf("fleet_report: window history: %v", err)
		return c, errFleetReport("the session history could not be read")
	}
	c.Omitted = wr.Omitted

	// Agents: name, repo, and whether each is running now.
	byAgent := map[int64]agents.Agent{}
	running := map[int64]bool{}
	if s.ext.Agents == nil {
		c.AgentsUnread = "no agent store"
	} else if list, err := s.ext.Agents.List(ctx); err != nil {
		s.logger.Printf("fleet_report: list agents: %v", err)
		c.AgentsUnread = "the agent list could not be read"
	} else {
		idx := s.instanceIndex(ctx)
		// A host officer instance's row is never provisioned and is seen as its
		// window (agents.ProvisionedOnly; the hostRowConsumers ledger).
		for _, a := range agents.ProvisionedOnly(list) {
			byAgent[a.ID] = a
			running[a.ID] = liveStatusIndexed(a, idx) == agents.StatusRunning
		}
	}

	// Mirrored windows: every entry the hub knows, online or recently offline.
	byKey := map[string]mirror.SessionView{}
	if s.ext.Mirror == nil {
		c.MirrorOff = true
	} else {
		hv := s.ext.Mirror.Hosts(ctx)
		sort.Slice(hv, func(i, j int) bool { return hv[i].Host < hv[j].Host })
		for _, h := range hv {
			if h.Online {
				c.Online = append(c.Online, h.Host)
			} else {
				c.Offline = append(c.Offline, fleetOffline{Host: h.Host, Since: h.OfflineSince})
			}
		}
		for _, e := range mirror.Ordered(hv) { // most recently active first
			k := e.SessionKey()
			if k == "" {
				continue
			}
			if have, ok := byKey[k]; !ok || (e.Online && !have.Online) {
				byKey[k] = e
			}
		}
	}

	pending := s.pendingBySubject(ctx)
	arcsOn := s.fleetArcsOn(ctx)
	if arcsOn {
		c.ArcNonce = fence.NewNonce()
	}

	var mirrorKeys []string
	for _, w := range wr.Subjects {
		if w.Subject.Kind == focus.KindMirror {
			mirrorKeys = append(mirrorKeys, w.Subject.Key)
		}
	}
	prs := map[string][]plugins.PRSession{}
	if s.ext.PRSessions == nil {
		c.PRsUnread = "not recorded"
	} else if got, err := s.ext.PRSessions.SessionPRs(ctx, mirrorKeys, since); err != nil {
		s.logger.Printf("fleet_report: session prs: %v", err)
		c.PRsUnread = "could not be read"
	} else {
		prs = got
	}

	// Each session's working directory is the one its focus row stores
	// (cwd.go). Only an encoder decides what it is used for.
	cwds := map[focus.Subject]string{}
	list, err := s.ext.Focus.List(ctx)
	if err != nil {
		s.logger.Printf("fleet_report: focus list: %v", err)
		c.CwdUnread = true
	}
	// names is the same rows as the name rule's index (names.go): every
	// session in the report is named by its stable name.
	names := focusIndex{}
	for _, f := range list {
		cwds[f.Subject] = f.Cwd
		names[f.Subject] = f
	}

	officerOf := s.fleetOfficerReader(ctx, until, s.fleetOfficerItemStore(officerItems))

	c.Facts = []fleetFact{}
	for _, w := range wr.Subjects {
		if w.Subject.Kind == focus.KindAgent && w.Subject.AgentID() == exclude {
			continue
		}
		f := fleetFact{Subject: w.Subject, State: "ended", FirstAt: w.FirstAt, LastAt: w.LastAt, Titles: w.Titles,
			TitlesOmitted: w.TitlesOmitted, Cwd: cwds[w.Subject]}
		if cur, ok := names[w.Subject]; ok && cur.Has() {
			f.Current = &fleetCurrent{Title: cur.Title, Description: cur.Description, At: cur.UpdatedAt}
		}
		switch w.Subject.Kind {
		case focus.KindAgent:
			id := w.Subject.AgentID()
			if a, ok := byAgent[id]; ok {
				f.Name, f.Repo = names.agentName(a).Text, a.Repo
				f.Title = f.Name
				f.Officer = officerOf(a)
			}
			if running[id] {
				f.State = "active"
			}
		case focus.KindMirror:
			if e, ok := byKey[w.Subject.Key]; ok {
				f.Name, f.Title, f.Host, f.Repo, f.Where = names.mirrorName(e).Text, e.Title(), e.Host, e.Repo, e.Where()
				f.GitHubRepo = e.GitHubRepo
				if !e.Online {
					f.Where += whereHostOffline // its last-known window
				}
				if e.Online {
					f.State = "active"
					if arcsOn {
						f.Arc = e.Arc
					}
				}
			}
			for _, p := range prs[w.Subject.Key] {
				f.PRs = append(f.PRs, p.Ref())
			}
			f.PRRepos = prReposNewest(prs[w.Subject.Key])
		}
		if pending[w.Subject] != nil {
			f.State = "waiting"
		}
		c.Facts = append(c.Facts, f)
	}
	return c, nil
}

// fleetOfficerItemsRead bounds the held items (claimed or waiting)
// fleetOfficerReader reads per officer, newest first, to find the one an
// instance holds: the store's own cap on one read (ActivityItemsWhere). An
// officer with more items waiting on answers than that, all newer than its
// claim, shows its last finished item instead.
const fleetOfficerItemsRead = 200

// fleetOfficerItems is the one officer-store read the report makes
// (builtin.Store.ActivityItems, the officer page's own read); a counting fake
// stands in for it in tests.
type fleetOfficerItems interface {
	ActivityItems(ctx context.Context, owner int64, officer string, events []string, scheduledOnly bool, before time.Time,
		limit int) ([]builtin.ActivityItem, error)
}

// fleetOfficerItemStore is the officer store the collector reads items from
// when wanted (fleetReadsOfficerItems), nil — read none — when it is not
// wanted, there is no store, or officers are off.
func (s *Server) fleetOfficerItemStore(wanted bool) fleetOfficerItems {
	if !wanted || s.officerStore == nil || s.featureOff(features.Officers) {
		return nil
	}
	return s.officerStore
}

// fleetReadsOfficerItems reports whether a door's encoding uses officer items
// (fleetOfficer.Now, .Last): the owner's reads only (opts.Current), never the
// chief's tool or the mail — so those two read none.
func fleetReadsOfficerItems(mail *fleetMail, opts fleetEncodeOpts) bool {
	return mail == nil && opts.Current
}

// fleetOfficerReader is the collector's officer read (fleetOfficerOf for
// each agent of the report), reading each built-in officer's items from
// store once per report (nil: none): its claimed items, and its newest item
// finished BEFORE until (the window's end, so a past window's card shows the
// last finish inside it). A failed read is logged and leaves the items out:
// the session is still grouped as the officer's, and its card falls back to
// its focus. Deterministic reads only, no model.
func (s *Server) fleetOfficerReader(ctx context.Context, until time.Time, store fleetOfficerItems) func(agents.Agent) *fleetOfficerFact {
	type items struct{ working, finished []builtin.ActivityItem }
	read := map[string]items{}
	// ActivityItems' bound is strict; a microsecond (Postgres' resolution)
	// past until keeps a finish at the window's end.
	finishedBefore := until.Add(time.Microsecond)
	if until.IsZero() {
		finishedBefore = feedNoCursor
	}
	return func(a agents.Agent) *fleetOfficerFact {
		o, _, bound := s.officerOf(a)
		if !bound {
			return nil // not an officer's: no declared officer claims it
		}
		var it items
		if o.IsBuiltin() && store != nil {
			var ok bool
			if it, ok = read[o.Key()]; !ok {
				var err error
				if it.working, err = store.ActivityItems(ctx, o.Owner, o.ID, []string{builtin.EventWorking}, false,
					feedNoCursor, fleetOfficerItemsRead); err != nil {
					s.logger.Printf("fleet_report: officer %s: claimed items: %v", o.ID, err)
				}
				if it.finished, err = store.ActivityItems(ctx, o.Owner, o.ID, []string{builtin.EventFinished}, false,
					finishedBefore, 1); err != nil {
					s.logger.Printf("fleet_report: officer %s: finished items: %v", o.ID, err)
				}
				read[o.Key()] = it
			}
		}
		return fleetOfficerOf(a, o, it.working, it.finished)
	}
}

// fleetOfficerOf is agent a's officer facts, given o — the declared officer
// a is an instance of (Server.officerOf, THE binding rule: its name AND its
// owner; an agent it does not bind is no officer's, and the report treats it
// as any agent) — and that officer's items, newest first: working (its
// claimed and waiting items) and finished. Project is o's area; Now is the
// newest item CLAIMED BY a itself (an item another instance holds is not
// this card's, and a waiting item is held by none); Last is the officer's
// newest finished item.
//
// ⚠ Last is the OFFICER'S, not the instance's: a finished item's claim is
// cleared when it ends (officer_items.claimed_by = NULL), so which instance
// finished it is not recorded, and two instances of one officer show the
// same last item.
func fleetOfficerOf(a agents.Agent, o officers.Officer, working, finished []builtin.ActivityItem) *fleetOfficerFact {
	f := &fleetOfficerFact{Project: o.Area()}
	for _, it := range working {
		if it.Status == officers.StatusClaimed && it.ClaimedBy == a.Name {
			f.Now = &fleetOfficerItemFact{Title: itemTitle(it), At: it.At}
			break
		}
	}
	if len(finished) > 0 {
		f.Last = &fleetOfficerItemFact{Title: itemTitle(finished[0]), At: finished[0].At}
	}
	return f
}

// --- the encoders -----------------------------------------------------------

// buildFleetReport is the report of ctx's principal's sessions with focus
// activity in [since, until], the chief (exclude) left out, encoded within
// maxBytes; mail non-nil narrows it for the mail door, opts adds what the
// owner's own reads carry. window is what the report echoes. It is
// collectFleet, then encodeFleetReport.
func (s *Server) buildFleetReport(ctx context.Context, exclude int64, since, until time.Time, window fleetWindow,
	requestID *string, mail *fleetMail, maxBytes int, opts fleetEncodeOpts) (string, error) {
	// 🔴 THE MAIL DOOR FILTERS BEFORE IT CAPS. Its omitted count must be of
	// sessions it may describe: a cap applied before the prefix filter would
	// count — and so reveal — sessions outside the prefixes. So it reads the
	// wider scan, and encodeFleetReport caps after filtering.
	limit := focus.MaxWindowSubjects
	if mail != nil {
		limit = focus.MaxWindowScan
	}
	c, err := s.collectFleet(ctx, exclude, since, until, limit, fleetReadsOfficerItems(mail, opts))
	if err != nil {
		return "", err
	}
	return encodeFleetReport(c, window, requestID, s.now(), mail, maxBytes, opts)
}

// fleetEncodeOpts is what an encoding adds beyond the tool's report.
type fleetEncodeOpts struct {
	// Current writes each session's latest stored focus (fleetSession.Current):
	// the owner's own reads (fleet_report_read.go) only. 🔴 The mail door
	// never carries it, whatever this says.
	Current bool
	// Until is the window's end: a current focus written AFTER it is left
	// out, so a past window's card never shows what the session did later.
	// Zero: no bound.
	Until time.Time
}

// encodeFleetReport encodes c for a door within maxBytes: mail nil is the
// chief's tool (everything, hosts included: it never leaves muster); mail
// non-nil is the mailed reply, narrowed as the file comment says. This is
// the ONLY place a door's narrowing lives. opts (at most one; none is the
// tool's report) adds what the owner's own reads carry (fleetEncodeOpts).
func encodeFleetReport(c fleetCollected, window fleetWindow, requestID *string, now time.Time, mail *fleetMail,
	maxBytes int, opts ...fleetEncodeOpts) (string, error) {
	var o fleetEncodeOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	return encodeFleetReportOpts(c, window, requestID, now, mail, maxBytes, o, fillFleetArcs)
}

// encodeFleetReportFill is encodeFleetReport with its arcs block filled by
// fill (fillFleetArcs; its equivalence test passes the first form as well).
func encodeFleetReportFill(c fleetCollected, window fleetWindow, requestID *string, now time.Time, mail *fleetMail,
	maxBytes int, fill fleetArcFill) (string, error) {
	return encodeFleetReportOpts(c, window, requestID, now, mail, maxBytes, fleetEncodeOpts{}, fill)
}

// encodeFleetReportOpts is encodeFleetReportFill with opts (fleetEncodeOpts).
func encodeFleetReportOpts(c fleetCollected, window fleetWindow, requestID *string, now time.Time, mail *fleetMail,
	maxBytes int, opts fleetEncodeOpts, fill fleetArcFill) (string, error) {
	var gaps []string
	gap := func(format string, a ...any) { gaps = append(gaps, fmt.Sprintf(format, a...)) }
	if c.AgentsUnread != "" {
		gap("%s: agents' names and liveness are unknown", c.AgentsUnread)
	}
	if c.MirrorOff {
		gap("no mirrored-session registry: mirrored sessions' names, hosts and liveness are unknown")
	}
	// 🔴 THE MAIL DOOR NAMES NO HOST: not in coverage.hosts, not in a gap.
	hosts := []string{}
	if mail == nil && c.Online != nil {
		hosts = append(hosts, c.Online...)
	}
	if mail != nil {
		if len(c.Offline) > 0 {
			gap("%d mirror host(s) offline: whether their sessions are still running is unknown", len(c.Offline))
		}
	} else {
		for _, h := range c.Offline {
			since := "an unknown time"
			if !h.Since.IsZero() {
				since = h.Since.UTC().Format(time.RFC3339)
			}
			gap("host %s has been offline since %s: whether its sessions are still running is unknown", h.Host, since)
		}
	}
	switch c.PRsUnread {
	case "":
	case "not recorded":
		gap("pull-request authorship is not recorded on this muster, so no session lists its pull requests")
	default:
		gap("the pull requests sessions authored could not be read")
	}
	if mail != nil && c.CwdUnread {
		gap("the sessions' working directories could not be read, so none is described")
	}

	withheld, secrets, titlesLeft, prsLeft, unknownCwd := 0, 0, 0, 0, 0
	// screen is THE screen of a free-text field, the one every field and
	// both forms of an arc line pass: normalised; withheld whole when it holds
	// a character nobody could see; on the mail door, every secret-shaped run
	// cut out. cut reports that it withheld or cut anything; count, that the
	// coverage gaps count it.
	screen := func(v string, count bool) (out string, cut bool) {
		v = textscreen.NormalizeAgentText(strings.TrimSpace(v))
		if v == "" {
			return v, false
		}
		if textscreen.HiddenCharRefusal(v) != "" {
			if count {
				withheld++
			}
			return fleetWithheld, true
		}
		if mail != nil {
			var n int
			v, n = textscreen.StripSecretShaped(v)
			if count {
				secrets += n
			}
			return v, n > 0
		}
		return v, false
	}
	field := func(v string) string {
		out, _ := screen(v, true)
		return out
	}
	// officerItem is an officer's item for the owner's reads: its title
	// screened like the current focus (and, like it, not counted: the
	// coverage stays the tool's), left out when it was picked up or finished
	// after the window's end (opts.Until), as a current focus written later
	// is, or when its title screens to nothing.
	officerItem := func(it *fleetOfficerItemFact) *fleetOfficerItem {
		if it == nil || (!opts.Until.IsZero() && it.At.After(opts.Until)) {
			return nil
		}
		t, _ := screen(it.Title, false)
		if t == "" {
			return nil
		}
		return &fleetOfficerItem{Title: t, At: it.At.UTC().Format(time.RFC3339)}
	}
	// screenArc is a session's two arc lines, built from its arc's text
	// screened PART BY PART — home, slug, status, role, the state-now head —
	// never as the joined line: "home/slug" joins two names into one run of
	// token characters, which the secret screen would read as a token. Each
	// part is counted. 🔴 A part that holds an invisible character withholds
	// the whole line; a session any part of which the screen changed gets NO
	// compact line (the compact form cuts its parts short, so the full line
	// is the only form whose cut parts the screen saw whole).
	screenArc := func(a *mirror.WindowArc) (full, compact string) {
		if a == nil {
			return "", ""
		}
		sa := *a
		cut, hidden := false, false
		part := func(v string) string {
			if v == "" {
				return v
			}
			out, c := screen(v, true)
			cut = cut || c
			hidden = hidden || out == fleetWithheld
			return out
		}
		if len(a.Arc.Arcs) > 0 {
			it := a.Arc.Arcs[0]
			it.Home, it.Slug, it.Status, it.Role = part(it.Home), part(it.Slug), part(it.Status), part(it.Role)
			if len(it.StateNow) > 0 {
				it.StateNow = []string{part(it.StateNow[0])}
			}
			sa.Arc.Arcs = append([]mirror.CairnArcItem{it}, a.Arc.Arcs[1:]...)
		}
		full = fleetArcLine(&sa, now, false)
		switch {
		case full == "":
			return "", ""
		case hidden:
			return fleetWithheld, ""
		case cut:
			return full, ""
		}
		return full, fleetArcLine(&sa, now, true)
	}
	rows := []fleetSession{}
	var arcs []fleetArcAt
	for _, f := range c.Facts {
		if mail != nil {
			// 🔴 FAIL CLOSED: no stored directory, or one that is not well
			// formed, is unknown — whatever kind of session it is.
			cwd, ok := focus.CleanCwd(f.Cwd)
			if !ok {
				unknownCwd++
				continue
			}
			if !mail.paths.Contains(cwd) {
				continue // outside the prefixes: never described, never counted
			}
		}
		row := fleetSession{ID: f.Subject.String(), Kind: string(f.Subject.Kind), State: f.State,
			FirstSeen: f.FirstAt.UTC().Format(time.RFC3339), LastSeen: f.LastAt.UTC().Format(time.RFC3339),
			Name: f.Name, Host: f.Host, Where: f.Where, Focus: []fleetFocus{}, PRs: []string{}}
		if mail != nil {
			// 🔴 THE MAIL DOOR NAMES A SESSION BY ITS UNQUALIFIED TITLE.
			// DisplayTitle appends " · <host>" when two listed entries share
			// a title (mirror's qualify) — a host label inside the name.
			row.Name, row.Host, row.Where = f.Title, "", ""
		}
		row.prRepos = f.PRRepos
		if f.PRs != nil {
			row.PRs = f.PRs
			if mail != nil && len(f.PRs) > fleetMaxPRs {
				prsLeft += len(f.PRs) - fleetMaxPRs
				row.PRs = f.PRs[:fleetMaxPRs]
			}
		}
		row.Name = field(row.Name)
		row.Where = field(row.Where)
		if repo := field(f.Repo); repo != "" {
			row.Repo = &repo
		}
		if mail == nil {
			if gh := field(f.GitHubRepo); gh != "" {
				row.GitHubRepo = &gh
			}
			if f.Officer != nil {
				row.Officer = &fleetOfficer{Project: f.Officer.Project}
				if opts.Current {
					row.Officer.Now = officerItem(f.Officer.Now)
					row.Officer.Last = officerItem(f.Officer.Last)
				}
			}
			if r := field(row.repository()); r != "" {
				row.Repository = &r
			}
			if opts.Current && f.Current != nil && (opts.Until.IsZero() || !f.Current.At.After(opts.Until)) {
				// Screened like every field, but NOT counted: the current title
				// is usually one of the window's titles too, already counted
				// there, and the coverage must stay the tool's.
				if t, _ := screen(f.Current.Title, false); t != "" {
					desc, _ := screen(f.Current.Description, false)
					row.Current = &fleetCurrentFocus{Title: t, Description: desc, At: f.Current.At.UTC().Format(time.RFC3339)}
				}
			}
		}
		for _, t := range f.Titles {
			row.Focus = append(row.Focus, fleetFocus{Title: field(t.Title), At: t.At.UTC().Format(time.RFC3339)})
		}
		titlesLeft += f.TitlesOmitted
		// Screened like every other free-text field, part by part (screenArc).
		if l, compact := screenArc(f.Arc); l != "" {
			arcs = append(arcs, fleetArcAt{row: len(rows), e: fleetArcEntry{id: row.ID, line: l}, compact: compact})
		}
		rows = append(rows, row)
	}
	omitted := c.Omitted
	if mail != nil {
		// The cap, on the sessions the reply may describe only.
		omitted = 0
		if len(rows) > focus.MaxWindowSubjects {
			omitted = len(rows) - focus.MaxWindowSubjects
			rows = rows[:focus.MaxWindowSubjects]
		}
		if c.Omitted > 0 {
			gap("more sessions were active in the window than muster reads for one report; some may be left out")
		}
	}

	rep := fleetReport{Type: fleetReportType, V: fleetReportVersion, RequestID: requestID,
		GeneratedAt: now.UTC().Format(time.RFC3339), Window: window, Sessions: rows}
	// sizer sizes the arcs block's candidates from per-line bytes, each line
	// rendered once across every fill below (fleetArcSizer).
	sizer := newFleetArcSizer(c.ArcNonce, func(v string) string { return asciiJSON(v) })
	// fillArcs is the shown sessions' arcs block within budget bytes
	// (fillFleetArcs), keyed among the shown sessions.
	fillArcs := func(budget int) fleetArcPlan {
		var listed []fleetArcAt
		for _, a := range arcs {
			if a.row < len(rep.Sessions) {
				listed = append(listed, a)
			}
		}
		if len(listed) == 0 {
			return fleetArcPlan{}
		}
		ids := make([]string, len(rep.Sessions))
		for i, r := range rep.Sessions {
			ids[i] = r.ID
		}
		// The keys, cut once among the shown sessions (fleetArcKeys).
		return fill(listed, fleetArcKeys(ids), budget, sizer)
	}
	encode := func(omitted int) string {
		g := append([]string(nil), gaps...)
		if titlesLeft > 0 {
			g = append(g, fmt.Sprintf("%d older focus title(s) left out (at most %d per session)", titlesLeft, focus.MaxWindowTitles))
		}
		if withheld > 0 {
			g = append(g, fmt.Sprintf("%d field(s) withheld (an invisible character)", withheld))
		}
		if secrets > 0 {
			g = append(g, fmt.Sprintf("%d secret-shaped string(s) removed", secrets))
		}
		if prsLeft > 0 {
			g = append(g, fmt.Sprintf("%d pull request(s) left out (at most %d per session)", prsLeft, fleetMaxPRs))
		}
		if unknownCwd > 0 {
			g = append(g, fmt.Sprintf("%d session(s) whose working directory muster does not know were left out", unknownCwd))
		}
		if g == nil {
			g = []string{}
		}
		rep.Coverage = fleetCoverage{Sessions: len(rep.Sessions), Omitted: omitted, Hosts: hosts, Gaps: g}
		return asciiJSON(rep)
	}
	// plan is the encoding of the shown sessions with no arcs field, and the
	// arcs block planned for them: the arc lines get their slice
	// (fleetArcReserveBytes), or all the room the sessions leave when that is
	// more.
	plan := func(omitted int) (string, fleetArcPlan) {
		rep.Arcs, rep.ArcsOmitted = "", 0
		base := encode(omitted)
		return base, fillArcs(max(fleetArcReserveBytes, maxBytes-len(base)-fleetArcsOmittedRoom))
	}
	// planned is the size of the encoding a plan makes, unrendered: base with
	// the arcs field and the arcs_omitted field added (asciiJSON writes each,
	// after sessions, as `,"<name>":<value>`; the block's bytes, `,"arcs":`
	// included, are the plan's).
	planned := func(base string, p fleetArcPlan) int {
		n := len(base) + p.bytes
		if p.omitted > 0 {
			n += len(`,"arcs_omitted":`) + len(strconv.Itoa(p.omitted))
		}
		return n
	}
	// render is the encoding a plan makes, its block rendered.
	render := func(omitted int, base string, p fleetArcPlan) string {
		if len(p.entries) == 0 && p.omitted == 0 {
			return base
		}
		if len(p.entries) > 0 {
			rep.Arcs = fleetArcsBlock(p.entries, c.ArcNonce)
		}
		rep.ArcsOmitted = p.omitted
		return encode(omitted)
	}
	// 🔴 THE HARD CAP, with a slice held for the arc lines
	// (fleetArcReserveBytes, filled by fillArcs): sessions are dropped from
	// the oldest-active end, each counted, and their lines with them, until
	// the whole encoding fits. With no session left there is no arc line
	// either, so what still does not fit cannot be made to. A plan is
	// rendered only once its size says it fits, and the cap is then held on
	// the RENDERED bytes: a plan that misjudged its size drops sessions on.
	for {
		base, p := plan(omitted)
		if planned(base, p) <= maxBytes {
			if out := render(omitted, base, p); len(out) <= maxBytes {
				return out, nil
			}
		}
		if len(rep.Sessions) == 0 {
			return "", errFleetReport("the report does not fit a reply even with no sessions in it")
		}
		rep.Sessions = rep.Sessions[:len(rep.Sessions)-1]
		omitted++
	}
}

// fleetArcAt is a report row's arc lines (fleet_arc.go), with its row's
// index: e its full line, compact its compact one ("" for none: a status that
// read nothing has no compact line, nor has a line the screen changed).
type fleetArcAt struct {
	row     int
	e       fleetArcEntry
	compact string
}

// fleetArcFill plans a report's arcs block: listed is the shown sessions'
// lines in the report's order (at least one), keys each one's key, budget the
// bytes the block may take, z its sizer (and nonce).
type fleetArcFill func(listed []fleetArcAt, keys map[string]string, budget int, z *fleetArcSizer) fleetArcPlan

// fleetArcPlan is an arcs block before it is rendered: its entries, keyed
// (none: no block), how many of the listed sessions carry no line, and the
// bytes the block takes in the answer (`,"arcs":` and its encoding; 0 with
// no entries).
type fleetArcPlan struct {
	entries []fleetArcEntry
	omitted int
	bytes   int
}

// fillFleetArcs is the shown sessions' arcs block within budget bytes, in the
// report's session order: as many FULL lines as fit with every later session
// on its COMPACT line, the most full lines that do; when even all compact
// lines do not fit, lines are left out from the end. omitted counts the shown
// sessions with a line that carries none (a session with no compact line
// falls out with its full one).
//
// 🔴 EVERY PROBE IS ARITHMETIC, NOTHING IS RENDERED. A candidate's size is
// z's frame for its line count plus its lines' bytes, from prefix sums over
// each line's bytes (fleetArcSizer: exact), so the searches below render
// nothing; encodeFleetReport renders the one block it keeps. Re-rendering the
// whole block per probe made a 200-session report several times slower.
func fillFleetArcs(listed []fleetArcAt, keys map[string]string, budget int, z *fleetArcSizer) fleetArcPlan {
	n := len(listed)
	// fullB[i], compB[i] and compN[i] are the bytes of listed[:i]'s full
	// lines, of their compact lines, and how many have a compact line.
	fullB, compB, compN := make([]int, n+1), make([]int, n+1), make([]int, n+1)
	for i, a := range listed {
		e := a.e
		e.key = keys[e.id]
		fullB[i+1], compB[i+1], compN[i+1] = fullB[i]+z.line(e), compB[i], compN[i]
		if a.compact != "" {
			e.line = a.compact
			compB[i+1] += z.line(e)
			compN[i+1]++
		}
	}
	// size is the line count and bytes of the block of listed's first keep,
	// the first full of them on their full line, the rest compact (0, 0: no
	// line at all).
	size := func(full, keep int) (count, bytes int) {
		full = min(full, keep)
		count = full + compN[keep] - compN[full]
		if count == 0 {
			return 0, 0
		}
		return count, z.frame(count) + fullB[full] + compB[keep] - compB[full]
	}
	// fits is whether that block fits budget (none at all always does).
	fits := func(full, keep int) bool {
		_, b := size(full, keep)
		return b <= budget
	}
	// pick is that block's plan.
	pick := func(full, keep int) fleetArcPlan {
		var es []fleetArcEntry
		for i, a := range listed[:keep] {
			e := a.e
			e.key = keys[e.id]
			if i >= full {
				if a.compact == "" {
					continue
				}
				e.line = a.compact
			}
			es = append(es, e)
		}
		_, b := size(full, keep)
		return fleetArcPlan{entries: es, omitted: n - len(es), bytes: b}
	}
	if fits(n, n) {
		return pick(n, n)
	}
	if fits(0, n) {
		// The most full lines that fit: more full lines, more bytes.
		lo, hi := 0, n // fits(lo, n); not fits(hi, n)
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			if fits(mid, n) {
				lo = mid
			} else {
				hi = mid
			}
		}
		return pick(lo, n)
	}
	// Not even every compact line: the most compact lines that fit.
	lo, hi := 0, n
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if fits(0, mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return pick(0, lo)
}

// asciiJSON is v as JSON with every non-ASCII character escaped (\uXXXX), so
// the text is its own normal form and nothing a field holds can change its
// structure when the body is later folded (plugins.ReplyAsMuster).
func asciiJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return `{"error":"could not encode the report"}`
	}
	raw := bytes.TrimRight(b.Bytes(), "\n")
	var out strings.Builder
	for _, r := range string(raw) {
		switch {
		case r < utf8.RuneSelf:
			out.WriteRune(r)
		case r > 0xFFFF:
			r -= 0x10000
			fmt.Fprintf(&out, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
	}
	return out.String()
}

// --- the tool ---------------------------------------------------------------

func (s *Server) toolFleetReport(ctx context.Context, caller agents.Agent, arguments string) string {
	var in struct {
		Since string `json:"since"`
		Until string `json:"until"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil || strings.TrimSpace(in.Since) == "" {
		return toolErr("arguments are {since, until?} (RFC 3339)")
	}
	since, err := time.Parse(time.RFC3339, strings.TrimSpace(in.Since))
	if err != nil {
		return toolErr("since is not an RFC 3339 time")
	}
	until := s.now()
	if strings.TrimSpace(in.Until) != "" {
		if until, err = time.Parse(time.RFC3339, strings.TrimSpace(in.Until)); err != nil {
			return toolErr("until is not an RFC 3339 time")
		}
	}
	if why := fleetWindowProblem(since, until); why != "" {
		return toolErr("%s", why)
	}
	// The report is the owner's direct reads' too (fleet_report_read.go): one
	// view.
	out, err := s.fleetReportView(ctx, caller.ID, since, until, overviewMaxBytes, fleetEncodeOpts{})
	if err != nil {
		return toolErr("%s", err.Error())
	}
	return out
}

// fleetWindowProblem is why [since, until] is not a window a report reads, or "".
func fleetWindowProblem(since, until time.Time) string {
	switch {
	case !since.Before(until):
		return "the window is empty: since must be before until"
	case until.Sub(since) > focus.MaxWindowSpan:
		return fmt.Sprintf("the window is longer than %d days", int(focus.MaxWindowSpan/(24*time.Hour)))
	}
	return ""
}

// --- the request ------------------------------------------------------------

// fleetReportRequest is the request body, as sent.
type fleetReportRequest struct {
	Type      string          `json:"type"`
	V         json.RawMessage `json:"v"`
	RequestID json.RawMessage `json:"request_id"`
	// Member is read and NOT checked (operator decision; the file comment).
	Member string `json:"member"`
	Window struct {
		Since string `json:"since"`
		Until string `json:"until"`
		Zone  string `json:"zone"`
	} `json:"window"`
}

// ianaZone is the shape of an IANA zone name ("Europe/Berlin", "UTC",
// "America/Argentina/Buenos_Aires", "Etc/GMT+3"). It is echoed, never loaded.
var ianaZone = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+\-]*(?:/[A-Za-z0-9_+\-]+){0,3}$`)

// parsedFleetRequest is a request that parsed: its id (echoed even on an
// error), and either a problem (an error reply) or the window to read.
type parsedFleetRequest struct {
	requestID    string
	problem      string
	since, until time.Time
	window       fleetWindow
}

// parseFleetReportRequest reads body as a fleet-report request. ok is false —
// not a request: the mail is handed on as before — unless the WHOLE body is a
// JSON object whose type is fleet_report_request; a request whose fields break
// the contract is ok with a problem (an error reply).
func parseFleetReportRequest(body string) (parsedFleetRequest, bool) {
	var in fleetReportRequest
	dec := json.NewDecoder(strings.NewReader(body))
	if err := dec.Decode(&in); err != nil || in.Type != fleetReportRequestType {
		return parsedFleetRequest{}, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return parsedFleetRequest{}, false // something follows the object: not the whole body
	}
	var p parsedFleetRequest
	var id string
	if json.Unmarshal(in.RequestID, &id) == nil && id != "" && len(id) <= fleetReportMaxIDBytes && utf8.ValidString(id) &&
		textscreen.HiddenCharRefusal(id) == "" && !strings.ContainsAny(id, "\n\t") {
		p.requestID = id
	}
	var v int
	if json.Unmarshal(in.V, &v) != nil || v != fleetReportVersion {
		p.problem = "unsupported request version: this muster answers v 1"
		return p, true
	}
	if p.requestID == "" {
		p.problem = fmt.Sprintf("request_id must be a string of 1 to %d bytes of visible text", fleetReportMaxIDBytes)
		return p, true
	}
	since, err1 := time.Parse(time.RFC3339, in.Window.Since)
	until, err2 := time.Parse(time.RFC3339, in.Window.Until)
	switch {
	case err1 != nil || err2 != nil:
		p.problem = "window.since and window.until must be RFC 3339 times"
		return p, true
	case !ianaZone.MatchString(in.Window.Zone) || len(in.Window.Zone) > 64:
		p.problem = "window.zone must be an IANA zone name"
		return p, true
	}
	if why := fleetWindowProblem(since, until); why != "" {
		p.problem = why
		return p, true
	}
	p.since, p.until = since, until
	p.window = fleetWindow{Since: in.Window.Since, Until: in.Window.Until, Zone: in.Window.Zone}
	return p, true
}

// fleetErrorBody is an error reply.
func fleetErrorBody(requestID, why string) string {
	return asciiJSON(fleetError{Type: fleetReportType, V: fleetReportVersion, RequestID: requestID, Error: why})
}

// answerFleetReport answers a NEW message m of plugin p that is a fleet-report
// request from a listed sender a trusted-senders plugin VERIFIED: muster builds the reply
// and files it as m's reply draft, already approved, handing m to the chief
// without a turn. It reports whether m is taken care of; false leaves m to
// the existing handling, unchanged — the door off, a sender not listed or not
// verified, a body that is not a request, a no_reply message, no chief.
func (s *Server) answerFleetReport(ctx context.Context, p plugins.Plugin, m plugins.Message) bool {
	if !s.fleetReportOn() || !s.ext.FleetReport.Senders.Allows(p, m.Sender, m.SenderVerified) {
		return false
	}
	req, ok := parseFleetReportRequest(m.Body)
	if !ok {
		return false
	}
	if m.NoReply {
		s.logger.Printf("fleet_report: message %d: a request marked no_reply cannot be answered; handed on", m.ID)
		return false
	}
	chief, err := s.chiefAgent(ctx)
	if err != nil {
		s.logger.Printf("fleet_report: message %d: no chief to file the reply under (%v); handed on", m.ID, err)
		return false
	}
	owner := agentOwnerID(chief)
	var body string
	switch {
	case req.problem != "":
		body = fleetErrorBody(req.requestID, req.problem)
	default:
		id := req.requestID
		out, err := s.buildFleetReport(ctx, chief.ID, req.since, req.until, req.window, &id,
			&fleetMail{paths: s.ext.FleetReport.Paths}, plugins.MaxDraftBytes, fleetEncodeOpts{})
		var why errFleetReport
		switch {
		case errors.As(err, &why):
			body = fleetErrorBody(req.requestID, string(why))
		case err != nil:
			body = fleetErrorBody(req.requestID, "the report could not be built")
		default:
			body = out
		}
	}
	d, err := s.ext.FleetReport.Replies.ReplyAsMuster(ctx, chief.ID, owner, m.ID, "muster (fleet report)", body,
		"muster answered this fleet-report request itself", fleetReportVia)
	if err != nil {
		// Another delivery took it, or the store failed: the message is not
		// ours to answer now. Handed on (a message another delivery holds is
		// left to it: BeginDelivery takes only a queued one).
		s.logger.Printf("fleet_report: message %d: file the reply: %v; handed on", m.ID, err)
		return false
	}
	s.logger.Printf("fleet_report: message %d: answered as AUTO-APPROVED reply draft %d (%d bytes)", m.ID, d.ID, len(body))
	s.draftWake.signal()
	if s.pluginDeliverer != nil {
		cur, err := s.ext.Plugins.Message(ctx, m.ID)
		if err != nil {
			cur = m
		}
		note := "[muster] plugin message_id " + strconv.FormatInt(m.ID, 10) + " is a fleet-report request from a verified sender on " +
			"MUSTER_FLEET_REPORT_SENDERS; muster answered it itself with reply draft " + strconv.FormatInt(d.ID, 10) +
			", approved automatically. Nothing to do."
		if err := s.pluginDeliverer.Handed(ctx, p, chief, cur, note); err != nil {
			s.logger.Printf("fleet_report: message %d: record it in the chief's conversation: %v", m.ID, err)
		}
	}
	return true
}
