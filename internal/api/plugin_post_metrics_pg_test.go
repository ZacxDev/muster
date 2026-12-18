package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
)

type postMetricsListing struct {
	Reads []struct {
		ReadID   int64             `json:"read_id"`
		DraftID  int64             `json:"draft_id"`
		Venue    string            `json:"venue"`
		PostID   string            `json:"post_id"`
		PostRef  string            `json:"post_ref"`
		Offset   string            `json:"offset"`
		State    string            `json:"state"`
		Counters map[string]*int64 `json:"counters"`
		Source   *string           `json:"source"`
	} `json:"reads"`
}

func (w *outboundWorld) postMetricsTool(args string) (postMetricsListing, string) {
	w.t.Helper()
	out := w.call(officers.ToolPostMetrics, args)
	var l postMetricsListing
	if isToolErr(out) || json.Unmarshal([]byte(out), &l) != nil {
		return postMetricsListing{}, out
	}
	return l, out
}

// sentPostWith is sentPost with the plugin's own result body (its post_id):
// a post on X filed for a new item, checked, approved, collected and reported.
func (w *outboundWorld) sentPostWith(body, result string) int64 {
	w.t.Helper()
	si := w.claimNewItem("manual.run", "run-now")
	id, out := w.postDraft(`{"plugin":"` + outboundPluginName + `","venue":"x","target":{"kind":"post"},"body":"` + body + `","item_id":"` + si + `"}`)
	if id == 0 {
		w.t.Fatalf("file: %s", out)
	}
	if rec := w.check(w.tok, id, true, ""); rec.Code != http.StatusOK {
		w.t.Fatalf("check: %d", rec.Code)
	}
	if rec := w.approve(id, bindingForm(body)); rec.Code != http.StatusSeeOther {
		w.t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.claim(); rec.Code != http.StatusOK {
		w.t.Fatalf("plugin claim: %d", rec.Code)
	}
	if rec := w.do("POST", "/plugin/v1/drafts/"+strconv.FormatInt(id, 10)+"/result", result, bearerTok(w.tok)); rec.Code != http.StatusOK {
		w.t.Fatalf("result %s: %d %s", result, rec.Code, rec.Body.String())
	}
	return id
}

func (w *outboundWorld) claimPostMetrics() (int, postMetricsListing) {
	w.t.Helper()
	rec := w.do("POST", "/plugin/v1/post-metrics/claim", `{"limit":20}`, bearerTok(w.tok))
	var l postMetricsListing
	_ = json.Unmarshal(rec.Body.Bytes(), &l)
	return rec.Code, l
}

// TestAPostMetricReadRoundTripsFromTheSendToTheOfficer is the SEAM: a real
// post (filed by the officer, checked, approved by the owner, claimed and
// reported sent by its plugin WITH the venue's post_id beside its URL), and
// one reported with no post_id; then its owner turns Post metrics on on the
// plugin's card; the officer sees three pending reads with null counters for
// the first post and none for the second (never read); the 24h read falls
// due and the plugin collects it with the post_id and the unchanged
// external ref; an unavailable answer carrying zeros is refused (400); a
// measured one is stored, and the officer reads reach 167 with comments null
// (not 0). Turning the capability off closes the route (403).
func TestAPostMetricReadRoundTripsFromTheSendToTheOfficer(t *testing.T) {
	w := newOutboundWorld(t, true)
	draft := w.sentPostWith("Metrics fixture post.", `{"ok":true,"external_ref":"https://social.example/p/ABCdef123/","post_id":"2122495152350453999"}`)
	noID := w.sentPostWith("An older post.", `{"ok":true,"external_ref":"https://social.example/p/OLDold000/"}`)
	if code, _ := w.claimPostMetrics(); code != http.StatusForbidden {
		t.Fatalf("a claim before the capability: %d; want 403", code)
	}
	toggle := func(on string) {
		t.Helper()
		if rec := w.post("/plugins/"+strconv.FormatInt(w.plugin.ID, 10)+"/post-metrics", url.Values{"on": {on}}); rec.Code != http.StatusSeeOther {
			t.Fatalf("toggle post-metrics %s: %d %s", on, rec.Code, rec.Body.String())
		}
	}
	toggle("1")
	if code, l := w.claimPostMetrics(); code != http.StatusOK || len(l.Reads) != 0 {
		t.Fatalf("a claim right after the send: %d %+v; want 200 and nothing due", code, l)
	}
	l, out := w.postMetricsTool(`{}`)
	if len(l.Reads) != 3 {
		t.Fatalf("the officer's reads after the send: %s; want three pending, of the post with a post_id only", out)
	}
	if nl, out := w.postMetricsTool(`{"draft_id":"` + strconv.FormatInt(noID, 10) + `"}`); len(nl.Reads) != 0 {
		t.Fatalf("the post sent without a post_id: %s; want no reads", out)
	}
	for i, want := range []string{"24h", "72h", "7d"} {
		r := l.Reads[i]
		if r.DraftID != draft || r.Offset != want || r.State != "pending" || r.Counters != nil || r.Venue != "x" ||
			r.PostID != "2122495152350453999" || r.PostRef != "https://social.example/p/ABCdef123/" {
			t.Fatalf("read %d: %+v; want draft %d's %s read, pending, counters null", i, r, draft, want)
		}
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_post_metrics SET due_at = now() - interval '1 minute' WHERE draft_id = $1 AND offset_label = '24h'`, draft)
	code, c := w.claimPostMetrics()
	if code != http.StatusOK || len(c.Reads) != 1 || c.Reads[0].Offset != "24h" || c.Reads[0].PostID != "2122495152350453999" {
		t.Fatalf("the claim once the 24h read is due: %d %+v", code, c)
	}
	path := "/plugin/v1/post-metrics/" + strconv.FormatInt(c.Reads[0].ReadID, 10) + "/answer"
	if rec := w.do("POST", path, `{"status":"unavailable","counters":{"reach":0,"likes":0}}`, bearerTok(w.tok)); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "an unavailable answer carries no counters") {
		t.Fatalf("unavailable with zeros: %d %s; want 400", rec.Code, rec.Body.String())
	}
	if rec := w.do("POST", path, `{"status":"measured","counters":{"reach":167,"likes":3,"comments":null},"source":"graph_insights"}`, bearerTok(w.tok)); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"state":"answered"`) {
		t.Fatalf("measured answer: %d %s; want 200 answered", rec.Code, rec.Body.String())
	}
	l, out = w.postMetricsTool(`{"draft_id":"` + strconv.FormatInt(draft, 10) + `"}`)
	if len(l.Reads) != 3 || l.Reads[0].State != "answered" || l.Reads[0].Counters["reach"] == nil || *l.Reads[0].Counters["reach"] != 167 ||
		*l.Reads[0].Counters["likes"] != 3 || l.Reads[0].Counters["comments"] != nil || l.Reads[0].Source == nil || *l.Reads[0].Source != "graph_insights" {
		t.Fatalf("the officer's read after the answer: %s; want reach 167, likes 3, comments null", out)
	}
	if _, ok := l.Reads[0].Counters["saves"]; !ok {
		t.Fatalf("the officer's counters omit saves: %s; want every key, null where not reported", out)
	}
	toggle("0")
	if code, _ := w.claimPostMetrics(); code != http.StatusForbidden {
		t.Fatalf("a claim after the capability was turned off: %d; want 403", code)
	}
}

// TestPostMetricsAreTheGrantedOfficersOnly (security guard): without the
// outbound_drafts grant the tool is not listed and refuses, naming the grant.
func TestPostMetricsAreTheGrantedOfficersOnly(t *testing.T) {
	w := newOutboundWorld(t, false)
	for _, d := range w.srv.MCPToolDefsFor(w.ctx, w.agent) {
		if d.Name == officers.ToolPostMetrics {
			t.Fatal("officer_post_metrics is listed for an officer whose type does not grant outbound_drafts")
		}
	}
	if _, out := w.postMetricsTool(`{}`); !strings.Contains(out, "does not grant outbound_drafts") {
		t.Fatalf("without the grant: %s; want refused naming the grant", out)
	}
	g := newOutboundWorld(t, true)
	listed := false
	for _, d := range g.srv.MCPToolDefsFor(g.ctx, g.agent) {
		listed = listed || d.Name == officers.ToolPostMetrics
	}
	if !listed {
		t.Fatal("CONTROL: officer_post_metrics is not listed for an officer whose type grants outbound_drafts")
	}
	if l, out := g.postMetricsTool(`{"since":"yesterday"}`); len(l.Reads) != 0 || !strings.Contains(out, "since is an RFC 3339 time") {
		t.Fatalf("a bad since: %s; want refused", out)
	}
}
