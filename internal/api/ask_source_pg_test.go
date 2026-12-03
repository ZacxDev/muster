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
	follows := `<a href="/attention/asks/` + strconv.FormatInt(earlier.ID, 10) + `" class="`
	for name, body := range map[string]string{"the ask page": operatorGet(w, askPagePath(a.ID)), "the Asks feed": operatorGet(w, attentionPath)} {
		for _, want := range []string{
			`>Plan · queued</button>`,
			`data-ask-work-line>Plan cairn 2026-12-03: angle-honest-reads (x thread)</p>`,
			`>Note · queued</button>`,
			`data-ask-work-line>Reply to the launch thread</p>`,
			`<a href="/officers/` + builtinOfficerID + `?tab=activity#officer-timeline" class=`,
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
