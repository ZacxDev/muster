package api

import (
	"encoding/json"
	"net/http"
	"strconv"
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
		Weeks []struct {
			WeekStart string   `json:"week_start"`
			Status    string   `json:"status"`
			Value     *float64 `json:"value"`
			N         int      `json:"n"`
			Missing   int      `json:"missing"`
			Posts     int      `json:"posts"`
			Coverage  *bool    `json:"coverage"`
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

// TestTheScoreboardReadsTheOfficersSentPostsOnTheAPIAndTheTool is the SEAM:
// real sent posts (filed, checked, approved, collected and reported by the
// bound plugin), answered 7d reads, an officer type declaring two KPIs —
// read through GET …/scoreboard and officer_scoreboard alike. Week A: two
// posts, one measured (interactions 41, reach 409), one missing → too few
// posts, coverage true. No baseline from one week; a post in week B
// (interactions 53) freezes it at their mean (47 over 2); after week B's
// read changes, the baseline does not, and the database refuses an UPDATE
// of it. An unknown KPI is refused when the type is written.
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

	weekA := metrics.WeekStart(time.Now()).AddDate(0, 0, -28)
	sentA1, sentA2, sentB := weekA.Add(26*time.Hour), weekA.Add(29*time.Hour), weekA.AddDate(0, 0, 8)
	a1 := w.sentPostWith("Scoreboard post one.", `{"ok":true,"external_ref":"https://social.example/p/SB1/","post_id":"9001"}`)
	a2 := w.sentPostWith("Scoreboard post two.", `{"ok":true,"external_ref":"https://social.example/p/SB2/","post_id":"9002"}`)
	for d, at := range map[int64]time.Time{a1: sentA1, a2: sentA2} {
		dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_reply_drafts SET finished_at = $2 WHERE id = $1`, d, at)
	}
	w.answeredRead(a1, sentA1, 41, 409)

	if code, _, out := w.scoreboardAPI("?weeks=0"); code != http.StatusBadRequest {
		t.Fatalf("weeks=0: %d %s; want 400", code, out)
	}
	if rec := w.do("GET", "/api/officers/defs/marketing:ghost/scoreboard", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+connTestHookToken) }); rec.Code != http.StatusNotFound {
		t.Fatalf("a ghost officer: %d %s; want 404", rec.Code, rec.Body.String())
	}
	code, sb, out := w.scoreboardAPI("?weeks=6")
	if code != http.StatusOK || sb.Officer != builtinOfficerID || sb.Weeks != 6 || len(sb.KPIs) != 2 ||
		sb.KPIs[0].Metric != "post.interactions@1" || sb.KPIs[1].Metric != "post.reach@1" || len(sb.KPIs[0].Weeks) != 6 {
		t.Fatalf("the API read: %d %s", code, out)
	}
	wa := sb.KPIs[0].Weeks[1] // the current week last: week A is the 2nd of 6
	if wa.WeekStart != weekA.Format("2006-01-02") || wa.Status != "too_few_posts" || wa.Value == nil || *wa.Value != 41 ||
		wa.N != 1 || wa.Missing != 1 || wa.Posts != 2 || wa.Coverage == nil || !*wa.Coverage {
		t.Fatalf("week A of interactions: %+v; want too_few_posts, 41 over 1, 1 missing, 2 posts, covered (%s)", wa, out)
	}
	if r := sb.KPIs[1].Weeks[1]; r.Value == nil || *r.Value != 409 {
		t.Fatalf("week A of reach: %+v; want 409", r)
	}
	if sb.KPIs[0].Baseline != nil {
		t.Fatalf("a baseline from one week: %+v", sb.KPIs[0].Baseline)
	}
	// The tool answers the same read.
	tool := w.call(officers.ToolScoreboard, `{"weeks":6}`)
	var tb scoreboardRead
	if isToolErr(tool) || json.Unmarshal([]byte(tool), &tb) != nil || len(tb.KPIs) != 2 || tb.Note == "" ||
		tb.KPIs[0].Weeks[1].Value == nil || *tb.KPIs[0].Weeks[1].Value != 41 {
		t.Fatalf("the tool's read: %s", tool)
	}

	// Week B: one measured post freezes the baseline.
	b1 := w.sentPostWith("Scoreboard post three.", `{"ok":true,"external_ref":"https://social.example/p/SB3/","post_id":"9003"}`)
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_reply_drafts SET finished_at = $2 WHERE id = $1`, b1, sentB)
	w.answeredRead(b1, sentB, 53, 503)
	_, sb, out = w.scoreboardAPI("?weeks=6")
	bl := sb.KPIs[0].Baseline
	if bl == nil || bl.Value != 47 || bl.N != 2 || bl.Weeks != [2]string{weekA.Format("2006-01-02"), weekA.AddDate(0, 0, 7).Format("2006-01-02")} {
		t.Fatalf("the baseline after week B: %s; want 47 over 2 from weeks A and B", out)
	}
	if _, err := w.f.pool.Exec(authz.System(w.ctx), `UPDATE officer_kpi_baselines SET value = 1 WHERE officer = $1`, builtinOfficerID); err == nil {
		t.Fatal("an UPDATE of a frozen baseline was accepted")
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_post_metrics SET counters = '{"interactions":97,"reach":907}' WHERE draft_id = $1`, b1)
	_, sb, out = w.scoreboardAPI("?weeks=6")
	if bl := sb.KPIs[0].Baseline; bl == nil || bl.Value != 47 || bl.N != 2 {
		t.Fatalf("the baseline after week B's read changed: %s; want still 47 over 2", out)
	}
	if v := sb.KPIs[0].Weeks[2].Value; v == nil || *v != 97 {
		t.Fatalf("CONTROL: week B's own value did not move with its read: %s", out)
	}
}
