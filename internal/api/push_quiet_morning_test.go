package api

import (
	"context"
	"io"
	"log"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/morning"
)

// TestTheMorningReportPushesWhenItsPushIsOn: MUSTER_MORNING_REPORT_PUSH=1
// (MorningReport.Push) brings the push back exactly as it was: the day's
// report that is not quiet is claimed once and pushed once, opening that
// day's page. The CONTROL of TestTheMorningReportIsNotPushedByDefault: the
// same store and day, only the knob differs.
func TestTheMorningReportPushesWhenItsPushIsOn(t *testing.T) {
	pushes := newPairPushes()
	store := &quietMornings{}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, Push: pushes, MorningReport: &MorningReport{Store: store, Push: true}})
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession})
	pushed, err := s.morningReportFor(ctx, 1, morning.Day{Date: "2000-01-02"})
	s.WaitForPushes()
	if err != nil || !pushed {
		t.Fatalf("morningReportFor = %v, %v; want pushed", pushed, err)
	}
	got := pushes.shown(morning.PushTag)
	if len(got) != 1 || store.claims != 1 || got[0].Data["url"] != morningDatePath("2000-01-02") {
		t.Fatalf("%d push(es) %+v, %d claim(s); want one of each, opening %s", len(got), got, store.claims, morningDatePath("2000-01-02"))
	}
}
