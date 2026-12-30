package api

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/prroute"
)

// ---------------------------------------------------------------------------
// THE CHIEF ROUTES A MESSAGE BY AN EXACT IDENTIFIER, NEVER BY WORDS — AND A
// TASK BY ONE FIRST.
//
// 🔴 THERE IS ONE WAY ROUND THIS RULE, AND ONLY WHERE THE ITEM NAMES NOBODY: a
// task whose event the chief was handed, or a message of a plugin whose owner
// switched it on and whose turn listed sessions, that names no pull request and
// that no single exact target places, may go to a session the chief JUDGES to be on that work
// (task_judged_route.go, whose banner says why and what bounds it). Everything
// below is unchanged for every other message, for an item naming a pull
// request, and for one with one exact target.
//
// route_to_session used to take whichever session the chief named, and the
// chief named one by reading focus titles and the session hint: topic words.
// A review follow-up for one pull request went to the session on another pull
// request of the same repository, and a task went to a session whose words
// were close and which did not own it. So the target of a task or a message
// the chief routes is now muster's to resolve (exactRouteTargets), from
// identifiers muster itself recorded:
//
//   - a pull request ("<owner>/<repo>#N", its URL) or a distinctive branch the
//     item names, which a host's hook reported one of the owner's online
//     sessions creating or pushing (session_prs; prHints, focus_search's
//     "pull request or branch" match);
//   - for a task, the online sessions muster linked to it as having WORKED
//     it, or CREATED it and claiming it now (task_sessions; fleet_list's
//     linked_tasks), and that have not RELEASED a claim on it
//     (taskLinkOwns). A session that only read the task is not linked for this.
//     And a session that TOOK the task when the chief judged it to be its work
//     (sessionsThatTook, task_judged_route.go): it answered, and has not handed
//     it back since;
//   - ONLY WHEN NONE OF THOSE NAMES A LIVE SESSION, AND THE ITEM MENTIONS NO
//     PULL REQUEST (namesPullRequest, route_exact_repo.go's rule: a
//     "<owner>/<repo>#N" or its URL; PR, PRs, MR, MRs or pull as a word, a CJK
//     character counting as a word's side ("的PR9917"); pull or merge request
//     however joined ("pull_request", "PullRequest") or in CJK words
//     ("プルリク", "合并请求", "풀 리퀘스트"); "pr"/"mr" glued to a
//     number, "GH-N", "pulls/N"; a '#' or '!' before a digit — full-width
//     ASCII read as ASCII, digits and spaces by Unicode): a
//     repository the item names STRUCTURALLY — an "<owner>/<name>"
//     token or a github.com/<owner>/<name> URL in its text, or a task's own
//     repo field — that one of the owner's online sessions is on: its
//     checkout's origin is that repository (the host's report), or muster
//     recorded it creating a pull request of it (route_exact_repo.go). Never a
//     bare word ("HQ", a folder's name). 🔴 THE OWNER'S DECISION, relaxing this
//     change's first rule ("repo names are never a target") for ONE case only:
//     a repository routes the item only when EXACTLY ONE live session is on
//     it; with several it is refused and surfaced like any ambiguity, naming
//     them. The misroute this banner opens with stays closed: an item naming a
//     pull request never falls back to its repository, so a follow-up for one
//     pull request cannot reach the session on another of the same repository.
//
// Exactly one distinct session: the route goes there (the chief may omit
// subject; a subject naming any other session is refused). None, or more than
// one: there is no target, muster puts the item in front of the owner itself
// (surfaceUnresolvedRoute), and the chief is told so. Focus titles, folder
// names and every other word match are never a target.
//
// ⚠ AN arc:<slug> TAG IS NOT RESOLVED. The arc's session would be read from
// the cairn store, and muster's server has no cairn client (only agents run
// one), so a task tagged with an arc resolves by the identifiers above alone
// and, when they name no session, the owner's card says the arc could not be
// resolved here.
//
// A route of the OWNER'S OWN request (text, owner_asked) is not resolved here:
// the owner named its session.
// ---------------------------------------------------------------------------

// RefusedNoExactTarget: no exact identifier names exactly one live session for
// the item, so muster put it in front of the owner instead.
// RefusedNotExactTarget: the chief's subject is not the session muster
// resolved.
const (
	RefusedNoExactTarget  = "no_exact_target"
	RefusedNotExactTarget = "not_exact_target"
)

// The last sentence of a no_exact_target refusal: whether muster put the item
// in front of the owner (surfaceUnresolvedRoute).
const (
	unresolvedSurfaced    = "muster has put it in front of your owner to decide: do nothing more with it (do not route it, file it or raise it again)."
	unresolvedNotSurfaced = "muster could not put it in front of your owner: tell your owner, naming it."
	// unresolvedSettled: a settled message, for which no ask is raised.
	unresolvedSettled = "nothing was raised: the message is already settled, so it needs nothing more; nothing more to do."
	// unresolvedYours: a message whose session the chief may judge. Fitting no
	// session is then an ordinary outcome, and no reason to ask the owner.
	unresolvedYours = "nothing was raised with your owner: " + messageUnplaced + "."
)

// arcTagPrefix begins a task tag naming a cairn arc.
const arcTagPrefix = "arc:"

// exactTarget is one live mirrored session an exact identifier names, and the
// identifiers that name it.
type exactTarget struct {
	subject string
	by      []string
}

// exactTargets is what exactRouteTargets found: the sessions, the arcs it
// could not resolve, and whether a read failed (failed: nothing is known).
type exactTargets struct {
	targets []exactTarget
	arcs    []string
	failed  bool
	// failedRepos: the failed read was the repository fallback's (the
	// sessions' pull requests), not the task's links.
	failedRepos bool
	// failedPRs: the pull-request/branch read failed. The routes go on as
	// before (no target from it); fleet_find refuses rather than answer none.
	failedPRs bool
}

func (x *exactTargets) add(subject, by string) {
	for i := range x.targets {
		if x.targets[i].subject == subject {
			x.targets[i].by = append(x.targets[i].by, by)
			return
		}
	}
	x.targets = append(x.targets, exactTarget{subject: subject, by: []string{by}})
}

// exactRouteTargets is THE resolver of a chief's route of task or message it:
// the owner's online mirrored sessions an exact identifier names (see the
// banner), pull-request matches first. ctx acts as the owner.
func (s *Server) exactRouteTargets(ctx context.Context, it routedItem) exactTargets {
	text := it.itemText()
	q := exactQuery{mentions: prroute.Mentions(text), branches: prroute.BranchCandidates(text), repos: textRepos(text),
		namesPR: namesPullRequest(text)}
	if it.isTask() {
		q.task = &it.task
		q.repos = appendRepo(q.repos, it.task.Repo)
	}
	return s.exactSessionTargets(ctx, q)
}

// exactQuery is what exactSessionTargets looks sessions up by: pull requests,
// branches, a task (nil for none), and repositories (the fallback:
// addRepoTargets). limit bounds the sessions the pull requests and branches
// list (0: plugins.MaxHintSessions, the hint's).
type exactQuery struct {
	mentions []prroute.Mention
	branches []string
	task     *notes.Note
	repos    []string
	// namesPR: the item's text mentions a pull request by namesPullRequest's
	// rule (route_exact_repo.go's banner: its words, CJK-, full-width- and
	// Unicode-aware, "GH-N", "pulls/N", '#'/'!' before a digit, or a
	// "<owner>/<repo>#N"), which rules the repository fallback out.
	namesPR bool
	limit   int
	// all lists every session of the owner's, not only those a message can be
	// routed to now (mirrorRouteEntries): fleet_find's read, never a route's.
	all bool
}

// exactEntries is the online mirrored windows q may match, by session key.
func (s *Server) exactEntries(ctx context.Context, q exactQuery) []mirror.SessionView {
	if q.all {
		return s.mirrorFocusEntries(ctx)
	}
	return s.mirrorRouteEntries(ctx)
}

// exactSessionTargets is THE exact lookup of the owner's online mirrored
// sessions, shared by the routes (exactRouteTargets, which reads q out of the
// item's text) and fleet_find (fleet_find.go, which is given q outright): the
// sessions muster recorded creating a pull request of q.mentions or pushing a
// branch of q.branches (prHintsFor), then, for q.task, the sessions linked to
// it that own it (taskLinkOwns), with the task's arc tags it cannot resolve;
// and ONLY when those name no session and q names no pull request, the
// sessions on q.repos (addRepoTargets: the banner's repository rule). ctx acts
// as the owner.
func (s *Server) exactSessionTargets(ctx context.Context, q exactQuery) exactTargets {
	x := s.exactIDTargets(ctx, q)
	if !x.failed && len(x.targets) == 0 && len(q.mentions) == 0 && !q.namesPR && len(q.repos) > 0 {
		s.addRepoTargets(ctx, q, &x)
	}
	return x
}

// exactIDTargets is exactSessionTargets before its repository fallback: the
// pull requests, branches and task link.
func (s *Server) exactIDTargets(ctx context.Context, q exactQuery) exactTargets {
	var x exactTargets
	limit := q.limit
	if limit <= 0 {
		limit = plugins.MaxHintSessions
	}
	hints, err := s.prHintsRead(ctx, s.exactEntries(ctx, q), q.mentions, q.branches, limit)
	x.failedPRs = err != nil
	for _, h := range hints {
		for _, pr := range h.PRs {
			x.add(h.ID, "pull request or branch "+pr)
		}
	}
	if q.task == nil {
		return x
	}
	task := *q.task
	for _, tag := range task.Tags {
		if strings.HasPrefix(tag, arcTagPrefix) {
			x.arcs = append(x.arcs, tag)
		}
	}
	if s.ext.Notes == nil {
		return x
	}
	links, err := s.ext.Notes.SessionsForTask(ctx, task.ID)
	if err != nil {
		s.logger.Printf("routes: task %d: the sessions linked to it: %v", task.ID, err)
		x.failed = true
		return x
	}
	var took map[string]string
	if routesOn(s.ext) {
		if took, err = s.sessionsThatTook(ctx, task.ID); err != nil {
			s.logger.Printf("routes: task %d: the sessions that took it: %v", task.ID, err)
			x.failed = true
			return x
		}
	}
	online := map[string]bool{}
	for _, e := range s.exactEntries(ctx, q) {
		online[e.SessionKey()] = true
	}
	n := task
	n.Sessions = links
	claimed := map[string]bool{}
	for _, c := range notes.Claims(n) {
		if c.SessionID != "" {
			claimed[c.SessionID] = true
		}
	}
	for _, l := range links {
		if online[l.SessionID] && taskLinkOwns(l, claimed[l.SessionID]) {
			x.add(focus.MirrorSubject(l.SessionID).String(), "linked task #"+strconv.FormatInt(task.ID, 10)+" ("+l.Role+")")
		}
	}
	for _, key := range slices.Sorted(maps.Keys(took)) {
		if online[key] {
			x.add(focus.MirrorSubject(key).String(), "it took task #"+strconv.FormatInt(task.ID, 10)+" when the chief sent it (route "+took[key]+")")
		}
	}
	return x
}

// taskLinkOwns is THE rule for whether task link l names its task's owner
// for routing, claimedNow being whether l's session holds a claim on the task
// now (notes.Claims). From what task_sessions records:
//
//   - a claim the session ENDED BY COMPLETING the task (claimed_at cleared,
//     claimed_by kept: notes.CompleteClaims) is no drop: the session that
//     finished the task stays its owner, for a reopen or a follow-up;
//   - a link whose session DROPPED the task holds no claim now and has either
//     an upstream claim released (upstream_released_rev) or a claim of its
//     own released with its name cleared (claim_host still recorded,
//     claimed_by cleared: notes.ReleaseClaims on an unclaim, or
//     ReleaseSessionClaim when the session ended). Releasing never clears
//     claim_host, so it is the trace that a claim was made. Such a link is not
//     the owner. The roles only ever move up (notes.UpgradeRole), so the role
//     alone cannot say so;
//   - WORKED (commented on it or changed its status) owns it;
//   - CREATED owns it only while it holds a claim, or after it completed one:
//     a session that filed a task, often to hand it off, is not the one
//     working it. created is the terminal role, so a creator that also worked
//     the task reads as created too: without a claim it goes to the owner,
//     the conservative side;
//   - READ never does.
//
// ⚠ A claim recorded with NO host (an empty claim_host) and then dropped leaves no
// trace once its name is cleared: its link reads like one that never claimed,
// and a worked one still owns the task.
func taskLinkOwns(l notes.SessionLink, claimedNow bool) bool {
	completed := linkCompleted(l)
	if taskLinkDropped(l, claimedNow) {
		return false
	}
	switch l.Role {
	case notes.RoleWorked:
		return true
	case notes.RoleCreated:
		return claimedNow || completed
	}
	return false
}

// linkCompleted reports whether l's session ended its claim by completing the
// task (taskLinkOwns).
func linkCompleted(l notes.SessionLink) bool { return l.ClaimedAt == nil && l.ClaimedBy != "" }

// taskLinkDropped reports whether l's session claimed its task and let the
// claim go without completing it (taskLinkOwns says what records it).
func taskLinkDropped(l notes.SessionLink, claimedNow bool) bool {
	return !claimedNow && (l.UpstreamReleasedRev != "" || (l.ClaimHost != "" && !linkCompleted(l)))
}

// exactRouteSubject is the session a chief's route of task or message it goes
// to: the one exact target, when asked is "" or names it; else the refusal.
// With no single target the item is put in front of the owner first
// (surfaceUnresolvedRoute) and the refusal says whether it was.
func (s *Server) exactRouteSubject(ctx context.Context, chief agents.Agent, it routedItem, asked string) (focus.Subject, string) {
	x := s.exactRouteTargets(ctx, it)
	if x.failedRepos {
		return focus.Subject{}, toolErr("muster could not read which sessions are on the repository it names; nothing was routed. Try again")
	}
	if x.failed {
		return focus.Subject{}, toolErr("muster could not read which sessions are linked to the task; nothing was routed. Try again")
	}
	if len(x.targets) == 1 {
		t := x.targets[0]
		if asked != "" && asked != t.subject {
			// Only isToolErr's keys, so MCP flags it an error: the one
			// candidate is the exact target.
			return focus.Subject{}, toolJSON(map[string]any{"refused": RefusedNotExactTarget, "candidates": []string{t.subject},
				"error": "muster resolves this " + routeItemNoun(it) + " to " + t.subject + " (" + strings.Join(t.by, "; ") +
					"), not " + asked + ": route it there, or omit subject"})
		}
		sub, err := focus.ParseSubject(t.subject)
		if err != nil {
			return focus.Subject{}, routeRefusal(RefusedBadArguments, strings.TrimPrefix(err.Error(), "focus: "))
		}
		return sub, ""
	}
	why := unresolvedRouteWhy(x)
	msg := "no exact identifier names exactly one live session for this " + routeItemNoun(it) + " (" + why +
		"), so muster routes it nowhere: focus titles, folder names and other words are never a target. "
	msg += s.surfaceUnresolvedRoute(ctx, chief, it, why)
	// Only isToolErr's keys, so MCP flags it an error.
	out := map[string]any{"refused": RefusedNoExactTarget, "error": msg}
	if len(x.targets) > 1 {
		cands := make([]string, 0, len(x.targets))
		for _, t := range x.targets {
			cands = append(cands, t.subject)
		}
		out["candidates"] = cands
	}
	return focus.Subject{}, toolJSON(out)
}

// itemText is the words of a task or message: what an exact identifier is read from.
func (it routedItem) itemText() string {
	if it.isTask() {
		return it.task.Title + "\n" + it.task.Body
	}
	return it.msg.Subject + "\n" + it.msg.Body
}

// name is it, for a log line.
func (it routedItem) name() string {
	if it.isTask() {
		return "task " + strconv.FormatInt(it.task.ID, 10)
	}
	return "message " + strconv.FormatInt(it.msg.ID, 10)
}

// routeItemNoun is what it is, for a sentence.
func routeItemNoun(it routedItem) string {
	if it.isTask() {
		return "task"
	}
	return "message"
}

// unresolvedRouteWhy is why x names no single session, in muster's words.
func unresolvedRouteWhy(x exactTargets) string {
	var why string
	switch n := len(x.targets); n {
	case 0:
		why = "no pull request, branch or task link names a live session"
	default:
		parts := make([]string, 0, n)
		for _, t := range x.targets {
			parts = append(parts, t.subject+" by "+strings.Join(t.by, ", "))
		}
		why = strconv.Itoa(n) + " sessions are named: " + strings.Join(parts, "; ")
	}
	if len(x.arcs) > 0 {
		why += "; its " + strings.Join(x.arcs, ", ") + " cannot be resolved here (muster's server has no cairn client)"
	}
	return why
}

// surfaceUnresolvedRoute puts item it, which no exact identifier routes, in
// front of the owner, reporting whether it did: a task through the chief's own
// task_route_attention card ("Task #N needs you", with its actions); a message
// as an ask linked to it (one OPEN per message, attention_asks_one_open_per_plugin_message),
// which settles the message when answered and closes once the message is acted
// on (the unrouted-message sweep) — except a message that needs no answer
// (messageNeedsNoAnswer: its plugin marked it a status message), which is
// recorded as a notice filed closed and settled (noteMessage): nothing is left
// open; and except one whose session the chief may judge (chiefJudgedTurn),
// which raises nothing and stays the chief's (unresolvedYours).
//
// It returns the refusal's last sentence, which says what is TRUE now:
// unresolvedSurfaced only when a card or ask about the item is open to the
// owner; for a task its upstream or a session has claimed, that no card was
// raised and why (someone is on it); for a settled message, that nothing was
// raised because it needs nothing more (unresolvedSettled); for a message
// recorded as a notice, that it was and whether it is settled (notedSaid);
// otherwise
// unresolvedNotSurfaced, which
// tells the chief to tell its owner.
func (s *Server) surfaceUnresolvedRoute(ctx context.Context, chief agents.Agent, it routedItem, why string) string {
	if s.ext.Attention == nil {
		return unresolvedNotSurfaced
	}
	if it.isTask() {
		note := "muster could not tell which session is on this task: " + why + "."
		out := s.toolTaskRouteAttention(ctx, chief, it.task.ID, note, "")
		var res struct {
			Claimed   bool          `json:"claimed"`
			ClaimedBy []notes.Claim `json:"claimed_by"`
		}
		switch {
		case toolRefused(out) || json.Unmarshal([]byte(out), &res) != nil:
			return unresolvedNotSurfaced
		case res.Claimed:
			return "no card was raised: " + claimNames(res.ClaimedBy) + " already claimed this task, so someone is on it; " +
				"nothing more to do."
		}
		return unresolvedSurfaced
	}
	octx := s.attentionPrincipal(ctx, it.msg.OwnerID)
	var err error
	if messageNeedsNoAnswer(it.msg) {
		err = s.noteMessage(octx, it.msg, notedRouteWhere(why))
	} else if on, jerr := s.chiefJudgedTurn(octx, it.msg); jerr == nil && on {
		return unresolvedYours
	} else {
		question, headline := s.unresolvedRouteQuestion(octx, it.msg, why)
		err = s.raiseMessageAsk(octx, it.msg, question, headline)
	}
	if said := notedSaid(err); said != "" {
		return said
	}
	switch {
	case errors.Is(err, errMessageSettled):
		return unresolvedSettled
	case err != nil:
		return unresolvedNotSurfaced
	}
	return unresolvedSurfaced
}

// unresolvedRouteQuestion is the owner's ask for message m, which the chief
// could not route because no exact identifier names one session (why), and
// its headline. The message comes first: its plugin, sender and subject
// (messageHeadline) are the question's first line and the ask's headline, so
// the card and the notification lead with them. Then muster's note that it
// went to no session, as information, and the message as the
// unrouted-message ask shows it (messageAskBody).
//
// Most such messages belong to no session (a person's direct message, a
// status notice), so the owner reads WHO sent WHAT before why it reached them.
func (s *Server) unresolvedRouteQuestion(ctx context.Context, m plugins.Message, why string) (question, headline string) {
	head := messageHeadline(s.pluginLabel(ctx, m), m)
	q := head + "\n\nNot routed to a session: " + fence.Sanitize(why) + ". muster routes a message only to a session " +
		"a pull request or branch it names points to, or to the one live session on a repository it names.\n\n" + messageAskBody(m)
	return fence.Cut(q, attention.MaxQuestionRunes), head
}
