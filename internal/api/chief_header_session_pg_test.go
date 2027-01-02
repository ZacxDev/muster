package api

import (
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/ui"
)

// headerChip walks the chief PAGE of chat sid the way the browser does: it
// GETs the page, reads the header's context slot (its chat id and the partial
// it loads) and GETs that partial. It returns the slot's chat id and the
// answer's body ("" when the chat has no reading).
func (f *chatsFixture) headerChip(t *testing.T, sid int64) (slot string, body string) {
	t.Helper()
	w := f.call(t, http.MethodGet, ui.AgentSessionHref(f.chief.Name, sid), nil, f.operator())
	if w.Code != http.StatusOK {
		t.Fatalf("GET the chief page of chat %d: %d", sid, w.Code)
	}
	page := w.Body.String()
	tag := regexp.MustCompile(`<span id="chief-context"[^>]*>`).FindString(page)
	if tag == "" {
		t.Fatalf("the chief page of chat %d draws no header context slot", sid)
	}
	m := regexp.MustCompile(`data-chief-context-slot="(\d+)"`).FindStringSubmatch(tag)
	g := regexp.MustCompile(` hx-get="([^"]*)"`).FindStringSubmatch(tag)
	if m == nil || g == nil {
		t.Fatalf("the header slot names no chat or no partial: %s", tag)
	}
	a := f.call(t, http.MethodGet, html.UnescapeString(g[1]), nil, f.operator())
	if a.Code != http.StatusOK {
		t.Fatalf("GET the header slot's partial %s: %d %s", g[1], a.Code, a.Body)
	}
	return m[1], strings.TrimSpace(a.Body.String())
}

// TestTheHeaderChipIsTheOpenChats: the chief page's header chip, walked from
// the page itself (its slot, then the partial the slot loads), reads the chat
// ON SCREEN — on a side chat that is the side chat's fill and model, never the
// primary's — and a chat with no reading yet draws no chip at all (not the
// primary's). Both headers: a gateway chief's (the second row) and a
// claude-code chief's (the folded one).
//
// The two readings are pairwise distinct in every field the chip shows: the
// primary 62,468 of 200,000 (31%, untinted) on vendor-a/model-alpha-31, the
// side chat 144,123 of 200,000 (72%, warn) on vendor-b/model-beta-72. The
// newest row of the chief is the PRIMARY's, so a chip reading "the chief's
// latest" rather than its chat's would show 31% on the side chat.
//
// An INVARIANT GUARD, not a regression test: it is green on the code it was
// written against (the slot already names the open chat). It goes red when the
// slot names the primary (its slot assertion and its chip readings) or when the
// partial reads the primary's row whatever chat it is asked for (its chip
// readings and the bare chat's empty answer).
func TestTheHeaderChipIsTheOpenChats(t *testing.T) {
	for _, kind := range []string{"", agents.KindClaudeCode} {
		name := kind
		if name == "" {
			name = "gateway"
		}
		t.Run(name, func(t *testing.T) {
			f := newChatsFixture(t, kind)
			ctx := asUser(1)
			primary, err := f.srv.primarySession(ctx, f.chief)
			if err != nil {
				t.Fatal(err)
			}
			side := f.sideChat(t)
			cu := chiefusage.NewPG(f.pool)
			record := func(sess int64, model string, tokens int64) {
				t.Helper()
				if err := cu.RecordTurn(ctx, chiefusage.Turn{Chief: f.chief.ID, Trigger: chiefusage.Trigger{Kind: chiefusage.TriggerOwnerChat},
					Known: true, Tokens: chiefusage.Tokens{Input: tokens, Output: 321}, ContextTokens: tokens, ContextWindow: 200_000,
					SessionID: sess, Model: model}); err != nil {
					t.Fatal(err)
				}
			}
			record(side.ID, "vendor-b/model-beta-72", 144_123)
			record(primary.ID, "vendor-a/model-alpha-31", 62_468) // the chief's newest row
			// A third chat, opened after both readings, with none of its own.
			bare := f.sideChatAfterUse(t, side)

			for _, c := range []struct {
				name                     string
				sid                      int64
				count, level, title, ran string
			}{
				{"side", side.ID, "72%", ui.ContextLevelWarn, "vendor-b/model-beta-72 — 144,123 of 200,000 tokens (72%)", "vendor-b/model-beta-72"},
				{"primary", primary.ID, "31%", "", "vendor-a/model-alpha-31 — 62,468 of 200,000 tokens (31%)", "vendor-a/model-alpha-31"},
			} {
				slot, body := f.headerChip(t, c.sid)
				if want := strconv.FormatInt(c.sid, 10); slot != want {
					t.Errorf("%s: the header slot is chat %s's, want the open chat %s", c.name, slot, want)
				}
				count, level, title := chipReading(body)
				if count != c.count || level != c.level || title != c.title {
					t.Errorf("%s: the header chip reads %q %q %q, want %q %q %q in %s", c.name, count, level, title, c.count, c.level, c.title, body)
				}
				// The ⓘ's "Latest turn ran on" row comes with it: this chat's model.
				if !strings.Contains(body, `data-chief-info-ran="`+c.ran+`"`) {
					t.Errorf("%s: the ⓘ's latest-turn row does not name %q: %s", c.name, c.ran, body)
				}
			}
			slot, body := f.headerChip(t, bare.ID)
			if want := strconv.FormatInt(bare.ID, 10); slot != want {
				t.Errorf("a chat with no reading: the header slot is chat %s's, want %s", slot, want)
			}
			if body != "" {
				t.Errorf("a chat with no reading draws a chip (the primary's would read 31%%): %s", body)
			}
		})
	}
}

// sideChatAfterUse opens another side chat once used has a line: "+" reuses
// an EMPTY side chat, so the one before it is given a message first.
func (f *chatsFixture) sideChatAfterUse(t *testing.T, used agents.ChatSession) agents.ChatSession {
	t.Helper()
	if _, err := agents.NewPG(f.pool).AddChatMessage(asUser(1), agents.ChatMessage{AgentID: f.chief.ID, SessionID: used.ID, Role: "user", Content: "a line"}); err != nil {
		t.Fatal(err)
	}
	before := f.sessions(t)
	w := f.post(t, ui.ChiefSideChatPath(f.chief.ID))
	if w.Code != http.StatusOK {
		t.Fatalf("POST side chat: %d %s", w.Code, w.Body)
	}
	for id, s := range f.sessions(t) {
		if _, ok := before[id]; !ok {
			return s
		}
	}
	t.Fatal("POST side chat made no new session")
	return agents.ChatSession{}
}
