package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestTheUsagePageSaysWhatCameOfEachMessage counts one of each.
func TestTheUsagePageSaysWhatCameOfEachMessage(t *testing.T) {
	f := newMessageJudgeFixture(t, true)
	f.say(t, "Here is the plan.", f.settle, ours("o1", routeSID, ""))
	f.sayStraight(t, routeSID, "Good.", theirs("m1", "", "o1"))
	ruled, _ := f.sayStraight(t, routeSID, "By a rule.", theirs("m9", "", "o1"))
	f.sql(t, `UPDATE plugin_message_handling SET handler = 'thread' WHERE plugin_message_id = $1`, ruled)
	f.say(t, "How is it going?", func(_ string, id int64) { f.judgeMessage(id, triSID2, "It is on that.") }, theirs("m2", conTheirs, ""))
	dropped, _ := f.say(t, "Hello?", nil, theirs("m3", conOther, ""))
	f.dropLater(t, 2)
	f.dropLater(t, 2)
	f.want(t, "dropped twice", dropped, 2, 1)
	f.say(t, "Hello again?", nil, theirs("m4", conOther, ""))
	r := httptest.NewRequest(http.MethodGet, usagePath, nil)
	w := httptest.NewRecorder()
	f.srv.handleUsagePage(w, r.WithContext(f.signedIn()))
	page := w.Body.String()
	for key, n := range map[string]string{"straight": "1", "placed": "1", "chief": "1", "settled": "1", "unhandled": "1", "waiting": "1"} {
		if want := `data-outcome="` + key + `" data-count="` + n + `"`; !strings.Contains(page, want) {
			at := strings.Index(page, `data-outcome="`+key)
			t.Errorf("the page lacks %s: %.80s", want, page[max(at, 0):])
		}
	}
}
