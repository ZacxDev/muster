package plugins

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// WHICH SESSION A DELIVERY IS CERTAINLY FOR (conversations.go), without a database. Every
// name, id and text is invented. The marks are literal: another program makes the same ones.

const (
	conX = "0b2c3d4e-5f60-4718-8a9b-0c1d2e3f4a5b"
	conY = "5e55a1d0-0000-4000-8000-0000000000b2"
	// theirs1 and theirs2 are two agents of the other side.
	theirs1 = "00000000000000a1"
	theirs2 = "00000000000000a2"
	// chiefMark and agentMark are the chief's and another agent of the owner's.
	chiefMark = "00000000000000c7"
	agentMark = "00000000000000c8"
)

var conNow = time.Date(2001, 2, 3, 12, 0, 0, 0, time.UTC)

func conAt(hoursAgo float64) time.Time {
	return conNow.Add(-time.Duration(hoursAgo * float64(time.Hour)))
}

func conOurs() map[string]string {
	return map[string]string{SessionCode(conX): conX, SessionCode(conY): conY, chiefMark: PartyChief, agentMark: PartyAgent(8)}
}

// theirMsg is a part they wrote; ourMsg one of ours, by session's mark ("" for none).
func theirMsg(id, code, replyTo string) MessageRef {
	return MessageRef{ExternalID: id, AgentCode: code, ReplyTo: replyTo}
}

func ourMsg(id, session, replyTo string) MessageRef {
	r := MessageRef{ExternalID: id, Own: true, ReplyTo: replyTo}
	if session != "" {
		r.AgentCode = SessionCode(session)
	}
	return r
}

func conDelivery(id int64, hoursAgo float64, refs ...MessageRef) ThreadDelivery {
	return ThreadDelivery{ID: id, Sender: "Robin", Verified: true, At: conAt(hoursAgo), Refs: refs, Tail: "words of " + refs[len(refs)-1].ExternalID}
}

// conBy is d from another sender.
func conBy(sender string, d ThreadDelivery) ThreadDelivery {
	d.Sender = sender
	return d
}

func routed(message int64, party string, took bool, hoursAgo float64) ThreadAct {
	return ThreadAct{Route: true, Ended: !took, MessageID: message, Party: party, Took: took, At: conAt(hoursAgo), End: conAt(hoursAgo)}
}

// TestSessionCodeIsTheAgreedOne pins the mark another program computes for itself: the first
// 8 bytes of the SHA-256 of "muster-agent-code:v1:" and the session's own id (computed with
// sha256sum). muster's prefix is not part of it.
func TestSessionCodeIsTheAgreedOne(t *testing.T) {
	for _, key := range []string{conX, "codex:" + conX, "opencode:" + conX} {
		if got := SessionCode(key); got != "fdcad376e354b8ab" {
			t.Errorf("SessionCode(%q) = %s", key, got)
		}
	}
}

func TestPlaceByConversation(t *testing.T) {
	other := conDelivery(1, 5, theirMsg("m1", theirs1, ""))
	other.Sender = "Sam"
	unproven := conDelivery(9, 0, theirMsg("m9", theirs1, "o1"))
	unproven.Verified = false
	unproven1 := conDelivery(1, 5, theirMsg("m1", theirs1, ""))
	unproven1.Verified = false
	// began is a conversation X has: their agent wrote, X answered on that message.
	began := []ThreadDelivery{conDelivery(1, 5, theirMsg("m1", theirs1, "")), conDelivery(2, 4, ourMsg("o1", conX, "m1"))}
	for _, c := range []struct {
		name    string
		earlier []ThreadDelivery
		acts    []ThreadAct
		this    ThreadDelivery
		session string
		how     PlacedHow
		why     string
	}{
		// A: it replies to a message one session wrote.
		{name: "a reply to a session's message", earlier: began, this: conDelivery(9, 0, theirMsg("m9", theirs2, "o1")), session: conX, how: PlacedByReply},
		{name: "a reply by a person with no agent", earlier: began, this: conDelivery(9, 0, theirMsg("m9", "", "o1")), session: conX, how: PlacedByReply},
		{name: "a reply to a message in the same delivery", this: conDelivery(9, 0, ourMsg("o1", conX, ""), theirMsg("m9", "", "o1")), session: conX, how: PlacedByReply},
		{name: "a reply to one the plugin sent for a session, not seen in the channel yet",
			earlier: began[:1], acts: []ThreadAct{{MessageID: 1, Party: conX, Took: true, At: conAt(4), End: conAt(4), SentRef: "o7"}},
			this: conDelivery(9, 0, theirMsg("m9", "", "o7")), session: conX, how: PlacedByReply},
		{name: "what the plugin sent for a session wins over the mark in it",
			earlier: []ThreadDelivery{began[0], conDelivery(2, 4, ourMsg("o7", conY, "m1"))},
			acts:    []ThreadAct{{MessageID: 1, Party: conX, Took: true, At: conAt(4), End: conAt(4), SentRef: "o7"}},
			this:    conDelivery(9, 0, theirMsg("m9", "", "o7")), session: conX, how: PlacedByReply},
		{name: "a reply to a message of the chief's", earlier: []ThreadDelivery{conDelivery(2, 4, MessageRef{ExternalID: "o1", Own: true, AgentCode: chiefMark})},
			this: conDelivery(9, 0, theirMsg("m9", "", "o1")), why: UnplacedChief},
		{name: "a reply to what the owner typed", earlier: append(began, conDelivery(3, 3, ourMsg("o2", "", ""))),
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "o2")), why: UnplacedReplyOther},
		{name: "a reply to a session that is not open", earlier: []ThreadDelivery{conDelivery(2, 4, ourMsg("o1", "gone", ""))},
			this: conDelivery(9, 0, theirMsg("m9", "", "o1")), why: UnplacedReplyOther},
		{name: "a reply to a message muster does not know", earlier: began, this: conDelivery(9, 0, theirMsg("m9", theirs1, "zz")), why: UnplacedReplyOther},
		{name: "an unproven sender's reply", earlier: began, this: unproven, why: UnplacedUnverified},
		// The mark in the replied-to message, when its id is not known.
		{name: "a mark of a session that talks with this sender here", earlier: began,
			this: conDelivery(9, 0, MessageRef{ExternalID: "m9", ReplyTo: "zz", ReplyToCode: SessionCode(conX)}), session: conX, how: PlacedByReply},
		{name: "a mark of a session that never wrote here", earlier: began,
			this: conDelivery(9, 0, MessageRef{ExternalID: "m9", ReplyTo: "zz", ReplyToCode: SessionCode(conY)}), why: UnplacedReplyOther},
		{name: "a mark of a session that talks with somebody else here", earlier: []ThreadDelivery{other, conDelivery(2, 4, ourMsg("o1", conX, "m1"))},
			this: conDelivery(9, 0, MessageRef{ExternalID: "m9", ReplyTo: "zz", ReplyToCode: SessionCode(conX)}), why: UnplacedReplyOther},
		{name: "a forged mark in a message of their own", earlier: append(began, conDelivery(3, 3, theirMsg("m3", theirs2, ""))),
			this: conDelivery(9, 0, MessageRef{ExternalID: "m9", AgentCode: theirs2, ReplyTo: "m3", ReplyToCode: SessionCode(conX)}), why: UnplacedNew},
		{name: "a mark of a session that talks here only with one who was never proven", earlier: []ThreadDelivery{unproven1}, acts: []ThreadAct{routed(1, conX, true, 4)},
			this: conDelivery(9, 0, MessageRef{ExternalID: "m9", ReplyTo: "zz", ReplyToCode: SessionCode(conX)}), why: UnplacedReplyOther},
		// B: the same agent of theirs writes on.
		{name: "their agent writes on", earlier: began, this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), session: conX, how: PlacedByConversation},
		{name: "their agent answers its own message", earlier: began, this: conDelivery(9, 0, theirMsg("m9", theirs1, "m1")), session: conX, how: PlacedByConversation},
		{name: "once the chief routed the conversation", earlier: began[:1], acts: []ThreadAct{routed(1, conY, true, 4)},
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), session: conY, how: PlacedByConversation},
		{name: "the chief's later route wins", earlier: began, acts: []ThreadAct{routed(1, conY, true, 3)},
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), session: conY, how: PlacedByConversation},
		{name: "another agent of theirs", earlier: began, this: conDelivery(9, 0, theirMsg("m9", theirs2, "")), why: UnplacedNew},
		{name: "a person who says nothing about which", earlier: began, this: conDelivery(9, 0, theirMsg("m9", "", "")), why: UnplacedNoMark},
		{name: "the same mark from somebody else", earlier: []ThreadDelivery{other}, acts: []ThreadAct{routed(1, conX, true, 4)},
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), why: UnplacedNew},
		{name: "another session wrote in it since", earlier: append(began, conDelivery(3, 3, ourMsg("o2", conY, "m1"))),
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), session: conY, how: PlacedByConversation},
		{name: "another session wrote there to nobody in particular", earlier: append(began, conDelivery(3, 3, ourMsg("o2", conY, ""))),
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), why: UnplacedContested},
		{name: "two sessions, learned of together", earlier: append(began[:1:1], conDelivery(2, 4, ourMsg("o1", conX, "m1"), ourMsg("o2", conY, "m1"))),
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), why: UnplacedContested},
		{name: "a message of ours learned of late is not taken for later than a route",
			// X wrote between deliveries 1 and 2; the chief gave it to Y in that time.
			earlier: began, acts: []ThreadAct{routed(1, conY, true, 4.5)}, this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), why: UnplacedContested},
		{name: "the session gave it back", earlier: began, acts: []ThreadAct{routed(1, conX, false, 3)},
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), why: UnplacedContested},
		{name: "the chief answered it itself", earlier: began, acts: []ThreadAct{routed(1, PartyChief, true, 3)},
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), why: UnplacedChief},
		{name: "more than a week ago", earlier: began[:1], acts: []ThreadAct{routed(1, conX, true, 24*7+1)},
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), why: UnplacedContested},
		{name: "a session in two conversations", earlier: append(began, conDelivery(3, 3, theirMsg("m3", theirs2, "")), conDelivery(4, 2, ourMsg("o3", conX, "m3"))),
			this: conDelivery(9, 0, theirMsg("m9", theirs2, "")), session: conX, how: PlacedByConversation},
		// Quoting ours: our mark in their message is a copy of it, not their agent.
		{name: "they quote a session's message", earlier: append(began, conDelivery(3, 3, theirMsg("m3", SessionCode(conX), ""))),
			acts: []ThreadAct{routed(3, conX, true, 2)}, this: conDelivery(9, 0, theirMsg("m9", SessionCode(conX), "")), why: UnplacedNoMark},
		{name: "they quote a session that has ended", earlier: []ThreadDelivery{conDelivery(1, 5, ourMsg("o1", "gone", "")), conDelivery(3, 3, theirMsg("m3", SessionCode("gone"), ""))},
			acts: []ThreadAct{routed(3, conX, true, 2)}, this: conDelivery(9, 0, theirMsg("m9", SessionCode("gone"), "")), why: UnplacedNoMark},
		{name: "they quote an open session muster knows no message of", earlier: []ThreadDelivery{conDelivery(3, 3, theirMsg("m3", SessionCode(conX), ""))},
			acts: []ThreadAct{routed(3, conY, true, 2)}, this: conDelivery(9, 0, theirMsg("m9", SessionCode(conX), "")), why: UnplacedNoMark},
		{name: "they quote what the plugin sent for a session that has ended", earlier: []ThreadDelivery{conDelivery(1, 5, theirMsg("m1", theirs1, "")), conDelivery(3, 3, theirMsg("m3", SessionCode("gone"), ""))},
			acts: []ThreadAct{routed(1, "gone", true, 4), routed(3, conX, true, 2)}, this: conDelivery(9, 0, theirMsg("m9", SessionCode("gone"), "")), why: UnplacedNoMark},
		// A delivery goes whole.
		{name: "a reply and the same agent's next words", earlier: began[:1], this: conDelivery(9, 0, ourMsg("o1", conX, ""), theirMsg("m8", theirs2, "o1"), theirMsg("m9", theirs2, "")),
			session: conX, how: PlacedByReply},
		{name: "replies to two sessions", earlier: append(began, conDelivery(3, 3, ourMsg("o2", conY, ""))),
			this: conDelivery(9, 0, theirMsg("m8", "", "o1"), theirMsg("m9", "", "o2")), why: UnplacedSeveral},
		{name: "a reply to X and a conversation of Y's", earlier: append(began, conDelivery(3, 3, theirMsg("m3", theirs2, ""))), acts: []ThreadAct{routed(3, conY, true, 2)},
			this: conDelivery(9, 0, theirMsg("m8", "", "o1"), theirMsg("m9", theirs2, "")), why: UnplacedSeveral},
		{name: "a reply and a word from who knows", earlier: began, this: conDelivery(9, 0, theirMsg("m8", "", "o1"), theirMsg("m9", "", "")), why: UnplacedNoMark},
		// In one conversation the newest message decides; two that differ do not go.
		{name: "one agent replies to X, then to Y", earlier: append(began, conDelivery(3, 3, ourMsg("o2", conY, ""))),
			this: conDelivery(9, 0, theirMsg("m7", theirs2, "zz"), theirMsg("m8", theirs2, "o1"), theirMsg("m9", theirs2, "o2")), session: conY, how: PlacedByReply},
		{name: "one agent replies to Y in X's conversation and writes on", earlier: append(began, conDelivery(3, 3, ourMsg("o2", conY, "m1"), ourMsg("o3", conX, "m1"))),
			this: conDelivery(9, 0, theirMsg("m8", theirs1, "o2"), theirMsg("m9", theirs1, "")), why: UnplacedContested},
		{name: "after a gap, two conversations of one session", earlier: append(began, conDelivery(3, 3, theirMsg("m3", theirs2, ""))), acts: []ThreadAct{routed(3, conX, true, 2)},
			this: conDelivery(9, 0, theirMsg("m7", theirs1, ""), theirMsg("m8", theirs2, ""), theirMsg("m9", theirs1, "")), session: conX, how: PlacedByConversation},
		{name: "after a gap, two conversations of two sessions", earlier: append(began, conDelivery(3, 3, theirMsg("m3", theirs2, ""))), acts: []ThreadAct{routed(3, conY, true, 2)},
			this: conDelivery(9, 0, theirMsg("m7", theirs1, ""), theirMsg("m8", theirs2, ""), theirMsg("m9", theirs1, "")), why: UnplacedSeveral},
		{name: "another agent of the owner's", earlier: []ThreadDelivery{conDelivery(2, 4, MessageRef{ExternalID: "o1", Own: true, AgentCode: agentMark})},
			this: conDelivery(9, 0, theirMsg("m9", "", "o1")), why: UnplacedAgent},
		{name: "only the owner's own messages", earlier: began, this: conDelivery(9, 0, ourMsg("o9", conX, "")), why: UnplacedOwnOnly},
		{name: "it answers a message of another conversation", earlier: append(began, conDelivery(3, 3, theirMsg("m3", theirs2, ""))), acts: []ThreadAct{routed(3, conY, true, 2)},
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "m3")), why: UnplacedOther},
		{name: "it answers somebody else's message", earlier: append(began, conBy("Sam", conDelivery(3, 3, theirMsg("m3", theirs1, "")))),
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "m3")), why: UnplacedOther},
		// What one of ours answered within the delivery is dealt with.
		{name: "answered in the same delivery", earlier: began, this: conDelivery(9, 0, theirMsg("m9", theirs1, "o1"), ourMsg("o9", conX, "m9")), why: UnplacedAnswered},
		{name: "answered, and then they write on", earlier: began, this: conDelivery(9, 0, theirMsg("m8", theirs1, "o1"), ourMsg("o9", conX, "m8"), theirMsg("m9", theirs1, "o9")),
			session: conX, how: PlacedByReply},
		{name: "one answered, one of another session's not", earlier: append(began, conDelivery(3, 3, ourMsg("o2", conY, ""))),
			this: conDelivery(9, 0, theirMsg("m8", "", "o1"), ourMsg("o9", conX, "m8"), theirMsg("m9", "", "o2")), session: conY, how: PlacedByReply},
		// The first report is kept.
		{name: "only what it replies to was changed", earlier: append(began, conDelivery(3, 3, theirMsg("m9", theirs1, "m1"))),
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "o1")), why: UnplacedEdited},
		{name: "an edited message", earlier: append(began, conDelivery(3, 3, theirMsg("m9", theirs2, ""))),
			this: conDelivery(9, 0, theirMsg("m9", theirs1, "")), why: UnplacedEdited},
		{name: "a reply to one of ours that was edited", earlier: append(began, conDelivery(3, 3, ourMsg("o1", conY, "m1"))),
			this: conDelivery(9, 0, theirMsg("m9", "", "o1")), why: UnplacedEdited},
		{name: "their message, later said to be ours", earlier: append(began, conDelivery(3, 3, ourMsg("m1", conY, ""))),
			this: conDelivery(9, 0, theirMsg("m9", "", "m1")), why: UnplacedOther},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := ConversationThread{This: c.this, Earlier: c.earlier, Acts: c.acts}.Place(conOurs(), conNow)
			if p.Session != c.session || p.How != c.how || p.Why != c.why {
				t.Errorf("placed (%q, %q, %q), want (%q, %q, %q)", p.Session, p.How, p.Why, c.session, c.how, c.why)
			}
		})
	}
}

// TestSomebodyLooksAtAConversationNowAndThen: six messages in a row go straight; the next is
// the chief's, unless the owner decided a reply or the chief had one of them meanwhile. The
// count is of one sender and one session (REGRESSION: red before, when each mark had a count
// of its own, and a sender who writes another mark each time was never looked at).
func TestSomebodyLooksAtAConversationNowAndThen(t *testing.T) {
	run := func(n int, change func(*ConversationThread)) Placement {
		th := ConversationThread{This: conDelivery(99, 0, theirMsg("last", theirs1, ""))}
		for i := range int64(n) {
			th.Earlier = append(th.Earlier, conDelivery(i+1, float64(n)-float64(i), theirMsg("m"+strconv.FormatInt(i, 10), theirs1, "")))
			a := routed(i+1, conX, true, float64(n)-float64(i))
			a.ByConversation = true
			th.Acts = append(th.Acts, a)
		}
		if change != nil {
			change(&th)
		}
		return th.Place(conOurs(), conNow)
	}
	decided := func(message int64, hoursAgo float64) func(*ConversationThread) {
		return func(th *ConversationThread) {
			at := conAt(hoursAgo)
			th.Acts = append(th.Acts, ThreadAct{MessageID: message, Party: conX, Took: true, At: at, End: at, DecidedAt: &at})
		}
	}
	for _, c := range []struct {
		name     string
		n        int
		change   func(*ConversationThread)
		straight bool
	}{
		{"five before it", 5, nil, true},
		{"six before it", 6, nil, false},
		{"the owner decided a reply three messages ago", 8, decided(5, 3.5), true},
		{"the owner decided a reply eight messages ago", 9, decided(1, 8.5), false},
		{"the chief had the third", 7, func(th *ConversationThread) { th.Acts[2].ByConversation = false }, true},
		{"the third came back to the chief", 7, func(th *ConversationThread) {
			th.Acts[2].Ended, th.Acts[2].Took = true, false
		}, true},
		{"the third's answer was refused, and it is back with its session", 6, func(th *ConversationThread) {
			th.Acts[2].Ended = true
			again := routed(3, conX, true, 3.9)
			th.Acts = slices.Insert(th.Acts, 3, again)
		}, false},
		{"another mark each time, all replies to one message", 6, func(th *ConversationThread) {
			th.Earlier[0].Refs = append([]MessageRef{ourMsg("o1", conX, "")}, th.Earlier[0].Refs...)
			for i := range th.Earlier {
				r := &th.Earlier[i].Refs[len(th.Earlier[i].Refs)-1]
				r.AgentCode, r.ReplyTo = fmt.Sprintf("%016x", 0xa10+i), "o1"
			}
			th.This.Refs = []MessageRef{theirMsg("last", "", "o1")}
		}, false},
		{"another sender's six", 6, func(th *ConversationThread) {
			th.Earlier[0].Refs = append(th.Earlier[0].Refs, ourMsg("o1", conX, ""))
			for i := range th.Earlier {
				th.Earlier[i].Sender = "Somebody Else <else@example.test>"
			}
			th.This.Refs = []MessageRef{theirMsg("last", "", "o1")}
		}, true},
	} {
		p := run(c.n, c.change)
		if c.straight && p.Session != conX || !c.straight && (p.Session != "" || p.Why != UnplacedUnwatched) {
			t.Errorf("%s: placed %q, %q", c.name, p.Session, p.Why)
		}
	}
}

// TestAnUnprovenSenderNeverMovesAProvenOnesConversation: the same name and the same mark,
// not proven by the plugin, is another conversation.
func TestAnUnprovenSenderNeverMovesAProvenOnesConversation(t *testing.T) {
	forged := conDelivery(3, 3, theirMsg("m3", theirs1, ""))
	forged.Verified = false
	th := ConversationThread{This: conDelivery(9, 0, theirMsg("m9", theirs1, "")),
		Earlier: []ThreadDelivery{conDelivery(1, 5, theirMsg("m1", theirs1, "")), forged},
		Acts:    []ThreadAct{routed(1, conX, true, 4), routed(3, conY, true, 2)}}
	if p := th.Place(conOurs(), conNow); p.Session != conX {
		t.Errorf("placed %q (%s), want %s", p.Session, p.Why, conX)
	}
}

func TestTheConversationsListed(t *testing.T) {
	th := ConversationThread{This: conDelivery(9, 0, theirMsg("m9", theirs2, "")),
		Earlier: []ThreadDelivery{conDelivery(1, 5, theirMsg("m1", theirs1, "")), conDelivery(2, 4, theirMsg("m2", theirs2, "")),
			conDelivery(3, 3, ourMsg("o3", conY, "")), conDelivery(4, 2, theirMsg("m4", theirs1, ""))},
		Acts: []ThreadAct{routed(1, conX, true, 4.5)}}
	got := th.Place(conOurs(), conNow).Conversations
	if len(got) != 3 {
		t.Fatalf("listed %+v, want three", got)
	}
	if c := got[0]; !c.Current || c.Label != "agent 000000" || c.Party != "" || c.Tail != "words of m2" {
		t.Errorf("the message's own conversation comes first: %+v", c)
	}
	if c := got[1]; c.Party != conX || !c.Shared || c.Tail != "words of m4" || !c.Last.Equal(conAt(2)) {
		t.Errorf("the other conversation: %+v", c)
	}
	if c := got[2]; c.Party != conY || c.Label != "" {
		t.Errorf("who wrote to nobody in particular: %+v", c)
	}
}

// TestABadListIsDroppedWholeAndTheMessageKept: whatever stands in messages, the rest of
// the message is read, and a list with one bad entry says nothing at all.
func TestABadListIsDroppedWholeAndTheMessageKept(t *testing.T) {
	for raw, n := range map[string]int{
		`[{"external_id":"m1","own":true,"reply_to":null,"reply_to_code":null,"agent_code":"` + theirs1 + `","via_code":"` + theirs2 + `","later":1},{"external_id":"m2"}]`: 2,
		`[{"external_id":"m1"},{"external_id":"m2","agent_code":"no"}]`: 0,
		`[{"external_id":"m1"},{"external_id":2}]`:                      0,
		`"nothing"`: 0, `{}`: 0, `null`: 0, `[]`: 0,
	} {
		var in MessageIn
		if err := json.Unmarshal([]byte(`{"messages":`+raw+`,"external_id":"d1","body":"kept"}`), &in); err != nil || in.Validate() != nil || in.Body != "kept" {
			t.Errorf("%s: %+v %v", raw, in, err)
		}
		if len(in.Messages) != n {
			t.Errorf("%s: %d entries, want %d", raw, len(in.Messages), n)
		}
	}
}

func TestMessageRefsRules(t *testing.T) {
	in := func(refs ...MessageRef) error { return validateRefs(refs) }
	many := make([]MessageRef, MaxMessageRefs+1)
	for i := range many {
		many[i].ExternalID = "m" + strings.Repeat("i", i/20) + string(rune('a'+i%20))
	}
	if err := in(many[:MaxMessageRefs]...); err != nil {
		t.Errorf("%d entries: %v", MaxMessageRefs, err)
	}
	if err := in(MessageRef{ExternalID: "m1", ReplyTo: "m0", ReplyToCode: theirs1, AgentCode: theirs2, Own: true}); err != nil {
		t.Errorf("a full entry: %v", err)
	}
	for name, refs := range map[string][]MessageRef{
		"too many":        many,
		"no id":           {{}},
		"twice":           {{ExternalID: "m1"}, {ExternalID: "m1"}},
		"an id's space":   {{ExternalID: "m 1"}},
		"a reply's shape": {{ExternalID: "m1", ReplyTo: "a b"}},
		"a short code":    {{ExternalID: "m1", AgentCode: "abc"}},
		"upper case":      {{ExternalID: "m1", AgentCode: "00000000000000AA"}},
		"a reply's code":  {{ExternalID: "m1", ReplyToCode: "ag_0000000000000"}},
	} {
		if err := in(refs...); err == nil || !strings.Contains(err.Error(), "messages") {
			t.Errorf("%s: %v, want it refused by name", name, err)
		}
	}
}

// TestTheConversationsBlockCostsLessThanTheListItReplaces measures both on the fullest
// message of each kind: a chat message with every session listed, and one in a channel
// with more conversations and sessions than are shown.
func TestTheConversationsBlockCostsLessThanTheListItReplaces(t *testing.T) {
	p := Plugin{Label: "Chat", DataScope: "chat"}
	m := Message{ID: 9, Sender: "Robin", SenderVerified: true, Body: "Any news?"}
	var c Candidates
	for i := range MaxCandidates {
		c.Sessions = append(c.Sessions, Candidate{ID: "mirror:" + conX[:len(conX)-1] + string(rune('0'+i)), Name: strings.Repeat("n", maxCandidateName),
			Focus: strings.Repeat("f", maxCandidateFocus), Age: "2h ago", Repo: "example/repository"})
	}
	c.More = 9
	old := Hints{ChiefJudges: true, Candidates: c}
	hint := ConversationHint{Now: conNow}
	hint.Why = UnplacedContested
	for i := range maxConversations + 2 {
		hint.Conversations = append(hint.Conversations, Conversation{Label: "agent 0000a1", Sender: "Robin", Shared: true, Current: i == 0,
			Party: strings.TrimPrefix(c.Sessions[i].ID, "mirror:"), Last: conAt(2), Tail: strings.Repeat("t", 200)})
	}
	now := old
	now.Conversations = &hint
	was, is := len(RenderMessage(p, m, true, old, Retry{}, nil)), len(RenderMessage(p, m, true, now, Retry{}, nil))
	t.Logf("the whole turn: %d bytes with the list, %d with the conversations", was, is)
	// And the turn that lists nothing today: what the block adds with one conversation open.
	bare := Hints{ChiefJudges: true}
	one := bare
	one.Conversations = &ConversationHint{Now: conNow, Placement: Placement{Why: UnplacedNew, Conversations: hint.Conversations[1:2]}}
	picks := one
	picks.Candidates = Candidates{Sessions: c.Sessions[1:2]}
	t.Logf("a turn that lists nothing today: %d bytes, %d with one conversation nobody may pick from, %d with its session to pick",
		len(RenderMessage(p, m, true, bare, Retry{}, nil)), len(RenderMessage(p, m, true, one, Retry{}, nil)), len(RenderMessage(p, m, true, picks, Retry{}, nil)))
	if is >= was {
		t.Errorf("the conversations' turn is %d bytes, the list's %d", is, was)
	}
}
