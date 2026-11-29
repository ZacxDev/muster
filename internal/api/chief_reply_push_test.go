package api

import (
	"context"
	"net/url"
	"strings"
	"testing"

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
