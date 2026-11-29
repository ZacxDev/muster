package api

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// "YOUR CHIEF REPLIED" — A PUSH WHEN THE CHIEF FINISHES A REPLY YOU WALKED
// AWAY FROM (operator ask: "When Chief responds, I want to get a notification
// because often I'll give it the big, heavy task … and then I'll forget about
// it"; docs/push.md "Your chief replied").
//
// One push when ALL of these hold, decided once, at the END of the turn
// (runEnteredTurn's success return — never per streamed chunk or tool step):
//
//   - the agent is the owner's CHIEF;
//   - the turn answers a line its OWNER typed in a chief chat (typedBy is the
//     owner, no view subject): a reply they are waiting on. A turn muster
//     started (a nudge, a hand-back, a delivered answer) is not;
//   - the turn did not end in an error (a failed turn is already pushed by
//     the outcome tracker, agent_outcome.go: never two);
//   - the chief filed no ask while the turn ran (askFiled pushes that one
//     already: never two for one turn);
//   - 🔴 NO OPEN MUSTER PAGE IS SHOWING THAT CHAT. "Showing" is a VISIBLE
//     client (document.visibilityState === 'visible', and for the chief
//     slide-out, the panel open) on THAT chat session — what the chat script
//     reports to POST /ui/agents/{name}/chat-presence (ui.ChatPresenceJS): a
//     ping while it shows, and a "hidden" the moment it stops. An open but
//     hidden tab is away. A client that stopped pinging (closed, crashed,
//     asleep) is away once chatPresenceTTL passes.
//
// It goes out under its own /account toggle, push.EventChiefReply (on by
// default, like every event), and the per-owner cap (goNotify). Tagged per
// chat session, so a newer reply in the same chat replaces the older one on
// the device; a tap opens that chat (ui.AgentSessionHref).
//
// ⚠ IN-PROCESS ONLY, like the turn gate and the session turn count
// (session_turns.go): muster runs one replica.
// ---------------------------------------------------------------------------

const (
	// chatPresenceTTL is how long one visible ping counts: a little over two
	// of the page's ping intervals, so one lost ping is not "away".
	chatPresenceTTL = 2*ui.ChatPresencePingEvery + 5*time.Second
	// chiefReplyTitle is the push's title.
	chiefReplyTitle = "Your chief replied"
	// chiefReplyBodyMax bounds the reply preview.
	chiefReplyBodyMax = 140
	// chiefReplyNoPreview is the body when the reply has no line of prose to
	// quote (all code, links or tool output).
	chiefReplyNoPreview = "Open the chat to read it."
	// chatPresenceClientMax bounds the page's client id.
	chatPresenceClientMax = 64
)

// chatPresenceKey is one client (one chat script instance) on one chat.
type chatPresenceKey struct {
	agent, session int64
	client         string
}

// chiefReplyState is the push's in-process state.
type chiefReplyState struct {
	mu sync.Mutex
	// seen is when each visible client last said so.
	seen map[chatPresenceKey]time.Time
	// asked is when each agent last filed an ask (askFiled).
	asked map[int64]time.Time
}

// setPresence records client's state on agent's chat session: visible
// refreshes it, hidden forgets it at once.
func (c *chiefReplyState) setPresence(k chatPresenceKey, visible bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !visible {
		delete(c.seen, k)
		return
	}
	if c.seen == nil {
		c.seen = map[chatPresenceKey]time.Time{}
	}
	c.seen[k] = now
	// Bounded: an expired entry is dropped on every write.
	for key, at := range c.seen {
		if now.Sub(at) >= chatPresenceTTL {
			delete(c.seen, key)
		}
	}
}

// viewing reports whether any client is showing agent's chat session now.
func (c *chiefReplyState) viewing(agent, session int64, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, at := range c.seen {
		if k.agent == agent && k.session == session && now.Sub(at) < chatPresenceTTL {
			return true
		}
	}
	return false
}

// noteAsk records that agent filed an ask at now.
func (c *chiefReplyState) noteAsk(agent int64, now time.Time) {
	if agent <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.asked == nil {
		c.asked = map[int64]time.Time{}
	}
	c.asked[agent] = now
}

// askedSince reports whether agent filed an ask at or after since.
func (c *chiefReplyState) askedSince(agent int64, since time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.asked[agent]
	return ok && !at.Before(since)
}

// chiefReplyTag is the push's tag: one per chat session.
func chiefReplyTag(session int64) string {
	return "chief-reply-" + strconv.FormatInt(session, 10)
}

// chiefReplied is the end of an entered turn that SUCCEEDED (runEnteredTurn):
// a's reply parts to text typed by typedBy (about: the view's subject, nil
// from a chat), in session, which started at started. It pushes the owner
// when the file's rules say so, and is a no-op otherwise.
func (s *Server) chiefReplied(ctx context.Context, a agents.Agent, session agents.ChatSession, typedBy int64, about *chatSubject,
	started time.Time, parts []agents.TurnPart) {
	owner := agentOwnerID(a)
	if owner <= 0 || typedBy != owner || about != nil || len(parts) == 0 || !s.notifiable() {
		return
	}
	if !s.isChiefAgent(ctx, a) {
		return
	}
	if s.chiefReply.askedSince(a.ID, started) {
		s.logger.Printf("chief reply: agent %d session %d: the turn filed an ask, which pushed; no second push", a.ID, session.ID)
		return
	}
	if s.chiefReply.viewing(a.ID, session.ID, s.now()) {
		return
	}
	s.pushTask(owner, push.EventChiefReply, RouterNotification{
		Type:  taskNotificationType,
		Title: chiefReplyTitle,
		Body:  chiefReplyPreview(parts),
		Tag:   chiefReplyTag(session.ID),
		Data:  map[string]string{"url": ui.AgentSessionHref(a.Name, session.ID)},
	})
}

// chiefReplyURL is a bare web address in a reply line: said as "a link".
var chiefReplyURL = regexp.MustCompile(`(?i)\bhttps?://[^\s<>()]+`)

// chiefReplyPreview is the push body: the first line of prose in the reply's
// text, as a reader of the rendered markdown sees it (textplain.Title), with
// fenced code left out and a bare web address said as "a link", cut to
// chiefReplyBodyMax. chiefReplyNoPreview when there is none.
func chiefReplyPreview(parts []agents.TurnPart) string {
	for _, p := range parts {
		if p.Kind != "text" && p.Kind != "" {
			continue
		}
		fenced := false
		for _, line := range strings.Split(p.Content, "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
				fenced = !fenced
				continue
			}
			if fenced {
				continue
			}
			// After the title rule: a markdown link has become its text, and
			// what is left of an address (a bare one, an autolink) is said.
			t = strings.TrimSpace(chiefReplyURL.ReplaceAllString(textplain.Title(t), "a link"))
			if t == "" || t == "a link" {
				continue
			}
			return push.CutClusters(t, chiefReplyBodyMax)
		}
	}
	return chiefReplyNoPreview
}

// handleChatPresence is POST /ui/agents/{name}/chat-presence?session=<id>
// (visible=1|0, client=<the page's id>): an open chief chat says whether it is
// showing. 204. Only the chief's OWNER is recorded — the one person the push
// goes to; anyone else is answered 204 and changes nothing.
func (s *Server) handleChatPresence(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, err := s.ext.Agents.GetByName(ctx, r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	sid, err := strconv.ParseInt(r.URL.Query().Get("session"), 10, 64)
	if err != nil || sid <= 0 {
		http.Error(w, "bad session", http.StatusBadRequest)
		return
	}
	var visible bool
	switch r.PostFormValue("visible") {
	case "1":
		visible = true
	case "0":
	default:
		http.Error(w, "visible is 1 or 0", http.StatusBadRequest)
		return
	}
	client := r.PostFormValue("client")
	if client == "" || len(client) > chatPresenceClientMax {
		http.Error(w, "bad client", http.StatusBadRequest)
		return
	}
	sess, err := s.ext.Agents.GetSession(ctx, sid)
	if err != nil || sess.AgentID != a.ID || !s.isChiefAgent(ctx, a) {
		http.NotFound(w, r)
		return
	}
	if requestOwner(ctx) == agentOwnerID(a) {
		s.chiefReply.setPresence(chatPresenceKey{agent: a.ID, session: sid, client: client}, visible, s.now())
	}
	w.WriteHeader(http.StatusNoContent)
}
