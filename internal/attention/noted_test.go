package attention

import (
	"errors"
	"testing"
)

// TestOnlyANoticeAboutAPluginMessageIsFiledClosed (New.Closed): a row filed
// already settled is muster's record of a plugin message that needed no
// answer, and nothing else; and a notice names a plugin message only when it
// is filed closed, so Ask.NotedMessage can read "notice + message" as such a
// record.
func TestOnlyANoticeAboutAPluginMessageIsFiledClosed(t *testing.T) {
	sys := Asker{System: true, Label: SystemAskerLabel}
	for _, c := range []struct {
		name string
		n    New
		ok   bool
	}{
		{"a closed notice about a message", New{Asker: sys, Question: "q", Notice: true, Closed: true, PluginMessageID: 9}, true},
		{"an open notice about a message", New{Asker: sys, Question: "q", Notice: true, PluginMessageID: 9}, false},
		{"a closed question about a message", New{Asker: sys, Question: "q", Closed: true, PluginMessageID: 9}, false},
		{"a closed notice about no message", New{Asker: sys, Question: "q", Notice: true, Closed: true}, false},
		{"a closed slots card", New{Asker: sys, Question: "q", Notice: true, Closed: true, PluginMessageID: 9, ChiefSlots: true}, false},
		{"an open question about a message (today's ask)", New{Asker: sys, Question: "q", Options: []string{"No action needed"}, PluginMessageID: 9}, true},
	} {
		_, err := Clean(c.n)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("%s: Clean = %v; want ok=%v", c.name, err, c.ok)
		}
	}
	if !(Ask{Kind: KindNotice, PluginMessageID: 9}).NotedMessage() {
		t.Error("a notice about a message is not read as noted")
	}
	for _, a := range []Ask{{Kind: KindNotice}, {Kind: KindAsk, PluginMessageID: 9}} {
		if a.NotedMessage() {
			t.Errorf("%+v is read as noted", a)
		}
	}
}
