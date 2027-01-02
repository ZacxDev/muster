package api

import (
	"context"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/waitdone"
)

// ---------------------------------------------------------------------------
// EVERY CARD IS ADDRESSED FROM THE PAGE (operator decision: work through the
// whole Asks list without opening any card). Measured live before: 19 of 28
// open cards had an inline answer control; the other 9 — mirrored windows
// waiting on the owner, and session state's stalled rows — only linked to
// their session. Now:
//
//   - A WAITING WINDOW's card (attentionKindSession, a mirrored window of the
//     reader's own, its host -interactive) shows what the session waits on —
//     the host's own read of it (mirror.Pending: the pending tool call or
//     question, and Claude's last words), else the generic line — and draws a
//     reply box (a data-step-up-form, so a stale sign-in asks "Confirm it's
//     you" before it posts). 🔴 IT QUEUES, never types into the prompt
//     (owner decision): the reply goes to the session page's own send queue
//     (ui.SendQueuePath, internal/sendqueue), which sends it once the window
//     is idle again — the prompt is answered in the session, never here —
//     and the card lists it as Queued with its Cancel until it is sent. With
//     the queue off, the box sends through the session send route
//     (ui.MirrorSendPath), whose prompt guard refuses a paste into a waiting
//     window. And a Done that clears the card from the open list until the
//     window waits again, kept in the database (internal/waitdone).
//   - A STALLED ROW (an episode of the reader's own) draws a Dismiss — the
//     same end as opening the session (episodeViewed: end_reason 'viewed', so
//     the same stop is not reopened) — and, for a mirrored window, the same
//     reply box; for an agent's conversation, the agent page's own Stop
//     (POST /agents/{id}/stop), after which its row is dismissed too.
//
// 🔴 A BOX BEING TYPED INTO OUTLIVES THE LIVE REFRESH: every box here is a
// <textarea> inside the feed, so the list's refresh (ui.AttentionLiveScript's
// busy: a textarea focused or holding text) waits, exactly as for an ask's
// answer box.
//
// Every form is a card form (asksCardFormAttrs): htmx posts it with nothing
// swapped and the feed's script settles the card on a 2xx (the card leaves;
// a reply says "Sent to <session>") or puts the refusal in its error slot. A
// form marked data-asks-stay (a queued reply, a queued message's Cancel)
// keeps its card: a 2xx clears its box and re-reads the feed.
// ---------------------------------------------------------------------------

// The inline routes' paths (registerAttentionRoutes).
const (
	asksWaitDonePath       = attentionPath + "/sessions/done"
	asksEpisodeDismissPath = attentionPath + "/episodes/{id}/dismiss"
)

// asksEpisodeDismissURL is episode id's Dismiss route.
func asksEpisodeDismissURL(id int64) string {
	return strings.Replace(asksEpisodeDismissPath, "{id}", strconv.FormatInt(id, 10), 1)
}

// sessionReply is where a card's reply box sends: a mirrored window of the
// reader's own, on a host that takes typed input (-interactive). nil on an
// item with no box.
type sessionReply struct {
	host, session, window string
	// shown is the conversation the window shows, for a runtime whose send goes to a
	// named one (mirror.RuntimeSpec.GatedSend); "" for any other.
	shown string
	// queue: the window WAITS on the reader (a permission prompt or a
	// question) and the send queue is on — the box
	// queues its reply (ui.SendQueuePath) instead of sending it, and the
	// queue sends it once the window is idle again (withQueued).
	queue bool
	// queued are the window's messages the queue still holds (queued or being
	// sent), the box's list with each one's Cancel. Read by withQueued.
	queued []sendqueue.Item
}

// sessionReplyTo is the reply target for window (session, window) on host,
// over hs (the render's one hub read), nil when that host is not the
// reader's own, not online or not -interactive, or the window's runtime is one
// muster does not send to there (mirror.SendBlocked) — the send would be refused.
func sessionReplyTo(hs []mirror.HostView, host, session, window string) *sessionReply {
	if host == "" || session == "" {
		return nil
	}
	for _, h := range hs {
		if h.Host != host {
			continue
		}
		// Hosts' own entries leave Owner 0 (mirrorEntry): a team's host is not
		// the reader's own, and its send needs the team's owner= — not drawn.
		if h.Owner != 0 || !h.Online || !h.Interactive {
			return nil
		}
		rp := &sessionReply{host: host, session: session, window: window}
		for _, w := range h.Windows {
			if w.Session == session && w.ID == window {
				rp.queue = w.AgentRuntime() != "" && w.Status == mirror.StatusWaiting
				if rt, ok := w.Spec(); ok && rt.GatedSend {
					e := mirror.SessionView{Online: true, Runtime: w.Runtime, AgentSession: w.AgentSession, AgentSend: w.AgentSend, AgentBind: w.AgentBind}
					if w.AgentSession == "" || mirror.SendBlocked(h, e) != "" {
						return nil
					}
					rp.shown = w.AgentSession
				}
				break
			}
		}
		return rp
	}
	return nil
}

// withQueued settles reply rp's box for the reader of ctx: a waiting
// window's reply is queued only when the send queue is on (else it is sent,
// as before, and the hub's prompt guard says why it was not typed), and its
// box lists the window's messages the queue still holds. A failed read lists
// none.
func (s *Server) withQueued(ctx context.Context, rp *sessionReply) {
	if rp == nil || !rp.queue {
		return
	}
	if s.ext.SendQueue == nil {
		rp.queue = false
		return
	}
	items, err := s.ext.SendQueue.List(ctx, sendqueue.Target{Host: rp.host, Session: rp.session, Window: rp.window})
	if err != nil {
		s.logger.Printf("asks: the queue of %s/%s/%s: %v", rp.host, rp.session, rp.window, err)
		return
	}
	for _, it := range items {
		if it.State.Open() {
			rp.queued = append(rp.queued, it)
		}
	}
}

// withSessionReplies sets the reply target of every waiting window's card in
// items (a mirrored window, not an opencode one: its asks are relayed),
// over hs, and whether its Done can be kept (a store to keep it in). The
// Asks page's renders only (renderAsksPage, its live list).
func (s *Server) withSessionReplies(ctx context.Context, items []attentionItem, hs []mirror.HostView) {
	for i := range items {
		it := &items[i]
		if it.Kind != attentionKindSession || it.openCode != nil || it.card.ref.Host == "" {
			continue
		}
		it.reply = sessionReplyTo(hs, it.card.ref.Host, it.card.ref.Session, it.card.ref.Window)
		s.withQueued(ctx, it.reply)
		it.doneKept = s.ext.WaitDone != nil
	}
}

// asksReplyPlaceholder is a reply box's placeholder.
const asksReplyPlaceholder = "Reply to the session…"

// sessionReplyFormHTML is card key's reply box: a card form gated on a fresh
// sign-in (data-step-up-form, ui.StepUpWhy's sentence) that names the host,
// session and window, and the typed text.
//
//   - A window that is not waiting: it posts to the session page's send
//     route (ui.MirrorSendPath), with a fresh nonce (the route sends one
//     message once).
//   - 🔴 A WAITING WINDOW (rp.queue): it QUEUES the reply (ui.SendQueuePath,
//     the session page's own "Queue for when idle"). Claude Code is at a
//     permission prompt or a question, and a paste now would answer it —
//     the hub refuses one (its prompt guard). The prompt is answered in the
//     session, never here; the queue sends the reply once the window is idle
//     again (internal/sendqueue's Decide), exactly once. The box lists what
//     the queue still holds for the window, each with its Cancel (the
//     queue's own route), and stays on the card (data-asks-stay: a 2xx
//     clears the box and re-reads the feed, never takes the card away).
func sessionReplyFormHTML(key string, rp *sessionReply) string {
	if rp == nil {
		return ""
	}
	esc := html.EscapeString
	box := "reply-" + key
	hidden := func(name, value string) string {
		return `<input type="hidden" name="` + name + `" value="` + esc(value) + `">`
	}
	fields := hidden("host", rp.host) + hidden("session", rp.session)
	if rp.window != "" {
		fields += hidden("window", rp.window)
	}
	if rp.shown != "" {
		fields += hidden(ui.AgentSessionField, rp.shown)
	}
	action, send, extra, hint := ui.MirrorSendPath, "Send", "", ""
	if rp.queue {
		action, send, extra = ui.SendQueuePath, asksQueueWord, ` data-asks-stay data-asks-reply-queue`
		hint = `<p class="text-xs text-fg2" data-asks-queue-hint>` + asksQueueHint + `</p>
`
	} else {
		fields += hidden("nonce", newSendNonce())
	}
	return asksQueuedHTML(key, rp) + `<form method="POST" action="` + action + `" class="flex min-w-0 flex-col gap-2" data-asks-reply data-asks-controls` +
		asksCardFormAttrs(key, action) + extra + ` data-step-up-form data-step-up-why="` + esc(ui.StepUpWhy(stepup.WindowText())) + `">` + fields + `
<label for="` + esc(box) + `" class="sr-only">Reply to the session</label>
<div class="` + ui.AskFormAnswerRowClass + `" data-asks-answer-row><textarea id="` + esc(box) + `" name="text" rows="1" placeholder="` + asksReplyPlaceholder + `" maxlength="` + strconv.Itoa(mirror.MaxPaste) + `" class="` + ui.AskFormAnswerInputClass + `" data-asks-reply-box></textarea>` +
		`<div class="` + ui.AskFormBoxActionsClass + `" data-asks-answer-actions><button type="submit" class="` + ui.AsksCardSendClass + `" data-asks-reply-send>` + send + `</button></div></div>
` + hint + `</form>
`
}

// What a waiting window's reply box says (sessionReplyFormHTML).
const (
	asksQueueWord   = "Queue"
	asksQueueHint   = "Answer the prompt in the session. Your reply is sent once the session is idle again."
	asksQueuedWord  = "Queued"
	asksSendingWord = "Sending"
	asksCancelWord  = "Cancel"
)

// asksQueuedHTML is reply rp's list of the messages the queue holds for its
// window, "" for none: each one's state ("Queued", or "Sending" once the
// queue has claimed it), its text, and — while queued — a Cancel, a button
// joined by form= to its own hidden card form posting to the queue's own
// Cancel route (ui.SendQueueCancelPath), which stays on the card.
func asksQueuedHTML(key string, rp *sessionReply) string {
	if rp == nil || !rp.queue || len(rp.queued) == 0 {
		return ""
	}
	esc := html.EscapeString
	var b, forms strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col gap-1" data-asks-queued-list data-asks-controls>`)
	for _, it := range rp.queued {
		id := strconv.FormatInt(it.ID, 10)
		word := asksQueuedWord
		if it.State == sendqueue.Sending {
			word = asksSendingWord
		}
		b.WriteString(`<div class="flex min-w-0 items-center gap-2 rounded-lg bg-s2 px-3 py-1 text-sm" data-asks-queued="` + id + `" data-state="` + esc(string(it.State)) + `">` +
			`<span class="shrink-0 text-xs font-medium text-fg2" data-asks-queued-state>` + word + `</span>` +
			`<span class="min-w-0 flex-1 truncate" data-asks-queued-text title="` + esc(it.Body) + `">` + esc(mirror.OneLine(it.Body, sendQueuePreview)) + `</span>`)
		if it.State == sendqueue.Queued {
			formID := key + "-cancel-" + id
			cancel := ui.SendQueueCancelPath(it.ID)
			b.WriteString(`<button type="submit" form="` + esc(formID) + `" class="` + ui.AsksSecondaryButtonClass + `" data-asks-queued-cancel>` + asksCancelWord + `</button>`)
			forms.WriteString(`<form id="` + esc(formID) + `" method="POST" action="` + esc(cancel) + `" hidden` + asksCardFormAttrs(key, cancel) + ` data-asks-stay></form>
`)
		}
		b.WriteString("</div>")
	}
	b.WriteString("</div>\n")
	return b.String() + forms.String()
}

// asksWaitDoneHTML is waiting card it's Done: a button that sits in its
// footer, joined by form= to its own hidden card form (so it never carries a
// typed reply), which clears the card from the open list (handleAsksWaitDone)
// for as long as the window keeps waiting the wait it shows (its Since).
func asksWaitDoneHTML(it attentionItem) (button, form string) {
	esc := html.EscapeString
	id := it.Key + "-done"
	button = `<button type="submit" form="` + esc(id) + `" class="` + ui.AsksSecondaryButtonClass + `" data-asks-done>` + asksDoneWord + `</button>`
	form = `<form id="` + esc(id) + `" method="POST" action="` + asksWaitDonePath + `" hidden` + asksCardFormAttrs(it.Key, asksWaitDonePath) + `>` +
		`<input type="hidden" name="key" value="` + esc(it.Key) + `"><input type="hidden" name="since" value="` + strconv.FormatInt(waitSince(it), 10) + `"></form>
`
	return button, form
}

// waitDoneable reports whether item it's card draws Done: a mirrored window
// waiting on the reader (waitingSessionsIn's, its Done keyed there), never an
// opencode window's ask (answered by its relayed answers) or an agent's
// approval card — and only where the Done can be kept (doneKept), and only
// for a wait with a known time. 🔴 A Done names the wait by its status time;
// a window whose host gives none (waitSince 0) would match every later wait
// at 0 too, and its Done would hide that window for good.
func waitDoneable(it attentionItem) bool {
	return it.doneKept && waitSince(it) > 0 && it.Kind == attentionKindSession && it.openCode == nil && it.card.ref.Host != "" && strings.HasPrefix(it.Key, "session-")
}

// asksDoneWord is what a waiting card's Done says.
const asksDoneWord = "Done"

// waitSince is the wait waiting item it shows, as the Done record keys it:
// its Since in Unix milliseconds, 0 for none known.
func waitSince(it attentionItem) int64 {
	if it.Since.IsZero() {
		return 0
	}
	return it.Since.UnixMilli()
}

// waitWindow is waiting item it's window, as a Done names it.
func waitWindow(it attentionItem) waitdone.Window {
	return waitdone.Window{Host: it.card.ref.Host, Session: it.card.ref.Session, Window: it.card.ref.Window}
}

// withoutWaitsDone is items (owner's waiting windows, waitingSessionsIn's)
// without those owner marked Done for the wait they still show (the Done
// store, internal/waitdone: kept across a restart). A window that waits
// again shows a new wait, which no Done names, so its card is back. An item
// session state covers (an episode: its row has its own Dismiss) is never
// left out. No store, or a failed read: every item stays (never hides one).
func (s *Server) withoutWaitsDone(ctx context.Context, owner int64, items []attentionItem, covered func(attentionItem) bool) []attentionItem {
	if s.ext.WaitDone == nil || len(items) == 0 {
		return items
	}
	// The store is read only when an item could be Done (a window with a
	// wait time that session state does not cover): with session state on,
	// every keyable waiting window is an episode row, so a count or a badge
	// poll reads nothing here.
	candidate := false
	for _, it := range items {
		if it.Kind == attentionKindSession && waitSince(it) > 0 && !covered(it) {
			candidate = true
			break
		}
	}
	if !candidate {
		return items
	}
	done, err := s.ext.WaitDone.List(ctx, owner)
	if err != nil {
		s.logger.Printf("asks: the Done windows: %v", err)
		return items
	}
	if len(done) == 0 {
		return items
	}
	out := items[:0:0]
	for _, it := range items {
		since, ok := done[waitWindow(it)]
		if ok && it.Kind == attentionKindSession && since == waitSince(it) && !covered(it) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// handleAsksWaitDone is POST /asks/sessions/done (key, since): the
// reader's Done of a waiting window's card. The window is the reader's own
// and waiting that wait NOW (read as the reader, so another owner's key is
// not found), else 404. A card's post is answered 204 (the card leaves); a
// plain form goes back to the page.
func (s *Server) handleAsksWaitDone(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil || s.ext.Mirror == nil || s.ext.WaitDone == nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	key := r.PostFormValue("key")
	since, err := strconv.ParseInt(r.PostFormValue("since"), 10, 64)
	owner := requestOwner(r.Context())
	// A wait with no known time is never Done (waitDoneable): refused.
	if key == "" || err != nil || since <= 0 || owner <= 0 {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	var doneIt attentionItem
	found := false
	for _, it := range s.waitingSessions(r.Context()) {
		if it.Key == key && it.Kind == attentionKindSession && waitSince(it) == since {
			doneIt, found = it, true
			break
		}
	}
	if !found {
		s.asksInlineGone(w, r, "That session is no longer waiting on you.")
		return
	}
	if err := s.ext.WaitDone.Mark(r.Context(), waitWindow(doneIt), since); err != nil {
		s.logger.Printf("asks: mark %s Done: %v", key, err)
		http.Error(w, "could not mark it done", http.StatusInternalServerError)
		return
	}
	// The queue's diff clears the card's notification and every open page
	// re-reads its list.
	s.attentionMirrorChanged(owner)
	s.attentionChanged(owner, key)
	s.asksInlineDone(w, r)
}

// asksInlineDone answers an inline action that was taken: 204 to a card's
// post, else back to the Asks page.
func (s *Server) asksInlineDone(w http.ResponseWriter, r *http.Request) {
	if asksCardRequest(r) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, attentionPath, http.StatusSeeOther)
}

// asksInlineFailed answers an inline action the server could not take: 500
// with why — the card's error fragment, or the page with the problem.
func (s *Server) asksInlineFailed(w http.ResponseWriter, r *http.Request, why string) {
	if asksCardRequest(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(ui.AsksCardErrorHTML(why)))
		return
	}
	s.renderAttentionPage(w, r, http.StatusInternalServerError, why)
}

// asksInlineGone answers an inline action on a card that is no longer there:
// 404 with why — the card's error fragment, or the page with the problem.
func (s *Server) asksInlineGone(w http.ResponseWriter, r *http.Request, why string) {
	if asksCardRequest(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(ui.AsksCardErrorHTML(why)))
		return
	}
	s.renderAttentionPage(w, r, http.StatusNotFound, why)
}

// handleAsksEpisodeDismiss is POST /asks/episodes/{id}/dismiss: a
// stalled row's Dismiss. The episode is the reader's own and open (read
// under their row-level security), else 404. It ends as opening the session
// ends it (endEpisodeViewed): the stop it shows is handled, and not reopened
// while the session sits on it.
func (s *Server) handleAsksEpisodeDismiss(w http.ResponseWriter, r *http.Request) {
	if !s.sessionStateOn() {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	owner := requestOwner(r.Context())
	if err != nil || id <= 0 || owner <= 0 {
		s.asksInlineGone(w, r, "No such session.")
		return
	}
	ep, ok, err := s.ext.Episodes.Get(r.Context(), id)
	if err != nil {
		s.logger.Printf("session state: dismiss episode %d: %v", id, err)
		http.Error(w, "could not read the session", http.StatusInternalServerError)
		return
	}
	if !ok || ep.Owner != owner || !ep.EndedAt.IsZero() {
		s.asksInlineGone(w, r, "That session is no longer stalled.")
		return
	}
	if err := s.endEpisodeViewed(r.Context(), ep, s.episodeStreakNow(r.Context(), ep)); err != nil {
		// Not dismissed: the card says so (its error slot), never a 204.
		s.asksInlineFailed(w, r, "Could not dismiss it. Try again.")
		return
	}
	s.asksInlineDone(w, r)
}

// episodeStreakNow is episode ep's session's streak now, as the state pass
// keys it ("" when it cannot be read: the stored one is kept).
func (s *Server) episodeStreakNow(ctx context.Context, ep sessionstate.Episode) string {
	switch ep.Kind {
	case sessionstate.KindMirror:
		if s.ext.Mirror == nil || ep.Host == "" || ep.TmuxSession == "" || ep.Window == "" {
			return ""
		}
		return windowStreakKey(s.ext.Mirror.AgentState(ctx, ep.Host, ep.TmuxSession, ep.Window))
	case sessionstate.KindAgent:
		if s.ext.Agents == nil || ep.ChatSessionID <= 0 {
			return ""
		}
		last, err := s.ext.Agents.ListRecentChatMessages(ctx, ep.ChatSessionID, 1)
		if err != nil || len(last) == 0 {
			return ""
		}
		return agentStreakKey(last[len(last)-1])
	}
	return ""
}

// episodeActions are a stalled row's controls (episodeCardHTML): a reply
// box, Stop and Dismiss with their forms, each "" for none.
type episodeActions struct {
	reply, stop, dismiss, forms string
}

// episodeRowActions is row r's controls for its reader: none for a team's
// episode (its row is the team's: a member opens it to act); else Dismiss,
// a reply box for a mirrored window the reader may type into, and Stop for
// an agent's conversation when agents can be stopped here (the agent page's
// own Stop route, its row dismissed after it).
func (s *Server) episodeRowActions(r episodeRow) episodeActions {
	if !r.own || r.ep.ID <= 0 {
		return episodeActions{}
	}
	esc := html.EscapeString
	var a episodeActions
	dismissURL := asksEpisodeDismissURL(r.ep.ID)
	dismissForm := r.key + "-dismiss"
	a.dismiss = `<button type="submit" form="` + esc(dismissForm) + `" class="` + ui.AsksSecondaryButtonClass + `" data-asks-episode-dismiss>` + askDismissWord + `</button>`
	a.forms = `<form id="` + esc(dismissForm) + `" method="POST" action="` + esc(dismissURL) + `" hidden` + asksCardFormAttrs(r.key, dismissURL) + `></form>
`
	a.reply = sessionReplyFormHTML(r.key, r.reply)
	if r.ep.Kind == sessionstate.KindAgent && r.ep.AgentID > 0 && s.lifecycleServed() {
		stopForm := r.key + "-stop"
		stopURL := "/agents/" + strconv.FormatInt(r.ep.AgentID, 10) + "/stop"
		a.stop = `<button type="submit" form="` + esc(stopForm) + `" class="` + ui.AsksSecondaryButtonClass + `" data-asks-episode-stop>` + asksStopWord + `</button>`
		// data-asks-then: once the stop is taken, the feed's script posts the
		// row's Dismiss too, so the stopped session's row does not come back
		// with the next refresh while the state pass has yet to see it gone.
		a.forms += `<form id="` + esc(stopForm) + `" method="POST" action="` + esc(stopURL) + `" hidden` + asksCardFormAttrs(r.key, stopURL) + ` data-asks-then="` + esc(dismissURL) + `"></form>
`
	}
	return a
}

// asksStopWord is what a stalled agent's Stop says.
const asksStopWord = "Stop"
