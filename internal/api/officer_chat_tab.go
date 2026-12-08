package api

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER PAGE'S CHAT TAB: the person's chat with the officer, drawn by
// THE standard chat log (ui.ChatLogBody: the agent page's bubbles, tool calls
// as chips) for its chat session (operatorChatSession: the session keyed by
// officers.ChatSessionKey(OperatorChatID(uid, owner, id)), on one of its own
// instances), on its own surface (ui.ChatSurfaceOfficer), with its asks and
// the work after each answer drawn in time among the messages
// (officer_chat_asks.go), then its confirm cards and whether it is answering.
//
//	GET /officers/{officer}/chat-log   the log's partial (htmx), as the page draws it
//
// 🔴 WHY ITS OWN DOOR AND NOT /ui/agents/{name}/chat-log: that door reads the
// agent and its session as the VIEWER, and an officer's instance and its chat
// session are the officer OWNER's (a team's, for a team officer), read under
// its officer principal (operatorChatSession). This door is scoped to the
// officer — the person must manage it (sc.Manage), exactly as the chat's POST
// is — and draws the same partial from the same renderer.
//
// LIVE WITHOUT A RELOAD: the log re-reads itself every few seconds while a
// turn is answering (it carries data-chat-working) and slowly otherwise while
// the tab is on screen, so a reply, a chief's message or a new card appears
// with no reload. Sending still posts the form to POST /officers/{id}/chat —
// the officer's own chat lane (runOperatorChat), never the agent page's
// socket — and lands back on this tab (chat-sent).
// ---------------------------------------------------------------------------

// officerChatLogID is the Chat tab's log container.
const officerChatLogID = "officer-chat-log"

// officerChatAvailable reports whether the viewer may chat with officer v
// here: they manage it, and it is a builtin officer (whether it can answer
// now is officerChatOfficer's to say).
func (s *Server) officerChatAvailable(sc officerScope, v declaredOfficerView) bool {
	return sc.Manage && v.Backend == officers.BackendBuiltin
}

// officerChatOfficer is operatorChatOfficer for the Chat tab: also "not
// running" when this server runs no officers at all.
func (s *Server) officerChatOfficer(sc officerScope, v declaredOfficerView) (officers.Officer, string, bool) {
	if s.officerRT == nil {
		return officers.Officer{}, "It is not running, so it cannot chat: it has nowhere to run.", false
	}
	return s.operatorChatOfficer(sc.Owner, v.ID)
}

// officerChatLogPath is officer id's chat-log partial in scope sc.
func officerChatLogPath(sc officerScope, id string) string {
	return officerHref(sc, id, "/chat-log")
}

// officerChatTabHTML is the Chat tab of officer v's page for the viewer: the
// log (officerChatLogHTML, live) and the composer, or why there is no chat.
func (s *Server) officerChatTabHTML(r *http.Request, sc officerScope, v declaredOfficerView) string {
	esc := html.EscapeString
	var b strings.Builder
	// One column (a conversation and its box), capped at the prose measure:
	// on the wide nav column a chat at full width is unreadable.
	b.WriteString(`<section class="` + adminCard + ` ` + ui.ProseWidthClass + `" id="` + officerChatSectionID + `"><h2 class="text-base font-semibold text-fg">Chat with it</h2>`)
	switch {
	case v.Backend != officers.BackendBuiltin:
		b.WriteString(`<p class="text-sm text-fg2" data-chat-unavailable>Its queue is in its HQ: chat with it there.</p></section>`)
		return b.String()
	case !sc.Manage:
		b.WriteString(`<p class="text-sm text-fg2" data-chat-unavailable>` + esc(TeamOfficerManagerOnly) + `</p></section>`)
		return b.String()
	}
	o, why, ok := s.officerChatOfficer(sc, v)
	if !ok {
		b.WriteString(`<p class="text-sm text-fg2" data-chat-unavailable>` + esc(why) + `</p></section>`)
		return b.String()
	}
	src := esc(officerChatLogPath(sc, v.ID))
	// Re-read every 3 s while it answers (or works an item after your answer:
	// officer_chat_asks.go), every 20 s otherwise while this tab is on
	// screen, and as soon as an ask is answered or raised anywhere (the
	// page's event stream); never while the page is hidden.
	trigger := `every 3s [document.visibilityState==='visible' && !this.closest('[hidden]') && !!this.querySelector('[data-chat-working]')], ` +
		`every 20s [document.visibilityState==='visible' && !this.closest('[hidden]')], ` +
		`sse:` + EventAttentionChanged + `[document.visibilityState==='visible' && !this.closest('[hidden]')] from:body delay:500ms`
	b.WriteString(`<div id="` + officerChatLogID + `" class="flex min-w-0 flex-col gap-3" hx-get="` + src + `" hx-trigger="` + esc(trigger) +
		`" hx-swap="innerHTML" data-officer-chat-log="` + src + `">`)
	b.WriteString(s.officerChatLogHTML(r.Context(), sc, v, o))
	b.WriteString(`</div>`)
	// The messages' time labels, kept current in the reader's own zone, and
	// a tap's date and time (ui chat_time.go): this is a chat view too.
	b.WriteString(ui.ChatTimeScriptHTML())
	name := ui.OfficerPlainName(v.Name, v.ID)
	b.WriteString(`<form method="POST" action="` + esc(officersPagePath+"/"+url.PathEscape(v.ID)+"/chat") + `" class="flex flex-col gap-2" data-chat-form>` + sc.ownerField() + `
<label for="officer-chat-message" class="sr-only">Message to ` + esc(name) + `</label>
<textarea id="officer-chat-message" name="message" rows="3" maxlength="` + strconv.Itoa(operatorChatMaxRunes) + `" class="` + adminInput + `" placeholder="Message ` + esc(name) + `"></textarea>
<button type="submit" class="` + adminButton + ` ` + ui.OfficerRowButtonClass + `">Send</button></form></section>`)
	return b.String()
}

// officerChatLogHTML is the Chat tab's log for the viewer and officer o (v
// on the page): the standard chat log of their chat session (empty: the
// officer's own empty line), its confirm cards, and whether it is answering
// your last message or why it could not.
func (s *Server) officerChatLogHTML(ctx context.Context, sc officerScope, v declaredOfficerView, o officers.Officer) string {
	esc := html.EscapeString
	uid := authz.MustFrom(ctx).UserID
	chatID := officers.OperatorChatID(uid, o.Owner, o.ID)
	lv := ui.AgentDetailView{Status: "running", Surface: ui.ChatSurfaceOfficer}
	var msgs []agents.ChatMessage
	if sess, a, octx, ok := s.operatorChatSession(ctx, o, chatID); ok {
		var err error
		msgs, err = s.ext.Agents.ListRecentChatMessages(octx, sess.ID, chatHistoryCap)
		if err != nil {
			s.logger.Printf("officers: %s: read chat %s's messages for its tab: %v", o.ID, chatID, err)
		}
		lv.Name, lv.ActiveSessionID, lv.Messages = a.Name, sess.ID, officerChatLines(chatLinesOf(msgs))
	}
	// Its asks and the work after each answer (officer_chat_asks.go), in time
	// among the messages. A chat read only to its newest messages draws no
	// row older than the oldest of them: it would sit above messages not drawn.
	rows := s.officerChatTrail(ctx, sc, v.ID, uid, s.officerNow())
	if len(msgs) >= chatHistoryCap && len(msgs) > 0 {
		kept := rows[:0]
		for _, r := range rows {
			if !r.at.Before(msgs[0].CreatedAt) {
				kept = append(kept, r)
			}
		}
		rows = kept
	}
	lv.Inserts = chatInserts(msgs, rows)
	var b strings.Builder
	body, _, err := ui.ChatLogBody(lv)
	if err != nil {
		s.logger.Printf("officers: render %s's chat log: %v", o.ID, err)
		b.WriteString(`<p class="text-sm text-fg2">Its chat could not be drawn just now.</p>`)
	} else {
		b.WriteString(`<div class="flex min-w-0 flex-col gap-3" data-chat-log>` + string(body) + `</div>`)
	}
	cards, err := s.officerStore.ChatCards(ctx, sc.Owner, v.ID, operatorChatCardsShown)
	if err != nil {
		s.logger.Printf("officers: read user %d's confirm cards with %s: %v", uid, v.ID, err)
	}
	if len(cards) > 0 {
		b.WriteString(`<ol class="flex flex-col gap-2" data-chat-cards>`)
		for _, c := range cards {
			b.WriteString(s.chatCardHTML(ctx, sc, c))
		}
		b.WriteString(`</ol>`)
	}
	if t, ok := s.officerChats.get(operatorChatKey(o, chatID)); ok {
		switch {
		case t.running:
			b.WriteString(`<p class="text-sm text-fg2" role="status" data-chat-working>Answering…</p>`)
		case t.failed != "":
			b.WriteString(`<p class="text-sm text-st-error-fg" role="status" data-chat-failed>` + esc(t.failed) + `</p>`)
		}
	}
	return b.String()
}

// officerChatLines is a chat's lines as the Chat tab shows them: the person's
// first turn without muster's header (operatorChatHeader), and a chief's
// message without its mark, named "Your chief" (operatorChatMessages' rule,
// for the standard log).
func officerChatLines(lines []ui.ChatLine) []ui.ChatLine {
	for i, l := range lines {
		if l.Role != "user" || (l.Kind != "" && l.Kind != "text") {
			continue
		}
		if _, after, found := strings.Cut(l.Content, operatorChatHeaderEnd); found {
			l.Content = after
		}
		if after, found := strings.CutPrefix(l.Content, chiefChatMark); found {
			l.Content, l.Typer = after, "Your chief"
		}
		lines[i] = l
	}
	return lines
}

// handleOfficerChatLog is GET /officers/{officer}/chat-log: the Chat tab's
// log, for its live re-read. Only someone who may chat with it reads it; any
// other — another person, a team member who does not manage it — gets the
// officer-not-found 404.
func (s *Server) handleOfficerChatLog(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.scopeFor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	v, found, err := s.officerView(ctx, sc.Owner, r.PathValue("officer"))
	if err != nil {
		s.logger.Printf("officers: read officer %s of %d for its chat log: %v", r.PathValue("officer"), sc.Owner, err)
		http.Error(w, "could not load the chat", http.StatusInternalServerError)
		return
	}
	if !found || !s.officerChatAvailable(sc, v) {
		http.NotFound(w, r)
		return
	}
	body := ""
	if o, why, ok := s.officerChatOfficer(sc, v); ok {
		body = s.officerChatLogHTML(ctx, sc, v, o)
	} else {
		body = `<p class="text-sm text-fg2" data-chat-unavailable>` + html.EscapeString(why) + `</p>`
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(body))
}
