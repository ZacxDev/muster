package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// TestARankedReviewsSaveThroughALink (internal/pages review.go, rank): a
// link's viewer's ranked Save is checked (a gap, a rank on a Drop, refused
// with the rule's sentence), stored with its ranks, counted in the owner's
// push ("…, 2 ranked": numbers only), and handed over by page_responses with
// the ranks.
func TestARankedReviewsSaveThroughALink(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Ranked", strings.Replace(reviewPageBlocks, `"label":"Posts to approve",`, `"label":"Posts to approve","rank":true,`, 1))
	l := f.liveLink(t, f.owner, id)
	for _, c := range []struct{ data, want string }{
		{`{"decisions":[{"id":"tip-1","decision":"approve","rank":2}]}`,
			`group \"Module A\": one item is ranked, so its rank is 1`},
		{`{"decisions":[{"id":"tip-3","decision":"drop","rank":1}]}`, `item \"tip-3\": a dropped item takes no rank; only an approved or changed item is ranked`},
	} {
		w := f.submit(t, l.Token, "posts", c.data)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s, want 400 saying %q", c.data, w.Code, w.Body.String(), c.want)
		}
	}
	w := f.submit(t, l.Token, "posts", `{"decisions":[{"id":"tip-2","decision":"approve","rank":1},{"id":"tip-1","decision":"change","note":"a shorter hook","rank":2},{"id":"tip-3","decision":"approve"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("the Save: %d %s", w.Code, w.Body.String())
	}
	rs, err := f.pages.Responses(f.as(f.owner, authz.ViaSession), id, 0, 10)
	if err != nil || len(rs) != 1 {
		t.Fatalf("responses: %v %+v", err, rs)
	}
	for _, want := range []string{`{"id": "tip-1", "note": "a shorter hook", "rank": 2, "decision": "change"}`, `{"id": "tip-2", "rank": 1, "decision": "approve"}`, `{"id": "tip-3", "decision": "approve"}`} {
		if !strings.Contains(string(rs[0].Data), want) {
			t.Errorf("stored %s, lacking %s", rs[0].Data, want)
		}
	}
	sent, _ := f.pagePushesTagged("page-" + strconv.FormatInt(id, 10) + "-response")
	if len(sent) != 1 || sent[0].Body != "Through “Posts to approve”: 2 approved, 1 to change, 2 ranked. Open the page in muster to see it." {
		t.Errorf("the owner's push: %+v", sent)
	}
	got := f.tool(t, f.agent, pageResponsesTool, map[string]any{"page_id": id})
	fenced, _ := got["responses"].(string)
	for _, want := range []string{`"rank":2`, `"rank":1`} {
		if !strings.Contains(fenced, want) {
			t.Errorf("page_responses lacks %s: %s", want, fenced)
		}
	}
}
