package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
)

// A draft_media PHONE (push.CapDraftMedia; phone_decisions.go phoneView):
// the rule, the text it signs, and what it is refused for. No database.

// TestADraftMediaPhoneIsOfferedOneImageAndTheWholeText: the same drafts on
// an older app and on a draft_media app — one image, a text past the
// notification's 200 characters, both — fall back to review on the older
// one and are approvable on the new one; two images, a video, a text past
// the prompt's limit, a missing medium are review on both.
func TestADraftMediaPhoneIsOfferedOneImageAndTheWholeText(t *testing.T) {
	img := func(ref, ct string) plugins.DraftMedia {
		return plugins.DraftMedia{Ref: ref, SHA256: strings.Repeat("a", 64), ContentType: ct}
	}
	draft := func(body string, media ...plugins.DraftMedia) plugins.Draft {
		d := plugins.Draft{Body: body, Status: plugins.DraftPending}
		for _, m := range media {
			d.MediaRefs = append(d.MediaRefs, m.Ref)
			d.Media = append(d.Media, m)
		}
		return d
	}
	long := strings.Repeat("A post that goes on. ", 12) // 252 runes: past the notification, inside the prompt
	if n := len([]rune(long)); n <= 200 || n > phoneFullTextMax {
		t.Fatalf("fixture: %d runes; want past 200 and within %d", n, phoneFullTextMax)
	}
	atMax := strings.Repeat("x", phoneFullTextMax)
	pastMax := strings.Repeat("x", phoneFullTextMax+1)
	for _, c := range []struct {
		what          string
		d             plugins.Draft
		basic, mediaV string
	}{
		{"a short text", draft("Short and whole."), "", ""},
		{"one image", draft("With a picture.", img("p/one", "image/png")), "it has 1 image", ""},
		{"a long text", draft(long), "it is longer than your phone shows", ""},
		{"a long text and one image", draft(long, img("p/one", "image/jpeg")), "it has 1 image", ""},
		{"the prompt's limit exactly", draft(atMax), "it is longer than your phone shows", ""},
		{"one past the prompt's limit", draft(pastMax), "it is longer than your phone shows", "it is longer than your phone shows"},
		{"two images", draft("Two.", img("p/one", "image/png"), img("p/two", "image/webp")), "it has 2 images", "it has 2 images"},
		{"one video", draft("A clip.", img("p/clip", "video/mp4")), "it has 1 video", "it has 1 video"},
		{"an image not uploaded", plugins.Draft{Body: "Waiting.", Status: plugins.DraftPending, MediaRefs: []string{"p/late"}}, "not every image is uploaded yet", "not every image is uploaded yet"},
	} {
		if got := draftReviewWhy(c.d, basicPhone); got != c.basic {
			t.Errorf("%s on an older app: review %q; want %q", c.what, got, c.basic)
		}
		if got := draftReviewWhy(c.d, draftMediaPhone); got != c.mediaV {
			t.Errorf("%s on a draft_media app: review %q; want %q", c.what, got, c.mediaV)
		}
	}
	if phoneFullTextMax != 897 {
		t.Fatalf("phoneFullTextMax = %d; want 897: the prompt's 1000 less a 101-character title (100 and the cut's \"…\") and the blank line", phoneFullTextMax)
	}
}

// TestTheLongestDraftCardQuestionFitsThePrompt: the card's question at its
// longest — a title cut at its limit (truncate appends "…", so 101
// characters) and a text at phoneFullTextMax — is at most the 1000
// characters the phone's step-up prompt shows whole (muster-android
// StepUpActivity.MAX_CARD), so the owner confirms an Approve on all of it.
func TestTheLongestDraftCardQuestionFitsThePrompt(t *testing.T) {
	title := draftCardTitle(strings.Repeat("W", 300), " (its check lapsed)")
	if n := len([]rune(title)); n != 101 {
		t.Fatalf("the longest card title is %d characters; want 101 (100 and the cut's ellipsis)", n)
	}
	q := phoneCardQuestion(title, strings.Repeat("y", phoneFullTextMax))
	if n := len([]rune(q)); n > 1000 {
		t.Fatalf("the longest draft card's question is %d characters; the phone's prompt shows 1000 whole", n)
	}
}

// TestTheShownTextIsPinned: the exact text a draft_media phone signs with an
// answer that carries what it drew — the app builds the same bytes
// (muster-android DeviceActionMessage.shownText), so this is a wire contract
// pinned as a literal, not read back from the code.
func TestTheShownTextIsPinned(t *testing.T) {
	sd := ShownDraft{BodySHA256: strings.Repeat("1", 64), MediaSHA256: []string{strings.Repeat("2", 64), strings.Repeat("3", 64)}}
	want := "Approve\nmuster-shown-v1\nbody-sha256:" + strings.Repeat("1", 64) + "\nmedia-sha256:" + strings.Repeat("2", 64) + "," + strings.Repeat("3", 64)
	if got := shownAnswerText("Approve", sd); got != want {
		t.Fatalf("shownAnswerText:\n%q\nwant\n%q", got, want)
	}
	if got := shownAnswerText("Reject", ShownDraft{BodySHA256: strings.Repeat("1", 64)}); got != "Reject\nmuster-shown-v1\nbody-sha256:"+strings.Repeat("1", 64)+"\nmedia-sha256:" {
		t.Fatalf("a text-only draft's shown text: %q", got)
	}
}

// TestTheShownHashesMustBeTheCards: what each answer is refused for, by the
// card it answers and the hashes the phone signed it drew.
func TestTheShownHashesMustBeTheCards(t *testing.T) {
	body, img := strings.Repeat("b", 64), strings.Repeat("c", 64)
	shownCard := attention.PhoneDecision{Kind: phoneDecideDraft, Subject: "7", BodySHA256: body, MediaSHA256: []string{img}, Shown: true}
	textCard := attention.PhoneDecision{Kind: phoneDecideDraft, Subject: "8", BodySHA256: body, MediaSHA256: []string{}}
	same := ShownDraft{BodySHA256: body, MediaSHA256: []string{img}}
	for _, c := range []struct {
		what string
		pd   attention.PhoneDecision
		verb string
		sd   ShownDraft
		sent bool
		want string
	}{
		{"a shown card's Approve with its hashes", shownCard, verbApprove, same, true, ""},
		{"a shown card's Approve without them (an older app)", shownCard, verbApprove, ShownDraft{}, false, PhoneDraftShownNeeded},
		{"a shown card's Reject without them", shownCard, verbReject, ShownDraft{}, false, ""},
		{"a shown card's Approve of another text", shownCard, verbApprove, ShownDraft{BodySHA256: strings.Repeat("d", 64), MediaSHA256: []string{img}}, true, PhoneDraftShownOther},
		{"a shown card's Approve of another image", shownCard, verbApprove, ShownDraft{BodySHA256: body, MediaSHA256: []string{strings.Repeat("e", 64)}}, true, PhoneDraftShownOther},
		{"a shown card's Approve with no image named", shownCard, verbApprove, ShownDraft{BodySHA256: body}, true, PhoneDraftShownOther},
		{"a shown card's Reject of another version", shownCard, verbReject, ShownDraft{BodySHA256: strings.Repeat("d", 64)}, true, PhoneDraftShownOther},
		{"a text card's Approve by its button alone", textCard, verbApprove, ShownDraft{}, false, ""},
		{"a text card's Approve with its hashes", textCard, verbApprove, ShownDraft{BodySHA256: body, MediaSHA256: []string{}}, true, ""},
		{"a text card's Approve with a nil media list", textCard, verbApprove, ShownDraft{BodySHA256: body}, true, ""},
		{"a budget card answered with hashes", attention.PhoneDecision{Kind: phoneDecideBudget, Subject: "o"}, verbRaiseHalf, same, true, PhoneDraftShownOther},
	} {
		err := shownRefusal(c.pd, c.verb, c.sd, c.sent)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused %v; want taken", c.what, err)
		case c.want != "" && (err == nil || !errors.Is(err, attention.ErrInvalid) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v; want refused invalid: %q", c.what, err, c.want)
		}
	}
}

// TestTheShownHashesTravelOnlyOnTheSignedContext: what the phone signed it
// drew is read from the context the signed-answer handler built, and from
// nowhere else; a nil one sets nothing.
func TestTheShownHashesTravelOnlyOnTheSignedContext(t *testing.T) {
	if _, ok := shownDraftFrom(context.Background()); ok {
		t.Fatal("a bare context carries shown hashes")
	}
	if _, ok := shownDraftFrom(withShownDraft(context.Background(), nil)); ok {
		t.Fatal("an answer without shown hashes carries some")
	}
	sd := ShownDraft{BodySHA256: strings.Repeat("f", 64)}
	if got, ok := shownDraftFrom(withShownDraft(context.Background(), &sd)); !ok || got.BodySHA256 != sd.BodySHA256 {
		t.Fatalf("the signed answer's hashes: %+v, %v", got, ok)
	}
}

// TestACardsDraftIsNamedOnlyForAShownDraftCard: payload v2's `draft` is a
// shown draft card's hashes, and nothing for any other ask.
func TestACardsDraftIsNamedOnlyForAShownDraftCard(t *testing.T) {
	body, img := strings.Repeat("b", 64), strings.Repeat("c", 64)
	shown := attention.Ask{PhoneDecision: &attention.PhoneDecision{Kind: phoneDecideDraft, Subject: "7", BodySHA256: body, MediaSHA256: []string{img}, Shown: true}}
	if d := phoneDraftOf(shown); d == nil || d.BodySHA256 != body || len(d.Media) != 1 || d.Media[0] != img {
		t.Fatalf("a shown draft card's draft: %+v", d)
	}
	textOnly := attention.Ask{PhoneDecision: &attention.PhoneDecision{Kind: phoneDecideDraft, Subject: "8", BodySHA256: body, Shown: true}}
	if d := phoneDraftOf(textOnly); d == nil || d.Media == nil || len(d.Media) != 0 {
		t.Fatalf("a shown text-only card's draft names media %#v; want an empty list, never null", d)
	}
	for _, a := range []attention.Ask{
		{},
		{PhoneDecision: &attention.PhoneDecision{Kind: phoneDecideDraft, Subject: "9", BodySHA256: body}},
		{PhoneDecision: &attention.PhoneDecision{Kind: phoneDecideBatch, Subject: "b", Shown: true}},
	} {
		if d := phoneDraftOf(a); d != nil {
			t.Errorf("ask %+v names a draft %+v; want none", a.PhoneDecision, d)
		}
	}
}
