package api

import (
	"context"
	"errors"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"html"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE EPISODE PUSH (docs/design/session-state.md, "Who decides what" and
// "Push"). OFF unless MUSTER_SESSION_STATE=1: with it off every push below is
// today's (the waiting diff's, the chief's notice).
//
// ONE PUSH PER EPISODE — one stop of one session — whatever the stop does in
// between (a permission prompt let through, then a stall): its waiting push
// and any later push collapse into it (a stall the classifier judged is not
// pushed: below). It is CLAIMED on the episode's pushed_at
// (sessionstate.Store.ClaimPush), so the waiting hook, the state pass and two
// replicas can never both send it, and it survives a restart: an open episode
// that pushed never pushes again, and one that never pushed is pushed by the
// next pass. Its notification is closed the moment the episode ends
// (endEpisode), and a pass clears any ended episode whose push is still shown
// (the backstop: a stop that ended while muster was down is closed too). The
// clear is claimed on cleared_at (MarkCleared), so it too is sent once.
//
// A STOP BACK FROM 'gone' ON THE SAME STREAK IS NOT PUSHED AGAIN: its new
// episode opens already carrying the ended one's pushed_at, and the chief's
// decision on it (streakDecision), and its withdrawn notification is shown
// again silently (reshowEpisode) — sessionstate.resumedReasons says why; a
// backstop since an episode ends gone only after episodeGoneMisses missing
// passes (session_state.go).
//
// WHEN IT PUSHES (episodeVerdict):
//   - a WAITING window — 🔴 WHATEVER IT WAITS ON: a prompt muster cannot
//     answer, and an answerable ask too (a held AskUserQuestion, an opencode
//     question or permission request; operator decision
//     after #463, "every prompt's push waits 60 s"): once it has waited out
//     its GRACE (EpisodeWaitingGrace, 60 s), unless its episode ended first.
//     An answerable ask's CARD is on the Asks list at once; only the phone
//     waits, and its push, when sent, is the ask's own full text
//     (episodeNotification). A window session state cannot key keeps the
//     waiting diff's push (attention.go), held by the SAME grace
//     (insideGrace) — one rule. The hub's change hook (attentionMirrorChanged) opens the
//     episode and HOLDS it (verdictHold: nothing is written, the row is a
//     plain waiting row); the first 30 s pass after the grace pushes it —
//     normally 60..90 s after the window started waiting, one pass more for
//     a stop the pass opened, longer under the repush floor. 🔴 THE HOLD
//     DELAYS, IT NEVER SILENCES: the pass pushes a held wait whose state it
//     cannot read (the host lists it waiting, AgentState Unknown) and one
//     whose host dropped mid-hold, once this process has known the host
//     offline for the grace too (session_state.go, heldWaitFacts,
//     hostUnreads). 🔴 A PROMPT
//     THE OWNER ANSWERS AT THE TERMINAL INSIDE THE GRACE NEVER BUZZES: the
//     pass ends that episode (owner) and an ended episode is never pushed.
//     Measured on a live fleet, nearly every waiting window was answered at
//     the terminal within a minute. The hold is recomputed from the episode's
//     opened_at on every pass, not kept in a timer: a restart mid-hold loses
//     nothing, and the claim below still sends it once. Never through the
//     chief.
//   - 🔴 A stop the stall classifier JUDGED STALLED (a successful verdict of
//     "asks nothing": stallMarkOnly) IS NOT PUSHED (operator decision: a stall
//     is often not actionable, and a notification for every one was noise),
//     unless the chief judged it "notify" (chiefNotified), which still pushes.
//     It stays an episode — its row on the Asks page, and a "Stalled" mark on
//     its row in the sidebar's Agents list (nav_stalled.go) — and the rules
//     below still decide whether it is quiet (a sent nudge, a leave, the
//     owner spoke last) or held; only the push they would end in is dropped
//     (verdictStalled). 🔴 A STOP NO CLASSIFIER JUDGED — none configured, a
//     failed call, a streak not classified yet — counts as asked and pushes
//     exactly as below: a failure never quiets a stop. A stop that NEEDS
//     YOU — a window waiting on a prompt, or an idle stop the classifier read
//     as asking (needs_you) — pushes exactly as below, and a judged stall
//     that later becomes one is pushed then (its pushed_at is still empty).
//   - an IDLE stop, when the owner's chief judges stops (the feature on, the
//     owner live, a chief): on the chief's decision for the stop's streak —
//     a SENT nudge never pushes; a "leave" quiets the stop only when the
//     session asked nothing; a queued nudge holds the push until it is sent,
//     and a nudge that failed, was cancelled, capped or moved on pushes;
//     anything else pushes — a notify, every failure, and any SHADOW
//     decision (a needs-you nudge off its own live list included). No
//     decision within episodeChiefWait pushes; a later streak of a stop the
//     chief already judged (one decision per episode) is such a stop.
//   - an IDLE stop with no chief judging it (the feature off, the owner in
//     shadow mode, no chief): at once. 🔴 SHADOW MODE NEVER QUIETS A STOP.
//   - an agent conversation whose newest message is the OWNER's, with no
//     classifier: a quiet row, never a push (coordinator default N5 — the
//     owner spoke last).
//
// 🔴 NO SESSION TEXT — EXCEPT A STOP WAITING ON AN ANSWERABLE ASK, whose push
// is that ask's own notification, its question in full (episodeAsk; the
// operator's earlier "Full text always" decision for asks, which an
// answerable ask kept when its push moved here). Every other episode's
// notification names the session the way every
// attention surface names a mirrored window (sessionKeyWhere, mirror.Where:
// the host's label for it — a codename from the host's labels file, never
// anything the session wrote — then its tmux session and window INDEX and its
// host; or the agent) and says its state and how long — never a tool, a
// command, a focus title or anything the session said (episodeNotification).
// The label is what the waiting push named before episodes replaced it
// ("Waiting: mango:1 · tmux main:1 @ ws"); without it the push named only the
// raw tmux session, which the operator could not place.
// ---------------------------------------------------------------------------

// episodeRepushFloor: a session whose previous episode pushed within this long
// of this one opening is not pushed again for it (today's attentionRepushAfter,
// one rule).
const episodeRepushFloor = attentionRepushAfter

// episodeChiefWait bounds how long an idle stop's push waits for the chief's
// decision on it: past it, the stop is pushed (a chief that never judged it —
// out of budget, refused, or the stop excluded from its sweep — never quiets
// it).
const episodeChiefWait = 6 * time.Minute

// episodeNudgeHold bounds how long a queued nudge holds its stop's push: a
// nudge not sent by then is treated as failed, and the stop pushed.
const episodeNudgeHold = 10 * time.Minute

// EpisodeWaitingGrace is how long a waiting window's push is held: a prompt
// answered at the terminal inside it is never pushed. Not configurable — on a
// live fleet 165 of 169 owner-answered waiting windows were answered inside
// 60 s. Server.waitingGrace holds it (New); a test may set that field.
const EpisodeWaitingGrace = time.Minute

// insideGrace reports whether a wait that has lasted waited is still inside
// grace (0: no grace), so its push is held. 🔴 THE ONE HOLD RULE for every
// waiting window's push — the episode's (episodeVerdict, timed from its
// opening) and the waiting diff's for a window session state cannot key
// (attention.go, timed from the item's own Since) — so the two paths cannot
// disagree about how long a prompt waits before the phone buzzes.
func insideGrace(waited, grace time.Duration) bool {
	return grace > 0 && waited < grace
}

// episodeKeyPrefix is an episode's attention key prefix: its notification tag
// (attentionTag) and its tap route's key (attentionOpenURL).
const episodeKeyPrefix = "episode-"

// episodeKey is episode id's attention key.
func episodeKey(id int64) string { return episodeKeyPrefix + strconv.FormatInt(id, 10) }

// episodeKeyID is the episode id of an attention key, 0 when it is not one.
func episodeKeyID(key string) int64 {
	rest, ok := strings.CutPrefix(key, episodeKeyPrefix)
	if !ok || !episodeIDPattern.MatchString(rest) {
		return 0
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

var episodeIDPattern = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

// episodeFacts is what episodeVerdict reads about one open, unpushed episode.
type episodeFacts struct {
	// Waiting: the session waits on a prompt muster cannot answer.
	Waiting bool
	// Stalled: the stop's state now is sessionstate.StateStalled (idle, and
	// not read as asking the owner anything). With Asked false — the
	// classifier's own verdict — it is a mark-only stall (stallMarkOnly).
	// settleEpisode sets it from the episode's state.
	Stalled bool
	// Asked: the leave rule's input (sessionstate.Asked) — a classifier that
	// failed or never ran counts as asked.
	Asked bool
	// OwnerLast: the owner spoke last, known without a classifier (an agent
	// conversation's newest message is theirs, and no classifier ran).
	OwnerLast bool
	// Managed: the owner asked for this session to be kept going
	// (managed_sessions.go), so its chief's nudges do not judge it. Classified:
	// the stall classifier has been asked about this streak (an error included).
	Managed, Classified bool
	// ChiefJudges: the owner's chief judges idle stops live (the feature on,
	// the owner live, a chief).
	ChiefJudges bool
	// Decided: the chief's decision for the stop's streak, when there is one.
	Decided bool
	D       chiefnudge.Decision
	// OpenFor is how long the episode has been open.
	OpenFor time.Duration
	// Grace is how long a waiting episode's push is held from its opening
	// (Server.waitingGrace, EpisodeWaitingGrace; 0 for none). settleEpisode
	// sets it.
	Grace time.Duration
	// Now is the time of the observation (for a queued nudge's hold).
	Now time.Time
}

// The verdicts.
const (
	verdictPush = "push"
	verdictHold = "hold" // not now: a later pass decides
	// verdictStalled: the stop would be pushed, but it is a mark-only stall
	// (stallMarkOnly), which is not pushed (the file's header). Nothing is
	// written: the episode stays open and unpushed, so a later pass that
	// finds it needing the owner (waiting, or read as asking) still pushes it.
	verdictStalled = "stalled"
)

// stallMarkOnly is THE ONE RULE for a stop that is marked "Stalled" in the
// agent list instead of pushed: an idle stop (not waiting) whose state is
// stalled AND that the stall classifier actually judged as asking nothing
// (asked false: a successful verdict). 🔴 A FAILURE NEVER QUIETS A STOP: with
// no classifier (the chief's nudges off, no chief, no key: jevNotConfigured),
// a classifier that failed, or a streak not classified yet, the stop counts
// as asked (sessionstate.Asked) and is pushed exactly as before stalls were
// marked. episodeVerdict reads it over a pass's facts; the sidebar's mark
// (episodeMarkedStalled) over the stored episode, with "asked" read as this
// rule reads it (episodeAsked: a streak not classified yet counts as asked,
// whatever the previous streak's answer was) — one predicate over the same
// inputs, so the list never marks a stop the push rule would push.
func stallMarkOnly(stalled, waiting, asked bool) bool {
	return stalled && !waiting && !asked
}

// chiefNotified reports whether f's stop carries the chief's notify decision
// (chiefnudge.OutcomeNotified, recorded in either mode): the chief judged the
// stop worth the owner's attention, so even a mark-only stall is pushed
// (operator decision). 🔴 ONLY WHERE THE CHIEF JUDGES THE OWNER LIVE: a
// decision is read (settleEpisode) only when f.ChiefJudges — the owner on the
// chief's live-nudge list — so for an owner the chief only shadows there is
// no decision here and a notify pushes nothing: a shadow chief changes no
// outcome.
func chiefNotified(f episodeFacts) bool {
	return f.Decided && f.D.Outcome == chiefnudge.OutcomeNotified
}

// episodeVerdict is what one open, unpushed episode does now: verdictPush,
// verdictHold, verdictStalled, or a sessionstate.Quiet* reason (a quiet row,
// no push).
//
// 🔴 A JUDGED STALL IS NOT PUSHED: a stop the classifier judged stalled
// (stallMarkOnly) whose rules below end in verdictPush is verdictStalled
// instead — unless the chief judged it "notify" (chiefNotified), which still
// pushes. Its quiet reasons and holds are unchanged, so its Asks row still
// says why.
//
// 🔴 A FAILURE NEVER QUIETS A STOP: only a sent nudge, a "leave" on a stop
// that asked nothing, and the owner having spoken last are quiet; everything
// unknown pushes, at once or after its bound. A waiting window inside its
// grace is HELD (verdictHold), never quiet: the first pass after the grace
// pushes it, unless it ended first.
func episodeVerdict(f episodeFacts) string {
	v := episodePushVerdict(f)
	if v == verdictPush && stallMarkOnly(f.Stalled, f.Waiting, f.Asked) && !chiefNotified(f) {
		return verdictStalled
	}
	return v
}

// episodePushVerdict is episodeVerdict before its stall rule: what the stop
// would do if every stop that needs a push were pushed.
func episodePushVerdict(f episodeFacts) string {
	switch {
	case f.Waiting:
		if insideGrace(f.OpenFor, f.Grace) {
			return verdictHold
		}
		return verdictPush
	case f.OwnerLast:
		return sessionstate.QuietOwnerLast
	case f.Managed && !f.Asked:
		// Its ordinary stop between rounds. One the classifier read as asking,
		// or could not judge, goes on below and pushes as any session's does.
		return sessionstate.QuietManaged
	case f.Managed && !f.Classified && f.OpenFor < episodeChiefWait:
		return verdictHold // not read yet: a later pass tells the two apart
	case !f.ChiefJudges:
		return verdictPush
	case !f.Decided:
		if f.OpenFor < episodeChiefWait {
			return verdictHold
		}
		return verdictPush
	case f.D.Mode != chiefnudge.ModeLive:
		return verdictPush // shadow mode never quiets a stop
	}
	switch f.D.Outcome {
	case chiefnudge.OutcomeSent:
		return sessionstate.QuietNudged
	case chiefnudge.OutcomeQueued:
		if f.Now.Sub(f.D.DecidedAt) < episodeNudgeHold {
			return verdictHold
		}
		return verdictPush
	case chiefnudge.OutcomeLeft:
		if f.Asked {
			return verdictPush // "Push it anyway" (operator decision 12)
		}
		return sessionstate.QuietLeft
	}
	return verdictPush
}

// streakDecisionReader is the nudge store's read of a streak's decision
// (chiefnudge.PG.ForStreak); a store without it decides nothing.
type streakDecisionReader interface {
	ForStreak(ctx context.Context, kind, key, streak string) (chiefnudge.Decision, bool, error)
}

// episodeChiefJudges reports whether octx's owner's chief judges idle stops
// live: the feature on, the owner live, a chief — and no Session minder
// minding the owner's stops (sessionMinderOf): the chief's sweep skips such an
// owner, so a stop's push must not wait episodeChiefWait for a decision that
// never comes. It pushes as with no chief judging.
func (s *Server) episodeChiefJudges(octx context.Context, owner int64) bool {
	if !s.chiefNudgesOn() || !s.chiefNudgeLive(owner) {
		return false
	}
	if s.stopJudgeOf(octx, owner) != judgeChief {
		return false
	}
	_, err := s.chiefAgent(octx)
	return err == nil
}

// streakDecision is the chief's decision for ep's streak, if any. A failed
// read is no decision (the stop then pushes after episodeChiefWait). 🔴 A
// DECISION TAKEN IN ANOTHER EPISODE IS NOT THIS STOP'S — EXCEPT THE SAME STOP
// RESUMED: an episode opened after its session's latest one ended 'gone' on
// the same streak links that stop's first episode (Episode.ResumedFrom, set
// by PG.Open under sessionstate.resumedReasons), and a chief's decision taken
// in ANY episode of that stop — its first, or one resumed in between (audit
// round 1 🟡2) — holds here, as its push does: one stop, one chain root
// (episodeRoot) on both sides. Any other episode's decision (a stop the owner
// handled, one that ended worked or owner) does not, and nor does one whose
// episode cannot be read (the stop then pushes: never a silence).
func (s *Server) streakDecision(octx context.Context, ep sessionstate.Episode) (chiefnudge.Decision, bool) {
	r, ok := s.ext.ChiefNudges.(streakDecisionReader)
	if !ok || s.ext.ChiefNudges == nil || ep.StreakKey == "" {
		return chiefnudge.Decision{}, false
	}
	d, found, err := r.ForStreak(octx, ep.Kind, ep.Key, ep.StreakKey)
	if err != nil {
		s.logger.Printf("session state: episode %d: the chief's decision: %v", ep.ID, err)
		return chiefnudge.Decision{}, false
	}
	if found && d.EpisodeID != 0 && d.EpisodeID != ep.ID {
		de, ok, err := s.ext.Episodes.Get(octx, d.EpisodeID)
		if err != nil {
			s.logger.Printf("session state: episode %d: the decision's episode %d: %v", ep.ID, d.EpisodeID, err)
		}
		if err != nil || !ok || episodeRoot(de) != episodeRoot(ep) {
			return chiefnudge.Decision{}, false
		}
	}
	return d, found
}

// episodeRoot is the first episode of ep's stop: the one it resumed
// (ResumedFrom), else ep itself — PG.Open's coalesce(resumed_from, id).
func episodeRoot(ep sessionstate.Episode) int64 {
	if ep.ResumedFrom != 0 {
		return ep.ResumedFrom
	}
	return ep.ID
}

// settleEpisode is one open episode's push, for the state pass and the waiting
// hook: f's verdict pushes it, holds it, or records why it is quiet. idle is the session's idle
// time, for the notification; hosts the owner's windows as the pass read them
// (episodeNotification).
func (s *Server) settleEpisode(octx context.Context, ep sessionstate.Episode, f episodeFacts, idle time.Duration, hosts []mirror.HostView) {
	if !ep.Open() || !ep.PushedAt.IsZero() {
		return
	}
	f.Grace = s.waitingGrace
	f.Stalled = ep.State == sessionstate.StateStalled
	if !f.Waiting && f.ChiefJudges && !f.OwnerLast {
		f.D, f.Decided = s.streakDecision(octx, ep)
	}
	switch v := episodeVerdict(f); v {
	case verdictHold, verdictStalled:
	case verdictPush:
		s.pushEpisode(octx, ep, idle, hosts)
	default:
		if ep.Quiet != v {
			if err := s.ext.Episodes.SetQuiet(octx, ep.ID, v); err != nil {
				s.logger.Printf("session state: episode %d: quiet: %v", ep.ID, err)
			}
		}
	}
}

// pushEpisode claims and sends ep's one push. 🔴 THE REPUSH FLOOR DELAYS, IT
// NEVER SUPPRESSES: while its session's previous episode pushed less than
// episodeRepushFloor ago, ep is held (quiet repush_floor, drawn as such), and
// a later pass pushes it once the floor has passed — if it is still open. A
// stop is never left silent by the floor. hosts is the owner's windows as the
// caller read them, nil for none read (episodeNotification).
func (s *Server) pushEpisode(octx context.Context, ep sessionstate.Episode, idle time.Duration, hosts []mirror.HostView) {
	prev, err := s.ext.Episodes.PreviousPush(octx, ep.Kind, ep.Key, ep.Seq)
	if err != nil {
		s.logger.Printf("session state: episode %d: previous push: %v", ep.ID, err)
	} else if !prev.IsZero() && s.now().Sub(prev) < episodeRepushFloor {
		if err := s.ext.Episodes.SetQuiet(octx, ep.ID, sessionstate.QuietRepushFloor); err != nil {
			s.logger.Printf("session state: episode %d: quiet: %v", ep.ID, err)
		}
		return
	}
	claimed, err := s.ext.Episodes.ClaimPush(octx, ep.ID, s.now())
	if err != nil {
		s.logger.Printf("session state: episode %d: claim the push: %v", ep.ID, err)
		return
	}
	if !claimed {
		return // pushed already — by the hook, another pass or a replica
	}
	s.goNotify(ep.Owner, push.EventAttention, s.episodeNotification(octx, ep, idle, hosts), nil)
	s.attentionChanged(ep.Owner, episodeKey(ep.ID))
}

// reshowEpisode puts back, QUIETLY, the notification of a stop that came back
// from 'gone' already pushed: PG.Open just opened ep carrying the ended
// episode's pushed_at (sessionstate.resumedReasons), and that episode's
// notification was withdrawn when it ended. The operator's rule is that a
// stop's notification stays up through a blip, so it is shown again — under
// ep's OWN tag and tap route (the old tag was closed; ep's is the one its own
// end will withdraw) and SILENT (push.Payload.Silent: no sound, no vibration;
// sent only to devices that honour it). It is no new push: nothing is
// claimed, pushed_at stays the first push's time, so the repush floor and the
// one-push-per-stop claim are untouched. Called only by the one process whose
// Open claimed ep, so it is shown once.
func (s *Server) reshowEpisode(octx context.Context, ep sessionstate.Episode, idle time.Duration, hosts []mirror.HostView) {
	if ep.ResumedFrom == 0 || ep.PushedAt.IsZero() {
		return
	}
	n := s.episodeNotification(octx, ep, idle, hosts)
	n.Silent = true
	// Its withdrawal must not overtake it either (clearHoldFrom).
	s.clearRetry.reshow(ep.ID, s.now())
	s.goNotify(ep.Owner, push.EventAttention, n, nil)
	s.attentionChanged(ep.Owner, episodeKey(ep.ID))
}

// episodeNotification is ep's notification: WHO and WHERE in the title, the
// state and how long in the body — 🔴 NO SESSION TEXT (the file's header,
// and its one exception below).
// hosts is the owner's windows as the caller already read them (the state
// pass's one read, the hub hook's); nil reads them once here (episodeHosts).
//
// 🔴 EXCEPT A STOP WAITING ON AN ANSWERABLE ASK NOW (episodeAsk): its push is
// the ask's own notification (attentionNotification — its question in full,
// the operator's "Full text always" for asks), sent under the episode's tag
// and tap route, so the one push per stop, its claim and its clear stay the
// episode's. Until the follow-up to #463 that notification was sent at once by the
// waiting diff; it now waits the grace like every prompt's.
func (s *Server) episodeNotification(octx context.Context, ep sessionstate.Episode, idle time.Duration, hosts []mirror.HostView) RouterNotification {
	key := episodeKey(ep.ID)
	if hosts == nil {
		hosts = s.episodeHosts(octx, ep)
	}
	if it, ok := s.episodeAsk(octx, ep, hosts); ok {
		n := attentionNotification(it, false)
		n.ID, n.Tag, n.Data = key, attentionTag(key), map[string]string{"url": attentionOpenURL(key)}
		return n
	}
	who, keep, human, at := s.episodeWho(octx, ep, hosts)
	verb := " is stalled"
	if ep.State == sessionstate.StateNeedsYou {
		verb = " needs you"
	}
	n := RouterNotification{Type: attentionNotificationType, ID: key, Title: who + verb, Body: episodeBody(ep.State, idle),
		Tag: attentionTag(key), Data: map[string]string{"url": attentionOpenURL(key)}, TitleKeep: keep, pushKind: push.KindSession}
	// "Start notification titles with the tmux name": the codename before the
	// HUMAN name, never before notifyName's decorated who (goNotify decides).
	n.CodenameTitle, n.CodenameKeep = codenameTitle(human, verb, at)
	return n
}

// episodeAsk is the answerable ask (answerableItem) mirrored episode ep's
// window waits on now, over hosts: the item whose own notification its push
// carries (episodeNotification). ok is false for an agent's episode, and for
// a window that waits on no answerable ask — or none listed now.
func (s *Server) episodeAsk(octx context.Context, ep sessionstate.Episode, hosts []mirror.HostView) (attentionItem, bool) {
	if ep.Kind != sessionstate.KindMirror || s.ext.Mirror == nil {
		return attentionItem{}, false
	}
	for _, it := range s.waitingSessionsIn(octx, hosts) {
		if !answerableItem(it) {
			continue
		}
		if key, _, _, ok := episodeWindowOf(hosts, it); ok && key == ep.Key {
			return it, true
		}
	}
	return attentionItem{}, false
}

// episodeWho names ep's session, for its push title and its "Stalled /
// waiting" row: for a mirrored window, the window running its conversation
// NOW over hosts, by its session key, as every attention surface names it
// (sessionKeyWhere: "mango:1 · tmux main:1 @ ws", "(host offline)" after it
// when its host has dropped and the hub still lists it — entryWhere; keep,
// its tmux target, kept verbatim by the title rule) — so a window renumbered
// since names its new index. When no window holds the conversation now (a
// /clear or a resume gave the window a new conversation, the host lists no
// key for it), the place stored on the episode, still NAMED BY ITS HOST'S
// LABEL whenever the host gives one (episodePlaceEntry: "mango:1 · tmux
// main:1 @ ws"); only with no label for that session, the bare target
// (mirror.WhereTarget: "tmux main:1 @ ws"). An agent conversation is named by
// its agent.
//
// 🔴 THE LABEL IS NEVER LOST ON THE FALLBACK. As first built the fallback was
// mirror.WhereTarget alone, so a stop whose conversation no window held any
// more was pushed and drawn under its raw tmux session even while its host
// still labelled that session.
//
// A conversation with a human name is called by it — followed by its window's
// tmux address when its owner turned on "Show tmux sessions"
// (notifyName, over the target episodePlace finds: the window holding it now,
// else the stored one).
//
// human is that HUMAN name alone ("" for none) and front the window a host
// lists NOW (episodePlace's listed), for a codename-first push title
// (names.go codenameTitle); the zero front for an agent (no tmux window) and
// for a window no host lists now — the stored index may be stale after a tmux
// renumber, and the front is what the owner jumps to.
func (s *Server) episodeWho(octx context.Context, ep sessionstate.Episode, hosts []mirror.HostView) (who, keep, human string, front mirror.Place) {
	if ep.Kind == sessionstate.KindAgent {
		if s.ext.Agents != nil && ep.AgentID > 0 {
			if a, err := s.ext.Agents.Get(octx, ep.AgentID); err == nil {
				// Its stable name (internal/sessionname), plain already: kept
				// whole by the title rule.
				n := s.agentName(octx, a).Text
				return n, n, "", mirror.Place{}
			}
		}
		return "An agent", "", "", mirror.Place{}
	}
	where, target, at, listed := episodePlace(ep, hosts)
	if listed {
		front = at
	}
	if ep.Host != "" && ep.Key != "" {
		// A conversation with a HUMAN name is called by it; its place is the
		// push's to omit and the Asks page's to show. Looked up by the
		// episode's own key: the entry sessionKeyWhere builds carries no
		// session key of its own (round 1 of #505: the name was never found).
		sub := focus.MirrorSubject(ep.Key)
		if n := (focusIndex{sub: {Subject: sub, Name: s.storedName(octx, sub)}}).humanMirrorName(ep.Key); n != "" {
			// Plain already, and the place is the host's words: kept whole.
			who := notifyName(n, at, s.notifyTmuxOn(octx, ep.Owner))
			return who, who, n, front
		}
	}
	return where, target, "", front
}

// episodePlace is where mirrored episode ep's session is, as episodeWho names
// a session with no human name: the words, and the part the title rule keeps
// verbatim (its tmux target when it has one) — and at, the window as muster
// named it before sessions had names (mirror.SessionView.Place), for
// notifyName; the zero Place when no tmux place is known. listed is true only
// when at is a window a host lists NOW — the one holding the conversation, or
// the stored window itself, still listed with its label — never a place
// rebuilt from what the episode stored (a codename-first front names only a
// window the owner can jump to).
func episodePlace(ep sessionstate.Episode, hosts []mirror.HostView) (where, keep string, at mirror.Place, listed bool) {
	if ep.Host != "" && ep.Key != "" {
		if e, where, keep, ok := sessionKeyWhere(hosts, ep.Host, ep.Key); ok {
			return where, keep, e.Place(), true
		}
	}
	if ep.TmuxSession != "" && ep.Host != "" {
		if e, exact, ok := episodePlaceEntry(hosts, ep); ok {
			return entryWhere(e), e.WhereTarget(), e.Place(), exact
		}
		where := mirror.WhereTarget(ep.Host, ep.TmuxSession, ep.Window, ep.Index)
		return where, where, mirror.SessionView{Host: ep.Host, Session: ep.TmuxSession, Window: ep.Window, Index: ep.Index}.Place(), false
	}
	// No tmux target or no host stored: as much of the place as is known.
	target := ep.TmuxSession + ":" + strconv.Itoa(ep.Index)
	if ep.TmuxSession == "" {
		target = "A session"
	}
	if ep.Host == "" {
		return target, target, mirror.Place{}, false
	}
	return target + " @ " + ep.Host, target, mirror.Place{}, false
}

// episodePlaceEntry is the place stored on ep (its host, tmux session and
// window) as hosts list it NOW, for episodeWho's fallback: the stored window
// itself when its host still lists it with a label (its "<codename>:<index>"
// and its index now), else the stored window under its session's CODENAME
// with no index (sessionCodename: "mango · tmux scratch13:1 @ ws") — an index
// taken from another window's label would name that window, not the stored
// one. ok is false when the host does not list the session, or gives it no
// codename: the caller then names the bare stored target.
//
// 🔴 ONE RULE: the words are entryWhere's over the entry (mirror.Where's label
// rule, the offline mark), never a second spelling of the label.
//
// exact is true only for the stored window itself, listed now: the session's
// codename fallback carries the STORED index, which may be stale, so it is
// never a codename-first front (and its label, without an index, is no
// window's codename).
func episodePlaceEntry(hosts []mirror.HostView, ep sessionstate.Episode) (e mirror.SessionView, exact, ok bool) {
	for _, h := range hosts {
		if h.Host != ep.Host {
			continue
		}
		if ep.Window != "" {
			if e, ok := h.Find(ep.TmuxSession, ep.Window); ok && e.Label != "" {
				return e, true, true
			}
		}
		a, ok := h.Find(ep.TmuxSession, "")
		if !ok {
			return mirror.SessionView{}, false, false
		}
		name, ok := sessionCodename(a)
		if !ok {
			return mirror.SessionView{}, false, false
		}
		e := a
		e.Window, e.Index, e.Label = ep.Window, ep.Index, name
		return e, false, true
	}
	return mirror.SessionView{}, false, false
}

// sessionCodename is the codename in entry e's label, without its index: the
// host labels a window "<codename>:<its index>" (mirrorhost.WireWindows), so
// the codename is the label with ":<e.Index>" cut off. ok is false for no
// label, or one not of that shape — no codename muster can vouch for.
func sessionCodename(e mirror.SessionView) (string, bool) {
	name, ok := strings.CutSuffix(e.Label, ":"+strconv.Itoa(e.Index))
	if !ok || strings.TrimSpace(name) == "" {
		return "", false
	}
	return name, true
}

// episodeHosts is ctx's owner's windows, read once for episodes (episodeWho),
// nil when none of them is a mirrored window or muster mirrors nothing.
func (s *Server) episodeHosts(ctx context.Context, eps ...sessionstate.Episode) []mirror.HostView {
	if s.ext.Mirror == nil {
		return nil
	}
	for _, ep := range eps {
		if ep.Kind == sessionstate.KindMirror {
			return s.ext.Mirror.Hosts(ctx)
		}
	}
	return nil
}

// episodeBody is an episode push's body: its state and idle time.
func episodeBody(state string, idle time.Duration) string {
	label := "Stalled"
	if state == sessionstate.StateNeedsYou {
		label = "Needs you"
	}
	if idle < time.Minute {
		return label + " · just now"
	}
	return label + " · idle " + attentionAge(idle)
}

// clearEpisode closes ended episode ep's notification when it was shown, and
// records that it was. 🔴 ONE WITHDRAWAL PER EPISODE: the clear is claimed
// (sessionstate.PG.MarkCleared) BEFORE the resolved push is sent, and only the
// claimer sends it — endEpisode (the waiting hook, a pass), episodeViewed and
// the pass's clearEndedEpisodes backstop can reach one episode concurrently. A
// failed claim is still sent (and left uncleared, so the backstop retries it):
// a repeated withdrawal of a closed notification, never one left shown. The
// send is goNotify's own goroutine: no lock or transaction is held across it.
//
// 🔴 A WITHDRAWAL MUST NOT OVERTAKE ITS PUSH. goNotify sends every push on its
// own goroutine with no order per tag, and a device closes `resolved`'s tag
// only if it is showing NOW (sw.js keeps no memory of it): a `resolved` that
// lands before the `attention` push it withdraws closes nothing, the push then
// shows, and — cleared_at set — nothing ever withdraws it. So an episode
// pushed less than pushBroadcastTimeout ago (the bound on one goNotify
// fan-out: its push has been sent, or given up, by then) — or re-shown that
// recently (clearHoldFrom) — is NOT cleared here:
// it is left uncleared, its row updated, and its withdrawal is retried the
// moment that much time has passed (clearEpisodeLater) — with a later pass's
// backstop behind it. The check is here, not in endEpisode, because the
// backstop can run a moment after the push too.
func (s *Server) clearEpisode(octx context.Context, ep sessionstate.Episode) {
	if ep.PushedAt.IsZero() || !ep.ClearedAt.IsZero() {
		return
	}
	if wait := pushBroadcastTimeout - s.now().Sub(s.clearHoldFrom(ep)); wait > 0 {
		// A clock skew between muster and the database (opened_at) never holds
		// it longer than one fan-out.
		wait = min(wait, pushBroadcastTimeout)
		s.attentionChanged(ep.Owner, episodeKey(ep.ID)) // its row goes now; its push once the fan-out is done
		s.clearEpisodeLater(octx, ep, wait)
		return
	}
	s.clearRetry.forgetReshow(ep.ID)
	claimed, err := s.ext.Episodes.MarkCleared(octx, ep.ID, s.now())
	if err != nil {
		s.logger.Printf("session state: episode %d: cleared: %v", ep.ID, err)
	} else if !claimed {
		return // cleared already, by whoever claimed it
	}
	s.attentionClear(ep.Owner, episodeKey(ep.ID))
	s.attentionChanged(ep.Owner, episodeKey(ep.ID))
}

// clearEndedEpisodes closes every ended episode of octx's owner whose push is
// still shown: the BACKSTOP behind endEpisode's own clear — a stop that ended
// while muster was down, one whose clear failed, one ended on a read taken
// before it pushed (so endEpisode saw it unpushed), one ended moments after its
// push (clearEpisode holds it for pushBroadcastTimeout), and a repeat ended by
// PG.EndRepeat, which does not go through endEpisode.
func (s *Server) clearEndedEpisodes(octx context.Context, owner int64) {
	eps, err := s.ext.Episodes.Uncleared(octx)
	if err != nil {
		s.logger.Printf("session state: owner %d: uncleared episodes: %v", owner, err)
		return
	}
	for _, ep := range eps {
		s.clearEpisode(octx, ep)
	}
}

// clearHoldFrom is when ended episode ep's notification was last SENT, which
// clearEpisode's hold is measured from: its push (pushed_at) — or, for a stop
// resumed from 'gone' (ResumedFrom), its silent RE-SHOW (reshowEpisode), sent
// when the episode opened, whose pushed_at is still the FIRST push's, minutes
// back. 🔴 MEASURED FROM pushed_at ALONE, A RESUMED STOP ENDED MOMENTS AFTER ITS
// RE-SHOW (the owner typing during that fan-out: episodeStatusMoved) sent its
// `resolved` at once; landing before the re-show, it closed nothing, and the
// re-shown notification stayed up for good (cleared_at set).
//
// Two witnesses of the re-show, the later wins: this process's own stamp
// (clearRetry.reshown, on muster's clock — the process that re-showed it), and
// for any resumed episode its opened_at (the database's clock), which covers a
// re-show sent by another replica or before a restart. No migration: the
// re-show is sent by the call that opened the episode (PG.Open's claimer).
func (s *Server) clearHoldFrom(ep sessionstate.Episode) time.Time {
	from := ep.PushedAt
	if ep.ResumedFrom != 0 && ep.OpenedAt.After(from) {
		from = ep.OpenedAt
	}
	if at, ok := s.clearRetry.reshownAt(ep.ID); ok && at.After(from) {
		from = at
	}
	return from
}

// episodeClearRetries is the re-checks of withdrawals deferred or sent (one
// pending per key: an episode's clearEpisodeLater, and recheckLater's for the
// other withdrawn families — push_order.go), and the re-shows this process
// sent (reshowEpisode) that an episode's hold is measured from. after, when
// set (a test), replaces time.AfterFunc for every one of them.
type episodeClearRetries struct {
	mu      sync.Mutex
	pending map[string]bool
	reshown map[int64]time.Time
	after   func(d time.Duration, f func())
}

// reshow records that episode id's notification was re-shown at at, and
// forgets every re-show older than one fan-out (it holds nothing any more).
func (r *episodeClearRetries) reshow(id int64, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reshown == nil {
		r.reshown = map[int64]time.Time{}
	}
	for k, t := range r.reshown {
		if at.Sub(t) > pushBroadcastTimeout {
			delete(r.reshown, k)
		}
	}
	r.reshown[id] = at
}

// reshownAt is when this process re-showed episode id, if it did.
func (r *episodeClearRetries) reshownAt(id int64) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	at, ok := r.reshown[id]
	return at, ok
}

// forgetReshow drops episode id's re-show (its withdrawal is being sent).
func (r *episodeClearRetries) forgetReshow(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.reshown, id)
}

// clearEpisodeLater runs clearEpisode for ended episode ep again after wait —
// the rest of its push's pushBroadcastTimeout — so a stop ended moments after
// its push is withdrawn about then, not on the pass after (up to
// SessionStateInterval later). 🔴 IDEMPOTENT WITH THE BACKSTOP: the retry is a
// plain clearEpisode, so the MarkCleared claim decides which of it and
// clearEndedEpisodes sends the one `resolved`; one retry per episode is
// pending at a time, and one that fires a moment early schedules itself again.
// It runs with octx's values (its principal: the claim is row-level-secured)
// and is cancelled by the server's shutdown (streams): once muster is shutting
// down it does nothing, and the backstop of the next process withdraws it.
func (s *Server) clearEpisodeLater(octx context.Context, ep sessionstate.Episode, wait time.Duration) {
	s.recheckLater(octx, "episode-"+strconv.FormatInt(ep.ID, 10), wait, func(rctx context.Context) {
		s.clearEpisode(rctx, ep)
	})
}

// recheckLater runs fn once after wait, on octx's values (its principal), not
// its deadline — the caller's context (a pass's, a hook's, a request's) has
// ended by then — and cancelled by the server's shutdown (streams): once muster
// is shutting down it does nothing. One per key is pending at a time: a second
// call while one waits is dropped (the first re-reads the truth when it runs).
// THE one deferred re-check: an episode's withdrawal (clearEpisodeLater) and
// the re-sent withdrawals of push_order.go.
func (s *Server) recheckLater(octx context.Context, key string, wait time.Duration, fn func(rctx context.Context)) {
	r := &s.clearRetry
	r.mu.Lock()
	if r.pending[key] {
		r.mu.Unlock()
		return
	}
	if r.pending == nil {
		r.pending = map[string]bool{}
	}
	r.pending[key] = true
	after := r.after
	r.mu.Unlock()
	if after == nil {
		after = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
	}
	kept := context.WithoutCancel(octx)
	after(wait, func() {
		r.mu.Lock()
		delete(r.pending, key)
		r.mu.Unlock()
		base := s.streams.context()
		if base.Err() != nil {
			return // muster is shutting down
		}
		rctx, cancel := context.WithCancel(kept)
		defer cancel()
		defer context.AfterFunc(base, cancel)()
		fn(rctx)
	})
}

// --- the waiting hook --------------------------------------------------------

// episodeCover is the episode key session state keeps waiting item it under,
// and where it is: ok for a waiting window — 🔴 WHATEVER IT WAITS ON, an
// answerable ask too (operator decision after #463: until then only a plain
// wait was covered, and an answerable ask kept the waiting diff's push, sent
// AT ONCE) — on a host the state pass reads (online, reporting status) whose
// window it lists (stateWindowKey, the stall facts' own rule). 🔴 ONLY A
// COVERED ITEM LEAVES TODAY'S WAITING DIFF: a window session state cannot key
// (an older host that sends no Claude session id, a runtime window naming no
// conversation) keeps the diff's push — held by the same grace
// (insideGrace), never silence.
func episodeCover(hs []mirror.HostView, it attentionItem) (key, runtime string, w mirror.Window, ok bool) {
	return episodeWindowOf(hs, it)
}

// episodeWindowOf is the episode key of the window of waiting item it, and
// the window (episodeCover's rule; episodeHandedOver and episodeAsk read it).
func episodeWindowOf(hs []mirror.HostView, it attentionItem) (key, runtime string, w mirror.Window, ok bool) {
	for _, h := range hs {
		if h.Host != it.card.ref.Host || !h.Online || !h.StatusReport {
			continue
		}
		for _, x := range h.Windows {
			if x.Session == it.card.ref.Session && x.ID == it.card.ref.Window {
				key, runtime = stateWindowKey(x)
				return key, runtime, x, key != ""
			}
		}
	}
	return "", "", mirror.Window{}, false
}

// episodeHandedOver is which of items (today's diff's, after episodeCover took
// the covered windows out) the episode path covered at the last nudge (prev)
// and so must not be pushed as new now: a window that LEFT the cover mid-wait
// (its host stopped reporting status, its window stopped naming its
// conversation), whose stop the episode pushed already. 🔴 EXCEPT ONE WHOSE
// EPISODE IS STILL HELD (open and unpushed — inside its waiting grace): that
// stop was never pushed, so it is the diff's to push (after the same grace,
// insideGrace) — suppressing it would leave it SILENT. A failed read is not
// "pushed": the diff pushes it (a double push, never silence).
//
// 🔴 ITS EPISODE IS LOOKED UP BY THE KEY THE LAST NUDGE SAW (prev), not the
// window's now: a window that left the cover because it LOST its session key
// names no episode any more, and was taken as pushed — a held wait silenced
// (audit round 1 F3). No open episode under it is taken as handed over, as
// before: its stop ended already (the owner viewed it, say).
func (s *Server) episodeHandedOver(octx context.Context, items []attentionItem, prev map[string]coveredWait) map[string]bool {
	out := map[string]bool{}
	for _, it := range items {
		cw, was := prev[it.Key]
		if !was {
			continue
		}
		out[it.Key] = true
		ep, has, err := s.ext.Episodes.OpenFor(octx, sessionstate.KindMirror, cw.key)
		switch {
		case err != nil:
			s.logger.Printf("session state: %s: its episode: %v (pushing it as an ask)", it.Key, err)
			out[it.Key] = false
		case has && ep.PushedAt.IsZero():
			out[it.Key] = false
		}
	}
	return out
}

// episodeWaitsAnswered ends the open waiting episode of each covered window in
// left — a window the last nudge saw waiting that waits on nothing now — whose
// host (online, reporting status) lists it in a known status that is not
// waiting, under the same episode key: its prompt was answered
// (sessionstate.OwnerActed's waiting rule, the pass's own, applied at the
// nudge instead of up to a pass later). Its notification, if it was pushed, is
// withdrawn at once, by endEpisode — not on the next pass, up to 30 s later,
// which kept a prompt answered at the terminal on the phone (5-35 s measured).
// A window not listed, or listed
// with no status, is left to the pass (its gone and unknown-state rules).
func (s *Server) episodeWaitsAnswered(octx context.Context, hs []mirror.HostView, left []coveredWait) {
	for _, cw := range left {
		if !answeredWindow(hs, cw) {
			continue
		}
		ep, has, err := s.ext.Episodes.OpenFor(octx, sessionstate.KindMirror, cw.key)
		if err != nil {
			s.logger.Printf("session state: answered %s: %v", cw.key, err)
			continue
		}
		if has && ep.Waiting {
			s.endEpisode(octx, ep, sessionstate.EndOwner, s.now())
		}
	}
}

// answeredWindow reports whether hs lists covered window cw on an online host
// reporting status, in a known status other than waiting, still under cw's
// episode key.
func answeredWindow(hs []mirror.HostView, cw coveredWait) bool {
	for _, h := range hs {
		if h.Host != cw.host || !h.Online || !h.StatusReport {
			continue
		}
		for _, w := range h.Windows {
			if w.Session != cw.session || w.ID != cw.window {
				continue
			}
			key, _ := stateWindowKey(w)
			return w.Status != "" && w.Status != mirror.StatusWaiting && key == cw.key
		}
	}
	return false
}

// episodeWaitingPushes opens (or finds) the episode of each covered waiting
// window in items (episodeCover) and settles its push as the pass would
// (settleEpisode — one rule): inside its grace (EpisodeWaitingGrace) it is
// HELD — nothing written — for the pass to push once the grace has passed;
// past it, it is pushed here at once. With send false it SEEDS instead: the episode
// is claimed as pushed and nothing is sent — for a window today's path already
// pushed in this stop (it gained its key mid-wait), so the stop is not pushed
// a second time.
func (s *Server) episodeWaitingPushes(octx context.Context, owner int64, items []attentionItem, hs []mirror.HostView, send bool) {
	for _, it := range items {
		key, runtime, w, ok := episodeCover(hs, it)
		if !ok {
			continue
		}
		ep, has, err := s.ext.Episodes.OpenFor(octx, sessionstate.KindMirror, key)
		if err != nil {
			s.logger.Printf("session state: waiting %s: %v", it.Key, err)
			continue
		}
		if !has {
			// Its streak, as the pass keys it (windowStreakKey): a wait the owner
			// already handled (opened the window, say) is not opened again while
			// it is the same wait (sessionstate.Handled).
			streak := windowStreakKey(s.ext.Mirror.AgentState(octx, it.card.ref.Host, w.Session, w.ID))
			opened, claimed, err := s.ext.Episodes.Open(octx, sessionstate.Episode{Kind: sessionstate.KindMirror, Key: key,
				State: sessionstate.StateNeedsYou, Waiting: true, Asked: true, Runtime: runtime,
				Host: it.card.ref.Host, TmuxSession: w.Session, Window: w.ID, Index: w.Index, StreakKey: streak})
			if err != nil {
				s.logger.Printf("session state: waiting %s: open: %v", it.Key, err)
				continue
			}
			if !claimed {
				// Another process opened this stop this instant (it pushes), or
				// the owner already handled this wait.
				continue
			}
			ep = opened
			s.reshowEpisode(octx, ep, 0, hs)
		}
		switch {
		case !ep.PushedAt.IsZero():
		case send:
			ep.State = sessionstate.StateNeedsYou
			s.settleEpisode(octx, ep, heldWaitFacts(ep, s.now()), 0, hs)
		default:
			if _, err := s.ext.Episodes.ClaimPush(octx, ep.ID, s.now()); err != nil {
				s.logger.Printf("session state: waiting %s: seed: %v", it.Key, err)
			}
		}
	}
}

// --- the tap route -----------------------------------------------------------

// episodeOpenTarget is where an episode's notification opens for owner now:
// its session's current window (by session key, so a renumbered window still
// resolves), or its agent's conversation; else its row on the queue page.
func (s *Server) episodeOpenTarget(ctx context.Context, owner, id int64, key string) string {
	if s.ext.Episodes == nil {
		return attentionItemPath(key)
	}
	ep, ok, err := s.ext.Episodes.Get(ctx, id)
	if err != nil && !errors.Is(err, context.Canceled) {
		s.logger.Printf("attention: the tap target of %s: %v (opening the queue instead)", key, err)
	}
	// 🔴 OWNER-SCOPED TWICE: Get reads under row-level security, and the
	// explicit check holds with it rolled back. A TEAM's episode opens for
	// whom its push went to — an operator or a manager of the team
	// (teamEpisodeShown) — on the TEAM's host (#690 round 1, 🟡3).
	team := ok && ep.Owner != owner && teamEpisodeShown(ctx, ep.Owner)
	if err != nil || !ok || (ep.Owner != owner && !team) {
		return attentionItemPath(key)
	}
	if team {
		if ep.Kind == sessionstate.KindMirror && ep.Host != "" {
			if e, ok := sessionKeyEntry(s.teamHostsOf(ctx, ep.Owner), ep.Host, ep.Key); ok {
				return ui.MirrorRef{Owner: ep.Owner, Host: e.Host, Session: e.Session, Window: e.Window}.ViewPath()
			}
		}
		return attentionItemPath(key)
	}
	switch ep.Kind {
	case sessionstate.KindAgent:
		if ep.AgentID > 0 {
			if p := s.askingAgentHref(ctx, owner, ep.AgentID, ep.ChatSessionID); p != "" {
				return p
			}
		}
	case sessionstate.KindMirror:
		if s.ext.Mirror != nil && ep.Host != "" {
			if e, ok := sessionKeyEntry(s.ext.Mirror.Hosts(ctx), ep.Host, ep.Key); ok {
				return ui.MirrorRef{Host: e.Host, Session: e.Session, Window: e.Window}.ViewPath()
			}
		}
	}
	return attentionItemPath(key)
}

// teamEpisodeShown reports whether ctx's principal is shown team's episodes —
// their Attention rows and their tap — on its own door: an operator or a
// manager of team (Principal.TeamScope), exactly whom the episode's push
// reaches (TeamPushTargets). A viewer is not: they get no push, and a
// "Needs you" row is not theirs to act on.
func teamEpisodeShown(ctx context.Context, team int64) bool {
	p, ok := authz.From(ctx)
	if !ok || p.All() || team == p.UserID {
		return false
	}
	role, in := p.TeamScope().RoleIn(team)
	return in && role.AtLeast(authz.TeamOperator)
}

// teamHostsOf is team's hosts among ctx's principal's VisibleHosts: what a
// team episode's row and tap are named and resolved over — never the
// principal's own hosts, which may hold a build-01 of the same name.
func (s *Server) teamHostsOf(ctx context.Context, team int64) []mirror.HostView {
	if s.ext.Mirror == nil {
		return nil
	}
	var out []mirror.HostView
	for _, h := range s.ext.Mirror.VisibleHosts(ctx) {
		if h.Owner == team {
			out = append(out, h)
		}
	}
	return out
}

// --- the Attention section: "Stalled / waiting" -----------------------------

// episodeQuietText is what a quiet row says of why it did not push.
var episodeQuietText = map[string]string{
	sessionstate.QuietLeft:        "quiet: the chief left it, and it asked nothing",
	sessionstate.QuietNudged:      "quiet: the chief's nudge was sent",
	sessionstate.QuietOwnerLast:   "quiet: you spoke last",
	sessionstate.QuietManaged:     "quiet: your chief is keeping it going",
	sessionstate.QuietRepushFloor: "held: the session was pushed under 2 minutes ago",
}

// askListHTML is the Open feed's <li>s, as the page draws them and as its live
// refresh redraws them (askFeedNow).
func (s *Server) askListHTML(ctx context.Context, items []attentionItem, rd asksRead, now time.Time) string {
	out, _ := s.askFeedNow(ctx, items, rd, now)
	return out
}

// askFeedNow is the Open feed (askFeedHTML) and the open count: the
// items (pageAttentionItems) in askGroups' order, the session-state rows in
// the Waiting place (episodeRowsHTML). With a row drawn, the All clear state
// is not — a stalled session is waiting on you. The Answered cards are the
// Answered tab's (answeredAsksNow). rd is the render's one hub read
// (asksRead), items built from it: nothing here reads the hosts again.
//
// The count is NOT the feed's cards: it is THE ONE OPEN COUNT (asksPendingOf,
// asks_count.go) over the same items — the drafts in, the watched team asks
// out — the number every other surface shows.
func (s *Server) askFeedNow(ctx context.Context, items []attentionItem, rd asksRead, now time.Time) (string, int) {
	page, rows, n, waits := s.asksPage(ctx, items, rd, now)
	out, _ := askFeedHTML(page, rows, n, now)
	return out, asksPendingOf(ctx, page, waits)
}

// pageAttentionItems is items as the Asks list draws them: with session state
// on, a plain waiting window session state covers (episodeCover — the hook's
// own rule) is a row of the "Stalled / waiting" section (episodeRowsHTML),
// not a list item too. 🔴 A CARDED ITEM (cardedItem: an answerable ask, or a
// question muster cannot relay, whose card says why) STAYS A LIST ITEM, covered
// or not: its card is where it is answered, or read, at once — only its PUSH
// waits the grace — and the section draws no row for its stop (episodeCarded).
// One session state cannot key stays a list item, as it stays in the diff's
// push. hs is the render's hosts (asksRead), the read items came from.
func (s *Server) pageAttentionItems(items []attentionItem, hs []mirror.HostView) []attentionItem {
	if !s.sessionStateOn() || s.ext.Mirror == nil {
		return items
	}
	out := items[:0:0]
	for _, it := range items {
		if _, _, _, ok := episodeCover(hs, it); !ok || cardedItem(it) {
			out = append(out, it)
		}
	}
	return out
}

// cardedItem reports whether waiting item it is drawn as its own card on the
// Asks list even when session state covers its window (pageAttentionItems): an
// answerable ask (answerableItem), and a question muster cannot relay — an
// opencode question whose card says why it cannot be answered here (audit
// round 1 F5: it was a question card before the follow-up to #463, and lost
// it once it stopped counting as answerable). Its PUSH is not this rule's: an
// unrelayable question's is its episode's text-free one (episodeAsk).
func cardedItem(it attentionItem) bool {
	return answerableItem(it) || it.Kind == attentionKindQuestion
}

// episodeCarded is the episode keys (session keys) of ctx's owner's windows
// that wait on a carded item now (cardedItem): drawn as that item's card on
// the Asks list (pageAttentionItems), so the "Stalled / waiting" section draws
// no second row for the same stop. Over rd, the render's one hub read.
func episodeCarded(rd asksRead) map[string]bool {
	out := map[string]bool{}
	for _, it := range rd.waiting {
		if !cardedItem(it) {
			continue
		}
		if key, _, _, ok := episodeWindowOf(rd.hosts, it); ok {
			out[key] = true
		}
	}
	return out
}

// episodeRowsHTML is the "Stalled / waiting" rows of ctx's owner's Asks list,
// drawn in its Waiting group (askGroupsHTML), and how many: one row per open
// episode, oldest first. A row is ONE link to the session (its tap route,
// attentionOpenURL), its head the session's name, its state and how long, and
// its one line what it waits on — the waiting window's pending call or held
// question, the very text its window's Waiting item would carry
// (waitingSessionsIn: the host's words, cleaned and capped), nothing new read
// from the host — or, for a session waiting on nothing muster can name, no
// line. 🔴 NO ANSWER BOX: a row is looked at, never answered. A quiet row is
// drawn muted and says why it has not pushed. It is part of the list, so the
// list's live refresh (handleAttentionItems) redraws it: an Asks page left
// open shows a window that starts waiting. A stop waiting on an answerable ask
// is that ask's card on the list instead (episodeCarded), not a row. "" with
// session state off, or with no open episode to draw. rd is the render's one
// hub read (asksRead): the carded stops, the lines and the names all come
// from it, so a refresh reads the hosts once, not once per part.
func (s *Server) episodeRowsHTML(ctx context.Context, rd asksRead, now time.Time) (string, int) {
	return s.episodeRowsHTMLExcept(ctx, rd, now, nil)
}

// episodeRowsHTMLExcept is episodeRowsHTML without the reader's own agents
// in approved — agents the Asks page already draws as an approval card
// (asksPage): one blocked agent, one card. The rows are episodeRowsExcept's:
// what the open count counts and the sidebar's Asks tab lists are the same.
func (s *Server) episodeRowsHTMLExcept(ctx context.Context, rd asksRead, now time.Time, approved map[int64]bool) (string, int) {
	rows, err := s.episodeRowsExcept(ctx, rd, approved)
	if err != nil {
		s.logger.Printf("attention: episodes: %v", err)
	}
	return episodeRowsListHTML(rows, err, now), len(rows)
}

// episodeRow is one "Stalled / waiting" row of ctx's owner's Asks list
// (episodeRowsExcept), before it is drawn.
type episodeRow struct {
	// key is its item key (episodeKey): its card's id and its tap route.
	key, state, who string
	// quiet is its quiet reason's key ("" for none: it pushed, or will).
	quiet string
	// wait is what its mirrored window waits on (the waiting item of the same
	// hub read), nil for none muster can name.
	wait   *attentionItem
	opened time.Time
	// ep is the episode itself; own: it is the reader's own (not a team's);
	// reply its mirrored window's reply target (sessionReplyTo), nil for none;
	// act the row's controls (episodeRowActions), drawn on the Asks page.
	ep    sessionstate.Episode
	own   bool
	reply *sessionReply
	act   episodeActions
}

// episodeRowsExcept is the open episodes ctx's owner's Asks list draws as
// "Stalled / waiting" rows, oldest first, without the reader's own agents in
// approved, and the episodes read's error (the rows are then none). Nothing
// with session state off. rd is the render's one hub read (asksRead): the
// carded stops, the lines and the names all come from it.
func (s *Server) episodeRowsExcept(ctx context.Context, rd asksRead, approved map[int64]bool) ([]episodeRow, error) {
	if !s.sessionStateOn() {
		return nil, nil
	}
	eps, err := s.openEpisodes(ctx)
	if err != nil || len(eps) == 0 {
		return nil, err
	}
	// What each mirrored window waits on, by its episode key: the waiting
	// items of the SAME hub read (the hosts episodeWho names them over).
	waits := map[string]attentionItem{}
	own := requestOwner(ctx)
	carded := episodeCarded(rd)
	kept := eps[:0:0]
	for _, ep := range eps {
		// 🔴 A TEAM'S EPISODE (readable at viewer since 0127) is drawn
		// only for whom its push went to (teamEpisodeShown): an
		// operator or a manager, never a viewer (#690 round 1, 🟡3).
		if ep.Owner != own && !teamEpisodeShown(ctx, ep.Owner) {
			continue
		}
		if ep.Owner == own && ep.Kind == sessionstate.KindAgent && approved[ep.AgentID] {
			continue
		}
		if !(ep.Owner == own && ep.Kind == sessionstate.KindMirror && carded[ep.Key]) {
			kept = append(kept, ep)
		}
	}
	eps = kept
	for _, it := range rd.waiting {
		if key, _, _, ok := episodeWindowOf(rd.hosts, it); ok {
			waits[key] = it
		}
	}
	teamHosts := map[int64][]mirror.HostView{}
	rows := make([]episodeRow, 0, len(eps))
	for _, ep := range eps {
		hosts := rd.hosts
		if ep.Owner != own {
			// Named over the TEAM's hosts, read once per team.
			if _, ok := teamHosts[ep.Owner]; !ok {
				teamHosts[ep.Owner] = s.teamHostsOf(ctx, ep.Owner)
			}
			hosts = teamHosts[ep.Owner]
		}
		who := ""
		if !rd.unnamed {
			who, _, _, _ = s.episodeWho(ctx, ep, hosts)
		}
		row := episodeRow{key: episodeKey(ep.ID), state: ep.State, who: who, quiet: ep.Quiet, opened: ep.OpenedAt, ep: ep, own: ep.Owner == own}
		if it, ok := waits[ep.Key]; ok && ep.Owner == own && ep.Kind == sessionstate.KindMirror {
			row.wait = &it
		}
		// The row's controls, for the Asks page's renders only (rd.inline):
		// a count or a badge draws no row, so it builds no form and reads
		// no queue.
		if rd.inline {
			if row.own && ep.Kind == sessionstate.KindMirror {
				row.reply = sessionReplyTo(rd.hosts, ep.Host, ep.TmuxSession, ep.Window)
				s.withQueued(ctx, row.reply)
			}
			row.act = s.episodeRowActions(row)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// episodeRowsListHTML draws rows (episodeRowsExcept) as the Asks list's
// "Stalled / waiting" section: "" with no row and no error.
func episodeRowsListHTML(rows []episodeRow, err error, now time.Time) string {
	if err == nil && len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<ul class="` + ui.AsksFeedPartClass + `" aria-label="Stalled and waiting sessions" data-testid="attention-episodes" data-attention-episodes>
`)
	if err != nil {
		b.WriteString(ui.AsksEmptyHTML(` data-asks-empty="episodes-error" data-attention-episodes-error`, "", "", "The stalled and waiting sessions could not be read.", "") + "\n")
	}
	esc := html.EscapeString
	for _, r := range rows {
		cls := ""
		quiet := ""
		// A quiet reason is only ever held by an unpushed episode (SetQuiet
		// refuses a pushed one, ClaimPush clears it).
		if q, ok := episodeQuietText[r.quiet]; ok {
			cls = ui.AsksQuietCardClass
			quiet = ` · <span data-attention-episode-quiet="` + esc(r.quiet) + `">` + esc(q) + `</span>`
		}
		line := ""
		if r.wait != nil {
			line = attentionWaitLineHTML(*r.wait)
		}
		card := episodeCardHTML(r.key, r.state, r.who, cls, quiet, line, r.opened, now, r.act)
		if r.marked() {
			// Listed, not counted: the feed's script counts the cards too.
			card = strings.Replace(card, ` data-attention-episode `, ` data-attention-episode`+asksUncountedAttr+` `, 1)
		}
		b.WriteString(card)
	}
	b.WriteString("</ul>\n")
	return b.String()
}

// episodeCardHTML is one "Stalled / waiting" row as THE FEED CARD (the design
// review: it was a third card design, a one-link row): its head the state as a
// badge, the session (who) and its age; what it waits on (line); View in
// session in its footer — the way in, through the tap route. extra is a class
// added to the card (a quiet episode's dimming), quiet the sub line's quiet
// reason.
//
// act is the row's controls (episodeRowActions; the zero value for none): its
// reply box under what it waits on, and Stop and Dismiss ending its footer,
// after View in session.
func episodeCardHTML(key, state, who, extra, quiet, line string, opened, now time.Time, act episodeActions) string {
	esc := html.EscapeString
	words, tone := "Stalled", "stalled"
	if state == sessionstate.StateNeedsYou {
		words, tone = "Needs you", "waiting"
	}
	cls := ui.AsksCardClass
	if extra != "" {
		cls += " " + extra
	}
	return `<li id="` + esc(key) + `" class="` + cls + `"` + ui.AsksFixedCardAttrs + ` tabindex="-1" data-attention-episode data-state="` + esc(state) + `">
` + ui.AsksHeadHTML(ui.AsksHead{Badge: ui.AsksKindBadge(tone, words), Who: ui.AsksWhoHTML(
		`<span class="`+ui.AsksTitleClass+`" data-attention-episode-where>`+esc(who)+`</span>`,
		`<span class="sr-only" data-attention-episode-state>`+esc(words)+`</span><time datetime="`+opened.UTC().Format(time.RFC3339)+`">`+esc(attentionAge(now.Sub(opened)))+`</time>`+quiet)}) +
		line + act.reply + `
<div class="` + ui.AsksCardFooterClass + `" data-asks-footer><a href="` + esc(attentionOpenURL(key)) + `" class="` + ui.AsksCardLinkClass + `" data-asks-view-session data-attention-episode-open>` + askViewInSession + `</a>` +
		episodeFooterEnd(act) + `</div>` + act.forms + `</li>
`
}

// episodeFooterEnd is a stalled row's footer's end: Stop and Dismiss, pushed
// to the right; "" for a row with neither.
func episodeFooterEnd(act episodeActions) string {
	if act.stop == "" && act.dismiss == "" {
		return ""
	}
	return `<span class="flex-1"></span>` + act.stop + act.dismiss
}
