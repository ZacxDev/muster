package api

import (
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// THE OFFICERS LIST'S ROWS (operator walkthrough): each officer is a
// substantial list item — its name and status, what it last did with how long
// ago, and, when something needs the viewer, WHAT (the first item's own title,
// a count of the rest) linked straight to that item. The whole row opens the
// officer; the separate "N need you" block above the list is gone.

// listRow is officer id's <li> in an officerList render.
func listRow(t *testing.T, list, id string) string {
	t.Helper()
	i := strings.Index(list, `data-officer="`+id+`"`)
	if i < 0 {
		t.Fatalf("no row for %s:\n%s", id, list)
	}
	start := strings.LastIndex(list[:i], "<li")
	end := strings.Index(list[i:], "</li>")
	if start < 0 || end < 0 {
		t.Fatalf("row for %s is not an <li>:\n%s", id, list)
	}
	return list[start : i+end+len("</li>")]
}

// TestAnOfficersRowSaysWhatItLastDidAndWhatNeedsYou pins a row with a recent
// outcome and something waiting: literal words and the link's literal target.
func TestAnOfficersRowSaysWhatItLastDidAndWhatNeedsYou(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	sc := officerScope{Owner: 7, Manage: true}
	v := declaredOfficerView{ID: "growth:sample", Owner: 7, Name: "Growth Sample", Backend: officers.BackendBuiltin, Running: true,
		Runtime: officers.RuntimePod, RunsOn: officers.RuntimePod, Mode: "live", ManagedBy: officers.ManagedByEnv, ReadOnly: true}
	at := time.Now().Add(-(2*time.Hour + 10*time.Minute))
	extra := map[builtin.OfficerRef]listExtra{{Owner: 7, Officer: v.ID}: {
		needs: 3, needsKnown: true, unread: 2, openKnown: true,
		last: &lastRun{at: at, title: "Answered two replies"},
		need: &listNeed{title: "Post the spring update?", href: "/asks/open/ask-41"},
	}}
	row := listRow(t, s.officerList(asRole(authz.RoleAdmin), sc, []declaredOfficerView{v}, nil, extra), v.ID)
	for _, want := range []string{
		// The whole row opens the officer: the name's link is stretched over it.
		`<li class="relative flex flex-col gap-1 py-3"`,
		`after:absolute after:inset-0 after:content-['']" href="/officers/growth:sample" data-officer-open>Growth Sample</a>`,
		`data-officer-status="live">Live</span>`,
		// What it last did, how long ago, in plain words.
		`data-rel-when-prefix="Last run ">Last run 2 h ago</time> · Answered two replies</p>`,
		// What needs you: the first item's title, linked to THAT item, and the rest counted.
		`<a href="/asks/open/ask-41" class="relative z-10 font-semibold text-accent underline-offset-2 hover:underline" data-officer-needs-link>Needs you: Post the spring update?</a>`,
		`<span class="text-fg2" data-officer-needs-more>and 2 more</span>`,
		`>2 new</span>`,
	} {
		if !strings.Contains(row, want) {
			t.Errorf("the row has no\n%s\nin\n%s", want, row)
		}
	}
	for _, gone := range []string{"Set in settings", "open items", "need you<", ">Built-in<"} {
		if strings.Contains(row, gone) {
			t.Errorf("the row still says %q:\n%s", gone, row)
		}
	}
}

// TestAQuietOfficersRowSaysItHasNotRun: no run yet and nothing waiting — the
// row says so, and draws no needs-you line.
func TestAQuietOfficersRowSaysItHasNotRun(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	v := declaredOfficerView{ID: "ledger:sample", Owner: 7, Backend: officers.BackendBuiltin, Running: true, Runtime: officers.RuntimePod, RunsOn: officers.RuntimePod}
	extra := map[builtin.OfficerRef]listExtra{{Owner: 7, Officer: v.ID}: {needsKnown: true, openKnown: true, open: 4}}
	row := listRow(t, s.officerList(asRole(authz.RoleAdmin), officerScope{Owner: 7, Manage: true}, []declaredOfficerView{v}, nil, extra), v.ID)
	for _, want := range []string{`data-officer-last>Has not run yet.</p>`, `data-officer-facts>4 open items</span>`} {
		if !strings.Contains(row, want) {
			t.Errorf("the row has no %s:\n%s", want, row)
		}
	}
	if strings.Contains(row, "data-officer-needs") {
		t.Errorf("a row with nothing waiting draws a needs-you line:\n%s", row)
	}
}

// TestTheFirstThingThatNeedsYouIsNamedAndLinked: firstNeedOf takes, in the
// officer page's Needs-you order, a pending draft (its card on the Asks
// page), else its newest ask (the ask's own tap route), else its first
// refusal (its card on the officer's page).
func TestTheFirstThingThatNeedsYouIsNamedAndLinked(t *testing.T) {
	sc := officerScope{Owner: 7, Manage: true}
	id := "growth:sample"
	now := time.Now()
	older := attention.Ask{ID: 40, Owner: 7, Question: "Which day suits the launch?", CreatedAt: now.Add(-time.Hour), Asker: attention.Asker{System: true, Label: officerAskLabel(id)}}
	newer := attention.Ask{ID: 41, Owner: 7, Question: "Post the spring update?", CreatedAt: now.Add(-time.Minute), Asker: attention.Asker{System: true, Label: officerAskLabel(id)}}
	other := attention.Ask{ID: 42, Owner: 7, Question: "Not this officer's", CreatedAt: now, Asker: attention.Asker{System: true, Label: officerAskLabel("ledger:sample")}}
	rf := []builtin.Refusal{{Item: 88, Venue: plugins.VenueX, TargetKind: plugins.TargetReply}}

	got := firstNeedOf(needsReads{asks: []attention.Ask{older, newer, other}, ok: true}, sc, id, rf)
	if got == nil || got.title != "Post the spring update?" || got.href != "/asks/open/ask-41" {
		t.Errorf("asks: %+v, want the newest ask's question linked to /asks/open/ask-41", got)
	}
	got = firstNeedOf(needsReads{ok: true}, sc, id, rf)
	if got == nil || got.title != "A reply on X was not sent" || got.href != "/officers/growth:sample#refusal-88" {
		t.Errorf("refusal: %+v", got)
	}
	officer := id
	draft := plugins.DraftCard{Draft: plugins.Draft{ID: 5, OwnerID: 7, Officer: &officer, Status: plugins.DraftPending}}
	got = firstNeedOf(needsReads{drafts: []plugins.DraftCard{draft}, asks: []attention.Ask{newer}, ok: true}, sc, id, rf)
	if got == nil || got.title != "Reply draft" || got.href != "/asks?tab=drafts#draft-5" {
		t.Errorf("draft: %+v", got)
	}
	if got := firstNeedOf(needsReads{asks: []attention.Ask{other}, ok: true}, sc, id, nil); got != nil {
		t.Errorf("another officer's ask was named: %+v", got)
	}
}
