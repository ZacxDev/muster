package api

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// THE OFFICER'S FULL VIEW (operator: "a full view of what the officer does
// and how it works"), through the real server and the real built-in store:
// the head's title and charter summary, How it runs (each schedule in words,
// what else woke it) and the Recent activity feed (its sources merged, a
// page at a time, filtered by kind).

// fakeCharterSum is the charter summary's model: "In short (<n>): <the
// charter's last word>" — no constant the code writes, different per call —
// and, with noKey, an owner with no key.
type fakeCharterSum struct {
	mu    sync.Mutex
	calls []string
	noKey bool
}

func (f *fakeCharterSum) SummarizeCharter(_ context.Context, _ int64, charter string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, charter)
	words := strings.Fields(charter)
	return "In short (" + strconv.Itoa(len(f.calls)) + "): it minds " + strings.TrimSuffix(words[len(words)-1], ".") + ".", nil
}

func (f *fakeCharterSum) CanSummarize(context.Context, int64) error {
	if f.noKey {
		return focus.ErrNoKey
	}
	return nil
}

// headOf is the page's head (through its Instructions block): it ends where
// the Budget card starts.
func headOf(page string) string { return section(page, "officer-head", `id="officer-budget"`) }

// TestTheHeadShowsItsTitleAndItsCharterSummary: before a pass the head says
// the summary is being written; after one, it shows the model's summary of
// the CURRENT charter under the officer's title; a Save of a new charter
// kicks the loop (no model call in the request) and the head says it is
// updating while showing the old one, until the next pass writes the new.
// With no key for the owner, or no summarizer at all, the head says nothing
// of a summary.
//
// 🔴 RED at origin/main: no #officer-summary, no kick.
func TestTheHeadShowsItsTitleAndItsCharterSummary(t *testing.T) {
	r := rdRig(t)
	fake := &fakeCharterSum{}
	r.s.ext.CharterSummarizer = fake
	get := func() string { return r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String() }

	head := headOf(get())
	if !strings.Contains(head, `data-charter-summary="pending">Summary is being written…</p>`) {
		t.Fatalf("before any pass the head does not say the summary is being written:\n%s", visibleText(head))
	}
	if !regexp.MustCompile(`<h1 [^>]*>Scout — Alpha</h1>`).MatchString(head) {
		t.Fatalf("the head has not the officer's title:\n%s", head)
	}
	r.s.charterSummaryPass(context.Background())
	head = headOf(get())
	if !strings.Contains(head, `data-charter-summary="current">In short (1): it minds post.</p>`) {
		t.Fatalf("after a pass the head does not show the summary:\n%s", visibleText(head))
	}
	if len(fake.calls) != 1 || fake.calls[0] != rdCharter1 {
		t.Fatalf("the model was asked %v; want the charter once", fake.calls)
	}

	// A Save: the request kicks, it does not summarise.
	select {
	case <-r.s.charterSummaryKicks():
	default:
	}
	if code, _ := postCharter(t, r, rdA, rdCharter2, false); code != http.StatusSeeOther {
		t.Fatalf("Save: %d", code)
	}
	select {
	case <-r.s.charterSummaryKicks():
	default:
		t.Fatal("a Save of a new charter did not kick the summary loop")
	}
	if len(fake.calls) != 1 {
		t.Fatalf("the Save called the model in the request: %d calls", len(fake.calls))
	}
	head = headOf(get())
	if !strings.Contains(head, `data-charter-summary="updating">In short (1): it minds post.</p>`) || !strings.Contains(head, "Updating it for the latest instructions…") {
		t.Fatalf("after a Save the head does not show the old summary as updating:\n%s", visibleText(head))
	}
	r.s.charterSummaryPass(context.Background())
	if head = headOf(get()); !strings.Contains(head, `data-charter-summary="current">In short (2): it minds item.</p>`) {
		t.Fatalf("the next pass did not write the new summary:\n%s", visibleText(head))
	}

	// The charter block: collapsed, editable, and says who shares it.
	sec := charterSection(t, get())
	for _, want := range []string{`<details class="group flex min-w-0 flex-col gap-3" data-charter-body>`, `data-charter-input>`, `data-charter-shared="2"`} {
		if !strings.Contains(sec, want) {
			t.Errorf("the Instructions block lacks %q", want)
		}
	}
	if ins, budget := strings.Index(get(), `id="officer-charter"`), strings.Index(get(), `id="officer-budget"`); budget < 0 || ins > budget {
		t.Error("the Instructions block is not in the head, above the Budget card")
	}

	// No key: nothing about a summary while one is due.
	if code, _ := postCharter(t, r, rdA, "Read the triage queue at noon; label nothing.", false); code != http.StatusSeeOther {
		t.Fatal("Save 3")
	}
	fake.noKey = true
	if head = headOf(get()); !strings.Contains(head, `data-charter-summary="earlier"`) || strings.Contains(head, "being written") || strings.Contains(head, "Updating") {
		t.Fatalf("with no key the head promises a summary:\n%s", visibleText(head))
	}
	r.s.ext.CharterSummarizer = nil
	if head = headOf(get()); strings.Contains(head, "being written") || strings.Contains(head, "Updating") {
		t.Fatalf("with no summarizer the head promises a summary:\n%s", visibleText(head))
	}
}

// TestHowItRunsSaysEachScheduleInWordsAndWhatElseWokeIt: each schedule in
// plain words with when it next runs and that it has not run yet; its cron
// only behind the ⓘ; "What else wakes it" counts the items of the last 30
// days by where they came from — and leaves out an older one; with none,
// "Only its schedules wake it".
//
// 🔴 RED at origin/main: the schedule reads "pass · 0 9 * * 1-5 (UTC)" and
// there is no #officer-wakes.
func TestHowItRunsSaysEachScheduleInWordsAndWhatElseWokeIt(t *testing.T) {
	r := rdRig(t)
	ctx := dbtest.AsOperator(context.Background())
	now := time.Now()
	for _, sc := range []builtin.Schedule{
		{Name: "morning", Cron: "0 9 * * 1-5", Kind: "scheduled.pass", SubjectKey: "scheduled-morning", SkipIfLive: true, Enabled: true},
		{Name: "sweep", Cron: "*/15 * * * *", Kind: "scheduled.pass", SubjectKey: "scheduled-sweep", SkipIfLive: true, Enabled: true},
	} {
		if _, err := r.store.PutSchedule(ctx, 1, rdA, sc, now); err != nil {
			t.Fatal(err)
		}
	}
	sec := section(r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String(), "officer-schedules", "</section>")
	top := visibleText(sec)
	for _, want := range []string{"How it runs", "Weekdays at 09:00 UTC", "Every 15 minutes", "Has not run yet", "Only its schedules wake it: nothing else has in the last 30 days."} {
		if !strings.Contains(top, want) {
			t.Errorf("How it runs does not say %q:\n%s", want, top)
		}
	}
	if strings.Contains(top, "0 9 * * 1-5") || !strings.Contains(sec, "cron 0 9 * * 1-5 (UTC)") {
		t.Errorf("the raw cron is in the top layer, or not behind the ⓘ")
	}

	finish := func(kind, subject, origin string, at time.Time) {
		t.Helper()
		id, _, err := r.store.Enqueue(ctx, 1, builtin.NewItem{Officer: rdA, Kind: kind, SubjectKey: subject, Origin: origin}, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.store.ResolveItem(ctx, 1, rdA, id, "done", "ok", at); err != nil {
			t.Fatal(err)
		}
	}
	finish("plugin.reply", "r-1", "", now.Add(-time.Hour))
	finish("plugin.reply", "r-2", "", now.Add(-2*time.Hour))
	finish("plugin.reply", "r-old", "", now.Add(-31*24*time.Hour))
	finish(runNowKind, runNowSubject, officers.OriginOwner, now.Add(-3*time.Hour))
	finish("scheduled.pass", "scheduled-morning", "", now.Add(-4*time.Hour)) // a look-alike: no fire queued it
	// Each schedule's real fire (both due a week on; missed fires collapse to one).
	if fires, err := r.store.FireDue(authz.System(context.Background()), now.Add(8*24*time.Hour), 10); err != nil || len(fires) != 2 {
		t.Fatalf("the fires: %+v, %v", fires, err)
	}
	finish("custom.thing", "x-1", "", now.Add(-5*time.Hour))
	sec = section(r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String(), "officer-schedules", "</section>")
	for _, want := range []string{
		`data-wake="replies" data-wake-count="2"`, `data-wake="run-now" data-wake-count="1"`, `data-wake="other" data-wake-count="2"`,
		`data-wakes-scheduled="2"`, "In the last 30 days its schedules woke it twice.",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("How it runs lacks %q:\n%s", want, visibleText(sec))
		}
	}
	if strings.Contains(sec, `data-wake="schedule"`) || strings.Contains(sec, "data-wakes-none") || strings.Contains(visibleText(sec), "custom.thing") {
		t.Errorf("What else wakes it lists the schedule, says none, or shows a raw kind:\n%s", visibleText(sec))
	}
}

// feedEntries is the Recent activity section's entries, in order, as
// "<entry kind>:<its id or version>".
func feedEntries(page string) []string {
	sec := section(page, officerTimelineID, `id="officer-instances"`)
	re := regexp.MustCompile(`data-timeline-entry="([a-z]+)" data-timeline-(?:item|draft|version|chief)="([^"]+)"`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(sec, -1) {
		out = append(out, m[1]+":"+m[2])
	}
	return out
}

// moreHref is the feed's Show more link, "" for none.
func moreHref(page string) string {
	m := regexp.MustCompile(`data-feed-more><a href="([^"]+)"`).FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return strings.ReplaceAll(m[1], "&amp;", "&")
}

// TestRecentActivityMergesItsSourcesAPageAtATime: the feed merges finished
// work (a schedule's item saying which schedule) and its instructions'
// edits newest first; the first
// page is 20 entries with Show more, whose page holds the rest with no
// repeat and no Show more; the old Schedule and Instructions chips' links open
// All, Did something only the finished work; a Show more does not record a look.
//
// 🔴 RED at origin/main: no fires, no edits, no pages, no chips.
func TestRecentActivityMergesItsSourcesAPageAtATime(t *testing.T) {
	r := rdRig(t)
	ctx := dbtest.AsOperator(context.Background())
	// Both edits are stamped by the database, now: the newest entries.
	if code, _ := postCharter(t, r, rdA, rdCharter2, false); code != http.StatusSeeOther {
		t.Fatal("Save")
	}
	base := time.Now().Add(-48 * time.Hour)
	var ids []int64
	for i := 0; i < 23; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		id, _, err := r.store.Enqueue(ctx, 1, builtin.NewItem{Officer: rdA, Kind: "plugin.note", SubjectKey: "n-" + strconv.Itoa(i)}, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.store.ResolveItem(ctx, 1, rdA, id, "done", "note "+strconv.Itoa(i), at.Add(30*time.Second)); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	// A schedule's fire, finished before every note: its own entry, "From
	// schedule pass" — no separate fire entry.
	sch, err := r.store.PutSchedule(ctx, 1, rdA, builtin.Schedule{Name: "pass", Cron: "0 9 * * *", Kind: "scheduled.pass", SubjectKey: "scheduled-pass", SkipIfLive: true, Enabled: true}, base.Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	fires, err := r.store.FireDue(authz.System(context.Background()), *sch.NextFireAt, 10)
	if err != nil || len(fires) != 1 || fires[0].Item == 0 {
		t.Fatalf("the fire: %+v, %v", fires, err)
	}
	fired := fires[0].Item
	if _, err := r.store.ResolveItem(ctx, 1, rdA, fired, "done", "the pass found nothing", sch.NextFireAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	item := func(i int) string { return "item:" + strconv.FormatInt(ids[i], 10) }

	first := r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String()
	got := feedEntries(first)
	want := []string{"instructions:2", "instructions:1"}
	for i := 22; i >= 5; i-- {
		want = append(want, item(i))
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("the first page:\n got %v\nwant %v", got, want)
	}
	more := moreHref(first)
	if !strings.Contains(more, "activity_before=") || !strings.HasSuffix(more, "#"+officerTimelineID) {
		t.Fatalf("the first page's Show more: %q", more)
	}
	seenBefore := seenAt(t, r, rdA)
	second := r.page(t, 1, http.MethodGet, strings.TrimSuffix(more, "#"+officerTimelineID), nil).Body.String()
	want = []string{item(4), item(3), item(2), item(1), item(0), "item:" + strconv.FormatInt(fired, 10)}
	if got := feedEntries(second); strings.Join(got, " ") != strings.Join(want, " ") || moreHref(second) != "" {
		t.Fatalf("the second page:\n got %v (more %q)\nwant %v and no more", got, moreHref(second), want)
	}
	if after := seenAt(t, r, rdA); !after.Equal(seenBefore) {
		t.Errorf("a Show more recorded a look: %v -> %v", seenBefore, after)
	}

	// The old Schedule and Instructions chips' links open All; the fire's
	// entry still says which schedule queued it, and a look-alike does not.
	for _, old := range []string{"schedule", "instructions"} {
		pg := r.page(t, 1, http.MethodGet, "/officers/"+rdA+"?activity_kind="+old, nil).Body.String()
		if got := feedEntries(pg); strings.Join(got, " ") != strings.Join(feedEntries(first), " ") {
			t.Fatalf("?activity_kind=%s: %v; want All's first page", old, got)
		}
	}
	if !strings.Contains(second, `data-timeline-schedule="pass">From schedule pass</p>`) {
		t.Fatal("the schedule's item does not say From schedule pass")
	}
	if strings.Contains(second, "Its schedule woke it") || strings.Count(second, "data-timeline-schedule=") != 1 {
		t.Error("a fire is drawn as an entry of its own, or a look-alike says it came from a schedule")
	}
	// Did something: the finished work only, never its instructions' edits.
	did := r.page(t, 1, http.MethodGet, "/officers/"+rdA+"?activity_kind=did", nil).Body.String()
	want = nil
	for i := 22; i >= 3; i-- {
		want = append(want, item(i))
	}
	if got := feedEntries(did); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("the Did something chip:\n got %v\nwant %v", got, want)
	}
	if !strings.Contains(did, `aria-current="true" data-feed-chip="did"`) {
		t.Error("the Did something chip is not marked current")
	}
	if top := visibleText(section(first, officerTimelineID, `id="officer-instances"`)); !strings.Contains(top, "Its instructions changed: now version 2") ||
		!strings.Contains(top, "Recent activity") || strings.Contains(top, "plugin.note") {
		t.Errorf("the feed's words:\n%s", top)
	}
}

// TestShowMoreMarksNothingOlderThanTheLastLookNew: the first look marks
// the page's finished work new (never looked: the positive control); a Show
// more after it reads the last look without recording one, so its older
// entries are NOT new.
//
// 🔴 RED at 2fb9a6640: Show more drew with no last look at all, so every
// older entry was marked new.
func TestShowMoreMarksNothingOlderThanTheLastLookNew(t *testing.T) {
	r := rdRig(t)
	ctx := dbtest.AsOperator(context.Background())
	// No look recorded yet (another test on this database may have looked).
	dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM officer_seen WHERE officer = $1`, rdA)
	base := time.Now().Add(-6 * time.Hour)
	for i := 0; i < 27; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		id, _, err := r.store.Enqueue(ctx, 1, builtin.NewItem{Officer: rdA, Kind: "plugin.note", SubjectKey: "s-" + strconv.Itoa(i)}, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.store.ResolveItem(ctx, 1, rdA, id, "done", "read "+strconv.Itoa(i), at.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	first := r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String()
	if n := strings.Count(section(first, officerTimelineID, `id="officer-instances"`), "data-timeline-new"); n == 0 {
		t.Fatal("control: a first look marks nothing new")
	}
	more := moreHref(first)
	if more == "" {
		t.Fatal("the first page has no Show more")
	}
	look := seenAt(t, r, rdA)
	second := r.page(t, 1, http.MethodGet, strings.TrimSuffix(more, "#"+officerTimelineID), nil).Body.String()
	sec := section(second, officerTimelineID, `id="officer-instances"`)
	if len(feedEntries(second)) == 0 {
		t.Fatal("the Show more page drew no entries")
	}
	if n := strings.Count(sec, "data-timeline-new"); n != 0 {
		t.Fatalf("Show more marks %d entries older than the last look new, want 0", n)
	}
	if after := seenAt(t, r, rdA); !after.Equal(look) {
		t.Errorf("Show more recorded a look: %v -> %v", look, after)
	}
}

// seenAt is when user 1 last looked at user 1's officer id (the epoch:
// never).
func seenAt(t *testing.T, r *declRig, id string) time.Time {
	t.Helper()
	var at time.Time
	if err := r.f.pool.QueryRow(dbtest.AsOperator(context.Background()),
		`SELECT coalesce(max(seen_at), 'epoch') FROM officer_seen WHERE officer_owner = 1 AND officer = $1`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}
