package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/uploads"
	g "maragu.dev/gomponents"
)

// ---------------------------------------------------------------------------
// APPROVED CONTENT SETS IN THE BROWSER (content_sets.go holds the doors'
// shared decisions; internal/plugins content_sets.go the rules):
//
//   - the Asks page's Drafts tab draws one "Content set" card per PENDING set
//     (every entry: its day, venue, body and thumbnails or "media later") with
//     Approve all / Reject. Approve posts the set_sha256 of exactly what is
//     drawn, under the 12-hour sign-in rule (as every approval);
//   - and one "Content to review" card per approved set with entries whose
//     media were bound and whose veto window is still open: each entry's
//     thumbnails, when its window ends, and a Veto button;
//   - the officer's page has a Content section: every entry of its sets with
//     its state, and Suspend on an approved set.
// ---------------------------------------------------------------------------

// contentCardShown is how many entries a set's card draws open; the rest are
// drawn too, whole, in one collapsible list on the card (none is left out).
const contentCardShown = 10

// handleContentSetDecide is POST /plugins/content-sets/{id}/decide
// {decision, set_sha256, reason?}: the card's decision. 🔴 THE STEP-UP IS
// CHECKED HERE, as for every approval (handleOutreachBatchDecide).
func (s *Server) handleContentSetDecide(w http.ResponseWriter, r *http.Request) {
	back, onOfficer := officerReturn(r)
	if !stepup.Admit(r.Context(), s.stepUpNow()) {
		if isDocumentNavigation(r) {
			w.Header().Set("X-Muster-Step-Up", "required")
			if onOfficer && s.renderOfficerReturn(w, r, back, http.StatusForbidden, ContentSetNeedsStepUp) {
				return
			}
			s.renderAsksPage(w, r, http.StatusForbidden, ContentSetNeedsStepUp, asksTabDrafts, 0)
			return
		}
		refuseStale(w)
		return
	}
	_ = r.ParseForm()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	decision := r.PostForm.Get("decision")
	refuse := func(code int, msg, tab string) {
		if onOfficer && s.renderOfficerReturn(w, r, back, code, msg) {
			return
		}
		s.renderAsksPage(w, r, code, msg, tab, 0)
	}
	if err != nil || id <= 0 || (decision != "approve" && decision != "reject") {
		refuse(http.StatusBadRequest, "A content set decision names the set and approve or reject.", asksTabDrafts)
		return
	}
	_, refused := s.decideContentSetAs(r.Context(), id, plugins.ContentSetDecision{Approve: decision == "approve",
		SetSHA256: r.PostForm.Get("set_sha256"), Reason: r.PostForm.Get("reason"), Via: plugins.DraftDecisionSource{Via: plugins.DraftViaBrowser}})
	if refused != nil {
		refuse(refused.code, refused.msg, refused.tab)
		return
	}
	if onOfficer {
		http.Redirect(w, r, officerReturnDone(back, "content-set-decided"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, attentionPath+"?"+asksTabParam+"="+asksTabDrafts, http.StatusSeeOther)
}

// handleContentEntryVeto is POST /plugins/content-entries/{id}/veto
// {reason?}. No step-up: a veto only STOPS a post (it approves and sends
// nothing), the same as the officer page's Pause.
func (s *Server) handleContentEntryVeto(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	back, onOfficer := officerReturn(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if _, refused := s.vetoContentEntryAs(r.Context(), id, r.PostForm.Get("reason")); refused != nil {
		if onOfficer && s.renderOfficerReturn(w, r, back, refused.code, refused.msg) {
			return
		}
		s.renderAsksPage(w, r, refused.code, refused.msg, refused.tab, 0)
		return
	}
	if onOfficer {
		http.Redirect(w, r, withNotice(back, "content-entry-vetoed")+"#"+officerContentID, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, attentionPath+"?"+asksTabParam+"="+asksTabDrafts, http.StatusSeeOther)
}

// handleContentSetSuspend is POST /plugins/content-sets/{id}/suspend. No
// step-up: suspending only STOPS posts (none is approved with no click from
// then on), the same as the officer page's Pause.
func (s *Server) handleContentSetSuspend(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	back, onOfficer := officerReturn(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if _, refused := s.suspendContentSetAs(r.Context(), id); refused != nil {
		if onOfficer && s.renderOfficerReturn(w, r, back, refused.code, refused.msg) {
			return
		}
		s.renderAsksPage(w, r, refused.code, refused.msg, refused.tab, 0)
		return
	}
	if onOfficer {
		http.Redirect(w, r, withNotice(back, "content-set-suspended")+"#"+officerContentID, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, attentionPath+"?"+asksTabParam+"="+asksTabDrafts, http.StatusSeeOther)
}

// handleContentTemplateSuspend is POST /plugins/content-templates/{id}/suspend:
// the owner suspends one template (switchContentTemplate).
func (s *Server) handleContentTemplateSuspend(w http.ResponseWriter, r *http.Request) {
	s.switchContentTemplate(w, r, true)
}

// handleContentTemplateResume is POST /plugins/content-templates/{id}/resume.
func (s *Server) handleContentTemplateResume(w http.ResponseWriter, r *http.Request) {
	s.switchContentTemplate(w, r, false)
}

// switchContentTemplate is the owner's switch for one template, from the
// officer page (a form, returning there) or any client holding the
// operator's session.
func (s *Server) switchContentTemplate(w http.ResponseWriter, r *http.Request, suspend bool) {
	{
		_ = r.ParseForm()
		back, onOfficer := officerReturn(r)
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
		if _, refused := s.suspendContentTemplateAs(r.Context(), id, suspend); refused != nil {
			if onOfficer && s.renderOfficerReturn(w, r, back, refused.code, refused.msg) {
				return
			}
			s.renderAsksPage(w, r, refused.code, refused.msg, refused.tab, 0)
			return
		}
		notice := "content-template-resumed"
		if suspend {
			notice = "content-template-suspended"
		}
		if onOfficer {
			http.Redirect(w, r, withNotice(back, notice)+"#"+officerContentID, http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, attentionPath+"?"+asksTabParam+"="+asksTabDrafts, http.StatusSeeOther)
	}
}

// handleContentMediaServe is GET /plugins/content-entries/{id}/media/{n}: the
// owner's view of an entry's n-th bound medium (0-based). Row-level security
// decides whose; the bytes are served inert (uploads.SetServeHeaders).
func (s *Server) handleContentMediaServe(w http.ResponseWriter, r *http.Request) {
	id, err1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
	n, err2 := strconv.Atoi(r.PathValue("n"))
	ps, ok := s.contentStore()
	if err1 != nil || err2 != nil || id <= 0 || n < 0 || !ok || s.ext.Uploads == nil || s.ext.Uploads.Objects == nil {
		http.NotFound(w, r)
		return
	}
	e, _, err := ps.ContentEntry(r.Context(), id)
	if err != nil || n >= len(e.Media) {
		if err != nil && !errors.Is(err, plugins.ErrNotFound) {
			s.logger.Printf("plugins: content entry %d medium %d: %v", id, n, err)
		}
		http.NotFound(w, r)
		return
	}
	if e.MediaPurgedAt != nil {
		http.NotFound(w, r) // muster deleted them (RunContentMediaSweep): nothing to read
		return
	}
	m := e.Media[n]
	body, _, err := s.ext.Uploads.Objects.Get(r.Context(), m.Key)
	if err != nil {
		s.logger.Printf("plugins: content entry %d medium %d: %v", id, n, err)
		http.Error(w, "the medium could not be read right now", http.StatusBadGateway)
		return
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, plugins.MaxVideoBytes+1))
	if err != nil {
		http.Error(w, "the medium could not be read right now", http.StatusBadGateway)
		return
	}
	uploads.SetServeHeaders(w.Header(), m.ContentType, e.Key+"-"+strconv.Itoa(n+1), -1)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// contentMediaLink is a card's link to entry id's n-th medium.
func contentMediaLink(id int64, n int) string {
	return contentEntriesPath + "/" + strconv.FormatInt(id, 10) + "/media/" + strconv.Itoa(n)
}

// --- the Asks page's cards ---------------------------------------------------------

// readContentCards is ctx's principal's pending sets and its approved sets
// with an entry in its veto window; nil (logged) when they cannot be read.
func (s *Server) readContentCards(ctx context.Context) (pending, review []plugins.ContentSet) {
	ps, ok := s.contentStore()
	if !ok {
		return nil, nil
	}
	sets, err := ps.ContentSets(ctx, "", []string{plugins.ContentSetPending, plugins.ContentSetApproved}, 200)
	if err != nil {
		s.logger.Printf("asks: content sets: %v", err)
		return nil, nil
	}
	now := time.Now()
	for _, cs := range sets {
		switch {
		case cs.Status == plugins.ContentSetPending && now.Before(cs.ExpiresAt):
			pending = append(pending, cs)
		case cs.Status == plugins.ContentSetApproved && len(inVeto(cs, now)) > 0:
			review = append(review, cs)
		}
	}
	return pending, review
}

// inVeto is cs's entries in their veto window at now.
func inVeto(cs plugins.ContentSet, now time.Time) []plugins.ContentEntry {
	var out []plugins.ContentEntry
	for _, e := range cs.Entries {
		if e.VetoedAt == nil && e.ConsumedDraftID == nil {
			if end := plugins.VetoEndsAt(cs, e); end != nil && now.Before(*end) {
				out = append(out, e)
			}
		}
	}
	return out
}

// contentCardsListHTML is the Asks feed's content-set cards (nothing when there
// are none), each in place p.
//
// cls is its list's class (the Asks feed's: a part of its grid,
// ui.AsksFeedPartClass).
func contentCardsListHTML(pending, review []plugins.ContentSet, now time.Time, p cardPlace, cls string) string {
	if len(pending)+len(review) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<ul id="asks-content-sets" class="` + cls + `" data-testid="content-sets">`)
	for _, cs := range pending {
		b.WriteString(contentSetCardHTML(cs, p))
	}
	for _, cs := range review {
		b.WriteString(contentReviewCardHTML(cs, now, p))
	}
	b.WriteString(`</ul>`)
	return b.String()
}

// contentThumbsHTML is entry e's thumbnails, "media later", or that muster
// deleted them (no post could need them any more).
func contentThumbsHTML(e plugins.ContentEntry) string {
	if e.MediaPurgedAt != nil {
		return `<span class="text-xs text-fg2" data-content-media-purged>media deleted: no longer needed</span>`
	}
	if len(e.Media) == 0 {
		return `<span class="text-xs text-fg2" data-content-media-later>media later</span>`
	}
	var b strings.Builder
	b.WriteString(`<span class="flex flex-wrap gap-1" data-content-thumbs ` + ui.ImageViewerGroupAttr + `>`)
	for i, m := range e.Media {
		if strings.HasPrefix(m.ContentType, "image/") {
			b.WriteString(`<img src="` + contentMediaLink(e.ID, i) + `" alt="" loading="lazy" class="h-14 w-14 rounded object-cover ring-1 ring-line" data-content-thumb ` + ui.ImageViewerAttr + ` role="button" tabindex="0">`)
		} else {
			b.WriteString(`<a href="` + contentMediaLink(e.ID, i) + `" class="text-xs underline" data-content-thumb>video ` + strconv.Itoa(i+1) + `</a>`)
		}
	}
	b.WriteString(`</span>`)
	return b.String()
}

// contentEntryRowHTML is one entry's row: day, venue, its WHOLE body, media.
// The body is the OWNER's own text, screened when the set was created (no
// character the card cannot show: plugins.ScreenOutbound), so it is drawn as
// written, accents included.
func contentEntryRowHTML(e plugins.ContentEntry, extra string) string {
	esc := html.EscapeString
	body := e.Body
	return `<li class="` + ui.AsksQuoteClass + `" data-content-entry="` + strconv.FormatInt(e.ID, 10) + `">
<span class="text-sm text-fg"><span class="font-semibold">` + esc(e.PostOnText()) + `</span> · ` + esc(e.Venue) + ` · ` + esc(e.Key) + `</span>
<pre class="whitespace-pre-wrap break-words text-xs text-fg2" data-content-body>` + esc(body) + `</pre>
` + contentThumbsHTML(e) + extra + `</li>
`
}

// contentTemplateRowHTML is one template as a pending set's card draws it:
// its key, venue and kind, the WHOLE body with its {{slot}} placeholders, and
// what each slot may hold — every value of a one_of slot, or a free-text
// slot's length and alphabet. 🔴 WHAT IS APPROVED IS WHAT IS SEEN: the
// officer fills only these slots, under exactly these rules.
func contentTemplateRowHTML(t plugins.ContentTemplate) string {
	esc := html.EscapeString
	names := make([]string, 0, len(t.Slots))
	for n := range t.Slots {
		names = append(names, n)
	}
	sort.Strings(names)
	var slots strings.Builder
	for _, n := range names {
		sl := t.Slots[n]
		rule := "any of: " + esc(strings.Join(sl.OneOf, " | "))
		if len(sl.OneOf) == 0 {
			rule = "the officer's plain text, at most " + strconv.Itoa(sl.MaxLen) + " characters (letters, digits, spaces and " +
				esc(plugins.TemplateSlotAllowedMark) + " only: no link, handle or symbol)"
		}
		slots.WriteString(`<li data-content-template-slot="` + esc(n) + `"><code>{{` + esc(n) + `}}</code>: ` + rule + `</li>`)
	}
	return `<li class="` + ui.AsksQuoteClass + `" data-content-template="` + strconv.FormatInt(t.ID, 10) + `">
<span class="text-sm text-fg"><span class="font-semibold">Opening DM, step ` + strconv.Itoa(t.Step) + `</span> · ` + esc(t.Venue) + ` · ` + esc(t.Key) + `</span>
<pre class="whitespace-pre-wrap break-words text-xs text-fg2" data-content-body>` + esc(t.Body) + `</pre>
<ul class="text-xs text-fg2">` + slots.String() + `</ul></li>
`
}

// contentSetWhat is what a set holds, in words: "3 scheduled posts",
// "2 opening DM templates", or both.
func contentSetWhat(cs plugins.ContentSet) string {
	var parts []string
	if len(cs.Entries) > 0 {
		parts = append(parts, strconv.Itoa(len(cs.Entries))+" scheduled posts")
	}
	if len(cs.Templates) > 0 {
		parts = append(parts, strconv.Itoa(len(cs.Templates))+" opening DM templates")
	}
	return strings.Join(parts, " and ")
}

// contentSetPushWhat is contentSetWhat for a push: "N posts" for a set of
// posts only (the wording it always had), else contentSetWhat.
func contentSetPushWhat(cs plugins.ContentSet) string {
	if len(cs.Templates) == 0 {
		return strconv.Itoa(len(cs.Entries)) + " posts"
	}
	return contentSetWhat(cs)
}

// contentSetCardHTML draws pending set cs: EVERY entry with its WHOLE body
// (the first contentCardShown open, the rest in one collapsible list on the
// same card, none cut or left out), Approve all and Reject. 🔴 WHAT IS
// APPROVED IS WHAT IS SEEN: every entry the approval covers is on the card,
// and the form carries the binding of exactly the set drawn
// (plugins.ContentSetSHA256); the store refuses it if the set changed since.
func contentSetCardHTML(cs plugins.ContentSet, p cardPlace) string {
	esc := html.EscapeString
	id := strconv.FormatInt(cs.ID, 10)
	sha := plugins.ContentSetSHA256(cs)
	var b strings.Builder
	b.WriteString(`<li id="` + contentSetKey(cs.ID) + `" class="` + ui.AsksCardClass + `"` + ui.AsksFixedCardAttrs + ` tabindex="-1" data-content-set="` + id + `">
` + ui.AsksHeadHTML(ui.AsksHead{Badge: ui.AsksKindBadge("draft", "Content set"), Who: ui.AsksWhoHTML(
		`<span class="`+ui.AsksTitleClass+`">`+esc(textplain.Title(cs.Title))+`</span>`, contentSetWhat(cs)+` by `+esc(cs.Officer))}) + `
<span class="break-words text-xs text-fg2">Approving lets the officer post each entry on its day with no click, once its media are bound and ` +
		strconv.Itoa(cs.VetoHours) + ` hours have passed for you to veto it. At most ` + strconv.Itoa(cs.MaxPerDayPerVenue) +
		` a day per venue; until ` + esc(cs.ExpiresAt.UTC().Format(time.DateOnly)) + `.</span>
`)
	if len(cs.Templates) > 0 {
		b.WriteString(`<span class="break-words text-xs text-fg2" data-content-templates-note>Approving also lets the officer send a person the ` +
			`opening DMs below with no click, filling only their slots: step 1 as the person's first DM, and step 2 or 3 only after they answered ` +
			`the step before. Every other message is yours to approve. At most ` + strconv.Itoa(cs.MaxPerDayPerVenue) +
			` a day per venue, every step together (UTC days). Suspend one template, or the whole set, to stop it at once.</span>
`)
	}
	b.WriteString(`<ul class="flex flex-col gap-2">
`)
	for i, e := range cs.Entries {
		if i == contentCardShown {
			b.WriteString(`</ul>
<details data-content-more><summary class="cursor-pointer text-xs text-fg2">Show the other ` + strconv.Itoa(len(cs.Entries)-contentCardShown) +
				` entries (all in the approval)</summary>
<ul class="flex flex-col gap-2">
`)
		}
		b.WriteString(contentEntryRowHTML(e, ""))
	}
	b.WriteString(`</ul>`)
	if len(cs.Entries) > contentCardShown {
		b.WriteString(`</details>`)
	}
	if len(cs.Templates) > 0 {
		b.WriteString(`
<ul class="flex flex-col gap-2">
`)
		for _, t := range cs.Templates {
			b.WriteString(contentTemplateRowHTML(t))
		}
		b.WriteString(`</ul>`)
	}
	b.WriteString(`
<div class="` + ui.AsksActionsClass + `">
<form method="POST" action="` + contentSetsDecidePath + `/` + id + `/decide" data-step-up-form>
<input type="hidden" name="decision" value="approve"><input type="hidden" name="set_sha256" value="` + sha + `">` + p.backField() + `
<button type="submit" class="` + ui.AsksPrimaryButtonClass + `" data-content-approve>Approve all</button></form>
<form method="POST" action="` + contentSetsDecidePath + `/` + id + `/decide" data-step-up-form>
<input type="hidden" name="decision" value="reject"><input type="hidden" name="set_sha256" value="` + sha + `">` + p.backField() + `
<button type="submit" class="` + ui.AsksSecondaryButtonClass + `" data-content-reject>Reject</button></form>
</div></li>
`)
	return b.String()
}

// contentReviewCardHTML draws approved set cs's entries in their veto window:
// each with its thumbnails, when its window ends, and Veto.
func contentReviewCardHTML(cs plugins.ContentSet, now time.Time, p cardPlace) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<li id="content-review-` + strconv.FormatInt(cs.ID, 10) + `" class="` + ui.AsksCardClass + `"` + ui.AsksFixedCardAttrs + ` tabindex="-1" data-content-review="` + strconv.FormatInt(cs.ID, 10) + `">
` + ui.AsksHeadHTML(ui.AsksHead{Badge: ui.AsksKindBadge("draft", "Content to review"), Who: ui.AsksWhoHTML(
		`<span class="`+ui.AsksTitleClass+`">`+esc(textplain.Title(cs.Title))+`</span>`, `New media to look at, by `+esc(cs.Officer))}) + `
<span class="break-words text-xs text-fg2">Each goes out on its day unless you veto it before its window ends.</span>
<ul class="flex flex-col gap-2">
`)
	for _, e := range inVeto(cs, now) {
		end := plugins.VetoEndsAt(cs, e)
		veto := `<span class="text-xs text-fg2" data-content-veto-ends>Veto until ` + esc(end.UTC().Format("2006-01-02 15:04 UTC")) + `</span>
<form method="POST" action="` + contentEntriesPath + `/` + strconv.FormatInt(e.ID, 10) + `/veto">` + p.backField() + `
<button type="submit" class="` + ui.AsksSecondaryButtonClass + `" data-content-veto>Veto</button></form>`
		b.WriteString(contentEntryRowHTML(e, veto))
	}
	b.WriteString(`</ul></li>
`)
	return b.String()
}

// contentAttentionItems is the attention queue's one item per pending set.
func contentAttentionItems(pending []plugins.ContentSet) []attentionItem {
	var out []attentionItem
	for _, cs := range pending {
		out = append(out, attentionItem{Key: contentSetKey(cs.ID), Kind: attentionKindPlugin, Source: cs.Officer,
			Text: "Content set: " + textplain.Title(cs.Title), Detail: contentSetWhat(cs) + " to approve", Since: cs.CreatedAt,
			Link:     attentionPath + "?" + asksTabParam + "=" + asksTabDrafts + "#" + contentSetKey(cs.ID),
			pushText: "Content set " + textplain.Title(cs.Title) + ": " + contentSetPushWhat(cs) + " to approve"})
	}
	return out
}

// contentReviewAttentionItems is the attention queue's one item per approved
// set with entries in their veto window — the owner's only chance to see
// media bound after the approval — saying which entries, when each window
// ends, and where to veto. 🔴 ITS KEY NAMES EVERY BINDING IN THE WINDOW
// (contentReviewKey: each entry's id, binding time and media hashes), so a
// new binding or a re-binding is a new key whatever order concurrent bindings
// committed in. The attention sweep does NOT push a plugin item:
// notifyContentReview does, from the binding and from the set's approval.
func contentReviewAttentionItems(review []plugins.ContentSet, now time.Time) []attentionItem {
	var out []attentionItem
	for _, cs := range review {
		es := inVeto(cs, now)
		if len(es) == 0 {
			continue
		}
		var newest time.Time
		var parts []string
		key := contentReviewKey(cs.ID, es)
		for _, e := range es {
			if e.MediaBoundAt.After(newest) {
				newest = *e.MediaBoundAt
			}
			parts = append(parts, e.Key+" ("+e.PostOnText()+", veto until "+plugins.VetoEndsAt(cs, e).UTC().Format("2006-01-02 15:04 UTC")+")")
		}
		n := strconv.Itoa(len(es))
		title := textplain.Title(cs.Title)
		out = append(out, attentionItem{Key: key, Kind: attentionKindPlugin, Source: cs.Officer,
			Text:   "Content to review: " + title,
			Detail: n + " scheduled posts with new media: " + strings.Join(parts, "; ") + ". Each goes out on its day unless you veto it.",
			Since:  newest, Link: attentionPath + "?" + asksTabParam + "=" + asksTabDrafts + "#content-review-" + strconv.FormatInt(cs.ID, 10),
			pushText: title + ": new media on " + n + " scheduled posts (" + strings.Join(parts, "; ") + "). Veto on the Asks page before the window ends."})
	}
	return out
}

// contentReviewBurst is how many review pushes one SET may send per
// pushOwnerWindow (s.contentReviewLimit, keyed by set): past it a binding
// still moves the item on the Asks page and pushes nothing at once — so a
// flood of re-bindings cannot spend the owner's shared cap (pushOwnerBurst),
// which every other notification shares. A held-back binding is not dropped
// while this process runs: the first one held back arms ONE trailing push for
// when the window rolls (contentReviewTrailing), which reads the set then and
// names every entry in its window — so the last push on the owner's lock
// screen names every entry waiting. 🔴 That trailing push is a timer in
// PROCESS MEMORY: a restart before it fires loses it (the item stays on the
// Asks page, but no push names the held-back binding).
const contentReviewBurst = 3

// contentReviewTag is set id's ONE notification tag: each review push of a
// set replaces the last on the owner's devices, rather than stacking.
func contentReviewTag(id int64) string {
	return attentionTag("content-review-" + strconv.FormatInt(id, 10))
}

// notifyContentReview pushes set id's review item (contentReviewAttentionItems)
// to its owner's devices, under the attention toggle, read AFTER the binding
// or the approval committed (so it sees every binding committed by then):
// once when it first appears (media bound on an approved set, or a set
// approved with media bound) and again whenever its key differs from the one
// last pushed for the set (a new binding or a re-binding) — never twice for
// one key, under one tag per set (contentReviewTag), and at most
// contentReviewBurst per set per window. Read as ctx's principal; a set it
// cannot read pushes nothing. s.contentReviewPushed holds one key per set
// (the last pushed), so it is bounded by the number of sets.
//
// Its tap opens the item on the Asks page (it.Link), as an officer
// decision's push opens its own page: the tap route
// (attentionOpenURL) resolves only asks and sessions, and a review is
// neither.
func (s *Server) notifyContentReview(ctx context.Context, id int64) {
	ps, ok := s.contentStore()
	if !ok {
		return
	}
	cs, err := ps.ContentSet(ctx, id)
	if err != nil || cs.Status != plugins.ContentSetApproved {
		return
	}
	for _, it := range contentReviewAttentionItems([]plugins.ContentSet{cs}, time.Now()) {
		if last, ok := s.contentReviewPushed.Load(cs.ID); ok && last == it.Key {
			continue
		}
		now := s.now()
		if ok, _ := s.contentReviewLimit.allow(cs.ID, now); !ok {
			s.logger.Printf("plugins: content set %d: review push held back (more than %d in %s); the Asks page shows it, and one push follows when the window rolls", cs.ID, contentReviewBurst, pushOwnerWindow)
			s.armContentReviewTrailing(ctx, cs.ID, s.contentReviewLimit.rollsAt(cs.ID, now).Sub(now))
			continue
		}
		s.contentReviewPushed.Store(cs.ID, it.Key)
		n := attentionNotification(it, false)
		n.Tag = contentReviewTag(cs.ID)
		n.Data = map[string]string{"url": it.Link}
		// A content set waits for its owner's approval: never a button.
		n.pushKind, n.inlineAsk = push.KindConfirm, nil
		s.goNotify(cs.OwnerID, push.EventAttention, n, nil)
	}
}

// armContentReviewTrailing arms set id's ONE trailing review push, after d
// (when its window rolls): a binding held back by contentReviewBurst is
// pushed then, together with every other one held back meanwhile, because
// notifyContentReview reads the set when it fires. Armed once per set until
// it fires (s.contentReviewTrailing), so a flood arms one timer, not one per
// binding. It runs as ctx's principal (its values, not its cancellation: the
// request that bound the media has long ended).
func (s *Server) armContentReviewTrailing(ctx context.Context, id int64, d time.Duration) {
	if _, armed := s.contentReviewTrailing.LoadOrStore(id, struct{}{}); armed {
		return
	}
	after := s.contentReviewAfter
	if after == nil {
		after = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
	}
	octx := context.WithoutCancel(ctx)
	after(d, func() {
		s.contentReviewTrailing.Delete(id)
		s.notifyContentReview(octx, id)
	})
}

// contentReviewKey is set id's review item key over entries es (those in
// their veto window): a digest of each one's id, binding time and media
// hashes. It depends on what is bound, not on which transaction committed
// last, so a binding that committed after a later-started one still changes
// it (a re-binding of the same bytes too: its binding time moves).
func contentReviewKey(id int64, es []plugins.ContentEntry) string {
	h := sha256.New()
	for _, e := range es {
		fmt.Fprintf(h, "%d:%d:%s\n", e.ID, e.MediaBoundAt.UnixMicro(), strings.Join(e.MediaSHA256, ","))
	}
	return "content-review-" + strconv.FormatInt(id, 10) + "-" + hex.EncodeToString(h.Sum(nil))[:16]
}

// --- the officer's page ------------------------------------------------------------

const officerContentID = "officer-content"

// THE CONTENT TAB IS FOR AN OFFICER THAT POSTS. It is drawn only for one bound
// to a posting plugin (a live plugin of its owner's whose deliver_to names
// it), or that has content sets, or that posted (officerContentShown); any
// other officer's page has no Content tab at all, and ?tab=content falls back
// to the Overview (officerTabsHTML). When drawn it has two sections:
//
//   - Coming up: its sets (each with Suspend while approved, and its opening
//     DM templates) of the entries still to go out, as cards
//     (contentEntryCardHTML) — and, closed beneath, the planned posts that did
//     not go out (vetoed, missed, failed, withdrawn, expired, unconfirmed);
//   - Posted: what it sent as a post or a reply, newest first — where, when
//     and a link to see it where muster can build one — from its SENT DRAFTS
//     (officerSentDrafts: every post, a content entry's and any other), paged
//     by ?posted_before=.
//
// An entry that went out is drawn once, under Posted, as the draft that sent
// it.

// officerPostedPageSize is how many posts the Posted section draws a page.
const officerPostedPageSize = 20

// officerPostedBeforeParam pages the Posted section: the sent time of the
// last post of the page before (RFC 3339).
const officerPostedBeforeParam = "posted_before"

// officerContentShown is THE rule for whether an officer's page has a Content
// tab: it is bound to a posting plugin, has a content set, or posted.
func officerContentShown(bound bool, sets, posted int) bool {
	return bound || sets > 0 || posted > 0
}

// upcomingEntryStates are the entry states Coming up draws: the ones still to
// go out. A posted entry is Posted's (as its draft); the rest did not go out.
var upcomingEntryStates = map[string]bool{
	plugins.ContentStatePending: true, plugins.ContentStateScheduled: true, plugins.ContentStateWaitingMedia: true,
	plugins.ContentStateInVeto: true, plugins.ContentStateDue: true, plugins.ContentStateApproved: true,
}

// officerBoundToPlugin reports whether one of the viewer's live plugins
// delivers to their officer (deliver_to "officer:<id>"): it posts through it.
// The plugin list is the principal's own (the store's owner filter), and a
// plugin binds only its owner's officers, so a team's officer is answered by
// its content alone (false here).
func (s *Server) officerBoundToPlugin(ctx context.Context, sc officerScope, officer string) bool {
	if s.ext.Plugins == nil || sc.Team {
		return false
	}
	all, err := s.ext.Plugins.List(ctx)
	if err != nil {
		s.logger.Printf("officers: list plugins for %s's content: %v", officer, err)
		return false
	}
	for _, p := range all {
		if p.RevokedAt == nil && p.DeliverTo != nil && *p.DeliverTo == plugins.DeliverToOfficerPrefix+officer {
			return true
		}
	}
	return false
}

// officerPostedPage is officer's posts and replies sent before before (zero:
// the newest), newest first, at most officerPostedPageSize of them — every
// draft sent at the last one's instant too, so a tie never splits — and the
// next page's cursor (zero when there is none).
func (s *Server) officerPostedPage(ctx context.Context, sc officerScope, officer string, before time.Time) ([]plugins.Draft, time.Time, error) {
	if s.ext.Plugins == nil {
		return nil, time.Time{}, nil
	}
	if before.IsZero() {
		before = feedNoCursor
	}
	var raw []plugins.Draft
	var err error
	if rd, ok := s.ext.Plugins.(postedByOfficerReader); ok {
		// Filtered in SQL (sent posts and replies only), so the page is exact
		// however many shadow drafts or DMs are newer.
		raw, err = rd.PostedByOfficer(ctx, sc.Owner, officer, before, 4*officerPostedPageSize)
	} else {
		raw, err = s.officerSentDrafts(ctx, sc, officer, before, 4*officerPostedPageSize)
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	var all []plugins.Draft
	for _, d := range raw {
		if d.Status != plugins.DraftSent {
			continue
		}
		if k := d.Target().Kind; k != plugins.TargetPost && k != plugins.TargetReply {
			continue
		}
		all = append(all, d)
	}
	sort.SliceStable(all, func(i, j int) bool { return sentAt(all[i]).After(sentAt(all[j])) })
	if len(all) <= officerPostedPageSize {
		return all, time.Time{}, nil
	}
	keep := officerPostedPageSize
	last := sentAt(all[keep-1])
	for keep < len(all) && sentAt(all[keep]).Equal(last) {
		keep++
	}
	var next time.Time
	if keep < len(all) {
		next = last
	}
	return all[:keep], next, nil
}

// postedByOfficerReader is the plugin store's read of an officer's sent posts
// and replies alone (plugins.PGStore.PostedByOfficer).
type postedByOfficerReader interface {
	PostedByOfficer(ctx context.Context, owner int64, officer string, before time.Time, limit int) ([]plugins.Draft, error)
}

// postedBeforeOf is r's Posted page cursor (zero for the first page).
func postedBeforeOf(r *http.Request) time.Time {
	t, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get(officerPostedBeforeParam))
	if err != nil {
		return time.Time{}
	}
	return t
}

// officerContentHTML is the officer page's Content tab for r, and whether the
// page has one (officerContentShown): Coming up, then Posted.
func (s *Server) officerContentHTML(ctx context.Context, r *http.Request, sc officerScope, officer string) (string, bool) {
	ps, ok := s.contentStore()
	if !ok {
		return "", false
	}
	esc := html.EscapeString
	sets, err := ps.ContentSets(ctx, officer, nil, 20)
	if err != nil {
		// Drawn, saying so: a read that failed is no reason to hide the tab.
		s.logger.Printf("officers: read %s's content sets: %v", officer, err)
		return `<section class="` + adminCard + `" id="` + officerContentID + `"><h2 class="text-base font-semibold text-fg">Content</h2>` +
			`<p class="text-sm text-fg2">Its content could not be read just now.</p></section>`, true
	}
	var own []plugins.ContentSet
	for _, cs := range sets {
		if cs.OwnerID == sc.Owner {
			own = append(own, cs)
		}
	}
	before := postedBeforeOf(r)
	posted, next, perr := s.officerPostedPage(ctx, sc, officer, before)
	if perr != nil {
		s.logger.Printf("officers: read %s's posts: %v", officer, perr)
	}
	if !officerContentShown(s.officerBoundToPlugin(ctx, sc, officer), len(own), len(posted)) && before.IsZero() && perr == nil {
		return "", false
	}
	scheds, err := s.officerStore.ListSchedules(ctx, sc.Owner, officer)
	if err != nil {
		s.logger.Printf("officers: read %s's schedules for its content: %v", officer, err)
	}
	back := officerHref(sc, officer, "") + joinQuery(sc, officerTabParam+"="+officerTabContent)
	now := time.Now()
	var up, ended strings.Builder
	nEnded := 0
	for _, cs := range own {
		var cards strings.Builder
		for _, e := range cs.Entries {
			switch st := plugins.EntryState(cs, e, now); {
			case upcomingEntryStates[st]:
				cards.WriteString(contentEntryCardHTML(cs, e, scheds, now))
			case st != plugins.ContentStatePosted:
				ended.WriteString(contentEntryCardHTML(cs, e, scheds, now))
				nEnded++
			}
		}
		live := cs.Status == plugins.ContentSetPending || cs.Status == plugins.ContentSetApproved
		if cards.Len() == 0 && !(live && len(cs.Templates) > 0) {
			continue
		}
		id := strconv.FormatInt(cs.ID, 10)
		up.WriteString(`<section class="` + adminCard + `" data-officer-content-set="` + id + `" data-content-status="` + esc(cs.Status) + `">
<div class="flex flex-wrap items-center gap-2"><h3 class="min-w-0 flex-1 break-words text-base font-semibold text-fg">` + esc(textplain.Title(cs.Title)) + `</h3><span class="` + ui.AsksPillClass + `">` + esc(contentSetStatusWords(cs.Status)) + `</span>`)
		if cs.Status == plugins.ContentSetApproved && sc.Manage {
			up.WriteString(`<form method="POST" action="` + contentSetsDecidePath + `/` + id + `/suspend"><input type="hidden" name="return" value="` + esc(back) + `">` +
				`<button type="submit" class="` + adminQuiet + `" data-content-suspend>Suspend</button></form>`)
		}
		up.WriteString(`</div>`)
		if cards.Len() > 0 {
			up.WriteString(`<ul class="` + ui.OfficerCardGridClass + `">` + cards.String() + `</ul>`)
		}
		for _, t := range cs.Templates {
			up.WriteString(officerTemplateRowHTML(t, back, live && sc.Manage))
		}
		up.WriteString(`</section>`)
	}
	var b strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col gap-4" id="` + officerContentID + `">`)
	// ---- Coming up ----
	b.WriteString(`<section class="flex min-w-0 flex-col gap-3" data-content-section="upcoming" aria-labelledby="officer-content-upcoming"><h2 class="text-base font-semibold text-fg" id="officer-content-upcoming">Coming up</h2>`)
	if up.Len() == 0 {
		b.WriteString(`<p class="text-sm text-fg2 ` + ui.ProseWidthClass + `" id="officer-content-none">Nothing planned right now. When it plans posts ahead, each set waits for your approval on the Asks page and then shows here.</p>`)
	} else {
		b.WriteString(up.String())
	}
	if nEnded > 0 {
		b.WriteString(`<details class="` + adminCard + `" data-content-ended><summary class="cursor-pointer text-sm font-semibold text-fg">Planned posts that did not go out (` + strconv.Itoa(nEnded) + `)</summary>` +
			`<ul class="mt-3 ` + ui.OfficerCardGridClass + `">` + ended.String() + `</ul></details>`)
	}
	b.WriteString(`</section>`)
	// ---- Posted ----
	b.WriteString(`<section class="flex min-w-0 flex-col gap-3" data-content-section="posted" aria-labelledby="officer-content-posted"><h2 class="text-base font-semibold text-fg" id="officer-content-posted">Posted</h2>`)
	switch {
	case perr != nil:
		b.WriteString(`<p class="text-sm text-fg2">What it posted could not be read just now.</p>`)
	case len(posted) == 0 && before.IsZero():
		b.WriteString(`<p class="text-sm text-fg2" data-content-posted-none>Nothing posted yet.</p>`)
	case len(posted) == 0:
		b.WriteString(`<p class="text-sm text-fg2" data-content-posted-none>Nothing older.</p>`)
	default:
		b.WriteString(`<ul class="` + ui.OfficerCardGridClass + `">`)
		for _, d := range posted {
			b.WriteString(postedCardHTML(d))
		}
		b.WriteString(`</ul>`)
	}
	if !before.IsZero() {
		b.WriteString(`<a href="` + esc(back) + `" class="text-sm text-fg underline underline-offset-2" data-content-posted-newest>Back to the newest</a>`)
	}
	if !next.IsZero() {
		more := back + "&" + officerPostedBeforeParam + "=" + url.QueryEscape(next.UTC().Format(time.RFC3339Nano))
		b.WriteString(`<a href="` + esc(more) + `" class="text-sm text-fg underline underline-offset-2" data-content-posted-more>Show older posts</a>`)
	}
	b.WriteString(`</section></div>`)
	return b.String(), true
}

// postedCardHTML is one sent post as a Posted card: what it did and where
// ("Posted on X"), when, its text, and a link to see it where muster can build
// one (postURL). Its ids are not drawn: the Activity tab's ⓘ has them.
func postedCardHTML(d plugins.Draft) string {
	esc := html.EscapeString
	at := sentAt(d)
	link := ""
	if u := postURL(d.VenueText(), d.Target().Kind, d.ExternalRef); u != "" {
		link = `<a href="` + esc(u) + `" target="_blank" rel="noopener noreferrer" class="self-start text-sm text-fg underline underline-offset-2" data-content-post-link>See the post</a>`
	}
	return `<li class="min-w-0" data-content-posted="` + strconv.FormatInt(d.ID, 10) + `"><div class="flex w-full min-w-0 flex-col gap-2 rounded-xl bg-bg px-3 py-3 ring-1 ring-inset ring-edge">` +
		`<span class="flex flex-wrap items-center gap-2"><span class="` + ui.OfficerKindBadgeClass + `">` + esc(venueWords(d.VenueText())) + `</span>` +
		`<time class="min-w-0 flex-1 text-xs text-fg2" datetime="` + at.UTC().Format(time.RFC3339) + `" data-content-posted-at>` + esc(fmtTime(at)) + `</time></span>` +
		`<span class="text-xs font-medium text-fg" data-content-posted-what>` + esc(sentWords(d)) + `</span>` +
		postedBodyHTML(d) + link + `</div></li>`
}

// postedBodyHTML is a Posted card's text, as written (sentTextHTML: a record
// of what went out, not a decision); a text showing a hidden character's flag
// or a look-alike word says so under it, with the spelled-out form behind an
// ⓘ (sentSpelledHTML).
func postedBodyHTML(d plugins.Draft) string {
	st := sentTextHTML(d.Body)
	out := `<span class="` + ui.OfficerCardTextClass + `" data-content-body>` + st.html + `</span>`
	if !st.marked() {
		return out
	}
	return out + `<span class="flex flex-wrap items-center gap-2"><span class="flex min-w-0 flex-1 flex-col gap-1">` +
		st.notesHTML(`<span class="text-xs font-medium text-fg" `, `</span>`) + `</span>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "content-posted-" + strconv.FormatInt(d.ID, 10) + "-text", Label: "This post's text spelled out", Heading: "Its text, spelled out",
			Extra: g.Raw(sentSpelledHTML(d.Body))}) + `</span>`
}

// officerTemplateRowHTML is one template on the officer page's Content tab:
// its step, key and venue, its body, whether it is suspended, and — for a
// manager of a set that can still approve — Suspend or Resume.
func officerTemplateRowHTML(t plugins.ContentTemplate, back string, manage bool) string {
	esc := html.EscapeString
	id := strconv.FormatInt(t.ID, 10)
	state, verb, label := "live", "suspend", "Suspend"
	if t.SuspendedAt != nil {
		state, verb, label = "suspended", "resume", "Resume"
	}
	out := `<div class="flex flex-col gap-1" data-officer-content-template="` + id + `" data-content-template-state="` + state + `">
<div class="flex flex-wrap items-center gap-2"><span class="text-sm text-fg"><span class="font-semibold">Opening DM, step ` + strconv.Itoa(t.Step) +
		`</span> · ` + esc(t.Venue) + ` · ` + esc(t.Key) + `</span><span class="` + ui.AsksPillClass + `">` + state + `</span>`
	if manage {
		out += `<form method="POST" action="` + contentTemplatesPath + `/` + id + `/` + verb + `"><input type="hidden" name="return" value="` + esc(back) + `">` +
			`<button type="submit" class="` + adminQuiet + `" data-content-template-` + verb + `>` + label + `</button></form>`
	}
	return out + `</div>
<pre class="` + ui.ProseWidthClass + ` whitespace-pre-wrap break-words text-xs text-fg2">` + esc(t.Body) + `</pre></div>`
}

// contentEntryHref is entry id's detail (its page; the card loads it into the
// officer page's sheet).
func contentEntryHref(id int64) string {
	return contentEntriesPath + "/" + strconv.FormatInt(id, 10)
}

// contentEntryCardHTML is one entry as a card: its venue, when it posts (day
// and time in its own zone: contentWhenWords), its state, its first lines and
// its images. The whole card opens its detail — in a sheet with script
// (hx-get into ui.OfficerSheetMountID), its page without.
func contentEntryCardHTML(cs plugins.ContentSet, e plugins.ContentEntry, scheds []builtin.Schedule, now time.Time) string {
	esc := html.EscapeString
	st := plugins.EntryState(cs, e, now)
	href := esc(contentEntryHref(e.ID))
	stateWords := contentStateWords(st)
	if st == plugins.ContentStateInVeto {
		stateWords += " until " + timeIn(*plugins.VetoEndsAt(cs, e), e.TZ)
	}
	var b strings.Builder
	b.WriteString(`<li class="min-w-0" data-content-entry="` + strconv.FormatInt(e.ID, 10) + `" data-content-state="` + esc(st) + `">` +
		`<a href="` + href + `" hx-get="` + href + `" hx-target="#` + ui.OfficerSheetMountID + `" hx-swap="innerHTML" hx-push-url="false" class="` + ui.OfficerCardClass + `" data-content-card>` +
		`<span class="flex flex-wrap items-center gap-2"><span class="` + ui.OfficerKindBadgeClass + `">` + esc(venueWords(e.Venue)) + `</span>` +
		`<span class="min-w-0 flex-1 text-xs text-fg2" data-content-when>` + esc(contentWhenWords(cs, e, scheds, now)) + `</span></span>` +
		`<span class="text-xs font-medium text-fg" data-content-state-words>` + esc(capFirst(stateWords)) + `</span>` +
		`<span class="` + ui.OfficerCardTextClass + `" data-content-body>` + esc(e.Body) + `</span>` + contentCardThumbsHTML(e) + `</a></li>`)
	return b.String()
}

// contentCardThumbsHTML is a card's images (no link: the card is one), or
// "media later" / how many videos.
func contentCardThumbsHTML(e plugins.ContentEntry) string {
	if e.MediaPurgedAt != nil {
		return `<span class="text-xs text-fg2" data-content-media-purged>media deleted: no longer needed</span>`
	}
	if len(e.Media) == 0 {
		return `<span class="text-xs text-fg2" data-content-media-later>media later</span>`
	}
	var b strings.Builder
	videos := 0
	b.WriteString(`<span class="flex flex-wrap gap-1" data-content-thumbs>`)
	for i, m := range e.Media {
		if strings.HasPrefix(m.ContentType, "image/") {
			b.WriteString(`<img src="` + contentMediaLink(e.ID, i) + `" alt="" loading="lazy" class="h-14 w-14 rounded object-cover ring-1 ring-line" data-content-thumb>`)
		} else {
			videos++
		}
	}
	if videos > 0 {
		b.WriteString(`<span class="text-xs text-fg2">` + strconv.Itoa(videos) + ` video` + map[bool]string{true: "s", false: ""}[videos > 1] + `</span>`)
	}
	b.WriteString(`</span>`)
	return b.String()
}

// timeIn is t in the zone tz names (UTC when it names none muster knows), as
// the page says a moment: "Tue 15 Jan 2030, 17:30 CET".
func timeIn(t time.Time, tz string) string {
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "" {
		loc = time.UTC
	}
	return t.In(loc).Format("Mon 2 Jan 2006, 15:04 MST")
}

// contentWhenWords is when entry e posts, in its own zone: when it was posted,
// for a posted one; else its day and, when a schedule of the officer's
// matched to its venue (scheduleVenue) fires ON that day (in its zone, from
// now when the day has begun), the time of that day's first fire ("around":
// it posts on that pass). 🔴 A schedule of another venue, or a fire after the
// day, is never said: either is a time it does not post at, so the entry then
// says its day alone.
func contentWhenWords(cs plugins.ContentSet, e plugins.ContentEntry, scheds []builtin.Schedule, now time.Time) string {
	st := plugins.EntryState(cs, e, now)
	if st == plugins.ContentStatePosted && e.ConsumedAt != nil {
		return "Posted " + timeIn(*e.ConsumedAt, e.TZ)
	}
	day := e.PostOn.Format("Mon 2 Jan 2006")
	switch st {
	case plugins.ContentStateVetoed, plugins.ContentStateMissed, plugins.ContentStateFailed, plugins.ContentStateWithdrawn, plugins.ContentStateExpired:
		return "Was for " + day
	}
	loc, err := time.LoadLocation(e.TZ)
	if err != nil || e.TZ == "" {
		loc = time.UTC
	}
	start := time.Date(e.PostOn.Year(), e.PostOn.Month(), e.PostOn.Day(), 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1)
	from := start
	if now.After(from) {
		from = now
	}
	var at *time.Time
	for _, sch := range scheds {
		if !sch.Enabled || scheduleVenue(sch) != e.Venue {
			continue
		}
		c, err := builtin.ParseCron(sch.Cron)
		if err != nil {
			continue
		}
		if t, ok := c.Next(from.Add(-time.Second)); ok && t.Before(end) && (at == nil || t.Before(*at)) {
			at = &t
		}
	}
	if at == nil {
		return "Posts on " + day
	}
	return "Posts around " + timeIn(*at, e.TZ)
}

// contentSetStatusWords is a set's status as the page says it.
func contentSetStatusWords(status string) string {
	switch status {
	case plugins.ContentSetPending:
		return "Waiting for your approval"
	case plugins.ContentSetApproved:
		return "Approved"
	case plugins.ContentSetRejected:
		return "Rejected"
	case plugins.ContentSetSuspended:
		return "Suspended"
	}
	return capFirst(status)
}

// contentStateWords is an entry state as the page says it.
func contentStateWords(st string) string {
	switch st {
	case plugins.ContentStateScheduled:
		return "scheduled"
	case plugins.ContentStateWaitingMedia:
		return "waiting for media"
	case plugins.ContentStateInVeto:
		return "in its veto window"
	case plugins.ContentStateDue:
		return "due"
	case plugins.ContentStateApproved:
		return "approved, not sent yet"
	case plugins.ContentStateFailed:
		return "approved, then failed: not sent"
	case plugins.ContentStateWithdrawn:
		return "approved, then withdrawn or rejected: not sent"
	case plugins.ContentStateExpired:
		return "approved, then expired unsent"
	case plugins.ContentStateUnconfirmed:
		return "collected with no result: it may have been posted"
	case plugins.ContentStatePosted:
		return "posted"
	case plugins.ContentStateVetoed:
		return "vetoed"
	case plugins.ContentStateMissed:
		return "missed"
	case plugins.ContentStatePending:
		return "waiting for your approval of the set"
	}
	return st
}
