package api

import (
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE LANDER'S PAGE (docs/lander.md, "Your page"): what is being tested, what
// waits and for what, what needs its owner, what landed and what was sent
// back, in plain words, with the owner's buttons. Pull request numbers,
// commits, test names and reviewers' findings are behind each row's ⓘ.

const landerPath = "/lander"

// The page's buttons (POST /lander/do, do=).
const (
	landerDoStop     = "stop"
	landerDoPractise = "practise"
	landerDoStart    = "start"
	landerDoHold     = "hold"
	landerDoRelease  = "release"
	landerDoEnd      = "end"
	landerDoWithdraw = "withdraw"
	landerDoConfirm  = "confirm-rule"
	landerDoScore    = "scoreboard"
)

// landerDecisions are the buttons that answer a change that needs its owner.
var landerDecisions = map[string]string{lander.DecisionAllow: "Land it anyway", lander.DecisionAgain: "Check it again", lander.DecisionTurnDown: "Turn it down",
	lander.DecisionAllowGate: "Yes, it may change the checks"}

// landerAllows are the buttons that let something through (POST
// /lander/allow). 🔴 EVERY OTHER ONE ONLY SLOWS THE LANDER DOWN, so it needs no
// fresh sign-in; a new button that lets anything go on belongs here.
func landerAllows(do string) bool {
	return slices.Contains([]string{landerDoStart, landerDoRelease, landerDoEnd, landerDoConfirm, lander.DecisionAllow, lander.DecisionAgain, lander.DecisionAllowGate}, do)
}

// LanderStepUp refuses one of them on a stale sign-in, and LanderStepUpWhy is
// the confirm dialog's sentence.
const LanderStepUp = "Letting a change go on needs a recent sign-in. Confirm it's you, then press it again."

func LanderStepUpWhy() string {
	return "Letting a change go on needs a sign-in from the last " + stepup.WindowText() + "."
}

var landerAllowGate = freshGate{route: "POST " + landerPath + "/allow", refusal: LanderStepUp, why: LanderStepUpWhy,
	page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
		s.renderLanderPage(w, r, http.StatusForbidden, msg)
	}}

// landerButton is one form of one button. fields are name, value pairs.
func landerButton(label, do string, fields ...string) string {
	var b strings.Builder
	to, gate := landerPath+"/do", ""
	if landerAllows(do) {
		to, gate = landerPath+"/allow", " data-step-up-form"
	}
	id := "lander-do-" + do // the same button when the page is drawn again (ui.LanderLiveScript)
	if len(fields) > 1 {
		id += "-" + html.EscapeString(fields[1])
	}
	b.WriteString(`<form id="` + id + `" method="POST" action="` + to + `" hx-boost="false"` + gate + `><input type="hidden" name="do" value="` + do + `">`)
	for i := 0; i+1 < len(fields); i += 2 {
		b.WriteString(`<input type="hidden" name="` + fields[i] + `" value="` + html.EscapeString(fields[i+1]) + `">`)
	}
	b.WriteString(`<button type="submit" class="` + pageQuietButton + `" data-lander-do="` + do + `">` + html.EscapeString(label) + `</button></form>`)
	return b.String()
}

func (s *Server) handleLanderPage(w http.ResponseWriter, r *http.Request) {
	s.renderLanderPage(w, r, http.StatusOK, landerSaid[r.URL.Query().Get("said")])
}

func (s *Server) renderLanderPage(w http.ResponseWriter, r *http.Request, code int, said string) {
	if !s.landerOn() || requestOwner(r.Context()) != authz.OperatorUserID {
		http.NotFound(w, r)
		return
	}
	mark := s.streamMark(r.Context()) // before what it draws is read
	v, err := s.landerView(r.Context())
	if err != nil {
		s.logger.Printf("lander: page: %v", err)
		s.writeNavDocument(w, r, http.StatusInternalServerError, "Landing changes", "", true, problemNode("This could not be read. Try again in a moment."))
		return
	}
	s.writeNavDocument(w, r, code, "Landing changes", "", true, landerPageHTML(v, said, s.lander.now())+s.stepUpFormsHTML(r, LanderStepUpWhy())+
		ui.LanderLiveScript(landerPath, landerLivePath, EventLanderChanged, mark))
}

// landerSaid is what the page says after a button that could not do what it
// says.
var landerSaid = map[string]string{
	"late":     "It was too late: that change is being landed at this moment.",
	"question": "This question has changed. Read it again.",
	"changed":  "Something changed before you pressed that. This is how it is now.",
}

func landerPageHTML(v landerView, said string, now time.Time) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<div id="` + ui.LanderLiveID + `" class="flex min-w-0 flex-col gap-4" data-testid="lander-page" data-mode="` + string(v.Mode) + `"><div class="` + ui.NavCardGridClass + `">
`)
	section := func(title, testid string) {
		b.WriteString(`<section class="` + usageCardClass + `" data-testid="` + testid + `"><h2 class="text-sm font-semibold text-fg">` + title + "</h2>\n")
	}

	// What it is doing now.
	head, lead := "Landing changes", "Changes that pass every test and both reviewers become part of the main version on their own."
	switch v.Mode {
	case lander.ModeShadow:
		head, lead = "Practising", "Changes are tested and reviewed as if for real, but nothing is landed."
	case lander.ModeOff:
		head, lead = "Stopped", "Nothing is tested, and nothing lands."
	}
	b.WriteString(`<section class="` + usageCardClass + `"><h1 class="text-balance text-base font-semibold text-fg" data-lander-head>` + head + `</h1>
<p class="text-sm text-fg2">` + lead + `</p>` + problemNode(said) + `<div class="flex flex-wrap gap-2">`)
	if v.Mode != lander.ModeOff {
		b.WriteString(landerButton("Stop", landerDoStop))
	}
	if v.Mode != lander.ModeShadow {
		b.WriteString(landerButton("Only practise", landerDoPractise))
	}
	if v.Mode != lander.ModeOn {
		b.WriteString(landerButton("Start landing", landerDoStart))
	}
	b.WriteString("</div></section>\n")

	if v.Blind != "" {
		section("It cannot see", "lander-blind")
		b.WriteString(`<p class="text-sm text-fg">` + esc(v.Blind) + ` Until it can, it does not see who changes the main version. Look on GitHub whether its app is still there.</p></section>` + "\n")
	}
	if v.Rule != "" {
		section("The main version's lock", "lander-rule")
		b.WriteString(`<p class="text-sm text-fg">` + esc(v.Rule) + `</p>`)
		if v.Rule == lander.RuleEdited || v.Rule == lander.RuleUnconfirmed {
			ask := "If you changed it yourself, say so. If not, look at it before you do."
			if v.Rule == lander.RuleUnconfirmed {
				ask = "Look at it once, then say it is right."
			}
			if v.state.RuleHidden {
				ask += " The Lander could not read one part of it: who else may pass it. Only you can see that."
			}
			b.WriteString(`<div class="flex items-center gap-1"><p class="text-sm text-fg2">` + ask + `</p>` + landerRuleHelp + `</div>` +
				landerButton("It is as I want it", landerDoConfirm, "rule", v.state.RuleNow))
		}
		b.WriteString("</section>\n")
	}

	byID := map[string]landerChange{}
	for _, c := range append(append([]landerChange{}, v.Queue...), v.Ended...) {
		byID[strconv.Itoa(c.PR)+c.SHA] = c
	}
	text := func(s string) template.HTML { return template.HTML(esc(s)) }
	row := func(c lander.Change, line template.HTML, buttons ...string) {
		id := strconv.FormatInt(c.ID, 10)
		b.WriteString(`<li class="` + flowsCardClass + `" data-lander-change="` + id + `" data-state="` + string(c.State) + `">
<div class="flex items-center gap-1"><span class="min-w-0 break-words text-sm font-semibold text-fg">` + esc(textplain.Title(c.Title)) + `</span>` + landerDetails(c, byID[strconv.Itoa(c.PR)+c.HeadSHA]) + `</div>
<span class="text-sm text-fg2" data-lander-line>` + string(line) + `</span>`)
		if c.Held {
			b.WriteString(landerHeldHTML(v.held, c))
		}
		if len(buttons) > 0 {
			b.WriteString(`<div class="flex flex-wrap gap-2">` + strings.Join(buttons, "") + `</div>`)
		}
		b.WriteString("</li>\n")
	}
	list := func(title, testid, empty string, cs []lander.Change, draw func(lander.Change)) {
		if len(cs) == 0 && empty == "" {
			return
		}
		section(title, testid)
		if len(cs) == 0 {
			b.WriteString(`<p class="text-sm text-fg2">` + empty + "</p></section>\n")
			return
		}
		b.WriteString(`<ul class="flex flex-col gap-2">` + "\n")
		for _, c := range cs {
			draw(c)
		}
		b.WriteString("</ul></section>\n")
	}
	pick := func(cs []lander.Change, states ...lander.ChangeState) []lander.Change {
		var out []lander.Change
		for _, c := range cs {
			for _, st := range states {
				if c.State == st {
					out = append(out, c)
				}
			}
		}
		return out
	}
	id := func(c lander.Change) string { return strconv.FormatInt(c.ID, 10) }

	list("Needs you", "lander-needs", "", pick(v.live, lander.NeedsOwner), func(c lander.Change) {
		bs := []string{}
		for _, d := range lander.Decisions(c.Kind) {
			label := landerDecisions[d]
			if d == lander.DecisionAllow && c.Kind == lander.KindUnseen {
				label = "I looked at it, go on"
			}
			bs = append(bs, landerButton(label, d, "id", id(c), "shown", c.Shown()))
		}
		line := c.Reason
		if c.Kind == lander.KindUnseen {
			line = "Part of it cannot be shown to the reviewers, so they cannot judge it. The details say which files. If you looked at it and it is fine, they judge the rest." // the names are behind the ⓘ
		}
		row(c, text(line), bs...)
	})
	hold := func(c lander.Change) []string {
		var out []string
		if !slices.ContainsFunc(v.held, func(r lander.Record) bool { return r.PR == c.PR && r.Kind == lander.RecordHold && r.Blocks(c.PR) }) {
			out = append(out, landerButton("Hold", landerDoHold, "id", id(c))) // of its own, whatever else reaches it
		}
		if c.Held {
			out = append(out, landerButton("Take it out", landerDoWithdraw, "id", id(c)))
		}
		return out
	}
	list("Being tested", "lander-testing", "Nothing right now.", pick(v.live, lander.InBatch), func(c lander.Change) {
		line := "All its tests are running, on top of the main version."
		if v.batch != nil && v.batch.Size > 1 {
			line = "All tests are running, together with the others here, on top of the main version."
		}
		if v.batch != nil && !v.batch.RerunAt.IsZero() {
			line = "A test failed. It is run once more, in case that was chance."
		}
		if c.Held {
			line = "It waits until you let it go on. Its test is being stopped."
		}
		row(c, text(line), hold(c)...)
	})
	list("Waiting", "lander-waiting", "Nothing right now.", pick(v.live, lander.Waiting), func(c lander.Change) { row(c, text(c.WaitingOn), hold(c)...) })
	// Everything the owner said, until they end it.
	if len(v.held) > 0 {
		section("You held or turned down", "lander-held")
		b.WriteString(`<ul class="flex flex-col gap-2">` + "\n")
		for _, r := range v.held {
			b.WriteString(`<li class="` + flowsCardClass + `">` + landerRecordHTML(r, now) + "</li>\n")
		}
		b.WriteString("</ul></section>\n")
	}
	list("Landed", "lander-landed", "", pick(v.recent, lander.Landed, lander.WouldLand), func(c lander.Change) {
		line := "Landed " + landerAgo(c.EndedAt, now) + "."
		if c.State == lander.WouldLand {
			line = "Would have landed " + landerAgo(c.EndedAt, now) + ". This was practice."
		}
		if c.RoutineGate() {
			line += " It changed the checks, and both reviewers called that routine."
		}
		row(c, line)
	})
	list("Sent back", "lander-rejected", "", pick(v.recent, lander.Rejected), func(c lander.Change) {
		row(c, text(c.Reason)+" ("+landerAgo(c.EndedAt, now)+")")
	})

	section("Every week", "lander-score")
	if v.state.PageID > 0 {
		b.WriteString(`<a href="` + pagePath(v.state.PageID) + `" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">How the code factory did</a>`)
	} else {
		b.WriteString(`<p class="text-sm text-fg2">The first scoreboard comes after the first full week.</p>`)
	}
	if v.state.PublishNow {
		b.WriteString(`<p class="text-sm text-fg2">This week's is being written.</p>`)
	} else {
		b.WriteString(landerButton("Write this week's so far", landerDoScore))
	}
	b.WriteString("</section>\n</div></div>")
	return b.String()
}

// landerRuleHelp is how to check the rule, and what of it the Lander cannot
// read.
var landerRuleHelp = ui.InfoSheetHTML(ui.InfoSheet{ID: "lander-rule-help", Label: "How to check it", Heading: "How to check it",
	Lead: "On GitHub, open the repository's Settings, then Rules, then Rulesets, and open the one that protects the main branch.",
	Code: "Bypass list: only the Lander's own app. No role, no team, no person, no other app.\n" +
		"Target: the main branch, and nothing under Exclude.\n" +
		"Rules: Restrict updates, Restrict deletions and Block force pushes are ticked.\n" +
		"Enforcement: Active.\n\n" +
		"The bypass list is the part the Lander may not be allowed to read, so only you can say it is right.",
	Multiline: true, Inline: true})

// landerHeldHTML is everything that stops change c, and the one button that lets
// it go on. 🔴 IT IS ABOUT THIS REQUEST, one commit with one diff, and about
// exactly the holds listed: Release refuses when either is another by now.
func landerHeldHTML(rs []lander.Record, c lander.Change) string {
	var b strings.Builder
	var ids []string
	b.WriteString(`<div class="flex flex-col gap-1" data-lander-holds>`)
	for _, r := range rs {
		if r.Blocks(c.PR) {
			b.WriteString(`<span class="text-sm text-fg" data-lander-record="` + strconv.FormatInt(r.ID, 10) + `">` + html.EscapeString(r.Why(c.PR)) + `</span>`)
		}
	}
	for _, id := range lander.Stops(rs, c.PR) {
		ids = append(ids, strconv.FormatInt(id, 10))
	}
	if len(ids) == 0 {
		return ""
	}
	all := ""
	if len(ids) > 1 {
		all = fmt.Sprintf(" from all %d", len(ids))
	}
	b.WriteString(`<span class="text-sm text-fg2">You can let it go on` + all + `, as it is now. If anything is pushed to it, it waits again.</span>` +
		landerButton("Let this version go on", landerDoRelease, "id", strconv.FormatInt(c.ID, 10), "records", strings.Join(ids, ",")) + `</div>`)
	return b.String()
}

// landerOld is how old a hold is when the page asks whether it is still needed.
const landerOld = 7 * 24 * time.Hour

// landerRecordHTML is one open hold or refusal by itself, with the button that
// ends it. 🔴 THE BUTTON SAYS WHAT IT DOES: every request that goes free is
// named, that later pushes go free too is said, and the list is sent along (End
// refuses any other).
func landerRecordHTML(r lander.Record, now time.Time) string {
	var b strings.Builder
	b.WriteString(`<div class="flex flex-col gap-1" data-lander-end="` + strconv.FormatInt(r.ID, 10) + `"><span class="text-sm text-fg">` + html.EscapeString(r.Why(r.PR)) + `</span>`)
	if now.Sub(r.At) > landerOld {
		b.WriteString(`<span class="text-sm text-fg2" data-lander-old>That was ` + string(landerAgo(r.At, now)) + `. Do you still need it?</span>`)
	}
	var names, ids []string
	for _, x := range r.Frees() {
		names = append(names, "“"+html.EscapeString(textplain.Title(x.Title))+"”")
	}
	for _, x := range r.FreesRequests() {
		ids = append(ids, strconv.FormatInt(x, 10))
	}
	line := "Nothing waits only because of this now."
	if len(names) > 0 {
		line = "It keeps back: " + strings.Join(names, ", ") + "."
	}
	switch n := r.LetGo(); {
	case n == 1:
		line += " You let one version go on already."
	case n > 1:
		line += fmt.Sprintf(" You let %d versions go on already.", n)
	}
	line += " Ending it frees all of that, and everything pushed to it later."
	b.WriteString(`<span class="text-sm text-fg2" data-lander-frees>` + line + `</span>`)
	b.WriteString(landerButton("End it", landerDoEnd, "record", strconv.FormatInt(r.ID, 10), "frees", strings.Join(ids, ",")) + `</div>`)
	return b.String()
}

// landerIDs reads a list of ids a button sent.
func landerIDs(s string) (out []int64) {
	for _, x := range strings.FieldsFunc(s, func(c rune) bool { return c == ',' }) {
		n, _ := strconv.ParseInt(x, 10, 64)
		out = append(out, n)
	}
	return out
}

// landerAgo is how long ago t was, in words that move on while the page is open.
func landerAgo(t, now time.Time) template.HTML {
	return template.HTML(ui.RelativeWhenHTML("", t, now))
}

// landerDetails is a change's ⓘ: everything technical about it, as text. 🔴 The
// reviewers' words are a model's, about untrusted code: escaped text, never
// markup (InfoSheet draws Code verbatim).
func landerDetails(c lander.Change, j landerChange) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Pull request #%d\nCommit %s\nAsked by %s\nReview round %d", c.PR, c.HeadSHA, c.AskedBy, c.Round)
	if c.Core {
		b.WriteString("\nTouches a core path: tested alone")
	}
	if len(c.GateFiles) > 0 {
		b.WriteString("\nChanges the checks themselves: " + strings.Join(c.GateFiles, ", "))
	}
	if len(c.WatchedFiles) > 0 {
		b.WriteString("\nTouches checks (the reviewers were told): " + strings.Join(c.WatchedFiles, ", "))
	}
	if c.Kind == lander.KindUnseen {
		b.WriteString("\n" + c.Reason)
	}
	if c.OwnerAllowed {
		b.WriteString("\nYou let it past the reviewers")
	}
	if c.CheckName != "" {
		b.WriteString("\nFailed test: " + c.CheckName + "\n" + c.CheckURL)
	}
	for _, r := range j.Reviews {
		fmt.Fprintf(&b, "\n\nReviewer %s: %s", r.Reviewer, r.Verdict)
		if r.Error != "" {
			fmt.Fprintf(&b, "\nNo verdict %d time(s); the last time: %s", r.Tries, r.Error)
		}
		if r.NoAnswer != "" {
			b.WriteString("\nThat means: " + r.NoAnswer)
		}
		if r.Summary != "" {
			b.WriteString("\n" + r.Summary)
		}
		if r.risk != nil {
			b.WriteString("\nCalls the change to the checks " + r.risk.Answer + ": " + r.risk.Why)
		}
		for _, f := range r.Findings {
			kind := "note"
			if f.Blocking {
				kind = "blocking"
			}
			fmt.Fprintf(&b, "\n- %s, %s:%d: %s\n  Evidence: %s", kind, f.File, f.Line, f.Scenario, f.Evidence)
		}
	}
	return ui.InfoSheetHTML(ui.InfoSheet{ID: "lander-change-" + strconv.FormatInt(c.ID, 10), Label: "Details of this change", Heading: "Details", Lead: textplain.Title(c.Title),
		Code: b.String(), Multiline: true, Inline: true})
}

// handleLanderAllow is the page's buttons that let something through. 🔴 THE
// ONLY DOOR THAT DOES: starting, releasing a hold, landing without an approval,
// taking back a refusal, allowing a change to the checks, confirming the rule.
// It is the browser's alone, after a fresh sign-in (landerAllowGate).
func (s *Server) handleLanderAllow(w http.ResponseWriter, r *http.Request) { s.landerPress(w, r, true) }

// handleLanderDo is the buttons that only slow it down, and the scoreboard's.
func (s *Server) handleLanderDo(w http.ResponseWriter, r *http.Request) { s.landerPress(w, r, false) }

func (s *Server) landerPress(w http.ResponseWriter, r *http.Request, allow bool) {
	if !s.landerOn() || requestOwner(r.Context()) != authz.OperatorUserID {
		http.NotFound(w, r)
		return
	}
	ctx, st, now := r.Context(), s.lander.store, s.lander.now()
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	do := r.PostFormValue("do")
	if landerAllows(do) != allow {
		http.Error(w, "that is not one of this page's buttons", http.StatusBadRequest)
		return
	}
	var err error
	switch do {
	case landerDoStop:
		err = st.SetMode(ctx, lander.ModeOff, s.lander.cfg.Mode, "with the button on the Lander's page", now)
		s.lander.kickNow()
	case landerDoPractise:
		err = st.SetMode(ctx, lander.ModeShadow, s.lander.cfg.Mode, "with the button on the Lander's page", now)
		s.lander.kickNow()
	case landerDoStart:
		err = st.SetMode(ctx, lander.ModeOn, s.lander.cfg.Mode, "with the button on the Lander's page", now)
	case landerDoHold:
		err = st.Hold(ctx, id, lander.ByOwner, now)
		s.lander.kickNow()
	case landerDoRelease:
		err = st.Release(ctx, id, landerIDs(r.PostFormValue("records")), now)
	case landerDoEnd:
		record, _ := strconv.ParseInt(r.PostFormValue("record"), 10, 64)
		err = st.End(ctx, record, landerIDs(r.PostFormValue("frees")), now)
	case landerDoWithdraw:
		err = st.Withdraw(ctx, id, now)
	case lander.DecisionAllow, lander.DecisionAgain, lander.DecisionTurnDown, lander.DecisionAllowGate:
		err = st.Decide(ctx, id, do, r.PostFormValue("shown"), now)
	case landerDoConfirm:
		err = st.ConfirmRule(ctx, r.PostFormValue("rule"), now)
	case landerDoScore:
		err = st.PublishNow(ctx)
	default:
		http.Error(w, "that is not one of this page's buttons", http.StatusBadRequest)
		return
	}
	to := landerPath
	if err != nil {
		switch code, _ := s.landerErr(do, err); code {
		case http.StatusConflict, http.StatusNotFound:
			to += "?said=changed"
			if errors.Is(err, lander.ErrTooLate) {
				to = landerPath + "?said=late"
			} else if errors.Is(err, lander.ErrQuestion) {
				to = landerPath + "?said=question"
			}
		default:
			http.Error(w, "that could not be recorded; go back and try again", http.StatusInternalServerError)
			return
		}
	} else {
		s.logger.Printf("lander: its owner pressed %s (change %d)", do, id)
		if allow {
			s.lander.kickNow() // told at once: it may not have been the owner
		}
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// accountLanderSection is the Account page's way to the Lander's page, for its
// owner.
func (s *Server) accountLanderSection(r *http.Request) string {
	if !s.landerOn() || requestOwner(r.Context()) != authz.OperatorUserID {
		return ""
	}
	return `<section id="lander" data-testid="lander-settings" data-settings-card class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h2 class="text-base font-semibold text-fg">Landing changes</h2>
<p class="text-sm text-fg2">What is being tested, what waits, and what became part of the main version.</p>
<a href="` + landerPath + `" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Open</a></section>`
}
