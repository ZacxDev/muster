package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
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

// ownerPostMetrics is GET /api/post-metrics?query with tok: the status, the
// rows decoded loosely (to pin the shape key by key) and the raw body.
func (w *outboundWorld) ownerPostMetrics(tok, query string) (int, []map[string]any, string) {
	w.t.Helper()
	path := "/api/post-metrics"
	if query != "" {
		path += "?" + query
	}
	auth := func(*http.Request) {}
	if tok != "" {
		auth = bearerTok(tok)
	}
	rec := w.do("GET", path, "", auth)
	var out struct {
		Rows []map[string]any `json:"rows"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out.Rows, rec.Body.String()
}

// metricsWorld is an outbound world with Post metrics on and one post sent
// with a post_id (its three reads filed), the draft's id.
func metricsWorld(t *testing.T) (*outboundWorld, int64) {
	t.Helper()
	w := newOutboundWorld(t, true)
	if rec := w.post("/plugins/"+strconv.FormatInt(w.plugin.ID, 10)+"/post-metrics", url.Values{"on": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("turn post metrics on: %d %s", rec.Code, rec.Body.String())
	}
	draft := w.sentPostWith("Metrics fixture post.", `{"ok":true,"external_ref":"https://social.example/p/ABCdef123/","post_id":"2122495152350453999"}`)
	if code, _ := w.claimPostMetrics(); code != http.StatusOK {
		t.Fatalf("file the reads: %d", code)
	}
	return w, draft
}

// answerDue makes draft's offset read due, claims it and answers it with body.
func (w *outboundWorld) answerDue(draft int64, offset, body string) {
	w.t.Helper()
	dbtest.OwnerExec(w.t, dbtest.DSN(w.t), `UPDATE plugin_post_metrics SET due_at = now() - interval '1 minute' WHERE draft_id = $1 AND offset_label = $2`, draft, offset)
	code, c := w.claimPostMetrics()
	if code != http.StatusOK || len(c.Reads) != 1 || c.Reads[0].Offset != offset {
		w.t.Fatalf("claim the %s read: %d %+v", offset, code, c)
	}
	path := "/plugin/v1/post-metrics/" + strconv.FormatInt(c.Reads[0].ReadID, 10) + "/answer"
	if rec := w.do("POST", path, body, bearerTok(w.tok)); rec.Code != http.StatusOK {
		w.t.Fatalf("answer the %s read: %d %s", offset, rec.Code, rec.Body.String())
	}
}

// TestTheOwnerReadsTheirPostMetrics: GET /api/post-metrics with the owner's
// own personal token answers {rows: [...]}, every read of their sent post,
// each row the officer tool's shape plus officer — pinned key by key with
// literal values: an answered 24h read (reach 167, likes 3, comments null —
// never 0), an unavailable 72h read (counters null, its detail) and a
// pending 7d read (counters null). The hook token (user 1) and a
// content-sets token read the same; no credential is 401.
func TestTheOwnerReadsTheirPostMetrics(t *testing.T) {
	w, draft := metricsWorld(t)
	w.answerDue(draft, "24h", `{"status":"measured","counters":{"reach":167,"likes":3,"comments":null},"source":"graph_insights"}`)
	w.answerDue(draft, "72h", `{"status":"unavailable","detail":"the venue removed the post"}`)
	code, rows, body := w.ownerPostMetrics(w.ownerToken(t), "")
	if code != http.StatusOK || len(rows) != 3 {
		t.Fatalf("the owner's read: %d %s; want 200 and three rows", code, body)
	}
	// THE SHAPE, both ways: exactly these keys, plus detail when there is one.
	wantKeys := "attempts,content_entry_id,counters,draft_id,due_at,observed_at,officer,offset,plugin,post_id,post_ref,read_id,sent_at,source,state,venue"
	for i, r := range rows {
		keys := []string{}
		for k := range r {
			if k != "detail" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		if got := strings.Join(keys, ","); got != wantKeys {
			t.Fatalf("row %d's keys: %s; want %s (+ detail when set)", i, got, wantKeys)
		}
		for _, k := range []string{"draft_id", "venue", "post_id", "post_ref", "officer", "plugin", "content_entry_id"} {
			want := map[string]any{"draft_id": float64(draft), "venue": "x", "post_id": "2122495152350453999",
				"post_ref": "https://social.example/p/ABCdef123/", "officer": builtinOfficerID, "plugin": outboundPluginName, "content_entry_id": nil}[k]
			if r[k] != want {
				t.Fatalf("row %d %s = %#v; want %#v (%s)", i, k, r[k], want, body)
			}
		}
		for _, k := range []string{"sent_at", "due_at"} {
			if _, err := time.Parse(time.RFC3339Nano, r[k].(string)); err != nil {
				t.Fatalf("row %d %s = %v: %v", i, k, r[k], err)
			}
		}
	}
	answered, unavailable, pending := rows[0], rows[1], rows[2]
	if answered["offset"] != "24h" || answered["state"] != "answered" || answered["source"] != "graph_insights" || answered["observed_at"] == nil {
		t.Fatalf("the 24h row: %v; want answered by graph_insights with observed_at", answered)
	}
	c, _ := answered["counters"].(map[string]any)
	if c == nil || c["reach"] != float64(167) || c["likes"] != float64(3) || c["comments"] != nil || len(c) != 8 {
		t.Fatalf("the 24h counters: %#v; want reach 167, likes 3, comments null, all eight keys", answered["counters"])
	}
	if v, ok := c["saves"]; !ok || v != nil {
		t.Fatalf("the 24h saves: %#v present %v; want null (not reported), never 0", v, ok)
	}
	if unavailable["offset"] != "72h" || unavailable["state"] != "unavailable" || unavailable["counters"] != nil ||
		unavailable["observed_at"] != nil || unavailable["detail"] != "the venue removed the post" {
		t.Fatalf("the 72h row: %v; want unavailable, counters null, its detail", unavailable)
	}
	if pending["offset"] != "7d" || pending["state"] != "pending" || pending["counters"] != nil || pending["observed_at"] != nil || pending["source"] != nil {
		t.Fatalf("the 7d row: %v; want pending with null counters", pending)
	}
	if _, ok := pending["detail"]; ok {
		t.Fatalf("the 7d row carries a detail: %v", pending)
	}
	// The same door as GET /api/content-sets: the hook token (user 1) and a
	// content-sets token read the same three rows.
	scoped, _, err := apitokens.NewPG(w.f.pool).Create(asUser(1), "post-metrics-test", 0, apitokens.ScopeContentSets)
	if err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]string{"hook token": connTestHookToken, "content-sets token": scoped} {
		if code, rows, body := w.ownerPostMetrics(tok, ""); code != http.StatusOK || len(rows) != 3 {
			t.Fatalf("%s: %d %s; want 200 and the same three rows", name, code, body)
		}
	}
	if code, _, body := w.ownerPostMetrics("", ""); code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s; want 401", code, body)
	}
}

// TestTheOwnersPostMetricsAreTheirsAlone (security guard): a read of ANOTHER
// owner's (user 2's) is never in user 1's answer, whatever the filter, and
// user 2's own token reads exactly theirs (the control: the seeded row is
// readable, so its absence from user 1's answer is the scoping).
func TestTheOwnersPostMetricsAreTheirsAlone(t *testing.T) {
	w, draft := metricsWorld(t)
	// user 2's read, by user 2's own plugin, keyed to a post sent without a
	// post_id (so user 1 has no read of it), seeded as the database owner.
	bare := w.sentPostWith("An unread post.", `{"ok":true,"external_ref":"https://social.example/p/BARE00000/"}`)
	dbtest.OwnerExec(t, dbtest.DSN(t), `INSERT INTO plugin_post_metrics (owner_id, plugin_id, draft_id, officer, venue, post_id, post_ref, sent_at, offset_label, due_at)
		SELECT $1, p.id, $2, 'marketing:theirs', 'x', '9999', 'https://social.example/p/THEIRS/', now(), '24h', now() + interval '24 hours'
		  FROM plugins p WHERE p.owner_id = $1 ORDER BY p.id LIMIT 1`,
		w.other, bare)
	two := mintPersonalToken(t, w.f, w.other)
	_, theirs, body := w.ownerPostMetrics(two, "")
	if len(theirs) != 1 || theirs[0]["post_id"] != "9999" || theirs[0]["officer"] != "marketing:theirs" {
		t.Fatalf("CONTROL: user 2's own read: %s; want exactly their one row", body)
	}
	for _, q := range []string{"", "officer=marketing:theirs", "draft_id=" + strconv.FormatInt(draft, 10),
		"draft_id=" + strconv.FormatInt(bare, 10), "venue=x", "since=2000-01-01"} {
		_, rows, body := w.ownerPostMetrics(w.ownerToken(t), q)
		for _, r := range rows {
			if r["post_id"] == "9999" || r["officer"] == "marketing:theirs" {
				t.Fatalf("user 1's read ?%s lists user 2's row: %s", q, body)
			}
		}
		if q == "" && len(rows) != 3 {
			t.Fatalf("CONTROL: user 1's own read: %s; want their three rows", body)
		}
	}
}

// TestTheOwnersPostMetricsFilters: since (a date or an RFC 3339 time),
// venue, draft_id and officer each narrow the owner's read to the matching
// post's rows; a bad since, draft_id or venue is 400.
func TestTheOwnersPostMetricsFilters(t *testing.T) {
	w, draft := metricsWorld(t)
	older := w.sentPostWith("An older metrics post.", `{"ok":true,"external_ref":"https://social.example/p/OLDold000/","post_id":"2122495152350400001"}`)
	if code, _ := w.claimPostMetrics(); code != http.StatusOK {
		t.Fatalf("file the older post's reads: %d", code)
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_post_metrics SET venue = 'instagram', officer = 'social:another',
		sent_at = sent_at - interval '10 days', due_at = due_at - interval '10 days' WHERE draft_id = $1`, older)
	tok := w.ownerToken(t)
	drafts := func(q string) []int64 {
		t.Helper()
		code, rows, body := w.ownerPostMetrics(tok, q)
		if code != http.StatusOK {
			t.Fatalf("?%s: %d %s", q, code, body)
		}
		out := []int64{}
		for _, r := range rows {
			out = append(out, int64(r["draft_id"].(float64)))
		}
		return out
	}
	same := func(got []int64, id int64, n int) bool {
		if len(got) != n {
			return false
		}
		for _, g := range got {
			if g != id {
				return false
			}
		}
		return true
	}
	if got := drafts(""); len(got) != 6 {
		t.Fatalf("CONTROL: unfiltered: %v; want both posts' six rows", got)
	}
	fiveDaysAgo := time.Now().UTC().AddDate(0, 0, -5)
	for q, want := range map[string]int64{
		"since=" + fiveDaysAgo.Format(time.DateOnly):                 draft,
		"since=" + url.QueryEscape(fiveDaysAgo.Format(time.RFC3339)): draft,
		"venue=x":                                  draft,
		"venue=instagram":                          older,
		"officer=" + builtinOfficerID:              draft,
		"officer=social:another":                   older,
		"draft_id=" + strconv.FormatInt(older, 10): older,
		"draft_id=" + strconv.FormatInt(draft, 10) + "&venue=x":                                                                          draft,
		"until=" + fiveDaysAgo.Format(time.DateOnly):                                                                                     older,
		"until=" + url.QueryEscape(fiveDaysAgo.Format(time.RFC3339)):                                                                     older,
		"since=" + fiveDaysAgo.Format(time.DateOnly) + "&until=" + url.QueryEscape(time.Now().UTC().Add(time.Hour).Format(time.RFC3339)): draft,
	} {
		if got := drafts(q); !same(got, want, 3) {
			t.Errorf("?%s: %v; want draft %d's three rows only", q, got, want)
		}
	}
	if got := drafts("since=" + time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)); len(got) != 0 {
		t.Errorf("since tomorrow: %v; want none", got)
	}
	// until is EXCLUSIVE: the older post's own sent_at leaves it out.
	var olderSent time.Time
	if err := w.f.pool.QueryRow(dbtest.AsOperator(w.ctx), `SELECT sent_at FROM plugin_post_metrics WHERE draft_id = $1 LIMIT 1`, older).Scan(&olderSent); err != nil {
		t.Fatal(err)
	}
	if got := drafts("until=" + url.QueryEscape(olderSent.UTC().Format(time.RFC3339Nano)) + "&since=2000-01-01"); len(got) != 0 {
		t.Errorf("until = the older post's sent_at: %v; want none (exclusive)", got)
	}
	for q, want := range map[string]string{
		"since=yesterday":  "since is an RFC 3339 time",
		"since=2026-13-01": "since is an RFC 3339 time",
		"until=yesterday":  "until is an RFC 3339 time",
		"until=2026-13-01": "until is an RFC 3339 time",
		"draft_id=abc":     "draft_id is a draft's id",
		"draft_id=-4":      "draft_id is a draft's id",
		"venue=Not%20One":  "venue is 1-64 lower-case",
	} {
		if code, _, body := w.ownerPostMetrics(tok, q); code != http.StatusBadRequest || !strings.Contains(body, want) {
			t.Errorf("?%s: %d %s; want 400 saying %q", q, code, body, want)
		}
	}
}

// TestTheOwnersPostMetricsSayWhenTheCapCutThem: 201 reads (67 posts: the cap,
// 200, plus one) answer truncated true with 198 rows — 66 whole posts, never
// a post split — and the next page, until = the last row's sent_at, answers
// the 67th post's 3 rows, truncated false: nothing is lost between pages. At
// exactly 200 reads it is all 200 rows, truncated false.
func TestTheOwnersPostMetricsSayWhenTheCapCutThem(t *testing.T) {
	w, draft := metricsWorld(t)
	dsn := dbtest.DSN(t)
	// 66 more sent posts, copies of draft sent g hours before it, each with
	// its three reads: 67 posts, 201 reads.
	dbtest.OwnerExec(t, dsn, `WITH src AS (SELECT * FROM plugin_reply_drafts WHERE id = $1),
		d AS (INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, plugin_id, officer, venue, target_kind,
				target_ref, status, decided_at, approved_at, claimed_at, lease_until, finished_at, external_ref, approved_body_sha256, approved_media_sha256)
			SELECT owner_id, agent_id, agent_name, body, expires_at, plugin_id, officer, venue, target_kind,
				target_ref, status, decided_at, approved_at, claimed_at, lease_until, finished_at - make_interval(hours => g), external_ref,
				approved_body_sha256, approved_media_sha256
			  FROM src, generate_series(1, 66) g RETURNING id, owner_id, plugin_id, officer, venue, finished_at)
		INSERT INTO plugin_post_metrics (owner_id, plugin_id, draft_id, officer, venue, post_id, post_ref, sent_at, offset_label, due_at)
		SELECT d.owner_id, d.plugin_id, d.id, d.officer, d.venue, 'copy' || d.id, 'https://social.example/p/COPY/', d.finished_at, o.label,
		       d.finished_at + o.after
		  FROM d, (VALUES ('24h', interval '24 hours'), ('72h', interval '72 hours'), ('7d', interval '7 days')) o(label, after)`, draft)
	type page struct {
		Rows      []map[string]any `json:"rows"`
		Truncated *bool            `json:"truncated"`
	}
	read := func(q string) page {
		t.Helper()
		rec := w.do("GET", "/api/post-metrics?"+q, "", bearerTok(w.ownerToken(t)))
		var p page
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Truncated == nil {
			t.Fatalf("?%s: %d %.300s; want 200 with rows and truncated", q, rec.Code, rec.Body.String())
		}
		return p
	}
	posts := func(rows []map[string]any) map[string]int {
		out := map[string]int{}
		for _, r := range rows {
			out[r["post_id"].(string)]++
		}
		return out
	}
	first := read("since=2000-01-01")
	if !*first.Truncated || len(first.Rows) != 198 {
		t.Fatalf("201 reads: truncated %v, %d rows; want true and 198 (66 whole posts)", *first.Truncated, len(first.Rows))
	}
	onFirst := posts(first.Rows)
	for id, n := range onFirst {
		if n != 3 {
			t.Fatalf("post %s has %d of its 3 reads on the page: a post was split", id, n)
		}
	}
	if first.Rows[0]["post_id"] != "2122495152350453999" || first.Rows[0]["offset"] != "24h" {
		t.Fatalf("the newest row: %v; want the fixture post's 24h read", first.Rows[0])
	}
	last := first.Rows[len(first.Rows)-1]
	next := read("since=2000-01-01&until=" + url.QueryEscape(last["sent_at"].(string)))
	if *next.Truncated || len(next.Rows) != 3 {
		t.Fatalf("the next page: truncated %v, %d rows; want false and the 67th post's 3", *next.Truncated, len(next.Rows))
	}
	for id := range posts(next.Rows) {
		if _, dup := onFirst[id]; dup {
			t.Fatalf("post %s is on both pages", id)
		}
	}
	// Exactly the cap: drop one read of the oldest post.
	dbtest.OwnerExec(t, dsn, `DELETE FROM plugin_post_metrics WHERE id = (SELECT id FROM plugin_post_metrics ORDER BY sent_at, due_at DESC LIMIT 1)`)
	if all := read("since=2000-01-01"); *all.Truncated || len(all.Rows) != 200 {
		t.Fatalf("200 reads: truncated %v, %d rows; want false and all 200", *all.Truncated, len(all.Rows))
	}
}
