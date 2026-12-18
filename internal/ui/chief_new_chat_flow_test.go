package ui

import (
	"strings"
	"testing"
)

// 🔴 A SESSION THE CHIEF NAMES IN ITS QUESTION IS DRAWN AS THE SESSION, never
// as its raw [[session:<id>]] marker: in the body a link that opens it (its
// inline card), in the title — itself the link to the ask — its name in a
// pill that is no link of its own, and in the title link's accessible name its
// name. A marker the viewer's index does not hold (another owner's, made up)
// draws "a session", and nothing it names is looked up.
func TestAnAskCardDrawsItsSessionMarkersAsSessions(t *testing.T) {
	c := AskCard{ID: 7, Status: AskCardOpen, Href: "/attention?open=ask-7",
		Title: "The author session is online: [[session:mirror:k-1]]. Resume it?",
		Body:  "It is [[session:mirror:k-1]]; the other was [[session:mirror:gone]].",
		Sessions: map[string]SessionCard{"mirror:k-1": {Title: "Fix the flaky loader", Computer: "box-a",
			Status: SessionCardBusy, Href: "/sessions/view?k=k-1", Address: "tmux w:1 @ box-a"}}}
	html, _ := AskCardHTML(c)
	if strings.Contains(html, "[[session:") {
		t.Fatalf("a raw marker is drawn:\n%s", html)
	}
	if n := strings.Count(html, askCardSessionAttr+`="mirror:k-1"`); n != 2 {
		t.Errorf("%d resolved markers drawn, want 2 (title and body):\n%s", n, html)
	}
	if !strings.Contains(html, `href="/sessions/view?k=k-1"`) {
		t.Errorf("the body's session is not a link to it:\n%s", html)
	}
	if !strings.Contains(html, askCardSessionUnknownAttr) || !strings.Contains(html, ">a session<") {
		t.Errorf("an unresolved marker does not draw \"a session\":\n%s", html)
	}
	if strings.Contains(html, "gone") {
		t.Errorf("an unresolved marker's id is drawn:\n%s", html)
	}
	if !strings.Contains(html, `aria-label="Open the ask The author session is online: Fix the flaky loader. Resume it?`) {
		t.Errorf("the title link's name does not name the session:\n%s", html)
	}
	// The title is a link: the session inside it is not another one.
	title := html[strings.Index(html, "data-ask-card-open"):]
	title = title[:strings.Index(title, "</a>")]
	if strings.Contains(title, "<a ") {
		t.Errorf("a link inside the title's link:\n%s", title)
	}
	// The address stays behind the session's own page: no ⓘ in a card's text.
	if strings.Contains(html, "tmux w:1") {
		t.Errorf("the session's address is drawn in the card:\n%s", html)
	}
	// No markers: the text is drawn exactly as before.
	plain := AskCard{ID: 8, Status: AskCardOpen, Title: "Plain question", Body: "Plain body [[ask:12]]"}
	if got, _ := AskCardHTML(plain); !strings.Contains(got, "Plain body [[ask:12]]") {
		t.Errorf("a card with no session marker changed:\n%s", got)
	}
}

// The ids the server resolves for a card: every session marker, once, in order;
// no other kind.
func TestAskSessionMarkerIDs(t *testing.T) {
	got := AskSessionMarkerIDs("[[session:mirror:a]] [[ask:3]] [[session:agent:9]] [[session:mirror:a]]")
	if strings.Join(got, ",") != "mirror:a,agent:9" {
		t.Errorf("ids %q", got)
	}
}

// 🔴 With no chief, the panel says where to turn one on — Account → Chief —
// not the setup from before that switch (dispatch an agent named "chief").
func TestTheChiefPanelSaysWhereToTurnTheChiefOn(t *testing.T) {
	html := renderString(t, chiefPanelBody(ChiefPanelView{}))
	if !strings.Contains(html, "Turn your chief on under Account → Chief, then reopen this panel.") {
		t.Errorf("the panel does not say where to turn the chief on:\n%s", html)
	}
	if strings.Contains(html, "display name") {
		t.Errorf("the panel still tells the old setup:\n%s", html)
	}
}
