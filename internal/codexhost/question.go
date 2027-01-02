package codexhost

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// THE QUESTIONS CODEX POSTS (its tool request_user_input_async). The tool does not
// stop the turn: the questions are on an AgentMessage item, and an answer is an
// ordinary message from the person whose text is Codex's own envelope, naming the
// question it answers (upstream codex-rs/context-fragments/src/answered_question.rs;
// the same in session files of 0.180.0). So an answer can be written by whoever can
// send a message, and Codex, its terminal and this package read it alike.
//
// A question is OPEN from its item until a reply names it or another turn begins:
// Codex's terminal takes its questions down when the turn that posted them ends,
// and what the person writes next is the answer, whatever its form.

// Question is one open question of a session.
type Question struct {
	Item    string // the id of the item that posted it
	Index   int    // its place there
	Title   string
	Options []string // none: it takes a written answer only
	At      int64    // Unix ms
}

// questionTool is the tool's name, which is part of a question's identity.
const questionTool = "request_user_input_async"

// id is what Codex calls the question in an answer.
func (q Question) id() string {
	b, _ := json.Marshal([]any{questionTool, q.Item, q.Index})
	return string(b)
}

// answeredBy reports whether r answers q. A reply can also name the whole item (an
// older Codex desktop's).
func (q Question) answeredBy(r reply) bool { return r.Item == q.id() || r.Item == q.Item }

// posted is the questions it posts, at being when.
func (it item) posted(at int64) []Question {
	if it.Type != "AgentMessage" || it.ID == "" {
		return nil
	}
	var out []Question
	for i, q := range it.Questions {
		if strings.TrimSpace(q.Title) != "" {
			out = append(out, Question{Item: it.ID, Index: i, Title: q.Title, Options: q.Options, At: at})
		}
	}
	return out
}

// replyTag is the element Codex wraps a person's answer in.
const replyTag = "send_user_message_question_reply"

// reply is one answer in an envelope.
type reply struct {
	Answer   string `json:"answer"`
	Question string `json:"question"`
	Item     string `json:"questionItemId"`
}

// repliesIn is the answers text holds, when the whole of it is an envelope.
func repliesIn(text string) []reply {
	body, ok := strings.CutPrefix(strings.TrimSpace(text), "<"+replyTag+">")
	if !ok {
		return nil
	}
	if body, ok = strings.CutSuffix(body, "</"+replyTag+">"); !ok {
		return nil
	}
	var out []reply
	if json.Unmarshal([]byte(body), &out) == nil {
		return out
	}
	var one reply
	if json.Unmarshal([]byte(body), &one) != nil || one.Item == "" {
		return nil
	}
	return []reply{one}
}

// replies is the answers a message from the person carries.
func (it item) replies() []reply {
	if it.Type != "UserMessage" {
		return nil
	}
	return repliesIn(it.sentText())
}

// maxQuestionEcho bounds the question repeated in an answer, in bytes, as Codex
// bounds it.
const maxQuestionEcho = 512

// AnswerText is the message that answers qs, each with the answer in its place, as
// Codex's own terminal writes one.
//
// Codex looks for "$skill" and "@file" in a message: as there, what the model wrote
// cannot name one, and the person's answer can.
func AnswerText(qs []Question, answers []string) string {
	inert := strings.NewReplacer("$", `\u0024`, "@", `\u0040`)
	quote := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	var out []string
	for i, q := range qs {
		title := q.Title
		if len(title) > maxQuestionEcho {
			n := maxQuestionEcho
			for !utf8.RuneStart(title[n]) {
				n--
			}
			title = title[:n]
		}
		title = strings.NewReplacer("\n", " ", "\r", " ").Replace(title)
		out = append(out, `{"answer":`+quote(answers[i])+`,"question":`+inert.Replace(quote(title))+`,"questionItemId":`+inert.Replace(quote(q.id()))+`}`)
	}
	return "<" + replyTag + ">\n[" + strings.Join(out, ",") + "]\n</" + replyTag + ">"
}
