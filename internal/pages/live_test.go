package pages

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestADataValueIsOneJSONValueUnderItsCaps pins CleanDataValue: compact,
// null is a delete, and every value past a bound is refused with its own
// error.
func TestADataValueIsOneJSONValueUnderItsCaps(t *testing.T) {
	for in, want := range map[string]string{
		` {"a": [1, 2.5, "x"], "b": true} `: `{"a":[1,2.5,"x"],"b":true}`,
		`"text"`:                            `"text"`,
		`12345678901234567890`:              `12345678901234567890`,
	} {
		got, err := CleanDataValue([]byte(in))
		if err != nil || string(got) != want {
			t.Errorf("CleanDataValue(%s) = %s, %v; want %s", in, got, err, want)
		}
	}
	if got, err := CleanDataValue([]byte(" null ")); err != nil || got != nil {
		t.Errorf("null: %s %v; want a delete (nil)", got, err)
	}
	for name, in := range map[string]string{"empty": "", "two values": `1 2`, "not JSON": `{a:1}`, "deep": strings.Repeat("[", MaxDataDepth+1) + strings.Repeat("]", MaxDataDepth+1)} {
		if _, err := CleanDataValue([]byte(in)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v; want ErrInvalid", name, err)
		}
	}
	if _, err := CleanDataValue([]byte(strings.Repeat("[", MaxDataDepth) + strings.Repeat("]", MaxDataDepth))); err != nil {
		t.Errorf("CONTROL: exactly the max depth is refused: %v", err)
	}
	// The size bound counts the COMPACT value: one string of MaxDataValueBytes
	// with its quotes is over by two; the same less two is exactly at it.
	if _, err := CleanDataValue([]byte(`"` + strings.Repeat("a", MaxDataValueBytes) + `"`)); !errors.Is(err, ErrDataTooLarge) {
		t.Errorf("a value over the cap: %v", err)
	}
	if _, err := CleanDataValue([]byte(`  "` + strings.Repeat("a", MaxDataValueBytes-2) + `"  `)); err != nil {
		t.Errorf("CONTROL: a value exactly at the cap (spaces outside it) is refused: %v", err)
	}
}

// TestADataKeyIsShort.
func TestADataKeyIsShort(t *testing.T) {
	for _, k := range []string{"a", "count", "chart.v2", "A-1_b", strings.Repeat("k", 64)} {
		if !ValidDataKey(k) {
			t.Errorf("%q refused", k)
		}
	}
	for _, k := range []string{"", "_x", ".x", "a b", "a/b", "ä", strings.Repeat("k", 65), "*"} {
		if ValidDataKey(k) {
			t.Errorf("%q taken", k)
		}
	}
}

// TestTheShellDrawsItsLiveStreamOnlyWhenAsked: a shell with Live carries the
// stream's script with its address and the pinned word, and the notice; one
// without carries neither, and every shell's relay hands the port to it.
func TestTheShellDrawsItsLiveStreamOnlyWhenAsked(t *testing.T) {
	with := Shell(ShellView{Title: "x", FrameSrc: "/s/T/content", Base: "/s/T", Nonce: "N1", Live: &LiveChrome{Src: LiveSrc("/s/T/live", 3)}})
	for _, want := range []string{`var SRC="/s/T/live?since=3",PINNED=false`, `data-live-note hidden`, "new EventSource(SRC)", ".live-note{"} {
		if !strings.Contains(with, want) {
			t.Errorf("a live shell lacks %q", want)
		}
	}
	pinned := Shell(ShellView{Title: "x", FrameSrc: "/pages/1/versions/1/content", Base: "/pages/1/versions/1", Nonce: "N1",
		Owner: &OwnerChrome{PageID: 1, Version: 1}, Live: &LiveChrome{Src: LiveSrc("/pages/1/live", 1), Pinned: true}})
	if !strings.Contains(pinned, `var SRC="/pages/1/live?since=1",PINNED=true`) {
		t.Error("a pinned owner's shell is not pinned")
	}
	without := Shell(ShellView{Title: "x", FrameSrc: "/s/T/content", Base: "/s/T", Nonce: "N1"})
	if strings.Contains(without, "EventSource") || strings.Contains(without, "data-live-note") {
		t.Error("a shell without Live opens a stream")
	}
	if !strings.Contains(without, "if(window.__musterLive)window.__musterLive(port);") || !strings.Contains(without, `m.op==="dirty"`) {
		t.Error("the relay does not hand its port to the live stream, or drops the page's dirty report")
	}
}

// TestTheSDKOffersTheLiveData: the content's SDK has muster.data, takes
// "data" and "scrollTo" from the shell's port only (answer), and reports the
// reader's typing once.
func TestTheSDKOffersTheLiveData(t *testing.T) {
	s := sdkScript(Version{Title: "x", Version: 1}, "", nil)
	for _, want := range []string{
		` data:Object.freeze({`, `get:function(k)`, `keys:function()`, `subscribe:function(k,fn)`,
		`if(d.op==="data"&&d.id===undefined&&typeof d.key==="string"){dataIn(d.key,d.value);return;}`,
		`if(d.op==="scrollTo"&&d.id===undefined&&typeof d.y==="number"&&isFinite(d.y)&&d.y>=0){scrollY=d.y;scrollToY();return;}`,
		`R(PM,port,[{muster:1,op:"dirty"}])`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the SDK lacks %q", want)
		}
	}
}

// TestTheLiveShellFixtureIsCurrent keeps e2e/testdata/pages-live-shell.js —
// a link's live stream script (liveJS) — the one Shell writes, so the node
// test that runs it (e2e/pages-live-shell.test.mjs: reload with the scroll
// kept, the Reload notice for a reader who typed, pinned, data held until
// the port) runs the real script. After a change to it:
//
//	MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run TestTheLiveShellFixtureIsCurrent
func TestTheLiveShellFixtureIsCurrent(t *testing.T) {
	l := LiveChrome{Src: LiveSrc("/s/T/live", 1)}
	got := liveJS(l) + "\n"
	if !strings.Contains(Shell(ShellView{Title: "x", FrameSrc: "/s/T/content", Base: "/s/T", Nonce: "N1", Live: &l}), liveJS(l)) {
		t.Fatal("CONTROL: a link's live shell does not carry liveJS")
	}
	path := filepath.Join("..", "..", "e2e", "testdata", "pages-live-shell.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("%s is not the current live shell script (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run TestTheLiveShellFixtureIsCurrent", path, err)
	}
}
