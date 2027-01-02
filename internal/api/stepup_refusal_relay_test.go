package api

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionwake"
)

const stepUpRelaySID = "5e55a1d0-0000-4000-8000-00000000b202"

// stepUpRelayCard is a step-up card a mirrored session's call to tool raised.
func stepUpRelayCard(tool string) attention.Ask {
	return attention.Ask{ID: 1250, Owner: 7, Asker: attention.Asker{System: true, Label: hostDecisionLabel},
		StepUp: &attention.StepUpCard{Tool: tool, RaisedByHost: "tower", RaisedBySession: stepUpRelaySID}}
}

// TestStepUpRefusalRelayIsALedger: every owner-authority tool is classified
// for whether its refusal reaches the session, and nothing else is — the
// ledger fails when hostStepUpTools grows (a new tool must be audited) or
// shrinks (a stale entry). Every entry says why.
func TestStepUpRefusalRelayIsALedger(t *testing.T) {
	all := maps.Clone(hostStepUpTools)
	maps.Copy(all, tapTools)
	gated := slices.Sorted(maps.Keys(all))
	classified := slices.Sorted(maps.Keys(stepUpRefusalRelay))
	if !slices.Equal(gated, classified) {
		t.Fatalf("stepUpRefusalRelay classifies %v; hostStepUpTools is %v: audit the new tool's refusals and classify it", classified, gated)
	}
	for tool, c := range stepUpRefusalRelay {
		if strings.TrimSpace(c.why) == "" {
			t.Errorf("%s: classified without a reason", tool)
		}
	}
}

// TestARelayedToolsRefusalReachesTheWake: route_reply's screen refusal (the
// observed case) is kept whole, as one line, and filed on the confirmed_failed
// wake, which the store's Valid takes.
func TestARelayedToolsRefusalReachesTheWake(t *testing.T) {
	out := toolErr("%s", stepUpScreenRefusal)
	got := stepUpToolRefusal(routeReplyToolName, out)
	if got != stepUpScreenRefusal {
		t.Fatalf("route_reply's refusal kept as %q; want %q", got, stepUpScreenRefusal)
	}
	n, ok := wakeForStepUp(stepUpRelayCard(routeReplyToolName), sessionwake.DecisionConfirmedFailed, got)
	if !ok || n.OperatorText != stepUpScreenRefusal || n.Decision != sessionwake.DecisionConfirmedFailed || n.Component != routeReplyToolName {
		t.Fatalf("the wake: %+v %v", n, ok)
	}
	if err := n.Valid(); err != nil {
		t.Fatalf("the store refuses the refused wake: %v", err)
	}
}

// TestAStepUpCallThatRanCarriesNoOutput: 🔴 the success path never carries
// the tool's output — not as a refusal (an output that is not toolErr's
// encoding is none), not on the wake (text is kept on confirmed_failed only),
// not on the line, and the store refuses text on any other decision.
func TestAStepUpCallThatRanCarriesNoOutput(t *testing.T) {
	for _, out := range []string{
		`{"route_id":"rt_0123456789abcdef01234567","state":"relayed","draft_id":91}`,
		`{"error":"looks like one","route_id":"rt_0123456789abcdef01234567"}`, // a key toolErr never adds: not a refusal
		`not json at all`,
	} {
		if got := stepUpToolRefusal(routeReplyToolName, out); got != "" {
			t.Errorf("a result that is not a refusal was kept: %q from %s", got, out)
		}
	}
	n, ok := wakeForStepUp(stepUpRelayCard(routeReplyToolName), sessionwake.DecisionConfirmed, "output-words-53")
	if !ok || n.OperatorText != "" {
		t.Fatalf("a confirmed call's wake carries text: %+v %v", n, ok)
	}
	w := sessionwake.Wake{Kind: n.Kind, AskID: n.AskID, Component: n.Component, Decision: n.Decision, Host: n.Host, Session: n.Session}
	want := "muster: you confirmed step-up card #1250, which this session's route_reply call raised: muster ran that call once, exactly as asked. " +
		"Do not call it again; read what it did with the list tools."
	if got := renderWake(w); got != want {
		t.Fatalf("the confirmed line:\n%s\nwant:\n%s", got, want)
	}
	// Text on every decision but confirmed_failed is refused by the store,
	// whichever path wrote it.
	for _, d := range []string{sessionwake.DecisionConfirmed, sessionwake.DecisionRefused, sessionwake.DecisionDismissed,
		sessionwake.DecisionSettledApproved, sessionwake.DecisionSettledRejected} {
		bad := n
		bad.Decision, bad.OperatorText = d, "output-words-53"
		if err := bad.Valid(); err == nil {
			t.Errorf("the store took text on a %s step-up wake", d)
		}
	}
}

// TestAStepUpRefusalIsOneCutLine: a refusal with line breaks and over the
// bound is kept as one line of at most sessionwake.MaxStepUpReasonRunes, which
// the store takes; text with a line break or over the bound is refused by the
// store whoever wrote it.
func TestAStepUpRefusalIsOneCutLine(t *testing.T) {
	long := "first line\nsecond\r\nthird " + strings.Repeat("é", 2*sessionwake.MaxStepUpReasonRunes)
	got := stepUpToolRefusal(routeReplyToolName, toolErr("%s", long))
	if strings.ContainsAny(got, "\r\n") || utf8.RuneCountInString(got) > sessionwake.MaxStepUpReasonRunes ||
		!strings.HasPrefix(got, "first line second third éé") || !strings.HasSuffix(got, "…") {
		t.Fatalf("the kept refusal (%d runes): %q", utf8.RuneCountInString(got), got)
	}
	n, _ := wakeForStepUp(stepUpRelayCard(routeReplyToolName), sessionwake.DecisionConfirmedFailed, got)
	if err := n.Valid(); err != nil {
		t.Fatalf("the store refuses the cut refusal: %v", err)
	}
	for name, text := range map[string]string{
		"a line feed":       "one\ntwo",
		"a carriage return": "one\rtwo",
		"301 characters":    strings.Repeat("x", sessionwake.MaxStepUpReasonRunes+1),
	} {
		bad := n
		bad.OperatorText = text
		if err := bad.Valid(); err == nil {
			t.Errorf("the store took a refusal with %s", name)
		}
	}
}

// TestAWithheldToolsRefusalIsNotRelayed: a tool whose refusals can carry an
// outside party's words (stepUpRefusalRelay: relay false) keeps none, and its
// line says muster does not relay it — without sending the session to the
// list tools, which do not show it either. A tool outside the ledger (the
// passkey enrolment's own decision) keeps none.
func TestAWithheldToolsRefusalIsNotRelayed(t *testing.T) {
	withheld := ""
	for _, tool := range slices.Sorted(maps.Keys(stepUpRefusalRelay)) {
		if !stepUpRefusalRelay[tool].relays() {
			withheld = tool
			break
		}
	}
	// plugin_draft_decide's check refusal quotes a plugin's free text
	// (draftDecisionRefusalQuoting): the tool is relayed only per refusal,
	// its marked one withheld.
	if c, ok := stepUpRefusalRelay[pluginDraftDecideTool]; !ok || c.mode != stepUpRelayUnmarked {
		t.Fatalf("plugin_draft_decide is %+v: its refusal that quotes a plugin's own words must be withheld per refusal", c)
	}
	if withheld == "" {
		t.Fatal("no withheld tool")
	}
	if got := stepUpToolRefusal(withheld, toolErr("an outside party's words-59")); got != "" {
		t.Fatalf("%s's refusal was kept: %q", withheld, got)
	}
	if got := stepUpToolRefusal("passkey_enrol", toolErr("words-61")); got != "" {
		t.Fatalf("a tool outside the ledger had its refusal kept: %q", got)
	}
	w := sessionwake.Wake{Kind: sessionwake.KindStepUpDecided, AskID: 1250, Component: withheld, Decision: sessionwake.DecisionConfirmedFailed}
	why := "muster does not relay this tool's refusal"
	if stepUpRefusalRelay[withheld].mode == stepUpRelayOwnMarked {
		why = "muster relays only a host's refusal of this tool's start in the host's own words, and does not relay this one"
	}
	want := "muster: you confirmed step-up card #1250, which this session's " + withheld + " call raised: muster ran that call once, " +
		"and the tool refused it. " + why + "; check the call against the tool's description, " +
		"and do not ask again unchanged."
	if got := renderWake(w); got != want {
		t.Fatalf("the withheld line:\n%s\nwant:\n%s", got, want)
	}
}

// TestDispatchApproveRelaysOnlyItsMarkedHostRefusal: 🔴 measured live — a
// confirmed dispatch_approve the host refused (no_repo) told its session only
// that muster does not relay the refusal. dispatch_approve now relays exactly
// the refusals spawnRefusal marks as muster's and the owner's host's own
// words (no_repo, unavailable, bad_clone, bad_base: the host's fixed text, the
// repository and the caller's own base), and still withholds every other: an
// unmarked refusal, the host's catch-all failed and bad_model, and a refusal
// marked as outside text.
func TestDispatchApproveRelaysOnlyItsMarkedHostRefusal(t *testing.T) {
	const sentence = `repo acme/widgets has no single clone on host "builder": words-81`
	for _, code := range []string{mirror.SpawnNoRepo, mirror.SpawnUnavailable, mirror.SpawnBadClone, mirror.SpawnBadBase} {
		out := spawnRefusal(code, sentence, nil)
		if !isToolErr(out) {
			t.Fatalf("%s: the marked refusal is not a tool error: %s", code, out)
		}
		if got := stepUpToolRefusal(dispatchApproveTool, out); got != sentence {
			t.Errorf("%s: relayed %q; want %q", code, got, sentence)
		}
	}
	for name, out := range map[string]string{
		"unmarked":     toolErr("%s", sentence),
		"bad_model":    spawnRefusal(mirror.SpawnBadModel, sentence, nil),
		"failed":       spawnRefusal(mirror.SpawnFailed, sentence, nil),
		"outside text": toolErrOutsideText("%s", sentence),
	} {
		if got := stepUpToolRefusal(dispatchApproveTool, out); got != "" {
			t.Errorf("%s: dispatch_approve relayed %q", name, got)
		}
	}
}

// TestAMarkedRefusalIsWithheldForEveryTool: a refusal the tool marked as
// quoting an outside party's free text (toolErrOutsideText) is withheld
// whatever the tool's ledger entry — a relayed-whole tool's included — and the
// same words unmarked are relayed (the control).
func TestAMarkedRefusalIsWithheldForEveryTool(t *testing.T) {
	for _, tool := range []string{routeReplyToolName, pluginDraftDecideTool} {
		if !isToolErr(toolErrOutsideText("words-71")) {
			t.Fatal("a marked refusal is not a tool error")
		}
		if got := stepUpToolRefusal(tool, toolErrOutsideText("words-71")); got != "" {
			t.Errorf("%s: a marked refusal was relayed: %q", tool, got)
		}
		if got := stepUpToolRefusal(tool, toolErr("words-71")); got != "words-71" {
			t.Errorf("control: %s's unmarked refusal relayed as %q", tool, got)
		}
	}
}
