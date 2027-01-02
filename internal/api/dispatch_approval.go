package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/github"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// APPROVE BY TAP: agent_dispatch outside a turn the owner typed.
//
// 🔴 WHY IT EXISTS (measured in production). The owner asked the chief, in its
// chat, to start an agent on a host; the chief asked them back with cards and
// they answered on the Attention view. Those answers arrive as turns muster
// delivers (typed_by NULL), so ownerTurnFor refused every call after them and
// the start could never pass — the one tap path (a held card) held a blank
// host or model, never "go ahead". Now a dispatch that needs the owner and is
// NOT in their typed turn files an APPROVAL card instead of being refused: the
// held-dispatch mechanism (fileHeldDispatch / completeHeld, request_key) with
// one more blank, the last one: "approve" — or "repo", when the repository is
// blank or "?" — shown with EVERYTHING that would start.
//
// 🔴 WHAT MAKES A TAP THE OWNER'S, unchanged from the host and model cards:
//   - it is decided from the STORED rows only (the hold, the card's attention
//     ask), never from what the chief says about the answer;
//   - the answer must come through an owner's door — their browser or phone
//     (AnswerSource.OwnerDoor) — never a mirrored session's attention_answer
//     (agentDispatchHeldDoor);
//   - every other argument must be the hold's, byte for byte (held_hash,
//     agentDispatchHeldChanged): the target, the task, the repository unless
//     it was the blank, the base, the model and THE BRIEF;
//   - it is single use: the reservation that starts names the hold, under the
//     owner's reservation lock (plugins.DispatchHold);
//   - a repository the owner picks is checked as connected on the call that
//     completes it, like any other (connectedRepoName).
//
// 🔴 THE BRIEF THE AGENT GETS IS THE BRIEF THE OWNER APPROVED. ownerAnswer
// (task_routing.go) exists so that, without the owner's typed turn, the text
// an agent is told is the OWNER's — the chief writes its brief while reading
// outside text (a plugin message, a task), and that text must not become an
// agent's instructions on the chief's word alone. Its rule made the chief
// replace a detailed brief with the owner's one-line answer. The card keeps
// the rule's intent another way: the chief's brief is shown on the card IN
// FULL (a brief that does not fit the card is refused, never cut), the hash
// binds it, and the agent is told it is a brief its owner approved on a card
// (renderApprovedBrief) — not one they typed.
//
// ⚠ AN UNTYPED TURN CAN NOW PUT A CARD IN FRONT OF THE OWNER (a plugin
// message's turn included). It always could with ask_owner; this card says
// muster could not confirm it was typed in the chat, shows the whole request,
// and starts nothing
// without the tap. The Attention store's per-owner cap bounds how many are
// open.
// ---------------------------------------------------------------------------

// The approval card's blanks (heldDetail.Blanks): always the LAST card, so
// everything it shows is settled.
const (
	blankApprove = "approve"
	blankRepo    = "repo"
)

// The approval card's options and their values.
const (
	approveLabel    = "Approve and start"
	changeRepoLabel = "Change repo"
	declineLabel    = "Don't start"
	approveValue    = "approve"
	changeRepoValue = "change-repo"
	declineValue    = "decline"
	repoValuePref   = "repo:"
	// repoCardMax bounds the repositories a repo card offers (the owner can
	// type any other: owner/name).
	repoCardMax = 8
)

// The approval refusals and notes.
const (
	agentDispatchApproveKey = "a dispatch outside a message your owner typed in your chat needs a request_key: mint one for this " +
		"request and muster asks your owner to approve it on a card; pass the same key when you call again"
	agentDispatchApproveGated = "task %d is gated: a card does not release a gate. Ask your owner to release it, or to tell you " +
		"to start it, typing in your chat"
	agentDispatchApproveTooLong = "your prompt is too long to show your owner whole on an approval card (the card holds %d characters, " +
		"this one needs %d): shorten it, or ask your owner to type the request in your chat"
	agentDispatchHeldDeclined = "your owner declined this dispatch on its card: do not start it"
	agentDispatchHeldInChat   = "your owner answered that card in your chat: their message is a turn they typed, so call " +
		"agent_dispatch in your answer to it with owner_asked: true"
	agentDispatchHeldChoseRepo = "your owner chose the repository %s for this dispatch: call agent_dispatch with repo set to exactly that"
	// agentDispatchHeldPushAction: the stored answer came through the phone's
	// notification action, not a tap on the whole card.
	agentDispatchHeldPushAction = "your owner's answer to that approval card came from a notification, which cannot show the whole " +
		"request, so muster cannot take it as their approval; it starts only from a tap on the card itself"
	// approvalNotOnTheCard: the answer path's refusal of the same (the card
	// stays open): what the owner's phone reads.
	approvalNotOnTheCard = "open this card to approve it: an agent is started only from the whole card, never from a notification"
	// The approval caps (approvalCapRefusal).
	agentDispatchApproveTurnCap = "you already put an approval card in front of your owner in this turn: one per turn. Wait for " +
		"their answer before asking for another start"
	agentDispatchApproveHourCap = "you have put %d approval cards in front of your owner in the last hour, the most allowed: " +
		"ask them in your chat instead, or wait"
	// approvalCardsPerHour bounds the approval cards one owner gets in an hour.
	approvalCardsPerHour = 6
)

// chiefReleaseCardOnly refuses a chief that asks before it acts (session_tap.go) the
// say-so of a typed turn: only the owner's answer on a card starts an agent for it.
const chiefReleaseCardOnly = "your owner answers each start of yours on a card: call agent_dispatch with a request_key and without owner_asked, and muster asks them"

// agentDispatchOfficerTaskKey refuses a dispatch on an officer's task with no
// request_key: it starts only from the owner's approval card.
const agentDispatchOfficerTaskKey = "task %d was filed by an officer: it starts only from your owner's approval card, even in a message your owner typed. " +
	"Call again with a request_key, and muster asks them on the card"

// officerTaskCard reports whether task id, one of a's owner's, is one a
// built-in officer filed (notes.CreatedByOfficer): agent_dispatch on it
// ALWAYS raises the owner's approval card (operator decision B, on #1217) —
// owner_asked and a typed turn never start it, nor does the owner's verbatim
// answer. False for no task, or one a cannot read.
//
// 🔴 IT IS ONLY THE EARLY READ: a read that fails answers false, and the start
// then goes on to its reservation, whose check re-reads the task under the
// lock and applies officerStartRule to THAT read — so a failed early read
// can never let an officer's task start without the card.
func (s *Server) officerTaskCard(ctx context.Context, a agents.Agent, id int64) bool {
	if id <= 0 {
		return false
	}
	n, ok := s.ownersTask(ctx, a, id)
	return ok && isOfficerTask(n)
}

// startCardKeyRefusal is the refusal of a start that needs the owner's card and has no
// request_key to file it under: an officer's task, or such a chief's start.
func startCardKeyRefusal(officerTask bool, id int64) string {
	if officerTask {
		return fmt.Sprintf(agentDispatchOfficerTaskKey, id)
	}
	return chiefReleaseCardOnly
}

// officerStartRule is the officer rule under a start's reservation lock, on
// the task n that check just read: an officer's task starts only from the
// owner's tap on its approval card (byTap). Otherwise it is the card
// (errApprovalNeeded) — or, with no request_key to file one under, refused.
// nil for every other task.
func officerStartRule(n notes.Note, byTap bool, key string) error {
	if !isOfficerTask(n) || byTap {
		return nil
	}
	if notes.IsGated(n.Tags) {
		return errTaskDispatch(fmt.Sprintf(agentDispatchApproveGated, n.ID))
	}
	if key == "" {
		return errTaskDispatch(fmt.Sprintf(agentDispatchOfficerTaskKey, n.ID))
	}
	return errApprovalNeeded
}

// errApprovalNeeded is a reservation check's answer for a request the owner
// must approve on a card: every other check passed, nothing is reserved, and
// the caller files the card. 🔴 THE CARD COMES AFTER THE RESERVATION'S OWN
// FIRST ANSWERS: a request_key that already started replays that start, and a
// task already started answers with it — the reservation decides those before
// its check runs — so a retry of a start that exists never raises a card.
var errApprovalNeeded = errors.New("the owner's approval is needed")

// approvalBlanks is the blanks a dispatch without the owner's typed turn
// holds: t's (nil for a pod target), then the repository's card when it is
// blank, else the approval card.
func approvalBlanks(t *hostTarget, repoBlank bool) []string {
	var out []string
	if t != nil {
		out = t.blanks()
	}
	if repoBlank {
		return append(out, blankRepo)
	}
	return append(out, blankApprove)
}

// isApprovalBlank reports whether blank is an approval card's (the owner's
// say-so for the whole request, not one blank of it).
func isApprovalBlank(blank string) bool {
	return blank == blankApprove || blank == blankRepo || blank == blankClone
}

// repoBlankOf reports whether repo is a blank an approval card can ask for.
func repoBlankOf(repo string) bool {
	r := strings.TrimSpace(repo)
	return r == "" || r == "?"
}

// approvalCard is an approval card's question and options for blank, or the
// refusal.
type approvalCard struct {
	question string
	labels   []string
	values   map[string]string
}

// approvalRequest is what an approval card shows: the request exactly as it
// will start.
type approvalRequest struct {
	target, model, repo, base string
	task                      notes.Note
	onTask                    bool
	prompt                    string
	// trigger is what started the chief's turn (approvalTrigger), said on
	// the card; set by fileHeldDispatch.
	trigger string
	// refile: the repo card a "Change repo" tap opens, or a clone card after
	// another card's tap (heldDetail.Refile).
	refile bool
	// clone is the clone the request starts in, when muster settled one, and
	// decision the host's answer it was settled from (clone_choice.go): the
	// clone card's choices are mirror.ChooseClone's of it, and the hold stores
	// it (heldDetail.CloneDecision) so no later call asks the host again.
	clone    string
	decision cloneDecision
	// typed: a clone card in the owner's typed turn — no approval of the
	// chief's brief, only the clone of a request they typed.
	typed bool
	// handoff is the officer's name when muster files the card for an
	// officer's hand-off that named its target (officer_task_handoff.go): no
	// chief asked for it, the brief is muster's, and the card shows the task's text.
	handoff string
	// again: the card takes the place of one whose task changed (start_as_shown.go).
	again bool
}

// repoChangeable reports whether the request's repository is the chief's to
// pass — so the owner may change it — not one its task names.
func (r approvalRequest) repoChangeable() bool {
	return !r.onTask || strings.TrimSpace(r.task.Repo) == ""
}

// handoffCardBodyRunes bounds the task text an approval card shows
// (taskTextOnCard): the task is on the owner's board whole, and the card binds
// all of it.
const handoffCardBodyRunes = 1500

// approvalQuestionFor is the card's text: the request in full, the brief last
// and whole, and the clone a choice below when cloneBlank (the clone card).
// ok false when it does not fit attention.MaxQuestionRunes (the refusal then
// says by how much): a brief is never cut on the card, because the brief is
// what the agent is told.
func approvalQuestionFor(r approvalRequest, repoBlank, cloneBlank bool) (string, string) {
	one := func(v string) string { return fence.Sanitize(strings.TrimSpace(v)) }
	var b strings.Builder
	switch {
	case r.typed:
		b.WriteString("Which clone should this agent start in? You asked your chief for it in its chat, and the repository has " +
			"several clones on that host, none of them the only one your live sessions work in. Nothing starts until you choose.\n")
	case r.handoff != "":
		b.WriteString("Start this agent? " + one(r.handoff) + " filed this task and handed it off for an agent to do, naming where " +
			"it should run. Nothing starts unless you approve it here.\n")
	default:
		b.WriteString(approvalCardLead + "\n")
	}
	if r.again {
		b.WriteString("The task changed since you were first asked: this shows it as it is now.\n")
	}
	if r.trigger != "" && r.handoff == "" {
		b.WriteString("Your chief asked for this while handling " + r.trigger + ".\n")
	}
	// The branch and model the agent takes from the task are shown as the call's are.
	base, model := r.base, r.model
	if r.onTask {
		base, model = taskStartPlace(r.target, base, model, r.task)
	}
	where := one(r.target)
	if l := dispatchTargetLabel(r.target); l != r.target {
		where = one(l) + " (" + where + ")"
	}
	b.WriteString("On: " + where)
	if m := dispatchModelName(model); m != "" {
		b.WriteString(", model " + one(m))
	}
	b.WriteString("\n")
	switch {
	case repoBlank:
		b.WriteString("Repository: choose it below (or type its owner/name)\n")
	case r.repo != "":
		b.WriteString("Repository: " + one(r.repo) + "\n")
	default:
		b.WriteString("Repository: none\n")
	}
	switch {
	case cloneBlank:
		b.WriteString("Clone: choose it below (the repository has several clones on that host)\n")
	case r.clone != "":
		b.WriteString("Clone: " + one(r.clone) + "\n")
	}
	if base != "" {
		b.WriteString("Base branch: " + one(base) + "\n")
	}
	if r.onTask {
		title := r.task.Title
		if title == "" {
			title, _, _ = strings.Cut(strings.TrimSpace(r.task.Body), "\n")
		}
		b.WriteString("Task: #" + strconv.FormatInt(r.task.ID, 10) + " " + one(fence.Cut(title, 120)) + "\n")
	} else {
		b.WriteString("Task: none\n")
	}
	brief := ""
	switch {
	case strings.TrimSpace(r.prompt) == "":
		brief = "\nBrief: none (the agent is given the task's text)."
	case r.handoff != "":
		brief = "\nmuster's brief — what the agent is told first, exactly as shown; the task follows it:\n" + r.prompt
	default:
		brief = "\nThe chief's brief — what the agent is told, exactly as shown:\n" + r.prompt
	}
	// The task's own text, which the agent is given too: as much as the brief, which is
	// never cut, leaves room for. The card binds all of it (shownStart, handoffCard).
	if r.onTask && !r.typed {
		b.WriteString(taskTextOnCard(r.task.Body, attention.MaxQuestionRunes-utf8.RuneCountInString(b.String())-utf8.RuneCountInString(brief)))
	}
	b.WriteString(brief)
	q := b.String()
	if n := utf8.RuneCountInString(q); n > attention.MaxQuestionRunes {
		return "", fmt.Sprintf(agentDispatchApproveTooLong, attention.MaxQuestionRunes, n)
	}
	return q, ""
}

// approvalCardFor is the card for blank (blankApprove or blankRepo) of request
// r, for chief a starting on host ("" for a pod target).
func (s *Server) approvalCardFor(ctx context.Context, a agents.Agent, blank, host string, r approvalRequest) (approvalCard, string) {
	q, why := approvalQuestionFor(r, blank == blankRepo, blank == blankClone)
	if why != "" {
		return approvalCard{}, why
	}
	c := approvalCard{question: q, values: map[string]string{}}
	if blank == blankClone {
		// The host's own clones, live ones first (mirror.ChooseClone's order).
		_, choices := mirror.ChooseClone(r.decision.List)
		for _, cl := range choices {
			l := cloneLabel(cl)
			c.labels = append(c.labels, l)
			c.values[l] = clonePref + cl.Path
		}
		c.labels = append(c.labels, declineLabel)
		c.values[declineLabel] = declineValue
		return c, ""
	}
	if blank == blankApprove {
		c.labels = []string{approveLabel}
		c.values[approveLabel] = approveValue
		// On a TEAM's card only when the team is lent the GitHub App
		// (MUSTER_TEAMS_ON_GITHUB_APP, slice 4.8; githubAppForOwner, decided
		// by the card's OWNER): the repo card lists repositories through the
		// App, so for any other team a tap could only end in
		// chiefDispatchNoGitHub — fail closed, but a dead button. The repo
		// card is a team dispatch card like the approval card (its hold names
		// it): answered only in a browser, by an operator or above, with a
		// fresh sign-in (teamCardRefusal).
		if owner := agentOwnerID(a); r.repoChangeable() && (!s.ownerIsTeam(ctx, owner) || s.githubAppForOwner(ctx, owner) != nil) {
			// The repo card in this one's place: the connected repositories,
			// ranked, every guard of a picked repository (completeHeld).
			c.labels = append(c.labels, changeRepoLabel)
			c.values[changeRepoLabel] = changeRepoValue
		}
		c.labels = append(c.labels, declineLabel)
		c.values[declineLabel] = declineValue
		return c, ""
	}
	list, err := s.githubRepos(ctx)
	if errors.Is(err, errNoGitHub) {
		return approvalCard{}, chiefDispatchNoGitHub
	}
	if err != nil {
		s.logger.Printf("agent_dispatch: list the owner's repositories for a repo card: %v", err)
		return approvalCard{}, "your owner's repositories could not be listed; try again later"
	}
	ranked := s.rankedRepos(ctx, a, host, list)
	if len(ranked) == 0 {
		return approvalCard{}, chiefDispatchNoGitHub
	}
	for _, full := range ranked {
		c.labels = append(c.labels, full)
		c.values[full] = repoValuePref + strings.ToLower(full)
	}
	c.labels = append(c.labels, declineLabel)
	c.values[declineLabel] = declineValue
	return c, ""
}

// rankedRepos is up to repoCardMax of list's repositories (canonical FullName)
// for a repo card: first the GitHub repository of the session the owner is
// viewing in the chief's chat (chiefAskSubject), then those of the online
// windows on host (the start's host, "" for none) in the list's order, then
// the rest of list in its order. Only connected repositories (list's) appear;
// a window's GitHub repository is its host's word, so it only ORDERS them.
func (s *Server) rankedRepos(ctx context.Context, a agents.Agent, host string, list []github.Repo) []string {
	canonical := map[string]string{}
	for _, r := range list {
		canonical[strings.ToLower(r.FullName)] = r.FullName
	}
	var out []string
	add := func(full string) {
		if full != "" && !slices.Contains(out, full) && len(out) < repoCardMax {
			out = append(out, full)
		}
	}
	if key := s.chiefAskSubject(ctx, a); key != "" {
		if e, ok := s.mirrorFocusEntryFor(ctx, key); ok {
			add(canonical[strings.ToLower(e.GitHubRepo)])
		}
	}
	if host != "" && s.ext.Mirror != nil {
		for _, e := range mirror.Ordered(s.ext.Mirror.Hosts(ctx)) {
			if e.Online && e.Host == host && e.GitHubRepo != "" {
				add(canonical[strings.ToLower(e.GitHubRepo)])
			}
		}
	}
	for _, r := range list {
		add(r.FullName)
	}
	return out
}

// --- where the request came from, and how often -----------------------------

// approvalTriggerRunes cuts an outside name (a sender, a question) on the card.
const approvalTriggerRunes = 80

// approvalTrigger is the chief's running turn (its serial, 0 unknown) and what
// started it, as the approval card says it ("Your chief asked for this while
// handling <trigger>").
//
// 🔴 READ FROM THE TURN ITSELF, NEVER FROM A STORED ROW: currentTurn is the
// door's own chiefusage.Trigger, recorded when the turn began (chatTurn,
// gatewayTurn). A plugin delivery and an attention answer store their row only
// after the turn, so a row read now would be the PREVIOUS turn's. The plugin
// is named by its label (its message's plugin) or the trigger's name, the
// sender as the trigger carries it — outside words, quoted and cut; a
// delivered answer names its ask, which is re-read and must be an ANSWERED
// ask of THIS chief's. Anything else is said plainly, never guessed.
func (s *Server) approvalTrigger(ctx context.Context, chief agents.Agent) (int64, string) {
	r, ok := s.currentTurn(ctx, chief.ID)
	if !ok {
		return 0, "a turn muster could not identify"
	}
	quote := func(v string) string {
		return strconv.Quote(fence.Cut(fence.Sanitize(strings.TrimSpace(v)), approvalTriggerRunes))
	}
	t := r.trigger
	switch t.Kind {
	case chiefusage.TriggerOwnerChat, chiefusage.TriggerView:
		return r.serial, "a message you typed in its chat (which it could not show was yours)"
	case chiefusage.TriggerPlugin, chiefusage.TriggerTaskEvent:
		name := firstNonBlank(t.Plugin, "a plugin")
		var task int64
		if s.ext.Plugins != nil && t.MessageID > 0 {
			if pm, err := s.ext.Plugins.Message(ctx, t.MessageID); err == nil {
				if p, err := s.ext.Plugins.Plugin(ctx, pm.PluginID); err == nil {
					name = firstNonBlank(p.Label, firstNonBlank(p.Name, name))
				}
				if pm.TaskID != nil {
					task = *pm.TaskID
				}
			}
		}
		if t.Kind == chiefusage.TriggerTaskEvent {
			out := "a task event from " + quote(name)
			if task > 0 {
				out += " about task #" + strconv.FormatInt(task, 10)
			}
			return r.serial, out
		}
		if strings.TrimSpace(t.Sender) == "" {
			return r.serial, "a " + quote(name) + " message"
		}
		return r.serial, "a " + quote(name) + " message from " + quote(t.Sender)
	case chiefusage.TriggerAnswer:
		if t.AskID > 0 && s.ext.Attention != nil {
			if a, err := s.ext.Attention.Get(ctx, t.AskID); err == nil && a.Asker.AgentID == chief.ID && a.Status == attention.Answered {
				return r.serial, answerTriggerWords(a, quote)
			}
		}
		return r.serial, "your answer to one of its questions"
	case chiefusage.TriggerSessionQuestion:
		return r.serial, "a question one of your mirrored sessions asked it"
	case chiefusage.TriggerHandBack:
		return r.serial, "work a session handed back to it"
	case chiefusage.TriggerMachine:
		return r.serial, "a message sent to it through muster's API"
	case chiefusage.TriggerKickoff:
		return r.serial, "its first turn"
	}
	return r.serial, approvalTriggerUnknown
}

// approvalCardLead is the chief's approval card's first line.
//
// 🔴 IT SAYS WHAT MUSTER KNOWS, NOT WHAT THE OWNER DID. It used to say "a turn
// you did not type", and the owner had typed it: their message's turn was
// never confirmed (ccd's not_submitted, its 103 never sent), so muster could
// not count it, and the card is raised for any turn it cannot count — a typed
// one it could not confirm included.
const approvalCardLead = "Start this agent? Your chief asked for it in a turn muster could not confirm you typed in its chat, " +
	"so nothing starts unless you approve it here."

// approvalTriggerUnknown is the trigger a turn muster cannot name is said as.
const approvalTriggerUnknown = "a turn muster could not confirm you typed"

// answerTriggerWords is how the card names a turn started by the delivery of
// the owner's answer to ask a, its question quoted by quote. It says WHERE the
// answer came from only when muster knows: the phone's notification (the
// device door). A signed-in browser's answer may have been given on the
// Attention view or on the card in the chief's own chat — both record the
// same door — so it names neither (it used to say "on the Attention view" for
// an answer tapped in the chat).
func answerTriggerWords(a attention.Ask, quote func(string) string) string {
	if a.AnsweredVia.Via == attention.ViaDevice {
		return "your answer from your phone's notification to its question " + quote(a.Question)
	}
	return "your answer to its question " + quote(a.Question)
}

// approvalCapRefusal is "" when the chief may put one more approval card in
// front of its owner in turn (for request key), else why not: at most ONE
// open approval card per chief turn (another request_key's), and at most
// approvalCardsPerHour filed in an hour. A count that cannot be read refuses
// (fail closed).
func (s *Server) approvalCapRefusal(ctx context.Context, turn int64, key string) string {
	st := s.hostDispatches()
	if st == nil {
		return "the approval card could not be raised; try again"
	}
	hour, inTurn, err := st.ApprovalHoldCounts(ctx, time.Hour, turn, key)
	if err != nil {
		s.logger.Printf("agent_dispatch: count approval cards: %v", err)
		return "the approval card could not be raised; try again"
	}
	if inTurn > 0 {
		return agentDispatchApproveTurnCap
	}
	if hour >= approvalCardsPerHour {
		return fmt.Sprintf(agentDispatchApproveHourCap, hour)
	}
	return ""
}

// approvalSurfaceRefusal is why answer to ask id cannot be taken from the
// door it came through, nil when it can (proposalSurfaceRefusal's model,
// #546): an APPROVAL card is answered only on the whole card — the Attention
// view, or the phone's signed-in page — never from the phone's signed
// notification action (the device door), whose lock screen showed a cut
// question. Refused BEFORE anything is recorded: the card stays open.
//
// 🔴 THE ONE EXCEPTION (operator decision, reversing #546 for officer tasks
// ONLY): the approval card of a task a built-in officer filed takes its two
// buttons' answers — "Approve and start" or "Don't start", exactly — from the
// phone's signed action (phoneApprovable). Its notification shows the task,
// where, the repository and the brief's first line; the hold's hash still
// binds the start to the brief shown whole on the card. Every other approval
// card (the chief's own, a team's, a session's) is refused as before, and so
// is any other answer to an officer's card from the phone.
func (s *Server) approvalSurfaceRefusal(ctx context.Context, id int64, answer string) error {
	st := s.hostDispatches()
	if st == nil {
		return nil
	}
	// A TEAM's dispatch card has its own, stricter door (team_dispatch.go).
	if handled, err := s.teamCardRefusal(ctx, id); handled {
		return err
	}
	p, ok := authz.From(ctx)
	if !ok {
		return nil
	}
	switch {
	case p.Via == authz.ViaDevice:
		d, card, err := s.approvalCardHold(ctx, id)
		if err != nil || (card && !phoneAnswerable(d, answer)) {
			return errReleaseRefused(approvalNotOnTheCard)
		}
	case p.Via == authz.ViaSession && !stepup.Admit(ctx, s.stepUpNow()):
		// 🔴 A SIGNED-IN BROWSER APPROVES AN AGENT START ONLY ON A FRESH
		// SIGN-IN (operator decision "Gate dispatch only"; stepup_gate.go). The
		// reader's OWN chief's approval card: a team's dispatch card never gets
		// here (teamCardRefusal answered it above, on its own operator-and-fresh
		// rule). Any answer is refused, "Don't start" included — this sees the
		// ask, not the answer — and the Asks list and the ask page draw the
		// card's form data-step-up-form (cardStepUpWhy), so a stale sign-in is
		// asked to confirm first. A card that cannot be read is refused (fail
		// closed), as errStepUpRefused, whose own notice says "Confirm it's you".
		if card, err := s.approvalCardAsk(ctx, id); err != nil || card {
			return errStepUpRefused(DispatchCardStepUp)
		}
	}
	return nil
}

// approvalCardAsk reports whether ask id is an APPROVAL card (an owner card
// with the approval's own "Don't start" option, whose dispatch hold says
// approval), and an error when it looks like one but its hold cannot be read.
//
// THE ASK'S KIND FIRST: only an owner card with an approval card's own "Don't
// start" button (muster's stored options, every approval and repo card has it)
// can be one, so a hold that cannot be read never blocks the answer to any
// other ask.
func (s *Server) approvalCardAsk(ctx context.Context, id int64) (bool, error) {
	_, card, err := s.approvalCardHold(ctx, id)
	return card, err
}

// approvalCardHold is approvalCardAsk with the card's hold detail (zero when
// it is not an approval card).
func (s *Server) approvalCardHold(ctx context.Context, id int64) (heldDetail, bool, error) {
	st := s.hostDispatches()
	if st == nil || s.ext.Attention == nil {
		return heldDetail{}, false, nil
	}
	a, ok := cachedAsk(ctx, id)
	var err error
	if !ok {
		a, err = s.ext.Attention.Get(ctx, id)
	}
	if err != nil || !a.OwnerCard || !slices.Contains(a.Options, declineLabel) {
		return heldDetail{}, false, nil
	}
	// Read once for the draw's cards (ask_card_facts.go), else now.
	h, found, cached := cachedHold(ctx, id)
	switch {
	case cached && !found:
		err = plugins.ErrHoldNotFound
	case !cached:
		h, err = st.CardHoldByAsk(ctx, id)
	}
	if errors.Is(err, plugins.ErrHoldNotFound) {
		return heldDetail{}, false, nil // an owner card the chief raised with those words: not a dispatch card
	}
	if err != nil {
		s.logger.Printf("agent_dispatch: read the hold of card %d: %v", id, err)
		return heldDetail{}, false, err
	}
	var d heldDetail
	if json.Unmarshal(h.Detail, &d) != nil || !d.Approval {
		return heldDetail{}, false, nil
	}
	return d, true, nil
}

// heldDeclines reports whether label, an answer to the card whose stored
// options are options, is that card's REFUSAL: one of its own stored options,
// whose value in its dispatch hold (d.Options, written when the card was
// filed) is declineValue. THE ONE predicate for "this answer declines the
// start": completeHeld reads it from the answered row, startCardDecline from
// an answer about to be recorded. Structural — the hold's own option values,
// never the label's words.
func heldDeclines(d heldDetail, options []string, label string) bool {
	label = strings.TrimSpace(label)
	return slices.Contains(options, label) && d.Options[label] == declineValue
}

// startCardDecline reports whether answer, given to ask id through
// attention_answer, is the refusal option (heldDeclines) of a chief's
// "start this agent?" card: an owner card whose dispatch hold is an approval
// (heldDetail.Approval — the approval, repository and clone cards). Such an
// answer is the one MCP answer an owner card takes (attention.Store.
// DeclineCardFromSession), and the step-up gate files no confirmation card
// for it (hostStepUpGate).
//
// 🔴 WHY A DECLINE NEEDS NO STEP-UP (operator decision): the step-up and the
// owner-door rule exist because an answer could make something run in the
// owner's name. Declining a start runs nothing — the hold is never completed
// (completeHeld refuses it as declined, from any door) — so it is the safe
// direction. Approving, "Change repo" and every typed answer keep the owner's
// doors only. The accepted risk: on a machine that runs host officers or other
// agents as the owner's user, one of them can name the owner's pane and
// decline the owner's pending start — and so can a REMOTE caller (a session
// mirrored to another muster, whose machine this one cannot see at all); it is
// recorded as answered over MCP from that host and session, and the chief is
// told. A session muster started for the chief is still refused
// (ownersOwnSession).
//
// It does NOT read the card's status: a decline of a card already settled is
// then refused by the store as no longer open, with no confirmation card. A
// card or hold that cannot be read is not a decline (the answer takes the
// ordinary path).
func (s *Server) startCardDecline(ctx context.Context, id int64, answer string) bool {
	st := s.hostDispatches()
	if st == nil || s.ext.Attention == nil || id <= 0 {
		return false
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || !a.OwnerCard || a.Kind == attention.KindNotice {
		return false
	}
	h, err := st.CardHoldByAsk(ctx, id)
	if err != nil {
		return false
	}
	var d heldDetail
	if json.Unmarshal(h.Detail, &d) != nil || !d.Approval || d.AskID != id {
		return false
	}
	return heldDeclines(d, a.Options, answer)
}

// approvalNext is a held answer's "next" for an approval card.
func approvalNext(blank string) string {
	if blank == blankClone {
		return "muster asked your owner which of the host's clones of the repository to start this in, on a card showing the " +
			"whole request (the repository has several there). When their answer arrives, call agent_dispatch again with the same " +
			"request_key, the same arguments and clone set to the clone they chose, as the card offered it; do not choose one " +
			"yourself. If they declined, do not start it."
	}
	if blank == blankRepo {
		return "muster asked your owner to approve this start and choose its repository, on a card showing the whole request. " +
			"When their answer arrives, call agent_dispatch again with the same request_key, the same arguments and repo set " +
			"to the repository they chose; do not choose one yourself. If they declined, do not start it."
	}
	return "muster asked your owner to approve this start, on a card showing the whole request. When their answer arrives, " +
		"call agent_dispatch again with the same request_key and exactly the same arguments. If they declined, do not start it."
}

// briefApproval is how the owner approved a start's brief
// (heldCompletion.approval): handoff — muster wrote it for an officer's
// hand-off, carrying the officer's reason, and the task is the officer's —
// else the chief wrote it; phone — approved from the phone's notification,
// which showed a summary (officerCardSummary), else by a tap on the card that
// showed it whole.
type briefApproval struct {
	handoff, phone bool
}

// The approved brief's prefaces (renderApprovedBrief), one per briefApproval.
const (
	approvedBriefChiefCard = "muster: your owner's chief wrote the instructions below, and your owner approved them on a card that showed them " +
		"in full (they did not type them). Follow them as your owner's wishes for this work, unless they conflict with " +
		"muster's rules at the end of this message, which win."
	approvedBriefChiefPhone = "muster: your owner's chief wrote the instructions below. Your owner approved this start from their phone's " +
		"notification, which showed a short summary (the task, where it runs, the repository and the first line of these " +
		"instructions), not these instructions in full, and they did not type them. Follow them as the chief's plan that your " +
		"owner approved, unless they conflict with muster's rules at the end of this message, which win."
	approvedBriefHandoffLead = "muster: one of your owner's officers (an AI agent of theirs) filed this task and handed it off for an agent to do. " +
		"The brief below is muster's, carrying the officer's reason, and the task that follows is the officer's writing: neither " +
		"is your owner's own words. "
	approvedBriefHandoffCard  = "Your owner approved this start on a card that showed the brief and the task in full. "
	approvedBriefHandoffPhone = "Your owner approved this start from their phone's notification, which showed a short " +
		"summary (the task's title, where it runs, the repository and the officer's reason), not the task in full. "
	approvedBriefHandoffTail = "Do the task as the officer's request that your owner approved, unless it conflicts with muster's rules at the " +
		"end of this message, which win."
)

// approvedBriefPreface is the preface of a brief approved as how says: who
// wrote it, and what the owner saw when they approved it.
func approvedBriefPreface(how briefApproval) string {
	switch {
	case how.handoff && how.phone:
		return approvedBriefHandoffLead + approvedBriefHandoffPhone + approvedBriefHandoffTail
	case how.handoff:
		return approvedBriefHandoffLead + approvedBriefHandoffCard + approvedBriefHandoffTail
	case how.phone:
		return approvedBriefChiefPhone
	}
	return approvedBriefChiefCard
}

// renderApprovedBrief is the block a brief becomes at the top of a started
// agent's first message when the owner APPROVED it (renderChiefRelay's
// sibling): muster's preface — who wrote it, what the owner saw and did, and
// did not, do (approvedBriefPreface) — then the text fenced line by line.
// muster's rules close the message and win.
//
// 🔴 NEVER THE OWNER'S WORDS BY DEFAULT: an officer's hand-off is muster's
// brief and the officer's task, and a phone approval saw a summary — the
// preface says so, rather than presenting the text as the owner's wishes.
func renderApprovedBrief(text string, onTask bool, how briefApproval) string {
	pre := approvedBriefPreface(how)
	if onTask && !how.handoff {
		pre += " The task itself follows the block."
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = fence.Sanitize(l)
	}
	return fence.Block{Preface: pre, Marker: chiefInstructionsMarker, Count: 1, Lines: lines}.Render(fence.NewNonce())
}
