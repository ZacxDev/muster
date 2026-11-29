package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/focus"
)

// TestASizeCutPageKeepsACarriedSessionHeld: a page comes in carrying session
// A's held-back rows (A resumes at a1, before the cursor's W), shows one of
// them (a2, still before W) and is ended by the size cap. The next cursor must
// keep A held at a2, or A's rows between a2 and W are never shown. B, not
// held, resumes at W. A session the page never reached keeps its old point.
func TestASizeCutPageKeepsACarriedSessionHeld(t *testing.T) {
	a, b, c := focus.MirrorSubject("5a0b1c2d-a"), focus.MirrorSubject("5a0b1c2d-b"), focus.MirrorSubject("5a0b1c2d-c")
	read := []umSession{{ls: liveSession{sub: a}}, {ls: liveSession{sub: b}}}
	w := umPos{AtMs: 9000, ID: b.String(), Ref: "line:90"}
	a1 := umPos{AtMs: 1000, ID: a.String(), Ref: "line:10"}
	c1 := umPos{AtMs: 2000, ID: c.String(), Ref: "line:20"}
	cur := umCursor{W: w, Held: map[string]umPos{a.String(): a1, c.String(): c1}}
	a2 := umPos{AtMs: 3000, ID: a.String(), Ref: "line:30"}
	next := umNextCursor(read, cur, a2, 1, map[string]umPos{}, map[int]umPos{0: a2}, true)
	if next.W != w {
		t.Fatalf("W moved to %+v: it must never move back from %+v", next.W, w)
	}
	if got, ok := next.Held[a.String()]; !ok || got != a2 {
		t.Fatalf("A resumes at %+v (held %t), want a2 %+v", got, ok, a2)
	}
	if _, ok := next.Held[b.String()]; ok {
		t.Fatalf("B is held: %+v", next.Held)
	}
	if got := next.Held[c.String()]; got != c1 {
		t.Fatalf("C, never reached, resumes at %+v, want its own %+v", got, c1)
	}
	// Control: the same page NOT ended by the cap showed every carried row
	// of A up to W, so A resumes at W.
	if next := umNextCursor(read, cur, a2, 1, map[string]umPos{}, map[int]umPos{0: a2}, false); next.Held[a.String()] != (umPos{}) {
		t.Fatalf("with no cut A is still held: %+v", next.Held)
	}
}

// TestARowsTextIsThePasteReadOff: a message the owner typed around a paste
// the CLI wrapped is drawn as the owner's words and the paste's body, with
// the wrapper's tags gone (cctranscript.PastedPlainText, the one reader) —
// measured on a paste INSIDE typed text, the shape a whole-message unwrap
// cannot read.
func TestARowsTextIsThePasteReadOff(t *testing.T) {
	text := "use this list please\n\n<pasted_content id=\"9a2f\">\nfirst item\nsecond item\n</pasted_content id=\"9a2f\">\nand tell me when done"
	u := umSession{ls: liveSession{sub: focus.MirrorSubject("5a0b1c2d-p")},
		rows: []umRow{{ref: "line:1", at: time.UnixMilli(5000), text: text, newest: true}}}
	raw := umAnswer([]umSession{u}, umCursor{W: umPos{AtMs: 1, inclusive: true}}, 10, nil, "covered")
	var out struct {
		Sessions []struct {
			Rows [][]any `json:"rows"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out.Sessions) != 1 || len(out.Sessions[0].Rows) != 1 {
		t.Fatalf("answer: %s", raw)
	}
	got := out.Sessions[0].Rows[0][2].(string)
	if strings.Contains(got, "pasted_content") {
		t.Fatalf("the wrapper is still in the row: %q", got)
	}
	for _, want := range []string{"use this list please", "first item second item", "and tell me when done"} {
		if !strings.Contains(got, want) {
			t.Errorf("row text %q lacks %q", got, want)
		}
	}
}
