package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ownersOfficerPage is the officer's page as its owner's browser reads it.
func ownersOfficerPage(t *testing.T, srv *Server) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/officers/"+builtinOfficerID, nil)
	req.Host = "muster.test"
	req.Header.Set("Cookie", sessionCookieFor(srv))
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("the officer's page: %d %.400s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// TestTheOwnerClosesAnItemHandedBackToThem: through the admin route `muster
// officer item resolve` calls, an item its officer escalated is closed by its
// owner — done, their reason heading its record with the officer's report
// under it, its open question withdrawn, never re-opened by a later sweep. No
// reason, or outcome escalated, is a 400 that changes nothing. So does one
// whose question was never sent (escalated on a trial run). A finished item
// stays 410, and one an instance holds stays 409, untouched.
// 🔴 RED at main: every close of an escalated item answered 410 gone.
func TestTheOwnerClosesAnItemHandedBackToThem(t *testing.T) {
	f := newConnFixture(t)
	srv, store := builtinOfficerServer(t, f, `[{"id":"`+builtinOfficerID+`","backend":"builtin"}]`, &bytes.Buffer{})
	defineBuiltin(t, store, "live")
	ctx := dbtest.AsOperator(context.Background())
	a := startPoolInstance(t, f, srv, builtinOfficerID, "", 1, "fixture-close-handed-back-token")
	briefInstance(t, srv, a)
	claim := func(subject string) int64 {
		t.Helper()
		id, _, err := store.Enqueue(ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "release.post", SubjectKey: subject}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if out := srv.dispatchAgentTool(ctx, a, officers.ToolClaim, `{}`); isToolErr(out) {
			t.Fatalf("claim: %s", out)
		}
		return id
	}
	escalate := func(subject string) int64 {
		t.Helper()
		id := claim(subject)
		if out := srv.dispatchAgentTool(ctx, a, officers.ToolComplete, `{"item_id":"`+strconv.FormatInt(id, 10)+`","headline":"Finished the item","outcome":"escalated",`+
			`"checked":"Read both drafts","did":"Wrote a warm one","proposes":"Post it on Friday","needs_you":"A photo of the menu",`+
			`"summary":"two tones fit","kind":"decision","decision":"Post it warm, or keep it held?","why_now":"Both tones fit the venue.",`+
			`"options":[{"label":"Post it warm","effect":"It posts today."},{"label":"Keep it held","effect":"Nothing posts."}],"recommend":"Post it warm",`+
			`"recommend_why":"The venue is friendly.","on_expiry":"Keep it held","if_no_answer":"Nothing posts."}`); isToolErr(out) {
			t.Fatalf("complete: %s", out)
		}
		if st := lapseItemStatus(t, f, id); st != officers.StatusEscalated {
			t.Fatalf("%s is %s after its officer escalated it", subject, st)
		}
		return id
	}
	h := srv.Handler()
	resolve := func(id int64, body string) (int, map[string]any) {
		t.Helper()
		return adminCall(t, h, http.MethodPost, "/api/officers/defs/"+builtinOfficerID+"/items/"+strconv.FormatInt(id, 10)+"/resolve", body)
	}
	record := func(id int64) (status, outcome, summary string) {
		t.Helper()
		if err := f.pool.QueryRow(ctx, `SELECT status, coalesce(outcome, ''), coalesce(summary, '') FROM officer_items WHERE id = $1`, id).Scan(&status, &outcome, &summary); err != nil {
			t.Fatal(err)
		}
		return status, outcome, summary
	}

	first, other := escalate("handed-back-1"), escalate("handed-back-2")
	srv.SweepOfficerAttention(context.Background())
	if n := len(officerAsks(t, srv)); n != 2 {
		t.Fatalf("%d questions raised, want 2", n)
	}
	for _, body := range []string{`{"outcome":"no_action"}`, `{"outcome":"no_action","summary":"  "}`, `{"outcome":"escalated","summary":"mine"}`,
		`{"outcome":"done","summary":"` + strings.Repeat("x", 2001) + `"}`} {
		if code, out := resolve(first, body); code != http.StatusBadRequest {
			t.Fatalf("%.60s: %d %v, want 400", body, code, out)
		}
	}
	if st, _, sum := record(first); st != officers.StatusEscalated || sum != "two tones fit" || len(officerAsks(t, srv)) != 2 {
		t.Fatalf("a refused close changed the item: %s %q", st, sum)
	}
	if code, out := resolve(first, `{"outcome":"no_action","summary":"Settled by hand last week."}`); code != http.StatusOK {
		t.Fatalf("close: %d %v, want 200", code, out)
	}
	closed := "Closed by its owner on " + time.Now().UTC().Format("January 2, 2006") + ": Settled by hand last week.\n\ntwo tones fit"
	if st, outcome, sum := record(first); st != officers.StatusDone || outcome != "no_action" || sum != closed {
		t.Fatalf("closed item: %s %s %q, want done no_action %q", st, outcome, sum, closed)
	}
	// 🔴 Its row says who closed it and why, and its detail still draws every
	// section its officer wrote.
	page := ownersOfficerPage(t, srv)
	i := strings.Index(page, `data-timeline-item="`+strconv.FormatInt(first, 10)+`"`)
	if i < 0 {
		t.Fatal("the closed item is not in the officer's activity")
	}
	row := page[i:]
	if j := strings.Index(row, `data-timeline-item="`+strconv.FormatInt(other, 10)+`"`); j > 0 {
		row = row[:j]
	}
	for _, want := range []string{"Settled by hand last week.</span>", `data-timeline-section="needs_you"`, ">A photo of the menu</p>", ">Post it on Friday</p>",
		">Wrote a warm one</p>", ">Read both drafts</p>"} {
		if !strings.Contains(row, want) {
			t.Errorf("the closed item's row lacks %q:\n%.3000s", want, row)
		}
	}
	asks := officerAsks(t, srv)
	if len(asks) != 1 {
		t.Fatalf("%d questions open after the close, want the other item's alone", len(asks))
	}
	srv.SweepOfficerAttention(context.Background())
	if st, _, sum := record(first); st != officers.StatusDone || sum != closed {
		t.Fatalf("a later sweep changed the closed item: %s %q", st, sum)
	}
	if st, _, _ := record(other); st != officers.StatusEscalated {
		t.Fatalf("the other item is %s, want still escalated", st)
	}
	if code, _ := resolve(first, `{"outcome":"no_action","summary":"again"}`); code != http.StatusGone {
		t.Fatalf("closing a finished item: %d, want 410", code)
	}

	held := claim("held")
	if code, _ := resolve(held, `{"outcome":"no_action","summary":"not yet"}`); code != http.StatusConflict {
		t.Fatalf("closing an item an instance holds: %d, want 409", code)
	}
	if st, _, sum := record(held); st != officers.StatusClaimed || sum != "" {
		t.Fatalf("the held item: %s %q, want it untouched", st, sum)
	}
	if out := srv.dispatchAgentTool(ctx, a, officers.ToolComplete, `{"item_id":"`+strconv.FormatInt(held, 10)+`","headline":"Done","outcome":"done","summary":"ok"}`); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}

	if err := store.PutDef(ctx, 1, builtin.Def{Officer: builtinOfficerID, Enabled: true, Mode: "shadow"}); err != nil {
		t.Fatal(err)
	}
	never := escalate("never-sent")
	if code, out := resolve(never, `{"outcome":"done","summary":"Old."}`); code != http.StatusOK {
		t.Fatalf("close one never sent: %d %v, want 200", code, out)
	}
	if st, outcome, _ := record(never); st != officers.StatusDone || outcome != "done" {
		t.Fatalf("one never sent: %s %s, want done done", st, outcome)
	}
}
