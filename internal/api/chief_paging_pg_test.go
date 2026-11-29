package api

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
)

// PAGING THE CHIEF'S FLEET READS (chief_paging.go), against a real Postgres.
//
// 🔴 THE MISS THIS REPRODUCES: a chief asked sessions_overview{limit:40} seven
// times in one chat and got the same ~20 sessions each time — a byte cap, a
// "10 more not shown" and no way to reach them. Here: 57 live sessions (a
// count no page size divides), pages of 20, every session exactly once.
//
// Expected lines and markers are literals typed here, never built by the code
// under test.

// pagedAnswer decodes the paging envelope of a sessions_overview or
// fleet_list answer, its sessions' ids in order.
type pagedAnswer struct {
	View                 string            `json:"view"`
	Total                int               `json:"total"`
	Truncated            string            `json:"truncated"`
	NextCursor           string            `json:"next_cursor"`
	ActiveSinceFirstPage []string          `json:"active_since_first_page"`
	Sessions             []json.RawMessage `json:"sessions"`
	ids                  []string
	lines                []string
}

func decodePaged(t *testing.T, text string) pagedAnswer {
	t.Helper()
	var p pagedAnswer
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		t.Fatalf("not a paged answer: %v\n%.2000s", err, text)
	}
	for _, raw := range p.Sessions {
		var line string
		if json.Unmarshal(raw, &line) == nil {
			p.lines = append(p.lines, line)
			p.ids = append(p.ids, strings.SplitN(line, " | ", 2)[0])
			continue
		}
		var row struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		p.ids = append(p.ids, row.ID)
	}
	return p
}

// pagedFleet is g's worker plus n more running agents, each active after the
// one before (a chat message each, its focus written), and their ids newest
// first — the order both tools page in.
func pagedFleet(t *testing.T, g *gatedFixture, n int) []string {
	t.Helper()
	sfx := strconv.FormatInt(time.Now().UnixNano(), 36)
	var ids []string
	for i := 0; i < n; i++ {
		a := g.newAgent(t, g.owner, fmt.Sprintf("pg%02d-%s", i, sfx), "", fmt.Sprintf("pg%02d-tok-%s", i, sfx))
		g.setFocus(t, focus.AgentSubject(a.ID), fmt.Sprintf("Working on step %02d of the migration", i), "")
		g.chat(t, a, agents.ChatMessage{Role: "user", Content: fmt.Sprintf("please do step %02d", i)},
			agents.ChatMessage{Role: "assistant", Content: fmt.Sprintf("Step %02d is under way.", i)})
		ids = append([]string{"agent:" + strconv.FormatInt(a.ID, 10)}, ids...)
	}
	return ids
}

// pageAll follows tool's cursor from args to the end: every page's answer.
func pageAll(t *testing.T, g *gatedFixture, tool, args string) []pagedAnswer {
	t.Helper()
	var pages []pagedAnswer
	cursor := ""
	for {
		a := args
		if cursor != "" {
			a = strings.TrimSuffix(args, "}") + `,"cursor":"` + cursor + `"}`
		}
		text := g.srv.AgentToolDispatch(g.asOwner, g.chief)(tool, a)
		if isToolErr(text) {
			t.Fatalf("%s %s: %s", tool, a, text)
		}
		p := decodePaged(t, text)
		pages = append(pages, p)
		if p.NextCursor == "" {
			return pages
		}
		if len(pages) > 10 {
			t.Fatalf("%s: the cursor never ran out", tool)
		}
		cursor = p.NextCursor
	}
}

// markerFor is the literal truncation line a cut page must carry.
func markerFor(left, from, to, total int, cursor string) string {
	return fmt.Sprintf("%d more session(s) not shown (this page shows %d-%d of %d): call again with cursor %q for the next page; "+
		"the same call without it returns this page again", left, from, to, total, cursor)
}

// checkPages: the pages hold exactly want, in order, each once, in pages of
// sizes, each saying the total, each cut saying so with its cursor.
func checkPages(t *testing.T, what string, pages []pagedAnswer, want []string, sizes []int) {
	t.Helper()
	var got []string
	from := 1
	for i, p := range pages {
		if p.Total != len(want) {
			t.Errorf("%s page %d: total %d; want %d", what, i+1, p.Total, len(want))
		}
		if i < len(sizes) && len(p.ids) != sizes[i] {
			t.Errorf("%s page %d: %d sessions; want %d", what, i+1, len(p.ids), sizes[i])
		}
		to := from + len(p.ids) - 1
		if i < len(pages)-1 {
			if p.Truncated != markerFor(len(want)-to, from, to, len(want), p.NextCursor) {
				t.Errorf("%s page %d: truncated %q", what, i+1, p.Truncated)
			}
		} else if p.Truncated != "" || p.NextCursor != "" {
			t.Errorf("%s: the last page still says it is cut: %q %q", what, p.Truncated, p.NextCursor)
		}
		got = append(got, p.ids...)
		from = to + 1
	}
	if len(pages) != len(sizes) {
		t.Errorf("%s: %d pages; want %d", what, len(pages), len(sizes))
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s: the pages hold\n%v\nwant (each once, newest-active first)\n%v", what, got, want)
	}
}

// 🔴 TestSessionsOverviewPagesEverySessionExactlyOnce: 57 live sessions, pages
// of 20, in both views: 20, 20, 17, every session once, newest-active first,
// total 57 on every page, every cut with its cursor. Red on the code before
// paging: the cursor was ignored and no answer carried one.
func TestSessionsOverviewPagesEverySessionExactlyOnce(t *testing.T) {
	g := newGatedFixture(t)
	want := append(pagedFleet(t, g, 56), "agent:"+strconv.FormatInt(g.worker.ID, 10))
	for _, view := range []string{"full", "compact"} {
		pages := pageAll(t, g, "sessions_overview", `{"limit":20,"view":"`+view+`"}`)
		checkPages(t, "sessions_overview "+view, pages, want, []int{20, 20, 17})
		for _, p := range pages {
			if p.View != view {
				t.Errorf("view %q; want %q", p.View, view)
			}
		}
	}
	// The limit is honoured past the old ~20: 40 compact lines on one page.
	if p := decodePaged(t, g.srv.AgentToolDispatch(g.asOwner, g.chief)("sessions_overview", `{"limit":40,"view":"compact"}`)); len(p.ids) != 40 ||
		p.Truncated != markerFor(17, 1, 40, 57, p.NextCursor) {
		t.Errorf("limit 40 compact: %d sessions, truncated %q", len(p.ids), p.Truncated)
	}
	if p := decodePaged(t, g.srv.AgentToolDispatch(g.asOwner, g.chief)("sessions_overview", `{"limit":40,"view":"full"}`)); len(p.ids) != 40 {
		t.Errorf("limit 40 full: %d sessions; want 40 (short transcripts fit the cap)", len(p.ids))
	}
	// With no arguments a list this long is compact, 50 a page.
	p := decodePaged(t, g.srv.AgentToolDispatch(g.asOwner, g.chief)("sessions_overview", `{}`))
	if p.View != "compact" || len(p.ids) != 50 || p.Truncated != markerFor(7, 1, 50, 57, p.NextCursor) {
		t.Errorf("default: view %q, %d sessions, truncated %q", p.View, len(p.ids), p.Truncated)
	}
	// A compact line, whole: the newest session, active just now, its focus.
	newest := want[0]
	if len(p.lines) == 0 {
		t.Fatalf("the default answer has no compact lines")
	}
	if p.lines[0] != newest+" | "+strings.SplitN(p.lines[0], " | ", 3)[1]+" | running | active now | focus: Working on step 55 of the migration" {
		t.Errorf("compact line %q", p.lines[0])
	}
}

// TestFleetListPagesEverySessionExactlyOnce: the same for fleet_list — 55
// agents, the worker and the chief are 57 rows.
func TestFleetListPagesEverySessionExactlyOnce(t *testing.T) {
	g := newGatedFixture(t)
	want := append(pagedFleet(t, g, 55), "agent:"+strconv.FormatInt(g.worker.ID, 10), "agent:"+strconv.FormatInt(g.chief.ID, 10))
	// The oldest agent writes a focus now: newest-active, though created
	// first — so the pages' order is activity, not the agent list's.
	oldest := want[54]
	id, _ := strconv.ParseInt(strings.TrimPrefix(oldest, "agent:"), 10, 64)
	g.setFocus(t, focus.AgentSubject(id), "Back on the first step", "")
	want = append([]string{oldest}, append(append([]string{}, want[:54]...), want[55:]...)...)
	// The worker and the chief have no focus, so their activity is their
	// creation: before every other agent's, the chief's first.
	for _, view := range []string{"full", "compact"} {
		pages := pageAll(t, g, "fleet_list", `{"limit":20,"view":"`+view+`"}`)
		checkPages(t, "fleet_list "+view, pages, want, []int{20, 20, 17})
	}
	p := decodePaged(t, g.srv.AgentToolDispatch(g.asOwner, g.chief)("fleet_list", `{}`))
	if p.View != "compact" || len(p.ids) != 50 || p.Total != 57 {
		t.Errorf("default: view %q, %d of %d", p.View, len(p.ids), p.Total)
	}
}

// 🔴 TestASessionActiveWhilePagingIsNamedNotLost: a session on a later page
// that becomes active moves ahead of the cursor, where no page lists it; the
// next page names it in active_since_first_page, so the pages plus that list
// still cover every session.
func TestASessionActiveWhilePagingIsNamedNotLost(t *testing.T) {
	g := newGatedFixture(t)
	want := append(pagedFleet(t, g, 24), "agent:"+strconv.FormatInt(g.worker.ID, 10))
	first := decodePaged(t, g.srv.AgentToolDispatch(g.asOwner, g.chief)("sessions_overview", `{"limit":10,"view":"compact"}`))
	// The worker is the oldest: on no page yet. It speaks now.
	g.chat(t, g.worker, agents.ChatMessage{Role: "user", Content: "one more thing"})
	seen := map[string]bool{}
	for _, id := range first.ids {
		seen[id] = true
	}
	cursor, moved := first.NextCursor, []string{}
	for pages := 0; cursor != ""; pages++ {
		if pages > 10 {
			t.Fatal("the cursor never ran out")
		}
		p := decodePaged(t, g.srv.AgentToolDispatch(g.asOwner, g.chief)("sessions_overview", `{"limit":10,"view":"compact","cursor":"`+cursor+`"}`))
		for _, id := range p.ids {
			seen[id] = true
		}
		moved = append(moved, p.ActiveSinceFirstPage...)
		cursor = p.NextCursor
	}
	worker := "agent:" + strconv.FormatInt(g.worker.ID, 10)
	if seen[worker] {
		t.Fatalf("fixture: a page listed the worker after it moved ahead; the case is not reproduced")
	}
	if len(moved) == 0 || moved[0] != worker {
		t.Fatalf("active_since_first_page %v; want the worker named", moved)
	}
	for _, id := range moved {
		seen[id] = true
	}
	if len(seen) != len(want) {
		t.Fatalf("pages plus moved cover %d of %d", len(seen), len(want))
	}
}

// 🔴 TestAContinuedPageKeepsTheFirstPagesView: the default view depends on the
// list's size (full up to 20, compact past it), but a cursor carries the view
// its first page resolved — so a list that crosses 20 between pages does not
// switch views mid-paging, either way, on either tool.
func TestAContinuedPageKeepsTheFirstPagesView(t *testing.T) {
	g := newGatedFixture(t)
	ids := pagedFleet(t, g, 20) // + the worker: 21 live, compact by default
	call := func(tool, args string) pagedAnswer {
		return decodePaged(t, g.srv.AgentToolDispatch(g.asOwner, g.chief)(tool, args))
	}
	first := call("sessions_overview", `{"limit":5}`)
	if first.View != "compact" || first.Total != 21 || first.NextCursor == "" {
		t.Fatalf("fixture: first page view %q of %d", first.View, first.Total)
	}
	// Down to 20: a fresh call would be full now.
	id, _ := strconv.ParseInt(strings.TrimPrefix(ids[0], "agent:"), 10, 64)
	if err := g.srv.ext.Agents.UpdateStatus(g.asOwner, id, agents.StatusStopped, "", ""); err != nil {
		t.Fatal(err)
	}
	if fresh := call("sessions_overview", `{"limit":5}`); fresh.View != "full" || fresh.Total != 20 {
		t.Fatalf("control: a fresh call at 20 is %q of %d; want full", fresh.View, fresh.Total)
	}
	if next := call("sessions_overview", `{"limit":5,"cursor":"`+first.NextCursor+`"}`); next.View != "compact" || len(next.lines) != 5 {
		t.Errorf("the continued page is %q with %d lines; want the first page's compact", next.View, len(next.lines))
	}
	// The other way, on fleet_list (which lists stopped agents too, so the
	// stop above does not shrink it): a fresh fixture at exactly 20 rows,
	// then one more.
	g2 := newGatedFixture(t)
	pagedFleet(t, g2, 18) // + the worker and the chief: 20 rows, full by default
	call2 := func(args string) pagedAnswer {
		return decodePaged(t, g2.srv.AgentToolDispatch(g2.asOwner, g2.chief)("fleet_list", args))
	}
	f1 := call2(`{"limit":5}`)
	if f1.View != "full" || f1.Total != 20 || f1.NextCursor == "" {
		t.Fatalf("fixture: fleet_list first page %q of %d", f1.View, f1.Total)
	}
	pagedFleet(t, g2, 1) // 21 rows: a fresh call would be compact
	if fresh := call2(`{"limit":5}`); fresh.View != "compact" || fresh.Total != 21 {
		t.Fatalf("control: a fresh fleet_list at 21 is %q of %d; want compact", fresh.View, fresh.Total)
	}
	if next := call2(`{"limit":5,"cursor":"` + f1.NextCursor + `"}`); next.View != "full" || len(next.lines) != 0 || len(next.ids) != 5 {
		t.Errorf("the continued fleet_list page is %q (%d lines, %d rows); want the first page's full rows", next.View, len(next.lines), len(next.ids))
	}
}

// TestAPagedToolRefusesACursorItDidNotWrite: a made-up cursor, and another
// tool's, are refused with the same words; a bad view is refused.
func TestAPagedToolRefusesACursorItDidNotWrite(t *testing.T) {
	g := newGatedFixture(t)
	pagedFleet(t, g, 3)
	const bad = "cursor is not one this tool returned: leave it out for the first page, or pass next_cursor exactly as the last answer gave it"
	fl := decodePaged(t, g.srv.AgentToolDispatch(g.asOwner, g.chief)("fleet_list", `{"limit":1}`))
	if fl.NextCursor == "" {
		t.Fatal("fixture: fleet_list gave no cursor")
	}
	for _, tc := range []struct{ tool, args, want string }{
		{"sessions_overview", `{"cursor":"not-a-cursor"}`, bad},
		{"sessions_overview", `{"cursor":"` + fl.NextCursor + `"}`, bad},
		{"fleet_list", `{"cursor":"bm9wZQ"}`, bad},
		{"sessions_overview", `{"view":"tiny"}`, "view is compact or full"},
		{"fleet_list", `{"view":"tiny"}`, "view is compact or full"},
	} {
		if got := g.srv.AgentToolDispatch(g.asOwner, g.chief)(tc.tool, tc.args); got != toolErr("%s", tc.want) {
			t.Errorf("%s %s: %s", tc.tool, tc.args, got)
		}
	}
	// Control: its own cursor is taken.
	if got := g.srv.AgentToolDispatch(g.asOwner, g.chief)("fleet_list", `{"limit":1,"cursor":"`+fl.NextCursor+`"}`); isToolErr(got) {
		t.Fatalf("its own cursor refused: %s", got)
	}
}

// 🔴 TestTheOfficerReadIsADigestByDefault: with no section the read is the
// digest — counts, schedules in words, five one-line outcomes, its charter's
// summary — and none of the parts' bodies; section all is the old full
// answer, its open items capped with the count left out; section charter is
// the full charter.
func TestTheOfficerReadIsADigestByDefault(t *testing.T) {
	r := newChiefRig(t)
	sys := authz.System(r.f.ctx)
	if _, err := r.f.pool.Exec(sys, `UPDATE officer_types SET charter_summary = 'It scans the queue and never posts.',
		charter_summary_version = charter_version WHERE owner_id = 1 AND key = (SELECT type_key FROM officer_defs WHERE owner_id = 1 AND officer = $1)`, declID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if _, err := r.f.pool.Exec(sys, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status) VALUES (1, $1, 'launch', $2, 'open')`,
			declID, fmt.Sprintf("open-%02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 7; i++ {
		if _, err := r.f.pool.Exec(sys, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, outcome, summary)
			VALUES (1, $1, 'launch', $2, 'done', 'done', $3)`, declID, fmt.Sprintf("done-%02d", i), fmt.Sprintf("Scanned batch %02d. %s", i, strings.Repeat("z", 300))); err != nil {
			t.Fatal(err)
		}
	}
	if out := chiefCall(r.s, 1, authz.ViaAgent, chiefOf(1), chiefOfficerScheduleTool, `{"officer":"`+declID+`","action":"put","cron":"0 9 * * 1"}`); isToolErr(out) {
		t.Fatalf("schedule: %s", out)
	}
	read := func(args string) (string, map[string]any) {
		out := chiefCall(r.s, 1, authz.ViaAgent, chiefOf(1), chiefOfficerReadTool, args)
		var m map[string]any
		if isToolErr(out) || json.Unmarshal([]byte(out), &m) != nil {
			t.Fatalf("read %s: %s", args, out)
		}
		return out, m
	}
	digestText, d := read(`{"officer":"` + declID + `"}`)
	if d["view"] != "digest" || d["open_items"] != float64(40) {
		t.Errorf("digest: view %v, open_items %v", d["view"], d["open_items"])
	}
	for _, part := range []string{"items", "outcomes", "chat", "asks", "drafts", "refusals"} {
		if _, ok := d[part]; ok {
			t.Errorf("the digest carries the part %q", part)
		}
	}
	if w, _ := d["waiting_on_owner"].(map[string]any); w == nil || w["asks"] != float64(0) || w["drafts"] != float64(0) {
		t.Errorf("waiting_on_owner %v", d["waiting_on_owner"])
	}
	scheds, _ := d["schedules"].([]any)
	if len(scheds) != 1 || !strings.HasPrefix(fmt.Sprint(scheds[0]), "pass: Mondays at 09:00 UTC, next ") {
		t.Errorf("schedules %v", d["schedules"])
	}
	if s, _ := d["what_it_does"].(string); !strings.Contains(s, "It scans the queue and never posts.") || !strings.Contains(s, chiefFenceMarker) {
		t.Errorf("what_it_does %q; want the summary, fenced", s)
	}
	if _, ok := d["what_it_does_note"]; ok {
		t.Errorf("a current summary is marked as an earlier version's")
	}
	rec, _ := d["recent_outcomes"].(string)
	if n := strings.Count(rec, ": done — Scanned batch "); n != 5 || strings.Contains(rec, strings.Repeat("z", 200)) {
		t.Errorf("recent_outcomes: %d lines (want 5), each cut:\n%s", n, rec)
	}
	allText, all := read(`{"officer":"` + declID + `","section":"all"}`)
	items, _ := all["items"].([]any)
	outcomes, _ := all["outcomes"].([]any)
	if len(items) != 30 || all["items_more"] != "10 more open item(s) not shown (the newest 30 are): its page lists them all" || len(outcomes) != 7 {
		t.Errorf("section all: %d items, items_more %v, %d outcomes", len(items), all["items_more"], len(outcomes))
	}
	for _, part := range []string{"status", "asks", "drafts", "refusals", "budget", "schedules"} {
		if _, ok := all[part]; !ok {
			t.Errorf("section all lacks %q", part)
		}
	}
	if _, c := read(`{"officer":"` + declID + `","section":"charter"}`); !strings.Contains(fmt.Sprint(c["charter"]), "Scan the queue; never post.") {
		t.Errorf("section charter: %v", c)
	}
	if one := chiefCall(r.s, 1, authz.ViaAgent, chiefOf(1), chiefOfficerReadTool, `{"officer":"`+declID+`","section":"everything"}`); !isToolErr(one) {
		t.Errorf("an unknown section was read: %s", one)
	}
	t.Logf("chief_officer_read bytes: digest %d, section all %d", len(digestText), len(allText))
	if len(digestText)*2 > len(allText) {
		t.Errorf("the digest (%d B) is not under half the full read (%d B)", len(digestText), len(allText))
	}
}
