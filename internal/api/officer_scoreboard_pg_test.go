package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/metrics"
)

type scoreboardRead struct {
	Officer string `json:"officer"`
	Weeks   int    `json:"weeks"`
	KPIs    []struct {
		Metric   string `json:"metric"`
		Label    string `json:"label"`
		Baseline *struct {
			Value float64   `json:"value"`
			N     int       `json:"n"`
			Weeks [2]string `json:"weeks"`
		} `json:"baseline"`
		RebaselineReady bool `json:"rebaseline_ready"`
		Weeks           []struct {
			WeekStart     string   `json:"week_start"`
			Status        string   `json:"status"`
			Value         *float64 `json:"value"`
			N             int      `json:"n"`
			Missing       int      `json:"missing"`
			Posts         int      `json:"posts"`
			NotMeasurable int      `json:"not_measurable"`
			Coverage      *bool    `json:"coverage"`
		} `json:"weeks"`
	} `json:"kpis"`
	Note string `json:"note"`
}

func (w *outboundWorld) scoreboardAPI(query string) (int, scoreboardRead, string) {
	w.t.Helper()
	rec := w.do("GET", "/api/officers/defs/"+builtinOfficerID+"/scoreboard"+query, "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+connTestHookToken)
	})
	var sb scoreboardRead
	_ = json.Unmarshal(rec.Body.Bytes(), &sb)
	return rec.Code, sb, rec.Body.String()
}

// answeredRead files an ANSWERED 7d post-metric read of draft (as the plugin
// would have), observed 10 minutes after its due time.
func (w *outboundWorld) answeredRead(draft int64, sent time.Time, interactions, reach int64) {
	w.t.Helper()
	due := sent.Add(7 * 24 * time.Hour)
	counters := `{"interactions":` + strconv.FormatInt(interactions, 10) + `,"reach":` + strconv.FormatInt(reach, 10) + `,"likes":null}`
	dbtest.OwnerExec(w.t, dbtest.DSN(w.t), `INSERT INTO plugin_post_metrics (owner_id, plugin_id, draft_id, officer, venue, post_id, post_ref, sent_at,
		offset_label, due_at, state, observed_at, counters, settled_at)
		VALUES (1, $1, $2, $3, 'x', $4, $4, $5, '7d', $6, 'answered', $7, $8::jsonb, now())`,
		w.plugin.ID, draft, builtinOfficerID, "p"+strconv.FormatInt(draft, 10), sent, due, due.Add(10*time.Minute), counters)
}

// postsInWeek files n real sent posts (tag names them) sent in the week
// starting ws, each with an answered 7d read of interactions first, first+1,
// … (reach ten times that plus 9), and answers their draft ids.
func (w *outboundWorld) postsInWeek(tag string, ws time.Time, n int, first int64) []int64 {
	w.t.Helper()
	var ids []int64
	for i := 0; i < n; i++ {
		ref := tag + strconv.Itoa(i)
		d := w.sentPostWith("Scoreboard post "+ref+".", `{"ok":true,"external_ref":"https://social.example/p/`+ref+`/","post_id":"`+strconv.Itoa(9100+len(tag)*100+i)+ref+`"}`)
		sent := ws.Add(time.Duration(26+i) * time.Hour)
		dbtest.OwnerExec(w.t, dbtest.DSN(w.t), `UPDATE plugin_reply_drafts SET finished_at = $2 WHERE id = $1`, d, sent)
		v := first + int64(i)
		w.answeredRead(d, sent, v, v*10+9)
		ids = append(ids, d)
	}
	return ids
}

// missingRead files draft's 7d read as muster settles one nobody answered:
// the post was measurable (its read was scheduled) and has no measurement.
func (w *outboundWorld) missingRead(draft int64, sent time.Time) {
	w.t.Helper()
	dbtest.OwnerExec(w.t, dbtest.DSN(w.t), `INSERT INTO plugin_post_metrics (owner_id, plugin_id, draft_id, officer, venue, post_id, post_ref, sent_at,
		offset_label, due_at, state, settled_at, detail)
		VALUES (1, $1, $2, $3, 'x', $4, $4, $5, '7d', $6, 'missing', now(), 'fixture')`,
		w.plugin.ID, draft, builtinOfficerID, "p"+strconv.FormatInt(draft, 10), sent, sent.Add(7*24*time.Hour))
}

func (w *outboundWorld) baselineRows() int {
	w.t.Helper()
	var n int
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM officer_kpi_baselines WHERE officer = $1 AND metric = 'post.interactions@1'`, builtinOfficerID).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// TestTheScoreboardReadsTheOfficersSentPostsOnTheAPIAndTheTool is the SEAM:
// real sent posts (filed, checked, approved, collected and reported by the
// bound plugin), answered 7d reads, an officer type declaring two KPIs —
// read through GET …/scoreboard and officer_scoreboard alike.
//
//   - Week A: three sends — one measured (interactions 41, reach 409), one
//     whose scheduled read went missing, one muster never scheduled a read
//     for (not measurable: not in n, not missing) → too few posts, covered;
//     no baseline from it.
//   - Weeks B–E: five posts each, all measured. The first read freezes B+C
//     (101..105 and 111..115: 108 over 10) and offers D+E next.
//   - The re-baseline (POST …/scoreboard/baseline) stores D+E (121..125 and
//     131..135: 128 over 10) as a NEW row; the old row stays; reads answer
//     the newest. The page's Reset with nothing further stores nothing.
//   - A second insert of the same two weeks (a concurrent first read, a
//     double-clicked reset) is a no-op: ON CONFLICT DO NOTHING on the
//     one-per-window index.
//   - The database refuses an UPDATE of a baseline row; an unknown KPI is
//     refused when the type is written.
func TestTheScoreboardReadsTheOfficersSentPostsOnTheAPIAndTheTool(t *testing.T) {
	w := newOutboundWorld(t, true)
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM officer_kpi_baselines WHERE officer = $1`, builtinOfficerID)
	})
	typeBody := func(kpis string) string {
		return `{"name":"Example","charter":"neutral fixture charter","policy":{"capabilities":["outbound_drafts"],"starter_prompts":` + tStartersJSON + `,"kpis":` + kpis + `}}`
	}
	if code, out := adminCall(t, w.h, "PUT", "/api/officers/types/marketing", typeBody(`["post.likes@1"]`)); code != http.StatusBadRequest || out["field"] != "kpis" {
		t.Fatalf("an unknown KPI: %d %v; want 400 naming kpis", code, out)
	}
	if code, out := adminCall(t, w.h, "PUT", "/api/officers/types/marketing", typeBody(`["post.interactions@1","post.reach@1"]`)); code != http.StatusOK {
		t.Fatalf("put the type's kpis: %d %v", code, out)
	}

	weekA := metrics.WeekStart(time.Now()).AddDate(0, 0, -49)
	sentA1, sentA2, sentA3 := weekA.Add(26*time.Hour), weekA.Add(29*time.Hour), weekA.Add(31*time.Hour)
	a1 := w.sentPostWith("Scoreboard post one.", `{"ok":true,"external_ref":"https://social.example/p/SB1/","post_id":"9001"}`)
	a2 := w.sentPostWith("Scoreboard post two.", `{"ok":true,"external_ref":"https://social.example/p/SB2/","post_id":"9002"}`)
	a3 := w.sentPostWith("Scoreboard story.", `{"ok":true,"external_ref":"https://social.example/s/SB3/"}`)
	for d, at := range map[int64]time.Time{a1: sentA1, a2: sentA2, a3: sentA3} {
		dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_reply_drafts SET finished_at = $2 WHERE id = $1`, d, at)
	}
	w.answeredRead(a1, sentA1, 41, 409)
	w.missingRead(a2, sentA2)

	if code, _, out := w.scoreboardAPI("?weeks=0"); code != http.StatusBadRequest {
		t.Fatalf("weeks=0: %d %s; want 400", code, out)
	}
	if rec := w.do("GET", "/api/officers/defs/marketing:ghost/scoreboard", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+connTestHookToken) }); rec.Code != http.StatusNotFound {
		t.Fatalf("a ghost officer: %d %s; want 404", rec.Code, rec.Body.String())
	}
	code, sb, out := w.scoreboardAPI("?weeks=8")
	if code != http.StatusOK || sb.Officer != builtinOfficerID || sb.Weeks != 8 || len(sb.KPIs) != 2 ||
		sb.KPIs[0].Metric != "post.interactions@1" || sb.KPIs[1].Metric != "post.reach@1" || len(sb.KPIs[0].Weeks) != 8 {
		t.Fatalf("the API read: %d %s", code, out)
	}
	wa := sb.KPIs[0].Weeks[0] // the current week last: week A is the first of 8
	if wa.WeekStart != weekA.Format("2006-01-02") || wa.Status != "too_few_posts" || wa.Value == nil || *wa.Value != 41 ||
		wa.N != 1 || wa.Missing != 1 || wa.Posts != 3 || wa.NotMeasurable != 1 || wa.Coverage == nil || !*wa.Coverage {
		t.Fatalf("week A of interactions: %+v; want too_few_posts, 41 over 1, 1 missing, 3 sent of which 1 not measurable, covered (%s)", wa, out)
	}
	if r := sb.KPIs[1].Weeks[0]; r.Value == nil || *r.Value != 409 {
		t.Fatalf("week A of reach: %+v; want 409", r)
	}
	if sb.KPIs[0].Baseline != nil || sb.KPIs[0].RebaselineReady {
		t.Fatalf("a baseline from week A: %s", out)
	}
	// The tool answers the same read.
	tool := w.call(officers.ToolScoreboard, `{"weeks":8}`)
	var tb scoreboardRead
	if isToolErr(tool) || json.Unmarshal([]byte(tool), &tb) != nil || len(tb.KPIs) != 2 || tb.Note == "" ||
		tb.KPIs[0].Weeks[0].Value == nil || *tb.KPIs[0].Weeks[0].Value != 41 {
		t.Fatalf("the tool's read: %s", tool)
	}

	// Weeks B–E: the first read freezes B+C and offers D+E.
	day := func(weeks int) string { return weekA.AddDate(0, 0, 7*weeks).Format("2006-01-02") }
	w.postsInWeek("b", weekA.AddDate(0, 0, 7), 5, 101)
	w.postsInWeek("c", weekA.AddDate(0, 0, 14), 5, 111)
	w.postsInWeek("d", weekA.AddDate(0, 0, 21), 5, 121)
	w.postsInWeek("e", weekA.AddDate(0, 0, 28), 5, 131)
	_, sb, out = w.scoreboardAPI("?weeks=8")
	bl := sb.KPIs[0].Baseline
	if bl == nil || bl.Value != 108 || bl.N != 10 || bl.Weeks != [2]string{day(1), day(2)} || !sb.KPIs[0].RebaselineReady || w.baselineRows() != 1 {
		t.Fatalf("the baseline after weeks B–E: %s; want 108 over 10 from B and C, a re-baseline ready, one row", out)
	}
	if _, err := w.f.pool.Exec(authz.System(w.ctx), `UPDATE officer_kpi_baselines SET value = 1 WHERE officer = $1`, builtinOfficerID); err == nil {
		t.Fatal("an UPDATE of a baseline row was accepted")
	}

	// The re-baseline: a new row from D+E; the old one stays; reads take the newest.
	rec := w.do("POST", "/api/officers/defs/"+builtinOfficerID+"/scoreboard/baseline", "", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+connTestHookToken)
	})
	var rb struct {
		KPIs []struct {
			Metric   string `json:"metric"`
			Reset    bool   `json:"reset"`
			Baseline *struct {
				Value float64   `json:"value"`
				N     int       `json:"n"`
				Weeks [2]string `json:"weeks"`
			} `json:"baseline"`
		} `json:"kpis"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &rb) != nil || len(rb.KPIs) != 2 || !rb.KPIs[0].Reset ||
		rb.KPIs[0].Baseline == nil || rb.KPIs[0].Baseline.Value != 128 || rb.KPIs[0].Baseline.Weeks != [2]string{day(3), day(4)} {
		t.Fatalf("the re-baseline: %d %s; want interactions reset to 128 from D and E", rec.Code, rec.Body.String())
	}
	if n := w.baselineRows(); n != 2 {
		t.Fatalf("%d baseline rows after the re-baseline; want the old and the new", n)
	}
	_, sb, out = w.scoreboardAPI("?weeks=8")
	if bl := sb.KPIs[0].Baseline; bl == nil || bl.Value != 128 || bl.Weeks != [2]string{day(3), day(4)} || sb.KPIs[0].RebaselineReady {
		t.Fatalf("a read after the re-baseline: %s; want the newest row (128 from D and E), nothing further", out)
	}
	// The same two weeks inserted again — a double-clicked reset, a
	// concurrent first read — store nothing.
	own := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
	again := metrics.Baseline{Metric: "post.interactions@1", Value: 1, N: 99, WeekA: weekA.AddDate(0, 0, 21), WeekB: weekA.AddDate(0, 0, 28)}
	ps := metrics.PGStore{Q: w.f.pool}
	if got, err := ps.InsertBaseline(own, 1, builtinOfficerID, again); err != nil || got.Value != 128 || w.baselineRows() != 2 {
		t.Fatalf("a second reset insert of D and E: %+v %v, %d rows; want a no-op answering the stored 128, still 2 rows", got, err, w.baselineRows())
	}
	if got, err := ps.FreezeBaseline(own, 1, builtinOfficerID, again); err != nil || got.Value != 128 || w.baselineRows() != 2 {
		t.Fatalf("a freeze over a stored baseline: %+v %v, %d rows; want a no-op, still 2 rows", got, err, w.baselineRows())
	}
	// The page's Reset with no further pair: back to the section, nothing stored.
	if rec := w.post("/officers/"+builtinOfficerID+"/progress/baseline", url.Values{}); rec.Code != http.StatusSeeOther ||
		!strings.HasSuffix(rec.Header().Get("Location"), "#officer-progress") {
		t.Fatalf("the page's Reset: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if n := w.baselineRows(); n != 2 {
		t.Fatalf("%d baseline rows after a Reset with nothing to reset to; want still 2", n)
	}
	// A changed read moves its week, never the baseline.
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_post_metrics SET counters = '{"interactions":997,"reach":907}' WHERE draft_id = $1`, a1)
	_, sb, out = w.scoreboardAPI("?weeks=8")
	if bl := sb.KPIs[0].Baseline; bl == nil || bl.Value != 128 {
		t.Fatalf("the baseline after week A's read changed: %s; want still 128", out)
	}
	if v := sb.KPIs[0].Weeks[0].Value; v == nil || *v != 997 {
		t.Fatalf("CONTROL: week A's own value did not move with its read: %s", out)
	}
}
