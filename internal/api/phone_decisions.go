package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/redact"
)

// ---------------------------------------------------------------------------
// BUTTONS ON THE PHONE FOR EVERY DECISION AN OFFICER PUSHES (operator
// decision: a push that asks the owner to decide carries at least one button
// that DOES something, not only Open; docs/push.md "Buttons on the phone").
//
// The paired phone's app draws buttons for two payload shapes only: an
// attention ask's options (each a signed ask_answer of that option's exact
// text) and a connector request's Approve and Deny. It has no generic
// "button → route" action, so a decision that is not an ask gets its buttons
// the one way the app already draws them: muster files a PHONE DECISION CARD
// — an ask, muster's own, whose options are the buttons and whose
// attention.PhoneDecision names the one decision each option takes, bound to
// what the notification showed — and pushes it in place of the plain
// notification. Its tap opens the subject's own card, as before.
//
// 🔴 THE ONE DOOR IS THE PHONE'S SIGNED ACTION. A card is decided only by a
// tap its owner's paired phone signed with its step-up key
// (handleDeviceAskAnswer: withVerifiedDeviceAction, the device principal) —
// never by a browser answer, an MCP attention_answer, an agent's or a hook's
// token: those are refused before anything is recorded, and the card stays
// open. The browser decides on the subject's own card, as it always has; so
// the card is not listed on the Asks page (attentionItemsWith), which lists
// the subject already.
//
// 🔴 ONE DECISION, THE CARD'S OWN PATH. Each verb calls the function the
// subject's card calls (decideDraftAs, decideBatchAs, retryAs, the raise's
// store call, the lifecycle restart), with the same checks — so a phone can
// do nothing the card cannot.
//
// 🔴 ONCE. The answer is recorded FIRST (the store's open-only update), then
// the decision made: a double tap's second answer finds the card answered and
// is refused (not_open); it decides nothing.
//
// 🔴 NEVER WHAT THE PHONE DID NOT SHOW. A draft's Approve binds the body and
// media hashes its notification was built from (plugins.DraftDecision: the
// store refuses a mismatch under its row lock); a batch's "Approve all" its
// batch hash and its entries (plugins.BatchDecision). And Approve is offered
// only when the notification shows the whole draft: every word of its text,
// and no more images than the phone shows (phoneView) and no video.
// A draft it cannot show whole gets the REVIEW FALLBACK (draftReviewWhy): no
// button, never a Reject-only card, and a notification whose tap opens the
// draft's card to review it. A card filed for a draft_media phone (Shown)
// takes its Approve only with the hashes the phone signed it drew
// (shownRefusal), so the signature covers the image and the text it showed.
// ---------------------------------------------------------------------------

// The kinds of phone decision card (attention.PhoneDecision.Kind).
const (
	phoneDecideDraft       = "draft"
	phoneDecideBatch       = "batch"
	phoneDecideBudget      = "budget"
	phoneDecideRestartHeld = "restart_held"
	phoneDecideRetrying    = "retrying"
	phoneDecideRetryEnded  = "retry_ended"
)

// The verbs a card's option takes (attention.PhoneDecision.Verbs).
const (
	verbApprove      = "approve"
	verbReject       = "reject"
	verbApproveAll   = "approve_all"
	verbRaiseHalf    = "raise_half"
	verbKeep         = "keep"
	verbRestart      = "restart"
	verbStopRetrying = "stop_retrying"
	verbRetry        = "retry"
)

// The buttons, as the phone draws them (the options' exact text).
const (
	PhoneApprove      = "Approve"
	PhoneReject       = "Reject"
	PhoneApproveAll   = "Approve all"
	PhoneRaiseHalf    = "+50% today"
	PhoneKeepPaused   = "Keep paused"
	PhoneContinue     = "Continue"
	PhoneKeepHeld     = "Keep held"
	PhoneStopRetrying = "Stop retrying"
	PhoneRetryNow     = "Retry now"
)

// phoneCardLabel is the asker label of a phone decision card: muster's own.
const phoneCardLabel = "muster"

// PhoneDecisionPhoneOnly is the refusal of an answer to a phone decision card
// from any door but the owner's paired phone.
const PhoneDecisionPhoneOnly = "This is answered from your paired phone's notification. In muster, decide it on its own card."

// phoneView is what an owner's paired phones show of an officer's draft on
// its phone decision card: how many of its images, and how much of its text.
// Every paired phone of an owner is sent the same payload v2, so muster
// offers what the LEAST capable one shows (ownerPhoneView).
type phoneView struct {
	// images is how many of a draft's images the phone draws.
	images int
	// full: the phone fetches the draft whole and draws it (its text, its one
	// image), checking both against the card's hashes, and signs those
	// hashes with its Approve (push.CapDraftMedia; the card's
	// attention.PhoneDecision.Shown). Its text is shown whole up to
	// phoneFullTextMax rather than the notification's push.MaxNativeBody.
	full bool
}

// basicPhone is an app that draws payload v2's own lines and no image: an
// app that advertised nothing (every release before draft_media).
var basicPhone = phoneView{}

// draftMediaPhone is an app that advertised push.CapDraftMedia: it draws a
// draft's one image and its whole text (owner decision 2026-12-12, "App
// update + Review fallback"), so a post with one image (and no video) gets
// Approve and Reject too (draftApprovableOnPhone, TestTheDraftMediaRule).
var draftMediaPhone = phoneView{images: 1, full: true}

// phonePromptMax is the most of a card's text the phone's step-up prompt
// shows before it cuts (muster-android StepUpActivity.MAX_CARD, 1000 code
// points): the prompt shows the card's question — its title, a blank line,
// the draft's text (phoneDecisionConfirms) — and is where the owner confirms
// the Approve, so a draft_media phone's text limit is what fits there whole.
// ⚠ RAISE BOTH TOGETHER.
const phonePromptMax = 1000

// draftCardTitleMax is the longest title a draft's card can have, in runes:
// what draftCardTitle (truncate to push.MaxNativeTitle, which appends "…"
// past it) returns for the longest input — MaxNativeTitle + 1. Measured from
// truncate itself, so a change to it moves this limit with it.
var draftCardTitleMax = utf8.RuneCountInString(truncate(strings.Repeat("x", push.MaxNativeTitle+1), push.MaxNativeTitle))

// phoneFullTextMax is the longest draft text a draft_media phone is offered
// Approve on: the prompt's limit less the longest title and the blank line
// between them (phoneCardQuestion), so the whole question fits the prompt.
var phoneFullTextMax = phonePromptMax - draftCardTitleMax - len("\n\n")

// draftCardTitle is the title of officer draft's card: who drafted it, the
// question, and note (a lapsed check's), cut to the notification's title.
func draftCardTitle(who, note string) string {
	return truncate(who+" drafted this. Send it?"+note, push.MaxNativeTitle)
}

// ownerPhoneView is what owner's paired phones show: draftMediaPhone when
// they have at least one and every one advertised push.CapDraftMedia,
// basicPhone otherwise (no push service, a store that cannot be read, no
// paired phone, or one older app among them). A TEAM is basicPhone without
// a read: no phone decision card is filed for a team's officer
// (fileDecisionCard), and its pushes reach its members' phones, not its own.
func (s *Server) ownerPhoneView(owner int64) phoneView {
	if s.ext.Push == nil || owner <= 0 || s.ownerIsTeam(s.attentionPrincipal(context.Background(), owner), owner) {
		return basicPhone
	}
	devs, err := s.ext.Push.Store().ForOwner(context.Background(), owner)
	if err != nil {
		s.logger.Printf("push: owner %d: read paired phones for a draft's card (showing it as to an older app): %v", owner, err)
		return basicPhone
	}
	if push.AllNativeHave(devs, push.CapDraftMedia) {
		return draftMediaPhone
	}
	return basicPhone
}

// phoneRaiseShare is "+50% today": half of one day's budget, for today only.
const phoneRaiseShare = 0.5

// phoneButtons is one deciding path's row in officerPushButtons: the buttons
// its notification carries on the phone (an ask's own options are named, not
// spelled), or why it carries none.
type phoneButtons struct {
	// Buttons are its acting buttons, in order. Open is never one: a tap on
	// the notification opens its card on every path.
	Buttons []string
	// None is why the path carries NO acting button: an exception, named.
	None string
	// Fewer names the cases of the path that carry fewer buttons than
	// Buttons, and why.
	Fewer string
}

// officerPushButtons is THE LEDGER of the rule "a decision pushes a button":
// every path officerPushes marks as deciding has a row — its buttons, or the
// named reason it has none — and no information path has one
// (TestEveryDecidingPushCarriesAButton holds both directions, and each row's
// buttons against the payload its path really sends).
//
// Every row holds for a PERSON's officer. A TEAM's officer's pushes go to
// each of its operators and managers and are decided by a manager in muster:
// no phone decision card is filed for them (fileDecisionCard), so they carry
// the buttons they carried before.
var officerPushButtons = map[officerPush]phoneButtons{
	officerPushAsk:              {Buttons: []string{"<the question's options>", "Dismiss"}},
	officerPushEscalation:       {Buttons: []string{"<the question's options>", "Dismiss"}},
	officerPushConnectorRequest: {Buttons: []string{"Approve", "Deny"}, Fewer: "a request muster will not approve as it stands: Deny alone (push.ConnectorActions)"},
	officerPushDraft: {Buttons: []string{PhoneApprove, PhoneReject},
		Fewer: "a draft the notification cannot show whole — its text cut, an image the phone does not show (phoneView: none on an older app, one on a draft_media app), any video, a medium not uploaded, or a check pending: the review fallback, no button (the app has no button that opens a page), and its tap opens the draft's card to review it (draftReviewWhy)"},
	officerPushOutreachBatch: {Buttons: []string{PhoneApproveAll},
		Fewer: "a batch with an entry its plugin has not checked yet: no button, its tap opens the batch to tick it"},
	officerPushDraftRetrying: {Buttons: []string{PhoneStopRetrying}},
	officerPushDraftRetryEnded: {Buttons: []string{PhoneRetryNow},
		Fewer: "a chain that ended at its expiry: nothing is left to retry, so no button"},
	officerPushBudget: {Buttons: []string{PhoneRaiseHalf, PhoneKeepPaused}},
	officerPushCapHold: {None: "no action lifts it: HQ refuses the escalation and muster retries it every pass by itself; " +
		"the officer's page has no control for it either, so its tap opens that page to read why"},
	officerPushRestartHeld: {Buttons: []string{PhoneContinue, PhoneKeepHeld}},
	// An auto-start (content_policy_host.go) has already started: what is
	// left to decide is whether the policy keeps starting more, and its stop
	// switch — Disable — is the policies page's, which no phone action reaches
	// yet; its tap opens that page, at the policy (officerDecisionCard).
	officerPushAutoStart: {None: "the start already happened; its one stop switch, Disable the policy, is on the policies page and no " +
		"signed phone action reaches it, so its tap opens that page at the policy"},
	officerPushDispatchCard: {Buttons: []string{approveLabel, declineLabel},
		Fewer: "a TEAM's dispatch card: no button — every phone door refuses its answer (refuseTeamDispatchCardOnPhone: a team's agent start is approved in muster in a browser, with a fresh sign-in), so its tap opens the card to review it"},
}

// decisionCard is one phone decision card to file.
type decisionCard struct {
	owner   int64
	push    officerPush
	ref     officerCardRef
	title   string
	text    string
	options []string
	pd      attention.PhoneDecision
	until   time.Time
}

// fileDecisionCard files card c and pushes it to its owner's devices: its
// options as the phone's buttons, its title and text, a tap opening its
// subject's card. Any open card on the same subject is withdrawn first (one
// card per subject: the newest notification is the one that decides). false,
// with nothing pushed, when no card can be filed — no attention store, a
// TEAM's officer, a store that refused it — and the caller pushes as before.
func (s *Server) fileDecisionCard(c decisionCard) bool {
	if s.ext.Attention == nil || c.owner <= 0 || len(c.options) == 0 {
		return false
	}
	ctx := s.attentionPrincipal(context.Background(), c.owner)
	if s.ownerIsTeam(ctx, c.owner) {
		return false
	}
	s.settlePhoneDecisions(ctx, c.owner, c.pd.Subject, c.pd.Kind)
	timeout := time.Until(c.until)
	switch {
	case c.until.IsZero():
		timeout = attention.DefaultTimeout
	case timeout < attention.MinTimeout:
		return false
	}
	pd := c.pd
	a, err := s.ext.Attention.Create(ctx, attention.New{
		Asker:    attention.Asker{System: true, Label: phoneCardLabel},
		Question: phoneCardQuestion(c.title, c.text), Options: c.options, Timeout: timeout, PhoneDecision: &pd,
	})
	if err != nil {
		s.logger.Printf("push: %s card for owner %d (%s %s) not filed, pushed without buttons: %v", c.push, c.owner, pd.Kind, pd.Subject, err)
		return false
	}
	key := attentionAskKey(a.ID)
	if s.officerPushSends(c.push, c.owner, attentionTag(key)) {
		s.attentionNotify(c.owner, phoneCardItem(s.askPushItem(ctx, a), c))
	}
	return true
}

// phoneCardQuestion is a card's question as its ask stores it: the title,
// then the text.
func phoneCardQuestion(title, text string) string {
	if text == "" {
		return title
	}
	return title + "\n\n" + text
}

// phoneCardItem is card c's ask item made into its notification: its options
// as its only buttons, its title, its text, its subject's card.
func phoneCardItem(it attentionItem, c decisionCard) attentionItem {
	it.Options, it.suggestions = c.options, nil
	it.noActions, it.optionsOnly = false, true
	it.pushTitle, it.pushText = c.title, c.text
	it.pushURL = officerDecisionCard(c.push, c.ref)
	return it
}

// settlePhoneDecisions withdraws owner's open phone decision cards about
// subject of any of kinds: the subject was decided (or moved) on another
// door, so the phone's buttons would decide nothing — and its notification
// goes. One read of the owner's open asks, whatever the kinds.
func (s *Server) settlePhoneDecisions(ctx context.Context, owner int64, subject string, kinds ...string) {
	if s.ext.Attention == nil || owner <= 0 {
		return
	}
	octx := s.attentionPrincipal(context.WithoutCancel(ctx), owner)
	open, err := s.ext.Attention.Open(octx)
	if err != nil {
		s.logger.Printf("push: owner %d: read open cards to withdraw %v %s: %v", owner, kinds, subject, err)
		return
	}
	for _, a := range open {
		if pd := a.PhoneDecision; pd != nil && pd.Subject == subject && slices.Contains(kinds, pd.Kind) {
			if _, err := s.cancelAsk(octx, a.ID); err != nil && !errors.Is(err, attention.ErrNotOpen) {
				s.logger.Printf("push: owner %d: withdraw card %d (%s %s): %v", owner, a.ID, pd.Kind, subject, err)
			}
		}
	}
}

// phoneRefusal is a phone decision that was refused after its card was
// answered: the sentence the phone shows (askActionResult).
type phoneRefusal struct{ msg string }

func (e phoneRefusal) Error() string { return e.msg }

// phoneDecisionAnswer is answerAskFrom's step for a phone decision card:
// handled false for any other ask. For a card: refused, unrecorded, from any
// door but the owner's signed phone action (PhoneDecisionPhoneOnly) and for
// an answer that is not one of its buttons; otherwise the answer is recorded
// (the claim: once) and THEN its decision made — rec is the answered card,
// and err a phoneRefusal when the decision was refused.
func (s *Server) phoneDecisionAnswer(ctx context.Context, id int64, answer string, src attention.AnswerSource) (handled bool, rec attention.Ask, err error) {
	if s.ext.Attention == nil {
		return false, rec, nil
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.PhoneDecision == nil {
		return false, rec, nil
	}
	p, ok := authz.From(ctx)
	if _, signed := verifiedDeviceActionAt(ctx); !signed || !ok || p.Via != authz.ViaDevice || p.Team || src.ViaSession() || a.Owner != p.UserID {
		return true, a, fmt.Errorf("%w: %s", attention.ErrInvalid, PhoneDecisionPhoneOnly)
	}
	if a.Status != attention.Open {
		return true, a, attention.ErrNotOpen
	}
	verb := a.PhoneDecision.Verb(a.Options, answer)
	if verb == "" {
		return true, a, fmt.Errorf("%w: answer with one of its buttons", attention.ErrInvalid)
	}
	// 🔴 NEVER WHAT THE PHONE DID NOT DRAW: the hashes its signature covered
	// are the card's, and a Shown card's Approve carries them — refused
	// before anything is recorded, so the card stays open.
	sd, sent := shownDraftFrom(ctx)
	if err := shownRefusal(*a.PhoneDecision, verb, sd, sent); err != nil {
		return true, a, err
	}
	rec, err = s.ext.Attention.Answer(ctx, id, answer)
	if err != nil {
		if errors.Is(err, attention.ErrNotOpen) {
			rec, _ = s.ext.Attention.Get(ctx, id)
		}
		return true, rec, err
	}
	s.answerRecorded(ctx, rec)
	if derr := s.phoneDecide(ctx, rec, *a.PhoneDecision, verb); derr != nil {
		s.logger.Printf("push: phone decision %d (%s %s %s) refused: %v", id, a.PhoneDecision.Kind, a.PhoneDecision.Subject, verb, derr)
		return true, rec, derr
	}
	s.logger.Printf("push: phone decision %d: %s %s %s by user %d", id, a.PhoneDecision.Kind, a.PhoneDecision.Subject, verb, p.UserID)
	return true, rec, nil
}

// phoneDecide makes card a's decision verb, through the subject's own card's
// path. A refusal is a phoneRefusal carrying that path's own sentence.
func (s *Server) phoneDecide(ctx context.Context, a attention.Ask, pd attention.PhoneDecision, verb string) error {
	via := plugins.DraftDecisionSource{Via: plugins.DraftViaPhone}
	draft := func() (int64, error) {
		id, err := strconv.ParseInt(pd.Subject, 10, 64)
		if err != nil || id <= 0 {
			return 0, phoneRefusal{"No such draft."}
		}
		return id, nil
	}
	refused := func(r *draftRefusal) error {
		if r == nil {
			return nil
		}
		return phoneRefusal{r.msg}
	}
	switch {
	case verb == verbKeep:
		// "Keep paused", "Keep held": the owner decided to leave it as it is.
		return nil
	case pd.Kind == phoneDecideDraft && verb == verbApprove:
		id, err := draft()
		if err != nil {
			return err
		}
		media := pd.MediaSHA256
		if media == nil {
			media = []string{}
		}
		_, r := s.decideDraftAs(ctx, id, plugins.DraftDecision{Approve: true, Via: via, BodySHA256: pd.BodySHA256, MediaSHA256: media})
		return refused(r)
	case pd.Kind == phoneDecideDraft && verb == verbReject, pd.Kind == phoneDecideRetrying && verb == verbStopRetrying:
		id, err := draft()
		if err != nil {
			return err
		}
		_, r := s.decideDraftAs(ctx, id, plugins.DraftDecision{Approve: false, Via: via})
		return refused(r)
	case pd.Kind == phoneDecideRetryEnded && verb == verbRetry:
		id, err := draft()
		if err != nil {
			return err
		}
		_, r := s.retryAs(ctx, id, via)
		return refused(r)
	case pd.Kind == phoneDecideBatch && verb == verbApproveAll:
		_, r := s.decideBatchAs(ctx, pd.Subject, plugins.BatchDecision{BatchSHA256: pd.BatchSHA256, Approve: pd.Approve, Via: via})
		return refused(r)
	case pd.Kind == phoneDecideBudget && verb == verbRaiseHalf:
		return s.phoneRaiseCap(ctx, a.Owner, pd.Subject)
	case pd.Kind == phoneDecideRestartHeld && verb == verbRestart:
		return s.phoneRestart(ctx, a.Owner, pd.Agent)
	}
	return phoneRefusal{"muster does not know that decision."}
}

// --- an officer's draft ---------------------------------------------------------

// draftApprovableOnPhone reports whether a draft whose notification shows
// text whole (shown) with images images and videos videos may be approved
// from the phone, which shows shownImages images: its whole text, and no
// medium the phone does not show — so never a video, and never more images
// than it shows.
func draftApprovableOnPhone(shown bool, images, videos, shownImages int) bool {
	return shown && videos == 0 && images <= shownImages
}

// draftMediaCounts is d's media as images and videos (a ref with no upload
// counts as an image: it is not shown either).
func draftMediaCounts(d plugins.Draft) (images, videos int) {
	for _, r := range d.MediaRefs {
		if m, ok := d.MediaFor(r); ok && strings.HasPrefix(strings.ToLower(m.ContentType), "video/") {
			videos++
			continue
		}
		images++
	}
	return images, videos
}

// showsWhole reports whether a phone of view v shows text whole: within the
// notification's body (pushShowsWhole) for a basic phone; for a draft_media
// phone, which fetches the text and draws it, every word within
// phoneFullTextMax and nothing a secret scan would hide.
func (v phoneView) showsWhole(text string) bool {
	if !v.full {
		return pushShowsWhole(text)
	}
	return strings.TrimSpace(text) != "" && redact.Secrets(text) == text && utf8.RuneCountInString(text) <= phoneFullTextMax
}

// pushShowsWhole reports whether text, as a phone decision card's body, is
// shown whole on the phone: every word of it, in order (the body is drawn
// one line per line, blank lines dropped), nothing a secret scan would hide,
// within the phone's body limit (push.MaxNativeBody, which the app enforces
// again in code points).
func pushShowsWhole(text string) bool {
	if strings.TrimSpace(text) == "" || redact.Secrets(text) != text {
		return false
	}
	body := attentionPushBody(attentionItem{Kind: attentionKindAsk, optionsOnly: true, pushText: text})
	return utf8.RuneCountInString(body) <= push.MaxNativeBody && slices.Equal(strings.Fields(body), strings.Fields(text))
}

// draftReviewWhy is why officer draft d cannot be decided from its
// notification on a phone of view v — the phone cannot show all of it — or
// "" when it can (its
// whole text, no medium the phone does not show, nothing pending). A draft
// with a reason gets the REVIEW FALLBACK (owner decision, 2026-12-12): no
// button at all, never a Reject-only card, and a notification whose own tap
// opens the draft's card to review it (officerDraftReviewBody).
//
// Why no "Review" BUTTON: every button the paired phone's app draws is a
// signed POST (an ask's ask_answer or ask_dismiss, a connector request's
// Approve or Deny) behind its step-up prompt; it has no button that opens a
// page. Opening the card is the notification's tap (its payload `url`), so
// that tap IS the review action. A draft_media app (phoneView) draws a
// one-image post and a longer text, so fewer drafts fall back to review there.
func draftReviewWhy(d plugins.Draft, v phoneView) string {
	images, videos := draftMediaCounts(d)
	shown := v.showsWhole(d.Body)
	if draftApprovableOnPhone(shown, images, videos, v.images) && !d.AwaitingCheck() && len(d.MissingMedia()) == 0 {
		return ""
	}
	switch {
	case d.AwaitingCheck():
		return "its plugin checks it first"
	case len(d.MissingMedia()) > 0:
		return "not every image is uploaded yet"
	case videos > 0 && images > 0:
		return "it has " + plural(images, "image") + " and " + plural(videos, "video")
	case videos > 0:
		return "it has " + plural(videos, "video")
	case images > v.images:
		return "it has " + plural(images, "image")
	case !shown:
		return "it is longer than your phone shows"
	}
	return "your phone cannot show all of it"
}

// officerDraftReviewBody is the review fallback's notification body for
// officer's draft, the phone cannot show all of which (why, from
// draftReviewWhy): the review cue first, so a cut body keeps it.
func officerDraftReviewBody(officer, why string) string {
	return truncate("Tap to review it: "+why+". Officer "+officer+" drafted it.", draftPushBodyMax)
}

// fileDraftCard files officer draft d's phone decision card: its exact text,
// Approve (bound to the text and media it was built from) and Reject. A draft
// the notification cannot show whole (draftReviewWhy) gets NO card — any
// open card on it is withdrawn — and false: the caller pushes the review
// fallback, whose tap opens the draft's card. note (a lapsed check's) follows
// the title. false: push as before.
//
// view is what the owner's phones show (ownerPhoneView), decided ONCE per
// push by the caller, which judges the review fallback's text on the same
// view: a card and a fallback never disagree about one draft.
func (s *Server) fileDraftCard(owner int64, d plugins.Draft, note string, view phoneView) bool {
	if d.Officer == nil || d.Status != plugins.DraftPending {
		return false
	}
	subject := strconv.FormatInt(d.ID, 10)
	if draftReviewWhy(d, view) != "" {
		// The newest notification is the one that decides: an older card's
		// Approve must not outlive a push that says review it.
		s.settlePhoneDecisions(context.Background(), owner, subject, phoneDecideDraft)
		return false
	}
	who := draftWho(plugins.DraftCard{Draft: d, OfficerDisplay: s.officerDisplayName(owner, *d.Officer)})
	return s.fileDecisionCard(decisionCard{owner: owner, push: officerPushDraft, ref: officerCardRef{ID: subject},
		title: draftCardTitle(who, note), text: d.Body, until: d.ExpiresAt,
		options: []string{PhoneApprove, PhoneReject},
		pd: attention.PhoneDecision{Kind: phoneDecideDraft, Subject: subject, Officer: *d.Officer, Verbs: []string{verbApprove, verbReject},
			BodySHA256: sha256Hex(d.Body), MediaSHA256: d.MediaSHA256(), Shown: view.full}})
}

// phoneDraftOf is card a's draft as a draft_media phone checks it (payload
// v2's `draft`), or nil for every other ask: a phone decision card on an
// officer's draft filed Shown.
func phoneDraftOf(a attention.Ask) *push.V2Draft {
	pd := a.PhoneDecision
	if pd == nil || pd.Kind != phoneDecideDraft || !pd.Shown {
		return nil
	}
	return &push.V2Draft{BodySHA256: pd.BodySHA256, Media: append([]string{}, pd.MediaSHA256...)}
}

// ShownDraft is what a draft_media phone signs it drew with an answer to a
// draft's card (the signed answer's `shown`): the sha256 of the text and of
// each medium, as it computed them over what it drew, in the draft's order.
type ShownDraft struct {
	BodySHA256  string   `json:"body_sha256"`
	MediaSHA256 []string `json:"media_sha256"`
}

// shownDraftKey carries, on a signed answer's context, the ShownDraft its
// signature covered — set only by handleDeviceAskAnswer, after the signature
// over shownAnswerText verified. Never read from a header or a form.
type shownDraftKey struct{}

func withShownDraft(ctx context.Context, sd *ShownDraft) context.Context {
	if sd == nil {
		return ctx
	}
	return context.WithValue(ctx, shownDraftKey{}, *sd)
}

func shownDraftFrom(ctx context.Context) (ShownDraft, bool) {
	sd, ok := ctx.Value(shownDraftKey{}).(ShownDraft)
	return sd, ok
}

// shownAnswerText is the text a signed answer carrying sd signs (its
// challenge's text_sha256 is this text's): the answer, then muster's marker
// and the two hashes, one per line. An answer to a phone decision card is
// one of its buttons, which hold no newline, so no plain answer reads as one
// of these.
func shownAnswerText(answer string, sd ShownDraft) string {
	return answer + "\n" + shownMarker + "\nbody-sha256:" + sd.BodySHA256 + "\nmedia-sha256:" + strings.Join(sd.MediaSHA256, ",")
}

// shownMarker versions shownAnswerText (muster-android DeviceActionMessage).
const shownMarker = "muster-shown-v1"

// The refusals of an answer whose signed hashes do not fit its card.
const (
	// PhoneDraftShownNeeded: a card filed for a draft_media phone, approved
	// without the hashes the phone drew (an app that does not draw drafts).
	PhoneDraftShownNeeded = "this draft's Approve needs the text and image your phone showed: update the muster app, or approve it on its card"
	// PhoneDraftShownOther: the hashes the phone signed are not the card's.
	PhoneDraftShownOther = "your phone showed another version of this draft than the one it approves: open its card to review it"
)

// shownRefusal is why answer verb on card pd is refused for the hashes the
// phone signed it drew (sd, present when it sent them), or nil. Hashes sent
// must be the card's exactly, whatever the verb (a Reject of another
// version is refused too: the phone is out of date); a Shown card's Approve
// must carry them.
func shownRefusal(pd attention.PhoneDecision, verb string, sd ShownDraft, sent bool) error {
	switch {
	case sent && (pd.Kind != phoneDecideDraft || sd.BodySHA256 != pd.BodySHA256 || !slices.Equal(sd.MediaSHA256, nonNil(pd.MediaSHA256))):
		return fmt.Errorf("%w: %s", attention.ErrInvalid, PhoneDraftShownOther)
	case !sent && pd.Shown && verb == verbApprove:
		return fmt.Errorf("%w: %s", attention.ErrInvalid, PhoneDraftShownNeeded)
	}
	return nil
}

// nonNil is in, or an empty list for nil.
func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// --- an outreach batch -----------------------------------------------------------

// fileBatchCard files batch id's phone decision card: "Approve all", bound to
// the batch's hash and its entries, when every entry is decidable now (none
// waits on its plugin's check). false: push as before.
func (s *Server) fileBatchCard(owner int64, id string, d plugins.Draft) bool {
	ps, ok := s.ext.Plugins.(*plugins.PGStore)
	if !ok || d.Officer == nil {
		return false
	}
	b, err := ps.OutreachBatch(s.attentionPrincipal(context.Background(), owner), id)
	if err != nil || len(b.Entries) == 0 || b.Waiting > 0 || len(b.WaitingDrafts) > 0 {
		return false
	}
	ids := make([]int64, 0, len(b.Entries))
	until := time.Time{}
	for _, e := range b.Entries {
		ids = append(ids, e.ID)
		if until.IsZero() || e.ExpiresAt.Before(until) {
			until = e.ExpiresAt
		}
	}
	who := officerWords(plugins.DraftCard{Draft: d, OfficerDisplay: s.officerDisplayName(owner, *d.Officer)})
	text := strconv.Itoa(len(ids)) + " follows and likes by " + who + " for " + b.Day + ". Approve all sends every one of them; open it to tick them one by one."
	return s.fileDecisionCard(decisionCard{owner: owner, push: officerPushOutreachBatch, ref: officerCardRef{ID: id},
		title: OutreachBatchPushTitle, text: text, until: until, options: []string{PhoneApproveAll},
		pd: attention.PhoneDecision{Kind: phoneDecideBatch, Subject: id, Officer: *d.Officer, Verbs: []string{verbApproveAll},
			BatchSHA256: b.SHA256, Approve: ids}})
}

// --- a retry chain ---------------------------------------------------------------

// fileRetryingCard files "Stop retrying" for the live attempt next of a
// retry chain still being retried. false: push as before.
func (s *Server) fileRetryingCard(owner int64, title, body string, next plugins.Draft) bool {
	if next.Officer == nil {
		return false
	}
	id := strconv.FormatInt(next.ID, 10)
	return s.fileDecisionCard(decisionCard{owner: owner, push: officerPushDraftRetrying, ref: officerCardRef{ID: id},
		title: title, text: body, until: next.ExpiresAt, options: []string{PhoneStopRetrying},
		pd: attention.PhoneDecision{Kind: phoneDecideRetrying, Subject: id, Officer: *next.Officer, Verbs: []string{verbStopRetrying}}})
}

// fileRetryEndedCard files "Retry now" for retry chain d's last attempt,
// which ended unsent. false: push as before.
func (s *Server) fileRetryEndedCard(owner int64, title, body string, d plugins.Draft) bool {
	if d.Officer == nil || !draftRetryBase(d, time.Now()) {
		return false
	}
	id := strconv.FormatInt(d.ID, 10)
	return s.fileDecisionCard(decisionCard{owner: owner, push: officerPushDraftRetryEnded, ref: officerCardRef{ID: id},
		title: title, text: body, until: d.ExpiresAt, options: []string{PhoneRetryNow},
		pd: attention.PhoneDecision{Kind: phoneDecideRetryEnded, Subject: id, Officer: *d.Officer, Verbs: []string{verbRetry}}})
}

// --- an officer's budget, its held restart -----------------------------------------

// fileBudgetCard files "+50% today" / "Keep paused" for officer o's daily
// budget reached, until its reset. false: push as before.
func (s *Server) fileBudgetCard(o officers.Officer, title, body string, until time.Time) bool {
	return s.fileDecisionCard(decisionCard{owner: o.Owner, push: officerPushBudget, ref: officerCardRef{ID: o.ID, Owner: o.Owner},
		title: title, text: body, until: until, options: []string{PhoneRaiseHalf, PhoneKeepPaused},
		pd: attention.PhoneDecision{Kind: phoneDecideBudget, Subject: o.ID, Officer: o.ID, Verbs: []string{verbRaiseHalf, verbKeep}}})
}

// fileRestartHeldCard files "Continue" (stop and start it, as the agent's page
// does) / "Keep held" for officer o's instance held in error. false: push as
// before.
func (s *Server) fileRestartHeldCard(o officers.Officer, e officers.AutoRestartEvent, title, body string) bool {
	return s.fileDecisionCard(decisionCard{owner: o.Owner, push: officerPushRestartHeld, ref: officerCardRef{ID: o.ID, Owner: o.Owner},
		title: title, text: body, until: time.Now().Add(attention.DefaultTimeout), options: []string{PhoneContinue, PhoneKeepHeld},
		pd: attention.PhoneDecision{Kind: phoneDecideRestartHeld, Subject: e.Name, Officer: o.ID, Agent: e.Name, Verbs: []string{verbRestart, verbKeep}}})
}

// phoneRaiseCap is "+50% today" on owner's officer id: the page's raise
// (handleOfficerRaiseCap) by half a day's budget, from the owner's own signed
// phone, with the page's refusals.
func (s *Server) phoneRaiseCap(ctx context.Context, owner int64, id string) error {
	p, ok := authz.From(ctx)
	if !ok || p.Team || p.UserID != owner {
		return phoneRefusal{CapRaiseOwnerOnly}
	}
	if s.officerStore == nil {
		return phoneRefusal{"It has no budget to raise."}
	}
	o, running := s.runningOfficer(owner, id)
	if !running {
		return phoneRefusal{"It is not running, so it has no budget to raise."}
	}
	now := s.officerNow()
	if !o.IsBuiltin() || s.officerBudgetOf(ctx, owner, id, now).limit <= 0 {
		return phoneRefusal{"It has no daily budget, so there is nothing to raise."}
	}
	res, err := s.officerStore.RaiseCapTodayBy(ctx, o, string(p.Via), now, phoneRaiseShare)
	switch {
	case errors.Is(err, builtin.ErrInvalid):
		return phoneRefusal{strings.TrimPrefix(err.Error(), builtin.ErrInvalid.Error()+": ")}
	case errors.Is(err, builtin.ErrNoBudget):
		return phoneRefusal{"It has no daily budget, so there is nothing to raise."}
	case err != nil:
		s.logger.Printf("officers: user %d raising %s's cap from the phone: %v", p.UserID, id, err)
		return phoneRefusal{"The raise could not be recorded. Try again in a moment."}
	}
	s.logger.Printf("officers: user %d raised officer %s's daily budget for today from $%.2f to $%.2f from the phone, until %s", p.UserID, id, res.Old, res.New, res.Until.UTC().Format("2006-01-02 15:04 UTC"))
	if s.officerRT != nil && s.officerRT.rec != nil {
		s.officerRT.rec.Due(o.Key())
	}
	return nil
}

// phoneRestart is "Continue" on owner's held instance name: the agent page's
// stop and start (lifecycleRestart, with the same refusal), run in the
// background as the page's is.
func (s *Server) phoneRestart(ctx context.Context, owner int64, name string) error {
	// A lifecycle step, never a dispatch: a provisioner is enough.
	if s.ext.Agents == nil || s.ext.Provisioner == nil || name == "" {
		return phoneRefusal{"muster cannot restart it from here. Open its officer's page."}
	}
	a, err := s.ext.Agents.GetByName(ctx, name)
	if err != nil || a.ID <= 0 || a.OwnerID != owner {
		return phoneRefusal{"That instance is gone."}
	}
	if why := s.lifecycleRefusal(ctx, a, 0, lifecycleRestart); why != "" {
		return phoneRefusal{why}
	}
	s.clearAgentWork(a.ID)
	op := context.WithoutCancel(ctx)
	// runLifecycleStep's restart, its provisioner calls in THIS function so
	// they sit under the nil check above (the provisioner seam's guard is
	// read per function).
	safeGo(s.logger, "phone restart", func() {
		err := s.ext.Provisioner.Stop(op, a.ID)
		if err == nil {
			err = s.ext.Provisioner.Start(op, a.ID)
		}
		if err != nil {
			s.logger.Printf("officers: phone restart of %s (agent %d): %v", name, a.ID, err)
			return
		}
		s.outcomeRestarted(op, a.ID)
	})
	return nil
}

// phoneDecisionConfirms is what the phone's step-up prompt shows for a signed
// answer to card target (the challenge's `confirms`, display only): the card's
// question — its title and the text it decides. "" for any other ask.
func (s *Server) phoneDecisionConfirms(ctx context.Context, target string) string {
	id, err := strconv.ParseInt(target, 10, 64)
	if err != nil || id <= 0 || s.ext.Attention == nil {
		return ""
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.PhoneDecision == nil {
		return ""
	}
	return a.Question
}
