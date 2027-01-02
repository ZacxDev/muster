package pages

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const startItem = `{"id":"p1","title":"Fix it","body":"why","start":{"host":"builder","repo":"acme/widgets","brief":"Do <b>this</b>.\nThen that."}}`

func startPage(t *testing.T, items string) []Block {
	t.Helper()
	b, _, err := Parse([]byte(`[{"type":"review","id":"work","items":[` + items + `]}]`))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestAStartIsDrawnWordForWord: the host and the repository are said outside
// the folded body, and the brief inside it, as escaped plain text; "Approve all
// remaining" is drawn only where an item that starts nothing is left for it.
func TestAStartIsDrawnWordForWord(t *testing.T) {
	out := renderReview(startPage(t, startItem)[0], RenderOptions{})
	line := strings.Index(out, `Approve starts an agent on <strong>builder</strong>, in <strong>acme/widgets</strong>.`)
	body := strings.Index(out, `<div class="mp-review-body"`)
	brief := strings.Index(out, "<pre class=\"mp-review-brief\" data-muster-brief>Do &lt;b&gt;this&lt;/b&gt;.\nThen that.</pre>")
	if line < 0 || body < line || brief < body {
		t.Errorf("line at %d, body at %d, brief at %d:\n%s", line, body, brief, out)
	}
	if strings.Contains(out, "data-muster-approve-all") {
		t.Error("a review of starting items alone offers Approve all remaining")
	}
	mixed := renderReview(startPage(t, strings.Replace(startItem, `"id":"p1"`, `"id":"p1","group":"G"`, 1)+`,{"id":"n","group":"H","title":"N","body":"x"}`)[0], RenderOptions{})
	if !strings.Contains(mixed, "data-muster-approve-all") || strings.Contains(mixed, `data-muster-approve-group="1"`) || !strings.Contains(mixed, `data-muster-approve-group="2"`) {
		t.Errorf("Approve all remaining of a mixed review:\n%s", mixed)
	}
	plain := renderReview(startPage(t, `{"id":"n","title":"N","body":"x"}`)[0], RenderOptions{})
	if strings.Contains(plain, "data-muster-start") || strings.Contains(plain, "mp-review-brief") {
		t.Errorf("an item that starts nothing is drawn as one that does:\n%s", plain)
	}
}

// TestParseRefusesABadStart: each refusal names its mistake.
func TestParseRefusesABadStart(t *testing.T) {
	with := func(start string) string {
		return `[{"type":"review","id":"w","items":[{"id":"a","title":"A","body":"x","start":` + start + `}]}]`
	}
	brief := func(s string) string {
		j, _ := json.Marshal(s)
		return with(`{"host":"h","repo":"o/r","brief":` + string(j) + `}`)
	}
	for _, c := range []struct{ name, raw, want string }{
		{"no host", with(`{"repo":"o/r","brief":"b"}`), "start.host"},
		{"a host that is a path", with(`{"host":"h/claude","repo":"o/r","brief":"b"}`), "start.host"},
		{"no owner", with(`{"host":"h","repo":"r","brief":"b"}`), "start.repo"},
		{"no brief", brief("  "), "is empty"},
		{"too long", brief(strings.Repeat("a", MaxStartBriefBytes+1)), "at most 4 KiB"},
		{"too many lines", brief(strings.Repeat("a\n", MaxStartBriefLines) + "a"), "at most 200 lines"},
		{"a direction change", brief("do \u202e this"), "control, invisible or text-direction"},
		{"an invisible character", brief("do\u3164this"), "control, invisible or text-direction"},
		{"an unknown field", with(`{"host":"h","repo":"o/r","brief":"b","model":"m"}`), "unknown field"},
		{"no approve", `[{"type":"review","id":"w","decisions":["drop"],"items":[` + startItem + `]}]`, "must offer approve"},
		{"on a gallery's item", `[{"type":"gallery","id":"g","items":[{"asset":"asset:AAAAAAAAAAAAAAAAAAAAAA","start":{"host":"h","repo":"o/r","brief":"b"}}]}]`, "start is a review item's"},
		{"on a stats tile", `[{"type":"stats","items":[{"value":"1","label":"l","start":{"host":"h","repo":"o/r","brief":"b"}}]}]`, "not start"},
		{"beside a script", `[{"type":"html","html":"<p>x</p>"},{"type":"review","id":"w","items":[` + startItem + `]}]`, "holds no html block"},
	} {
		if _, _, err := Parse([]byte(c.raw)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	b, _, err := Parse([]byte(brief(" a\tb\r\nc ")))
	if err != nil || b[0].Items[0].Start.Brief != "a b\nc" {
		t.Errorf("a brief with a tab and CRLF: %v %+v", err, b)
	}
}

// TestAStartReadsOnThePagesScreen: the owner's reading of a Save says which
// approvals started an agent, and where.
func TestAStartReadsOnThePagesScreen(t *testing.T) {
	blocks := startPage(t, startItem+`,{"id":"n","title":"N","body":"x"}`)
	data := []byte(`{"decisions":[{"id":"p1","decision":"approve"},{"id":"n","decision":"approve"}]}`)
	if got := ApprovedStarts(blocks, "work", data); len(got) != 1 || got[0].ID != "p1" {
		t.Fatalf("ApprovedStarts: %+v", got)
	}
	out, err := WithStarts(blocks[0], data, map[string]ReviewStarted{"p1": {ConfirmedAt: time.Unix(0, 0).UTC(), State: StartStarted, Dispatch: 7, Host: "builder"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := DescribeAnswer(blocks, "work", out)
	if last := a.Lines[len(a.Lines)-1]; last.Label != "Agent started" || last.Value != "Fix it (on builder)" {
		t.Errorf("read as %+v", a.Lines)
	}
	for _, l := range DescribeAnswer(blocks, "work", data).Lines {
		if l.Label == "Agent started" {
			t.Error("an approval that started nothing says it did")
		}
	}
}
