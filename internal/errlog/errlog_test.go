package errlog

import (
	"context"
	"errors"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// t0 is a fixed instant (year 2000, the leak gate's allowed year).
var t0 = time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)

// fakeToken is a synthetic GitHub token: the shape redact.Secrets knows.
const fakeToken = "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"

// TestNormaliseStripsWhatVariesBetweenOccurrences pins each placeholder
// against a literal: two messages that differ only in an id, a number, a
// path, an address or a quoted value normalise alike; a different failure
// does not.
func TestNormaliseStripsWhatVariesBetweenOccurrences(t *testing.T) {
	for in, want := range map[string]string{
		`read /srv/data/x.json: no such file`:                 `read <path>: no such file`,
		`dial tcp 192.0.2.7:5432: connect: refused`:           `dial tcp <addr>: connect: refused`,
		`window @12 of session "main" is gone`:                `window @<n> of session "…" is gone`,
		`task 4f1c2a9b-0d3e-4c55-9a1e-77aa00bb11cc not found`: `task <id> not found`,
		`GET https://example.test/a?b=1 answered 502`:         `GET <url> answered <n>`,
		`commit 0a1b2c3d4e missing`:                           `commit <hex> missing`,
		`a bad face`:                                          `a bad face`,
		`mail to someone@example.test bounced`:                `mail to <email> bounced`,
		"timeout   after\t3.5s":                               `timeout after <n>s`,
		`context deadline exceeded`:                           `context deadline exceeded`,
		`runtime error: index out of range [5] with length 3`: `runtime error: index out of range [<n>] with length <n>`,
	} {
		if got := Normalise(in); got != want {
			t.Errorf("Normalise(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestTheFingerprintGroupsOneFailureAndSeparatesTwo: the same failure on two
// windows is one fingerprint; another kind, location or message is not.
func TestTheFingerprintGroupsOneFailureAndSeparatesTwo(t *testing.T) {
	a := Fingerprint("http.panic", `window @12 of session "main" is gone`, "internal/api.handleX")
	if b := Fingerprint("http.panic", `window @3 of session "work" is gone`, "internal/api.handleX"); a != b {
		t.Errorf("one failure, two windows: %s vs %s", a, b)
	}
	for name, other := range map[string]string{
		"kind":     Fingerprint("job.panic", `window @12 of session "main" is gone`, "internal/api.handleX"),
		"location": Fingerprint("http.panic", `window @12 of session "main" is gone`, "internal/api.handleY"),
		"message":  Fingerprint("http.panic", `window @12 of session "main" is closed`, "internal/api.handleX"),
	} {
		if other == a {
			t.Errorf("another %s, the same fingerprint %s", name, a)
		}
	}
	if len(a) != 16 || strings.Trim(a, "0123456789abcdef") != "" {
		t.Errorf("fingerprint %q is not 16 hex digits", a)
	}
}

// TestASecretInAMessageNeverReachesTheStore: the store, the one writer,
// redacts the message (and the location and origin) whatever the caller
// handed in. Red with prepare's RedactMessage replaced by the raw text
// (mutation-checked).
func TestASecretInAMessageNeverReachesTheStore(t *testing.T) {
	m := &Mem{}
	_, err := m.Record(context.Background(), []Event{{At: t0, Source: SourceServer, Kind: "http.panic",
		Message:  "GET failed: Authorization: Bearer " + fakeToken + " and token=" + fakeToken,
		Location: "handler " + fakeToken, Origin: "host-" + fakeToken}})
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := m.Rows(context.Background(), time.Time{}, 0)
	if len(rows) != 1 {
		t.Fatalf("CONTROL: %d rows, want 1", len(rows))
	}
	r := rows[0]
	for name, v := range map[string]string{"message": r.Message, "location": r.Location, "origin": r.Origin} {
		if strings.Contains(v, fakeToken) || strings.Contains(v, "AbCdEf") {
			t.Errorf("%s kept the token: %q", name, v)
		}
		if !strings.Contains(v, "«redacted»") {
			t.Errorf("%s shows no redaction mark: %q", name, v)
		}
	}
}

// TestAMessageIsCappedAfterItIsRedacted: a long message is cut to MaxMessage
// runes, and a secret at the cut is still redacted (redaction runs first).
func TestAMessageIsCappedAfterItIsRedacted(t *testing.T) {
	// The cut falls 9 characters into a bare token: cut first, the redactor
	// would see only "ghp_AbCdE", too short to know (it wants 6 after ghp_).
	long := strings.Repeat("x", MaxMessage-10) + " " + fakeToken
	got := RedactMessage(long)
	if n := len([]rune(got)); n > MaxMessage {
		t.Errorf("%d runes, want at most %d", n, MaxMessage)
	}
	if n := len([]rune(RedactMessage(strings.Repeat("é", MaxMessage+5)))); n != MaxMessage {
		t.Errorf("a long message: %d runes, want %d", n, MaxMessage)
	}
	if strings.Contains(got, "ghp_AbCdE") {
		t.Errorf("a fragment of the token survived the cut: …%q", got[len(got)-30:])
	}
	if got := RedactMessage("bell\x07 and nul\x00"); got != "bell  and nul " {
		t.Errorf("control characters: %q", got)
	}
}

// TestRepeatsAreCountedIntoOneRow: the same failure three times on two
// windows is one row with count 3; a new version is a second row of the same
// group; an invalid event is dropped.
func TestRepeatsAreCountedIntoOneRow(t *testing.T) {
	m := &Mem{}
	ctx := context.Background()
	ev := func(win, version string, at time.Time) Event {
		return Event{At: at, Source: SourceMirror, Kind: "mirror.connect", Message: "dial " + win + ": refused", Version: version,
			MirrorVersion: "v1.2.0", Origin: "ws"}
	}
	n, err := m.Record(ctx, []Event{ev("@1", "v1", t0), ev("@2", "v1", t0.Add(time.Minute)), ev("@3", "v1", t0.Add(2*time.Minute)),
		ev("@4", "v2", t0.Add(3*time.Minute)), {Source: "elsewhere", Kind: "x"}, {Source: SourceServer, Kind: "Bad Kind"}})
	if err != nil || n != 4 {
		t.Fatalf("recorded %d (%v), want 4", n, err)
	}
	gs, err := Groups(ctx, m, time.Time{})
	if err != nil || len(gs) != 1 {
		t.Fatalf("%d groups (%v), want 1", len(gs), err)
	}
	g := gs[0]
	if g.Count != 4 || len(g.Rows) != 2 || !g.FirstSeen.Equal(t0) || !g.LastSeen.Equal(t0.Add(3*time.Minute)) {
		t.Errorf("group: count %d, %d rows, first %v, last %v", g.Count, len(g.Rows), g.FirstSeen, g.LastSeen)
	}
	if strings.Join(g.Versions, ",") != "v2,v1" || strings.Join(g.MirrorVersions, ",") != "v1.2.0" {
		t.Errorf("versions %v, mirror versions %v", g.Versions, g.MirrorVersions)
	}
	if g.Rows[1].Count != 3 || g.Message != "dial @4: refused" {
		t.Errorf("the v1 row counts %d (want 3); the latest message %q", g.Rows[1].Count, g.Message)
	}
}

// TestThePruneDeletesByLastSeen: a row last seen before the horizon goes;
// one first seen before it but seen since stays.
func TestThePruneDeletesByLastSeen(t *testing.T) {
	m := &Mem{}
	ctx := context.Background()
	_, _ = m.Record(ctx, []Event{{At: t0, Source: SourceServer, Kind: "a", Message: "old"},
		{At: t0, Source: SourceServer, Kind: "b", Message: "kept"}, {At: t0.Add(48 * time.Hour), Source: SourceServer, Kind: "b", Message: "kept"}})
	n, _ := m.Prune(ctx, t0.Add(24*time.Hour))
	rows, _ := m.Rows(ctx, time.Time{}, 0)
	if n != 1 || len(rows) != 1 || rows[0].Kind != "b" {
		t.Errorf("pruned %d, kept %+v", n, rows)
	}
}

// TestTheTableIsBounded: past MaxRows a new failure is counted into the one
// overflow row, and a known one is still counted into its own.
func TestTheTableIsBounded(t *testing.T) {
	m := &Mem{}
	ctx := context.Background()
	var evs []Event
	for i := range MaxRows {
		evs = append(evs, Event{At: t0, Source: SourceServer, Kind: "k", Message: "m", Location: "loc" + itoa(i)})
	}
	if _, err := m.Record(ctx, evs); err != nil {
		t.Fatal(err)
	}
	_, _ = m.Record(ctx, []Event{{At: t0, Source: SourceServer, Kind: "new", Message: "never seen"}, {At: t0, Source: SourceServer, Kind: "new", Message: "never seen either", Location: "z"}, evs[0]})
	rows, _ := m.Rows(ctx, time.Time{}, 0)
	if len(rows) != MaxRows+1 {
		t.Fatalf("%d rows, want %d", len(rows), MaxRows+1)
	}
	var over, first *Row
	for i := range rows {
		switch {
		case rows[i].Kind == KindOverflow:
			over = &rows[i]
		case rows[i].Location == evs[0].Location:
			first = &rows[i]
		}
	}
	if over == nil || over.Count != 2 {
		t.Errorf("overflow row %+v, want count 2", over)
	}
	if first == nil || first.Count != 2 {
		t.Errorf("a known failure past the bound: %+v, want count 2", first)
	}
}

func itoa(i int) string {
	const d = "0123456789"
	if i < 10 {
		return d[i : i+1]
	}
	return itoa(i/10) + d[i%10:i%10+1]
}

// TestTheRecorderNeverBlocksAndCoalesces: a full queue drops (and counts);
// Run writes what was queued, repeats as one counted event.
func TestTheRecorderNeverBlocksAndCoalesces(t *testing.T) {
	r := NewRecorder("v9", nil)
	for range QueueSize + 5 {
		r.Record(Event{Source: SourceServer, Kind: "http.500", Message: "GET /x answered 500", Location: "GET /x"})
	}
	if r.Dropped() != 5 {
		t.Errorf("dropped %d, want 5", r.Dropped())
	}
	m := &Mem{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx, m)
	r.Flush()
	rows, _ := m.Rows(ctx, time.Time{}, 0)
	if len(rows) != 1 || rows[0].Count != QueueSize || rows[0].Version != "v9" {
		t.Errorf("rows %+v, want one of count %d at v9", rows, QueueSize)
	}
	var nilRec *Recorder
	nilRec.Record(Event{}) // nil-safe
	nilRec.Flush()
}

// TestPanicLocationIsThePanickingFunction reads a real panic's stack.
func TestPanicLocationIsThePanickingFunction(t *testing.T) {
	var ev Event
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				ev = PanicEvent(SourceServer, "http", rec, debug.Stack())
			}
		}()
		panicsHere()
	}()
	if ev.Kind != "http.panic" || ev.Message != "errlog test: boom" || ev.Location != "internal/errlog.panicsHere" {
		t.Errorf("event %+v", ev)
	}
	if got := panicText(errors.New("an error")); got != "an error" {
		t.Errorf("an error value: %q", got)
	}
}

func panicsHere() { panic("errlog test: boom") }

// TestABrowserFloodCannotCrowdOutTheServer: browser rows from many users
// fill the browser's share and stop there (each user held to OriginRows);
// a mirror host is held to OriginRows too; a NEW server error still gets
// its own row, its text kept. Red with boundsOf's source share removed
// (mutation-checked: the browser then takes the server's room).
func TestABrowserFloodCannotCrowdOutTheServer(t *testing.T) {
	m := &Mem{}
	ctx := context.Background()
	var evs []Event
	for i := range MaxRows {
		evs = append(evs, Event{At: t0, Source: SourceBrowser, Kind: "browser.error", Message: "m", Location: "l" + itoa(i),
			Origin: "user " + itoa(i/OriginRows)})
	}
	for i := range OriginRows + 10 {
		evs = append(evs, Event{At: t0, Source: SourceMirror, Kind: "mirror.x", Message: "m", Location: "h" + itoa(i), Origin: "one-host"})
	}
	_, _ = m.Record(ctx, evs)
	_, _ = m.Record(ctx, []Event{{At: t0, Source: SourceServer, Kind: "http.500", Message: "GET /x answered 500"}})
	rows, _ := m.Rows(ctx, time.Time{}, 0)
	per := map[string]int{}
	var serverRow *Row
	for i, r := range rows {
		if r.Kind == KindOverflow {
			continue
		}
		per[r.Source]++
		if r.Kind == "http.500" {
			serverRow = &rows[i]
		}
	}
	if per[SourceBrowser] != SourceRows[SourceBrowser] || per[SourceMirror] != OriginRows {
		t.Errorf("rows per source %v; want the browser's share %d and one host's %d", per, SourceRows[SourceBrowser], OriginRows)
	}
	if serverRow == nil || serverRow.Message != "GET /x answered 500" {
		t.Errorf("the new server error has no row of its own: %+v", serverRow)
	}
}
