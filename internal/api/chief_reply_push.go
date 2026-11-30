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
	"github.com/ZacxDev/muster/internal/attention"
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
// One push when ALL of these hold, decided once, at the END of the turn —
// never per streamed chunk or tool step. chiefReplied is the ONE rule; its
// callers are the turns the owner is WAITING on, and each says so:
//
//	runEnteredTurn  a line the OWNER typed in a chief chat (typedBy is the
//	                owner, no view subject) — the chat socket and the
//	                composer; NOT a line typed from a session's view (the view
//	                door passes a subject, and that page reports no presence)
//	deliverAnswer   the owner's ANSWER to the chief's ask, delivered as a turn
//	                (attention_delivery.go; operator decision on #1092)
//
// A turn muster started on its own (a nudge, a hand-back, a routed message,
// the fresh-primary handover) is not one of them. And:
//
//   - the agent is a PERSON's chief. 🔴 A TEAM's chief is never pushed: its
//     push would fan out to every operator and manager of the team
//     (goNotify's team fan-out), none of whom presence is recorded for, so it
//     could not be suppressed — and the typed path never reaches a team chief
//     anyway (its typer is a member, not the owner). One rule for both
//     callers (ownerIsTeam, read fails closed: no push);
//   - the turn did not end in an error (a failed turn is already pushed by
//     the outcome tracker, agent_outcome.go: never two);
//   - no ask the chief filed in THIS chat during the turn is still OPEN when
//     the turn ends (askFiled pushed that one already: never two for one
//     turn). An ask answered before the turn ended (attention_wait returned
//     it) does not hold the reply back: the owner answered and is waiting;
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
	// chatPresenceClientsPerChat bounds the clients kept for one chat: past
	// it, the one heard from longest ago is dropped.
	chatPresenceClientsPerChat = 8
	// chatPresenceSweepEvery is how often a write also drops every expired
	// client of every chat (not on every write: that is the whole map under
	// the lock).
	chatPresenceSweepEvery = chatPresenceTTL
)

// presenceChat is one chat of one agent.
type presenceChat struct{ agent, session int64 }

// chatClient is one client's (one chat script instance's) last report.
type chatClient struct {
	at      time.Time
	seq     int64
	visible bool
}

// chiefReplyState is the push's in-process state.
type chiefReplyState struct {
	mu sync.Mutex
	// seen is each chat's clients' last reports, kept (hidden ones too, so an
	// older report arriving late is told apart) until chatPresenceTTL.
	seen      map[presenceChat]map[string]chatClient
	lastSweep time.Time
	// asked is the asks each chief chat filed during a turn (askFiled), by
	// agent and session key.
	asked map[chiefAskKey][]chiefAsk
}

// chiefAskKey is one chat of one agent.
type chiefAskKey struct {
	agent int64
	key   string
}

// chiefAsk is one ask filed in a chat's turn.
type chiefAsk struct {
	id int64
	at time.Time
}

// chiefAskKeep bounds how long a filed ask is remembered.
const chiefAskKeep = 24 * time.Hour

// setPresence records client's report (visible or hidden, its seq) on
// agent's chat session. A report whose seq is not above the client's last is
// an older one arriving late, and dropped (seq 0: unordered, always taken).
func (c *chiefReplyState) setPresence(k presenceChat, client string, seq int64, visible bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[presenceChat]map[string]chatClient{}
	}
	if now.Sub(c.lastSweep) >= chatPresenceSweepEvery {
		c.lastSweep = now
		for ck, cl := range c.seen {
			for id, x := range cl {
				if now.Sub(x.at) >= chatPresenceTTL {
					delete(cl, id)
				}
			}
			if len(cl) == 0 {
				delete(c.seen, ck)
			}
		}
	}
	cl := c.seen[k]
	if cl == nil {
		cl = map[string]chatClient{}
		c.seen[k] = cl
	}
	if old, ok := cl[client]; ok && seq > 0 && seq <= old.seq && now.Sub(old.at) < chatPresenceTTL {
		return
	}
	if _, ok := cl[client]; !ok && len(cl) >= chatPresenceClientsPerChat {
		oldest, first := "", true
		for id, x := range cl {
			if first || x.at.Before(cl[oldest].at) {
				oldest, first = id, false
			}
		}
		delete(cl, oldest)
	}
	cl[client] = chatClient{at: now, seq: seq, visible: visible}
}

// viewing reports whether any client is showing agent's chat session now.
func (c *chiefReplyState) viewing(agent, session int64, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, x := range c.seen[presenceChat{agent, session}] {
		if x.visible && now.Sub(x.at) < chatPresenceTTL {
			return true
		}
	}
	return false
}

// clients is how many clients agent's chat session holds (tests).
func (c *chiefReplyState) clients(agent, session int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.seen[presenceChat{agent, session}])
}

// noteAsk records ask id, filed by agent at now, in each chat in keys (the
// chats agent has a turn running in: askFiled reads them).
func (c *chiefReplyState) noteAsk(agent, id int64, keys []string, now time.Time) {
	if agent <= 0 || id <= 0 || len(keys) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.asked == nil {
		c.asked = map[chiefAskKey][]chiefAsk{}
	}
	// Recorded once: the door that knew the ask's chat (noteChiefAskIn) has
	// already placed it, and askFiled's fallback must not widen it.
	for _, l := range c.asked {
		for _, x := range l {
			if x.id == id {
				return
			}
		}
	}
	for _, k := range keys {
		ck := chiefAskKey{agent, k}
		c.asked[ck] = append(c.asked[ck], chiefAsk{id, now})
	}
	// Bounded: an old record is dropped on every write.
	for ck, l := range c.asked {
		kept := l[:0]
		for _, x := range l {
			if now.Sub(x.at) < chiefAskKeep {
				kept = append(kept, x)
			}
		}
		if len(kept) == 0 {
			delete(c.asked, ck)
		} else {
			c.asked[ck] = kept
		}
	}
}

// askedSince is the asks agent filed in chat key at or after since.
func (c *chiefReplyState) askedSince(agent int64, key string, since time.Time) []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []int64
	for _, x := range c.asked[chiefAskKey{agent, key}] {
		if !x.at.Before(since) {
			out = append(out, x.id)
		}
	}
	return out
}

// noteChiefAsk is askFiled's half: ask a, filed by an agent, is recorded
// against the chat it was filed in. That is known exactly when the door that
// filed it said so first (noteChiefAskIn: an in-process tool call carries its
// turn's chat) or the ask stored it (an owner card's AskedSession). Otherwise
// it is every chat the agent has a turn running in — the one chat in the
// usual case of one turn; with turns in several chats at once each holds its
// reply back (a missed push, never a doubled one).
func (s *Server) noteChiefAsk(a attention.Ask) {
	if a.Asker.AgentID <= 0 {
		return
	}
	keys := s.turnSessions.open(a.Asker.AgentID)
	if a.AskedSession != "" {
		keys = []string{a.AskedSession}
	}
	s.chiefReply.noteAsk(a.Asker.AgentID, a.ID, keys, s.now())
}

// noteChiefAskIn records ask a against the chat ctx's turn runs in, when ctx
// carries one (an in-process tool call of a turn); a no-op otherwise, leaving
// askFiled's fallback (noteChiefAsk).
func (s *Server) noteChiefAskIn(ctx context.Context, a attention.Ask) {
	k, _ := ctx.Value(turnSessionKey{}).(string)
	if a.Asker.AgentID <= 0 || k == "" {
		return
	}
	s.chiefReply.noteAsk(a.Asker.AgentID, a.ID, []string{k}, s.now())
}

// askStillOpen reports whether any of ids is still open (or cannot be read:
// held back rather than pushed twice).
func (s *Server) askStillOpen(ctx context.Context, ids []int64) bool {
	if len(ids) == 0 {
		return false
	}
	if s.ext.Attention == nil {
		return true
	}
	for _, id := range ids {
		a, err := s.ext.Attention.Get(ctx, id)
		if err != nil || a.Status == attention.Open {
			return true
		}
	}
	return false
}

// chiefReplyTag is the push's tag: one per chat session.
func chiefReplyTag(session int64) string {
	return "chief-reply-" + strconv.FormatInt(session, 10)
}

// ownerTypedTurn reports whether an entered turn's line is one its owner
// typed in a chief chat (runEnteredTurn's half of chiefReplied's callers).
func ownerTypedTurn(a agents.Agent, typedBy int64, about *chatSubject) bool {
	return typedBy > 0 && typedBy == agentOwnerID(a) && about == nil
}

// chiefReplied is the end of a turn of a that SUCCEEDED with parts, in
// session, started at started — a turn its owner is waiting on when waiting
// (the caller's half, see the file's comment). It pushes the owner when the
// file's rules say so, and is a no-op otherwise.
func (s *Server) chiefReplied(ctx context.Context, a agents.Agent, session agents.ChatSession, waiting bool,
	started time.Time, parts []agents.TurnPart) {
	owner := agentOwnerID(a)
	if owner <= 0 || !waiting || len(parts) == 0 || !s.notifiable() {
		return
	}
	if !s.isChiefAgent(ctx, a) || s.ownerIsTeam(ctx, owner) {
		return
	}
	if s.askStillOpen(ctx, s.chiefReply.askedSince(a.ID, session.SessionKey, started)) {
		s.logger.Printf("chief reply: agent %d session %d: the turn left an ask open, which pushed; no second push", a.ID, session.ID)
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
// text — 🔴 SECRETS REDACTED FIRST (pushLine: redact.Secrets, one line), since
// a lock screen is the most public place muster writes — as a reader of the
// rendered markdown sees it (textplain.Title), with fenced code left out and a
// bare web address said as "a link", cut to chiefReplyBodyMax.
// chiefReplyNoPreview when there is none.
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
			t = strings.TrimSpace(chiefReplyURL.ReplaceAllString(textplain.Title(pushLine(t)), "a link"))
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
	// The page's report counter (ChatPresenceJS): absent is 0, unordered.
	var seq int64
	if v := r.PostFormValue("seq"); v != "" {
		if seq, err = strconv.ParseInt(v, 10, 64); err != nil || seq < 0 {
			http.Error(w, "bad seq", http.StatusBadRequest)
			return
		}
	}
	sess, err := s.ext.Agents.GetSession(ctx, sid)
	if err != nil || sess.AgentID != a.ID || !s.isChiefAgent(ctx, a) {
		http.NotFound(w, r)
		return
	}
	if requestOwner(ctx) == agentOwnerID(a) {
		s.chiefReply.setPresence(presenceChat{agent: a.ID, session: sid}, client, seq, visible, s.now())
	}
	w.WriteHeader(http.StatusNoContent)
}
