package opencodehost

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// TestAToolsDetailsAreCappedAndSized: a call's input and a result's output
// are cut to the Claude Code view's bounds (2 KiB and 4 KiB), the input still
// JSON with its short fields whole, while Bytes says the uncapped size.
func TestAToolsDetailsAreCappedAndSized(t *testing.T) {
	long := strings.Repeat("a", 9000)
	ks := Render(msg(t, `{"id":"m","type":"assistant","finish":"stop","time":{"created":1,"completed":2},"content":[
		{"type":"tool","id":"c1","name":"write","state":{"status":"completed","input":{"path":"/srv/fixture/a.txt","content":"`+long+`"},"content":[{"type":"text","text":"`+long+`"}]}}]}`), cctranscript.Shortener{})
	if len(ks) != 2 {
		t.Fatalf("%d events, want a call and a result", len(ks))
	}
	call, res := ks[0].Event, ks[1].Event
	if len(call.Input) > 2048 || !strings.HasPrefix(call.Input, `{"content":"aaaa`) || !strings.HasSuffix(call.Input, `"path":"/srv/fixture/a.txt"}`) {
		t.Errorf("the input is %d bytes: %.40s…", len(call.Input), call.Input)
	}
	// {"path":"/srv/fixture/a.txt","content":"…"}: 42 bytes around the 9000.
	if call.Bytes != 9042 {
		t.Errorf("the input's size is %d, want 9042", call.Bytes)
	}
	if len(res.Output) != 4096 || !strings.HasSuffix(res.Output, "…") || !utf8.ValidString(res.Output) || res.Bytes != 9000 {
		t.Errorf("the output is %d bytes, its size %d; want 4096 and 9000", len(res.Output), res.Bytes)
	}
}

// TestAToolsFilesAreNamedNeverSent: a file in a result is "[image]" or
// "[file]", never its data or name, and counts as an image's size does.
func TestAToolsFilesAreNamedNeverSent(t *testing.T) {
	ks := Render(msg(t, `{"id":"m","type":"assistant","finish":"stop","time":{"created":1,"completed":2},"content":[
		{"type":"tool","id":"c1","name":"read","state":{"status":"completed","input":{"path":"a.png"},"content":[
			{"type":"text","text":"read it"},
			{"type":"file","uri":"data:image/png;base64,RklMRS1EQVRB","mime":"image/png","name":"FILE-NAME"},
			{"type":"file","uri":"file:///srv/fixture/b.pdf","mime":"application/pdf"}]}}]}`), cctranscript.Shortener{})
	res := ks[1].Event
	if res.Output != "read it\n[image]\n[file]" {
		t.Errorf("the output is %q", res.Output)
	}
	if want := 7 + 2*cctranscript.ImageBytes(""); res.Bytes != want || want < 1000 {
		t.Errorf("the output's size is %d, want %d", res.Bytes, want)
	}
}
