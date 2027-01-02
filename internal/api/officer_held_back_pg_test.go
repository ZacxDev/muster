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

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestATrialRunSaysWhatItHoldsBackAndItExpires: an officer on a trial run
// escalates through its own tool; its owner's page says "1 problem held back"
// and nobody is asked. The sweep leaves it at 13 days and closes it at 15,
// asking nobody, and the page then says nothing. Switched to live with
// another one held back, the page says nothing of it and the sweep leaves it
// for ever.
// RED at main: the page said nothing, and the item stayed escalated.
func TestATrialRunSaysWhatItHoldsBackAndItExpires(t *testing.T) {
	f := newConnFixture(t)
	srv, store := builtinOfficerServer(t, f, `[{"id":"`+builtinOfficerID+`","backend":"builtin"}]`, &bytes.Buffer{})
	defineBuiltin(t, store, "shadow")
	clock := time.Now()
	srv.officerRT.now = func() time.Time { return clock }
	ctx := dbtest.AsOperator(context.Background())
	a := startPoolInstance(t, f, srv, builtinOfficerID, "", 1, "fixture-held-back-token")
	briefInstance(t, srv, a)
	escalate := func(subject string) int64 {
		t.Helper()
		id, _, err := store.Enqueue(ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "release.post", SubjectKey: subject}, clock)
		if err != nil {
			t.Fatal(err)
		}
		if out := srv.dispatchAgentTool(ctx, a, officers.ToolClaim, `{}`); isToolErr(out) {
			t.Fatalf("claim: %s", out)
		}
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
	page := func() string {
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
	quiet := func(when string) {
		t.Helper()
		srv.SweepOfficerAttention(context.Background())
		if got := officerAsks(t, srv); len(got) != 0 {
			t.Fatalf("%s: %d asks raised by a trial run, want none", when, len(got))
		}
	}

	first := escalate("held-1")
	quiet("held back")
	if p := page(); !strings.Contains(p, ">1 problem held back</span>") {
		t.Fatalf("the page does not say what it holds back:\n%s", visibleText(p))
	}
	clock = clock.Add(13 * 24 * time.Hour)
	quiet("at 13 days")
	if st := lapseItemStatus(t, f, first); st != officers.StatusEscalated {
		t.Fatalf("at 13 days the item is %s, want still escalated", st)
	}
	clock = clock.Add(2 * 24 * time.Hour)
	quiet("at 15 days")
	if st := lapseItemStatus(t, f, first); st != officers.StatusDone {
		t.Fatalf("at 15 days the item is %s, want done", st)
	}
	if p := page(); strings.Contains(p, "held back") {
		t.Fatal("the page still says it holds something back after it expired")
	}
	// 🔴 The item's row still draws the officer's headline and every section,
	// and says why it ended instead of asking for what it needed.
	row := page()
	i := strings.Index(row, `data-timeline-item="`+strconv.FormatInt(first, 10)+`"`)
	if i < 0 {
		t.Fatal("the expired item is not in its activity")
	}
	row = row[i:]
	if top := strings.Join(strings.Fields(visibleText(row)), " "); !strings.Contains(top, "Finished the item Expired after 14 days: this officer was on a trial run") {
		t.Errorf("the expired item's row does not say why it ended: %.400s", top)
	}
	for _, want := range []string{`data-timeline-section="needs_you"`, ">A photo of the menu</p>", `data-timeline-section="proposes"`, ">Post it on Friday</p>",
		`data-timeline-section="did"`, ">Wrote a warm one</p>", `data-timeline-section="checked"`, ">Read both drafts</p>", "two tones fit</p>"} {
		if !strings.Contains(row, want) {
			t.Errorf("the expired item's detail lacks %q:\n%.3000s", want, row)
		}
	}

	second := escalate("held-2")
	if err := store.PutDef(authz.System(context.Background()), 1, builtin.Def{Officer: builtinOfficerID, Enabled: true, Mode: "live"}); err != nil {
		t.Fatal(err)
	}
	if p := page(); strings.Contains(p, "held back") {
		t.Fatal("a live officer's page says it holds something back")
	}
	clock = clock.Add(60 * 24 * time.Hour)
	quiet("live, 60 days on")
	if st := lapseItemStatus(t, f, second); st != officers.StatusEscalated {
		t.Fatalf("a live officer's item is %s after 60 days, want still escalated", st)
	}
}

// TestHeldBackLineCounts: the line's words for none, one and many.
func TestHeldBackLineCounts(t *testing.T) {
	for n, want := range map[int]string{
		0:  "",
		1:  "1 problem held back while it is on a trial run: you were not asked about it. It is closed after 14 days.",
		52: "52 problems held back while it is on a trial run: you were not asked about them. Each is closed after 14 days.",
	} {
		if got := strings.Join(strings.Fields(visibleText(heldBackHTML(n))), " "); got != want {
			t.Errorf("%d held back reads %q, want %q", n, got, want)
		}
	}
}
