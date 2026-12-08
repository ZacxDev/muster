package ui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE CHIEF'S CLAUDE ACCOUNTS AT THEIR LIMIT (internal/api chief_limit.go;
// docs/chief.md "When the chief's Claude account reaches its limit"). Three
// things are drawn in the chief's chat:
//
//   - ACCOUNT MOVED (ChatKindAccountMoved, a stored part): the chief moved to
//     another Claude account and the message was sent again — one quiet line,
//     naming the account by its place, never its name.
//   - THE LIMIT CARD (ChatKindClaudeLimit, a stored part): no account is
//     usable — when the earliest resets, and, where the chief's OpenRouter
//     sessions are offered to the viewer (ChiefChatBar.OpenRouter: the admin's
//     chief, the door on), "Continue on OpenRouter" with the model picker on
//     its default (ChiefChatBar.FallbackModel).
//   - SWITCH BACK (ChiefChatBar.ClaudeBack, drawn, not stored): on a chat that
//     "Continue on OpenRouter" opened, once a Claude account is usable again.
//     A button; nothing switches on its own (operator decision).

// The stored parts' kinds.
const (
	ChatKindClaudeLimit  = "claude_limit"
	ChatKindAccountMoved = "account_moved"
)

// The cards' data attributes: what both test tiers read.
const (
	claudeLimitAttr        = "data-claude-limit"
	claudeLimitResetAttr   = "data-claude-limit-reset"
	ClaudeFallbackFormAttr = "data-claude-fallback"
	accountMovedAttr       = "data-account-moved"
	ClaudeBackAttr         = "data-claude-back"
)

// ClaudeLimitCard is the limit card's content, stored as JSON.
type ClaudeLimitCard struct {
	// ResetsAt is when the earliest of the chief's accounts stops being at its
	// limit, as the account pool or the limit message stated it; zero when no
	// time is known.
	ResetsAt time.Time `json:"resets_at,omitzero"`
	// Pinned: the chief runs on ONE account it is pinned to (no failover), and
	// ResetsAt is that account's.
	Pinned bool `json:"pinned,omitempty"`
}

// ChiefFallbackPath is chat sid's "Continue on OpenRouter" (POST, model).
func ChiefFallbackPath(agentID, sid int64) string {
	return agentSessionsPath(agentID) + "/" + strconv.FormatInt(sid, 10) + "/fallback"
}

// ChiefSwitchBackPath is OpenRouter chat sid's "Switch back to Claude" (POST).
func ChiefSwitchBackPath(agentID, sid int64) string {
	return agentSessionsPath(agentID) + "/" + strconv.FormatInt(sid, 10) + "/switch-back"
}

// claudeLimitNow is the clock the card's "in 3h 12m" reads (tests set it).
var claudeLimitNow = time.Now

// ClaudeResetText is t as the card and the notice say it: "Dec 7, 21:45 UTC
// (in 3h 12m)", rounded up to the minute so the account is never said to be
// back before it is; "" for a zero time.
func ClaudeResetText(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.UTC()
	if r := t.Truncate(time.Minute); !r.Equal(t) {
		t = r.Add(time.Minute)
	}
	s := t.Format("Jan 2, 15:04") + " UTC"
	if left := t.Sub(now).Round(time.Minute); left > 0 {
		s += fmt.Sprintf(" (in %dh %02dm)", int(left.Hours()), int(left.Minutes())%60)
	}
	return s
}

// claudeLimitCard draws the card for a stored part's content; b is the chat's
// bar (nil off a chief chat: then no action).
func claudeLimitCard(content string, b *ChiefChatBar, surface ChatSurface) g.Node {
	var c ClaudeLimitCard
	_ = json.Unmarshal([]byte(content), &c)
	who := "Every Claude account this chief can use is at its usage limit."
	if c.Pinned {
		who = "This chief is pinned to one Claude account, and it is at its usage limit."
	}
	lines := []g.Node{
		P(Class("text-sm font-semibold text-fg"), g.Text("Claude usage limit reached — your message was not answered")),
		P(Class("text-xs text-fg2"), g.Text(who)),
	}
	when := "No reset time is known yet."
	if r := ClaudeResetText(c.ResetsAt, claudeLimitNow()); r != "" {
		when = "Claude is back " + r + "."
	}
	lines = append(lines, P(g.Attr(claudeLimitResetAttr, ""), Class("text-xs text-fg2"), g.Text(when)))
	if b != nil && b.OpenRouter && !b.SharedRoom {
		lines = append(lines, claudeFallbackForm(b, surface))
	} else {
		lines = append(lines, P(Class("text-xs text-muted"), g.Text("Send your message again once Claude is back.")))
	}
	return Div(
		g.Attr(claudeLimitAttr, ""),
		g.Attr("role", "status"),
		Class("flex flex-col gap-1.5 rounded-xl bg-s1 p-3 ring-1 ring-inset ring-line"),
		g.Group(lines),
	)
}

// claudeFallbackForm is the card's "Continue on OpenRouter": the OpenRouter
// model pick on its default, and the button.
func claudeFallbackForm(b *ChiefChatBar, surface ChatSurface) g.Node {
	return Form(
		g.Attr(ClaudeFallbackFormAttr, ""),
		chiefChatPost(surface, onSurface(surface, ChiefFallbackPath(b.AgentID, b.SessionID))),
		hx("hx-disabled-elt", "find button"),
		Class("mt-1 flex flex-col gap-2"),
		P(Class("text-xs text-fg2"), g.Text("Or continue this conversation now on an OpenRouter model: a new chat starts from its last 20 messages.")),
		Div(
			Class("flex items-start gap-2"),
			openRouterModelFieldWith("claude-fallback-"+strconv.FormatInt(b.SessionID, 10), b.FallbackModel),
			Button(
				Type("submit"),
				Class("press min-h-[40px] shrink-0 rounded-lg bg-accent px-3 text-xs font-semibold text-on-accent transition hover:bg-accent/90 disabled:opacity-60"),
				g.Text("Continue on OpenRouter"),
			),
		),
	)
}

// accountMovedNote draws the "moved to another account" line.
func accountMovedNote(content string) g.Node {
	return P(g.Attr(accountMovedAttr, ""), g.Attr("role", "status"),
		Class("px-1 text-xs text-muted"), g.Text(content))
}

// claudeBackCard is the "Switch back to Claude" offer, nil unless b offers it.
func claudeBackCard(b *ChiefChatBar, surface ChatSurface) g.Node {
	if b == nil || !b.ClaudeBack || b.SharedRoom {
		return nil
	}
	return Div(
		g.Attr(ClaudeBackAttr, ""),
		g.Attr("role", "status"),
		Class("flex flex-col gap-1.5 rounded-xl bg-s1 p-3 ring-1 ring-inset ring-line"),
		P(Class("text-sm font-semibold text-fg"), g.Text("Claude is available again")),
		P(Class("text-xs text-fg2"), g.Text("Carry this conversation back to your Claude chat: its last 20 messages go with it. Nothing switches on its own.")),
		Form(
			chiefChatPost(surface, onSurface(surface, ChiefSwitchBackPath(b.AgentID, b.SessionID))),
			hx("hx-disabled-elt", "find button"),
			Button(
				Type("submit"),
				Class("press min-h-[40px] rounded-lg bg-accent px-3 text-xs font-semibold text-on-accent transition hover:bg-accent/90 disabled:opacity-60"),
				g.Text("Switch back to Claude"),
			),
		),
	)
}
