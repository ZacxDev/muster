package api

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
)

// THE OFFICER PAGE'S BUDGET CARD AND CHANGE MODEL (officer_needs_you.go
// officerBudgetHTML, needsYouHTML, runActionsHTML; officer_daily_limit.go's
// Edit limit; officer_model.go). Literal expected words and attributes.

// TestTheBudgetCardIsHeadedBudgetNotNeedsYou: the spend and run strip sits
// under "Budget" (its own card, id officer-budget), never under "Needs you",
// and says nothing about what needs the owner; with no strip (an HQ
// officer's) there is no card.
func TestTheBudgetCardIsHeadedBudgetNotNeedsYou(t *testing.T) {
	const strip = `<div class="flex flex-col gap-2" id="officer-run"><p data-run-spend="2.18/3.00">$2.18 of $3 today</p></div>`
	out := officerBudgetHTML(strip)
	if !regexp.MustCompile(`^<section class="[^"]*" id="officer-budget">\s*<h2 class="[^"]*">Budget</h2>\s*` + regexp.QuoteMeta(strip) + `</section>$`).MatchString(out) {
		t.Errorf("the Budget card is not one card headed Budget around the strip:\n%s", out)
	}
	if strings.Contains(out, "Needs you") || strings.Contains(out, "Nothing needs you") || strings.Contains(out, "data-needs-count") {
		t.Errorf("the Budget card speaks of what needs you:\n%s", out)
	}
	if got := officerBudgetHTML(""); got != "" {
		t.Errorf("no strip still draws a card: %q", got)
	}
}

// TestNeedsYouIsNotDrawnWhenNothingWaits: with nothing to decide there is no
// Needs-you card at all — not an empty one saying "Nothing needs you.".
func TestNeedsYouIsNotDrawnWhenNothingWaits(t *testing.T) {
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession})
	v := declaredOfficerView{ID: "scout:alpha", Backend: officers.BackendBuiltin, RunsOn: officers.RuntimePod}
	zero := 0
	for name, n := range map[string]officerNeeds{"nothing read": {}, "counted none": {counted: &zero}} {
		if got := (&Server{}).needsYouHTML(ctx, officerScope{Owner: 1, Manage: true}, v, n, true); got != "" {
			t.Errorf("%s: a Needs-you card is drawn with nothing in it:\n%s", name, got)
		}
	}
}

// TestTheRunControlsAreIconButtonsNamedByTheirLabels: Run now and Pause (or
// Resume, when paused) are icon buttons — their name in aria-label AND title,
// an SVG hidden from assistive technology, no visible words — each a 44px
// target both ways, posting where they did.
func TestTheRunControlsAreIconButtonsNamedByTheirLabels(t *testing.T) {
	off, on := false, true
	button := func(action, label, attr string) *regexp.Regexp {
		return regexp.MustCompile(`<form method="POST" action="/officers/scout:alpha/` + action + `" class="flex"><button type="submit" class="[^"]*min-h-\[44px\][^"]*min-w-\[44px\][^"]*" aria-label="` +
			label + `" title="` + label + `" ` + attr + `><svg [^>]*aria-hidden="true"[^>]*>(?:<[^>]+>)+</svg></button></form>`)
	}
	running := runActionsHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:alpha", Paused: &off})
	for _, re := range []*regexp.Regexp{button("run", "Run now", "data-run-now"), button("pause", "Pause", "data-run-pause")} {
		if !re.MatchString(running) {
			t.Errorf("no icon button matching %s in:\n%s", re, running)
		}
	}
	paused := runActionsHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:alpha", Paused: &on})
	if !button("resume", "Resume", "data-run-resume").MatchString(paused) || strings.Contains(paused, `data-run-pause`) {
		t.Errorf("a paused officer's controls are not Run now and a Resume icon button:\n%s", paused)
	}
	for _, out := range []string{running, paused} {
		if words := strings.TrimSpace(visibleText(out)); words != "" {
			t.Errorf("the icon buttons show words %q", words)
		}
	}
}

// TestChangeModelIsOfferedToWhoMayChangeIt: an officer this server's settings
// declare (Sonnet), on muster's own servers, gets Change model — the models
// muster offers, its current one chosen, posting to its own /model — for its
// owner signed in; once a model was chosen here, where its own setting is and
// Go back to it. Not for a team viewer, nor through an API token, nor for an
// officer on one of the owner's machines or a tiered one; and the head's line
// says its model is changed here only when it is.
func TestChangeModelIsOfferedToWhoMayChangeIt(t *testing.T) {
	owner := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession})
	token := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaToken})
	mine := officerScope{Owner: 1, Manage: true}
	env := declaredOfficerView{ID: "gtm:area", Backend: officers.BackendBuiltin, ManagedBy: officers.ManagedByEnv, Runtime: officers.RuntimePod,
		RunsOn: officers.RuntimePod, Model: "sonnet", DeclaredModel: "sonnet", ModelSettable: true}
	out := officerModelEditHTML(owner, mine, env)
	form := regexp.MustCompile(`(?s)<form method="POST" action="/officers/gtm:area/model"[^>]*data-officer-model-form>.*?</form>`).FindString(out)
	opts := regexp.MustCompile(`<option value="([^"]*)"( selected)?>([^<]*)</option>`).FindAllStringSubmatch(form, -1)
	var got []string
	for _, o := range opts {
		got = append(got, o[1]+"|"+o[3]+"|"+strings.TrimSpace(o[2]))
	}
	want := []string{"|Your account&#39;s default|", "opus|Opus|", "sonnet|Sonnet|selected", "haiku|Haiku|"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Change model offers %q, want %q\n%s", got, want, out)
	}
	if !strings.Contains(out, `<summary class="`) || !strings.Contains(out, `>Change model</summary>`) || strings.Contains(out, "data-officer-model-clear") {
		t.Errorf("Change model is not a closed button, or offers Go back with nothing chosen here:\n%s", out)
	}
	chosen := env
	chosen.Model, chosen.ModelChosen = "haiku", true
	out = officerModelEditHTML(owner, mine, chosen)
	if !strings.Contains(out, `data-officer-model-from>You chose it here. This server&#39;s own setting is Sonnet.</p>`) ||
		!regexp.MustCompile(`<form method="POST" action="/officers/gtm:area/model" data-officer-model-clear><input type="hidden" name="clear" value="1"><button [^>]*>Go back to Sonnet</button></form>`).MatchString(out) {
		t.Errorf("a model chosen here does not say the server's own setting, or has no Go back:\n%s", out)
	}
	host, tiered := env, env
	host.RunsOn, host.Runtime = officers.RuntimeHost, officers.RuntimeHost
	tiered.ModelSettable = false
	for name, c := range map[string]struct {
		ctx context.Context
		sc  officerScope
		v   declaredOfficerView
	}{
		"a team viewer":       {owner, officerScope{Owner: 900, Team: true}, env},
		"an API token":        {token, mine, env},
		"a machine's officer": {owner, mine, host},
		"a tiered officer":    {owner, mine, tiered},
	} {
		if got := officerModelEditHTML(c.ctx, c.sc, c.v); got != "" {
			t.Errorf("%s gets Change model:\n%s", name, got)
		}
	}
	if got := envReadOnlyWords(env); got != "Its other settings come from this server's own settings, so they are changed there, not here. Its model, what needs you, Run now and Pause work here." {
		t.Errorf("the head's line: %q", got)
	}
	if got := envReadOnlyWords(tiered); strings.Contains(got, "Its model") {
		t.Errorf("a tiered officer's line says its model is changed here: %q", got)
	}
}
