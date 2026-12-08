package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// "LET SESSIONS ANSWER ROUTED REQUESTS WITHOUT CONFIRMING" — EACH OWNER'S OWN
// SWITCH (Account → Sessions; notify_preferences.route_reply_no_confirm,
// migration 0223; docs/sending-and-step-up.md, docs/decisions.md).
//
// On — every person until they turn it off, existing owners included (the
// operator's decision) — a route_reply from the session the chief routed a
// request to, on the host it was routed to, files NO step-up card when its
// answer stays inside muster (the chief's chat, or a comment on a task that is
// not a reference), even on a machine the step-up gate covers. The gate's one
// predicate is routeReplySpared (host_stepup.go); every skip it makes because
// of this switch writes an audit_log row (auditRouteReplyNoConfirm). Off, such
// a reply is carded as before.
//
// 🔴 THE ACCEPTED RISK, plainly: on a machine that also runs host officers or
// other agents, one of them could answer in the routed session's place (the
// door names its caller by a pane any process of that machine's user can
// name), and that answer reaches the owner's chief as input, or a local
// task's comments — no card stops it. The switch's help text says so.
//
// 🔴 NEVER FOR A TEAM: a team owner reads off whatever is stored (the store's
// own rule, notifypref.PG.RouteReplyNoConfirm, and ownerIsTeam here): nobody
// signs in as a team to turn it off.
//
// 🔴 ONLY THE OWNER FLIPS IT, AND ONLY THEIR OWN: a signed-in session's
// same-origin write (requireOperatorWrite — no agent token, no mirror token
// reaches it), writing requestOwner's row (row-level security refuses
// another's).
// ---------------------------------------------------------------------------

// accountRouteReplyNoConfirmPath is the switch's POST (on=1|0).
const accountRouteReplyNoConfirmPath = "/account/sessions/route-reply"

// routeReplyNoConfirmID is the switch's DOM id, anchor and data-testid.
const routeReplyNoConfirmID = "route-reply-no-confirm"

// Its words: plain, no tool names (the top layer carries no jargon).
const (
	routeReplyNoConfirmLabel = "Let sessions answer routed requests without confirming"
	routeReplyNoConfirmHelp  = "On, when your chief hands one of your requests or tasks to a session, that session's answer goes straight back to your chief or the task, " +
		"without asking you first. Another agent on the same computer could answer in a session's place. " +
		"Replies to people outside muster still wait for you. Off, you confirm each answer."
)

// routeReplyNoConfirmSwitch is the switch in notifySwitch's shape (drawn by
// notifySwitchHTML). false with no store, or with session routing off (the
// switch would decide nothing).
func (s *Server) routeReplyNoConfirmSwitch() (notifySwitch, bool) {
	p := s.ext.NotifyPrefs
	if p == nil || !routesOn(s.ext) {
		return notifySwitch{}, false
	}
	return notifySwitch{id: routeReplyNoConfirmID, label: routeReplyNoConfirmLabel, help: routeReplyNoConfirmHelp,
		path: accountRouteReplyNoConfirmPath, saved: "sessions-saved", get: p.RouteReplyNoConfirm, set: p.SetRouteReplyNoConfirm}, true
}

// accountSessionsSection is the Account page's Sessions section: the switch.
// "" with no store, routing off, or no signed-in user.
func (s *Server) accountSessionsSection(r *http.Request) string {
	sw, ok := s.routeReplyNoConfirmSwitch()
	owner := requestOwner(r.Context())
	if !ok || owner <= 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<section id="sessions" data-testid="sessions-settings" data-settings-card class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h2 class="text-base font-semibold text-fg">Sessions</h2>
`)
	on, err := sw.get(r.Context(), owner)
	if err != nil {
		s.logger.Printf("routes: account: owner %d: read the answer-without-confirming switch: %v", owner, err)
		b.WriteString(problemNode("The sessions setting could not be read."))
	} else {
		saved := ""
		if r.URL.Query().Get("notify") == sw.saved {
			saved = `<p role="status" class="text-sm font-semibold text-fg">Saved.</p>
`
		}
		b.WriteString(notifySwitchHTML(sw, on, saved))
	}
	b.WriteString(`</section>`)
	return b.String()
}

// handleAccountRouteReplyNoConfirm is POST /account/sessions/route-reply
// (on=1|0): the caller's own switch, back to the Account page at the switch.
func (s *Server) handleAccountRouteReplyNoConfirm(w http.ResponseWriter, r *http.Request) {
	owner := requestOwner(r.Context())
	if owner <= 0 {
		http.Error(w, "no user", http.StatusForbidden)
		return
	}
	sw, ok := s.routeReplyNoConfirmSwitch()
	if !ok {
		http.Error(w, "session routing is off on this server, or it has no database to keep the setting in", http.StatusConflict)
		return
	}
	var on bool
	switch r.PostFormValue("on") {
	case "1":
		on = true
	case "0":
	default:
		http.Error(w, "on is 1 or 0", http.StatusBadRequest)
		return
	}
	if err := sw.set(r.Context(), owner, on); err != nil {
		s.logger.Printf("routes: owner %d: save the answer-without-confirming switch: %v", owner, err)
		http.Error(w, "the setting could not be saved", http.StatusInternalServerError)
		return
	}
	s.logger.Printf("routes: owner %d turned %s letting their sessions answer routed requests without confirming", owner, map[bool]string{true: "ON", false: "off"}[on])
	http.Redirect(w, r, accountPath+"?notify="+sw.saved+"#"+sw.id, http.StatusSeeOther)
}

// routeReplyNoConfirmOn reports whether owner's switch is on: never for a team
// (ownerIsTeam, and the store's own rule), and off with no store or a failed
// read (logged) — the card is filed. ctx acts as owner (the mirror door's
// principal); the store refuses any other principal, which reads as off.
func (s *Server) routeReplyNoConfirmOn(ctx context.Context, owner int64) bool {
	// ⚠ ownerIsTeam is an INVARIANT GUARD: no team reaches here through the
	// mirror door today (teamHostTools refuses route_reply to a team token
	// before the step-up gate), and the store reads a team off anyway. It
	// keeps the switch off for a team if that filter ever changes.
	if owner <= 0 || s.ext.NotifyPrefs == nil || s.ownerIsTeam(ctx, owner) {
		return false
	}
	on, err := s.ext.NotifyPrefs.RouteReplyNoConfirm(ctx, owner)
	if err != nil {
		s.logger.Printf("routes: owner %d: read the answer-without-confirming switch: %v (off: the card is filed)", owner, err)
		return false
	}
	return on
}

// routeReplyNoConfirmAuditAction is the audit_log action of a route_reply the
// switch let through without a card.
const routeReplyNoConfirmAuditAction = "stepup.route_reply_auto_confirmed"

// auditRouteReplyNoConfirm writes the audit_log row of a card the switch
// skipped: who (the owner, at the mirror door), which route, which
// destination kind, the calling session and host, and that the setting
// allowed it. It reports whether the row was written: 🔴 a skip with no row
// is not made (routeReplySpared files the card instead), so every skipped card
// has its row.
func (s *Server) auditRouteReplyNoConfirm(ctx context.Context, c toolCaller, sp routeReplySpare) bool {
	a, ok := s.ext.Users.(stepUpAuditStore)
	if !ok {
		s.logger.Printf("step-up: route %s: no audit store to record a card the setting skips; the card is filed", sp.route.RouteID)
		return false
	}
	p, _ := authz.From(ctx)
	detail := map[string]any{"tool": routeReplyToolName, "route_id": sp.route.RouteID, "destination": sp.dest,
		"host": c.asker.MirrorHost, "session": c.asker.MirrorSession, "allowed_by": routeReplyNoConfirmSetting}
	if sp.route.IsTask() {
		detail["task_id"] = sp.route.TaskID
	}
	if err := a.Audit(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, routeReplyNoConfirmAuditAction, "route:"+sp.route.RouteID, detail); err != nil {
		s.logger.Printf("step-up: route %s: audit a card the setting skips: %v; the card is filed", sp.route.RouteID, err)
		return false
	}
	return true
}

// routeReplyNoConfirmSetting names the switch in its audit rows.
const routeReplyNoConfirmSetting = "route_reply_no_confirm"

// routeUpstreamCardTool is the card fileRouteUpstreamCard files: muster's
// own, never a mirror door tool (hostStepUpTools does not list it).
const routeUpstreamCardTool = "route_answer_upstream"

// routeUpstreamPreviewRunes is how much of the answer the card shows.
const routeUpstreamPreviewRunes = 2000

// fileRouteUpstreamCard asks route r's owner, with a step-up card like the one
// a reply to a reference task's route gets, whether to send r's answer to the
// task's tracker: r was answered with NO card (the switch) while its task was
// local, and the task has since become a reference (relayTaskRoute kept the
// answer local). Confirm queues the answer upstream once (the route's dedupe
// key); Refuse leaves it in muster only. A card that cannot be filed is
// logged: the answer stays local, never upstream.
func (s *Server) fileRouteUpstreamCard(ctx context.Context, r plugins.Route) {
	if s.ext.Attention == nil {
		s.logger.Printf("routes: %s: task %d became a reference; no attention store to ask the owner, so its answer stays in muster only", r.RouteID, r.TaskID)
		return
	}
	body := []rune(r.ReplyBody)
	preview, excerpt := r.ReplyBody, ""
	if len(body) > routeUpstreamPreviewRunes {
		preview = string(body[:routeUpstreamPreviewRunes]) + "…"
		excerpt = "⚠ AN EXCERPT: the answer is longer than this card shows; read it in full on the task."
	}
	task := strconv.FormatInt(r.TaskID, 10)
	card := &attention.StepUpCard{Tool: routeUpstreamCardTool, Title: "Send this answer to the task's tracker?",
		Why: "A session answered task #" + task + " without asking you (your Sessions setting). The task has since been linked " +
			"to its tracker, so the answer was kept in muster only.",
		About:   "Task #" + task,
		Preview: preview, Excerpt: excerpt,
		Details: "Route " + r.RouteID + ", answered by session " + r.TargetKey + " on " + firstNonBlank(r.TargetHost, "an unrecorded host") +
			". Confirming adds the answer to the task's tracker as a comment, once; refusing keeps it in muster only."}
	ask, err := s.ext.Attention.Create(s.attentionPrincipal(ctx, r.OwnerID), attention.New{
		Asker:   attention.Asker{System: true, Label: hostDecisionLabel},
		StepUp:  card,
		Options: []string{hostDecisionConfirm, hostDecisionRefuse},
	})
	if err != nil {
		s.logger.Printf("routes: %s: file the card to send its answer upstream: %v; it stays in muster only", r.RouteID, err)
		return
	}
	s.hostDecisions.put(ask.ID, hostDecision{owner: r.OwnerID, host: r.TargetHost, tool: routeUpstreamCardTool, question: ask.Question,
		noWebUI: true,
		confirm: func(ctx context.Context) string {
			_, queued, err := s.addTaskCommentOnce(withRefOrigin(ctx, refOrigin{Session: r.TargetKey}), commentByActor,
				notes.Comment{NoteID: r.TaskID, Author: routeCommentAuthor(r), Body: r.ReplyBody}, "route:"+r.RouteID)
			if err != nil {
				s.logger.Printf("routes: %s: send the confirmed answer upstream: %v", r.RouteID, err)
				return toolErr("the answer could not be sent to the task's tracker")
			}
			return toolJSON(map[string]any{"route_id": r.RouteID, "task_id": r.TaskID, "sent_upstream": queued})
		}})
	s.askFiled(ask)
	s.logger.Printf("routes: %s: task %d became a reference after an unconfirmed answer; card %d asks the owner to send it upstream", r.RouteID, r.TaskID, ask.ID)
}
