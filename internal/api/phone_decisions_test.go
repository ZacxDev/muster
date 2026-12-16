package api

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/redact"
)

// A DECISION PUSHES A BUTTON (phone_decisions.go): the ledger, pinned as
// literals, both directions.

// TestEveryDecidingPushCarriesAButtonRow: every path officerPushes marks as a
// decision has a row in officerPushButtons — buttons, or a named reason it has
// none — and no information path has one. The rows are pinned whole, so a
// button renamed, dropped or added, and an exception added, fails here; the
// set of exceptions is exactly the cap hold and the content policy's
// auto-start (a start already made, whose stop switch is a page's).
func TestEveryDecidingPushCarriesAButtonRow(t *testing.T) {
	want := map[officerPush]string{
		"ask":               "<the question's options>|Dismiss",
		"escalation":        "<the question's options>|Dismiss",
		"connector_request": "Approve|Deny",
		"draft":             "Approve|Reject",
		"outreach_batch":    "Approve all",
		"draft_retrying":    "Stop retrying",
		"draft_retry_ended": "Retry now",
		"budget":            "+50% today|Keep paused",
		"cap_hold":          "",
		"restart_held":      "Continue|Keep held",
		"dispatch_card":     "Approve and start|Don't start",
		"auto_start":        "",
	}
	for k, decides := range officerPushes {
		row, ok := officerPushButtons[k]
		switch {
		case !decides && ok:
			t.Errorf("information path %q has a button row %+v: an FYI push carries no button", k, row)
		case !decides:
		case !ok:
			t.Errorf("deciding path %q has no row in officerPushButtons: give it a button, or name why it has none", k)
		case len(row.Buttons) == 0 && strings.TrimSpace(row.None) == "":
			t.Errorf("deciding path %q has no button and names no reason", k)
		case len(row.Buttons) > 0 && row.None != "":
			t.Errorf("deciding path %q has buttons %v AND an exception %q", k, row.Buttons, row.None)
		case strings.Join(row.Buttons, "|") != want[k]:
			t.Errorf("deciding path %q carries %q, want %q", k, strings.Join(row.Buttons, "|"), want[k])
		}
	}
	if got := slices.Sorted(maps.Keys(officerPushButtons)); !slices.Equal(got, slices.Sorted(maps.Keys(want))) {
		t.Errorf("officerPushButtons has rows %v, want exactly %v", got, slices.Sorted(maps.Keys(want)))
	}
	var none []officerPush
	for k, row := range officerPushButtons {
		if row.None != "" {
			none = append(none, k)
		}
	}
	slices.Sort(none)
	if !slices.Equal(none, []officerPush{officerPushAutoStart, officerPushCapHold}) {
		t.Errorf("the paths with no button are %v, want exactly [auto_start cap_hold]", none)
	}
	for _, k := range []officerPush{officerPushDispatchCard, officerPushDraft} {
		if officerPushButtons[k].Fewer == "" {
			t.Errorf("%s: its fewer-buttons case (a team's card; a draft the phone cannot show whole) is not named", k)
		}
	}
}

// TestTheDraftMediaRule is the owner's rule, at a phone that shows one image:
// none or one image, Approve; two images or any video, no Approve; text not
// shown whole, no Approve. An older app shows NO image (basicPhone, pinned):
// one image is no Approve either; a draft_media app shows one.
func TestTheDraftMediaRule(t *testing.T) {
	for _, c := range []struct {
		shown          bool
		images, videos int
		want           bool
	}{
		{true, 0, 0, true},
		{true, 1, 0, true},
		{true, 2, 0, false},
		{true, 0, 1, false},
		{true, 1, 1, false},
		{true, 3, 0, false},
		{false, 0, 0, false},
		{false, 1, 0, false},
	} {
		if got := draftApprovableOnPhone(c.shown, c.images, c.videos, 1); got != c.want {
			t.Errorf("a phone that shows 1 image, text shown %v, %d image(s), %d video(s): Approve %v, want %v", c.shown, c.images, c.videos, got, c.want)
		}
	}
	if basicPhone.images != 0 || basicPhone.full {
		t.Fatalf("an older app's view %+v: it draws no image and only the notification's body", basicPhone)
	}
	if draftApprovableOnPhone(true, 1, 0, basicPhone.images) || !draftApprovableOnPhone(true, 0, 0, basicPhone.images) {
		t.Fatal("an older app: a draft with one image must not be approvable, one with none must")
	}
	if draftMediaPhone.images != 1 || !draftMediaPhone.full {
		t.Fatalf("a draft_media app's view %+v: it draws one image and the whole text", draftMediaPhone)
	}
	if !draftApprovableOnPhone(true, 1, 0, draftMediaPhone.images) || draftApprovableOnPhone(true, 2, 0, draftMediaPhone.images) {
		t.Fatal("a draft_media app: one image is approvable, two are not")
	}
}

// TestADraftsTextIsShownWholeOrNotApprovable: a short post is shown whole —
// every word, blank lines between paragraphs dropped; a text past the phone's
// body limit, a blank one, and one a secret scan would redact are not.
func TestADraftsTextIsShownWholeOrNotApprovable(t *testing.T) {
	short := "Muster ships buttons on the phone.\n\nApprove a post where you read it."
	if !pushShowsWhole(short) {
		t.Errorf("a %d-character post in two paragraphs is not shown whole", len(short))
	}
	long := strings.Repeat("A long post that goes on. ", 9)
	if pushShowsWhole(long) {
		t.Errorf("a %d-character post is shown whole on a %d-character body", len([]rune(long)), 200)
	}
	if pushShowsWhole("   ") {
		t.Error("a blank text is shown whole")
	}
	secretShaped := "Our key is ghp_" + strings.Repeat("A1b2", 9) + " for now"
	if redact.Secrets(secretShaped) == secretShaped {
		t.Fatal("control: the fixture is not one the secret scan redacts")
	}
	if pushShowsWhole(secretShaped) {
		t.Error("a text a secret scan redacts is shown whole: the phone would show another text than the one approved")
	}
}

// TestAStepUpCardSaysTheDraftWasDecidedOnThePhone: a step-up card settled by
// a draft decided elsewhere names the door — the phone's decision card
// included, which used to read "elsewhere".
func TestAStepUpCardSaysTheDraftWasDecidedOnThePhone(t *testing.T) {
	approved, rejected := plugins.Draft{Status: plugins.DraftApproved}, plugins.Draft{Status: plugins.DraftRejected}
	for _, c := range []struct {
		d    plugins.Draft
		via  string
		want string
	}{
		{approved, plugins.DraftViaPhone, "Approved on your phone"},
		{rejected, plugins.DraftViaPhone, "Rejected on your phone"},
		{approved, plugins.DraftViaBrowser, "Approved in the web UI"},
		{rejected, plugins.DraftViaMCP, "Rejected through a session's request"},
		{approved, "a-door-not-named", "Approved elsewhere"},
	} {
		if got := stepUpDraftAnswer(c.d, c.via); got != c.want {
			t.Errorf("decided %s via %q: %q; want %q", c.d.Status, c.via, got, c.want)
		}
	}
}
