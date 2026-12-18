package ui

import (
	"strings"

	"github.com/ZacxDev/muster/internal/fence"
)

// AttentionAnswerMarker is the fence marker of muster's delivery of the
// owner's answer to the chief's own question (internal/api
// renderAttentionAnswer): the turn that tells the chief "your owner answered
// attention #N", with the question and the answer fenced.
const AttentionAnswerMarker = "attention-answer"

// attentionAnswerLead is how that delivery's preface begins.
const attentionAnswerLead = "muster: your owner answered attention #"

// IsAttentionAnswerDelivery reports whether a chat row is muster's delivery of
// an owner's answer: a user row NO PERSON TYPED (typed false: a person's own
// line can never hide itself by imitating one) whose content is exactly one
// block Render wrote with AttentionAnswerMarker, under muster's preface.
//
// 🔴 HIDDEN FROM THE TRANSCRIPT, NEVER FROM THE CHIEF. The chief reads the
// row as its turn's input (it is stored, and replayed, unchanged); the person
// already sees their answer on the question's own card ("You answered"), so
// the fenced block — nonce, markers, the question again — drawn as their own
// bubble was noise in their voice.
func IsAttentionAnswerDelivery(role string, typed bool, content string) bool {
	if role != "user" || typed || !strings.HasPrefix(content, attentionAnswerLead) {
		return false
	}
	b, _, ok := fence.Parse(content)
	return ok && b.Marker == AttentionAnswerMarker
}
