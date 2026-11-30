package api

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/push"
)

// TestTheAccountPageHasTheChiefReplyToggle: Account → Notifications draws
// "Your chief replied…" as a toggle, ON for a user who never touched it, and
// unchecking it (the form's other boxes kept) mutes chief_reply alone.
func TestTheAccountPageHasTheChiefReplyToggle(t *testing.T) {
	store := &memPush{}
	_, h := pushServer(t, store, &recPusher{}, 7)
	page := pushDo(t, h, "GET", "/account", "").Body.String()
	if !strings.Contains(page, `value="chief_reply" checked`) || !strings.Contains(page, "Your chief replied while you were away from its chat") {
		t.Fatal("the account page has no chief-reply toggle on by default")
	}
	var on []string
	for _, e := range push.Events {
		if e.Name != push.EventChiefReply {
			on = append(on, e.Name)
		}
	}
	if rec := pushDo(t, h, "POST", accountPushPrefsPath, url.Values{"on": on}.Encode()); rec.Code != 303 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if got, _ := store.Muted(context.Background(), 7); len(got) != 1 || got[0] != push.EventChiefReply {
		t.Fatalf("muted = %v; want [chief_reply]", got)
	}
	page = pushDo(t, h, "GET", "/account", "").Body.String()
	if strings.Contains(page, `value="chief_reply" checked`) || !strings.Contains(page, `value="chief_reply"`) {
		t.Fatal("the page does not show the chief-reply toggle off")
	}
}

// TestTheChiefReplyPreview: the body is the reply's first line of prose,
// plain, with fenced code skipped and a bare address said as "a link", cut;
// a reply with no prose says so in words.
func TestTheChiefReplyPreview(t *testing.T) {
	long := strings.Repeat("word ", 60)
	for _, c := range []struct{ in, want string }{
		{"**Shipped** the `fix` — see [the PR](https://github.com/x/y/pull/1).", "Shipped the fix — see the PR."},
		{"```go\nfunc x() {}\n```\n\n- first point", "first point"},
		{"https://ci.example.com/run/9\nThe build is green.", "The build is green."},
		{"Look at https://example.com/a now", "Look at a link now"},
		{"```\nonly code\n```", chiefReplyNoPreview},
		{"", chiefReplyNoPreview},
		{long, push.CutClusters(strings.TrimSpace(long), chiefReplyBodyMax)},
	} {
		if got := chiefReplyPreview([]agents.TurnPart{{Kind: "tool_call", Content: "not this"}, {Kind: "text", Content: c.in}}); got != c.want {
			t.Errorf("preview(%q) = %q; want %q", c.in, got, c.want)
		}
	}
}

// TestTheChiefReplyPreviewRedactsSecrets (round 0 D2): a token in the reply's
// first line never reaches the lock screen — it reads «redacted».
func TestTheChiefReplyPreviewRedactsSecrets(t *testing.T) {
	tok := "ghp_" + strings.Repeat("A1b2C3d4E5", 4)[:36]
	got := chiefReplyPreview([]agents.TurnPart{{Kind: "text", Content: "Set the token to " + tok + " and redeploy."}})
	if strings.Contains(got, tok) || strings.Contains(got, "ghp_") || got != "Set the token to «redacted» and redeploy." {
		t.Fatalf("preview = %q; want the token redacted", got)
	}
}

// TestAChatKeepsAtMostEightClients (round 1): a ninth client on one chat drops
// the one heard from longest ago — here the only VISIBLE one, so the chat
// reads away; another chat's clients are untouched; and an expired client of
// any chat is swept by a later write once chatPresenceSweepEvery has passed.
func TestAChatKeepsAtMostEightClients(t *testing.T) {
	var c chiefReplyState
	t0 := time.Unix(1_800_000_000, 0)
	k, other := presenceChat{1, 10}, presenceChat{1, 11}
	c.setPresence(other, "o", 0, true, t0)
	c.setPresence(k, "c0", 0, true, t0)
	for i := 1; i < chatPresenceClientsPerChat; i++ {
		c.setPresence(k, "c"+strconv.Itoa(i), 0, false, t0.Add(time.Duration(i)*time.Millisecond))
	}
	if n := c.clients(1, 10); n != chatPresenceClientsPerChat || !c.viewing(1, 10, t0.Add(time.Second)) {
		t.Fatalf("instrument check: %d clients, viewing %v; want %d and true", n, c.viewing(1, 10, t0.Add(time.Second)), chatPresenceClientsPerChat)
	}
	c.setPresence(k, "c-new", 0, false, t0.Add(time.Second))
	if n := c.clients(1, 10); n != chatPresenceClientsPerChat {
		t.Fatalf("a ninth client: %d kept; want the cap, %d", n, chatPresenceClientsPerChat)
	}
	if c.viewing(1, 10, t0.Add(2*time.Second)) {
		t.Fatal("the oldest client (the visible one) was not the one dropped")
	}
	if c.clients(1, 11) != 1 || !c.viewing(1, 11, t0.Add(2*time.Second)) {
		t.Fatal("another chat's client was dropped by this chat's cap")
	}
	// A write long after: every expired client of every chat is swept.
	later := t0.Add(chatPresenceSweepEvery + chatPresenceTTL + time.Second)
	c.setPresence(presenceChat{2, 20}, "x", 0, true, later)
	if c.clients(1, 10) != 0 || c.clients(1, 11) != 0 {
		t.Fatalf("expired clients kept after the sweep: %d, %d", c.clients(1, 10), c.clients(1, 11))
	}
}

// TestALateReportDoesNotUndoANewerOne: a client's "visible" (seq 1) arriving
// after its "hidden" (seq 2) is dropped: the chat stays away. seq 0 is
// unordered and always taken.
func TestALateReportDoesNotUndoANewerOne(t *testing.T) {
	var c chiefReplyState
	t0 := time.Unix(1_800_000_000, 0)
	k := presenceChat{1, 10}
	c.setPresence(k, "tab", 2, false, t0)
	c.setPresence(k, "tab", 1, true, t0.Add(time.Millisecond))
	if c.viewing(1, 10, t0.Add(time.Second)) {
		t.Fatal("a late visible report (seq 1) undid the newer hidden one (seq 2)")
	}
	c.setPresence(k, "tab", 3, true, t0.Add(2*time.Millisecond))
	if !c.viewing(1, 10, t0.Add(time.Second)) {
		t.Fatal("control: a newer visible report (seq 3) was not taken")
	}
	c.setPresence(k, "tab", 0, false, t0.Add(3*time.Millisecond))
	if c.viewing(1, 10, t0.Add(time.Second)) {
		t.Fatal("an unordered (seq 0) hidden report was not taken")
	}
}
