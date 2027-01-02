package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// WHERE TAPPING AN ATTENTION NOTIFICATION LANDS (operator ask: "When tapping on
// a notification, go straight to the session instead of to the attention queue
// item").
//
// 🔴 RESOLVED WHEN TAPPED, NOT WHEN SENT. Every `attention` push carries ONE
// url, attentionOpenURL(key) — GET /asks/open/<key> — and that route
// decides the target at the moment of the tap (pushTargetFor) and redirects.
// A target fixed at send time goes stale: the window closes, the host drops,
// the agent is destroyed, and the tap lands on a 404 where the queue item
// would still have answered. The url is the tap target on BOTH devices — the
// service worker opens it (web/static/sw.js focusOrOpen) and a paired phone's
// payload v2 carries it as its `url` (internal/push PayloadV2) — so neither
// app decides anything. And the send path reads nothing: attentionNotify
// builds the url from the item's key alone, with no database or hub read
// inline in attention_ask or a task ask.
//
// 🔴 ONE RULE, ONE PLACE: pushTargetFor.
//   - AN OPEN ASK OPENS ITS OWN PAGE, /asks/asks/<id> (operator decision:
//     the landing is a phone-first ask page — attention_ask_page.go): the
//     question, its options and suggested replies, the answer box, and a link
//     to the asking session or agent for context (attentionSessionPath — what
//     the tap opened before the ask page existed).
//   - EXCEPT AN ASK A CHIEF CHAT FILED (operator decision: "Chief-chat asks
//     only"): it opens that chat, scrolled to its card (chiefChatAskPath),
//     on the phone and the desktop alike; when the card cannot be placed
//     there (the chat is gone), its own page as above. A dispatched agent's
//     and a mirrored session's asks still open their pages.
//   - Something else that HAS a session opens that session's page: a waiting
//     mirrored window and a held question open the window's rendered view
//     (it.card.ref, the address the queue's own "Open the session" link uses).
//
// EVERYTHING ELSE OPENS ITS ITEM ON THE QUEUE PAGE (attentionItemPath) — an
// explicit fallback, never an empty link and never a 404: an ask that is no
// longer open (answered, dismissed, expired), another owner's or a missing
// one (the same answer, so nothing tells them apart), a window that stopped
// waiting, and any kind this
// rule does not name.
// ---------------------------------------------------------------------------

// attentionOpenPath is the tap route's prefix.
const attentionOpenPath = attentionPath + "/open/"

// attentionOpenURL is what an item's notification opens.
func attentionOpenURL(key string) string { return attentionOpenPath + key }

// attentionOpenKey is a key the tap route takes: an ask's, a waiting window's
// (sessionKey), or a session-state episode's (episodeKey). Anything else is a
// 404 — it never reaches a redirect.
var attentionOpenKey = regexp.MustCompile(`^(ask-[1-9][0-9]{0,18}|session-[0-9a-f]{16}|episode-[1-9][0-9]{0,18})$`)

// pushTargetLookupTimeout bounds the reads a tap's resolution makes (the ask,
// the asking agent's row), so a slow database delays the tap only briefly
// before it falls back to the queue.
const pushTargetLookupTimeout = 3 * time.Second

// attentionItemPath is an item's place on the queue page: the fallback target.
func attentionItemPath(key string) string { return attentionPath + "#" + key }

// handleAttentionOpen is GET /asks/open/{key}: the item's target now.
func (s *Server) handleAttentionOpen(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if s.ext.Attention == nil || !attentionOpenKey.MatchString(key) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pushTargetLookupTimeout)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.openTarget(ctx, key), http.StatusSeeOther)
}

// openTarget is where key's notification opens for ctx's principal now.
func (s *Server) openTarget(ctx context.Context, key string) string {
	owner := requestOwner(ctx)
	if owner <= 0 {
		return attentionItemPath(key)
	}
	if id := episodeKeyID(key); id > 0 {
		// A stop's push (session_push.go): its session, resolved now.
		return s.episodeOpenTarget(ctx, owner, id, key)
	}
	var it attentionItem
	found := false
	if rest, ok := strings.CutPrefix(key, "ask-"); ok {
		id, _ := strconv.ParseInt(rest, 10, 64)
		a, err := s.ext.Attention.Get(ctx, id)
		switch {
		case err == nil && a.Owner == owner && a.Status == attention.Open:
			it, found = s.askItemNow(ctx, a), true
		case err != nil && !errors.Is(err, attention.ErrNotFound):
			s.logger.Printf("attention: the tap target of %s: %v (opening the queue instead)", key, err)
		}
	} else {
		for _, x := range s.waitingSessions(ctx) {
			if x.Key == key {
				it, found = x, true
				break
			}
		}
	}
	if !found {
		return attentionItemPath(key)
	}
	return s.pushTargetFor(ctx, owner, it)
}

// pushTargetFor is where owner's item it opens: an open ask, its own page
// (askPagePath); anything else, its session's page when it has one
// (attentionSessionPath), else its item on the queue page. ctx is owner's
// principal (the tap's request).
func (s *Server) pushTargetFor(ctx context.Context, owner int64, it attentionItem) string {
	if it.Kind == attentionKindAsk && it.AskID > 0 {
		// An ask a CHIEF CHAT filed: that chat, at its card (operator
		// decision); every other ask, and one whose chat is gone, its page.
		if p := s.chiefChatAskPath(ctx, owner, it.AskID); p != "" {
			return p
		}
		return askPagePath(it.AskID)
	}
	if it.Kind == attentionKindNotice && it.AskID > 0 {
		// A notice points at a session: that session's page, else the
		// notice's own page (no answer box there either).
		if p := s.attentionSessionPath(ctx, owner, it); p != "" {
			return p
		}
		return askPagePath(it.AskID)
	}
	if p := s.attentionSessionPath(ctx, owner, it); p != "" {
		return p
	}
	return attentionItemPath(it.Key)
}

// chiefChatAskPath is the chief chat that filed owner's ask id, opened at the
// ask's card (ui.AskInChatHref: the chat scrolls to it), or "" when the ask is
// not a chief chat's: an ask of a dispatched agent's, a mirrored session's or
// muster's own, one that names no chat (filed outside a chat turn), one put
// to the chief, or one whose chat or chief is gone or not owner's.
//
// 🔴 THE CARD IS ALWAYS IN THAT CHAT, AND IN NO OTHER. An open ask a chief
// chat filed is drawn in that chat — under the call that raised it, or at the
// end of the chat when no call drawn there draws it (chatTurnAsks,
// chiefHeldAsk) — so a chat that still exists can always place it. An ask
// that names no chat is drawn in none, so it opens its own page. A chat that does not (deleted with its agent, or never
// the chief's) falls back to the ask's page.
func (s *Server) chiefChatAskPath(ctx context.Context, owner, id int64) string {
	st, ok := s.sessionRuntimeStore()
	if !ok || s.ext.Attention == nil || s.ext.Agents == nil {
		return ""
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Owner != owner || a.Kind != attention.KindAsk || a.ToChief || a.Asker.AgentID <= 0 || a.AskedSession == "" {
		return ""
	}
	ag, chief, err := s.agentIsChief(ctx, a.Asker.AgentID)
	if err != nil {
		s.logger.Printf("attention: the tap target of ask %d: %v (opening its page instead)", id, err)
		return ""
	}
	if !chief || agentOwnerID(ag) != owner {
		return ""
	}
	sess, err := st.SessionByKey(ctx, ag.ID, a.AskedSession)
	if err != nil || sess.ID <= 0 || sess.AgentID != ag.ID {
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			s.logger.Printf("attention: the chat of ask %d: %v (opening its page instead)", id, err)
		}
		return ""
	}
	return ui.AskInChatHref(ui.AgentSessionHref(ag.Name, sess.ID), id)
}

// attentionSessionPath is the page of the session it is about, "" when it has
// none muster can name now.
func (s *Server) attentionSessionPath(ctx context.Context, owner int64, it attentionItem) string {
	return s.attentionSessionPathIn(ctx, owner, it, s.liveHosts(ctx))
}

// liveHosts is ctx's principal's windows, read from the hub when first asked
// for and then kept: one snapshot for every card a render names (nil with no
// mirror).
func (s *Server) liveHosts(ctx context.Context) func() []mirror.HostView {
	var hs []mirror.HostView
	read := false
	return func() []mirror.HostView {
		if !read && s.ext.Mirror != nil {
			hs, read = s.ext.Mirror.Hosts(ctx), true
		}
		return hs
	}
}

// attentionSessionPathIn is attentionSessionPath over hosts, the render's one
// snapshot of the owner's windows (read only when an item needs them).
func (s *Server) attentionSessionPathIn(ctx context.Context, owner int64, it attentionItem, hosts func() []mirror.HostView) string {
	c := it.card
	switch it.Kind {
	case attentionKindSession, attentionKindQuestion:
		if c.ref.Host == "" || c.ref.Session == "" {
			return ""
		}
		return c.ref.ViewPath()
	case attentionKindNotice:
		if it.AskID > 0 {
			return s.nudgeSessionPathIn(ctx, owner, it.AskID, hosts)
		}
	case attentionKindAsk:
		switch {
		case c.agentID > 0:
			return s.askingAgentHref(ctx, owner, c.agentID, 0)
		case c.claudeSession != "" && c.ref.Host != "":
			if s.ext.Mirror == nil {
				return ""
			}
			ref, ok := claudeSessionWindow(hosts(), c.ref.Host, c.claudeSession)
			if !ok {
				return ""
			}
			return ref.ViewPath()
		case it.systemAsk && it.AskID > 0:
			return s.nudgeSessionPathIn(ctx, owner, it.AskID, hosts)
		}
	}
	return ""
}

// nudgeSessionPathIn is the page of the session a chief nudge's ask (askID) is
// about, over hosts (attentionSessionPathIn), "" when askID is no nudge's ask
// of owner's or the session cannot be named now.
//
// A nudge's ask is raised as muster's OWN (attention.Asker{System: true},
// chief_nudge.go actAsk), so the ask names no session; the session is on the
// decision that raised it (chief_nudges.ask_id, ByAsk). 🔴 JOINED WHEN DRAWN,
// NOT COPIED ONTO THE ASK. The decision row is the one record of which session
// the nudge is about, and resolving it now is the rule every other ask follows
// here: a mirrored session by its Claude session id (claudeSessionWindow, so a
// window renumbered since still resolves and a closed one links nothing), an
// agent through askingAgentHref's owner check. A copy on the ask would need a
// column, and a second asker kind beside System, for a fact that already has
// a home.
//
// 🔴 OWNER-SCOPED TWICE, as askingAgentHref is: ByAsk reads under row-level
// security, and the explicit check holds with it rolled back — another
// owner's decision that names this ask id never becomes a link.
func (s *Server) nudgeSessionPathIn(ctx context.Context, owner, askID int64, hosts func() []mirror.HostView) string {
	d, ok := chiefnudge.Decision{}, false
	if s.ext.ChiefNudges != nil {
		var err error
		if d, err = s.ext.ChiefNudges.ByAsk(ctx, askID); err != nil && !errors.Is(err, chiefnudge.ErrNotFound) {
			s.logger.Printf("attention: the session of ask %d's chief nudge: %v", askID, err)
			return ""
		}
		ok = err == nil
	}
	if !ok {
		// Not a nudge's: a managed session's notice (managed_sessions.go).
		m, err := s.managedNotices(ctx, []int64{askID})
		if err != nil {
			s.logger.Printf("attention: the session of ask %d's managed session: %v", askID, err)
			return ""
		}
		d = m[askID]
	}
	if d.Owner != owner || d.AskID != askID {
		return ""
	}
	switch d.Kind {
	case chiefnudge.KindAgent:
		if d.AgentID > 0 {
			// The conversation the nudge is about, not the agent's newest: its
			// notice is about that one.
			return s.askingAgentHref(ctx, owner, d.AgentID, d.ChatSessionID)
		}
	case chiefnudge.KindMirror:
		if s.ext.Mirror == nil || d.Host == "" || d.Key == "" {
			return ""
		}
		// By session key: a Claude session, or an opencode one ("opencode:<id>").
		if e, ok := sessionKeyEntry(hosts(), d.Host, d.Key); ok {
			return ui.MirrorRef{Host: e.Host, Session: e.Session, Window: e.Window}.ViewPath()
		}
	}
	return ""
}

// askingAgentHref is agent id's page when it is owner's agent, else "": its
// chat session session's (ui.AgentSessionHref) when session > 0, the bare
// page otherwise. The explicit owner check is not only row-level security's:
// with RLS rolled back the read sees every owner's agents, and a tap must
// never open another owner's agent.
func (s *Server) askingAgentHref(ctx context.Context, owner, id, session int64) string {
	if s.ext.Agents == nil {
		return ""
	}
	a, err := s.ext.Agents.Get(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.logger.Printf("attention: the tap target of agent %d's ask: %v (opening the queue instead)", id, err)
		}
		return ""
	}
	if a.OwnerID != owner {
		return ""
	}
	// The BARE page for an agent's own ask, on purpose (#237): the tap is
	// resolved when tapped, and the bare URL resolves the agent's latest session
	// at that moment too. A chief nudge's ask names the conversation it is about
	// (nudgeSessionPathIn), which need not be the latest.
	return ui.AgentSessionHref(a.Name, session)
}
