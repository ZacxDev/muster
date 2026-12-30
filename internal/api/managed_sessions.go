package api

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/managed"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// MANAGED SESSIONS (docs/managed-sessions.md; internal/managed, migration
// 0272). OFF unless MUSTER_MANAGED_SESSIONS=1.
//
// An owner saves a prompt for one of their mirrored sessions and asks their
// chief to keep it going. Every ManagedSweepInterval the sweep reads each such
// session from the facts the stall nudges read (windowStallFact), asks the
// limits (managed.Judge), and only for one that is due asks the chief for one
// word — send, wait or stop — in the nudges' own throwaway, tool-less lane
// (askChiefForNudge). A send queues the saved prompt on the send queue.
//
// 🔴 A SAVED PROMPT IS ITS OWN AUTHORITY, AND A NARROW ONE. A nudge must quote
// the owner's recent words (chiefnudge.CheckQuote) because the chief chooses
// them; here the owner chose the words, for this, under a fresh sign-in
// (managedSaveGate), and the chief only says when. So nothing of the quote
// check is loosened: a saved prompt is typed under its own label
// (managed.PasteLabel), never counts as the owner's words to a nudge
// (nudgeInjectedPrefixes, sendqueue's musterOriginSQL), and answers nothing.
//
// 🔴 THE LIMITS ARE CHECKED THREE TIMES: before the model is asked (Judge),
// under the row's lock as the round is recorded (Store.Decide), and as the
// prompt is typed (sendQueueManagedGate).
//
// 🔴 ONLY THE OWNER'S BROWSER TURNS IT ON (managed_sessions_ui.go): no tool,
// token or phone credential reaches Save or Resume.
// ---------------------------------------------------------------------------

// ManagedSweepInterval is how often the sweep runs.
const ManagedSweepInterval = time.Minute

const (
	// managedChecksPerPass bounds the chief calls one pass makes, across every
	// owner.
	managedChecksPerPass = 5
	// managedMisses is how many passes in a row must find a conversation gone
	// before it is paused: a connected host's listing can leave a window out for
	// one (episodeGoneMisses says more).
	managedMisses = 3
	// managedRoundsShown is how many earlier checks the chief is reminded of.
	managedRoundsShown = 4
)

func (s *Server) managedOn() bool {
	return s.ext.Managed != nil && s.ext.Mirror != nil && s.ext.SendQueue != nil
}

// managedKeys is the conversations ctx's principal has being kept going now
// (active, not paused). nil when the feature is off or the read fails: every
// session is then judged as an ordinary one, which only ever says more.
func (s *Server) managedKeys(ctx context.Context) map[string]bool {
	var out map[string]bool
	for _, m := range s.managedList(ctx) {
		if m.Status == managed.Active {
			if out == nil {
				out = map[string]bool{}
			}
			out[m.Key] = true
		}
	}
	return out
}

func (s *Server) managedList(ctx context.Context) []managed.Session {
	if !s.managedOn() {
		return nil
	}
	list, err := s.ext.Managed.List(ctx)
	if err != nil {
		s.logger.Printf("managed sessions: list: %v", err)
		return nil
	}
	return list
}

// markManaged sets each of the viewer's OWN windows' Managed mark, in place,
// and returns the conversations being kept going.
func (s *Server) markManaged(ctx context.Context, mirrors []ui.MirrorCardView) map[string]bool {
	if len(mirrors) == 0 {
		return nil
	}
	status, active := map[string]string{}, map[string]bool{}
	for _, m := range s.managedList(ctx) {
		status[m.Key], active[m.Key] = m.Status, m.Status == managed.Active
	}
	for i := range mirrors {
		if mirrors[i].Owner == 0 {
			mirrors[i].Managed = status[mirrors[i].FocusKey]
		}
	}
	return active
}

// RunManagedSweep runs ManagedPass every interval (<= 0: ManagedSweepInterval)
// until ctx ends. It does nothing with the feature off.
func (s *Server) RunManagedSweep(ctx context.Context, interval time.Duration) {
	if !s.managedOn() {
		return
	}
	if interval <= 0 {
		interval = ManagedSweepInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := s.ManagedPass(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.logger.Printf("managed sessions: %v", err)
		}
	}
}

// ManagedPass is one sweep over every owner with a managed session.
func (s *Server) ManagedPass(ctx context.Context) error {
	if !s.managedOn() {
		return nil
	}
	owners, err := s.ext.Managed.Owners(ctx)
	if err != nil {
		return err
	}
	budget := managedChecksPerPass
	for _, o := range owners {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.sweepOwnerManaged(s.attentionPrincipal(ctx, o), o, &budget)
	}
	return nil
}

// managedRead is one read of an owner's windows and what judging them needs.
type managedRead struct {
	hosts    []mirror.HostView
	asked    map[string]bool
	askedErr error // the open questions could not be read
	chief    agents.Agent
	chiefErr error
	now      time.Time
}

func (s *Server) managedReadNow(octx context.Context) managedRead {
	r := managedRead{hosts: s.ext.Mirror.Hosts(octx), now: s.now()}
	if r.asked, r.askedErr = s.openAskers(octx); r.askedErr != nil {
		s.logger.Printf("managed sessions: open asks: %v", r.askedErr)
	}
	r.chief, r.chiefErr = s.chiefAgent(octx)
	return r
}

// managedWindow is where conversation key is among hosts, by the stall facts'
// own key rule.
func managedWindow(hosts []mirror.HostView, key string) (mirror.HostView, mirror.Window, bool) {
	for _, h := range hosts {
		for _, w := range h.Windows {
			if k, _ := stateWindowKey(w); k != "" && k == key {
				return h, w, true
			}
		}
	}
	return mirror.HostView{}, mirror.Window{}, false
}

// managedNow is managed session m as it stands: its window, why no prompt is
// due (Judge) and until when. found is false when no listed window holds the
// conversation. ONE READING for the sweep and the pages.
type managedNow struct {
	found bool
	cand  nudgeCandidate
	state mirror.AgentState
	facts managed.Facts
	sends managed.Sends
	// limitKey names the usage limit that holds it, "" for none; limitOver: its
	// last turn ended in one that is over.
	limitKey  string
	limitOver bool
	hold      managed.Hold
	until     time.Time
}

func (s *Server) managedNow(octx context.Context, r managedRead, m managed.Session) (managedNow, error) {
	sends, err := s.ext.Managed.Sends(octx, m, r.now)
	if err != nil {
		return managedNow{}, err
	}
	n := managedNow{sends: sends}
	var f managed.Facts
	h, w, found := managedWindow(r.hosts, m.Key)
	if n.found = found; found {
		key, runtime := stateWindowKey(w)
		n.cand, n.state = s.windowStallFact(octx, h, w, key, runtime, r.now)
		st, c := n.state, n.cand.Session
		waiting := st.Status == mirror.StatusWaiting || st.TurnOver > 0
		f = managed.Facts{
			Known:      r.askedErr == nil && h.Online && h.StatusReport && (st.Unknown == nil && st.Status != "" || waiting),
			CannotSend: s.managedRefusal(octx, h, w) != "",
			Waiting:    waiting,
			OpenAsk:    r.asked["mirror:"+key],
			Idle:       st.Status == mirror.StatusIdle && !c.Shell && st.GuardHeld == "",
			IdleSince:  c.IdleSince, Streak: c.StreakKey,
		}
		if f.Idle && f.Streak != "" {
			// The classifier's stored answer for THIS idle stretch, when session
			// state has one: a session that asked its owner something is theirs.
			if jev, ok := s.episodeJevFor(octx, c); ok {
				f.Asked = s.needsYouStall(jev)
			}
			// 🔴 THE SEND QUEUE'S OWN RULE FOR A LIMIT: its own or its whole
			// computer's, over when the reset has passed or an answer lifted it.
			at, until, limited := sendqueue.LimitOn(sendqueue.AgentState{TurnError: st.TurnError, HostLimit: st.HostLimit}, r.now)
			if f.Limit, f.LimitUntil = limited, until; limited {
				n.limitKey = "limit:" + h.Host + ":" + strconv.FormatInt(at, 10)
			}
			n.limitOver = !limited && st.TurnError != nil && st.TurnError.Kind == mirror.TurnErrorLimit
		}
	}
	f.ChiefOn = r.chiefErr == nil
	n.facts = f
	n.hold, n.until = managed.Judge(m, f, sends, r.now)
	return n, nil
}

// managedRefusal is why window w of h cannot be managed, in the owner's words,
// "" when it can: muster must be able to name its conversation, read its state
// and type into it, and it is neither the chief nor an officer.
func (s *Server) managedRefusal(octx context.Context, h mirror.HostView, w mirror.Window) string {
	key, _ := stateWindowKey(w)
	if key == "" {
		return "This window holds no agent session muster can follow."
	}
	if !h.Interactive {
		return "This computer only shows its sessions: it does not take typing from muster."
	}
	if !h.StatusReport {
		return "The muster on this computer is too old to say when a session is idle. Update it, then come back."
	}
	if why := mirror.SendBlocked(h, mirror.SessionView{Runtime: w.Runtime, AgentSession: w.AgentSession, AgentSend: w.AgentSend, AgentBind: w.AgentBind}); why != "" {
		return "muster cannot send to this session: " + strings.TrimPrefix(why, "Not sent: ")
	}
	if _, rec, ok := s.hostChiefOf(octx, h.Host); ok && (rec.Session == key || rec.Window == w.ID) {
		return "This is your chief. It cannot keep itself going."
	}
	if st := s.officerHostSpawns(); st != nil {
		rows, err := st.HostSpawnsInWindows(octx, h.Host, []string{w.ID})
		if err != nil {
			s.logger.Printf("managed sessions: officer windows of %s: %v", h.Host, err)
			return "muster could not check whether this session is an officer's. Try again shortly."
		}
		if len(rows) > 0 {
			return "This session is an officer's, which runs on its own schedule."
		}
	}
	return ""
}

// sweepOwnerManaged is one owner's part of a pass, as that owner.
func (s *Server) sweepOwnerManaged(octx context.Context, owner int64, budget *int) {
	st := s.ext.Managed
	r := s.managedReadNow(octx)
	queued, err := st.QueuedRounds(octx)
	if err != nil {
		s.logger.Printf("managed sessions: owner %d: queued rounds: %v", owner, err)
		return
	}
	for _, q := range queued {
		s.settleManagedRound(octx, q)
	}
	list, err := st.List(octx)
	if err != nil {
		s.logger.Printf("managed sessions: owner %d: list: %v", owner, err)
		return
	}
	for _, m := range list {
		if octx.Err() != nil {
			return
		}
		if m.Status != managed.Active {
			continue
		}
		n, err := s.managedNow(octx, r, m)
		if err != nil {
			s.logger.Printf("managed sessions: %d: %v", m.ID, err)
			continue
		}
		if !n.found {
			s.managedMissing(octx, r, m)
			continue
		}
		c := n.cand.Session
		if err := st.Seen(octx, m.ID, managed.Place{Host: c.Host, TmuxSession: c.TmuxSession, Window: c.Window}); err != nil {
			s.logger.Printf("managed sessions: %d: seen: %v", m.ID, err)
		}
		m.Host, m.TmuxSession, m.Window = c.Host, c.TmuxSession, c.Window
		m = s.tellManagedHold(octx, r, m, n, list)
		// Its last turn ended in an error (a usage limit is not one: it holds,
		// tellManagedHold), and the owner has not seen that stop: theirs to look at.
		if te := n.state.TurnError; te != nil && te.Kind != mirror.TurnErrorLimit && c.StreakKey != m.OKStreak && c.Status == mirror.StatusIdle {
			s.pauseManaged(octx, m, managed.PauseError, "")
			continue
		}
		if n.hold == managed.HoldNoStart && r.now.After(n.sends.LastAt.Add(m.Gap)) {
			s.pauseManaged(octx, m, managed.PauseStopped, "The last prompt was sent, but the session never started on it.")
			continue
		}
		if n.hold != managed.Due {
			s.managedNote.Delete(m.ID)
			continue
		}
		// 🔴 A SIGN-OUT EVERYWHERE ENDS WHAT WAS TURNED ON BEFORE IT, asked before
		// the model is (the paste asks it again, sendQueueOwnerRefusal).
		switch s.sendQueueAccountRefusal(octx, sendqueue.Item{Owner: owner, StepUpAt: m.AuthorizedAt}, owner) {
		case "":
		case SendQueueOwnerCutoff:
			s.pauseManaged(octx, m, managed.PauseSignedOut, "")
			continue
		default:
			continue
		}
		if managed.HasHidden(m.Prompt) {
			s.pauseManaged(octx, m, managed.PauseStopped, managedHiddenLine)
			continue
		}
		if *budget <= 0 {
			return
		}
		if !s.checkManaged(octx, r, m, n, budget) {
			return // the chief is busy: the owner's others wait too
		}
	}
}

// managedHiddenLine says why a saved prompt that no longer passes is not sent.
const managedHiddenLine = "Its saved prompt holds characters you can't see. Save it again."

// tellManagedHold tells m's owner, once, of what holds it that is theirs to know
// about — a question to them, or a usage limit — and takes the notice back when
// that is over. It pauses nothing: managed.Judge holds the prompt while it lasts,
// and it carries on by itself. m is returned as it is now.
//
// 🔴 ONCE PER OCCURRENCE, AND NEVER BESIDE ANOTHER NOTICE OF THE SAME THING. The
// occurrence (told_key) is claimed in the database before the notice is raised. A
// question the owner is already told of — an ask of the session's, a window
// waiting on their Asks list, a stop session state pushed — is not told again
// (managedTold); nor is one limit told once per session it holds.
func (s *Server) tellManagedHold(octx context.Context, r managedRead, m managed.Session, n managedNow, all []managed.Session) managed.Session {
	key, limit := "", false
	switch f := n.facts; {
	case !f.Known:
		return m // nothing was read: whatever held it may still
	case f.Waiting, f.OpenAsk, f.Asked:
		key = "question:" + n.cand.StreakKey
	case f.Limit:
		key, limit = n.limitKey, true
	}
	if key == m.ToldKey {
		return m
	}
	if key == "" || m.ToldKey != "" {
		// What it was told of is over (or another thing holds it now).
		s.dropManagedNotice(octx, m)
		m.NoticeAsk = 0
		if key == "" {
			if _, err := s.ext.Managed.Told(octx, m.ID, ""); err != nil {
				s.logger.Printf("managed sessions: %d: %v", m.ID, err)
			}
			m.ToldKey = ""
			return m
		}
	}
	told := false
	if limit {
		for _, x := range all {
			told = told || (x.ID != m.ID && x.Status == managed.Active && x.ToldKey == key)
		}
	} else {
		var known bool
		if told, known = s.managedTold(octx, r, n); !known {
			return m // its push may still be on its way: a later pass decides
		}
	}
	claimed, err := s.ext.Managed.Told(octx, m.ID, key)
	if err != nil {
		s.logger.Printf("managed sessions: %d: %v", m.ID, err)
		return m
	}
	m.ToldKey = key
	for i := range all {
		if all[i].ID == m.ID {
			all[i].ToldKey = key
		}
	}
	if claimed && !told {
		m.NoticeAsk = s.noticeManaged(octx, m, m.HoldNotice(limit, n.facts.LimitUntil, r.now))
	}
	return m
}

// managedTold reports whether the owner is already told of the question n's
// session has for them; known is false while that cannot be said yet.
func (s *Server) managedTold(octx context.Context, r managedRead, n managedNow) (told, known bool) {
	c := n.cand.Session
	switch {
	case n.facts.OpenAsk:
		return true, true // the ask itself is on their list (or their chief's to answer)
	case n.facts.Waiting:
		for _, it := range s.waitingSessionsIn(octx, r.hosts) {
			if key, _, _, ok := episodeWindowOf(r.hosts, it); ok && key == c.Key {
				return true, true
			}
		}
		return false, true
	}
	// The classifier read it as asking: session state pushes that stop, unless it
	// could not.
	ep, ok, err := s.ext.Episodes.OpenFor(octx, c.Kind, c.Key)
	switch {
	case err != nil:
		return false, false
	case !ok || !ep.PushedAt.IsZero():
		return true, true // pushed, or its owner has already been to look
	}
	return false, r.now.Sub(ep.OpenedAt) >= episodeChiefWait
}

// managedMissing is a pass that found no window holding m's conversation. 🔴 AN
// OFFLINE OR UNREAD HOST PROVES NOTHING: only a connected one that listed its
// windows counts a miss, and managedMisses of them in a row pause it.
func (s *Server) managedMissing(octx context.Context, r managedRead, m managed.Session) {
	listed := false
	for _, h := range r.hosts {
		if h.Host == m.Host && h.Online && h.StatusReport && len(h.Windows) > 0 {
			listed = true
		}
	}
	ev := listedUnkeyed(r.hosts, sessionstate.Episode{Host: m.Host, TmuxSession: m.TmuxSession, Window: m.Window})
	if !listed || ev == listingPresent || ev == listingUnknown {
		return
	}
	misses, err := s.ext.Managed.Miss(octx, m.ID)
	if err != nil {
		s.logger.Printf("managed sessions: %d: miss: %v", m.ID, err)
		return
	}
	if misses < managedMisses {
		return
	}
	why := managed.PauseGone
	for _, h := range r.hosts {
		if h.Host != m.Host {
			continue
		}
		for _, w := range h.Windows {
			if w.Session == m.TmuxSession && w.ID == m.Window && (w.Claude || w.AgentRuntime() != "" || w.AgentNoteCode != "") {
				why = managed.PauseChanged // the window is there, with another conversation
			}
		}
	}
	s.pauseManaged(octx, m, why, "")
}

// checkManaged puts due session m to the chief and acts on its answer. It
// returns false when the chief could not take the call: nothing was sent to it
// and nothing is recorded.
func (s *Server) checkManaged(octx context.Context, r managedRead, m managed.Session, n managedNow, budget *int) bool {
	c := n.cand
	read, err := s.nudgeTranscript(octx, c)
	if err != nil {
		s.logger.Printf("managed sessions: %d: transcript: %v", m.ID, err)
		s.recordManaged(octx, managed.Verdict{ID: m.ID, Rev: m.Rev, Streak: c.StreakKey, Failed: "Its conversation could not be read.", Now: s.now()})
		return true
	}
	last, ok := chiefnudge.LastIsAssistant(read.Msgs)
	if !ok {
		if !savedPromptLast(read.Msgs) {
			// Its owner spoke last (they may have interrupted it): it has not
			// stopped on its own word.
			s.managedNote.Store(m.ID, managed.NoteOwnerLast)
			return true
		}
		// It ended its turn on the saved prompt with no word of its own.
		last.Text = "(it wrote nothing after the saved prompt)"
	}
	rounds, err := s.ext.Managed.Rounds(octx, m.ID, managedRoundsShown)
	if err != nil {
		s.logger.Printf("managed sessions: %d: rounds: %v", m.ID, err)
		return true
	}
	*budget--
	title, _ := s.nudgeTitle(octx, c.Session)
	check := managed.Check{Title: title, Prompt: m.Prompt, Last: managed.LastText(last.Text), IdleFor: c.IdleFor, Now: r.now, Zone: m.Zone,
		LastSent: n.sends.LastAt, ProgressDue: m.ProgressDue, Resumed: m.OKStreak == c.StreakKey, LimitOver: n.limitOver, Rounds: rounds,
		Evidence: s.managedEvidence(octx, m, n.sends.LastAt)}
	// A key of its own per check: no check resumes another's conversation.
	key := c.Session
	key.StreakKey += "/managed/" + strconv.FormatInt(m.ID, 10) + "/" + strconv.FormatInt(r.now.UnixNano(), 10)
	raw, err := s.askChiefForNudge(octx, r.chief, nudgeSessionName(r.chief.Name, m.Owner, key), check.Text(fence.NewNonce()))
	if errors.Is(err, errNudgeChiefBusy) {
		s.managedNote.Store(m.ID, managed.NoteBusy)
		return false
	}
	s.managedNote.Delete(m.ID)
	v := managed.Verdict{ID: m.ID, Rev: m.Rev, Streak: c.StreakKey, Now: s.now()}
	if err != nil {
		v.Failed = "The chief's check failed."
		s.logger.Printf("managed sessions: %d: the chief's check: %v", m.ID, err)
	} else if v.Answer, err = managed.ParseAnswer(raw, m.ProgressDue); err != nil {
		v.Failed = "The chief's answer could not be read."
		s.logger.Printf("managed sessions: %d: %v", m.ID, err)
	}
	// The chief may have thought for minutes: the session must still be where it
	// was, in the same idle stretch.
	if s.nudgeStreakNow(octx, managedStreak(m, managed.Place{Host: c.Host, TmuxSession: c.TmuxSession, Window: c.Window}, c.StreakKey)) != nudgeStalled {
		return true
	}
	s.recordManaged(octx, v)
	return true
}

// recordManaged records check v and does what it came to: its owner told of a
// pause, or its prompt queued.
func (s *Server) recordManaged(octx context.Context, v managed.Verdict) {
	d, recorded, err := s.ext.Managed.Decide(octx, v)
	if err != nil {
		s.logger.Printf("managed sessions: %d: record: %v", v.ID, err)
		return
	}
	if !recorded {
		return
	}
	s.logger.Printf("managed sessions: %d: round %d: %s (%s)", v.ID, d.Round.ID, d.Round.Decision, d.Round.Outcome)
	if d.Pause != "" {
		s.tellManaged(octx, d.Session)
		return
	}
	if d.Round.Outcome == managed.OutQueued {
		s.queueManaged(octx, d.Session, d.Round)
	}
}

// savedPromptLast reports whether the newest message of msgs is a saved prompt
// muster sent, rather than something its owner wrote.
func savedPromptLast(msgs []chiefnudge.Msg) bool {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return strings.HasPrefix(strings.TrimSpace(msgs[i].Text), managed.PasteLabel)
		}
	}
	return false
}

// managedStreak is m's idle stretch as the nudges' own streak re-read takes it
// (nudgeStreakNow): one rule for "still where it was".
func managedStreak(m managed.Session, at managed.Place, streak string) chiefnudge.Decision {
	return chiefnudge.Decision{Kind: chiefnudge.KindMirror, Key: m.Key, Host: at.Host, TmuxSession: at.TmuxSession, Window: at.Window, StreakKey: streak}
}

// managedEvidence is what muster recorded of m's session since its last prompt.
// A read that fails adds nothing: it is evidence beside the message, never a
// limit.
func (s *Server) managedEvidence(octx context.Context, m managed.Session, since time.Time) managed.Evidence {
	var ev managed.Evidence
	if since.IsZero() {
		return ev
	}
	if s.ext.PRSessions != nil {
		by, err := s.ext.PRSessions.SessionPRs(octx, []string{m.Key}, since)
		if err != nil {
			s.logger.Printf("managed sessions: %d: pull requests: %v", m.ID, err)
		}
		for _, p := range by[m.Key] {
			ev.PRs = append(ev.PRs, p.Repo+"#"+strconv.FormatInt(int64(p.PR), 10))
		}
	}
	if s.ext.Focus != nil {
		page, err := s.ext.Focus.History(octx, focus.MirrorSubject(m.Key), "", 10)
		if err != nil {
			s.logger.Printf("managed sessions: %d: focus: %v", m.ID, err)
		}
		for i := len(page.Entries) - 1; i >= 0; i-- {
			if e := page.Entries[i]; e.CreatedAt.After(since) {
				ev.Focus = append(ev.Focus, e.Title)
			}
		}
	}
	return ev
}

// queueManaged puts round r's prompt on the send queue. Called again for a
// round whose message was never written (a stop between the two): the queue
// holds at most one message per round (sendqueue.ErrRoundQueued).
func (s *Server) queueManaged(octx context.Context, m managed.Session, r managed.Round) {
	pin := sendPin(m.Key)
	if pin == "" && mirror.ValidClaudeSession(m.Key) && mirror.ValidAgentSession(m.Key) {
		// The host checks the conversation again as it types (a Claude window's
		// pin, as a person's queued message has: queuedForSession).
		pin = m.Key
	}
	st := s.ext.Mirror.AgentState(octx, m.Host, m.TmuxSession, m.Window)
	_, err := s.ext.SendQueue.Enqueue(octx, sendqueue.Item{Target: sendqueue.Target{Host: m.Host, Session: m.TmuxSession, Window: m.Window},
		Body: managed.PasteText(m.Prompt), StepUpAt: m.AuthorizedAt, ManagedRoundID: r.ID, AfterSince: st.Pasted, AgentSession: pin})
	switch {
	case errors.Is(err, sendqueue.ErrRoundQueued):
		return // another pass queued it
	case err != nil:
		s.settleManaged(octx, r, managed.OutNotSent, "It could not be queued.", s.now())
		s.logger.Printf("managed sessions: round %d: queue: %v", r.ID, err)
		return
	}
	s.kickSendQueue()
}

// managedQueueReader is the send queue's read of a round's message
// (sendqueue.PGStore.ForManagedRound).
type managedQueueReader interface {
	ForManagedRound(ctx context.Context, round int64) (sendqueue.Item, bool, error)
}

// settleManaged records what became of round r at at, and tells its owner when
// that paused it.
func (s *Server) settleManaged(octx context.Context, r managed.Round, outcome, detail string, at time.Time) {
	d, _, err := s.ext.Managed.Settle(octx, r.ID, outcome, detail, at)
	if err != nil {
		s.logger.Printf("managed sessions: round %d: %s: %v", r.ID, outcome, err)
	}
	if d.Pause != "" {
		s.tellManaged(octx, d.Session)
	}
}

// settleManagedRound follows a round whose prompt is on its way.
func (s *Server) settleManagedRound(octx context.Context, r managed.Round) {
	q, ok := s.ext.SendQueue.(managedQueueReader)
	if !ok {
		return
	}
	it, found, err := q.ForManagedRound(octx, r.ID)
	if err != nil {
		s.logger.Printf("managed sessions: round %d: its message: %v", r.ID, err)
		return
	}
	if !found && r.SendQueueID != 0 {
		// 🔴 IT HAD A MESSAGE, AND THE MESSAGE IS GONE: only a finished one is ever
		// deleted, by its owner's hand this soon. Never sent again; paused, as a
		// cancel is.
		s.settleManaged(octx, r, managed.OutCancelled, "Its message was removed from the queue.", s.now())
		return
	}
	if !found {
		// Recorded, and its message never written: muster stopped between the
		// two. Queued now if it still holds; the paste checks everything again.
		m, err := s.ext.Managed.Get(octx, r.ManagedID)
		if err != nil {
			return
		}
		if !managedCurrent(m, r) {
			s.settleManaged(octx, r, managed.OutSuperseded, SendQueueManagedChanged, s.now())
			return
		}
		s.queueManaged(octx, m, r)
		return
	}
	// When it was typed, or refused: the queue's own time, not this pass's.
	at := it.FinishedAt
	switch it.State {
	case sendqueue.Sent:
		s.settleManaged(octx, r, managed.OutSent, "", at)
	case sendqueue.Cancelled:
		outcome := managed.OutCancelled // the owner's no: it pauses (Settle)
		if it.Detail == SendQueueCancelSignOut {
			outcome = managed.OutSuperseded // the next pass pauses it as signed out
		}
		s.settleManaged(octx, r, outcome, it.Detail, at)
	case sendqueue.Failed:
		switch {
		case it.MayHaveDelivered:
			// Counted as sent: it may have been, and is never sent twice.
			s.settleManaged(octx, r, managed.OutSent, it.Detail, at)
		case it.Detail == SendQueueManagedMoved, it.Detail == SendQueueManagedChanged, it.Detail == SendQueueManagedAsked, it.Detail == SendQueueOwnerCutoff:
			s.settleManaged(octx, r, managed.OutSuperseded, it.Detail, at)
		default:
			s.settleManaged(octx, r, managed.OutNotSent, it.Detail, at)
		}
	}
}

// managedCurrent reports whether round r's prompt may still be sent for m: m is
// on, not paused, and unchanged since the round was decided.
func managedCurrent(m managed.Session, r managed.Round) bool {
	return m.ID == r.ManagedID && m.EndedAt.IsZero() && m.Status == managed.Active && m.Rev == r.Rev
}

// Why a managed prompt is not typed (sendQueueManagedGate).
const (
	SendQueueManagedOff     = "Not sent: keeping sessions going is off on this server."
	SendQueueManagedChanged = "Not sent: this session was paused, changed or turned off after the prompt was queued."
	SendQueueManagedMoved   = "Not sent: the session moved on by itself first."
	SendQueueManagedAsked   = "Not sent: the session has a question waiting for you."
	SendQueueManagedUnknown = "Not sent: its record could not be read."
	SendQueueManagedHidden  = "Not sent: the saved prompt holds characters you can't see. Save it again."
)

// sendQueueManagedGate is why managed row it may not be typed now, "" when it
// may: the feature on, the round still waiting on THIS row, its session on, not
// paused and unchanged, no question of the session's open, and the window still
// holding the same conversation in the same idle stretch. A state that cannot be
// read is SendQueueNudgeWait: held, as a nudge is. ctx is the row's owner.
func (s *Server) sendQueueManagedGate(ctx context.Context, it sendqueue.Item) string {
	if !s.managedOn() {
		return SendQueueManagedOff
	}
	r, err := s.ext.Managed.Round(ctx, it.ManagedRoundID)
	if err != nil {
		return SendQueueManagedUnknown
	}
	m, err := s.ext.Managed.Get(ctx, r.ManagedID)
	if err != nil {
		return SendQueueManagedUnknown
	}
	if r.Outcome != managed.OutQueued || (r.SendQueueID != 0 && r.SendQueueID != it.ID) || !managedCurrent(m, r) {
		return SendQueueManagedChanged
	}
	if managed.HasHidden(m.Prompt) {
		return SendQueueManagedHidden
	}
	asked, err := s.openAskers(ctx)
	if err != nil {
		// 🔴 UNKNOWN IS NOT "NO QUESTION": the prompt waits in the queue.
		s.logger.Printf("managed sessions: round %d: open asks: %v", r.ID, err)
		return SendQueueNudgeWait
	}
	if asked["mirror:"+m.Key] {
		return SendQueueManagedAsked
	}
	switch s.nudgeStreakNow(ctx, managedStreak(m, managed.Place{Host: it.Target.Host, TmuxSession: it.Target.Session, Window: it.Target.Window}, r.Streak)) {
	case nudgeStalled:
		return ""
	case nudgeUnknown:
		return SendQueueNudgeWait
	}
	return SendQueueManagedMoved
}

// pauseManaged pauses m for reason and tells its owner.
func (s *Server) pauseManaged(octx context.Context, m managed.Session, reason, line string) {
	paused, err := s.ext.Managed.Pause(octx, m.ID, reason, line)
	if err != nil {
		s.logger.Printf("managed sessions: %d: pause (%s): %v", m.ID, reason, err)
		return
	}
	if !paused {
		return
	}
	m.Status, m.PauseReason, m.PauseLine = managed.Paused, reason, line
	s.tellManaged(octx, m)
}

// tellManaged raises the one notice of m's pause on its owner's Asks list: a
// pointer at the session with nothing to answer, like a nudge's. None for a
// pause the owner made themselves.
func (s *Server) tellManaged(octx context.Context, m managed.Session) {
	s.logger.Printf("managed sessions: %d: paused (%s)", m.ID, m.PauseReason)
	s.dropManagedNotice(octx, m) // of what held it before
	if text := m.PauseNotice(); text != "" {
		s.noticeManaged(octx, m, text)
	}
}

// noticeManaged raises text as m's one notice, and returns its ask (0 when it
// could not be raised).
func (s *Server) noticeManaged(octx context.Context, m managed.Session, text string) int64 {
	if s.ext.Attention == nil {
		return 0
	}
	index := 0
	if _, w, ok := managedWindow(s.ext.Mirror.Hosts(octx), m.Key); ok {
		index = w.Index
	}
	label := noticeLabel(chiefnudge.Session{Kind: chiefnudge.KindMirror, Host: m.Host, TmuxSession: m.TmuxSession, Window: m.Window, Index: index})
	ask, err := s.ext.Attention.Create(octx, attention.New{Asker: attention.Asker{System: true, Label: label}, Question: text, Notice: true})
	if err != nil {
		s.logger.Printf("managed sessions: %d: notice: %v", m.ID, err)
		return 0
	}
	if err := s.ext.Managed.SetNotice(octx, m.ID, ask.ID); err != nil {
		s.logger.Printf("managed sessions: %d: record notice %d: %v", m.ID, ask.ID, err)
	}
	s.askFiled(ask)
	return ask.ID
}

// dropManagedNotice withdraws m's notice: the owner dealt with it.
func (s *Server) dropManagedNotice(ctx context.Context, m managed.Session) {
	if m.NoticeAsk == 0 || s.ext.Attention == nil {
		return
	}
	if _, err := s.cancelAsk(ctx, m.NoticeAsk); err != nil && !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
		s.logger.Printf("managed sessions: %d: withdraw notice %d: %v", m.ID, m.NoticeAsk, err)
	}
	if err := s.ext.Managed.SetNotice(ctx, m.ID, 0); err != nil {
		s.logger.Printf("managed sessions: %d: %v", m.ID, err)
	}
}

// managedNotices is the sessions behind those of asks that are managed
// sessions' notices, in the shape a notice is joined to its session by
// (noticeItem reads only which session it is).
func (s *Server) managedNotices(ctx context.Context, asks []int64) (map[int64]chiefnudge.Decision, error) {
	out := map[int64]chiefnudge.Decision{}
	if s.ext.Managed == nil {
		return out, nil
	}
	list, err := s.ext.Managed.ByNotices(ctx, asks)
	if err != nil {
		return nil, err
	}
	for id, m := range list {
		d := managedStreak(m, managed.Place{Host: m.Host, TmuxSession: m.TmuxSession, Window: m.Window}, "")
		d.Owner, d.AskID = m.Owner, id
		d.Title, _ = s.nudgeTitle(ctx, chiefnudge.Session{Kind: chiefnudge.KindMirror, Key: m.Key})
		out[id] = d
	}
	return out, nil
}
