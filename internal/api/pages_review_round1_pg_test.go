package api

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
)

// THE REVIEW, AUDIT ROUND 1: a big review's card links the whole of it,
// which a member owner (not an admin) reads; page_responses ends a read at
// its byte budget and says how to go on; a link stops taking Saves past its
// byte quota, with a sentence that names it.

// bigReviewPage is a 200-item review; every third item a Change with a
// 2000-rune note, the next a Drop, the next an Approval.
func bigReviewPage(t *testing.T, f *pageFixture) (int64, string) {
	t.Helper()
	var items []string
	var ds []string
	for i := 0; i < pages.MaxReviewItems; i++ {
		id := fmt.Sprintf("i-%03d", i)
		items = append(items, `{"id":"`+id+`","title":"Item `+fmt.Sprintf("%03d", i)+`","body":"x"}`)
		switch i % 3 {
		case 0:
			ds = append(ds, `{"id":"`+id+`","decision":"change","note":"note `+fmt.Sprintf("%03d ", i)+strings.Repeat("n", pages.MaxReviewNoteRunes-9)+`"}`)
		case 1:
			ds = append(ds, `{"id":"`+id+`","decision":"drop"}`)
		default:
			ds = append(ds, `{"id":"`+id+`","decision":"approve"}`)
		}
	}
	id := f.create(t, f.agent, "Big review", `[{"type":"review","id":"posts","label":"200 posts","items":[`+strings.Join(items, ",")+`]}]`)
	return id, `{"decisions":[` + strings.Join(ds, ",") + `]}`
}

// TestABigReviewsCardLinksEveryDecisionForAMemberOwner (🟡1): the card of a
// review past its budget says how much more there is and links "Read every
// decision"; that view (?response=<id>) draws every note and every dropped and
// approved title, to an owner who is a member, not an admin. Red before: the
// card was cut with no way to read the rest but an admin's raw ⓘ.
func TestABigReviewsCardLinksEveryDecisionForAMemberOwner(t *testing.T) {
	f := newPageFixture(t)
	id, save := bigReviewPage(t, f)
	l := f.liveLink(t, f.owner, id)
	if w := f.submit(t, l.Token, "posts", save); w.Code != http.StatusOK {
		t.Fatalf("the Save: %d %s", w.Code, w.Body.String())
	}
	rs, _ := f.pages.Responses(f.as(f.owner, authz.ViaSession), id, 0, 1)
	rid := strconv.FormatInt(rs[0].ID, 10)
	sid := strconv.FormatInt(id, 10)
	render := func(path string) string {
		w := httptest.NewRecorder()
		f.srv.renderPageDetail(w, httptest.NewRequest("GET", path, nil).WithContext(f.pageAs(authz.RoleMember)), id, 200, "", "", "")
		return html.UnescapeString(w.Body.String())
	}
	card := render("/pages/" + sid)
	link := `href="/pages/` + sid + `?response=` + rid + `#responses"`
	if !strings.Contains(card, "more not shown here") || !strings.Contains(card, link) || !strings.Contains(card, "Read every decision") {
		t.Fatalf("the cut card does not link the whole response (%s)", link)
	}
	whole := render("/pages/" + sid + "?response=" + rid)
	if strings.Contains(whole, "more not shown here") || strings.Contains(whole, "Read every decision") {
		t.Error("the whole view is cut, or links itself")
	}
	var save2 struct {
		Decisions []pages.ReviewDecision `json:"decisions"`
	}
	_ = json.Unmarshal([]byte(save), &save2)
	missing := 0
	for i, d := range save2.Decisions {
		want := fmt.Sprintf("Item %03d", i)
		if d.Decision == pages.DecisionChange {
			want = d.Note
		}
		if !strings.Contains(whole, want) {
			missing++
		}
	}
	if missing > 0 {
		t.Errorf("the whole view lacks %d of %d decisions", missing, len(save2.Decisions))
	}
	if !strings.Contains(whole, `data-responses-newest>All responses</a>`) {
		t.Error("the whole view has no way back to every response")
	}
	// Another page's response id names nothing here.
	if other := render("/pages/" + sid + "?response=999999999"); !strings.Contains(other, "That response is not on this page.") {
		t.Error("an unknown response id is not said to be missing")
	}
}

// TestPageResponsesEndsAReadAtItsByteBudget (🟡2): a read whose responses
// pass pageResponsesReadBytes hands over those that fit (at least one), says
// it stopped and how to go on, and the next read from next_after_id has the
// rest. Red before: every response came in one read, however large.
func TestPageResponsesEndsAReadAtItsByteBudget(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Many", `[{"type":"question","id":"q1","label":"Anything?"}]`)
	l := f.liveLink(t, f.owner, id)
	for i := 0; i < 5; i++ {
		if w := f.submit(t, l.Token, "q1", `{"answer":"`+strconv.Itoa(i)+strings.Repeat("a", 1500)+`"}`); w.Code != http.StatusOK {
			t.Fatalf("submit %d: %d", i, w.Code)
		}
	}
	old := pageResponsesReadBytes
	pageResponsesReadBytes = 4 << 10
	t.Cleanup(func() { pageResponsesReadBytes = old })
	got := f.tool(t, f.agent, pageResponsesTool, map[string]any{"page_id": id})
	n := int(pnum(got["count"]))
	note, _ := got["note"].(string)
	if n < 1 || n >= 5 || got["more"] != true || !strings.Contains(note, "stopped at 4 KiB of responses") || !strings.Contains(note, "after_id: "+strconv.FormatInt(pnum(got["next_after_id"]), 10)) {
		t.Fatalf("the first read: count %d, more %v, note %q", n, got["more"], note)
	}
	seen := n
	for after := pnum(got["next_after_id"]); seen < 5; {
		next := f.tool(t, f.agent, pageResponsesTool, map[string]any{"page_id": id, "after_id": after})
		c := int(pnum(next["count"]))
		if c < 1 {
			t.Fatalf("a read after %d handed over nothing: %v", after, next)
		}
		seen += c
		after = pnum(next["next_after_id"])
	}
	if seen != 5 {
		t.Errorf("the reads handed over %d responses, want 5", seen)
	}
	// One response larger than the budget is still handed over, alone.
	pageResponsesReadBytes = 100
	one := f.tool(t, f.agent, pageResponsesTool, map[string]any{"page_id": id})
	if pnum(one["count"]) != 1 || one["more"] != true {
		t.Errorf("a budget smaller than one response: %v", one)
	}
}

// TestALinkStopsTakingReviewSavesPastItsByteQuota (🟡2): a link's submits
// hold at most pages.MaxResponseBytesPerLink; the Save that would pass it is
// refused 413 with a sentence that names the cap, and stores nothing. Red
// before: every Save was stored, up to 1000 of them.
func TestALinkStopsTakingReviewSavesPastItsByteQuota(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Quota", `[{"type":"review","id":"posts","items":[{"id":"a","title":"A","body":"x"},{"id":"b","title":"B","body":"y"},{"id":"c","title":"C","body":"z"}]}]`)
	l := f.liveLink(t, f.owner, id)
	old := pages.MaxResponseBytesPerLink
	pages.MaxResponseBytesPerLink = 20 << 10
	t.Cleanup(func() { pages.MaxResponseBytesPerLink = old })
	var ds []string
	for _, it := range []string{"a", "b", "c"} {
		ds = append(ds, `{"id":"`+it+`","decision":"change","note":"`+strings.Repeat("n", pages.MaxReviewNoteRunes)+`"}`)
	}
	save := `{"decisions":[` + strings.Join(ds, ",") + `]}`
	for i := 1; i <= 3; i++ {
		if w := f.submit(t, l.Token, "posts", save); w.Code != http.StatusOK {
			t.Fatalf("Save %d (of ~6 KB, inside 20 KiB): %d %s", i, w.Code, w.Body.String())
		}
	}
	w := f.submit(t, l.Token, "posts", save)
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "This link has stored the most it may: 20 KiB of responses.") {
		t.Fatalf("the Save past the quota: %d %s", w.Code, w.Body.String())
	}
	if rs, _ := f.pages.Responses(f.as(f.owner, authz.ViaSession), id, 0, 10); len(rs) != 3 {
		t.Errorf("%d responses stored, want 3", len(rs))
	}
	if got := pages.CapWords(64 << 20); got != "64 MiB" {
		t.Errorf("the real cap is named %q", got)
	}
}
