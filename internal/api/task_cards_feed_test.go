package api

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
)

// TestManyTaskCardsFoldBehindOneLine: the newest five are drawn, the rest folded after
// every other question, and every one is counted.
func TestManyTaskCardsFoldBehindOneLine(t *testing.T) {
	now := time.Now()
	feed := func(tasks int) (string, int) {
		var items []attentionItem
		for i := 1; i <= tasks; i++ {
			items = append(items, askItem(attention.Ask{ID: int64(i), Kind: attention.KindAsk, Status: attention.Open, TaskID: int64(i), Asker: attention.Asker{AgentID: 7, Label: "chief"},
				Question: "Task #" + strconv.Itoa(i) + " needs you: a thing", CreatedAt: now.Add(-time.Duration(i) * time.Hour), ExpiresAt: now.AddDate(90, 0, 0)}))
		}
		items = append(items, askItem(attention.Ask{ID: 99, Kind: attention.KindAsk, Status: attention.Open, Asker: attention.Asker{AgentID: 7, Label: "chief"},
			Question: "An ordinary question?", CreatedAt: now.Add(-20 * time.Hour), ExpiresAt: now.Add(4 * time.Hour)}))
		return askFeedHTML(items, "", 0, now)
	}
	html, n := feed(8)
	shown, folded, ok := strings.Cut(html, "<details class=\"group/more min-w-0\" data-asks-task-fold>")
	if !ok || n != 9 || !strings.Contains(folded, ">3 more tasks need you</summary>") {
		t.Fatalf("%d counted, folded %v:\n%s", n, ok, folded)
	}
	for id, in := range map[string]string{"ask-1": shown, "ask-5": shown, "ask-99": shown, "ask-6": folded, "ask-8": folded} {
		if !strings.Contains(in, `id="`+id+`"`) {
			t.Errorf("%s is on the wrong side of the fold", id)
		}
	}
	if html, n := feed(5); n != 6 || strings.Contains(html, "data-asks-task-fold") {
		t.Errorf("five task cards: %d counted, folded", n)
	}
}
