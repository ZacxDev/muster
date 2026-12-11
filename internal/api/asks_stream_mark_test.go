package api

import (
	"context"
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/sse"
)

// THE MARK IS READ BEFORE THE LIST (ui.AttentionLiveScript). The Asks page and
// an ask's page carry the stream's mark their live script compares with the
// stream's hello; an equal hello skips the re-read. So the mark must be the one
// read BEFORE the store read that draws the page: read after, an event
// published in between would be missing from the page AND match the hello, and
// the page would stay stale until the minute's backstop.
//
// The store here publishes an event for owner 1 from inside the very read that
// draws the page, so a mark read before it and one read after it differ (the
// positive control): the page must carry the first.

// publishingAttention is an empty attention store whose reads publish an
// attention event for owner 1, as an ask filed during the render would.
type publishingAttention struct {
	emptyAttention
	bus  *sse.Broadcaster
	ask  attention.Ask
	gets *int
}

func (p publishingAttention) publish() {
	p.bus.Broadcast(sse.Event{Name: EventAttentionChanged, Data: `{"id":"x"}`, OwnerID: 1})
}

func (p publishingAttention) Open(context.Context) ([]attention.Ask, error) {
	p.publish()
	return nil, nil
}

func (p publishingAttention) Get(_ context.Context, id int64) (attention.Ask, error) {
	*p.gets++
	p.publish()
	if id != p.ask.ID {
		return attention.Ask{}, attention.ErrNotFound
	}
	return p.ask, nil
}

var pageMarkRE = regexp.MustCompile(`var mark = "([^"]*)";`)

// pageMark is the one stream mark a page's live script carries.
func pageMark(t *testing.T, body string) string {
	t.Helper()
	m := pageMarkRE.FindAllStringSubmatch(body, -1)
	if len(m) != 1 {
		t.Fatalf("the page carries %d live scripts with a mark, want 1", len(m))
	}
	return m[0][1]
}

func markServer(t *testing.T) (*Server, func(string) (*http.Response, string), *sse.Broadcaster, *int) {
	t.Helper()
	s, ts := attentionServer(t, &fakeMirror{})
	bus := sse.New(16)
	s.bus = bus
	gets := 0
	ext := s.ext
	now := time.Now()
	ext.Attention = publishingAttention{bus: bus, gets: &gets, ask: attention.Ask{ID: 4101, Owner: 1, Asker: attention.Asker{Label: "a session"},
		Question: "Ship it?", Status: attention.Open, CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour)}}
	s.UseExtensions(ext)
	return s, func(path string) (*http.Response, string) { return mirrorGet(t, s, ts, path) }, bus, &gets
}

func TestTheAsksPageCarriesTheMarkReadBeforeItsLists(t *testing.T) {
	_, get, bus, _ := markServer(t)
	before := bus.Mark(1)
	resp, body := get(attentionPath)
	after := bus.Mark(1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /attention: %d\n%s", resp.StatusCode, body)
	}
	if before == after {
		t.Fatal("control: the render published nothing, so this cannot tell a mark read before the lists from one read after")
	}
	if got := pageMark(t, body); got != before {
		t.Fatalf("the page carries mark %q, want %q (read before its lists; %q is after them)", got, before, after)
	}
}

func TestTheAskPageCarriesTheMarkReadBeforeItsAsk(t *testing.T) {
	_, get, bus, gets := markServer(t)
	before := bus.Mark(1)
	resp, body := get(askPagePath(4101))
	after := bus.Mark(1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET the ask page: %d\n%s", resp.StatusCode, body)
	}
	if *gets == 0 || before == after {
		t.Fatalf("control: the ask was read %d times and the marks are %q, %q: nothing was published during the render", *gets, before, after)
	}
	if got := pageMark(t, body); got != before {
		t.Fatalf("the ask page carries mark %q, want %q (read before the ask; %q is after it)", got, before, after)
	}
}
