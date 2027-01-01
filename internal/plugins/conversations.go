package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
)

// WHICH CONVERSATION A MESSAGE BELONGS TO
// (docs/plugins.md#which-conversation-a-message-belongs-to; migration 0277).
//
// One channel can hold many conversations at once: a person's several agents, each
// talking with a different session of the owner's. A plugin that knows it says, for each
// upstream message a delivery carries, what it replies to and which agent wrote it
// (MessageIn.Messages). This file reads that and answers one question: is it CERTAIN which
// session the delivery is for (ConversationThread.Place)? internal/api
// conversation_routes.go sends a certain one straight there, and gives the chief the rest
// with the conversations listed.
//
// 🔴 A MARK IS A CLAIM TYPED INTO A MESSAGE. Anybody who has seen one can copy it. So:
//
//   - a mark only groups the messages of ONE sender the plugin verified, in ONE channel;
//     the same mark from somebody else, or elsewhere, is another conversation;
//   - a person's message that carries one of the owner's own agents' marks has copied it
//     (they quoted us): it counts as carrying none;
//   - what a message replies to is believed from the plugin's id. A mark found in the
//     replied-to message counts only when muster does not know that message, and then only
//     for a session already in a conversation with this sender here;
//   - the first report of an upstream message is the one kept. One that a later delivery
//     describes differently was edited, and is never certain again.
//
// Nothing here says who somebody is, and nothing here approves anything.

// The bounds.
const (
	// MaxMessageRefs is how many upstream messages one delivery may describe (0277's
	// check).
	MaxMessageRefs = 200
	// ConversationWindow is how long after its session last had it a conversation still
	// goes there by itself.
	ConversationWindow = 7 * 24 * time.Hour
	// MaxStraightRun is how many messages of one sender in a row go straight to a session
	// with neither the owner nor the chief taking part. Whatever mark each carries: a sender
	// writes their own marks. 🔴 A SESSION ACTS ON WHAT IT
	// READS, with what its owner lets it do, and nobody else reads a straight message: the
	// next one goes to the chief, so that somebody looks.
	MaxStraightRun = 6
	// maxThreadDeliveries bounds how much of a channel is read.
	maxThreadDeliveries = 500
	// MaxMessageRefsBytes bounds MessageIn.Messages as it arrives, in bytes of JSON: 200
	// entries of some 240 bytes. A list over it breaks a rule as any other does.
	MaxMessageRefsBytes = 48 << 10
)

// MessageRef is what a plugin says of one upstream message a delivery carries. Only
// ExternalID is required.
type MessageRef struct {
	ExternalID string `json:"external_id"`
	// Own: the owner's own account wrote it (one of their agents, or they themself).
	Own bool `json:"own,omitempty"`
	// ReplyTo is the upstream id of the message it replies to, and ReplyToCode the mark
	// found in that message.
	ReplyTo     string `json:"reply_to,omitempty"`
	ReplyToCode string `json:"reply_to_code,omitempty"`
	// AgentCode is the mark of the agent that wrote it.
	AgentCode string `json:"agent_code,omitempty"`
}

// MessageRefs is MessageIn.Messages. 🔴 IT IS NEVER A REASON TO REFUSE A MESSAGE: a list
// that breaks a rule is dropped WHOLE, and the message is then served as one whose plugin
// says nothing. Not the bad entry alone: a reply left out would make its message look like
// one that replies to nothing.
type MessageRefs []MessageRef

// UnmarshalJSON never fails.
func (l *MessageRefs) UnmarshalJSON(b []byte) error {
	var refs []MessageRef
	if *l = nil; len(b) <= MaxMessageRefsBytes && json.Unmarshal(b, &refs) == nil && validateRefs(refs) == nil {
		*l = refs
	}
	return nil
}

var agentCodeRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// validateRefs is the rules of MessageIn.Messages.
func validateRefs(refs []MessageRef) error {
	if len(refs) > MaxMessageRefs {
		return invalid("messages has more than %d entries", MaxMessageRefs)
	}
	seen := make(map[string]bool, len(refs))
	for i, r := range refs {
		switch {
		case !ValidThread(r.ExternalID):
			return invalid("messages[%d].external_id is 1-%d bytes with no spaces, control or invisible characters", i, MaxThreadLen)
		case seen[r.ExternalID]:
			return invalid("messages[%d].external_id is there twice", i)
		case r.ReplyTo != "" && !ValidThread(r.ReplyTo):
			return invalid("messages[%d].reply_to is an id as external_id is, or null", i)
		}
		for _, c := range []string{r.ReplyToCode, r.AgentCode} {
			if c != "" && !agentCodeRE.MatchString(c) {
				return invalid("messages[%d]: a code is 16 lower-case hex digits, or null", i)
			}
		}
		seen[r.ExternalID] = true
	}
	return nil
}

// refsColumn is refs as plugin_messages.refs stores them, nil for none.
func refsColumn(refs []MessageRef) any {
	if len(refs) == 0 {
		return nil
	}
	b, _ := json.Marshal(refs) // strings and booleans: it cannot fail
	return string(b)
}

// SessionCode is the mark a session keyed key puts in what it sends: made from its own
// program's id, so without the prefix muster keys a session of another program than Claude
// Code by. Another program computes the same one. It is one-way, and the id it is made from
// is random, so it says nothing of the machine and cannot be guessed.
//
// 🔴 ONLY A SESSION'S. An agent of muster's has a small number for an id, which a hash
// would give away and anybody could compute: its mark is random, kept on its row
// (agents.message_mark), and handed out finished (AgentMarks, Claim.AgentCode).
func SessionCode(key string) string {
	if _, id, ok := strings.Cut(key, ":"); ok {
		key = id
	}
	sum := sha256.Sum256([]byte("muster-agent-code:v1:" + key))
	return hex.EncodeToString(sum[:8])
}

// AgentMarks is the marks of the principal's agents, each with its agent's id.
func (s *PGStore) AgentMarks(ctx context.Context) (map[string]int64, error) {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return nil, errors.New("plugins: the agents' marks need a user principal")
	}
	// Its own: a member reads their teams' agents too.
	rows, err := s.pool.Query(ctx, `SELECT message_mark, id FROM agents WHERE owner_id = $1`, p.UserID)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	var mark string
	var id int64
	_, err = pgx.ForEachRow(rows, []any{&mark, &id}, func() error { out[mark] = id; return nil })
	return out, err
}

// PartyChief is the chief as a party of a conversation, where a session's key stands for a
// session. No session key begins with "@".
const PartyChief = "@chief"

// PartyAgent is another of the owner's agents as a party.
func PartyAgent(id int64) string { return "@agent:" + strconv.FormatInt(id, 10) }

// partySession reports whether party is a session's key.
func partySession(party string) bool { return party != "" && !strings.HasPrefix(party, "@") }

// ThreadDelivery is one delivery of a channel.
type ThreadDelivery struct {
	ID       int64
	Sender   string
	Verified bool
	At       time.Time
	Refs     []MessageRef
	// Tail is the end of its text.
	Tail string
}

// ThreadAct is what the owner's side did with a delivery: a route of it, or a reply the
// chief drafted itself.
type ThreadAct struct {
	MessageID int64
	// Party is the session it was routed to, or PartyChief.
	Party string
	// Took: the session has it or answered it. false for one that failed, timed out, was
	// handed back or taken back.
	Took bool
	// At is when it began; End when it ended (At while it has not).
	At, End time.Time
	// SentRef is the upstream id of the reply that was sent, "" for none.
	SentRef string
	// DecidedAt is when the owner approved or refused the reply; nil for neither. A reply let
	// out unread (an allowlisted sender's) is approved in the transaction that stores it, so
	// at the very time it was created: nobody decided that one.
	DecidedAt *time.Time

	// The rest is a route's own. Route: it is one. Ended: it is over, and its session has
	// not answered whoever wrote: it failed, timed out, or its reply was not sent.
	Route, Ended   bool
	ByConversation bool
	// Error is why it ended: muster's words, but the plugin's when its reply was not sent.
	// Said is what a session that handed it back wrote.
	Error, Said string
	// Answer is the reply that was not sent, and Approved whether the owner had approved it.
	Answer   string
	Approved bool
}

// ConversationThread is what muster knows of the channel a delivery came in on.
type ConversationThread struct {
	This    ThreadDelivery
	Earlier []ThreadDelivery
	Acts    []ThreadAct
}

// ConversationThread reads the channel of the principal's message m: the deliveries of its
// last ConversationWindow that say what they carry, any older one m replies to, and what
// came of them. The zero value when m says nothing about its parts or has no thread.
func (s *PGStore) ConversationThread(ctx context.Context, m Message, now time.Time) (ConversationThread, error) {
	var t ConversationThread
	if m.Thread == nil {
		return t, nil
	}
	this := ThreadDelivery{ID: m.ID, Sender: m.Sender, Verified: m.SenderVerified, At: m.CreatedAt}
	err := s.pool.QueryRow(ctx, `SELECT refs FROM plugin_messages WHERE id = $1 AND refs IS NOT NULL`, m.ID).Scan(&this.Refs)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	replied, probes := []string{}, []string{}
	for _, r := range this.Refs {
		if r.ReplyTo != "" && !slices.Contains(replied, r.ReplyTo) {
			b, _ := json.Marshal([]map[string]string{{"external_id": r.ReplyTo}})
			replied, probes = append(replied, r.ReplyTo), append(probes, string(b))
		}
	}
	// The deliveries m replies to first, so the bound never drops one.
	rows, err := s.pool.Query(ctx, `SELECT id, sender, sender_verified, created_at, refs, right(body, 400) FROM plugin_messages
		WHERE plugin_id = $1 AND thread = $2 AND id <> $3 AND refs IS NOT NULL
		  AND (created_at > $4 OR refs @> ANY ($5::text[]::jsonb[]))
		ORDER BY refs @> ANY ($5::text[]::jsonb[]) DESC, id DESC LIMIT $6`,
		m.PluginID, *m.Thread, m.ID, now.Add(-ConversationWindow), probes, maxThreadDeliveries)
	if err != nil {
		return t, err
	}
	earlier, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (d ThreadDelivery, err error) {
		err = row.Scan(&d.ID, &d.Sender, &d.Verified, &d.At, &d.Refs, &d.Tail)
		return d, err
	})
	if err != nil {
		return t, err
	}
	slices.SortFunc(earlier, func(a, b ThreadDelivery) int { return int(a.ID - b.ID) })
	ids := []int64{m.ID}
	for _, d := range earlier {
		ids = append(ids, d.ID)
	}
	// A reply's own route names who wrote it; one without a route is the chief's. A reply
	// m answers is read however old it is.
	rows, err = s.pool.Query(ctx, `
		SELECT r.plugin_message_id, r.target_key, r.state IN ('routed', 'answered', 'relayed', 'fallback', 'owner_answered', 'send_failed'),
		       r.created_at, coalesce(r.finished_at, r.created_at), '', NULL::timestamptz, true, r.state IN ('failed', 'timed_out', 'send_failed'),
		       r.by_conversation, r.error, CASE WHEN r.error = $4 THEN coalesce(r.reply_body, '') ELSE '' END,
		       CASE WHEN r.state = 'send_failed' THEN coalesce(r.reply_body, '') ELSE '' END,
		       EXISTS (SELECT 1 FROM plugin_reply_drafts a WHERE a.route_id = r.route_id AND a.approved_at IS NOT NULL)
		  FROM session_routes r WHERE r.plugin_message_id = ANY ($1) AND r.target_kind = 'mirror'
		UNION ALL
		SELECT d.message_id, coalesce(r.target_key, '`+PartyChief+`'), true, d.created_at, coalesce(d.finished_at, d.created_at),
		       CASE WHEN d.status = 'sent' THEN d.external_ref ELSE '' END,
		       CASE WHEN d.approved_at > d.created_at THEN d.approved_at WHEN d.status = 'rejected' AND d.check_state IS DISTINCT FROM 'refused' THEN d.decided_at END,
		       false, false, false, '', '', '', false
		  FROM plugin_reply_drafts d JOIN plugin_messages m ON m.id = d.message_id
		  LEFT JOIN session_routes r ON r.route_id = d.route_id
		 WHERE m.plugin_id = $2 AND m.thread = $3 AND (d.message_id = ANY ($1) OR (d.status = 'sent' AND d.external_ref = ANY ($5)))
		 ORDER BY 4`, ids, m.PluginID, *m.Thread, RouteMessageDeclinedError, replied)
	if err != nil {
		return t, err
	}
	acts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (a ThreadAct, err error) {
		err = row.Scan(&a.MessageID, &a.Party, &a.Took, &a.At, &a.End, &a.SentRef, &a.DecidedAt, &a.Route, &a.Ended, &a.ByConversation, &a.Error, &a.Said,
			&a.Answer, &a.Approved)
		return a, err
	})
	if err != nil {
		return t, err
	}
	return ConversationThread{This: this, Earlier: earlier, Acts: acts}, nil
}

// Known reports whether anything is known of the delivery's conversations: false for a
// plugin that says nothing.
func (t ConversationThread) Known() bool { return len(t.This.Refs) > 0 }

// conversationKey is one conversation of a channel: a sender, and which of their agents
// writes ("" for messages with no mark, which are not told apart). verified is part of it:
// a sender nobody proved is never the same as one the plugin did.
type conversationKey struct {
	sender, code string
	verified     bool
}

// threadPart is one upstream message, as first reported.
type threadPart struct {
	ref    MessageRef
	key    conversationKey // of somebody else's
	party  string          // of our own: who wrote it, "" when that is not known
	edited bool
}

// threadEvent is one of the owner's side taking part in a conversation. It happened
// between lower and upper: a message of ours is learned of only with the next delivery.
type threadEvent struct {
	key          conversationKey
	anywhere     bool // it may belong to any conversation here
	party        string
	lower, upper time.Time
}

// threadIndex is a ConversationThread read once.
type threadIndex struct {
	parts  map[string]*threadPart
	events []threadEvent
	keys   map[int64][]conversationKey
	acts   []ThreadAct
	// before is the deliveries that came before this one, oldest first.
	before []ThreadDelivery
}

// index reads t. ours is the owner's live sessions and agents: their marks, each with its
// party.
func (t ConversationThread) index(ours map[string]string) threadIndex {
	x := threadIndex{parts: map[string]*threadPart{}, keys: map[int64][]conversationKey{}, acts: t.Acts}
	all := append(slices.Clone(t.Earlier), t.This)
	slices.SortFunc(all, func(a, b ThreadDelivery) int { return int(a.ID - b.ID) })
	copied := map[string]bool{}
	for _, d := range all {
		if d.ID < t.This.ID {
			x.before = append(x.before, d)
		}
		for _, r := range d.Refs {
			if r.Own && r.AgentCode != "" {
				copied[r.AgentCode] = true
			}
		}
	}
	sent := map[string]string{}
	for _, a := range t.Acts {
		if a.SentRef != "" {
			sent[a.SentRef] = a.Party
		}
		if partySession(a.Party) {
			copied[SessionCode(a.Party)] = true // what the plugin sends for muster is not among refs
		}
	}
	type own struct {
		part     *threadPart
		from, to time.Time
	}
	var owns []own
	var before time.Time
	for _, d := range all {
		for _, r := range d.Refs {
			if p := x.parts[r.ExternalID]; p != nil {
				p.edited = p.edited || p.ref.Own != r.Own || p.ref.AgentCode != r.AgentCode || p.ref.ReplyTo != r.ReplyTo
				if !r.Own {
					x.keys[d.ID] = append(x.keys[d.ID], p.key)
				}
				continue
			}
			p := &threadPart{ref: r}
			x.parts[r.ExternalID] = p
			if r.Own {
				if p.party = ours[r.AgentCode]; sent[r.ExternalID] != "" {
					p.party = sent[r.ExternalID] // the plugin's own report of what it sent
				} else {
					owns = append(owns, own{p, before, d.At})
				}
				continue
			}
			p.key = conversationKey{d.Sender, r.AgentCode, d.Verified}
			if ours[r.AgentCode] != "" || copied[r.AgentCode] {
				p.key.code = ""
			}
			x.keys[d.ID] = append(x.keys[d.ID], p.key)
		}
		before = d.At
	}
	for ref, party := range sent {
		if x.parts[ref] == nil { // sent, and not seen in the channel yet
			x.parts[ref] = &threadPart{ref: MessageRef{ExternalID: ref, Own: true}, party: party}
		}
	}
	for _, o := range owns {
		e := threadEvent{anywhere: true, party: o.part.party, lower: o.from, upper: o.to}
		if to := x.parts[o.part.ref.ReplyTo]; to != nil && !to.ref.Own {
			e.key, e.anywhere = to.key, false
		}
		x.events = append(x.events, e)
	}
	for _, a := range t.Acts {
		e := threadEvent{party: a.Party, lower: a.At, upper: a.At}
		if !a.Took {
			e.party, e.lower, e.upper = "", a.End, a.End // whoever had it has it no more
		}
		for _, k := range x.keys[a.MessageID] {
			e.key = k
			x.events = append(x.events, e)
		}
		if a.SentRef != "" {
			e.lower, e.upper = a.End, a.End
			for _, k := range x.keys[a.MessageID] {
				e.key = k
				x.events = append(x.events, e)
			}
		}
	}
	return x
}

// holder is the party conversation k is with, "" when that is not certain: the last of
// ours to take part in it, and nobody else of ours since. found is whether any of ours
// ever did.
func (x threadIndex) holder(k conversationKey, now time.Time) (party string, found bool) {
	var last threadEvent
	for _, e := range x.events {
		if !e.anywhere && e.key == k && (!found || e.lower.After(last.lower) || e.lower.Equal(last.lower) && e.upper.After(last.upper)) {
			last, found = e, true
		}
	}
	if !found || last.upper.Before(now.Add(-ConversationWindow)) {
		return "", found
	}
	for _, e := range x.events {
		if (e.anywhere || e.key == k) && e.party != last.party && e.upper.After(last.lower) {
			return "", true
		}
	}
	return last.party, true
}

// straightRun is how many deliveries of the (proven) sender in a row, before this one, went
// straight to session party and stayed with it, since its owner last decided a reply of that
// session's to them or the chief last had one of them. What went straight to another session
// is that one's.
func (x threadIndex) straightRun(sender, party string) int {
	var decided time.Time
	for _, a := range x.acts {
		if a.DecidedAt == nil || a.Party != party || !a.DecidedAt.After(decided) {
			continue
		}
		if slices.ContainsFunc(x.before, func(d ThreadDelivery) bool { return d.ID == a.MessageID && d.Verified && d.Sender == sender }) {
			decided = *a.DecidedAt
		}
	}
	n := 0
	for _, d := range slices.Backward(x.before) {
		if d.Sender != sender || !d.Verified || len(x.keys[d.ID]) == 0 {
			continue
		}
		to, straight := "", ""
		for _, a := range x.acts { // oldest first
			if a.MessageID != d.ID || !a.Route {
				continue
			}
			if a.ByConversation {
				straight = a.Party
			}
			// Back with the same session, to write a refused answer again, is no
			// conversation's route, and nobody looked.
			if to = ""; a.Party == straight && !a.Ended {
				to = a.Party
			}
		}
		if to == "" || !d.At.After(decided) {
			break
		}
		if to == party {
			n++
		}
	}
	return n
}

// PlacedHow is why a delivery is certainly a session's.
type PlacedHow string

const (
	// PlacedByReply: it replies to a message that session wrote.
	PlacedByReply PlacedHow = "reply"
	// PlacedByConversation: the same agent of the same sender writes on, and that session
	// alone has that conversation.
	PlacedByConversation PlacedHow = "conversation"
)

// Why a delivery is not certainly any session's, as the chief's turn says it.
const (
	UnplacedUnverified = "the plugin could not prove who wrote it"
	UnplacedOwnOnly    = "it holds only your owner's own messages"
	UnplacedNew        = "it begins a conversation none of your owner's sessions is in yet"
	UnplacedNoMark     = "it replies to nothing and nothing says which conversation it continues"
	UnplacedSeveral    = "its parts belong to different conversations"
	UnplacedContested  = "more than one of your owner's sessions, or your owner, wrote in that conversation, or the last one gave it back"
	UnplacedChief      = "it continues a conversation with you"
	UnplacedAgent      = "it continues a conversation with another of your owner's agents"
	UnplacedReplyOther = "it replies to a message none of your owner's open sessions is known to have written"
	UnplacedOther      = "it answers a message of another conversation"
	UnplacedAnswered   = "each message in it already has a reply of your owner's side, in the same delivery"
	UnplacedUnwatched  = "the messages before it all went straight to a session, and neither you nor your owner took part since"
	UnplacedEdited     = "a message in it was changed after it first arrived"
)

// Placement is what Place answers.
type Placement struct {
	// Session is the key of the one session the delivery is certainly for, "" when it is
	// not certain; How and Why say which.
	Session string
	How     PlacedHow
	Why     string
	// Conversations is what is open in the channel, the delivery's own first.
	Conversations []Conversation
	// Returned is, once muster sent this very delivery straight to a session, its last route
	// that ended without an answer to whoever wrote, a later one than the first included; and
	// NotSent the last one whose reply was written and not sent.
	Returned, NotSent *ThreadAct
}

// Conversation is one conversation open in a channel, or (Label "") a session that wrote
// there to nobody in particular.
type Conversation struct {
	// Label is a short stable name of the sender's agent.
	Label  string
	Sender string
	// Current: the delivery itself belongs to it.
	Current bool
	// Party is the last of ours in it, "" for none; Shared: not the only one.
	Party  string
	Shared bool
	Last   time.Time
	// Tail is the end of its last message, an outside party's words.
	Tail string
}

// Place decides whether it is certain which session t's delivery is for. ours is the
// owner's live sessions and agents by their marks; a session not in it, and
// not one a route names, is not known. now is when it is asked.
//
// In each conversation of the delivery its newest message decides. 🔴 AND ALL OF THEM MUST
// AGREE: a delivery goes whole, so one that is not certain, or is another session's, leaves
// all of it to the chief.
func (t ConversationThread) Place(ours map[string]string, now time.Time) Placement {
	x := t.index(ours)
	p := Placement{Conversations: x.conversations(t, now)}
	straight := slices.ContainsFunc(t.Acts, func(a ThreadAct) bool { return a.MessageID == t.This.ID && a.ByConversation })
	for _, a := range t.Acts {
		if !straight || a.MessageID != t.This.ID || !a.Ended {
			continue
		}
		if p.Returned = &a; a.Answer != "" {
			p.NotSent = &a
		}
	}
	p.Session, p.How, p.Why = x.place(t.This, ours, now)
	return p
}

func (x threadIndex) place(this ThreadDelivery, ours map[string]string, now time.Time) (session string, how PlacedHow, why string) {
	if !this.Verified {
		return "", "", UnplacedUnverified
	}
	// One conversation of the delivery: a marked agent's messages, or one message with no
	// mark, which says nothing of the others.
	type group struct {
		key  conversationKey
		refs []MessageRef
	}
	var groups []*group
	seen, answered := map[string]bool{}, map[string]bool{}
	for _, r := range this.Refs {
		if seen[r.ExternalID] = true; r.Own {
			answered[r.ReplyTo] = answered[r.ReplyTo] || seen[r.ReplyTo]
			continue
		}
		part := x.parts[r.ExternalID]
		if part.edited {
			return "", "", UnplacedEdited
		}
		at := slices.IndexFunc(groups, func(g *group) bool { return g.key == part.key && part.key.code != "" })
		if at < 0 {
			at, groups = len(groups), append(groups, &group{key: part.key})
		}
		groups[at].refs = append(groups[at].refs, r)
	}
	if len(groups) == 0 {
		return "", "", UnplacedOwnOnly
	}
	// One whose newest message somebody of ours answered within the delivery is dealt with.
	groups = slices.DeleteFunc(groups, func(g *group) bool { return answered[g.refs[len(g.refs)-1].ExternalID] })
	if len(groups) == 0 {
		return "", "", UnplacedAnswered
	}
	parties := map[string]bool{}
	how = PlacedByReply
	for _, g := range groups {
		// Its newest message decides. One that replies to none of ours is of the
		// conversation the newest reply before it, and what came before, agree on.
		replied, last := "", false
		for i := len(g.refs) - 1; i >= 0; i-- {
			r := g.refs[i]
			to := x.parts[r.ReplyTo]
			if to != nil && !to.ref.Own && to.key != g.key {
				return "", "", UnplacedOther
			}
			if (r.ReplyTo == "" && r.ReplyToCode == "") || (to != nil && !to.ref.Own) {
				continue
			}
			if replied, why = x.repliedParty(r, to, this.Sender, ours); replied == "" {
				return "", "", why
			}
			last = i == len(g.refs)-1
			break
		}
		if last {
			parties[replied] = true
			continue
		}
		if g.key.code == "" {
			return "", "", UnplacedNoMark
		}
		party, found := x.holder(g.key, now)
		switch {
		case found && party == "":
			return "", "", UnplacedContested
		case !found && replied == "":
			return "", "", UnplacedNew
		case !found:
			party = replied
		case replied != "" && replied != party:
			return "", "", UnplacedSeveral
		case replied == "":
			how = PlacedByConversation
		}
		parties[party] = true
	}
	if len(parties) != 1 {
		return "", "", UnplacedSeveral
	}
	for party := range parties {
		switch {
		case partySession(party) && x.straightRun(this.Sender, party) >= MaxStraightRun:
			return "", "", UnplacedUnwatched
		case partySession(party):
			return party, how, ""
		case party != PartyChief:
			return "", "", UnplacedAgent
		}
	}
	return "", "", UnplacedChief
}

// repliedParty is who of ours wrote the message r replies to: to, or unknown to muster
// (nil).
func (x threadIndex) repliedParty(r MessageRef, to *threadPart, sender string, ours map[string]string) (party, why string) {
	if to != nil {
		switch {
		case to.edited || (to.ref.AgentCode != "" && r.ReplyToCode != "" && to.ref.AgentCode != r.ReplyToCode):
			return "", UnplacedEdited
		case to.party != "":
			return to.party, ""
		case to.ref.AgentCode == "" && ours[r.ReplyToCode] != "":
			return ours[r.ReplyToCode], "" // the plugin says the message is ours, so its mark is
		}
		return "", UnplacedReplyOther
	}
	for _, e := range x.events {
		if party = ours[r.ReplyToCode]; party != "" && e.party == party && !e.anywhere && e.key.sender == sender && e.key.verified {
			return party, ""
		}
	}
	return "", UnplacedReplyOther
}

// conversations is what is open in t's channel: t's own first, then the most recent.
func (x threadIndex) conversations(t ConversationThread, now time.Time) []Conversation {
	since := now.Add(-ConversationWindow)
	at := map[conversationKey]*Conversation{}
	var order []*Conversation
	for _, d := range t.Earlier {
		if d.At.Before(since) {
			continue
		}
		for _, k := range x.keys[d.ID] {
			c := at[k]
			if c == nil {
				c = &Conversation{Sender: k.sender, Label: "unmarked"}
				if k.code != "" {
					c.Label = "agent " + k.code[:6]
				}
				at[k] = c
				order = append(order, c)
			}
			c.Last, c.Tail = d.At, lastLine(d.Tail)
		}
	}
	for k, c := range at {
		c.Current = slices.Contains(x.keys[t.This.ID], k)
		if party, found := x.holder(k, now); party != "" {
			c.Party = party
		} else if found {
			var last time.Time
			for _, e := range x.events {
				if !e.anywhere && e.key == k && e.party != "" && !e.upper.Before(last) {
					c.Party, c.Shared, last = e.party, true, e.upper
				}
			}
		}
	}
	writers := map[string]*Conversation{}
	for _, e := range x.events {
		if !e.anywhere || !partySession(e.party) || e.upper.Before(since) {
			continue
		}
		w := writers[e.party]
		if w == nil {
			w = &Conversation{Party: e.party}
			writers[e.party] = w
			order = append(order, w)
		}
		if e.upper.After(w.Last) {
			w.Last = e.upper
		}
	}
	slices.SortStableFunc(order, func(a, b *Conversation) int {
		if a.Current != b.Current {
			if a.Current {
				return -1
			}
			return 1
		}
		return b.Last.Compare(a.Last)
	})
	out := make([]Conversation, 0, len(order))
	for _, c := range order {
		out = append(out, *c)
	}
	return out
}

// lastLine is the last line of text that says something.
func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// ReplyToRef is the upstream message a reply to a delivery with refs answers: the last one
// that is not the owner's own, "" for none.
func ReplyToRef(refs []MessageRef) string {
	for i := len(refs) - 1; i >= 0; i-- {
		if !refs[i].Own {
			return refs[i].ExternalID
		}
	}
	return ""
}
