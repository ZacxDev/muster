package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
)

// TestAPluginCardStartsForAnAdminOrAListedOwnerOnly: as the task page's Start
// agent, a plugin's card starts nothing for a member not listed in
// MUSTER_CHIEF_DISPATCH_OWNERS (refused in plain words, the card open). An
// officer's hand-off card needs no opt-in (TestAnOfficersHandOffCardStartsItsTask).
func TestAPluginCardStartsForAnAdminOrAListedOwnerOnly(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.chiefSwitch(false)
	n := h.task(t, "a card for an unlisted member")
	ask, err := h.srv.raiseOwnerStartCard(h.asOwner, n, plugins.OwnerStartCard{Source: "plugin:1"}, ownerStartAddendum("A plugin gave you this task."))
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.srv.answerAskFrom(h.ownerCtx(time.Now()), ask.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser})
	if err == nil || !strings.Contains(err.Error(), taskStartNotAllowed) {
		t.Fatalf("an unlisted member's Start agent: %v, want %q", err, taskStartNotAllowed)
	}
	h.nothingStarted(t)
}
