package api

import (
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// AN OFFICER'S ITEM REPORT AND THE ACTIVITY TAB'S OUTCOME CHIPS, through the
// real server, the real tool door and the real built-in store: a builtin
// officer's finishing officer_complete needs a headline (refused, naming the
// field, without one), its sections are stored and read back, the row is
// titled by the headline with its summary behind "Full report", and the chips
// select rows by how they ended.

// claimNewItem enqueues an item of kind and subject for the world's officer and
// has its instance claim it: the item's id as the tool takes it.
func (w *outboundWorld) claimNewItem(kind, subject string) string {
	w.t.Helper()
	item, _, err := w.store.Enqueue(w.ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: kind, SubjectKey: subject}, time.Now())
	if err != nil {
		w.t.Fatal(err)
	}
	si := strconv.FormatInt(item, 10)
	if out := w.call(officers.ToolClaim, `{"item_id":"`+si+`"}`); isToolErr(out) {
		w.t.Fatalf("claim: %s", out)
	}
	return si
}

// itemStatusOf is item id's status, as the store holds it.
func (w *outboundWorld) itemStatusOf(id string) string {
	w.t.Helper()
	var st string
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT status FROM officer_items WHERE id = $1`, id).Scan(&st); err != nil {
		w.t.Fatal(err)
	}
	return st
}

// TestOfficerActivityCompleteNeedsAHeadline: a builtin officer's complete
// with outcome done, no_action or escalated and no (or a blank) headline is
// refused with exactly officers.ItemReportNeedsHeadline, the item still held;
// a multi-line or over-long headline is refused naming headline; a section
// over its bound is refused naming it; needs_judgement takes none. CONTROL:
// the same complete with a headline finishes the item.
//
// 🔴 RED at origin/main: the complete without a headline finished the item.
func TestOfficerActivityCompleteNeedsAHeadline(t *testing.T) {
	w := newOutboundWorld(t, true)
	si := w.claimNewItem("acme.daily-check", "hl-1")
	esc := `,"question":"Post the photos today?","why":"It is your call."`
	for name, args := range map[string]string{
		"done, none":         `{"item_id":"` + si + `","outcome":"done","summary":"s"}`,
		"no_action, none":    `{"item_id":"` + si + `","outcome":"no_action","summary":"s"}`,
		"escalated, none":    `{"item_id":"` + si + `","outcome":"escalated","summary":"s"` + esc + `}`,
		"done, blank":        `{"item_id":"` + si + `","outcome":"done","summary":"s","headline":"  \t "}`,
		"done, only section": `{"item_id":"` + si + `","outcome":"done","summary":"s","did":"Replied to two people."}`,
	} {
		out := w.call(officers.ToolComplete, args)
		if !isToolErr(out) || !strings.Contains(out, jsonText(officers.ItemReportNeedsHeadline)) {
			t.Errorf("%s: %s; want the headline refusal", name, out)
		}
	}
	for name, c := range map[string]struct{ args, want string }{
		"two lines": {`{"item_id":"` + si + `","outcome":"done","summary":"s","headline":"Replied to two people\nand liked a post"}`, "headline must be ONE line"},
		"81 runes":  {`{"item_id":"` + si + `","outcome":"done","summary":"s","headline":"` + strings.Repeat("é", 81) + `"}`, "headline is 81 characters; it must be at most 80"},
		"a link":    {`{"item_id":"` + si + `","outcome":"done","summary":"s","headline":"See https://example.com/x"}`, "headline must not hold a link"},
		"code":      {`{"item_id":"` + si + `","outcome":"done","summary":"s","headline":"Ran ` + "`ls`" + `"}`, "headline must not hold code"},
		"long did":  {`{"item_id":"` + si + `","outcome":"done","summary":"s","headline":"Did it","did":"` + strings.Repeat("a", 601) + `"}`, "did is 601 characters; it must be at most 600"},
	} {
		out := w.call(officers.ToolComplete, c.args)
		if !isToolErr(out) || !strings.Contains(out, c.want) {
			t.Errorf("%s: %s; want a refusal saying %q", name, out, c.want)
		}
	}
	if st := w.itemStatusOf(si); st != officers.StatusClaimed {
		t.Fatalf("a refused complete left the item %s, want it still claimed", st)
	}
	// Exactly the bound is taken (and the control: a headline finishes it).
	if out := w.call(officers.ToolComplete, `{"item_id":"`+si+`","outcome":"done","summary":"s","headline":"`+strings.Repeat("é", 80)+`"}`); isToolErr(out) {
		t.Fatalf("an 80-character headline: %s", out)
	}
	if st := w.itemStatusOf(si); st != officers.StatusDone {
		t.Fatalf("the complete with a headline left the item %s, want done", st)
	}
}

// jsonText is s as a JSON string's body spells it (a tool result is JSON).
func jsonText(s string) string { return strings.ReplaceAll(s, `"`, `\"`) }

// TestOfficerActivityReportIsStoredAndDrawn: the headline and sections an
// officer completes with are stored and read back as sent; its row is titled
// by the headline (never the kind's words) with the needs-you line as its
// hint, and the detail draws Needs you, Proposes, Did, Checked in that order,
// with the long summary only inside the closed Full report.
//
// 🔴 RED at origin/main: the fields were ignored, nothing was stored, and
// the row read "A piece of work: done" over the summary's first lines.
func TestOfficerActivityReportIsStoredAndDrawn(t *testing.T) {
	w := newOutboundWorld(t, true)
	si := w.claimNewItem("acme.daily-check", "rep-1")
	const (
		head     = "Answered two comments on the spring post"
		checked  = "The last day's comments and mentions."
		did      = "Replied to two people.\nLiked three posts."
		proposes = "Post the event photos on Friday."
		needsYou = "A photo of the new menu."
		tail     = "THE LAST SENTENCE ONLY THE FULL REPORT HOLDS."
	)
	summary := strings.Repeat("Looked at item after item and wrote it all down. ", 60) + tail
	args := `{"item_id":"` + si + `","outcome":"done","summary":"` + summary + `","headline":"  ` + head + ` ","checked":"` + checked +
		`","did":"` + strings.ReplaceAll(did, "\n", `\n`) + `","proposes":"` + proposes + `","needs_you":"` + needsYou + `"}`
	if out := w.call(officers.ToolComplete, args); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	items, err := w.store.ActivityItems(w.ctx, 1, builtinOfficerID, []string{builtin.EventFinished}, false, feedNoCursor, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("read back: %+v %v", items, err)
	}
	got := items[0]
	if got.Headline != head || got.Checked != checked || got.Did != did || got.Proposes != proposes || got.NeedsYou != needsYou {
		t.Fatalf("read back %q / %q / %q / %q / %q", got.Headline, got.Checked, got.Did, got.Proposes, got.NeedsYou)
	}

	tl := timeline(w.officerPage())
	row := entryOf(tl, si)
	if !strings.Contains(row, `data-timeline-title>`+head+`</span>`) || strings.Contains(row, "A piece of work") {
		t.Fatalf("the row is not titled by the headline:\n%s", row)
	}
	if !strings.Contains(row, `data-timeline-hint>`+needsYou+`</span>`) || !strings.Contains(row, `data-timeline-outcome="did"`) {
		t.Errorf("the row's hint or outcome:\n%s", row)
	}
	pos := func(key string) int { return strings.Index(row, `data-timeline-section="`+key+`"`) }
	if n, p, d, c := pos("needs_you"), pos("proposes"), pos("did"), pos("checked"); n < 0 || !(n < p && p < d && d < c) {
		t.Errorf("the sections are not Needs you, Proposes, Did, Checked: %d %d %d %d", n, p, d, c)
	}
	full := regexp.MustCompile(`(?s)<details [^>]*data-timeline-full-report>.*?</details>`).FindString(row)
	if !strings.Contains(full, ">Full report</summary>") || !strings.Contains(full, tail) || strings.Contains(full, " open") {
		t.Fatalf("the summary is not in a closed Full report:\n%s", full)
	}
	if strings.Count(row, tail) != 1 || strings.Contains(strings.Replace(row, full, "", 1), "Looked at item after item") {
		t.Errorf("the summary is drawn outside Full report")
	}
}

// entryOf is the feed's entry of item id (its <li>), "" for none.
func entryOf(tl, id string) string {
	i := strings.Index(tl, `data-timeline-item="`+id+`"`)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(tl[:i], "<li ")
	end := strings.Index(tl[i:], "</li>")
	if start < 0 || end < 0 {
		return ""
	}
	return tl[start : i+end]
}

// feedChipKeys is the Activity tab's chips, as their ?activity_kind= keys ("" for
// All), in order.
func feedChipKeys(page string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-feed-chip="([a-z_]*)"`).FindAllStringSubmatch(timeline(page), -1) {
		out = append(out, m[1])
	}
	return out
}

// feedIDs is the feed's entries as "<entry kind>:<id>", sorted.
func feedIDs(page string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-timeline-entry="([a-z]+)" data-timeline-(?:item|draft|version|chief)="([^"]+)"`).FindAllStringSubmatch(timeline(page), -1) {
		out = append(out, m[1]+":"+m[2])
	}
	sort.Strings(out)
	return out
}

// TestOfficerActivityChipsFilterByOutcome: Needs you is the escalated item
// and the one waiting on an answer; Did something the done one; Nothing to do
// the no_action one; Posted the sent post; All every one. Each chip is
// checked for what it shows AND what it leaves out. A chip with nothing to
// show is not drawn (with nothing at all, none is); the origin chips' old
// names still open the feed (sent is Posted, the rest All), as does an
// unknown name.
//
// 🔴 RED at origin/main: the chips were Work/Sent/Schedule/Chief/
// Instructions, all drawn, and ?activity_kind=did was All.
func TestOfficerActivityChipsFilterByOutcome(t *testing.T) {
	w := newOutboundWorld(t, true)
	page := func(q string) string { return w.officerPageOf(builtinOfficerID, q) }
	if got := feedChipKeys(page("")); len(got) != 0 {
		t.Fatalf("with no activity the feed draws chips %v; want none", got)
	}

	did := w.claimNewItem("acme.daily-check", "c-did")
	if out := w.call(officers.ToolComplete, `{"item_id":"`+did+`","outcome":"done","summary":"s","headline":"Replied to a comment"}`); isToolErr(out) {
		t.Fatalf("done: %s", out)
	}
	// Only Did something has anything yet.
	if got := strings.Join(feedChipKeys(page("")), ","); got != ",did" {
		t.Fatalf("with one done item the chips are %q; want All and Did something only", got)
	}

	nothing := w.claimNewItem("acme.daily-check", "c-nothing")
	if out := w.call(officers.ToolComplete, `{"item_id":"`+nothing+`","outcome":"no_action","summary":"s","headline":"Checked the queue: nothing new"}`); isToolErr(out) {
		t.Fatalf("no_action: %s", out)
	}
	escalated := w.claimNewItem("acme.weekly-plan", "c-esc")
	if out := w.call(officers.ToolComplete, `{"item_id":"`+escalated+`","outcome":"escalated","summary":"s","headline":"Wants your call on Friday's post",`+
		`"question":"Post the photos on Friday?","why":"It is your call."}`); isToolErr(out) {
		t.Fatalf("escalated: %s", out)
	}
	waiting, _ := w.askOnItem("c-wait", "Which photo goes first?")
	wait := strconv.FormatInt(waiting, 10)
	draft := w.sentPost("Spring sale starts today.", "2122780902921224251")
	posted := "sent:" + strconv.FormatInt(draft, 10)
	// The post's own item, finished by the sent draft (done/done): drawn as
	// the post in All, as the item under Did something.
	var postItem int64
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT officer_item_id FROM plugin_reply_drafts WHERE id = $1`, draft).Scan(&postItem); err != nil {
		t.Fatal(err)
	}
	pi := "item:" + strconv.FormatInt(postItem, 10)

	all := page("")
	if got := strings.Join(feedChipKeys(all), ","); got != ",needs_you,did,nothing,posted" {
		t.Fatalf("the chips are %q; want All, Needs you, Did something, Nothing to do, Posted", got)
	}
	// All: every entry — the type's instructions (written when the world
	// put its charter) have no outcome and no chip, but are kept here.
	everything := []string{"instructions:1", "item:" + did, "item:" + escalated, "item:" + nothing, posted, "working:" + wait}
	for _, c := range []struct {
		q    string
		want []string
	}{
		{"", everything},
		{"?activity_kind=needs_you", []string{"item:" + escalated, "working:" + wait}},
		{"?activity_kind=did", []string{"item:" + did, pi}},
		{"?activity_kind=nothing", []string{"item:" + nothing}},
		{"?activity_kind=posted", []string{posted}},
		// The origin chips' old names, and an unknown one.
		{"?activity_kind=sent", []string{posted}},
		{"?activity_kind=work", everything},
		{"?activity_kind=schedule", everything},
		{"?activity_kind=instructions", everything},
		{"?activity_kind=no-such-kind", everything},
	} {
		rec := w.do("GET", "/officers/"+builtinOfficerID+c.q, "", func(r *http.Request) {
			r.Header.Set("Cookie", sessionCookieFor(w.srv))
			r.Header.Set("Sec-Fetch-Dest", "document")
			r.Header.Set("Sec-Fetch-Mode", "navigate")
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: %d", c.q, rec.Code)
		}
		want := append([]string(nil), c.want...)
		sort.Strings(want)
		if got := feedIDs(rec.Body.String()); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%q shows\n %v\nwant\n %v", c.q, got, want)
		}
	}
	// Each row's outcome chip says how it ended.
	tl := timeline(all)
	for id, want := range map[string]string{did: "did", nothing: "nothing", escalated: "needs_you", wait: "needs_you"} {
		if !strings.Contains(entryOf(tl, id), `data-timeline-outcome="`+want+`"`) {
			t.Errorf("item %s's row is not marked %s:\n%s", id, want, entryOf(tl, id))
		}
	}
	if !strings.Contains(entryOf(tl, nothing), ">Nothing to do</span>") || !strings.Contains(entryOf(tl, escalated), ">Needs you</span>") {
		t.Errorf("the outcome chips' words")
	}
}

// sentPost files a post on X for a new item, has it approved, collected and
// reported sent with ref: the draft's id.
func (w *outboundWorld) sentPost(body, ref string) int64 {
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
	if rec := w.do("POST", "/plugin/v1/drafts/"+strconv.FormatInt(id, 10)+"/result", `{"ok":true,"external_ref":"`+ref+`"}`, bearerTok(w.tok)); rec.Code != http.StatusOK {
		w.t.Fatalf("result: %d %s", rec.Code, rec.Body.String())
	}
	return id
}
