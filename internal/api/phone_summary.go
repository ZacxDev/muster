package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/fleet"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plainscan"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/redact"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE PHONE'S SUMMARY: GET /api/device/state (docs/push.md "The phone's
// summary"; docs/design/android.md "Widgets"). What the app's home screen
// widget draws: how much waits on the owner, the first line of each question,
// and each session's name and state.
//
// 🔴 IT IS READ WITH THE DEVICE CREDENTIAL ALONE, no signature, so everything in
// it is what a stolen credential can read (docs/decisions.md "A paired phone
// reads a short summary"). It is names, one line a question, and states: never
// a chat, a transcript, a command a session waits to run, or a draft's text.
// A phone set to numbers only gets the counts and nothing else
// (devices.SummaryNumbers), which only the signed-in web page sets.
//
// 🔴 NOTHING IS COUNTED A SECOND WAY. needs_you is THE ONE OPEN COUNT
// (asks_count.go: asksPageRows and asksPendingOf, the badge's own calls), and
// a session's state is the fleet's (fleet.StateOf, fleet.GroupOf over
// readFleetWith). A stalled session is an open item of that count, so it is in
// needs_you AND a `quiet` agent; it asks nothing, so it is not a decision.
//
// 🔴 UNKNOWN IS null, NEVER 0: a source that failed (partial is then true) or a
// feature that is off (it is not).
//
// WHAT IT COSTS. The phone reads often, so one computation serves every phone
// of an owner for phoneSummaryReuse unless something of theirs changed
// (phoneSummaries.touch), and one computation is a fixed number of queries
// however many sessions there are: the names and the open stops are each read
// once and shared (phoneReads), and the stalled rows are named here rather than
// one by one (asksRead.unnamed). TestOneSummaryCostsTheSameQueriesHoweverManySessions
// measures it. What does grow it is what grows the badge's own read: an agent at
// a permission prompt, and a task no chief has taken.
//
// It publishes nothing, so a read can never cause a signal (phone_signal.go).
// Two more parts are read only for a phone that asks (phone_summary_more.go).
// (The drafts' read settles the ones that expired, as the badge's does; that
// tells nobody either.)
// ---------------------------------------------------------------------------

const (
	deviceStatePath = deviceAPIPrefix + "/state"

	// phoneSummaryVersion is the response's `v`.
	phoneSummaryVersion = 1
	// phoneSummaryReuse is how long one computation is served again, while
	// nothing of the owner's is known to have changed.
	phoneSummaryReuse = 10 * time.Second
	// phoneSummaryTimeout bounds one computation; phonePRReadsDeadline the
	// GitHub reads in it (a state not read in time is unknown, not an error).
	phoneSummaryTimeout  = 15 * time.Second
	phonePRReadsDeadline = 3 * time.Second
	// phonePRReadsPerCall is how many of those reads one computation makes; the
	// rest are made by the next ones, each answer kept (prStateCache).
	phonePRReadsPerCall = 4

	phoneDecisionsMax   = 10
	phoneAgentsMax      = 30
	phoneLineRunes      = 140
	phoneNameRunes      = 80
	phoneAnswerOptions  = 4
	phoneAnswerOptRunes = 40
)

// The agents' states.
const (
	phoneWorking  = "working"
	phoneQuiet    = "quiet"
	phoneFinished = "finished"
)

// phoneStateOrder is the order the agents are listed in.
var phoneStateOrder = []string{phoneWorking, phoneQuiet, phoneFinished}

// muster's own words, where the item's cannot be sent or it has none.
const (
	// phoneWaitingLine: a session at a prompt. What it waits to run is a
	// command, and is never in the summary (nor in its push:
	// attentionPushBody).
	phoneWaitingLine = "Waiting for you in the session"
	phoneAskLine     = "Has a question for you"
	phoneSessionWho  = "A session"

	// What stands for a notice muster raised about a computer: its own text
	// names the machine, and can quote what the machine answered.
	phoneJobWho     = "A scheduled job"
	phoneJobLine    = "A scheduled job needs a look"
	phoneMusterWho  = "muster"
	phoneMusterLine = "Something on one of your computers needs a look"
)

// phoneMenuPath opens the sidebar, the one list of agents and sessions
// (ui.NavMenuHash): there is no page of them.
const phoneMenuPath = "/tasks" + ui.NavMenuHash

// phoneState is the response.
type phoneState struct {
	V         int             `json:"v"`
	AsOf      string          `json:"as_of"`
	Detail    string          `json:"detail"`
	Partial   bool            `json:"partial"`
	Counts    phoneCounts     `json:"counts"`
	Decisions []phoneDecision `json:"decisions"`
	Agents    []phoneAgent    `json:"agents"`
	Chief     *phoneChief     `json:"chief"`
	Links     phoneLinks      `json:"links"`
	// The parts a phone asks for (phone_summary_more.go), absent otherwise.
	ChiefWork phoneAsked[phoneWorkList] `json:"chief_work,omitzero"`
	Pages     phoneAsked[phonePageList] `json:"pages,omitzero"`
}

// phoneLinks are the pages behind the numbers, and this phone's own setting.
// Each is a page itself, never a redirect to another
// (TestTheLinksOpenWhatTheySay).
type phoneLinks struct {
	NeedsYou string `json:"needs_you"`
	Working  string `json:"working"`
	Finished string `json:"finished"`
	Settings string `json:"settings"`
}

// phoneCounts is the four counts; nil is null: unknown.
type phoneCounts struct {
	NeedsYou *int `json:"needs_you"`
	Working  *int `json:"working"`
	Finished *int `json:"finished"`
	Quiet    *int `json:"quiet"`
}

// phoneDecision is one thing that waits on the owner.
type phoneDecision struct {
	ID   string `json:"id"`
	Who  string `json:"who"`
	Line string `json:"line"`
	// Context is why it asks (phoneContextOf), "" for none.
	Context string       `json:"context,omitempty"`
	Since   *time.Time   `json:"since,omitempty"`
	Path    string       `json:"path"`
	Answer  *phoneAnswer `json:"answer,omitempty"`

	rank int
}

// phoneAnswer is an ask the phone may answer from the summary alone
// (phoneAnswerOf), with the existing signed route.
type phoneAnswer struct {
	Ask     int64    `json:"ask"`
	Options []string `json:"options"`
}

type phoneAgent struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	// Since is when its state began, as far as muster knows; absent when it
	// does not.
	Since *time.Time `json:"since,omitempty"`
	Path  string     `json:"path"`
}

type phoneChief struct {
	Unread *int   `json:"unread"`
	Path   string `json:"path"`
}

// --- one computation's shared reads --------------------------------------------

type phoneReadsKey struct{}

// phoneReads is what one computation of the summary reads once and uses in
// both its halves, carried on its context: the stored names (focusIndex) and
// the open stops (openEpisodes). Sharing the stops is also what makes the two
// halves agree on which session waits. One goroutine reads it.
type phoneReads struct {
	fi     focusIndex
	fiErr  error
	fiRead bool
	eps    []sessionstate.Episode
	epsErr error
	epRead bool
}

func phoneReadsOf(ctx context.Context) *phoneReads {
	m, _ := ctx.Value(phoneReadsKey{}).(*phoneReads)
	return m
}

func (m *phoneReads) focusIndex(ctx context.Context, s *Server) focusIndex {
	if !m.fiRead {
		m.fi, m.fiErr = s.readFocusIndex(ctx)
		m.fiRead = true
	}
	return m.fi
}

// openEpisodes is ctx's principal's open episodes, from the computation's one
// read when ctx carries it (phoneReads). Session state must be on.
func (s *Server) openEpisodes(ctx context.Context) ([]sessionstate.Episode, error) {
	m := phoneReadsOf(ctx)
	if m == nil {
		return s.ext.Episodes.OpenEpisodes(ctx)
	}
	if !m.epRead {
		m.eps, m.epsErr = s.ext.Episodes.OpenEpisodes(ctx)
		m.epRead = true
	}
	return slices.Clone(m.eps), m.epsErr
}

// --- the computation -------------------------------------------------------------

// phoneSnapshot is one computation of an owner's summary, before a phone's own
// setting is applied (view).
type phoneSnapshot struct {
	at        time.Time
	partial   bool
	counts    phoneCounts
	decisions []phoneDecision
	agents    []phoneAgent
	chief     *phoneChief
	links     phoneLinks
	more      phoneMore
}

// buildPhoneSnapshot computes ctx's principal's summary. ctx's principal is
// the paired phone's (authz.ViaDevice), which carries its owner's teams as the
// browser does, so the count is the badge's for a team member too. inc is the
// parts to compute besides (phoneMoreOf).
func (s *Server) buildPhoneSnapshot(ctx context.Context, inc phoneInclude) phoneSnapshot {
	reads := &phoneReads{}
	ctx = context.WithValue(ctx, phoneReadsKey{}, reads)
	out := phoneSnapshot{at: s.now(), links: phoneLinks{NeedsYou: phoneMenuPath, Working: phoneMenuPath, Finished: phoneMenuPath, Settings: "/account#devices"}}
	n := func(v int) *int { return &v }

	// The sessions first: they name the ones that ask.
	prs := s.ext.FleetDigest
	fr, ferr := s.readFleetWith(ctx, fleetListFilter{}, fleetReadOpts{states: true, prs: prs, deciding: true})
	if ferr != nil {
		s.logger.Printf("phone summary: the sessions: %v", ferr)
		out.partial = true
	}
	names := s.phoneNamesOf(ctx, fr.subjects)

	// What waits: the web's own set, over its own calls.
	waiting := map[focus.Subject]bool{}
	var asks []attentionItem
	werr := ferr
	if s.ext.Attention != nil {
		out.links.NeedsYou = attentionPath
		rd := s.readAsks(ctx)
		rd.unnamed = true
		items, err := s.attentionItemsWith(ctx, rd.hosts, rd.waiting)
		withAskPages(ctx, items)
		page, eps, eerr := s.asksPageRows(ctx, items, rd)
		if err = errors.Join(err, eerr); err != nil {
			s.logger.Printf("phone summary: what waits: %v", err)
			out.partial, werr = true, errors.Join(werr, errPhoneNoStates)
		} else {
			out.counts.NeedsYou = n(asksPendingOf(ctx, page, len(eps)))
		}
		viewer := requestOwner(ctx)
		asks = asksCounted(ctx, page)
		for _, it := range asks {
			out.decisions = append(out.decisions, phoneItemDecision(it, names, viewer))
			if sub := phoneWaitingSubject(it, rd.hosts); sub.Valid() == nil {
				waiting[sub] = true
			}
		}
		for _, ep := range eps {
			if !ep.ep.Waiting && ep.ep.State != sessionstate.StateNeedsYou {
				continue // stalled: it asks nothing. Its own is a quiet agent below.
			}
			out.decisions = append(out.decisions, s.phoneEpisodeDecision(ctx, ep, names))
			if ep.own {
				waiting[phoneEpisodeSubject(ep.ep)] = true
			}
		}
	}
	sort.SliceStable(out.decisions, func(i, j int) bool {
		a, b := out.decisions[i], out.decisions[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		at, bt := phoneTime(a.Since), phoneTime(b.Since)
		if !at.Equal(bt) {
			return at.After(bt)
		}
		return a.ID < b.ID
	})
	if len(out.decisions) > phoneDecisionsMax {
		out.decisions = out.decisions[:phoneDecisionsMax]
	}

	switch {
	case ferr == nil && fr.stateOn:
		by := map[string]int{}
		for _, sub := range fr.subjects {
			st := phoneAgentState(sub)
			if sub.chief || st == "" || waiting[phoneSubjectOf(sub)] {
				continue
			}
			by[st]++
			out.agents = append(out.agents, phoneAgentOf(sub, st, names))
		}
		out.counts.Working, out.counts.Quiet = n(by[phoneWorking]), n(by[phoneQuiet])
		// Finished is a stop whose pull request GitHub says is closed: with
		// no such read for this owner it is unknown, and those sessions are
		// quiet, as the web's groups have them.
		if fr.prsErr != nil {
			out.partial = true
		} else if fr.prsAsked {
			out.counts.Finished = n(by[phoneFinished])
		}
	case ferr == nil && s.sessionStateOn():
		out.partial, werr = true, errors.Join(werr, errPhoneNoStates) // the open stops could not be read (logged there)
	}
	sort.SliceStable(out.agents, func(i, j int) bool {
		a, b := out.agents[i], out.agents[j]
		if a.State != b.State {
			return slices.Index(phoneStateOrder, a.State) < slices.Index(phoneStateOrder, b.State)
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
	if len(out.agents) > phoneAgentsMax {
		out.agents = out.agents[:phoneAgentsMax]
	}

	chief, own, unread, err := s.phoneChiefOf(ctx)
	if err != nil {
		s.logger.Printf("phone summary: the chief: %v", err)
		out.partial = true
	}
	out.chief = chief
	in := phoneWorkIn{chief: own, fleet: fr, names: names, waiting: waiting, asks: asks, unread: unread}
	if chief != nil {
		in.chiefPath = chief.Path
	}
	out.more = s.phoneMoreOf(ctx, inc, in, errors.Join(werr, err))
	// The names are part of what was asked for: a failed read of them is a
	// partial answer, though every row still has a name.
	out.partial = out.partial || reads.fiErr != nil
	return out
}

func phoneTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// phoneSince is t as the summary sends it: whole seconds in UTC, nil for none.
func phoneSince(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC().Truncate(time.Second)
	return &t
}

// phoneChiefOf is the owner's chief: its unread replies and where it opens;
// nil when they have none, or turned it off. own is the chief's row, and byAgent
// every agent's unread replies.
func (s *Server) phoneChiefOf(ctx context.Context) (chief *phoneChief, own agents.Agent, byAgent map[int64]int, err error) {
	a, err := s.resolveOwnChief(ctx)
	if errors.Is(err, ErrNoChief) {
		return nil, agents.Agent{}, nil, nil
	}
	if err != nil {
		return nil, agents.Agent{}, nil, err
	}
	out := &phoneChief{Path: s.agentPageHref(ctx, a)}
	unread, err := s.ext.Agents.UnreadByAgent(ctx)
	if err != nil {
		return out, a, nil, err
	}
	byAgent = map[int64]int{}
	for _, u := range unread {
		byAgent[u.AgentID] = u.Count
	}
	n := byAgent[a.ID]
	out.Unread = &n
	return out, a, byAgent, nil
}

// --- names: plain words, no machine, no tmux address -------------------------------

// phoneNames names the owner's sessions by subject, from the reads the
// computation already made.
type phoneNames struct {
	fi  focusIndex
	own map[focus.Subject]string
}

func (s *Server) phoneNamesOf(ctx context.Context, subs []fleetSubject) phoneNames {
	n := phoneNames{fi: s.focusIndex(ctx), own: map[focus.Subject]string{}}
	for _, sub := range subs {
		name := ""
		if sub.kind == chiefnudge.KindAgent {
			name = n.fi.agentName(sub.agent).Text
		} else {
			// Never fleet_list's name for it: that is a code name for the
			// chief, with tmux's window index and sometimes the host.
			name = firstNonBlank(n.fi.humanMirrorName(sub.key), phonePlace(sub.view.PlainTitle()))
		}
		n.own[phoneSubjectOf(sub)] = phoneName(name)
	}
	return n
}

// of is sub's name: its own session's, else a mirrored one's human name; ""
// for neither.
func (n phoneNames) of(sub focus.Subject) string {
	if v := n.own[sub]; v != "" {
		return v
	}
	if sub.Kind == focus.KindMirror {
		return phoneName(n.fi.humanMirrorName(sub.Key))
	}
	return ""
}

// phoneName is a name as the summary sends it: one line, anything shaped like
// a secret redacted, a task's leading markdown mark dropped (phoneTidy), cut.
func phoneName(s string) string {
	return push.CutClusters(phoneTidy(mirror.OneLine(redact.Secrets(s), 1<<20)), phoneNameRunes)
}

// phonePlace is a name MUSTER made from where a session runs (never one a
// person or an agent chose), in plain words: without tmux's address and the
// host. What still reads as an address is no name at all.
func phonePlace(label string) string {
	if i := strings.Index(label, " · tmux "); i > 0 {
		label = label[:i]
	}
	if i := strings.Index(label, " @ "); i > 0 {
		label = label[:i]
	}
	label = mirror.PlainCode(label)
	if strings.TrimSpace(label) == "" || plainscan.Address.MatchString(label) {
		return phoneSessionWho
	}
	return label
}

// phoneLine is text as a decision's one line: its first line that says
// anything, as plain text, secrets redacted (over the whole text first, so one
// that spans lines is seen whole), cut to phoneLineRunes.
func phoneLine(text string) string {
	for _, l := range strings.Split(redact.Secrets(text), "\n") {
		if l = mirror.OneLine(redact.Secrets(textplain.Title(l)), 1<<20); l != "" {
			return push.CutClusters(l, phoneLineRunes)
		}
	}
	return ""
}

// --- decisions --------------------------------------------------------------------

// The decisions' order: what lapses in minutes, then what holds a session up,
// then what only waits to be decided, then notices; newest first in each, as
// the Asks page.
const (
	phoneRankConfirm = iota
	phoneRankBlocked
	phoneRankDecide
	phoneRankNotice
)

// phoneItemDecision is open item it as the summary lists it.
func phoneItemDecision(it attentionItem, names phoneNames, viewer int64) phoneDecision {
	d := phoneDecision{ID: it.Key, Path: navAskHref(it), Since: phoneSince(it.Since), rank: phoneRankBlocked}
	d.Who = names.of(it.subject)
	if d.Who == "" {
		if it.at.Code != "" {
			d.Who = phoneName(phonePlace(it.at.Code))
		} else {
			d.Who = phoneName(phonePlace(textplain.TitleKeeping(it.Source, it.target)))
		}
	}
	switch it.Kind {
	case attentionKindAsk:
		d.ID = "ask:" + strconv.FormatInt(it.AskID, 10)
		if it.stepUp != nil {
			d.Who, d.Line, d.rank = stepUpCardSource, phoneLine(stepUpTitleText(it.stepUp)), phoneRankConfirm
			break
		}
		d.Line = phoneLine(it.Text)
		d.Context, _ = phoneContextOf(it.Why)
		d.Answer = phoneAnswerOf(it, viewer)
	case attentionKindSession:
		d.Line = phoneWaitingLine
	case attentionKindQuestion:
		d.Line = phoneLine(it.Text)
	case attentionKindNotice:
		d.ID, d.Line, d.rank = "notice:"+strconv.FormatInt(it.AskID, 10), phoneLine(it.Text), phoneRankNotice
		if who, line, ok := phoneNoticeWords(it); ok {
			d.Who, d.Line = who, line
		}
	case attentionKindTask:
		who, text := taskCardParts(it.Text)
		d.Who, d.Line, d.rank = phoneName(who), phoneLine(text), phoneRankDecide
	default:
		// A plugin's draft, batch, content set or pairing request: who and
		// where only, its notification's own words (attentionPushBody). What
		// it says is written by or for someone else, and is on its card.
		d.Line, d.rank = phoneLine(attentionPushBody(it)), phoneRankDecide
	}
	if d.Line == "" {
		d.Line = phoneAskLine
	}
	return d
}

// phoneNoticeWords is what stands for notice it where its own words are not
// sent: a scheduled job's (its label and its text name the computer, and the
// text can quote the job's error output), and any other muster raised about no
// session under its own name. ok false for one whose words are the chief's, an
// officer's, or about muster's own work.
//
// 🔴 A NEW NOTICE IS NOT SENT UNTIL IT IS KNOWN HERE: the ones let through are
// named.
func phoneNoticeWords(it attentionItem) (who, line string, ok bool) {
	switch {
	case strings.HasPrefix(it.Source, hostJobNoticeLabelPrefix), strings.HasPrefix(it.Source, hostJobsNoticeLabelPrefix):
		return phoneJobWho, phoneJobLine, true
	case it.subject.Valid() == nil, it.OfficerID != "", it.chiefSlotsCard,
		it.Source == chiefLimitNoticeLabel, it.Source == landerNoticeLabel:
		return "", "", false
	}
	return phoneMusterWho, phoneMusterLine, true
}

// phoneEpisodeDecision is an open stop that asks the owner something, with no
// card of its own.
func (s *Server) phoneEpisodeDecision(ctx context.Context, row episodeRow, names phoneNames) phoneDecision {
	d := phoneDecision{ID: row.key, Path: attentionOpenURL(row.key), Since: phoneSince(row.opened), Line: phoneWaitingLine, rank: phoneRankBlocked}
	d.Who = names.of(phoneEpisodeSubject(row.ep))
	if d.Who == "" && row.ep.Kind == sessionstate.KindAgent {
		// A team's agent: not one of the owner's own sessions above. One read
		// each, and few: a team's agents that ask, never one per session.
		if a, err := s.ext.Agents.Get(ctx, row.ep.AgentID); err == nil {
			d.Who = phoneName(names.fi.agentName(a).Text)
		}
	}
	if d.Who == "" {
		d.Who = phoneSessionWho
	}
	return d
}

// --- which session is meant ---------------------------------------------------------

func phoneSubjectOf(sub fleetSubject) focus.Subject {
	if sub.kind == chiefnudge.KindAgent {
		return focus.AgentSubject(sub.agent.ID)
	}
	return focus.MirrorSubject(sub.key)
}

func phoneEpisodeSubject(ep sessionstate.Episode) focus.Subject {
	if ep.Kind == sessionstate.KindAgent {
		return focus.AgentSubject(ep.AgentID)
	}
	return focus.MirrorSubject(ep.Key)
}

// phoneWaitingSubject is the session that waits on the owner because of item
// it: it is then a decision and not one of the agents. The zero subject for an
// item no session waits on (a notice says one MAY; a draft, a task).
func phoneWaitingSubject(it attentionItem, hosts []mirror.HostView) focus.Subject {
	switch it.Kind {
	case attentionKindAsk:
		return it.subject
	case attentionKindSession, attentionKindQuestion:
		if it.subject.Valid() == nil {
			return it.subject
		}
		if key, _, _, ok := episodeWindowOf(hosts, it); ok {
			return focus.MirrorSubject(key)
		}
	}
	return focus.Subject{}
}

// --- agents -------------------------------------------------------------------------

// phoneAgentState is session sub's state in the summary, from its fleet group;
// "" for one that waits on its owner (a decision) or whose state is unknown.
//
// A dispatched agent that is not running is quiet: the fleet's `working` is
// "no open stop", which an agent that was stopped also has.
func phoneAgentState(sub fleetSubject) string {
	switch fleet.GroupOf(sub.state, sub.prs, sub.inFlight) {
	case fleet.GroupWorking:
		if sub.kind == chiefnudge.KindAgent && (sub.row.Status == agents.StatusStopped || sub.row.Status == agents.StatusError) {
			return phoneQuiet
		}
		return phoneWorking
	case fleet.GroupStalled, fleet.GroupWaitingCI:
		return phoneQuiet
	case fleet.GroupDone:
		return phoneFinished
	}
	return ""
}

func phoneAgentOf(sub fleetSubject, state string, names phoneNames) phoneAgent {
	a := phoneAgent{Name: names.of(phoneSubjectOf(sub)), State: state, Path: fleetSessionHref(sub)}
	if a.Name == "" {
		a.Name = phoneSessionWho
	}
	if sub.kind == chiefnudge.KindAgent {
		a.ID = "a:" + sub.key
	} else {
		sum := sha256.Sum256([]byte(sub.key))
		a.ID = "s:" + hex.EncodeToString(sum[:6])
	}
	switch {
	case sub.episode != nil:
		a.Since = phoneSince(sub.episode.OpenedAt)
	case state == phoneWorking:
		a.Since = phoneSince(sub.statusSince)
	}
	return a
}

// --- one phone's view of it -----------------------------------------------------------

// view is the snapshot as phone d may read it: its own setting applied, and an
// answer offered only to a phone that can sign one; inc, the parts it asks for.
func (p phoneSnapshot) view(d devices.Device, inc phoneInclude) phoneState {
	out := phoneState{V: phoneSummaryVersion, AsOf: p.at.UTC().Format(time.RFC3339), Detail: devices.SummaryNumbers, Partial: p.partial,
		Counts: p.counts, Decisions: []phoneDecision{}, Agents: []phoneAgent{}, Chief: p.chief, Links: p.links}
	p.more.view(&out, d, inc)
	// 🔴 NAMES ONLY WHERE THE SETTING SAYS SO: anything else is numbers.
	if d.SummaryDetail != devices.SummaryNames {
		return out
	}
	out.Detail = devices.SummaryNames
	out.Agents = append(out.Agents, p.agents...)
	for _, dec := range p.decisions {
		if !d.HasStepUpKey {
			dec.Answer = nil
		}
		out.Decisions = append(out.Decisions, dec)
	}
	return out
}

// digest names the view's content: everything but as_of.
func (v phoneState) digest() string {
	v.AsOf = ""
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// signalDigest is digest without the time a working session's turn began: it
// moves at every turn of every session, and a signal for that alone would wake
// the phone all day to redraw a clock. The ETag still covers it.
func (v phoneState) signalDigest() string {
	v.Agents = slices.Clone(v.Agents)
	for i := range v.Agents {
		if v.Agents[i].State == phoneWorking {
			v.Agents[i].Since = nil
		}
	}
	return v.digest()
}

// --- one computation for many reads -----------------------------------------------------

// phoneSummaries keeps each owner's last computation.
type phoneSummaries struct {
	mu sync.Mutex
	m  map[int64]*phoneSummaryEntry
}

type phoneSummaryEntry struct {
	// build serialises the owner's computations: several phones, or a phone
	// and a signal, wait for one instead of each making it.
	build sync.Mutex
	// changes counts what is known to have changed (touch), under
	// phoneSummaries.mu.
	changes uint64

	// The last computation, under build: at which change, for which teams.
	snap  phoneSnapshot
	ok    bool
	saw   uint64
	teams authz.Memberships
}

func (p *phoneSummaries) entry(owner int64) *phoneSummaryEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[int64]*phoneSummaryEntry{}
	}
	e := p.m[owner]
	if e == nil {
		e = &phoneSummaryEntry{}
		p.m[owner] = e
	}
	return e
}

// touch records that something of owner's changed: the next read computes.
func (p *phoneSummaries) touch(owner int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e := p.m[owner]; e != nil {
		e.changes++
	}
}

func (p *phoneSummaries) changesOf(e *phoneSummaryEntry) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return e.changes
}

// phoneSnapshotFor is ctx's principal's summary: the last computation while it
// still holds and has every part inc asks for, else a new one. A partial one is
// never served again. A new one made while the last still holds keeps the last's
// parts too, so phones that ask for different ones do not undo each other's.
func (s *Server) phoneSnapshotFor(ctx context.Context, inc phoneInclude) phoneSnapshot {
	p, _ := authz.From(ctx)
	e := s.phoneSummaries.entry(p.UserID)
	e.build.Lock()
	defer e.build.Unlock()
	// Read before anything is computed: a change that lands meanwhile makes
	// this computation stale, never the next read.
	changes, teams := s.phoneSummaries.changesOf(e), p.TeamScope()
	if e.ok && e.saw == changes && e.teams == teams && s.now().Sub(e.snap.at) < phoneSummaryReuse {
		if inc&^e.snap.more.inc == 0 {
			return e.snap
		}
		inc |= e.snap.more.inc
	}
	ctx, cancel := context.WithTimeout(ctx, phoneSummaryTimeout)
	defer cancel()
	e.snap = s.buildPhoneSnapshot(ctx, inc)
	e.ok, e.saw, e.teams = !e.snap.partial && !e.snap.more.partial, changes, teams
	return e.snap
}

// handleDeviceState is GET /api/device/state (?include=: phoneIncludeOf).
func (s *Server) handleDeviceState(w http.ResponseWriter, r *http.Request) {
	d := deviceFromContext(r.Context())
	inc := phoneIncludeOf(r.URL.Query())
	v := s.phoneSnapshotFor(r.Context(), inc).view(d, inc)
	s.phoneSignals.readsParts(d.OwnerID, d.ID, inc)
	s.phoneRead(d.OwnerID, d.ID, v.signalDigest())
	etag := `"` + v.digest() + `"`
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", etag)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	s.writeJSON(w, http.StatusOK, v)
}
