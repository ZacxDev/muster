package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// AN OFFICER'S DRAFT ON A draft_media PHONE (push.CapDraftMedia), over real
// Postgres: the outbound world, user 1's phone advertising what the fixture
// says. The post with one image that falls back to review on an older app
// (TestADraftThePhoneCannotShowWholeGetsTheReviewFallback) gets Approve and
// Reject here, its push names the hashes, the phone reads the draft and the
// image through its card, and its Approve is taken only with the hashes it
// drew.

// capsPhone is the world's phone advertising caps; with older, the owner
// also has a second phone whose app advertises nothing.
type capsPhone struct {
	push.Store
	caps  push.Caps
	older bool
}

func (c capsPhone) ForOwner(ctx context.Context, owner int64) ([]push.Device, error) {
	devs, err := c.Store.ForOwner(ctx, owner)
	for i := range devs {
		devs[i].Caps = c.caps
	}
	if c.older && len(devs) > 0 {
		old := devs[0]
		old.ID, old.Caps = old.ID+1000, 0
		old.Sub.Endpoint += "-older"
		devs = append(devs, old)
	}
	return devs, err
}

func newDraftMediaWorld(t *testing.T, caps push.Caps, older bool) *outboundWorld {
	return newPhoneWorld(t, outboundFixture{phoneStore: func(s push.Store) push.Store { return capsPhone{s, caps, older} }})
}

type medium = struct {
	ref, ct string
	b       []byte
}

const (
	mediaPostOne  = "A post with its one picture, approved where it is read."
	mediaPostTwo  = "A post with two pictures, which no phone is offered."
	mediaPostLong = "A text-only post that runs well past what a notification shows. "
)

// TestADraftMediaPhoneApprovesAOneImagePostItDrew: one image, on a phone
// that advertised draft_media: a card with Approve|Reject (CONTROL, the same
// post on an older app, falls back to review); its push names the text's
// and the image's sha256; the phone's Approve WITHOUT the hashes (an older
// app's tap) and WITH another image's are refused, nothing recorded, the
// card open; with the hashes it drew, the draft is approved bound to them.
func TestADraftMediaPhoneApprovesAOneImagePostItDrew(t *testing.T) {
	older := newDraftMediaWorld(t, 0, false)
	ctl := older.readyPost(mediaPostOne, medium{"launch/hero-1", "image/png", outPNGBytes})
	if p := newestOpening(t, older.phone, draftLink(ctl)); p.Ask != nil || len(p.Actions) != 0 || p.Draft != nil {
		t.Fatalf("CONTROL: the post on an older app: ask %+v, %d action(s), draft %+v; want the review fallback", p.Ask, len(p.Actions), p.Draft)
	}

	w := newDraftMediaWorld(t, push.CapDraftMedia, false)
	id := w.readyPost(mediaPostOne, medium{"launch/hero-1", "image/png", outPNGBytes})
	card := w.oneCard(strconv.FormatInt(id, 10))
	p := pushFor(t, w.phone, card.ID)
	if got := strings.Join(buttonsOf(t, p), "|"); got != "Approve|Reject" {
		t.Fatalf("the one-image post's buttons on a draft_media phone: %q; want Approve|Reject", got)
	}
	bodySum, imgSum := sumHex([]byte(mediaPostOne)), sumHex(outPNGBytes)
	if p.Draft == nil || p.Draft.BodySHA256 != bodySum || len(p.Draft.Media) != 1 || p.Draft.Media[0] != imgSum {
		t.Fatalf("the card's push names draft %+v; want body %s and media [%s]", p.Draft, bodySum, imgSum)
	}
	if !card.PhoneDecision.Shown {
		t.Fatal("the card was not filed Shown: its Approve would be taken without the hashes")
	}

	if _, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "Approve", attention.AnswerSource{}); err == nil || !strings.Contains(err.Error(), PhoneDraftShownNeeded) {
		t.Fatalf("an Approve without the hashes the phone drew: %v; want refused %q", err, PhoneDraftShownNeeded)
	}
	other := ShownDraft{BodySHA256: bodySum, MediaSHA256: []string{sumHex(outWebPBytes)}}
	if _, err := w.srv.answerAskFrom(withShownDraft(w.phoneOf(1), &other), card.ID, "Approve", attention.AnswerSource{}); err == nil || !strings.Contains(err.Error(), PhoneDraftShownOther) {
		t.Fatalf("an Approve of another image: %v; want refused %q", err, PhoneDraftShownOther)
	}
	if got := w.oneCard(strconv.FormatInt(id, 10)); got.Status != attention.Open {
		t.Fatalf("after two refused Approves the card is %s; want open", got.Status)
	}
	if d := w.draft(id); d.Status != plugins.DraftPending || w.approvals(id) != 0 {
		t.Fatalf("after two refused Approves the draft is %s with %d approval(s); want pending, none", d.Status, w.approvals(id))
	}

	drew := ShownDraft{BodySHA256: bodySum, MediaSHA256: []string{imgSum}}
	rec, err := w.srv.answerAskFrom(withShownDraft(w.phoneOf(1), &drew), card.ID, "Approve", attention.AnswerSource{})
	if err != nil || rec.Status != attention.Answered {
		t.Fatalf("the phone's Approve of what it drew: %v (%s)", err, rec.Status)
	}
	d := w.draft(id)
	if d.Status != plugins.DraftApproved || d.ApprovedBodySHA256 == nil || *d.ApprovedBodySHA256 != bodySum ||
		len(d.ApprovedMediaSHA256) != 1 || d.ApprovedMediaSHA256[0] != imgSum || w.approvals(id) != 1 {
		t.Fatalf("the draft after the phone's Approve: %s, body %v, media %v, %d approval(s); want approved once, bound to %s and [%s]",
			d.Status, d.ApprovedBodySHA256, d.ApprovedMediaSHA256, w.approvals(id), bodySum, imgSum)
	}
}

// TestWhatADraftMediaPhoneIsNotOffered: on a draft_media phone, two images
// and a text past the prompt's limit still fall back to review, and a text
// past the notification but inside the prompt gets its card; one older app
// beside a draft_media phone makes the one-image post review again.
func TestWhatADraftMediaPhoneIsNotOffered(t *testing.T) {
	w := newDraftMediaWorld(t, push.CapDraftMedia, false)
	two := w.readyPost(mediaPostTwo, medium{"launch/hero-1", "image/png", outPNGBytes}, medium{"launch/hero-2", "image/webp", outWebPBytes})
	tooLong := w.readyPost(strings.Repeat("word ", phoneFullTextMax/5+1)) // 900 characters
	long := w.readyPost(strings.Repeat(mediaPostLong, 4))
	for _, c := range []struct {
		id   int64
		body string
	}{
		{two, "Tap to review it: it has 2 images. Officer marketing:example drafted it."},
		{tooLong, "Tap to review it: it is longer than your phone shows. Officer marketing:example drafted it."},
	} {
		p := newestOpening(t, w.phone, draftLink(c.id))
		if p.Ask != nil || len(p.Actions) != 0 || p.Body != c.body {
			t.Fatalf("draft %d on a draft_media phone: ask %+v, %d action(s), body %q; want the review fallback %q", c.id, p.Ask, len(p.Actions), p.Body, c.body)
		}
	}
	if got := strings.Join(buttonsOf(t, pushFor(t, w.phone, w.oneCard(strconv.FormatInt(long, 10)).ID)), "|"); got != "Approve|Reject" {
		t.Fatalf("a %d-character text on a draft_media phone: %q; want Approve|Reject", len(strings.Repeat(mediaPostLong, 4)), got)
	}

	mixed := newDraftMediaWorld(t, push.CapDraftMedia, true)
	one := mixed.readyPost(mediaPostOne, medium{"launch/hero-1", "image/png", outPNGBytes})
	if p := newestOpening(t, mixed.phone, draftLink(one)); p.Ask != nil || len(p.Actions) != 0 ||
		p.Body != "Tap to review it: it has 1 image. Officer marketing:example drafted it." {
		t.Fatalf("a one-image post to a draft_media phone AND an older one: ask %+v, body %q; want the review fallback", p.Ask, p.Body)
	}
	if left := mixed.openCardsOn(strconv.FormatInt(one, 10)); len(left) != 0 {
		t.Fatalf("an owner with an older app got %d card(s) on the one-image post; want none", len(left))
	}
}

// decisionGet calls a decision route as ctx's principal (the device tier's
// wrapper is held by the route ledgers: TestTheDeviceTierRefusesEveryOtherCredential).
func (w *outboundWorld) decisionGet(ctx context.Context, h http.HandlerFunc, card int64, sum string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/api/device/decisions/x", nil).WithContext(ctx)
	r.SetPathValue("id", strconv.FormatInt(card, 10))
	if sum != "" {
		r.SetPathValue("sha256", sum)
	}
	rec := httptest.NewRecorder()
	h(rec, r)
	return rec
}

// TestThePhoneReadsTheDraftThroughItsOpenCard: GET /api/device/decisions/{id}
// is the card's draft whole (its text and its medium's hash and type), and
// …/media/{sha256} the image's exact bytes; refused for an image the card
// does not bind, another owner's phone, a browser session, stored bytes that
// no longer hash to the card's, and once the card is decided.
func TestThePhoneReadsTheDraftThroughItsOpenCard(t *testing.T) {
	w := newDraftMediaWorld(t, push.CapDraftMedia, false)
	id := w.readyPost(mediaPostOne, medium{"launch/hero-1", "image/png", outPNGBytes})
	card := w.oneCard(strconv.FormatInt(id, 10))
	imgSum := sumHex(outPNGBytes)

	r := w.decisionGet(w.phoneOf(1), w.srv.handleDeviceDecision, card.ID, "")
	var got struct {
		ID    int64  `json:"id"`
		Draft int64  `json:"draft"`
		Body  string `json:"body"`
		Sum   string `json:"body_sha256"`
		Media []struct {
			SHA256      string `json:"sha256"`
			ContentType string `json:"content_type"`
		} `json:"media"`
	}
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.ID != card.ID || got.Draft != id || got.Body != mediaPostOne ||
		got.Sum != sumHex([]byte(mediaPostOne)) || len(got.Media) != 1 || got.Media[0].SHA256 != imgSum || got.Media[0].ContentType != "image/png" {
		t.Fatalf("the card's draft: %d %s", r.Code, r.Body.String())
	}
	img := w.decisionGet(w.phoneOf(1), w.srv.handleDeviceDecisionMedia, card.ID, imgSum)
	if img.Code != http.StatusOK || img.Body.String() != string(outPNGBytes) || img.Header().Get("Content-Type") != "image/png" ||
		img.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(img.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("the card's image: %d %q, headers %v", img.Code, truncate(img.Body.String(), 40), img.Header())
	}

	if r := w.decisionGet(w.phoneOf(1), w.srv.handleDeviceDecisionMedia, card.ID, sumHex(outWebPBytes)); r.Code != http.StatusNotFound {
		t.Fatalf("an image the card does not bind: %d %s; want 404", r.Code, r.Body.String())
	}
	if r := w.decisionGet(w.phoneOf(w.other), w.srv.handleDeviceDecision, card.ID, ""); r.Code != http.StatusNotFound {
		t.Fatalf("another owner's phone reading the card: %d %s; want 404", r.Code, r.Body.String())
	}
	if r := w.decisionGet(w.ownerCtx(), w.srv.handleDeviceDecision, card.ID, ""); r.Code != http.StatusNotFound {
		t.Fatalf("the owner's browser session reading the card: %d %s; want 404 (the device tier only)", r.Code, r.Body.String())
	}

	// The stored bytes changed under the card: never served.
	d := w.draft(id)
	m, _ := d.MediaFor(d.MediaRefs[0])
	w.objects.Seed(m.Key, outWebPBytes)
	if r := w.decisionGet(w.phoneOf(1), w.srv.handleDeviceDecisionMedia, card.ID, imgSum); r.Code != http.StatusConflict || r.Body.String() == string(outWebPBytes) {
		t.Fatalf("an image whose stored bytes no longer hash to the card's: %d; want 409, not served", r.Code)
	}
	w.objects.Seed(m.Key, outPNGBytes)

	// A card withdrawn while its draft still waits (a newer push replaced
	// it): the draft is pending and unchanged, and the route still refuses.
	if _, err := w.srv.cancelAsk(w.ownerCtx(), card.ID); err != nil {
		t.Fatal(err)
	}
	if d := w.draft(id); d.Status != plugins.DraftPending {
		t.Fatalf("fixture: the draft is %s after its card was withdrawn; want pending", d.Status)
	}
	for _, h := range []http.HandlerFunc{w.srv.handleDeviceDecision, w.srv.handleDeviceDecisionMedia} {
		r := w.decisionGet(w.phoneOf(1), h, card.ID, imgSum)
		if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), PhoneDecisionClosed) {
			t.Fatalf("a withdrawn card on a pending draft: %d %s; want 409 %q", r.Code, r.Body.String(), PhoneDecisionClosed)
		}
	}
	// A fresh card on the same draft, rejected from the phone.
	again := w.draft(id)
	if !w.srv.fileDraftCard(1, again, "", w.srv.ownerPhoneView(1)) {
		t.Fatal("the draft's card could not be filed again")
	}
	card = w.oneCard(strconv.FormatInt(id, 10))
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "Reject", attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's Reject: %v", err)
	}
	if r := w.decisionGet(w.phoneOf(1), w.srv.handleDeviceDecision, card.ID, ""); r.Code != http.StatusConflict {
		t.Fatalf("the card after its Reject: %d %s; want 409", r.Code, r.Body.String())
	}
	if r := w.decisionGet(w.phoneOf(1), w.srv.handleDeviceDecisionMedia, card.ID, imgSum); r.Code != http.StatusConflict {
		t.Fatalf("the image after the card's Reject: %d %s; want 409", r.Code, r.Body.String())
	}
}
