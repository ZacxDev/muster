package api

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// THE ACTIVITY FEED BY RUN, rendered without a database: each run's trigger
// in plain words (from what its item records), the runs' order, their
// headings' relative time and links, and the cards' relative time.

// TestActivityTriggerWords: every class of what creates an officer's item
// has its own words, pinned literally — a schedule by its name, a Run now by
// whose it was (its subject), a chat, a plugin's reply or message, work its
// owner queued, a finished hand-off, anything else. Synthetic kinds and
// names only.
//
// 🔴 RED at origin/main: itemTriggerWords did not exist (no entry said why it
// ran; only a scheduled item's detail said "From schedule <name>").
func TestActivityTriggerWords(t *testing.T) {
	for _, c := range []struct {
		name string
		t    builtin.ItemTrigger
		want string
	}{
		{"a schedule by name", builtin.ItemTrigger{Kind: "acme.daily-check", SubjectKey: "s-1", Schedule: "morning"}, "From its morning schedule"},
		{"a schedule of several words", builtin.ItemTrigger{Kind: "scheduled.pass", SubjectKey: "s-2", Schedule: "weekly-digest"}, "From its weekly digest schedule"},
		{"the wizard's pass", builtin.ItemTrigger{Kind: "scheduled.pass", SubjectKey: "s-3", Schedule: "pass"}, "From its regular schedule"},
		{"a posting schedule", builtin.ItemTrigger{Kind: "scheduled.pass", SubjectKey: "s-4", Schedule: "pass-instagram"}, "From its schedule to post to Instagram"},
		{"a schedule whose name is only marks", builtin.ItemTrigger{Kind: "scheduled.pass", SubjectKey: "s-5", Schedule: "--"}, "From its schedule"},
		{"the owner's Run now", builtin.ItemTrigger{Kind: runNowKind, SubjectKey: runNowSubject, Origin: officers.OriginOwner}, "You pressed Run now"},
		{"the chief's Run now", builtin.ItemTrigger{Kind: runNowKind, SubjectKey: chiefRunNowSubject}, "Your chief asked it to run"},
		{"a chat turn", builtin.ItemTrigger{Kind: officers.ItemKindChat, SubjectKey: "chat:c-9"}, "Answered a message in its chat"},
		{"a reply to a post", builtin.ItemTrigger{Kind: "plugin.reply", SubjectKey: "r-1"}, "Someone replied to one of its posts"},
		{"engagement", builtin.ItemTrigger{Kind: builtin.EngagementItemKind, SubjectKey: "e-1"}, "People engaged with its posts"},
		{"a plugin's message", builtin.ItemTrigger{Kind: "plugin.note", SubjectKey: "n-1"}, "An app connected to it sent it something to handle"},
		{"a refused draft", builtin.ItemTrigger{Kind: draftRefusedKind, SubjectKey: "draft:5"}, "A post it drafted was turned down"},
		{"a stopped session", builtin.ItemTrigger{Kind: minderItemKind, SubjectKey: "sess-1"}, "One of your sessions stopped"},
		{"work its owner queued", builtin.ItemTrigger{Kind: "acme.weekly-plan", SubjectKey: "w-1", Origin: officers.OriginOwner}, "You sent it this work"},
		{"a finished hand-off", builtin.ItemTrigger{Kind: officers.TaskDoneKind, SubjectKey: "task:1"}, "A task it handed off finished"},
		{"a hand-off that did not start", builtin.ItemTrigger{Kind: officers.HandoffNotStartedKind, SubjectKey: "task:2"}, "A task it handed off did not start"},
		{"anything else", builtin.ItemTrigger{Kind: "acme.weekly-plan", SubjectKey: "w-2"}, "Other work sent to it"},
		// a schedule wins over its kind: a schedule that queues a plugin kind
		{"a schedule of a plugin kind", builtin.ItemTrigger{Kind: "plugin.note", SubjectKey: "n-2", Schedule: "evening_sweep"}, "From its evening sweep schedule"},
	} {
		if got := itemTriggerWords(c.t); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestActivityTriggerIsWhoCreatedItNotItsKind: officer_item_enqueue (and
// the command line, the admin API) let the owner's caller pick ANY kind, so
// an item the owner queued (origin owner) that borrows a reserved kind reads
// as work they sent — from one of their sessions when the session recorded
// itself as its requester — never as a plugin's reply, a chat, a stopped
// session, a hand-off or the chief's Run now. Only the owner's own Run now
// and re-file keep their words.
//
// 🔴 RED before the audit fix: the kind was read first — a session's
// plugin.reply read "Someone replied to one of its posts", its chat
// "Answered a message in its chat".
func TestActivityTriggerIsWhoCreatedItNotItsKind(t *testing.T) {
	reserved := []struct{ kind, subject string }{
		{"plugin.reply", "r-1"}, {"plugin.acme", "x-1"}, {builtin.EngagementItemKind, "e-1"}, {officers.ItemKindChat, "chat:c-1"},
		{minderItemKind, "sess-1"}, {officers.TaskDoneKind, "task:1"}, {officers.HandoffNotStartedKind, "task:2"},
		{runNowKind, chiefRunNowSubject}, {runNowKind, "run-later"}, {"scheduled.pass", "s-1"},
	}
	for _, r := range reserved {
		session := builtin.ItemTrigger{Kind: r.kind, SubjectKey: r.subject, Origin: officers.OriginOwner, Requested: true}
		if got := itemTriggerWords(session); got != "One of your sessions sent it this work" {
			t.Errorf("a session's %s/%s: %q", r.kind, r.subject, got)
		}
		owner := builtin.ItemTrigger{Kind: r.kind, SubjectKey: r.subject, Origin: officers.OriginOwner}
		if got := itemTriggerWords(owner); got != "You sent it this work" {
			t.Errorf("the owner's %s/%s: %q", r.kind, r.subject, got)
		}
		// a requester with no origin (not a path muster has) is still the owner's
		if got := itemTriggerSource(builtin.ItemTrigger{Kind: r.kind, SubjectKey: r.subject, Requested: true}); got != wakeYouQueued {
			t.Errorf("a requested %s/%s is classed %q", r.kind, r.subject, got)
		}
	}
	// A session's manual.run with subject run-now is the session's, not a
	// pressed Run now (the button records no requester).
	if got := itemTriggerWords(builtin.ItemTrigger{Kind: runNowKind, SubjectKey: runNowSubject, Origin: officers.OriginOwner, Requested: true}); got != "One of your sessions sent it this work" {
		t.Errorf("a session's run-now: %q", got)
	}
	// The owner's own paths keep their words.
	if got := itemTriggerWords(builtin.ItemTrigger{Kind: draftRefusedKind, SubjectKey: "draft:9", Origin: officers.OriginOwner}); got != "A post it drafted was turned down" {
		t.Errorf("the owner's re-file: %q", got)
	}
	// A plugin's own chat-kinded item (origin "") is not the owner's.
	if got := itemTriggerSource(builtin.ItemTrigger{Kind: officers.ItemKindChat, SubjectKey: "chat:c-2"}); got != triggerChat {
		t.Errorf("a chat item no owner queued: %q", got)
	}
}

// feedEntry is a synthetic feed entry: html is its name, so a run's order
// reads back as names.
func feedEntry(name string, at time.Time, item int64) timelineEntry {
	return timelineEntry{at: at, html: name, item: item}
}

// TestGroupFeedRunsOrder: entries (newest first, as a page leaves them) are
// drawn under their run — an item's own entry and every post sent for it
// together, even when another run's entry fell between them in time — newest
// run first, each run's entries newest first; an entry with no item is a run
// of its own.
//
// 🔴 RED at origin/main: groupFeedRuns did not exist; the feed was one list
// by time, a post apart from the item it was sent for.
func TestGroupFeedRunsOrder(t *testing.T) {
	t0 := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	m := func(n int) time.Time { return t0.Add(-time.Duration(n) * time.Minute) }
	runs := groupFeedRuns([]timelineEntry{
		feedEntry("post-b2", m(1), 31),
		feedEntry("chief-x", m(2), 0),
		feedEntry("item-a", m(3), 17),
		feedEntry("post-b1", m(4), 31),
		feedEntry("edit-y", m(5), 0),
		feedEntry("post-a1", m(6), 17),
	})
	var got []string
	for _, r := range runs {
		var names []string
		for _, e := range r.entries {
			names = append(names, e.html)
		}
		got = append(got, r.key+"="+strings.Join(names, ","))
	}
	want := "item:31=post-b2,post-b1 own:1=chief-x item:17=item-a,post-a1 own:4=edit-y"
	if strings.Join(got, " ") != want {
		t.Fatalf("runs:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	if !runs[0].at.Equal(m(1)) || !runs[2].at.Equal(m(3)) {
		t.Errorf("a run's time is its newest entry's: %v %v", runs[0].at, runs[2].at)
	}
}

// TestFeedRunHeading: a run's heading says what woke it (its item's record),
// when — RELATIVE ("2 h ago": the queueing, a fixed clock), its exact instant
// only in the <time>'s datetime — and links a schedule's trigger to How it
// runs and a chat's to the Chat tab; it carries the run's anchor, which Last
// run links to. A chief's act is its own run, with no anchor and no link.
//
// 🔴 RED at origin/main: no run, no heading, no anchor.
func TestFeedRunHeading(t *testing.T) {
	now := time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC)
	s := &Server{}
	sc := officerScope{Owner: 1}
	out := s.feedRunsHTML(context.Background(), sc, "example:officer", []timelineEntry{
		{at: now.Add(-20 * time.Minute), html: "<li>chat card</li>", item: 52,
			trigger: builtin.ItemTrigger{ID: 52, Kind: officers.ItemKindChat, SubjectKey: "chat:c-1", CreatedAt: now.Add(-25 * time.Minute)}},
		{at: now.Add(-90 * time.Minute), html: "<li>pass card</li>", item: 51,
			trigger: builtin.ItemTrigger{ID: 51, Kind: "scheduled.pass", SubjectKey: "s-1", Schedule: "morning", CreatedAt: now.Add(-2*time.Hour - 5*time.Minute)}},
		{at: now.Add(-3 * time.Hour), html: "<li>chief card</li>", kind: "chief", ownTrigger: triggerChief},
	}, now, false)
	heads := regexp.MustCompile(`<li class="[^"]*"( id="[^"]*")? data-run="([^"]*)"><p [^>]*data-run-head>(.*?)</p>`).FindAllStringSubmatch(out, -1)
	if len(heads) != 3 {
		t.Fatalf("%d runs, want 3:\n%s", len(heads), out)
	}
	for i, want := range []struct{ id, source, text, href string }{
		{` id="run-52"`, "chat", "Answered a message in its chat 25 min ago", "/officers/example:officer?tab=chat"},
		{` id="run-51"`, "schedule", "From its morning schedule 2 h ago", "/officers/example:officer?tab=overview#officer-schedules"},
		{"", "chief", "Your chief acted on it 3 h ago", ""},
	} {
		h := heads[i]
		if h[1] != want.id || h[2] != want.source {
			t.Errorf("run %d: id %q source %q, want %q %q", i, h[1], h[2], want.id, want.source)
		}
		if got := strings.Join(strings.Fields(visibleText(h[3])), " "); got != want.text {
			t.Errorf("run %d says %q, want %q", i, got, want.text)
		}
		link := regexp.MustCompile(`<a href="([^"]*)"[^>]*data-run-trigger>`).FindStringSubmatch(h[3])
		switch {
		case want.href == "" && link != nil:
			t.Errorf("run %d's trigger is a link: %q", i, link[1])
		case want.href != "" && (link == nil || link[1] != want.href):
			t.Errorf("run %d's trigger links %v, want %q", i, link, want.href)
		}
	}
	if !strings.Contains(heads[1][3], `datetime="2026-03-10T12:55:00Z"`) || strings.Contains(visibleText(out), "UTC") {
		t.Errorf("the heading's exact time is not its datetime, or an absolute time is shown:\n%s", out)
	}
	if strings.Index(out, "chat card") > strings.Index(out, "pass card") || strings.Index(out, "pass card") > strings.Index(out, "chief card") {
		t.Errorf("the cards are not under their runs in order:\n%s", out)
	}
}

// TestActivityCardTimeIsRelative: a card says when RELATIVELY ("2 h ago",
// against the page's clock), never the absolute "2026-03-10 13:00 UTC" it
// drew — that stays in its detail.
//
// 🔴 RED at origin/main: the card's time was fmtTime's absolute UTC stamp.
func TestActivityCardTimeIsRelative(t *testing.T) {
	now := time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC)
	row := itemEntryHTML(builtin.ActivityItem{ID: 9, Kind: "acme.daily-check", Status: "done", Outcome: "done", Event: builtin.EventFinished,
		At: now.Add(-2*time.Hour - 10*time.Minute)}, false, now)
	card := regexp.MustCompile(`(?s)<button [^>]*data-timeline-card>(.*?)</button>`).FindStringSubmatch(row)
	if card == nil {
		t.Fatalf("no card:\n%s", row)
	}
	if got := regexp.MustCompile(`data-timeline-when><time [^>]*>([^<]*)</time>`).FindStringSubmatch(card[1]); got == nil || got[1] != "2 h ago" {
		t.Errorf("the card's time: %v, want 2 h ago\n%s", got, card[1])
	}
	if strings.Contains(card[1], "UTC") || !strings.Contains(row, "2026-03-10 12:50 UTC") {
		t.Errorf("the card shows an absolute time, or the detail lost it:\n%s", row)
	}
}

// TestFeedRunHeadingSessionAndEscaping: a run some copy held has Show session
// at the link its holder resolves to (literal), asked once per holder; a chat
// run's never does, held or not; a run whose holder resolves to no link has
// none. A schedule name carrying markup is drawn as text, never as markup.
//
// 🔴 RED before the audit fix: no test drew a held run, so dropping Show
// session or its chat exclusion, or the words' escaping, survived.
func TestFeedRunHeadingSessionAndEscaping(t *testing.T) {
	now := time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC)
	entry := func(item int64) timelineEntry {
		return timelineEntry{at: now.Add(-time.Hour), html: "<li>card " + strconv.FormatInt(item, 10) + "</li>", item: item}
	}
	runs := groupFeedRuns([]timelineEntry{entry(61), entry(62), entry(63), entry(64)})
	triggers := map[int64]builtin.ItemTrigger{
		61: {ID: 61, Kind: "plugin.reply", SubjectKey: "r-1", Holder: "officer-example-1"},
		62: {ID: 62, Kind: officers.ItemKindChat, SubjectKey: "chat:c-1", Holder: "officer-example-1"},
		63: {ID: 63, Kind: "scheduled.pass", SubjectKey: "s-1", Schedule: `night<img src=x onerror=alert(1)>"q`, Holder: "officer-example-2"},
		64: {ID: 64, Kind: "plugin.reply", SubjectKey: "r-2", Holder: "officer-gone-9"},
	}
	asked := map[string]int{}
	sessionOf := func(holder string) string {
		asked[holder]++
		switch holder {
		case "officer-example-1":
			return "/agents/officer-example-1/s/41"
		case "officer-example-2":
			return "/agents/officer-example-2/s/7"
		}
		return ""
	}
	out := feedRunsBody(officerScope{Owner: 1}, "example:officer", runs, triggers, sessionOf, now, false)
	head := func(item string) string {
		m := regexp.MustCompile(`(?s)id="run-` + item + `"[^>]*><p [^>]*data-run-head>(.*?)</p>`).FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no run %s:\n%s", item, out)
		}
		return m[1]
	}
	session := regexp.MustCompile(`<a href="([^"]*)"[^>]*data-run-session>Show session</a>`)
	for item, want := range map[string]string{"61": "/agents/officer-example-1/s/41", "63": "/agents/officer-example-2/s/7"} {
		if m := session.FindStringSubmatch(head(item)); m == nil || m[1] != want {
			t.Errorf("run %s's Show session: %v, want %q", item, m, want)
		}
	}
	for _, item := range []string{"62", "64"} {
		if session.MatchString(head(item)) {
			t.Errorf("run %s has Show session:\n%s", item, head(item))
		}
	}
	if asked["officer-example-1"] != 1 || asked["officer-example-2"] != 1 {
		t.Errorf("holders asked %v: the chat run asked, or a holder twice", asked)
	}
	h := head("63")
	if strings.Contains(h, "<img") || !strings.Contains(h, `>From its night&lt;img src=x onerror=alert(1)&gt;&#34;q schedule</a>`) {
		t.Errorf("the schedule's name is not escaped:\n%s", h)
	}
	// The unlinked heading escapes its words too.
	plain := feedRunHTML(runHead{words: `<b onclick="x">bold</b>`, source: "chief", at: now}, nil, now)
	if strings.Contains(plain, "<b ") || !strings.Contains(plain, `data-run-trigger>&lt;b onclick=&#34;x&#34;&gt;bold&lt;/b&gt;</span>`) {
		t.Errorf("an unlinked heading's words are not escaped:\n%s", plain)
	}
}
