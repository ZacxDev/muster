package api

import (
	"html"
	"net/http"
	"strconv"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/suggest"
	"github.com/ZacxDev/muster/internal/ui"
	g "maragu.dev/gomponents"
)

// SuggestOffNeedsKey is the Suggested replies section's line when the server
// has no OpenRouter key: what is missing, never the variable's name.
const SuggestOffNeedsKey = "Off — needs an OpenRouter key on the server."

// The states the server's own setting decides, in words; the setting's name
// is in the admin's ⓘ (accountSuggestSection's serverSet).
const (
	SuggestServerOffText = "Off for everyone on this server."
	SuggestNoDBOffText   = "Off for everyone: this server has no database, so there is no per-user switch here."
	SuggestNoDBOnText    = "On for everyone. This server has no database, so it cannot be turned off per user here."
)

// SuggestLead is the Suggested replies section's one plain line. It keeps
// the one fact a person must know before turning them on — what is sent, and
// on whose key — in words; the rest is in its ⓘ (SuggestHowItWorks).
const SuggestLead = "Reply ideas above the message box when a session hands back to you. A tap fills the box and never sends; making them sends the conversation to an AI service on your key."

// SuggestHowItWorks is the ⓘ sheet's lead: the whole of how it works.
const SuggestHowItWorks = "When a mirrored Claude Code session hands control back, up to three AI-suggested replies appear above the message box. " +
	"A tap fills the box and never sends. Generating them sends your messages, the session's focus and the end of the conversation to OpenRouter on your key."

// SuggestDetailsSheetID is the section's ⓘ.
const SuggestDetailsSheetID = "suggest-details"

// suggestDetailsSheet is the section's ⓘ: how suggested replies work, and
// the caller's counts (suggestUsageReadout) under it when they were read.
func suggestDetailsSheet(usage string) ui.InfoSheet {
	sh := ui.InfoSheet{ID: SuggestDetailsSheetID, Label: "How suggested replies work", Heading: "Suggested replies", Lead: SuggestHowItWorks}
	if usage != "" {
		sh.Extra = g.Raw(`<p class="text-sm font-medium text-fg">Your counts</p>` + usage)
	}
	return sh
}

// accountSuggestSection is the Account page's "Suggested replies" section:
// the caller's own toggle (POST /account/suggest, back to this page), saying
// what is on and why it is not — the server's kill switch, the auto-pause —
// and the caller's usage (suggest.Engine.Stats: shown, filled, sent, the fill
// rate, the mean edit distance). "" when the server has no suggestions at all.
func (s *Server) accountSuggestSection(r *http.Request) string {
	eng := s.ext.Suggest
	if eng == nil {
		return ""
	}
	// ONE plain line in the top layer; how it works and the caller's counts
	// are behind its ⓘ (suggestDetailsSheet).
	head := func(usage string) string {
		return `<section id="suggest" data-testid="suggest-settings" data-settings-card class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h2 class="text-base font-semibold text-fg">Suggested replies</h2>
<div class="flex items-center gap-1"><p class="text-sm text-fg2" id="suggest-lead">` + SuggestLead + `</p>` + ui.InfoSheetHTML(suggestDetailsSheet(usage)) + `</div>
`
	}
	saved := ""
	if r.URL.Query().Get("suggest") == "saved" {
		saved = `<p role="status" class="text-sm font-semibold text-fg">Saved.</p>
`
	}
	form := func(on bool, label string) string {
		v := "0"
		if on {
			v = "1"
		}
		return `<form method="POST" action="/account/suggest"><input type="hidden" name="on" value="` + v + `"><input type="hidden" name="back" value="account">
<button type="submit" id="suggest-toggle" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">` + label + `</button></form>
`
	}
	state := func(id, text string) string {
		return `<p id="suggest-state" data-state="` + id + `" class="text-sm text-fg">` + text + `</p>
`
	}
	// A state the SERVER's setting decides says so in words; the setting's name
	// is in the admin's ⓘ (SetupSheet: withheld, and absent, for anyone else),
	// as the no-key state's reason is below.
	admin := authz.IsAdmin(r.Context())
	serverSet := func(id, words, lead, code string) string {
		return `<div class="flex items-center gap-1">` + state(id, html.EscapeString(words)) +
			ui.InfoSheetHTML(ui.SetupSheet("suggest-server-setup", "How the server sets suggested replies", lead, code, admin)) + `</div>
`
	}
	if eng.Off {
		return head("") + serverSet("server-off", SuggestServerOffText, "The server's setting:", "MUSTER_SUGGEST=off") + `</section>`
	}
	// 🔴 "On." WITH NO KEY BEHIND IT WAS A FALSE STATE: the engine records "no
	// OpenRouter key" and makes no call. The registry (internal/cmd/server
	// features.go) is what knows the server has no key, and on a keyless
	// install with no credential store it says OFF — so this section says Off,
	// with the registry's reason, and offers no switch that would do nothing.
	//
	// The registry's reason names a variable, so it is in the admin's ⓘ: the
	// line says what is missing in words (the jargon audit's F087).
	if f, ok := s.feature(features.SuggestedReplies); ok && f.State == features.Off {
		// The link is everyone's: the feature's Features sheet is itself
		// withheld for anyone but an admin, and says to ask their admin.
		words, link := SuggestOffNeedsKey, `<a href="`+ui.FeatureHref(features.SuggestedReplies)+`" class="text-sm text-accent underline">How to turn them on</a>
`
		if !admin {
			words += " Your admin can turn them on."
		}
		return head("") + `<div class="flex items-center gap-1">` + state("off-needs-key", html.EscapeString(words)) +
			ui.InfoSheetHTML(ui.SetupSheet("suggest-setup", "What suggested replies need", "What the server reports:", f.Reason, admin)) + `</div>
` + link + `</section>`
	}
	owner := requestOwner(r.Context())
	usage := s.suggestUsageReadout(r, owner)
	outcome := eng.Enabled(r.Context(), owner)
	if eng.Prefs == nil && outcome == suggest.OutcomeUserOff {
		return head(usage) + serverSet("off", SuggestNoDBOffText, "This setting on the server turns them on for everyone:", "MUSTER_SUGGEST=on") + `</section>`
	}
	if eng.Prefs == nil && outcome != suggest.OutcomePaused {
		return head(usage) + serverSet("on", SuggestNoDBOnText, "The server's setting:", "MUSTER_SUGGEST=on") + `</section>`
	}
	switch outcome {
	case suggest.OutcomeUserOff:
		return head(usage) + saved + state("off", "Off. They stay off until you turn them on.") + form(true, "Turn suggested replies on") + `</section>`
	case suggest.OutcomePaused:
		return head(usage) + saved + state("paused", "Paused: after "+strconv.Itoa(suggest.AutoPauseMinShown)+" sets were shown, fewer than "+
			strconv.Itoa(suggest.AutoPauseRatePercent)+"% of them were tapped. Turning them back on starts the count over.") +
			form(true, "Turn suggested replies back on") + `</section>`
	}
	return head(usage) + saved + state("on", "On.") + form(false, "Turn suggested replies off") + `</section>`
}

// suggestUsageReadout is the caller's counts as one short list; "" when they
// cannot be read.
func (s *Server) suggestUsageReadout(r *http.Request, owner int64) string {
	t, err := s.ext.Suggest.Stats(r.Context(), owner)
	if err != nil {
		s.logger.Printf("suggest: owner %d: read the counts: %v", owner, err)
		return ""
	}
	n := func(v int64) string { return strconv.FormatInt(v, 10) }
	rate, edit := "—", "—"
	if t.Shown > 0 {
		rate = strconv.FormatFloat(t.FillPercent(), 'f', 1, 64) + "%"
	}
	if t.Sent > 0 {
		edit = strconv.FormatFloat(t.MeanEdit(), 'f', 1, 64) + " characters"
	}
	paused := "no"
	if t.Paused {
		paused = "yes"
	}
	row := func(id, k, v string) string {
		return `<div class="flex justify-between gap-3"><dt class="text-fg2">` + k + `</dt><dd id="suggest-usage-` + id + `" class="tabular-nums text-fg">` + v + `</dd></div>`
	}
	return `<dl id="suggest-usage" data-testid="suggest-usage" class="flex flex-col gap-1 text-sm">` +
		row("shown", "Sets shown", n(t.Shown)) + row("filled", "Tapped", n(t.Filled)) + row("sent", "Sent after a tap", n(t.Sent)) +
		row("rate", "Tap rate", rate) + row("edit", "Mean edit before sending", edit) + row("paused", "Paused", paused) + `</dl>
`
}
