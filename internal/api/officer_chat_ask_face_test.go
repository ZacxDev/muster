package api

import "testing"

// The literal fixtures the face tests read (synthetic: no deployment's ids).
const (
	tLegacyTitle = "Officer marketing:example escalated item 13 (plugin.reply plugin:8:reply-example-4242424242) to you:"
	tLegacyBody  = "The sender asks about queued messages.\n" +
		"target {\"kind\":\"reply\",\"ref\":\"reply-example-4242424242\"}\n" +
		"/srv/notes/reply-draft.md\n" +
		"<<<BODY\nThanks for the update!\nIs it out yet?\nBODY>>>\n\n" +
		"Answer to send the item back to the officer with your answer; dismiss it to leave the item escalated."
)

// TestAnOfficersAskReadsInPlainWords: an escalation filed before asks carried
// the officer's own question is titled by what the item is, in words — no
// officer id, item number, kind or key — with those behind Details; its
// quoted reply is a markdown quote; its raw JSON line and its file path go to
// Details verbatim; its answer mechanics are dropped. A modern ask's title and
// prose body are left exactly as written, and a block whose two marker names
// disagree is not a quote. Values pinned literally.
// RED at main: officerAskFace does not exist (the card drew the head line
// and the raw body as written).
func TestAnOfficersAskReadsInPlainWords(t *testing.T) {
	for _, c := range []struct {
		name, title, body string
		want              askFace
	}{
		{"legacy escalation", tLegacyTitle, tLegacyBody, askFace{
			Title: "It handed you a reply to one of your posts",
			Body:  "The sender asks about queued messages.\n\n> Thanks for the update!\n> Is it out yet?",
			Machine: "Item 13 · plugin.reply · plugin:8:reply-example-4242424242\n" +
				"target {\"kind\":\"reply\",\"ref\":\"reply-example-4242424242\"}\n" +
				"/srv/notes/reply-draft.md",
		}},
		{"unknown kind, no key", "Officer ops:example escalated item 7 (mystery.kind) to you:", "", askFace{
			Title: "It handed you a piece of work", Machine: "Item 7 · mystery.kind",
		}},
		{"modern ask", "Post the launch thread today, or keep it held?", "It is ready; the venue is quiet until noon.\n\n- one\n- two", askFace{
			Title: "Post the launch thread today, or keep it held?", Body: "It is ready; the venue is quiet until noon.\n\n- one\n- two",
		}},
		{"names disagree", "Q?", "<<<BODY\nkept\nTEXT>>>", askFace{Title: "Q?", Body: "<<<BODY\nkept\nTEXT>>>"}},
		{"unclosed block", "Q?", "Before.\n<<<DRAFT\nline one\nline two", askFace{Title: "Q?", Body: "Before.\n\n> line one\n> line two"}},
		{"json in a quote stays", "Q?", "<<<BODY\n{\"a\":1}\nBODY>>>", askFace{Title: "Q?", Body: "> {\"a\":1}"}},
		{"prose with braces stays", "Q?", "Use {name} in the greeting.", askFace{Title: "Q?", Body: "Use {name} in the greeting."}},
	} {
		if got := officerAskFace(c.title, c.body); got != c.want {
			t.Errorf("%s:\n got %#v\nwant %#v", c.name, got, c.want)
		}
	}
}

// TestOrdinaryLinesStayInTheAsksBody: what an officer tells its owner stays
// in the card's body, as written — a short list after a label, a domain with
// a page, a relative path, a fraction, and a fenced block whatever it holds
// (its JSON is not moved out, leaving an empty fence). Only a JSON object (or
// an array holding one) and an absolute path alone go to Details. Values
// pinned literally.
// RED at 84197d5a3: each of the first six lines went to Details (and the
// fence's JSON left an empty fence behind).
func TestOrdinaryLinesStayInTheAsksBody(t *testing.T) {
	for _, c := range []struct {
		name, body string
		want       askFace
	}{
		{"a short list of tags", `Tags: ["#ai", "#tools"]`, askFace{Title: "Q?", Body: `Tags: ["#ai", "#tools"]`}},
		{"a short list of numbers", "Options [1, 2]", askFace{Title: "Q?", Body: "Options [1, 2]"}},
		{"a domain with a page", "example.com/launch.html", askFace{Title: "Q?", Body: "example.com/launch.html"}},
		{"a relative path", "src/main.go", askFace{Title: "Q?", Body: "src/main.go"}},
		{"a fraction", "1/2.5", askFace{Title: "Q?", Body: "1/2.5"}},
		{"json in a fence", "The payload:\n```json\n{\"kind\":\"reply\",\"ref\":\"r-1\"}\n```\nOK?",
			askFace{Title: "Q?", Body: "The payload:\n```json\n{\"kind\":\"reply\",\"ref\":\"r-1\"}\n```\nOK?"}},
		{"a tilde fence, then a machine line after it", "~~~\n/srv/a/b.txt\n~~~\n/srv/notes/plan.md",
			askFace{Title: "Q?", Body: "~~~\n/srv/a/b.txt\n~~~", Machine: "/srv/notes/plan.md"}},
		{"an object after a label moves", "Before.\nref: {\"id\":7}", askFace{Title: "Q?", Body: "Before.", Machine: "ref: {\"id\":7}"}},
		{"an array of objects moves", "[{\"id\":7},{\"id\":8}]", askFace{Title: "Q?", Machine: "[{\"id\":7},{\"id\":8}]"}},
	} {
		if got := officerAskFace("Q?", c.body); got != c.want {
			t.Errorf("%s:\n got %#v\nwant %#v", c.name, got, c.want)
		}
	}
}
