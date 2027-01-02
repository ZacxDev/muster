package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// WHAT A PHONE ASKS FOR BESIDES: GET /api/device/state?include=chief_work,pages
// (docs/push.md "What a phone asks for besides"). The summary without it is
// unchanged, to the byte, and costs what it did: a part is read only when a
// phone asks for it.
//
// 🔴 TITLES AND NAMES ONLY, each one plain line (phoneTitle, phoneName). Never a
// chat's text (so a request passed on to a session, and a start's brief, are
// listed in fixed words), a page's content, a command, a share link or the name
// of a computer. That is why work in a session links to its task's page or to the
// chief, never to the session's view, whose address names its computer.
//
// 🔴 chief_work IS NOT A LIST OF ITS OWN. Each row is one the chief's own screens
// draw, from the same source:
//
//   - the agents it started (agents.dispatched_by), each in the state its card in
//     the chief's chat has (outcomeCardState), over the one fleet read;
//   - the host windows and the starts under way of its budget (chiefBudget: the
//     slots card);
//   - what waits for a slot (waitingStartRows: the chief's page);
//   - the tasks and requests it put in a session (session_routes: the task page's
//     "Your chief sent this to", plugins.PlacedWork);
//   - its open cards about a task or a start (the Asks page).
//
// One task is one row, in the state that matters most (phoneWorkOrder).
// ---------------------------------------------------------------------------

// phoneInclude is the parts a phone asks for.
type phoneInclude uint8

const (
	phoneIncludeWork phoneInclude = 1 << iota
	phoneIncludePages
)

// phoneIncludeOf reads ?include=: names between commas; an unknown one is
// ignored.
func phoneIncludeOf(q url.Values) phoneInclude {
	var inc phoneInclude
	for _, v := range q["include"] {
		for name := range strings.SplitSeq(v, ",") {
			switch strings.TrimSpace(name) {
			case "chief_work":
				inc |= phoneIncludeWork
			case "pages":
				inc |= phoneIncludePages
			}
		}
	}
	return inc
}

func (i phoneInclude) has(part phoneInclude) bool { return i&part != 0 }

const (
	phoneMoreMax = 20
	// phoneFinishedFor is how long work that ended is listed, until its owner
	// has read what its agent said.
	phoneFinishedFor = 24 * time.Hour

	phoneWaiting = "waiting"
	phoneQueued  = "queued"

	// Fixed words, where the item has no title or its own words may not be sent.
	phoneNewAgent  = "A new agent"
	phoneRequest   = "A request of yours"
	phoneNoTitle   = "Untitled page"
	phonePagesPath = "/pages/"
)

// phoneWorkOrder is the order work is listed in, and which state one task in two
// of them has.
var phoneWorkOrder = []string{phoneWaiting, phoneWorking, phoneQueued, phoneFinished}

// phoneAsked is a part in the response: absent unless asked for, null when it is
// unknown or off.
type phoneAsked[T any] struct {
	Asked bool
	V     *T
}

func (a phoneAsked[T]) IsZero() bool                 { return !a.Asked }
func (a phoneAsked[T]) MarshalJSON() ([]byte, error) { return json.Marshal(a.V) }
func (a *phoneAsked[T]) UnmarshalJSON(b []byte) error {
	a.Asked = true
	return json.Unmarshal(b, &a.V)
}

type phoneWorkList struct {
	Total int         `json:"total"`
	Items []phoneWork `json:"items"`
}

type phoneWork struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	State string `json:"state"`
	// Who has it: the agent's or session's name, the chief's for its own card,
	// "" while nobody has it.
	Who   string     `json:"who"`
	Since *time.Time `json:"since,omitempty"`
	Path  string     `json:"path"`
}

type phonePageList struct {
	Total int         `json:"total"`
	Items []phonePage `json:"items"`
}

type phonePage struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	UpdatedAt *time.Time `json:"updated_at"`
	Path      string     `json:"path"`
}

// phoneMore is one computation's parts (phoneSnapshot).
type phoneMore struct {
	// inc is the parts that were computed; partial, that one failed.
	inc     phoneInclude
	partial bool
	work    *phoneWorkList
	pages   *phonePageList
}

// view adds the parts inc asks for to out, for phone d.
func (m phoneMore) view(out *phoneState, d devices.Device, inc phoneInclude) {
	names := d.SummaryDetail == devices.SummaryNames
	if inc.has(phoneIncludeWork) {
		out.ChiefWork.Asked = true
		if m.work != nil {
			l := phoneWorkList{Total: m.work.Total, Items: []phoneWork{}}
			if names {
				l.Items = append(l.Items, m.work.Items...)
			}
			out.ChiefWork.V = &l
		}
	}
	if inc.has(phoneIncludePages) {
		out.Pages.Asked = true
		if m.pages != nil {
			l := phonePageList{Total: m.pages.Total, Items: []phonePage{}}
			if names {
				l.Items = append(l.Items, m.pages.Items...)
			}
			out.Pages.V = &l
		}
	}
	out.Partial = out.Partial || (inc != 0 && m.partial)
}

// --- one line of plain text -------------------------------------------------------

// phoneTaskName is a name made from a task ("#42 · ## Goal"): the title rule has
// plained it as a whole, so a mark at the START of the task's own first line,
// which is not the start of the name, is still in it.
var phoneTaskName = regexp.MustCompile(`^(#\d+) · (?:(?:#{1,6}|>|[-*+]|\[[ xX]\])(?:\s+|$))+`)

// phoneTidy is s without those marks; any other text is unchanged.
func phoneTidy(s string) string {
	return strings.TrimSuffix(phoneTaskName.ReplaceAllString(s, "$1 · "), " · ")
}

// phoneTitle is a title as the summary sends it: phoneLine's rule.
func phoneTitle(s, none string) string {
	if t := phoneTidy(phoneLine(s)); t != "" {
		return t
	}
	return none
}

// --- pages ------------------------------------------------------------------------

// latestPages is the pages store's read of an owner's own newest pages
// (pages.PGStore.Latest).
type latestPages interface {
	Latest(ctx context.Context, owner int64, limit int) ([]pages.Page, int, error)
}

// phonePagesOf is the owner's own pages, newest activity first; nil where pages
// are off.
func (s *Server) phonePagesOf(ctx context.Context) (*phonePageList, error) {
	st, ok := s.ext.Pages.(latestPages)
	if !ok || !s.pagesOn() {
		return nil, nil
	}
	list, total, err := st.Latest(ctx, requestOwner(ctx), phoneMoreMax)
	if err != nil {
		return nil, err
	}
	out := &phonePageList{Total: total, Items: []phonePage{}}
	for _, p := range list {
		id := strconv.FormatInt(p.ID, 10)
		out.Items = append(out.Items, phonePage{ID: id, Title: phoneTitle(p.Title, phoneNoTitle), UpdatedAt: phoneSince(p.UpdatedAt), Path: phonePagesPath + id})
	}
	return out, nil
}

// --- the chief's work ---------------------------------------------------------------

// placedWorkReader is the route store's read of what the chief put in sessions
// (plugins.PGStore.PlacedWork).
type placedWorkReader interface {
	PlacedWork(ctx context.Context, ownerID int64) ([]plugins.PlacedWork, error)
}

// phoneWorkIn is what the summary's computation has already read.
type phoneWorkIn struct {
	chief     agents.Agent
	chiefPath string
	fleet     fleetReadResult
	names     phoneNames
	// waiting is the sessions that wait on the owner; asks, the Asks page's rows.
	waiting map[focus.Subject]bool
	asks    []attentionItem
	// unread is each agent's unread replies.
	unread map[int64]int
}

// phoneWorkRow is a row before its task is read.
type phoneWorkRow struct {
	phoneWork
	task int64
	at   time.Time
	// agent: an agent has it, so a task at review that it works on again is still
	// its work.
	agent bool
}

// phoneWorkOf is everything the chief has in flight.
func (s *Server) phoneWorkOf(ctx context.Context, in phoneWorkIn) (*phoneWorkList, error) {
	var rows []phoneWorkRow
	add := func(r phoneWorkRow) { rows = append(rows, r) }
	subs := map[focus.Subject]fleetSubject{}
	for _, sub := range in.fleet.subjects {
		subs[phoneSubjectOf(sub)] = sub
	}

	// The agents it started. Each opens on its conversation: an address without
	// one is a redirect to it.
	states, started := map[int64]string{}, []int64{}
	for _, sub := range in.fleet.subjects {
		if a := sub.agent; sub.kind == chiefnudge.KindAgent && !sub.chief && a.DispatchedBy != nil && *a.DispatchedBy != a.ID {
			if states[a.ID] = s.phoneAgentWork(sub, in); states[a.ID] != "" {
				started = append(started, a.ID)
			}
		}
	}
	chats := s.latestSessionIDs(ctx, started)
	for _, sub := range in.fleet.subjects {
		a := sub.agent
		if states[a.ID] == "" {
			continue
		}
		chat := chats[a.ID]
		if sub.episode != nil && sub.episode.ChatSessionID > 0 {
			chat = sub.episode.ChatSessionID
		}
		r := phoneWorkRow{phoneWork: phoneWork{ID: "agent:" + sub.key, State: states[a.ID], Who: in.names.of(phoneSubjectOf(sub)), Path: ui.AgentSessionHref(a.Name, chat)},
			at: a.CreatedAt, agent: true}
		if a.OutcomeAt != nil {
			r.at = *a.OutcomeAt
		}
		if a.NoteID != nil {
			r.task = *a.NoteID
		}
		r.Title = r.Who
		add(r)
	}

	// What its budget counts that is no agent of muster's: a window on a host, and
	// a start whose agent is not there yet.
	if s.ext.ChiefDispatch != nil {
		b, err := s.ext.ChiefDispatch.ChiefDispatchBudget(ctx)
		if err != nil {
			return nil, err
		}
		for _, la := range b.LiveAgents {
			r := phoneWorkRow{phoneWork: phoneWork{Title: phoneNewAgent, State: phoneQueued}, task: la.Task, at: la.Since}
			switch {
			case la.HostDispatch > 0:
				r.ID = "start:host:" + strconv.FormatInt(la.HostDispatch, 10)
				if la.Window != "" {
					r.Who, r.State = phoneSessionWho, phoneWorking
				}
				for _, sub := range in.fleet.subjects {
					if sub.kind == chiefnudge.KindMirror && la.Window != "" && sub.view.Host == la.Host && sub.view.Window == la.Window {
						r.State = phoneSessionWork(sub, in)
						r.Who = firstNonBlank(in.names.of(phoneSubjectOf(sub)), phoneSessionWho)
					}
				}
			case la.ID == nil:
				r.ID = "start:" + strconv.FormatInt(la.Since.UnixMicro(), 10)
			default:
				continue // an agent: above
			}
			if r.State != "" {
				add(r)
			}
		}
	}

	// What it put in a session.
	if st, ok := s.ext.Routes.(placedWorkReader); ok && routesOn(s.ext) {
		list, err := st.PlacedWork(ctx, in.chief.OwnerID)
		if err != nil {
			return nil, err
		}
		for _, p := range list {
			sub := focus.Subject{Kind: focus.Kind(p.TargetKind), Key: p.TargetKey}
			r := phoneWorkRow{phoneWork: phoneWork{ID: "route:" + strconv.FormatInt(p.RouteID, 10), Title: phoneRequest, State: phoneWorking,
				Who: firstNonBlank(in.names.of(sub), phoneSessionWho)}, task: p.TaskID, at: p.Since}
			open, here := subs[sub]
			switch {
			case p.Unsent:
				r.State = phoneQueued
			case here:
				r.State = phoneSessionWork(open, in)
			case p.Answered:
				continue // its session has ended, and the work with it
			}
			if r.State != "" {
				add(r)
			}
		}
	}

	cards, err := s.phoneWorkCards(ctx, in)
	if err != nil {
		return nil, err
	}
	rows = append(rows, cards...)

	waits, err := s.waitingStartRows(ctx)
	if err != nil {
		return nil, err
	}
	for _, w := range waits {
		add(phoneWorkRow{phoneWork: phoneWork{ID: "start:wait:" + strconv.FormatInt(w.ID, 10), Title: phoneNewAgent, State: phoneQueued}, task: w.task, at: w.AskedAt})
	}
	return s.phoneWorkList(ctx, in, rows)
}

// phoneAgentWork is the state of an agent the chief started, "" for one whose
// work is over: its card's in the chief's chat (outcomeCardState), or, with no
// outcome recorded, its session's.
func (s *Server) phoneAgentWork(sub fleetSubject, in phoneWorkIn) string {
	a := sub.agent
	card, _, recorded := s.outcomeCardState(a)
	switch {
	case recorded && card == ui.DispatchDone:
		// Seen once its owner has read its replies.
		if a.OutcomeAt != nil && s.now().Sub(*a.OutcomeAt) < phoneFinishedFor && in.unread[a.ID] > 0 {
			return phoneFinished
		}
		return ""
	case sub.row.Status == agents.StatusStopped && !a.Asleep():
		return "" // stopped by its owner
	case in.waiting[phoneSubjectOf(sub)]:
		return phoneWaiting
	case recorded:
		// Failed, stuck, or its turn ended with no word that it is done.
		if a.OutcomeDismissedAt != nil {
			return ""
		}
		return phoneWaiting
	case a.Asleep(), sub.row.Status == agents.StatusError:
		return phoneWaiting
	case a.Outcome == "" && !agents.KickoffOwed(a) && phoneAgentState(sub) == phoneQuiet:
		return phoneWaiting
	}
	return phoneWorking
}

// phoneSessionWork is the state of work a mirrored session (or an agent) has, ""
// for a session that finished.
func phoneSessionWork(sub fleetSubject, in phoneWorkIn) string {
	if in.waiting[phoneSubjectOf(sub)] {
		return phoneWaiting
	}
	switch phoneAgentState(sub) {
	case phoneQuiet:
		return phoneWaiting
	case phoneFinished:
		return ""
	}
	return phoneWorking
}

// phoneWorkCards is the chief's own open cards about a task, or about a start it
// wants to make.
func (s *Server) phoneWorkCards(ctx context.Context, in phoneWorkIn) ([]phoneWorkRow, error) {
	var out []phoneWorkRow
	var cards []attention.Ask
	var ids []int64
	for _, it := range in.asks {
		if it.Kind != attentionKindAsk || it.ask == nil || it.ask.Asker.AgentID != in.chief.ID {
			continue
		}
		if it.ask.TaskID > 0 || it.ask.OwnerCard {
			cards, ids = append(cards, *it.ask), append(ids, it.ask.ID)
		}
	}
	var holds map[int64]plugins.DispatchHold
	if st, ok := s.hostDispatches().(holdBatchReader); ok && len(ids) > 0 {
		var err error
		if holds, err = st.CardHoldsByAsks(ctx, ids); err != nil {
			return nil, err
		}
	}
	for _, a := range cards {
		r := phoneWorkRow{phoneWork: phoneWork{ID: "ask:" + strconv.FormatInt(a.ID, 10), Title: phoneNewAgent, State: phoneWaiting,
			Who: in.names.of(focus.AgentSubject(in.chief.ID)), Path: askPagePath(a.ID)}, task: a.TaskID, at: a.CreatedAt}
		if h, held := holds[a.ID]; held {
			var d heldDetail
			if json.Unmarshal(h.Detail, &d) == nil && d.OfficerTask > 0 {
				r.task = d.OfficerTask
			}
		} else if a.TaskID == 0 {
			continue // a question of the chief's, about no task: it is one of the decisions
		}
		out = append(out, r)
	}
	return out, nil
}

// phoneWorkList is rows as they are sent: each task named, those that are over
// left out, one row a task, in order, cut.
func (s *Server) phoneWorkList(ctx context.Context, in phoneWorkIn, rows []phoneWorkRow) (*phoneWorkList, error) {
	var ids []int64
	for _, r := range rows {
		if r.task > 0 && !slices.Contains(ids, r.task) {
			ids = append(ids, r.task)
		}
	}
	tasks := map[int64]notes.Note{}
	if s.ext.Notes != nil && len(ids) > 0 {
		var err error
		if tasks, err = notes.Names(ctx, s.ext.Notes, ids); err != nil {
			return nil, err
		}
	}
	rank := func(r phoneWorkRow) int { return slices.Index(phoneWorkOrder, r.State) }
	// Best first, so the first row of a task is the one kept.
	slices.SortStableFunc(rows, func(a, b phoneWorkRow) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), b.at.Compare(a.at), cmp.Compare(a.ID, b.ID))
	})
	seen := map[int64]bool{}
	out := &phoneWorkList{Items: []phoneWork{}}
	for _, r := range rows {
		if n, ok := tasks[r.task]; ok && n.OwnerID == in.chief.OwnerID {
			over := n.Status == notes.StatusComplete || (n.Status == notes.StatusReadyForReview && !r.agent)
			if seen[r.task] || (over && r.State != phoneFinished) {
				continue
			}
			seen[r.task] = true
			num := strconv.FormatInt(r.task, 10)
			r.ID, r.Title = "task:"+num, phoneTitle(taskNameRaw(n), "Task #"+num)
			if r.Path == "" {
				r.Path = canonicalTaskPath(r.task)
			}
		}
		if r.Path == "" {
			r.Path = in.chiefPath
		}
		r.Since = phoneSince(r.at)
		if out.Total++; len(out.Items) < phoneMoreMax {
			out.Items = append(out.Items, r.phoneWork)
		}
	}
	return out, nil
}

// --- computing the parts ------------------------------------------------------------

// phoneMoreOf computes the parts inc asks for. in.chief is zero for an owner with
// no chief; werr, why the chief's work cannot be known (a read it is made of
// failed).
func (s *Server) phoneMoreOf(ctx context.Context, inc phoneInclude, in phoneWorkIn, werr error) phoneMore {
	m := phoneMore{inc: inc}
	if inc.has(phoneIncludeWork) && (in.chief.ID > 0 || werr != nil) {
		if werr == nil {
			m.work, werr = s.phoneWorkOf(ctx, in)
		}
		if werr != nil {
			s.logger.Printf("phone summary: the chief's work: %v", werr)
			m.work, m.partial = nil, true
		}
	}
	if inc.has(phoneIncludePages) {
		var err error
		if m.pages, err = s.phonePagesOf(ctx); err != nil {
			s.logger.Printf("phone summary: the pages: %v", err)
			m.pages, m.partial = nil, true
		}
	}
	return m
}

var errPhoneNoStates = errors.New("the sessions or what waits could not be read")

// --- which phones read a part ---------------------------------------------------------

// phoneReadsParts records which parts phone dev asked for, on its last read: the
// silent signal compares the view it reads, and a change to a part alone is looked
// at only for an owner one of whose phones reads it. In this process's memory, as
// what a phone was told is: after a restart a phone counts as reading none until
// it reads again.
func (p *phoneSignals) readsParts(owner, dev int64, inc phoneInclude) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if inc == 0 {
		delete(p.parts[owner], dev)
		return
	}
	if p.parts == nil {
		p.parts = map[int64]map[int64]phoneInclude{}
	}
	if p.parts[owner] == nil {
		p.parts[owner] = map[int64]phoneInclude{}
	}
	p.parts[owner][dev] = inc
}

// partsOf is the parts phone dev reads; for dev 0, those any of owner's does.
func (p *phoneSignals) partsOf(owner, dev int64) phoneInclude {
	p.mu.Lock()
	defer p.mu.Unlock()
	if dev != 0 {
		return p.parts[owner][dev]
	}
	var inc phoneInclude
	for _, i := range p.parts[owner] {
		inc |= i
	}
	return inc
}

// phoneWorkChanged records that the chief's work may have changed for owner, and
// phonePagesChanged that one of their pages did. Nothing else of the summary did,
// so they do nothing unless one of the owner's phones reads that part.
func (s *Server) phoneWorkChanged(owner int64)  { s.phonePartChanged(owner, phoneIncludeWork) }
func (s *Server) phonePagesChanged(owner int64) { s.phonePartChanged(owner, phoneIncludePages) }

func (s *Server) phonePartChanged(owner int64, part phoneInclude) {
	if owner > 0 && s.phoneSignals.partsOf(owner, 0).has(part) {
		s.phoneChanged(owner)
	}
}
