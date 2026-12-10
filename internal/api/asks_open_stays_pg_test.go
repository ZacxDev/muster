package api

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// OPENING AN ASK SETTLES NOTHING; ONLY AN ANSWER OR A DISMISS THAT SAYS SO
// DOES (an operator's report: "I just clicked on the ask and then it clicked
// out and it disappeared from the asks queue, but I didn't actually answer
// it"). On a real Postgres, through the routes a browser takes.

// dismissButtons is every Dismiss control in body (data-attention-dismiss).
var dismissButtons = regexp.MustCompile(`(?s)<button[^>]*data-attention-dismiss[^>]*>(.*?)</button>`)

// TestAnAsksDismissSaysDismissOnThePageAndTheCard: the ask page and the Asks
// queue's card each draw the ask's Dismiss as a button that SAYS "Dismiss" —
// never the close glyph alone, the mark a sheet or dialog closes with, which
// read as "leave this ask" and withdrew it with one tap. RED at origin/main:
// both drew the ✕ glyph with no words.
func TestAnAsksDismissSaysDismissOnThePageAndTheCard(t *testing.T) {
	f := newAttnFixture(t)
	id := f.ask(t, f.opTok, "Ship the export fix tonight?", "Ship it", "Hold")
	sid := strconv.FormatInt(id, 10)
	for name, body := range map[string]string{
		"the ask page":     f.page(t, "/attention/asks/"+sid),
		"the queue's card": f.page(t, "/attention"),
	} {
		got := dismissButtons.FindAllStringSubmatch(body, -1)
		if len(got) == 0 {
			t.Fatalf("%s draws no Dismiss", name)
		}
		for _, m := range got {
			if strings.Contains(m[1], ui.AsksDismissIcon) || strings.TrimSpace(m[1]) != "Dismiss" {
				t.Errorf("%s: a Dismiss that does not say so: %s", name, m[0])
			}
		}
	}
}

// TestOpeningAnAskLeavesItOpen is an INVARIANT GUARD (green at origin/main
// too; it pins what the report's other suspects never did): every GET a
// browser makes opening, viewing and leaving an ask — its page, the page's
// live part, the notification's open link, the queue, the sidebar's Asks list
// and the queue's count — leaves it open, and it is still listed. Only the
// answer settles it.
func TestOpeningAnAskLeavesItOpen(t *testing.T) {
	f := newAttnFixture(t)
	id := f.ask(t, f.opTok, "Rotate the staging key now?", "Rotate", "Later")
	sid := strconv.FormatInt(id, 10)
	for i := 0; i < 2; i++ {
		for _, path := range []string{"/attention/asks/" + sid, "/attention/asks/" + sid + "?part=live", "/attention/open/ask-" + sid,
			"/attention", "/ui/nav/asks", ui.AskCardsPath + "?id=" + sid} {
			w := f.call(t, http.MethodGet, path, nil, f.operator())
			if w.Code >= 400 {
				t.Fatalf("GET %s: %d", path, w.Code)
			}
		}
	}
	if a := f.askStatus(t, id); a.Status != attention.Open {
		t.Fatalf("opening it settled it: %+v", a)
	}
	if !strings.Contains(f.page(t, "/attention"), `id="ask-`+sid+`"`) {
		t.Fatal("opened, it left the queue")
	}
	// The control: an answer does settle it, and it leaves the Open tab.
	w := f.call(t, http.MethodPost, "/attention/asks/"+sid+"/answer", strings.NewReader("option=Later"),
		merge(f.operator(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"}))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("answer: %d", w.Code)
	}
	if a := f.askStatus(t, id); a.Status != attention.Answered {
		t.Fatalf("after its answer: %+v", a)
	}
	if strings.Contains(f.page(t, "/attention"), `id="ask-`+sid+`"`) {
		t.Fatal("answered, it is still on the Open tab")
	}
}
