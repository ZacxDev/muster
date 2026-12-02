package askref

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestParseKeepsEveryValidKind: one reference of each kind, an id given as a
// number or as quoted digits, a duplicate dropped, order kept.
func TestParseKeepsEveryValidKind(t *testing.T) {
	got, bad := Parse(json.RawMessage(`[{"kind":"draft","id":576},{"kind":"item","id":"740"},{"kind":"post","url":"https://x.com/i/web/status/1865"},` +
		`{"kind":"content_entry","id":12},{"kind":"draft","id":576}]`))
	if bad != "" {
		t.Fatalf("refused: %s", bad)
	}
	want := []Ref{{Kind: KindDraft, ID: 576}, {Kind: KindItem, ID: 740}, {Kind: KindPost, URL: "https://x.com/i/web/status/1865"}, {Kind: KindContentEntry, ID: 12}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %+v, want %+v", got, want)
	}
	for _, none := range []string{``, `null`, `[]`, ` `} {
		if got, bad := Parse(json.RawMessage(none)); got != nil || bad != "" {
			t.Errorf("Parse(%q) = %+v, %q; want no references", none, got, bad)
		}
	}
}

// TestParseRefusesWhatItCannotKeep (b): an unknown kind, a non-https or
// malformed post url, a missing or non-positive id, an id on a post, a url on
// a draft, an unknown field, a non-list, and more than MaxRefs — each refused
// with a sentence naming the element, nothing kept.
func TestParseRefusesWhatItCannotKeep(t *testing.T) {
	for _, c := range []struct{ name, raw, says string }{
		{"unknown kind", `[{"kind":"tweet","id":1}]`, `refs[0]: kind "tweet" is not one of draft, item, post, content_entry`},
		{"http url", `[{"kind":"post","url":"http://x.com/1"}]`, "refs[0]: a post's url must be https:// with a host (no other scheme)"},
		{"javascript url", `[{"kind":"post","url":"javascript:alert(1)"}]`, "refs[0]: a post's url must be https:// with a host (no other scheme)"},
		{"no host", `[{"kind":"post","url":"https:///path"}]`, "refs[0]: a post's url must be https:// with a host (no other scheme)"},
		{"user info", `[{"kind":"post","url":"https://u:p@x.com/1"}]`, "refs[0]: a post's url must be https:// with a host (no other scheme)"},
		{"space in url", `[{"kind":"post","url":"https://x.com/a b"}]`, "refs[0]: a post's url has a space or a control character in it"},
		{"no url", `[{"kind":"post"}]`, "refs[0]: a post needs url: an https:// address of the post"},
		{"post with id", `[{"kind":"post","id":3,"url":"https://x.com/1"}]`, "refs[0]: a post is named by its url, not an id"},
		{"draft with url", `[{"kind":"draft","id":3,"url":"https://x.com/1"}]`, "refs[0]: a draft is named by its id, not a url"},
		{"no id", `[{"kind":"item"}]`, "refs[0]: a item needs id: a positive whole number (the id muster gave it)"},
		{"zero id", `[{"kind":"draft","id":0}]`, "refs[0]: a draft needs id: a positive whole number (the id muster gave it)"},
		{"negative id", `[{"kind":"draft","id":-4}]`, "refs[0]: a draft needs id: a positive whole number (the id muster gave it)"},
		{"fractional id", `[{"kind":"draft","id":1.5}]`, "refs[0]: a draft needs id: a positive whole number (the id muster gave it)"},
		{"second bad", `[{"kind":"draft","id":1},{"kind":"content_entry","id":"x"}]`, "refs[1]: a content_entry needs id: a positive whole number (the id muster gave it)"},
		{"unknown field", `[{"kind":"draft","id":1,"note":"x"}]`, "refs[0] must be an object with kind and id (or kind \"post\" and url), nothing else"},
		{"not a list", `{"kind":"draft","id":1}`, `refs must be a list of objects like {"kind":"draft","id":576} or {"kind":"post","url":"https://…"}`},
		{"too many", `[` + strings.Repeat(`{"kind":"item","id":1},`, MaxRefs) + `{"kind":"item","id":2}]`,
			"refs holds at most 5 references; it has 6: keep the ones the question is about"},
	} {
		got, bad := Parse(json.RawMessage(c.raw))
		if got != nil || bad != c.says {
			t.Errorf("%s: Parse = %+v, %q; want refused %q", c.name, got, bad, c.says)
		}
	}
}

// TestCleanAllIsTheStoresGate: a reference Parse would keep is kept; one it
// would not (built by hand, past Parse) is refused, so the store never holds
// one no surface could read.
func TestCleanAllIsTheStoresGate(t *testing.T) {
	ok := []Ref{{Kind: KindDraft, ID: 1}, {Kind: KindPost, URL: "https://x.com/1"}, {Kind: KindDraft, ID: 1}}
	got, err := CleanAll(ok)
	if err != nil || len(got) != 2 {
		t.Fatalf("CleanAll(valid) = %+v, %v; want the two distinct references", got, err)
	}
	for _, r := range []Ref{{Kind: "tweet", ID: 1}, {Kind: KindDraft}, {Kind: KindPost, URL: "http://x.com"}, {Kind: KindItem, ID: 2, URL: "https://x.com"}} {
		if _, err := CleanAll([]Ref{r}); err == nil {
			t.Errorf("CleanAll(%+v) kept it", r)
		}
	}
	if _, err := CleanAll(make([]Ref, MaxRefs+1)); err == nil {
		t.Error("CleanAll kept more than MaxRefs")
	}
}
