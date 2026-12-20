package api

import (
	"encoding/json"
	"testing"
	"time"
)

// TestContentDueNamesEachEntrysSetTitle: officer_content_due lists, on every
// entry, the title of the content set it belongs to (set_title), so an officer
// can apply a rule its owner keyed on the set's title. Two sets with distinct
// titles, neither equal to createSet's default, so an entry carrying the wrong
// set's title, or a constant, fails.
func TestContentDueNamesEachEntrysSetTitle(t *testing.T) {
	w := newContentWorld(t)
	img := webp(43)
	const titleA, titleB = "Winter posts · round 2", "Launch week"
	a := w.createSetTitled(t, titleA, 24, 2, entry("st-a1", "A one."), entry("st-a2", "A two."))
	b := w.createSetTitled(t, titleB, 24, 2, entry("st-b1", "B one."))
	for _, cs := range []struct {
		id    int64
		title string
	}{{a.ID, a.Title}, {b.ID, b.Title}} {
		if cs.title != titleA && cs.title != titleB {
			t.Fatalf("set %d stored title %q; want one of the two given", cs.id, cs.title)
		}
	}
	for _, en := range append(a.Entries, b.Entries...) {
		w.bindMedia(t, en.ID, 25*time.Hour, img)
	}
	w.approveSet(t, a.ID)
	w.approveSet(t, b.ID)

	raw := w.call("officer_content_due", `{}`)
	var got struct {
		Entries []struct {
			Key      string  `json:"key"`
			SetID    int64   `json:"set_id"`
			SetTitle *string `json:"set_title"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("officer_content_due: %v: %s", err, raw)
	}
	want := map[string]string{"st-a1": titleA, "st-a2": titleA, "st-b1": titleB}
	seen := map[string]bool{}
	for _, e := range got.Entries {
		wantTitle, ok := want[e.Key]
		if !ok {
			continue
		}
		seen[e.Key] = true
		if e.SetTitle == nil {
			t.Fatalf("entry %s is listed with no set_title: %s", e.Key, raw)
		}
		if *e.SetTitle != wantTitle {
			t.Errorf("entry %s (set %d): set_title %q; want %q", e.Key, e.SetID, *e.SetTitle, wantTitle)
		}
	}
	for k := range want {
		if !seen[k] {
			t.Errorf("entry %s is not listed: %s", k, raw)
		}
	}
}
