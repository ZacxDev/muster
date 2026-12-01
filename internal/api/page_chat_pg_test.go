package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// THE CHAT BLOCK THROUGH muster (internal/pages chat.go; docs/pages.md
// "Chat"): published by the page tools; a version of a chat and markdown is
// script-free, so the owner's view has no "Send as you?" bar and ONE press of
// Approve is ONE recorded response (by_owner); Feedback needs its note; a
// link's viewer's decision is recorded too, and page_responses hands both
// over as {decision, feedback?}. Every name is invented.

const chatPageBlocks = `[
 {"type":"markdown","text":"## Replies\nDecide each one."},
 {"type":"chat","id":"ana","label":"Ana (WhatsApp)","header":"Runs a bakery.","variants":["EN","ES"],
  "messages":[{"from":"them","text":"Hola","time":"9:14","variants":{"EN":"Hello"}},{"from":"them","media":"audio"}],
  "draft":{"text":"Hola Ana","variants":{"EN":"Hi Ana"}},
  "decision_labels":{"approve":"Approve & send","feedback":"Feedback / question"}}
]`

// TestAChatPageRecordsOnePressFromTheOwnersView: the owner's view of a chat
// and markdown draws no bar and keeps only the language; the owner's one
// Approve is one response, by_owner; a Feedback without its note is refused
// with the sentence and records nothing; a link's viewer's Feedback is
// recorded with its note.
func TestAChatPageRecordsOnePressFromTheOwnersView(t *testing.T) {
	f := newPageFixture(t)
	out := f.tool(t, f.agent, pageCreateTool, map[string]any{"title": "Replies", "blocks": json.RawMessage(chatPageBlocks)})
	id := pnum(out["page_id"])
	if id <= 0 {
		t.Fatalf("page_create: %v", out)
	}
	w := f.get(t, "/pages/"+strconv.FormatInt(id, 10)+"/view", f.ownerHdr())
	body := w.Body.String()
	i := strings.Index(body, "<script nonce=")
	if w.Code != http.StatusOK || i < 0 {
		t.Fatalf("the owner's view: %d", w.Code)
	}
	if strings.Contains(body[:i], "data-send-confirm") || !strings.Contains(body[i:], ",CONFIRM=false,") {
		t.Error("the owner's view of a chat and markdown keeps the Send as you? bar")
	}
	if !strings.Contains(body[i:], `KEEPS=["variant"]`) {
		t.Errorf("the shell keeps other keys than the chat's language: %s", body[i:i+400])
	}

	if w := f.ownerSubmit(t, id, 1, "ana", `{"decision":"feedback"}`, f.ownerHdr()); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "feedback needs a note") {
		t.Errorf("a Feedback without its note: %d %s", w.Code, w.Body.String())
	}
	if w := f.ownerSubmit(t, id, 1, "ana", `{"decision":"approve"}`, f.ownerHdr()); w.Code != http.StatusOK {
		t.Fatalf("the owner's Approve: %d %s", w.Code, w.Body.String())
	}
	rs, err := f.pages.Responses(f.as(f.owner, authz.ViaSession), id, 0, 10)
	if err != nil || len(rs) != 1 || !rs[0].ByOwner || string(rs[0].Data) != `{"decision": "approve"}` {
		t.Fatalf("after one press: %v %+v, want one by_owner approve", err, rs)
	}

	l := f.liveLink(t, f.owner, id)
	if w := f.submit(t, l.Token, "ana", `{"decision":"feedback","feedback":"  Ask what day suits her.  "}`); w.Code != http.StatusOK {
		t.Fatalf("a viewer's Feedback: %d %s", w.Code, w.Body.String())
	}
	res := f.tool(t, f.agent, pageResponsesTool, map[string]any{"page_id": id})
	text, _ := res["responses"].(string)
	if pnum(res["count"]) != 2 {
		t.Fatalf("page_responses: %v", res)
	}
	for _, want := range []string{
		`"by_owner":true,"component":"ana","data":{"decision":"approve"}`,
		`"by_owner":false,"component":"ana","data":{"decision":"feedback","feedback":"Ask what day suits her."}`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("page_responses lacks %q:\n%s", want, text)
		}
	}
}
