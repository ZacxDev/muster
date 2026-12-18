package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/attention"
)

// postPluginWork posts a message of kind through the world's bound plugin
// and answers the officer item it became.
func postPluginWork(t *testing.T, w *outboundWorld, externalID, kind, body string) int64 {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"external_id": externalID, "body": body, "kind": kind})
	rec := w.do("POST", "/plugin/v1/messages", string(raw), bearerTok(w.tok))
	var got struct {
		ItemID int64 `json:"item_id"`
	}
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.ItemID == 0 {
		t.Fatalf("post a %s message: %d %s", kind, rec.Code, rec.Body.String())
	}
	return got.ItemID
}

// sourceOfficerAsk files, as owner 1, the world's officer's ask raised from
// item own that references items refs.
func sourceOfficerAsk(t *testing.T, w *outboundWorld, question string, own int64, refs ...int64) attention.Ask {
	t.Helper()
	var rs []askref.Ref
	for _, id := range refs {
		rs = append(rs, askref.Ref{Kind: askref.KindItem, ID: id})
	}
	a, err := w.srv.ext.Attention.Create(w.srv.attentionPrincipal(context.Background(), 1), attention.New{
		Asker: attention.Asker{System: true, Label: officerAskLabel(builtinOfficerID)}, Question: question,
		Context: &attention.ItemContext{Officer: builtinOfficerID, ItemID: own, Kind: "plugin.plan", Subject: "s"}, Refs: rs})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// feedCardOf is ask id's card on owner 1's Asks feed: its <li>, alone, so a
// check on it cannot be met by another card's chips.
func feedCardOf(t *testing.T, w *outboundWorld, id int64) string {
	t.Helper()
	feed := operatorGet(w, attentionPath)
	i := strings.Index(feed, `<li id="ask-`+strconv.FormatInt(id, 10)+`"`)
	if i < 0 {
		t.Fatalf("the Asks feed has no card for ask %d", id)
	}
	card := feed[i:]
	if j := strings.Index(card, "</li>\n"); j >= 0 {
		card = card[:j]
	}
	return card
}

// TestAnAsksSourceRowNamesItsWorkAndTheAskItFollows, end to end over the
// real stores: two plugin items — a plan and a note, which the old reference
// cards drew alike as "A note from its plugin" — are two chips on the ask's
// page and the Asks feed, each popover's first line the item's own message;
// the ask links the officer's page and the earlier ask raised from the item
// it references (attention.FollowedAsks). Red at origin/main: two identical
// item cards, no first line, no source row.
func TestAnAsksSourceRowNamesItsWorkAndTheAskItFollows(t *testing.T) {
	w := newOutboundWorld(t, true)
	plan := postPluginWork(t, w, "src-plan-1", "plan", "Plan cairn 2026-12-03: angle-honest-reads (x thread)\nthe rest of the plan")
	note := postPluginWork(t, w, "src-note-1", "note", "\n  Reply to the launch thread  \nmore")
	earlier := sourceOfficerAsk(t, w, "Draft the thread?", note, note)
	a := sourceOfficerAsk(t, w, "Post the thread now?", plan, plan, note)
	follows := `<a href="/asks/asks/` + strconv.FormatInt(earlier.ID, 10) + `" class="`
	for name, body := range map[string]string{"the ask page": operatorGet(w, askPagePath(a.ID)), "the Asks feed's card": feedCardOf(t, w, a.ID)} {
		for _, want := range []string{
			`>Plan · queued</button>`,
			`data-ask-work-line>Plan cairn 2026-12-03: angle-honest-reads (x thread)</p>`,
			`>Note · queued</button>`,
			`data-ask-work-line>Reply to the launch thread</p>`,
			// the work link opens THAT item: the Activity page starting at it
			`<a href="/officers/` + builtinOfficerID + `?activity_before=`,
			`&amp;tab=activity#item-` + strconv.FormatInt(plan, 10) + `" class=`,
			`data-ask-officer-page>Officer&#39;s page</a>`,
			follows,
			`data-ask-follows>Follows ask #` + strconv.FormatInt(earlier.ID, 10) + `</a>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
		if strings.Contains(body, `data-ask-ref="item"`) {
			t.Errorf("%s still draws an item as a reference card", name)
		}
	}
	// The earlier ask follows none: the first of the chain links nothing back.
	if page := operatorGet(w, askPagePath(earlier.ID)); strings.Contains(page, "data-ask-follows") {
		t.Errorf("the first ask of the chain names an ask it follows")
	}
}

// TestTheItemAnAskWasRaisedFromIsItsFirstWorkChip: the officer item an ask
// was raised from (its item_context) is a work chip too — the FIRST one —
// whether or not the ask references it, never two chips for one item; and,
// shown as a chip, it is not named again in Details. Red at b0c3447dc: an
// item the ask was raised from but does not reference had no chip, and its
// line stayed in Details.
func TestTheItemAnAskWasRaisedFromIsItsFirstWorkChip(t *testing.T) {
	w := newOutboundWorld(t, true)
	plan := postPluginWork(t, w, "own-plan-1", "plan", "Plan for the week: two posts")
	note := postPluginWork(t, w, "own-note-1", "note", "A reply to answer")
	notRef := sourceOfficerAsk(t, w, "Post the first one?", plan, note)
	alsoRef := sourceOfficerAsk(t, w, "Post the second one?", plan, note, plan)
	for name, id := range map[string]int64{"raised from an item it does not reference": notRef.ID, "raised from an item it also references": alsoRef.ID} {
		page := operatorGet(w, askPagePath(id))
		p, n := strings.Index(page, `>Plan · queued</button>`), strings.Index(page, `>Note · queued</button>`)
		if p < 0 || n < 0 || p > n {
			t.Errorf("%s: want the plan's chip first, then the note's (plan at %d, note at %d)", name, p, n)
		}
		if c := strings.Count(page, `data-ask-work-line>Plan for the week: two posts</p>`); c != 1 {
			t.Errorf("%s: the plan is drawn %d times, want once", name, c)
		}
		if strings.Contains(page, "data-officer-context-item") || strings.Contains(page, `data-ask-part="details"`) {
			t.Errorf("%s: the item is named again in Details (or an empty Details is drawn)", name)
		}
	}
	// The Asks feed's card reads them the same way (withAskBoxes).
	card := feedCardOf(t, w, notRef.ID)
	if p, n := strings.Index(card, `>Plan · queued</button>`), strings.Index(card, `>Note · queued</button>`); p < 0 || n < 0 || p > n {
		t.Errorf("the feed's card: want the plan's chip first, then the note's (plan at %d, note at %d)", p, n)
	}
}
