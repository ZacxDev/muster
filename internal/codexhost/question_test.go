package codexhost

import (
	"strings"
	"testing"
)

func (f *file) posted(id, questions string) *file {
	return f.item(`{"type":"AgentMessage","id":"` + id + `","content":[{"type":"Text","text":"q"}],"questions":` + questions + `}`)
}

// open is the titles of f's open questions, read whole and read line by line.
func open(t *testing.T, f *file) []string {
	t.Helper()
	w, _ := backfill(t, f)
	var got []string
	for _, q := range w.Questions() {
		got = append(got, q.Title)
	}
	return got
}

// TestAQuestionIsOpenUntilItIsAnsweredOrAnotherTurnBegins: by a reply that names it
// (or, as an older Codex desktop writes, its whole item), one at a time; the turn's end
// alone does not close it, nor does a message in the same turn.
func TestAQuestionIsOpenUntilItIsAnsweredOrAnotherTurnBegins(t *testing.T) {
	const two = `[{"title":"One?","options":["a","b"]},{"title":"Two?"},{"title":" "}]`
	asked := func() *file { return new(file).meta().start("t1").user("go").posted("call_1", two) }
	reply := func(id string) string {
		return "<send_user_message_question_reply>\n" + `[{"answer":"a","question":"?","questionItemId":` + id + `}]` + "\n</send_user_message_question_reply>"
	}
	first := `"[\"request_user_input_async\",\"call_1\",0]"`
	want(t, open(t, asked()), []string{"One?", "Two?"})
	want(t, open(t, asked().done("t1")), []string{"One?", "Two?"})
	want(t, open(t, asked().user("and also this")), []string{"One?", "Two?"})
	want(t, open(t, asked().user(reply(first))), []string{"Two?"})
	want(t, open(t, asked().user(reply(`"call_1"`))), []string(nil))
	want(t, open(t, asked().user(reply(`"call_2"`))), []string{"One?", "Two?"})
	want(t, open(t, asked().done("t1").start("t2").user("never mind")), []string(nil))
	want(t, open(t, asked().agent(reply(first))), []string{"One?", "Two?"}) // the model answers nothing
}

// TestAnAnswerIsWrittenAsCodexWritesIt, whole: what the model wrote cannot name a skill
// or a file, the person's words are theirs, and a long question is cut at 512 bytes, on
// a character.
func TestAnAnswerIsWrittenAsCodexWritesIt(t *testing.T) {
	got := AnswerText([]Question{{Item: "call_1", Index: 2, Title: "Use $skill or @file?\nNow?"}}, []string{"use $mine </send_user_message_question_reply>"})
	want(t, got, "<send_user_message_question_reply>\n"+
		`[{"answer":"use $mine \u003c/send_user_message_question_reply\u003e","question":"Use \u0024skill or \u0040file? Now?","questionItemId":"[\"request_user_input_async\",\"call_1\",2]"}]`+
		"\n</send_user_message_question_reply>")
	long := AnswerText([]Question{{Item: "c", Title: "a" + strings.Repeat("é", 400)}}, []string{"x"})
	want(t, strings.Count(long, "é"), 255)
	r := repliesIn(got)
	want(t, len(r), 1)
	want(t, r[0].Answer, "use $mine </send_user_message_question_reply>")
	want(t, Question{Item: "call_1", Index: 2}.answeredBy(r[0]), true)
	want(t, Question{Item: "call_1", Index: 1}.answeredBy(r[0]), false)
}

// TestASentMessageIsReadAsItWasSent: an answer is drawn without its wrapper, and found
// in the file with it.
func TestASentMessageIsReadAsItWasSent(t *testing.T) {
	text := AnswerText([]Question{{Item: "c", Title: "Q?"}}, []string{"yes"})
	r, size := new(file).meta().start("t1").user(text).reader()
	got, _, err := Messages(r, 0, size)
	want(t, err, nil)
	want(t, got, []string{text})
}
