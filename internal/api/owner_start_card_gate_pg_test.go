package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
)

// TestAPluginCardStartsForAnAdminOrAListedOwnerOnly: as the task page's Start
// agent, a plugin's card offers no Start agent to a member not listed in
// MUSTER_CHIEF_DISPATCH_OWNERS — only Dismiss, in words that point at no
// button they lack — and its Start agent, named anyway, starts nothing. An
// officer's hand-off card needs no opt-in (TestAnOfficersHandOffCardStartsItsTask).
func TestAPluginCardStartsForAnAdminOrAListedOwnerOnly(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.chiefSwitch(false)
	n := h.task(t, "a card for an unlisted member")
	ask, err := h.srv.raiseOwnerStartCard(h.asOwner, n, plugins.OwnerStartCard{Source: "plugin:1"}, ownerStartAddendum("A plugin gave you this task."))
	if err != nil {
		t.Fatal(err)
	}
	if len(ask.Options) != 1 || ask.Options[0] != ownerStartDismiss || strings.Contains(ask.Question, "Start agent") {
		t.Fatalf("an unlisted member's card: options %v, text %q; want Dismiss only and no Start agent", ask.Options, ask.Question)
	}
	_, _ = h.srv.answerAskFrom(h.ownerCtx(time.Now()), ask.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser})
	h.nothingStarted(t)
}
