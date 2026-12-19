package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S TASK, APPROVED FROM THE PHONE, AND FILED WITHOUT A CHIEF TURN
// (operator decisions on officer tasks; docs/officers-builtin.md "Handing a
// task to the chief", docs/push.md).
//
// THE PROBLEM: an officer's task sat for hours on an approval card its owner
// learned of only through a notification with no buttons, after a chief turn
// that only re-said what the officer had already decided. Two changes take
// the owner out of every step but the decision itself:
//
//  1. PHONE BUTTONS (officer tasks ONLY). The approval card of a task a
//     built-in officer filed (heldDetail.OfficerTask) is pushed with two
//     buttons, "Approve and start" and "Don't start", each the ask's own
//     signed answer (ask_answer, confirmed with the phone's step-up key), and
//     an expanded body naming the task, where it runs, the repository and the
//     brief's first line (officerCardSummary). The answer path takes exactly
//     those two answers from the phone (approvalSurfaceRefusal,
//     phoneAnswerable), and the completing call takes them as a tap
//     (completeHeld, phoneApprovable). Every other approval card — the
//     chief's own, a team's, a session's — still refuses the phone (#546).
//
//  2. THE OFFICER NAMES THE TARGET. officer_task_handoff with a target files
//     the held dispatch and its card DIRECTLY — agent_dispatch as the chief,
//     with muster's own brief (handoffBrief: who handed it off and why; the
//     task's own text reaches the agent through the kickoff rule, as on every
//     start on a task), in no chief turn — and the owner's answer is
//     completed by muster itself
//     (completeHandoffCard, from the answer's delivery): agent_dispatch again,
//     the same arguments rebuilt from the hold, so every guard runs as for the
//     chief's own call — the owner's opt-in, the caps, the officer rule, the
//     single-use hold and its hash.
//
// 🔴 NOTHING STARTS AN OFFICER'S TASK BUT THE OWNER'S ANSWER TO ITS CARD. The
// hand-off files a card; only the owner's "Approve and start" — in the app or
// on the phone — reaches a start, and the start is agent_dispatch's,
// unchanged (officerStartRule under its lock).
//
// 🔴 THE BRIEF IS BOUND. The hold's hash binds the start to the arguments the
// card was filed with, the brief among them. A hand-off card also shows the
// task's title and text, and binds them (handoffCard.TaskHash): an approval of
// a card whose task changed since is refused on every door before it is
// recorded (handoffCardRefusal), and the start is refused if it got that far
// (completeHandoffCard).
// ---------------------------------------------------------------------------

// handoffCard is a hand-off card's part of its hold (heldDetail.Handoff):
// what muster rebuilds the dispatch from when the owner answers.
type handoffCard struct {
	ID      int64  `json:"id"`
	Officer string `json:"officer"`
	TaskID  int64  `json:"task_id"`
	Why     string `json:"why"`
	// Target and Repo are the officer's, as it named them.
	Target string `json:"target"`
	Repo   string `json:"repo,omitempty"`
	// TaskHash is the sha256 of the task's title and text as the card showed
	// them (handoffTaskHash).
	TaskHash string `json:"task_hash"`
}

// handoffOriginKey carries, on the context of the agent_dispatch call muster
// makes for a hand-off, the hand-off it is: set only by fileHandoffCard and
// completeHandoffCard, never from anything a caller sends.
type handoffOriginKey struct{}

func withHandoffOrigin(ctx context.Context, h handoffCard) context.Context {
	return context.WithValue(ctx, handoffOriginKey{}, h)
}

func handoffOriginOf(ctx context.Context) (handoffCard, bool) {
	h, ok := ctx.Value(handoffOriginKey{}).(handoffCard)
	return h, ok && h.ID > 0
}

// handoffTrigger is what a hand-off card's hold records as its trigger.
func handoffTrigger(h handoffCard) string {
	return ui.OfficerSourceName(h.Officer) + "'s hand-off of task #" + strconv.FormatInt(h.TaskID, 10)
}

// handoffRequestKey is the request_key of hand-off id's dispatch.
func handoffRequestKey(id int64) string { return "officer-handoff-" + strconv.FormatInt(id, 10) }

// handoffBrief is the brief muster writes for officer's hand-off of task
// taskID: who handed it off and why it needs an agent. It carries no task
// text — the task's title and text follow it in the agent's first message
// through the kickoff rule (taskKickoffText), as on every start on a task —
// so the brief is muster's words and the officer's one line, both shown whole
// on the card.
func handoffBrief(officer, why string, taskID int64) string {
	return ui.OfficerSourceName(officer) + " filed task #" + strconv.FormatInt(taskID, 10) + " and handed it off for an agent to do: " +
		strings.TrimSpace(why) + "\nDo the task that follows this brief."
}

// handoffTaskHash is the hex sha256 of task n's title and text: what a
// hand-off card shows of the task and binds (handoffCard.TaskHash). It only
// compares; the text is never sent anywhere from here.
func handoffTaskHash(n notes.Note) string {
	sum := sha256.Sum256([]byte(n.Title + "\x00" + n.Body))
	return hex.EncodeToString(sum[:])
}

// phoneApprovable reports whether a card whose hold detail is d may be
// answered from the phone's notification: an APPROVAL card (its first blank
// blankApprove) for a task a built-in officer filed. A repository or clone
// card, and every card on another task, may not.
func phoneApprovable(d heldDetail) bool {
	return d.Approval && d.OfficerTask > 0 && len(d.Blanks) > 0 && d.Blanks[0] == blankApprove
}

// phoneAnswerable reports whether answer, from the phone, may be taken on a
// card whose hold detail is d: phoneApprovable, and exactly one of its two
// buttons — "Approve and start" or "Don't start".
func phoneAnswerable(d heldDetail, answer string) bool {
	a := strings.TrimSpace(answer)
	return phoneApprovable(d) && (a == approveLabel || a == declineLabel)
}

// officerCardLastLineRunes bounds the summary's last line — "Why: " and the
// officer's whole why (builtin.MaxHandoffWhyRunes), or "Brief: " and the
// brief's first line, cut to the same length.
const officerCardLastLineRunes = len("Why: ") + builtin.MaxHandoffWhyRunes

// officerCardSummary is an officer's task's approval card as its
// notification says it, one line each: the task, where it runs, the
// repository, and why the officer handed it off (a hand-off's card) or the
// brief's first line.
//
// 🔴 EVERY LINE FITS THE PHONE'S BODY (push.MaxNativeBody, which cuts the
// END): the last line — the why, the one line the owner may read before
// approving from the phone — is budgeted FIRST, and whole for a hand-off
// (its why is at most builtin.MaxHandoffWhyRunes); the title, where and the
// repository share what is left, the longest cut first (fitShare). At most
// MaxNativeBody runes in all, so at most that many clusters.
func officerCardSummary(r approvalRequest, origin handoffCard, fromHandoff bool) string {
	one := func(v string) string { return strings.Join(strings.Fields(fence.Sanitize(v)), " ") }
	title := r.task.Title
	if title == "" {
		title, _, _ = strings.Cut(strings.TrimSpace(r.task.Body), "\n")
	}
	// The target by its one name (dispatchTargetLabel), and the model beside
	// it as a field of its own: the gateway's name says no model.
	where := dispatchTargetLabel(r.target)
	if m := dispatchModelName(r.model); m != "" {
		where += ", " + m
	}
	if t, ok := parseHostTarget(r.target); ok && t.Host != "" {
		where = t.Host + ", " + spawnRuntimeLabel(t.Runtime)
	}
	repo := r.repo
	if repo == "" {
		repo = "none"
	}
	var last string
	switch {
	case fromHandoff:
		last = "Why: " + one(origin.Why)
	case strings.TrimSpace(r.prompt) != "":
		first, _, _ := strings.Cut(strings.TrimSpace(r.prompt), "\n")
		last = "Brief: " + one(first)
	default:
		last = "Brief: none (the task's text)"
	}
	last = fitRunes(last, officerCardLastLineRunes)
	pre := []string{"Task #" + strconv.FormatInt(r.task.ID, 10) + ": ", "On: ", "Repo: "}
	room := push.MaxNativeBody - utf8.RuneCountInString(last) - len(pre) // a newline after each head line
	for _, p := range pre {
		room -= utf8.RuneCountInString(p)
	}
	vals := fitShare([]string{one(title), one(where), one(repo)}, room)
	lines := make([]string, 0, 4)
	for i, p := range pre {
		lines = append(lines, p+vals[i])
	}
	return strings.Join(append(lines, last), "\n")
}

// fitRunes is s in at most n runes: whole when it fits, else cut with "…".
func fitRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	if n <= 1 {
		return "…"
	}
	return fence.Cut(s, n-1)
}

// fitShare cuts vals to share room runes: the largest per-value cap c with
// every value's min(len, c) summing to at most room, so a short value stays
// whole and the longest is cut first. Each value keeps at least one rune.
func fitShare(vals []string, room int) []string {
	lens := make([]int, len(vals))
	longest := 0
	for i, v := range vals {
		lens[i] = utf8.RuneCountInString(v)
		longest = max(longest, lens[i])
	}
	c := longest
	for ; c > 1; c-- {
		sum := 0
		for _, l := range lens {
			sum += min(l, c)
		}
		if sum <= room {
			break
		}
	}
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = fitRunes(v, c)
	}
	return out
}

// officerCardTitle is an officer's task's card's notification title.
func officerCardTitle(officer string) string {
	return "Start an agent? · " + ui.OfficerSourceName(officer)
}

// dispatchCardFiled notifies an approval card fileHeldDispatch just filed
// with its hold (detail d): an officer's task's card through
// officerCardFiled, every other one as a proposal's (no buttons).
func (s *Server) dispatchCardFiled(_ context.Context, a attention.Ask, d heldDetail) {
	if d.OfficerTask > 0 || d.Handoff != nil {
		s.officerCardFiled(a, d)
		return
	}
	s.proposalCardFiled(a)
}

// officerCardFiled is an officer's task's approval card's
// notification (officerPushDispatchCard: a decision, so it pushes): on a
// person's phone, with its two buttons and its summary (officerCardItem);
// a team's, a repository card or a clone card as a proposal's, with none
// (askPushItem made a team's fit for a phone that may not answer it).
func (s *Server) officerCardFiled(a attention.Ask, d heldDetail) {
	if d.Handoff == nil {
		// The chief raised it in its turn (proposalCardFiled's own step).
		s.noteChiefAsk(a)
	}
	ctx := s.attentionPrincipal(context.Background(), a.Owner)
	it := s.askPushItem(ctx, a)
	it.noActions = true
	if phoneApprovable(d) && !s.ownerIsTeam(ctx, a.Owner) {
		it = officerCardItem(it, d)
	}
	key := attentionAskKey(a.ID)
	if s.officerPushSends(officerPushDispatchCard, a.Owner, attentionTag(key)) {
		s.attentionNotify(a.Owner, it)
	}
	s.attentionChanged(a.Owner, key)
}

// officerCardItem is item it of an officer's task's approval card
// made into its notification: the two buttons alone (optionsOnly), its title
// and its summary.
func officerCardItem(it attentionItem, d heldDetail) attentionItem {
	officer := d.Officer
	if officer == "" && d.Handoff != nil {
		officer = d.Handoff.Officer
	}
	it.Options, it.suggestions = []string{approveLabel, declineLabel}, nil
	it.noActions, it.optionsOnly = false, true
	it.pushTitle, it.pushText = officerCardTitle(officer), d.Summary
	return it
}

// officerCardConfirms is what the phone's step-up prompt shows for a signed
// answer to ask id (the challenge's `confirms`, display only): an officer's
// task's approval card's title and summary, read as ctx's owner; "" for any
// other ask.
func (s *Server) officerCardConfirms(ctx context.Context, target string) string {
	id, err := strconv.ParseInt(target, 10, 64)
	if err != nil || id <= 0 {
		return ""
	}
	d, card, err := s.approvalCardHold(ctx, id)
	if err != nil || !card || !phoneApprovable(d) {
		return ""
	}
	officer := d.Officer
	return officerCardTitle(officer) + "\n" + pushLine(strings.ReplaceAll(d.Summary, "\n", " · "))
}

// The hand-off card's refusals.
const (
	// handoffCardStale: the task changed since its hand-off card was filed.
	handoffCardStale = "the task changed since this card was filed, so the brief it shows is no longer what would start: nothing " +
		"was started. Choose Don't start, then ask your chief to start it if it still needs an agent"
	// handoffCardUnread: the card's task could not be read.
	handoffCardUnread = "this card's task could not be read, so muster cannot show that its brief is current: nothing was started; try again"
)

// handoffCardRefusal is the answer path's check of an approval (answer
// "Approve and start") of hand-off card id, before anything is recorded, on
// every door: the task NOW must be the task the card showed
// (handoffCard.TaskHash), else it is refused and the card stays open. nil for
// any other answer or card.
func (s *Server) handoffCardRefusal(ctx context.Context, id int64, answer string) error {
	if strings.TrimSpace(answer) != approveLabel || s.ext.Notes == nil {
		return nil
	}
	d, card, err := s.approvalCardHold(ctx, id)
	if err != nil || !card || d.Handoff == nil || len(d.Blanks) == 0 || d.Blanks[0] != blankApprove {
		return nil
	}
	n, err := s.ext.Notes.Get(ctx, d.Handoff.TaskID)
	if err != nil {
		return errReleaseRefused(handoffCardUnread)
	}
	if handoffTaskHash(n) != d.Handoff.TaskHash {
		return errReleaseRefused(handoffCardStale)
	}
	return nil
}

// handoffNotStarted is a hand-off card's APPROVED answer that muster could
// not start (why, muster's own words): the hand-off is released
// (builtin.DeleteHandoff, so the officer may hand the task off again — and,
// as every undone hand-off, it no longer counts toward the officer's day), and
// the officer is queued a officers.HandoffNotStartedKind item saying why,
// once per hand-off. Never for "Don't start", which keeps the task's one
// hand-off spent: the owner said no.
func (s *Server) handoffNotStarted(ctx context.Context, a attention.Ask, ho handoffCard, why string) {
	if s.officerStore == nil {
		return
	}
	octx := s.officerPrincipal(context.WithoutCancel(ctx), a.Owner)
	released := true
	if err := s.officerStore.DeleteHandoff(octx, ho.ID); err != nil {
		released = false
		s.logger.Printf("ERROR officers: hand-off %d: release after a refused start: %v", ho.ID, err)
	}
	s.tellHandoffNotStarted(octx, a.Owner, ho.Officer, ho.ID, ho.TaskID, a.ID, why, released)
}

// tellHandoffNotStarted queues officer its officers.HandoffNotStartedKind
// item for hand-off handoffID of task taskID (card: the owner's card, 0 for
// none), once per hand-off: why nothing started, and whether it may hand the
// task off again. octx acts as owner.
func (s *Server) tellHandoffNotStarted(octx context.Context, owner int64, officer string, handoffID, taskID, card int64, why string, released bool) {
	payload, err := json.Marshal(map[string]any{"task_id": taskID, "handoff_id": handoffID, "card": card,
		"reason": why, "can_hand_off_again": released})
	if err != nil {
		return
	}
	if _, _, err := s.officerStore.EnqueueOnce(octx, owner, builtin.NewItem{Officer: officer, Kind: officers.HandoffNotStartedKind,
		SubjectKey: "handoff:" + strconv.FormatInt(handoffID, 10), Payload: payload}, s.officerNow()); err != nil {
		s.logger.Printf("ERROR officers: hand-off %d: tell officer %s nothing started: %v", handoffID, officer, err)
	}
}

// handoffRoutedToOwner is the reason an officer is told when the chief put its
// untargeted hand-off to the owner as a question (releaseRoutedHandoff).
const handoffRoutedToOwner = "your owner's chief put the task to your owner as a question instead of starting an agent, so nothing " +
	"started. You may hand the task off again only by naming a target, which puts your owner an approval card directly; this hand-off " +
	"still counts toward your day"

// releaseRoutedHandoff is task_route_attention's release of an officer's
// untargeted hand-off of task n (builtin.ReleaseRoutedHandoff): the chief put
// the task to its owner as a question instead of starting an agent, so the
// task's hand-off is released for a TARGETED retry only — still counted in
// the officer's day, no refund — and the officer is told so. Nothing
// for any other task. ctx acts as the owner.
func (s *Server) releaseRoutedHandoff(ctx context.Context, n notes.Note) {
	if s.officerStore == nil || !isOfficerTask(n) {
		return
	}
	octx := s.officerPrincipal(context.WithoutCancel(ctx), n.OwnerID)
	h, ok, err := s.officerStore.ReleaseRoutedHandoff(octx, n.ID)
	switch {
	case err != nil:
		s.logger.Printf("ERROR officers: task %d: release its hand-off after the chief routed it to its owner: %v", n.ID, err)
		return
	case !ok:
		return
	}
	s.logger.Printf("officers: hand-off %d of task %d released: the chief put it to its owner as a question", h.ID, n.ID)
	s.tellHandoffNotStarted(octx, h.Owner, h.Officer, h.ID, h.TaskID, 0, handoffRoutedToOwner, true)
}

// handoffOutcome is completeHandoffCard's verdict on a hand-off card's
// answer, as the delivery settles it.
type handoffOutcome struct {
	leave     bool // queued again (detail why): the sweep retries it
	delivered bool
	detail    string
	// refused: an answer other than "Don't start" that muster did not start
	// (detail why), for the hand-off handoff.
	refused bool
	handoff handoffCard
}

// completeHandoffCard is the delivery of the owner's answer to a hand-off
// card a (its asker chief, the agent the card was raised as): handled false
// for any other ask — its answer is the chief's, delivered as a turn.
//
// "Don't start" leaves the task on the board and starts nothing. Any other
// answer is completed as the chief's own completing call would be:
// agent_dispatch, as chief, with the hand-off's arguments rebuilt from the
// hold and the task — the answer's repository or clone for a repository or
// clone card — so completeHeld judges the stored rows exactly as for the
// chief, and the start (or the next card, after "Change repo" or a clone
// still to choose) is agent_dispatch's. A refusal settles the delivery
// unconfirmed, saying why, on the owner's card; and when the owner had
// answered the card, the hand-off is released and its officer told
// (handoffNotStarted).
func (s *Server) completeHandoffCard(ctx context.Context, chief agents.Agent, a attention.Ask) (bool, handoffOutcome) {
	handled, o := s.completeHandoffAnswer(ctx, chief, a)
	if handled && o.refused && a.Status == attention.Answered {
		s.handoffNotStarted(ctx, a, o.handoff, o.detail)
	}
	return handled, o
}

// completeHandoffAnswer is completeHandoffCard's start: its verdict, with
// refused set (and handoff the card's) when muster did not start it.
func (s *Server) completeHandoffAnswer(ctx context.Context, chief agents.Agent, a attention.Ask) (bool, handoffOutcome) {
	st := s.hostDispatches()
	if st == nil || !a.OwnerCard {
		return false, handoffOutcome{}
	}
	h, err := st.CardHoldByAsk(ctx, a.ID)
	if errors.Is(err, plugins.ErrHoldNotFound) {
		return false, handoffOutcome{}
	}
	if err != nil {
		// A dispatch card whose hold cannot be read now: never the chief's
		// turn in its place — queued again.
		s.logger.Printf("officers: hand-off card %d: read its hold: %v", a.ID, err)
		return true, handoffOutcome{leave: true, detail: "the card's dispatch could not be read"}
	}
	var d heldDetail
	if json.Unmarshal(h.Detail, &d) != nil || d.Handoff == nil || len(d.Blanks) == 0 {
		return false, handoffOutcome{}
	}
	ho := *d.Handoff
	i, chose := a.ChosenOption()
	var chosen string
	if chose {
		chosen = d.Options[a.Options[i]]
	}
	if chosen == declineValue {
		s.logger.Printf("officers: hand-off %d: the owner chose Don't start on card %d: task %d stays on the board", ho.ID, a.ID, ho.TaskID)
		return true, handoffOutcome{delivered: true}
	}
	if s.ext.Notes == nil {
		return true, handoffOutcome{detail: "muster could not start it: this server has no task store", refused: true, handoff: ho}
	}
	n, err := s.ext.Notes.Get(ctx, ho.TaskID)
	if err != nil {
		return true, handoffOutcome{detail: "muster could not start it: its task could not be read", refused: true, handoff: ho}
	}
	if handoffTaskHash(n) != ho.TaskHash {
		// Changed after the answer was recorded: the card's task is not this one.
		s.logger.Printf("officers: hand-off %d: card %d answered %q, not started: its task changed since the card was filed", ho.ID, a.ID, a.Answer)
		return true, handoffOutcome{detail: "muster did not start it: " + handoffCardStale, refused: true, handoff: ho}
	}
	in := agentDispatchIn{Target: ho.Target, TaskID: ho.TaskID, Repo: ho.Repo, Prompt: handoffBrief(ho.Officer, ho.Why, ho.TaskID), RequestKey: d.RequestKey}
	switch d.Blanks[0] {
	case blankRepo:
		// The repository the owner picked, or typed (completeHeld judges it).
		switch {
		case chose && strings.HasPrefix(chosen, repoValuePref):
			in.Repo = a.Options[i]
		case !chose:
			in.Repo = strings.TrimSpace(a.Answer)
		}
	case blankClone:
		if chose && strings.HasPrefix(chosen, clonePref) {
			in.Clone = strings.TrimPrefix(chosen, clonePref)
		}
	}
	args, err := json.Marshal(in)
	if err != nil {
		return true, handoffOutcome{detail: "muster could not start it: its arguments could not be built", refused: true, handoff: ho}
	}
	out, _ := s.dispatchTaskRoutingTool(withHandoffOrigin(ctx, ho), chief, agentDispatchTool, string(args))
	if why := dispatchOutError(out); why != "" {
		s.logger.Printf("officers: hand-off %d: card %d answered %q, not started: %s", ho.ID, a.ID, a.Answer, why)
		return true, handoffOutcome{detail: "muster could not start it: " + why, refused: true, handoff: ho}
	}
	s.logger.Printf("officers: hand-off %d: card %d answered %q: %s", ho.ID, a.ID, a.Answer, cutLog(out))
	return true, handoffOutcome{delivered: true}
}

// dispatchOutError is agent_dispatch's refusal in out ("" for a start, a
// replay or a new card).
func dispatchOutError(out string) string {
	var r struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(out), &r) != nil {
		return "an answer muster could not read"
	}
	return r.Error
}

// cutLog is a tool's answer cut for one log line.
func cutLog(s string) string { return fence.Cut(s, 300) }
