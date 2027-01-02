package api

import (
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/textscreen"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A CONTENT ENTRY'S DETAIL: GET /plugins/content-entries/{id}
//
// What a card of the officer page's Content tab opens: the WHOLE post text,
// every image (and a link to each video), when it posts, its state, its
// history — the set approved, its media bound, its veto window, vetoed (and
// why) or approved for posting, posted (with the post's link where muster can
// build one) — and Veto where it still applies. Loaded into the page's sheet
// (htmx: ui.OfficerModalHTML, a fragment); a page of its own otherwise, so the
// card's link works with no script.
//
// 🔴 OWNER- (OR MANAGER-) SCOPED, AS THE ENTRY'S OTHER ROUTES: the entry is
// read under the viewer's principal (row-level security: their own, or a
// team's they are in), then held to the decider rule (contentDeciderRefusal:
// its owner, or a manager of its team). Anything else — another owner's
// entry, a team member who does not manage it, an id that does not exist —
// is the same 404, naming nothing.
// ---------------------------------------------------------------------------

// handleContentEntryDetail is GET /plugins/content-entries/{id}.
func (s *Server) handleContentEntryDetail(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "HX-Request")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	ps, ok := s.contentStore()
	if err != nil || id <= 0 || !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	e, cs, err := ps.ContentEntry(ctx, id)
	if err != nil {
		if !errors.Is(err, plugins.ErrNotFound) {
			s.logger.Printf("plugins: content entry %d detail: %v", id, err)
			http.Error(w, "the entry could not be read right now", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
		return
	}
	p := authz.MustFrom(ctx)
	if contentDeciderRefusal(p, cs, false) != "" {
		http.NotFound(w, r)
		return
	}
	sc := officerScope{Owner: cs.OwnerID, Team: cs.OwnerID != p.UserID, Manage: true}
	if sc.Team {
		sc.Name = s.teamNames(ctx, []int64{cs.OwnerID})[cs.OwnerID]
	}
	var scheds []builtin.Schedule
	if s.officerStore != nil {
		if list, err := s.officerStore.ListSchedules(ctx, cs.OwnerID, cs.Officer); err == nil {
			scheds = list
		}
	}
	heading := capFirst(plugins.TargetPost)
	if e.TargetKind != "" {
		heading = capFirst(e.TargetKind)
	}
	heading += " to " + venueWords(e.Venue)
	body := contentEntryDetailHTML(sc, cs, e, scheds, time.Now())
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(ui.OfficerModalHTML(heading, body)))
		return
	}
	back := officerHref(sc, cs.Officer, "") + joinQuery(sc, officerTabParam+"="+officerTabContent)
	page := `<section class="` + adminCard + `"><p class="text-xs"><a href="` + html.EscapeString(back) + `" class="text-fg2 underline-offset-2 hover:underline">← ` +
		html.EscapeString(ui.OfficerPlainName("", cs.Officer)) + `</a></p><h1 class="text-base font-semibold text-fg">` + html.EscapeString(heading) + `</h1>` + body + `</section>`
	s.writeNavDocument(w, r, http.StatusOK, heading, ui.NavOfficers, false, `<div class="flex min-w-0 flex-col gap-4">`+page+`</div>`)
}

// contentEntryDetailHTML is entry e's detail (of set cs, its officer's
// schedules scheds), the body of the sheet and of the page alike.
func contentEntryDetailHTML(sc officerScope, cs plugins.ContentSet, e plugins.ContentEntry, scheds []builtin.Schedule, now time.Time) string {
	esc := html.EscapeString
	st := plugins.EntryState(cs, e, now)
	var b strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col gap-3" data-content-detail="` + strconv.FormatInt(e.ID, 10) + `" data-content-state="` + esc(st) + `">`)
	b.WriteString(`<p class="text-sm text-fg2" data-content-when>` + esc(contentWhenWords(cs, e, scheds, now)) + ` · ` + esc(textplain.Title(cs.Title)) + `</p>`)
	b.WriteString(`<p class="text-sm font-medium text-fg" data-content-state-words>` + esc(capFirst(contentStateWords(st))) + `</p>`)
	// The whole text, as written (screened when the set was created).
	// Capped at the prose measure (ui.ProseWidthClass): on a wide screen the
	// page's card is wide, and a post at full width is unreadable.
	b.WriteString(`<p class="` + ui.ProseWidthClass + ` whitespace-pre-wrap break-words text-sm text-fg" data-content-body>` + esc(e.Body) + `</p>`)
	if e.MediaPurgedAt != nil {
		b.WriteString(`<p class="text-xs text-fg2" data-content-media-purged>Its images were deleted once it could no longer be posted.</p>`)
	} else if len(e.Media) == 0 {
		b.WriteString(`<p class="text-xs text-fg2" data-content-media-later>Its images come later: you can veto it once they are added.</p>`)
	} else {
		b.WriteString(`<div class="flex flex-col gap-2" data-content-media>`)
		for i, m := range e.Media {
			link := contentMediaLink(e.ID, i)
			if strings.HasPrefix(m.ContentType, "image/") {
				b.WriteString(`<img src="` + link + `" alt="" loading="lazy" class="` + ui.OfficerMediaClass + `" data-content-image>`)
			} else {
				b.WriteString(`<a href="` + link + `" class="text-sm text-fg underline underline-offset-2" data-content-video>Video ` + strconv.Itoa(i+1) + `</a>`)
			}
		}
		b.WriteString(`</div>`)
	}
	// Its history, oldest first.
	type step struct {
		at    time.Time
		words string
	}
	var steps []step
	steps = append(steps, step{cs.CreatedAt, "Planned in the set"})
	if cs.DecidedAt != nil {
		steps = append(steps, step{*cs.DecidedAt, "The set was " + strings.ToLower(contentSetStatusWords(cs.Status))})
	}
	if e.MediaBoundAt != nil {
		steps = append(steps, step{*e.MediaBoundAt, "Its images were added"})
	}
	if e.VetoedAt != nil {
		w := "You vetoed it"
		if e.VetoReason != nil && strings.TrimSpace(*e.VetoReason) != "" {
			w += ": " + textscreen.VisibleEscape(*e.VetoReason)
		}
		steps = append(steps, step{*e.VetoedAt, w})
	}
	if e.ConsumedAt != nil {
		w := "Approved for posting"
		if st == plugins.ContentStatePosted {
			w = "Posted"
		}
		steps = append(steps, step{*e.ConsumedAt, w})
	}
	b.WriteString(`<ol class="flex flex-col gap-1" data-content-history>`)
	for _, x := range steps {
		b.WriteString(`<li class="flex flex-wrap gap-x-2 text-sm"><span class="text-fg">` + esc(x.words) + `</span><span class="text-xs text-fg2">` + esc(timeIn(x.at, e.TZ)) + `</span></li>`)
	}
	if end := plugins.VetoEndsAt(cs, e); end != nil && st == plugins.ContentStateInVeto {
		b.WriteString(`<li class="text-sm text-fg2">You can veto it until ` + esc(timeIn(*end, e.TZ)) + `</li>`)
	}
	b.WriteString(`</ol>`)
	links := ""
	if e.ExternalRef != nil {
		if u := postURL(e.Venue, e.TargetKind, *e.ExternalRef); u != "" {
			links = `<a href="` + esc(u) + `" target="_blank" rel="noopener noreferrer" class="text-sm text-fg underline underline-offset-2" data-content-post-link>See the post</a>`
		}
	}
	code := "content entry " + strconv.FormatInt(e.ID, 10) + " · key " + e.Key + " · set " + strconv.FormatInt(cs.ID, 10) + " · venue " + e.Venue + " · " + e.TargetKind + " · zone " + e.TZ
	if e.ExternalRef != nil {
		code += " · reference " + *e.ExternalRef
	}
	b.WriteString(`<div class="flex flex-wrap items-center justify-end gap-2">` + links +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "content-entry-" + strconv.FormatInt(e.ID, 10) + "-info", Label: "Details of this post", Heading: "Details",
			Lead: "What muster records for it:", Code: code}) + `</div>`)
	// Veto, where it still applies: not yet approved for posting, not vetoed,
	// its set approved and running.
	switch st {
	case plugins.ContentStateScheduled, plugins.ContentStateWaitingMedia, plugins.ContentStateInVeto, plugins.ContentStateDue:
		back := officerHref(sc, cs.Officer, "")
		b.WriteString(`<form method="POST" action="` + contentEntriesPath + `/` + strconv.FormatInt(e.ID, 10) + `/veto" class="flex flex-col gap-2" data-content-veto-form>` +
			`<input type="hidden" name="return" value="` + esc(back) + `">` +
			`<button type="submit" class="` + adminQuiet + ` ` + ui.OfficerRowButtonClass + `" data-content-veto>Veto: never post this</button></form>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}
