package api

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER PAGE'S CHAT TAB: the person's chat with the officer, drawn by
// THE AGENT CHAT in officer mode (ui.OfficerChatPane: the agent page's
// #chat-log — its bubbles, its tool calls as chips and their groups, its
// follow and "New messages", its working row — and THE composer) for its chat
// session (operatorChatSession: the session keyed by
// officers.ChatSessionKey(OperatorChatID(uid, owner, id)), on one of its own
// instances), on its own surface (ui.ChatSurfaceOfficer). Above the
// conversation, in a slot of their own, its asks and the work after each
// answer, newest first (officer_chat_asks.go); at its end, its confirm cards
// and why its last turn failed (officerChatTail).
//
//	GET /officers/{officer}/chat-log         the log's partial (htmx), as the page draws it
//	GET /officers/{officer}/chat-questions   the questions slot's (htmx)
//
// 🔴 WHY ITS OWN DOORS AND NOT /ui/agents/{name}/chat-log: that door reads the
// agent and its session as the VIEWER, and an officer's instance and its chat
// session are the officer OWNER's (a team's, for a team officer), read under
// its officer principal (operatorChatSession). These doors are scoped to the
// officer — the person must manage it (sc.Manage), exactly as the chat's POST
// is — and draw the same partial from the same renderer.
//
// LIVE WITHOUT A RELOAD, AND NO POLLING WHILE IDLE: the log re-reads itself
// as an agent's does (ui chatLogTrigger), keyed on its chat's turn event
// (officerChatTurnMoved: EventChatTurn, sent when a turn starts and when it
// ends), and on the composer's own send (mv-sent). A re-read whose log is
// unchanged is answered 204 (ui.ChatLogVersionHeader), as an agent's. Whether
// it is working is the server's count of the chat's turns (sessionTurns,
// counted by runOperatorChat), so a reload mid-turn still says so. The
// questions re-read on their own (ui.OfficerQuestionsTrigger). Sending goes
// through THE composer (ui.OfficerChatComposer) to POST /officers/{id}/chat —
// the officer's own chat lane (runOperatorChat), never the agent page's
// socket — without leaving the page; without script the browser posts the
// same form and lands back on this tab (chat-sent).
// ---------------------------------------------------------------------------

// officerChatInputID is the Chat tab composer's message box (the composer's
// own id: ui.OfficerChatComposer draws THE composer).
const officerChatInputID = "mv-input"

// officerChatAvailable reports whether the viewer may chat with officer v
// here: they manage it, and it is a builtin officer (whether it can answer
// now is officerChatOfficer's to say).
func (s *Server) officerChatAvailable(sc officerScope, v declaredOfficerView) bool {
	return officerChatAvailableTo(sc, v)
}

// officerChatAvailableTo is officerChatAvailable's rule: ONE rule for the
// chat and for a run opened as one (openRun).
func officerChatAvailableTo(sc officerScope, v declaredOfficerView) bool {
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

// officerChatReadPath is officer id's chat read mark in scope sc (POST).
func officerChatReadPath(sc officerScope, id string) string {
	return officerHref(sc, id, "/chat/read")
}

// officerChatQuestionsPath is officer id's questions-slot partial in scope sc.
func officerChatQuestionsPath(sc officerScope, id string) string {
	return officerHref(sc, id, "/chat-questions")
}

// officerChatTabHTML is the Chat tab of officer v's page for the viewer: the
// agent chat in officer mode (ui.OfficerChatPane), or why there is no chat.
func (s *Server) officerChatTabHTML(r *http.Request, sc officerScope, v declaredOfficerView) string {
	esc := html.EscapeString
	ctx := r.Context()
	// Why there is no chat: a card that says so.
	unavailable := func(why string) string {
		return `<section class="` + adminCard + ` ` + ui.ProseWidthClass + `" id="` + officerChatSectionID + `"><h2 class="text-base font-semibold text-fg">Chat with it</h2>` +
			`<p class="text-sm text-fg2" data-chat-unavailable>` + esc(why) + `</p></section>`
	}
	switch {
	case v.Backend != officers.BackendBuiltin:
		return unavailable("Its queue is in its HQ: chat with it there.")
	case !sc.Manage:
		return unavailable(TeamOfficerManagerOnly)
	}
	o, why, ok := s.officerChatOfficer(sc, v)
	if !ok {
		return unavailable(why)
	}
	// On one of its runs (?run=: officer_run_chat.go) — its conversation, then
	// the person's follow-up on it — else the person's own chat. A run they
	// may not open is their own chat, saying so.
	run, named, onRun := s.officerRunFromRequest(ctx, r, sc, v)
	var lv ui.AgentDetailView
	if onRun {
		lv = s.officerRunChatLogView(ctx, sc, v, o, run)
	} else {
		lv = s.officerChatLogView(ctx, sc, v, o)
	}
	name := ui.OfficerPlainName(v.Name, v.ID)
	// THE composer, with every tool an agent's message box has
	// (withComposerTools: the nonce, the microphone, the paperclip), its
	// Send drawn at once in the conversation (the pane sets its Log) — the
	// paperclip muted where its instances cannot fetch a file's link
	// (officerChatAttach).
	cv := officerChatAttach(s.withComposerTools(ui.ComposerView{SendPath: officerChatPath(v.ID), Placeholder: "Message " + name, Aria: "Message to " + name,
		DraftKey: ui.OfficerChatDraftKey(authz.MustFrom(ctx).UserID, sc.Owner, v.ID)}), s.officerRT.chatFilesReach())
	if sc.Team {
		cv.Extra = []ui.ComposerField{{Name: "owner", Value: strconv.FormatInt(sc.Owner, 10)}}
	}
	logSrc, questionsSrc, readPath := officerChatLogPath(sc, v.ID), officerChatQuestionsPath(sc, v.ID), officerChatReadPath(sc, v.ID)
	questions := s.officerChatQuestionsHTML(ctx, sc, v.ID)
	if onRun {
		// The follow-up's own: its message box (its draft kept apart), its
		// log and head (the run's card, in the questions' slot), no read
		// mark (the tab's dot is the person's chat's), and no paperclip (a
		// file reaches only the person's own chat: officer_chat_files.go).
		q := "&" + officerRunParam + "=" + strconv.FormatInt(run.ID, 10)
		if !sc.Team {
			q = "?" + q[1:]
		}
		cv.Extra = append(cv.Extra, ui.ComposerField{Name: officerRunParam, Value: strconv.FormatInt(run.ID, 10)})
		cv.DraftKey += ":run-" + strconv.FormatInt(run.ID, 10)
		cv.Placeholder, cv.Aria = "Follow up on this run", "Follow-up to "+name+" on this run"
		cv.Upload, cv.UploadOff, cv.UploadOffWhy = "", true, officerRunAttachOffWords
		logSrc, questionsSrc, readPath = logSrc+q, questionsSrc+q, ""
		questions = s.runCardHTML(ctx, sc, v, run)
	} else if named {
		questions = `<p class="text-sm text-fg2" role="status" data-run-gone>` + html.EscapeString(officerRunGoneWords) + `</p>` + questions
	}
	if r.URL.Query().Get("notice") == "chat-sent" {
		// The browser's own send landed here: the box's draft lets it go
		// (composer_draft.go settles a hand-off by an OK notice).
		cv.Notice, cv.NoticeOK = officerChatSentWords, true
	}
	lv.Officer = &ui.OfficerChatMode{
		LogSrc:       logSrc,
		EventID:      officerChatEventID(o),
		Composer:     cv,
		QuestionsSrc: questionsSrc,
		ReadPath:     readPath,
		Questions:    questions,
	}
	var b strings.Builder
	if err := ui.OfficerChatPane(lv).Render(&b); err != nil {
		s.logger.Printf("officers: render %s's chat tab: %v", v.ID, err)
		return unavailable("Its chat could not be drawn just now.")
	}
	return b.String()
}

// officerChatAttachOffWords is the officer chat's muted paperclip, where its
// instances cannot fetch a file's link: why, in plain words.
const officerChatAttachOffWords = "It can't open files attached here: where it runs, it can't reach the link a file is sent as."

// officerChatAttach is the Chat tab composer c's paperclip for an officer
// whose instances can (reach) or cannot fetch a file attached in its chat
// (officerRuntime.chatFilesReach: a public link, or — egress-locked —
// muster's connect surface, officer_chat_files.go; both read off the
// configuration their pods are built with). 🔴 A FILE IS SENT AS A LINK ON
// muster's PUBLIC URL (docs/uploads.md), AND AN EGRESS-LOCKED POD REACHES ONLY
// muster's CONNECT PORT (agentspec.claudeCodeNetworkFor): where that port is
// not offered either, the paperclip would hand the officer a file it cannot
// open, so it is muted, saying why (ComposerView.UploadOffWhy) — whether or
// not the server has attachments, since turning them on would not change it.
// Where it can fetch the file, c is unchanged (the live paperclip, or the
// feature-off one).
func officerChatAttach(c ui.ComposerView, reach bool) ui.ComposerView {
	if !reach {
		c.Upload, c.UploadOff, c.UploadOffWhy = "", true, officerChatAttachOffWords
	}
	return c
}

// officerChatPath is officer id's chat route (POST: a message to it).
func officerChatPath(id string) string { return officersPagePath + "/" + url.PathEscape(id) + "/chat" }

// officerChatSentWords is what a message the browser sent itself lands with.
const officerChatSentWords = "Sent. It answers below in a moment."

// officerChatEventID is the id EventChatTurn carries for the person's chat
// with officer o (officerChatTurnMoved): it names the officer by owner and id,
// and a "/" no agent name holds, so an agent page's own chat.turn filter
// (ui chatLogTrigger) never matches it.
func officerChatEventID(o officers.Officer) string {
	return "officer-chat/" + strconv.FormatInt(o.Owner, 10) + "/" + o.ID
}

// officerChatSessionKey is the session key of person uid's chat with o: the
// key its turns are counted under (sessionTurns), whether or not its session
// exists yet.
func officerChatSessionKey(uid int64, o officers.Officer) string {
	return officers.ChatSessionKey(personOfficerChat(uid, o).id)
}

// officerChatLogView is the Chat tab's log for the viewer and officer o (v on
// the page), as ui.ChatLogBody draws it: the standard chat log of their chat
// session (empty: the officer's own empty line and its starter prompts), its
// live half as every log has it (withChatLogLive: whether a turn is running,
// the page cards, the mentions), and at its end the officer's confirm cards
// and why its last turn failed (officerChatTail).
func (s *Server) officerChatLogView(ctx context.Context, sc officerScope, v declaredOfficerView, o officers.Officer) ui.AgentDetailView {
	return s.officerChatLogViewOf(ctx, sc, v, o, personOfficerChat(authz.MustFrom(ctx).UserID, o))
}

// officerChatLogViewOf is officerChatLogView for one of the viewer's chats
// with o (their own, or a follow-up on one of its runs: no starter prompts
// there — it opens on the run).
func (s *Server) officerChatLogViewOf(ctx context.Context, sc officerScope, v declaredOfficerView, o officers.Officer, chat officerChat) ui.AgentDetailView {
	chatID := chat.id
	lv := ui.AgentDetailView{Status: "running", Surface: ui.ChatSurfaceOfficer}
	// Before its first turn is stored the chat has no session; its turns are
	// still counted under its key.
	session := agents.ChatSession{SessionKey: officers.ChatSessionKey(chatID)}
	if sess, a, octx, ok := s.operatorChatSession(ctx, o, chatID); ok {
		msgs, err := s.ext.Agents.ListRecentChatMessages(octx, sess.ID, chatHistoryCap)
		if err != nil {
			s.logger.Printf("officers: %s: read chat %s's messages for its tab: %v", o.ID, chatID, err)
		}
		lv.Name, lv.ActiveSessionID, lv.Messages = a.Name, sess.ID, officerChatLines(chatLinesOf(operatorChatRows(msgs)))
		session = sess
	}
	turn, inTurn := s.officerChats.get(operatorChatKey(o, chatID))
	if inTurn {
		lv.Messages = withTurnShown(lv.Messages, turn)
	}
	if len(lv.Messages) == 0 && chat.run == nil {
		// Its type's starter prompts, in its empty chat: a tap fills the
		// composer's box (#mv-input), the person sends.
		lv.Starters, lv.StarterTarget = s.officerStarterPrompts(ctx, sc.Owner, v.ID), officerChatInputID
	}
	s.withChatLogLive(ctx, &lv, session)
	lv.Tail = s.officerChatTail(ctx, sc, v, turn, inTurn)
	return lv
}

// officerChatTail is the end of the officer's conversation: its confirm cards
// and, when the viewer's last turn failed, why. nil for neither.
func (s *Server) officerChatTail(ctx context.Context, sc officerScope, v declaredOfficerView, turn operatorChatTurn, inTurn bool) g.Node {
	var b strings.Builder
	cards, err := s.officerStore.ChatCards(ctx, sc.Owner, v.ID, operatorChatCardsShown)
	if err != nil {
		s.logger.Printf("officers: read user %d's confirm cards with %s: %v", authz.MustFrom(ctx).UserID, v.ID, err)
	}
	if len(cards) > 0 {
		b.WriteString(`<ol class="flex flex-col gap-2" data-chat-cards>`)
		for _, c := range cards {
			b.WriteString(s.chatCardHTML(ctx, sc, c))
		}
		b.WriteString(`</ol>`)
	}
	if inTurn && !turn.running && turn.failed != "" {
		b.WriteString(`<p class="text-sm text-st-error-fg" role="status" data-chat-failed>` + html.EscapeString(turn.failed) + `</p>`)
	}
	if b.Len() == 0 {
		return nil
	}
	return g.Raw(b.String())
}

// officerChatQuestionsHTML is the questions slot's content: the officer's
// asks the viewer may read and the work after each answer
// (officer_chat_asks.go), newest first; "" for none.
func (s *Server) officerChatQuestionsHTML(ctx context.Context, sc officerScope, officer string) string {
	return chatQuestionsHTML(s.officerChatTrail(ctx, sc, officer, authz.MustFrom(ctx).UserID, s.officerNow()))
}

// turnShownSkew is how much earlier than its turn's start a stored message
// may be dated and still be that turn's (the database's clock against this
// replica's).
const turnShownSkew = 2 * time.Second

// withTurnShown is lines with this replica's latest turn of the chat (t) at
// the end, as the person's message, while the lane has not stored it — so
// the message a person sent is in the conversation at once and stays there
// (the composer's pending bubble is settled by it: ui.OfficerChatComposer),
// whether the turn is still waiting for an instance to come up, running, or
// failed (its reason is drawn under it). 🔴 A STORED MESSAGE IS THE TURN'S
// ONLY WHEN IT IS DATED FROM THE TURN'S START ON (less turnShownSkew) AND
// SAYS THE SAME WORDS: an earlier message of the same words (a second "yes")
// is not this one. Both are read as the tab draws them (operatorChatWords:
// the stored one with its header cut, the turn's held without one).
func withTurnShown(lines []ui.ChatLine, t operatorChatTurn) []ui.ChatLine {
	if strings.TrimSpace(t.text) == "" {
		return lines
	}
	// The words as sent (no header: the lane adds it to a first turn on its
	// way to the instance), drawn as the stored message is (operatorChatWords).
	turn := ui.ChatLine{Role: "user", Kind: "text", Content: t.text, At: t.started}
	if words, chief := chiefChatWords(t.text); chief {
		turn.Content, turn.Typer = words, "Your chief"
	}
	since := t.started.Add(-turnShownSkew)
	for _, l := range lines {
		if l.Role == "user" && (l.Kind == "" || l.Kind == "text") && !l.At.Before(since) && l.Content == turn.Content {
			return lines
		}
	}
	return append(lines, turn)
}

// officerChatLines is a chat's lines as the Chat tab shows them: the person's
// first turn without muster's header (officers.OperatorChatHeader), and a chief's
// message without its mark, named "Your chief" (operatorChatMessages' rule,
// for the standard log).
func officerChatLines(lines []ui.ChatLine) []ui.ChatLine {
	for i, l := range lines {
		if l.Role != "user" || (l.Kind != "" && l.Kind != "text") {
			continue
		}
		var chief bool
		if l.Content, chief = operatorChatWords(l.Content); chief {
			l.Typer = "Your chief"
		}
		lines[i] = l
	}
	return lines
}

// officerChatTabRead is the shared start of the Chat tab's partials: the
// scope and the officer, when the viewer may chat with it (else answered: the
// officer-not-found 404, as for any other person or a team member who does
// not manage it). what names the partial in a log line.
func (s *Server) officerChatTabRead(w http.ResponseWriter, r *http.Request, what string) (officerScope, declaredOfficerView, bool) {
	sc, ok := s.scopeFor(w, r)
	if !ok {
		return sc, declaredOfficerView{}, false
	}
	v, found, err := s.officerView(r.Context(), sc.Owner, r.PathValue("officer"))
	if err != nil {
		s.logger.Printf("officers: read officer %s of %d for its %s: %v", r.PathValue("officer"), sc.Owner, what, err)
		http.Error(w, "could not load the chat", http.StatusInternalServerError)
		return sc, v, false
	}
	if !found || !s.officerChatAvailable(sc, v) {
		http.NotFound(w, r)
		return sc, v, false
	}
	return sc, v, true
}

// handleOfficerChatLog is GET /officers/{officer}/chat-log: the Chat tab's
// log, for its live re-read — #chat-log's inside, as ui.ChatLogBody draws it,
// with its version; a re-read that sends the version it holds and would get
// the same log is answered 204 (no swap), as an agent's chat log is.
func (s *Server) handleOfficerChatLog(w http.ResponseWriter, r *http.Request) {
	sc, v, ok := s.officerChatTabRead(w, r, "chat log")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	o, why, ok := s.officerChatOfficer(sc, v)
	if !ok {
		writeOfficerChatUnavailable(w, why)
		return
	}
	lv := s.officerChatLogView(r.Context(), sc, v, o)
	if run, named, ok := s.officerRunFromRequest(r.Context(), r, sc, v); ok {
		lv = s.officerRunChatLogView(r.Context(), sc, v, o, run)
	} else if named {
		// A run the person may not open (or no longer here): nothing of it.
		http.NotFound(w, r)
		return
	}
	body, version, err := ui.ChatLogBody(lv)
	if err != nil {
		s.logger.Printf("officers: render %s's chat log: %v", o.ID, err)
		http.Error(w, "could not render the chat", http.StatusInternalServerError)
		return
	}
	w.Header().Set(ui.ChatLogVersionHeader, version)
	if r.Header.Get(ui.ChatLogVersionHeader) == version {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body)
}

// THE OFFICER CHAT'S OWN UNREAD MARK. A reply of the officer's that the
// person has not seen draws a dot on the page's Chat tab (officerChatUnread);
// showing the tab marks the chat read (handleOfficerChatRead, from the pane's
// script). 🔴 NO BELL ENTRY AND NO PUSH (operator decision: no pushes but
// decisions): the notifications never count an officer chat lane
// (agents.notAnOfficerChatLane), so this tab's dot is the one place a reply
// waiting shows. The mark is the chat session's own read_at, and the dot is
// ListChats' unread rule (agents.unreadReply: an assistant TEXT row written
// after it) — the person's own chat only, so no one else ever sees it.

// officerChatSessionOf is the viewer's chat session with officer v of scope
// sc, its agent and the context to read it in; ok false when there is none
// (no chat yet, or the viewer may not chat with it here).
func (s *Server) officerChatSessionOf(ctx context.Context, sc officerScope, v declaredOfficerView) (agents.ChatSession, agents.Agent, context.Context, bool) {
	if !s.officerChatAvailable(sc, v) {
		return agents.ChatSession{}, agents.Agent{}, nil, false
	}
	o, _, ok := s.officerChatOfficer(sc, v)
	if !ok {
		return agents.ChatSession{}, agents.Agent{}, nil, false
	}
	return s.operatorChatSession(ctx, o, officers.OperatorChatID(authz.MustFrom(ctx).UserID, o.Owner, o.ID))
}

// officerChatUnread reports whether the viewer's chat with officer v holds a
// reply they have not seen (its session's unread mark, ListChats' rule).
func (s *Server) officerChatUnread(ctx context.Context, sc officerScope, v declaredOfficerView) bool {
	sess, a, octx, ok := s.officerChatSessionOf(ctx, sc, v)
	cs, isChats := s.ext.Agents.(agents.ChatStore)
	if !ok || !isChats {
		return false
	}
	list, err := cs.ListChats(octx, a.ID)
	if err != nil {
		s.logger.Printf("officers: %s: read the unread mark of chat session %d: %v", v.ID, sess.ID, err)
		return false
	}
	for _, c := range list {
		if c.ID == sess.ID {
			return c.Unread
		}
	}
	return false
}

// sessionReadThrough is the store's read mark up to one message
// (agents.PGStore.MarkSessionReadThrough), asserted at run time.
type sessionReadThrough interface {
	MarkSessionReadThrough(ctx context.Context, sessionID, throughID int64) error
}

// handleOfficerChatRead is POST /officers/{officer}/chat/read {through}: the
// viewer has the Chat tab on screen, showing their chat with the officer up
// to message through (the newest stored message the page drew) — read up to
// it, and no further: a reply stored after it stays unread (and its dot comes
// back). No through marks nothing. Answered 204 whether or not there was a
// chat to mark.
func (s *Server) handleOfficerChatRead(w http.ResponseWriter, r *http.Request) {
	sc, v, ok := s.officerChatTabRead(w, r, "chat read mark")
	if !ok {
		return
	}
	through, _ := strconv.ParseInt(r.FormValue("through"), 10, 64)
	st, canMark := s.ext.Agents.(sessionReadThrough)
	if sess, _, octx, ok := s.officerChatSessionOf(r.Context(), sc, v); ok && through > 0 && canMark {
		if err := st.MarkSessionReadThrough(octx, sess.ID, through); err != nil {
			s.logger.Printf("officers: %s: mark chat session %d read: %v", v.ID, sess.ID, err)
			http.Error(w, "could not mark the chat read", http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleOfficerChatQuestions is GET /officers/{officer}/chat-questions: the
// Chat tab's questions slot, for its own live re-read.
func (s *Server) handleOfficerChatQuestions(w http.ResponseWriter, r *http.Request) {
	sc, v, ok := s.officerChatTabRead(w, r, "chat questions")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The log's rule: an officer that cannot chat here now (not running, on
	// a machine, in its HQ) draws no questions — and not its reason either:
	// the log says it, once (the slot is empty, and hidden).
	if _, _, ok := s.officerChatOfficer(sc, v); !ok {
		return
	}
	// On a run: its card, in the slot (officerChatTabHTML).
	if run, named, ok := s.officerRunFromRequest(r.Context(), r, sc, v); ok {
		_, _ = w.Write([]byte(s.runCardHTML(r.Context(), sc, v, run)))
		return
	} else if named {
		_, _ = w.Write([]byte(`<p class="text-sm text-fg2" role="status" data-run-gone>` + html.EscapeString(officerRunGoneWords) + `</p>`))
		return
	}
	_, _ = w.Write([]byte(s.officerChatQuestionsHTML(r.Context(), sc, v.ID)))
}

// writeOfficerChatUnavailable answers the Chat tab's log with why there is
// no chat now (officerChatOfficer's words).
func writeOfficerChatUnavailable(w http.ResponseWriter, why string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<p class="text-sm text-fg2" data-chat-unavailable>` + html.EscapeString(why) + `</p>`))
}
