package api

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// SESSION FOCUS's server half (internal/focus, migration 0020): the refresher's
// two sources (the agents table and the mirror hub), its periodic job, and the
// card's focus chip. The tools are in focus_tools.go.
//
// 🔴 THE REFRESH RUNS IN MUSTER, NOT IN THE CHIEF (operator decision). The pass
// (RunFocusRefresh) runs focus.Refresher here, acting as each owner through
// focusPrincipal; the chief only ever READS focus.
//
// 🔴 A MIRRORED SESSION'S TAIL IS READ THROUGH THE HOST'S OWN WATCH. muster
// never holds a transcript path or file: it opens the same transcript stream
// the rendered view opens (Mirror.WatchWindow), takes the bounded backfill the
// host sends — at most mirror.MaxBackfillEvents, from the last
// mirror.BackfillWindow bytes, each field capped — and closes it. So a refresh
// costs the host what opening the rendered view costs, once.
// ---------------------------------------------------------------------------

// focusTailTimeout bounds reading one mirrored session's backfill, and
// focusTailQuiet is how long the stream must stay quiet after its first batch
// for the backfill to count as complete when the host sends no prompt index
// (an older muster-mirror).
const (
	focusTailTimeout = 15 * time.Second
	focusTailQuiet   = 750 * time.Millisecond
	// focusAgentMessages is how many of an agent's newest chat messages its
	// tail is read from (focus.RenderTail then bounds them again).
	focusAgentMessages = 80
)

// focusPrincipal is ctx acting as owner, through authz.ViaFocus: how the
// refresher reads one owner's sessions and writes their focus. Its callers
// are the refresher and the retention sweep (their AsOwner), which learned the
// owner ids from focus.PGStore.Owners; internal/authz's withPrincipalLedger lists it.
func (s *Server) focusPrincipal(ctx context.Context, owner int64) context.Context {
	return authz.WithPrincipal(ctx, s.principalFor(ctx, owner, authz.ViaFocus))
}

// refresher is the server's one focus.Refresher, or nil with no focus store or
// no summarizer.
func (s *Server) refresher() *focus.Refresher {
	s.focusOnce.Do(func() {
		if s.ext.Focus == nil || s.ext.FocusSummarizer == nil {
			return
		}
		s.focusRefresher = &focus.Refresher{Store: s.ext.Focus, Sessions: focusSessions{s}, Summarizer: s.ext.FocusSummarizer,
			AsOwner: s.focusPrincipal, Logger: s.logger}
	})
	return s.focusRefresher
}

// RunFocusRefresh runs the periodic focus pass until ctx ends (interval <= 0:
// focus.DefaultInterval). It does nothing without a focus store and a
// summarizer. Started by internal/cmd/server beside the other background loops.
func (s *Server) RunFocusRefresh(ctx context.Context, interval time.Duration) {
	r := s.refresher()
	if r == nil {
		return
	}
	if interval <= 0 {
		interval = focus.DefaultInterval
	}
	s.logger.Printf("focus: refresh every %s (MUSTER_FOCUS_INTERVAL): at most %d summarizer calls per owner and %d in all per hour, "+
		"%d at once; a session whose transcript has not moved is not summarized again",
		interval, focus.PerOwnerPerHour, focus.GlobalPerHour, focus.MaxConcurrent)
	r.Run(ctx, interval)
}

// RunFocusRetention runs the focus retention sweep (focus.Retainer) now and
// every focus.RetentionSweepInterval until ctx ends. It needs only the focus
// store — not a summarizer, not MUSTER_FOCUS_INTERVAL — so a mirrored
// session's focus is deleted MUSTER_FOCUS_RETENTION after it was last seen
// whether or not the refresh pass runs. Started by internal/cmd/server.
func (s *Server) RunFocusRetention(ctx context.Context) {
	r := s.focusRetainer()
	if r == nil {
		return
	}
	s.logger.Printf("focus: a mirrored session's focus is deleted %s after the session was last seen (MUSTER_FOCUS_RETENTION), "+
		"and focus history %s after it was written (a subject's current focus is kept while it has one); swept every %s",
		r.Retention, focus.DefaultHistoryRetention, focus.RetentionSweepInterval)
	r.Run(ctx, focus.RetentionSweepInterval)
}

// focusRetainer is the retention sweep over this server, or nil with no focus
// store.
func (s *Server) focusRetainer() *focus.Retainer {
	if s.ext.Focus == nil {
		return nil
	}
	ret := s.ext.FocusRetention
	if ret <= 0 {
		ret = focus.DefaultRetention
	}
	return &focus.Retainer{Store: s.ext.Focus, Sessions: focusSessions{s}, AsOwner: s.focusPrincipal,
		Retention: ret, Logger: s.logger}
}

// focusSessions is focus.Sessions over this server: the owner's agents and
// the Claude Code windows its mirror hosts list. ctx acts as one owner.
type focusSessions struct{ s *Server }

// Candidates is every session of the owner focus can describe, with when it
// was last active.
func (f focusSessions) Candidates(ctx context.Context) ([]focus.Candidate, error) {
	var out []focus.Candidate
	if f.s.ext.Agents != nil {
		list, err := f.s.ext.Agents.List(ctx)
		if err != nil {
			return nil, err
		}
		// A host officer instance's row is never provisioned and is seen as its
		// window (agents.ProvisionedOnly; the hostRowConsumers ledger).
		list = agents.ProvisionedOnly(list)
		last := f.s.lastMessageByAgents(ctx, list)
		for _, a := range list {
			out = append(out, focus.Candidate{Subject: focus.AgentSubject(a.ID), ActiveAt: agents.LastActivity(a, last[a.ID])})
		}
	}
	seen := map[string]bool{}
	for _, e := range f.s.mirrorFocusEntries(ctx) {
		if seen[e.SessionKey()] {
			continue
		}
		seen[e.SessionKey()] = true
		// ActiveAt is the window's CardActivity: a Claude window's transcript
		// LAST MESSAGE (the time the cards show), else — an opencode window,
		// an older host that reports none — tmux's window activity.
		// ⚠ EXCEPT while a Claude window is busy or waiting: its host then
		// reports its last message as the host's NOW (mirrorhost.WireWindows),
		// so its activity moves every minute. A waiting one is skipped through
		// WaitingSince below; a BUSY one is a candidate, and read, on every
		// pass — and 20 or more busy windows, sorted newest first, fill
		// focus.MaxPerPass ahead of an idle window whose tail did move.
		c := focus.Candidate{Subject: focus.MirrorSubject(e.SessionKey()), ActiveAt: e.ActiveAt()}
		// A Claude window waiting on the person (a permission prompt, an
		// AskUserQuestion picker) writes no transcript row a focus tail
		// renders until it is answered, so when it began waiting is when its
		// tail last could have moved (focus.Candidate.WaitingSince). The same
		// holds for a runtime whose host counts a waiting window as active now
		// (Codex), and for no other: its activity does not move meanwhile.
		rt, _ := e.Spec()
		if (e.Claude || rt.LastMessage) && e.Status == mirror.StatusWaiting && e.StatusSince > 0 {
			c.WaitingSince = time.UnixMilli(e.StatusSince)
		}
		out = append(out, c)
	}
	return out, nil
}

// mirrorFocusEntries is every ONLINE mirrored window of ctx's principal whose
// conversation focus can describe: a Claude Code window with its session id,
// or another runtime's window whose host names its session (keyed
// "<runtime>:<id>", mirror.SessionView.SessionKey), most recently active
// first.
//
// 🔴 A READ, NEVER A SEND. Focus, the sessions overview's list (liveSessions)
// and session_context read through it. Routing and the send queue stay on
// mirrorClaudeEntries: each of those is a way to SEND, and they send only to
// Claude Code (opencode's gated send is its own path, RuntimeSpec.GatedSend).
func (s *Server) mirrorFocusEntries(ctx context.Context) []mirror.SessionView {
	if s.ext.Mirror == nil {
		return nil
	}
	var out []mirror.SessionView
	for _, e := range mirror.Ordered(s.ext.Mirror.Hosts(ctx)) {
		if e.Online && e.SessionKey() != "" {
			out = append(out, e)
		}
	}
	return out
}

// mirrorFocusEntryFor is the online window whose conversation's key is key
// (mirrorFocusEntries), and whether there is one.
func (s *Server) mirrorFocusEntryFor(ctx context.Context, key string) (mirror.SessionView, bool) {
	for _, e := range s.mirrorFocusEntries(ctx) {
		if e.SessionKey() == key {
			return e, true
		}
	}
	return mirror.SessionView{}, false
}

// mirrorClaudeEntries is every ONLINE mirrored window of ctx's principal whose
// host reports a Claude session id for it, most recently active first.
func (s *Server) mirrorClaudeEntries(ctx context.Context) []mirror.SessionView {
	if s.ext.Mirror == nil {
		return nil
	}
	var out []mirror.SessionView
	for _, e := range mirror.Ordered(s.ext.Mirror.Hosts(ctx)) {
		if e.Online && e.Claude && e.ClaudeSession != "" {
			out = append(out, e)
		}
	}
	return out
}

// mirrorEntryForSession is the online window whose conversation is Claude
// session sid (the most recently active, should two list it), and whether
// there is one.
func (s *Server) mirrorEntryForSession(ctx context.Context, sid string) (mirror.SessionView, bool) {
	for _, e := range s.mirrorClaudeEntries(ctx) {
		if e.ClaudeSession == sid {
			return e, true
		}
	}
	return mirror.SessionView{}, false
}

// errNoSession is a subject focus cannot read: an agent the owner does not
// have, or a Claude session no online window shows.
var errNoSession = fmt.Errorf("%w (an agent you do not have, or a Claude session no online mirrored window shows)", focus.ErrNoSession)

// Visible is nil when sub can be read now: an agent of the owner's, or a
// Claude session an online mirrored window shows.
func (f focusSessions) Visible(ctx context.Context, sub focus.Subject) error {
	switch sub.Kind {
	case focus.KindAgent:
		if f.s.ext.Agents == nil {
			return errNoSession
		}
		if _, err := f.s.ext.Agents.Get(ctx, sub.AgentID()); err != nil {
			return errNoSession
		}
		return nil
	case focus.KindMirror:
		if _, ok := f.s.mirrorFocusEntryFor(ctx, sub.Key); !ok {
			return errNoSession
		}
		return nil
	}
	return focus.ErrBadSubject
}

// Tail is sub's conversation, newest last.
func (f focusSessions) Tail(ctx context.Context, sub focus.Subject) ([]focus.Entry, error) {
	switch sub.Kind {
	case focus.KindAgent:
		return f.s.agentTail(ctx, sub.AgentID())
	case focus.KindMirror:
		e, ok := f.s.mirrorFocusEntryFor(ctx, sub.Key)
		if !ok {
			return nil, errNoSession
		}
		// The stream names its conversation by the bare id (Msg.Gen): a
		// runtime-qualified key is "<prefix><id>" ("opencode:<id>").
		return f.s.mirrorTail(ctx, e, mirror.SessionIDOf(sub.Key))
	}
	return nil, focus.ErrBadSubject
}

// agentTail is agent id's newest conversation's last messages.
func (s *Server) agentTail(ctx context.Context, id int64) ([]focus.Entry, error) {
	if s.ext.Agents == nil {
		return nil, errNoSession
	}
	a, err := s.ext.Agents.Get(ctx, id)
	if err != nil {
		return nil, errNoSession
	}
	// Its newest conversation that is not an officer chat lane
	// (latestSessionFor): a person's chat with an officer is theirs, and
	// focus is read for the agent's owner — a team's, for a team officer.
	latest, err := s.latestSessionFor(ctx, a, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	msgs, err := s.ext.Agents.ListRecentChatMessages(ctx, latest.ID, focusAgentMessages)
	if err != nil {
		return nil, err
	}
	out := make([]focus.Entry, 0, len(msgs))
	for _, m := range msgs {
		switch m.Kind {
		case "tool_call":
			// Name and file path only: m.Content is the raw argument JSON.
			out = append(out, focus.Entry{Role: "tool", Text: focus.ToolLine(m.ToolName, m.Content)})
		case "tool_result":
		default:
			out = append(out, focus.Entry{Role: m.Role, Text: m.Content})
		}
	}
	return out, nil
}

// mirrorTail is the bounded backfill of e's transcript, read through the host's
// watch and closed.
//
// 🔴 THE STREAM MUST BE CONVERSATION sid. The window was chosen because it
// listed sid, but a /clear or a restart between that listing and this watch
// puts ANOTHER conversation in it — whose summary would then be stored under
// mirror:sid. Every batch names its transcript (Msg.Gen); one that is not sid
// (or names none) ends the read as errNoSession, and nothing is stored.
func (s *Server) mirrorTail(ctx context.Context, e mirror.SessionView, sid string) ([]focus.Entry, error) {
	evs, err := s.mirrorEvents(ctx, e, sid)
	if errors.Is(err, errNoSession) {
		return nil, err
	}
	out := make([]focus.Entry, 0, len(evs))
	for _, ev := range evs {
		if en, ok := focusEntryOf(ev); ok {
			out = append(out, en)
		}
	}
	// As before mirrorEvents existed: a read that ended in an error is an
	// error only when it yielded no ENTRY (events this tail does not keep,
	// tool output, do not count).
	if len(out) == 0 && err != nil {
		return nil, err
	}
	return out, nil
}

// mirrorEvents is mirrorTail's read: the bounded backfill of e's transcript as
// events (a prompt keeps its Line — its place in the transcript — which the
// chief nudge sweep names it by), with mirrorTail's guard that the stream is
// conversation sid (errNoSession). It returns what it read AND the watch's
// error, so each caller decides what a partial read is worth.
func (s *Server) mirrorEvents(ctx context.Context, e mirror.SessionView, sid string) ([]cctranscript.Event, error) {
	evs, _, err := s.mirrorRead(ctx, e, sid)
	return evs, err
}

// mirrorIndex is what a mirrored read learned about its own completeness: Got,
// that the host's prompt index arrived (the backfill was sent in full — the
// read did not end on the quiet timer or the deadline); Lines, the place of
// every prompt the index lists (the whole transcript's, up to the backfill's
// end); More, how many earlier ones it left out; Prompts, the index itself
// (each prompt's place, first line, record start and time — what the chief's
// user_messages reads older history by, user_messages.go).
type mirrorIndex struct {
	Got     bool
	Lines   []int64
	More    int
	Prompts []cctranscript.PromptRef
}

// mirrorRead is mirrorEvents with the read's prompt index.
func (s *Server) mirrorRead(ctx context.Context, e mirror.SessionView, sid string) ([]cctranscript.Event, mirrorIndex, error) {
	ctx, cancel := context.WithTimeout(ctx, focusTailTimeout)
	defer cancel()
	var mu sync.Mutex
	var out []cctranscript.Event
	var idx mirrorIndex
	var otherConversation bool
	got := make(chan struct{}, 1)
	err := s.awaitMirrorWatch(ctx, cancel, "focus: read a mirrored tail", focusTailTimeout, got, nil, func() error {
		return s.ext.Mirror.WatchWindow(ctx, e.Host, e.Session, e.Window, "", 0, func(m mirror.Msg) error {
			mu.Lock()
			if ctx.Err() != nil {
				// The read is over (it may have returned already): touch nothing.
				mu.Unlock()
				return nil
			}
			if m.Gen != sid {
				otherConversation = true
				mu.Unlock()
				cancel()
				return nil
			}
			if m.Reset {
				out = out[:0]
			}
			out = append(out, m.Events...)
			index := m.PromptIndex
			if index {
				idx.Got, idx.More, idx.Lines = true, m.PromptsMore, nil
				idx.Prompts = append([]cctranscript.PromptRef(nil), m.Prompts...)
				for _, p := range m.Prompts {
					idx.Lines = append(idx.Lines, p.Line)
				}
			}
			mu.Unlock()
			if index {
				// The prompt index follows the backfill: it is complete.
				cancel()
				return nil
			}
			select {
			case got <- struct{}{}:
			default:
			}
			return nil
		})
	})
	mu.Lock()
	defer mu.Unlock()
	if otherConversation {
		s.logger.Printf("focus: %s@%s %s%s holds another conversation now, not %s; nothing stored", e.Session, e.Host, e.Session, e.Window, sid)
		return nil, mirrorIndex{}, errNoSession
	}
	return append([]cctranscript.Event(nil), out...), idx, err
}

// focusEntryOf is one transcript event as a tail entry: a prompt, a reply, a
// tool call by name and target, an error. Tool output and notices are left out.
func focusEntryOf(ev cctranscript.Event) (focus.Entry, bool) {
	switch ev.Kind {
	case cctranscript.KindPrompt:
		return focus.Entry{Role: "user", Text: ev.Text, Cwd: ev.Cwd}, true
	case cctranscript.KindText:
		return focus.Entry{Role: "assistant", Text: ev.Text}, true
	case cctranscript.KindToolCall:
		// Name and file path only (focus.ToolLine), from the call's input:
		// never ev.Target, which for Bash IS the command line.
		return focus.Entry{Role: "tool", Text: focus.ToolLine(ev.Tool, ev.Input)}, true
	case cctranscript.KindError:
		return focus.Entry{Role: "error", Text: ev.Text}, true
	}
	return focus.Entry{}, false
}

// withPreviousTitles sets each entry's previous focus titles (PrevFocus) — what
// the command palette finds a session by after its current title — from ONE
// read for every entry (focus.Store.RecentTitles over the whole retention,
// bounded to each session's newest focus.PaletteTitleRows rows, at most
// focus.MaxRecentTitles titles). Older titles are the palette's server search's
// (handlePaletteHistory). The live set is exactly the entries
// being drawn: the viewer's own agents and mirrored sessions. The read runs
// under the request's principal, so row-level security keeps another owner's
// history out even when a session key is shared. No store, nothing to read or
// a failed read (logged) leaves every PrevFocus empty: the palette still finds
// the entry by its name and current title.
func (s *Server) withPreviousTitles(ctx context.Context, cards []ui.AgentCardView, mirrors []ui.MirrorCardView) {
	if s.ext.Focus == nil {
		return
	}
	var live focus.Live
	for _, c := range cards {
		live.Agents = append(live.Agents, c.ID)
	}
	for _, m := range mirrors {
		if m.FocusKey != "" {
			live.Mirrors = append(live.Mirrors, m.FocusKey)
		}
	}
	if len(live.Agents) == 0 && len(live.Mirrors) == 0 {
		return
	}
	got, err := s.ext.Focus.RecentTitles(ctx, live, s.now().Add(-focus.DefaultHistoryRetention), focus.PaletteTitleRows)
	if err != nil {
		s.logger.Printf("focus: previous titles for the palette: %v", err)
		return
	}
	for i := range cards {
		cards[i].PrevFocus = previousTitles(got[focus.AgentSubject(cards[i].ID)], cards[i].Focus)
	}
	for i := range mirrors {
		if mirrors[i].FocusKey != "" {
			mirrors[i].PrevFocus = previousTitles(got[focus.MirrorSubject(mirrors[i].FocusKey)], mirrors[i].Focus)
		}
	}
}

// previousTitles is ts's titles with the current focus's title left out: the
// newest history row IS the current focus, and a title the session has now is
// not a previous one.
func previousTitles(ts []focus.TitleAt, cur *ui.FocusView) []string {
	now := ""
	if cur != nil {
		now = cur.Title
	}
	var out []string
	for _, t := range ts {
		if t.Title != "" && t.Title != now {
			out = append(out, t.Title)
		}
	}
	return out
}

// focusIndex is the viewer's focus by subject, read once per render; empty
// with no focus store or on a read error (a card then shows no focus).
type focusIndex map[focus.Subject]focus.Focus

func (s *Server) focusIndex(ctx context.Context) focusIndex {
	if s.ext.Focus == nil {
		return nil
	}
	list, err := s.ext.Focus.List(ctx)
	if err != nil {
		s.logger.Printf("focus: list for the cards: %v", err)
		return nil
	}
	out := focusIndex{}
	for _, f := range list {
		// A row with no focus is kept when it says WHY (its last error): the
		// card shows the reason instead of nothing. And when it carries a
		// NAME (a manual one set before any focus): the name reads it here
		// (names.go), and view skips it.
		if f.Has() || f.Problem() != "" || f.Name != (focus.Name{}) || f.Tasks.Declared() {
			out[f.Subject] = f
		}
	}
	return out
}

// view is sub's focus as a card shows it — with why it is missing or stale,
// when the latest refresh failed — nil for neither (a row kept only for its
// name).
func (fi focusIndex) view(sub focus.Subject) *ui.FocusView {
	f, ok := fi[sub]
	if !ok || (!f.Has() && f.Problem() == "") {
		return nil
	}
	v := &ui.FocusView{Title: f.Title, Description: f.Description, UpdatedAt: f.UpdatedAt}
	if !f.Has() {
		v.UpdatedAt = time.Time{}
	}
	if p := f.Problem(); p != "" {
		v.Problem, v.ProblemAt = p, f.ErrorAt
	}
	return v
}

// focusAgeFields is how old a session's focus title is, as everything the
// chief reads carries it beside the title — fleet_list, sessions_overview and
// focus_search rows, attention_list items — and as a notice's push and the
// attention summary say it (withFocusAges).
//
// SetAt is when the title was written (RFC 3339): what every other time in
// those answers is, so a title set an hour ago can be told from one set
// yesterday. Age is THE focus age rule's verdict (ui.FocusAgeOf, the one the
// dock, the palette and the Asks list draw): "2d" past a day. Both are absent
// for a session with no title.
//
// No stale flag: to an LLM reader the age says it ("5d"), and in these tools
// "stale" already means focus_problem's failed refresh (round 0 of #476, D1).
type focusAgeFields struct {
	SetAt string `json:"focus_set_at,omitempty"`
	Age   string `json:"focus_age,omitempty"`
}

// ageFields is sub's focusAgeFields at now (none without a title: view gives a
// title-less focus no UpdatedAt).
func (fi focusIndex) ageFields(sub focus.Subject, now time.Time) focusAgeFields {
	v := fi.view(sub)
	if v == nil {
		return focusAgeFields{}
	}
	return focusAgeFieldsOf(v.UpdatedAt, now)
}

// focusAgeFieldsOf is the focusAgeFields of a title written at updatedAt, at
// now (none for a zero updatedAt: no title, or no known time). 🔴 now is the
// SERVER's clock (s.now) at every caller: one clock for every age the chief
// or a push is told.
func focusAgeFieldsOf(updatedAt, now time.Time) focusAgeFields {
	if updatedAt.IsZero() {
		return focusAgeFields{}
	}
	return focusAgeFields{SetAt: updatedAt.UTC().Format(time.RFC3339), Age: ui.FocusAgeOf(updatedAt, now).Text}
}

// mirrorFocus is a mirrored entry's focus view: its Claude session's, nil
// when it reports none.
func (fi focusIndex) mirrorFocus(sid string) *ui.FocusView {
	if sid == "" {
		return nil
	}
	return fi.view(focus.MirrorSubject(sid))
}
