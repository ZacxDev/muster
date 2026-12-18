package ui

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/fence"
)

// deliveryOf is a delivery of an answer as muster renders one
// (internal/api renderAttentionAnswer's shape; TestTheAnswerDeliveryIsHiddenFromTheTranscript
// in internal/api pins the real renderer to IsAttentionAnswerDelivery).
func deliveryOf(marker string) string {
	return fence.Block{Preface: "muster: your owner answered attention #41, which you asked. The block below is your question.",
		Marker: marker, Count: 1, Lines: []string{"question:", "  Which model?", "answer:", "  model-q-7"}}.Render(fence.NewNonce())
}

// 🔴 muster's delivery of the owner's answer is the CHIEF's input, not the
// person's line: the transcript draws no bubble for it (its card shows the
// answer). A typed row with the very same text is the person's own line and is
// drawn; so is an untyped row fenced with another marker, and the reply.
func TestTheAnswerDeliveryIsNotDrawnAsTheOwnersBubble(t *testing.T) {
	delivery := deliveryOf(AttentionAnswerMarker)
	html := render(chatLogInner(AgentDetailView{Name: "chief", Status: "running", Messages: []ChatLine{
		{Role: "user", Content: "start an agent", ID: 1, Typed: true},
		{Role: "user", Content: delivery, ID: 2},
		{Role: "assistant", Content: "the reply after the answer", ID: 3},
	}}))
	if strings.Contains(html, `data-msg-id="2"`) || strings.Contains(html, "untrusted nonce") || strings.Contains(html, "model-q-7") {
		t.Errorf("the delivery is drawn as a bubble:\n%s", html)
	}
	for _, want := range []string{`data-msg-id="1"`, `data-msg-id="3"`, "the reply after the answer"} {
		if !strings.Contains(html, want) {
			t.Errorf("the transcript lacks %s:\n%s", want, html)
		}
	}
	// The controls: the same text TYPED is drawn; an untyped block with
	// another marker is drawn.
	typed := render(chatLogInner(AgentDetailView{Name: "chief", Status: "running", Messages: []ChatLine{
		{Role: "user", Content: delivery, ID: 4, Typed: true},
		{Role: "user", Content: deliveryOf("plugin-message"), ID: 5},
	}}))
	for _, want := range []string{`data-msg-id="4"`, `data-msg-id="5"`} {
		if !strings.Contains(typed, want) {
			t.Errorf("a row that is not muster's answer delivery is hidden (%s):\n%s", want, typed)
		}
	}
}
