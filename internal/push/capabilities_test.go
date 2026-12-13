package push

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// WHAT A PHONE SAYS IT CAN SHOW (capabilities.go): only known names are
// kept, and muster offers what the LEAST capable phone of an owner shows.

func TestOnlyKnownCapabilitiesAreKept(t *testing.T) {
	c, ok := ParseCaps([]string{"draft_media", "teleport", "", "DRAFT_MEDIA"})
	if !ok || c != CapDraftMedia {
		t.Fatalf("ParseCaps(draft_media, unknowns) = %v, %v; want only draft_media", c, ok)
	}
	if got := c.Names(); !slices.Equal(got, []string{"draft_media"}) {
		t.Fatalf("Names() = %v; want [draft_media] (the column's value)", got)
	}
	if c, ok := ParseCaps(nil); !ok || c != 0 || len(c.Names()) != 0 || c.Names() == nil {
		t.Fatalf("an app that sends none: %v, %v, names %#v; want none, and an empty (not null) list", c, ok, c.Names())
	}
	if _, ok := ParseCaps(make([]string, MaxCapabilities+1)); ok {
		t.Fatalf("a list of %d names was accepted; want refused", MaxCapabilities+1)
	}
	if Caps(0).Has(0) || !CapDraftMedia.Has(CapDraftMedia) || Caps(0).Has(CapDraftMedia) {
		t.Fatal("Has: nothing has the empty set asked as a want, and draft_media has itself")
	}
}

func TestMusterOffersWhatTheLeastCapablePhoneShows(t *testing.T) {
	phone := func(c Caps) Device { return Device{Kind: KindAndroid, Caps: c} }
	browser := Device{Kind: KindBrowser}
	for _, c := range []struct {
		what string
		devs []Device
		want bool
	}{
		{"one draft_media phone", []Device{phone(CapDraftMedia)}, true},
		{"a draft_media phone and a browser", []Device{browser, phone(CapDraftMedia)}, true},
		{"two draft_media phones", []Device{phone(CapDraftMedia), phone(CapDraftMedia)}, true},
		{"a draft_media phone and an older app", []Device{phone(CapDraftMedia), phone(0)}, false},
		{"an older app", []Device{phone(0)}, false},
		{"browsers only", []Device{browser}, false},
		{"no device", nil, false},
	} {
		if got := AllNativeHave(c.devs, CapDraftMedia); got != c.want {
			t.Errorf("%s: %v; want %v", c.what, got, c.want)
		}
	}
}

// TestPayloadV2CarriesTheDraftOfACardOnly: a card's push names the draft's
// hashes in payload v2 (`draft`), whole; the browser's JSON never carries
// it; and a push that is not an ask carries none even when set.
func TestPayloadV2CarriesTheDraftOfACardOnly(t *testing.T) {
	body := strings.Repeat("b", 64)
	img := strings.Repeat("c", 64)
	p := Payload{Type: "attention", ID: "ask-9", Title: "Officer drafted this. Send it?", Body: "text", Tag: "attention-ask-9",
		Ask: &V2Ask{ID: 9, Options: []string{"Approve", "Reject"}}, AskActions: true, AskOptionsOnly: true,
		Draft: &V2Draft{BodySHA256: body, Media: []string{img}}}
	b, err := nativeBody(p)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Draft *struct {
			Body  string   `json:"body_sha256"`
			Media []string `json:"media"`
		} `json:"draft"`
	}
	if json.Unmarshal(b, &got) != nil || got.Draft == nil || got.Draft.Body != body || !slices.Equal(got.Draft.Media, []string{img}) {
		t.Fatalf("payload v2 %s: want draft {body_sha256: %s, media: [%s]}", b, body, img)
	}
	wb, _ := browserBody(p)
	if strings.Contains(string(wb), `"draft"`) || strings.Contains(string(wb), body) {
		t.Fatalf("the browser's payload carries the draft: %s", wb)
	}
	p.Ask, p.AskActions = nil, false
	if v := p.V2(); v.Draft != nil {
		t.Fatalf("a push that is not an ask carried a draft: %+v", v.Draft)
	}
	text := Payload{Type: "attention", Title: "t", Ask: &V2Ask{ID: 9, Options: []string{"Approve"}}, AskActions: true}
	if b, _ := nativeBody(text); strings.Contains(string(b), `"draft"`) {
		t.Fatalf("a card with no draft carries the field: %s", b)
	}
}
