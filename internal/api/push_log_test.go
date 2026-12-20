package api

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/push"
)

// memPushLog is push.LogStore in memory: Begin hands out keys k000…, Opened
// plays the owner filter honestly (the caller's principal's user, as the
// Postgres store's WHERE and row-level security do).
type memPushLog struct {
	mu      sync.Mutex
	entries []push.LogEntry
	keys    []string
	settled map[string][2]int
	owners  map[string]int64
	opened  map[string]int
	failOn  bool
}

func (m *memPushLog) Begin(_ context.Context, e push.LogEntry) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failOn {
		return "", io.ErrUnexpectedEOF
	}
	key := fmt.Sprintf("k%015d", len(m.keys))
	m.entries = append(m.entries, e)
	m.keys = append(m.keys, key)
	if m.owners == nil {
		m.owners, m.settled, m.opened = map[string]int64{}, map[string][2]int{}, map[string]int{}
	}
	m.owners[key] = e.Owner
	return key, nil
}

func (m *memPushLog) Settle(_ context.Context, owner int64, key string, devices, delivered int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.owners[key] == owner {
		m.settled[key] = [2]int{devices, delivered}
	}
	return nil
}

func (m *memPushLog) Opened(ctx context.Context, key string) (bool, error) {
	p, ok := authz.From(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !ok || m.owners[key] != p.UserID {
		return false, nil
	}
	m.opened[key]++
	return m.opened[key] == 1, nil
}

func (m *memPushLog) Prune(context.Context, time.Time) (int64, error) { return 0, nil }

func (m *memPushLog) snapshot() ([]push.LogEntry, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]push.LogEntry(nil), m.entries...), append([]string(nil), m.keys...)
}

// TestEveryPushIsLoggedWithItsKindTypeAndItem: each push goNotify and the
// two direct senders hand to SendTo leaves ONE row — its owner, tag, event,
// kind, type and the item its tag names — settled with the devices it was
// tried on and how many took it; a push's url carries the tap marker with
// its row's key (on a copy: the caller's Data is untouched), and a
// withdrawal's row has no url to mark. No message text reaches the record
// (LogEntry has no field for it).
func TestEveryPushIsLoggedWithItsKindTypeAndItem(t *testing.T) {
	store := &memPush{}
	claim(t, store, 7, ep("seven"))
	pusher := &payloadPusher{}
	plog := &memPushLog{}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, PushLog: plog,
		Push: push.NewService(store, pusher, push.VAPIDConfig{PublicKey: "k"}, log.New(io.Discard, "", 0))})

	pageData := map[string]string{"url": "/pages/5#top"}
	s.goNotify(7, push.EventPagePublished, RouterNotification{Type: "page", Title: "Page ready", Tag: "page-5-ready", Data: pageData}, nil)
	s.WaitForPushes()
	s.goNotify(7, push.EventAttention, RouterNotification{Type: "attention", Title: "asks", Tag: "attention-ask-41", Update: true,
		Data: map[string]string{"url": "/asks/open/ask-41"}, pushKind: push.KindAsk}, nil)
	s.WaitForPushes()
	s.goNotify(7, push.EventResolved, RouterNotification{Type: push.TypeResolved, ID: "ask-41", Tag: "attention-ask-41", unmuted: true}, nil)
	s.WaitForPushes()
	s.sendPush(context.Background(), 7, pushLogEventTest, push.Payload{Type: "notify", Title: "t", Tag: "muster-test",
		Data: map[string]string{"url": "/account#notifications"}})

	entries, keys := plog.snapshot()
	want := []push.LogEntry{
		{Owner: 7, Tag: "page-5-ready", Event: push.EventPagePublished, Kind: push.KindPage, Op: push.OpSend, ItemType: "page", ItemID: 5},
		{Owner: 7, Tag: "attention-ask-41", Event: push.EventAttention, Kind: push.KindAsk, Op: push.OpUpdate, ItemType: "ask", ItemID: 41},
		{Owner: 7, Tag: "attention-ask-41", Event: push.EventResolved, Kind: push.KindWithdraw, Op: push.OpWithdraw, ItemType: "ask", ItemID: 41},
		{Owner: 7, Tag: "muster-test", Event: pushLogEventTest, Kind: "", Op: push.OpSend},
	}
	if len(entries) != len(want) {
		t.Fatalf("recorded %d push(es), want %d: %+v", len(entries), len(want), entries)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Errorf("row %d = %+v\n           want %+v", i, entries[i], want[i])
		}
		if got := plog.settled[keys[i]]; got != [2]int{1, 1} {
			t.Errorf("row %d settled %v, want 1 device tried and 1 delivered", i, got)
		}
	}
	got := pusher.to(ep("seven"))
	if len(got) != 4 {
		t.Fatalf("the device got %d pushes, want 4", len(got))
	}
	for i, wantURL := range []string{
		"/pages/5?via=push&p=" + keys[0] + "#top",
		"/asks/open/ask-41?via=push&p=" + keys[1],
		"",
		"/account?via=push&p=" + keys[3] + "#notifications",
	} {
		if u := got[i].Data["url"]; u != wantURL {
			t.Errorf("push %d url %q, want %q", i, u, wantURL)
		}
	}
	if pageData["url"] != "/pages/5#top" {
		t.Errorf("the caller's Data was changed: %q", pageData["url"])
	}
}

// TestNoPushLogNoMarker: with no push log the url is sent exactly as given,
// and a failed record never stops the send (nor marks its url).
func TestNoPushLogNoMarker(t *testing.T) {
	for _, plog := range []*memPushLog{nil, {failOn: true}} {
		store := &memPush{}
		claim(t, store, 7, ep("seven"))
		pusher := &payloadPusher{}
		s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
		ext := Extensions{Users: stubUsers{}, Push: push.NewService(store, pusher, push.VAPIDConfig{PublicKey: "k"}, log.New(io.Discard, "", 0))}
		if plog != nil {
			ext.PushLog = plog
		}
		s.UseExtensions(ext)
		rep := s.sendPush(context.Background(), 7, push.EventReview, push.Payload{Type: "review", Tag: "task-3-done", Data: map[string]string{"url": "/tasks/3"}})
		if rep.Delivered != 1 {
			t.Fatalf("log %v: delivered %d", plog != nil, rep.Delivered)
		}
		if u := pusher.to(ep("seven"))[0].Data["url"]; u != "/tasks/3" {
			t.Errorf("log %v: url %q, want it unmarked", plog != nil, u)
		}
	}
}

// TestWithPushMarker: the marker goes into the query, before a fragment, and
// every other byte of the url is kept.
func TestWithPushMarker(t *testing.T) {
	const k = "AbCdEfGhIjKlMn-_"
	for in, want := range map[string]string{
		"/tasks/42":                         "/tasks/42?via=push&p=" + k,
		"/connectors#connector-request-17":  "/connectors?via=push&p=" + k + "#connector-request-17",
		"/notify/open?to=https%3A%2F%2Fx.y": "/notify/open?to=https%3A%2F%2Fx.y&via=push&p=" + k,
		"/a?b=1#c?d":                        "/a?b=1&via=push&p=" + k + "#c?d",
		"/a?":                               "/a?via=push&p=" + k,
	} {
		if got := withPushMarker(in, k); got != want {
			t.Errorf("withPushMarker(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestATapOnAPushStampsItsOpen: admit — every door's — stamps the open of
// the push a GET's marker names, for the signed-in person whose push it is,
// once; and not for a POST, a phone's device credential, a malformed key, a
// URL without via=push, or another person's push.
func TestATapOnAPushStampsItsOpen(t *testing.T) {
	plog := &memPushLog{}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, PushLog: plog})
	mine, _ := plog.Begin(context.Background(), push.LogEntry{Owner: 7, Tag: "task-1-done"})
	theirs, _ := plog.Begin(context.Background(), push.LogEntry{Owner: 8, Tag: "task-2-done"})

	hit := func(method, target string, p authz.Principal) bool {
		t.Helper()
		served := false
		r := httptest.NewRequest(method, target, nil)
		s.admit(httptest.NewRecorder(), r, func(http.ResponseWriter, *http.Request) { served = true }, p)
		if !served {
			t.Fatalf("%s %s was not served", method, target)
		}
		return true
	}
	seven := authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaSession}
	opened := func(key string) int { plog.mu.Lock(); defer plog.mu.Unlock(); return plog.opened[key] }

	hit(http.MethodGet, "/tasks/2?via=push&p="+theirs, seven)
	hit(http.MethodGet, "/tasks/1?via=push&p="+mine[:10], seven)
	hit(http.MethodGet, "/tasks/1?p="+mine, seven)
	hit(http.MethodGet, "/tasks/1?via=push&p="+mine, authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaDevice})
	if n := opened(mine) + opened(theirs); n != 0 {
		t.Fatalf("an open was recorded for a request that is not the owner's tap: %d", n)
	}
	hit(http.MethodGet, "/tasks/1?x=1&p="+mine+"&via=push", seven)
	hit(http.MethodGet, "/tasks/1?via=push&p="+mine, seven)
	if n := opened(mine); n != 2 {
		t.Fatalf("the owner's taps reached the store %d time(s), want 2 (the store keeps the first)", n)
	}
	if n := opened(theirs); n != 0 {
		t.Fatalf("another person's push was marked opened")
	}
}

// TestPushItemRefs pins pushItemRef against real tags of each shape.
func TestPushItemRefs(t *testing.T) {
	for tag, want := range map[string]struct {
		item string
		id   int64
	}{
		"attention-ask-41":               {"ask", 41},
		"attention-episode-9":            {"episode", 9},
		"attention-content-review-3":     {"content_set", 3},
		"attention-draft-12":             {"draft", 12},
		"attention-session-0123abcd":     {"", 0},
		"plugin-draft-8":                 {"draft", 8},
		"plugin-outreach-b7":             {"", 0},
		"task-5-done":                    {"task", 5},
		"task-5-comment":                 {"task", 5},
		"task-5-provisioned":             {"task", 5},
		"task-5-gate-released":           {"task", 5},
		"tasks-new":                      {"", 0},
		"tasks-comments":                 {"", 0},
		"page-78-updated":                {"page", 78},
		"page-78-ready":                  {"page", 78},
		"page-78-shared":                 {"page", 78},
		"page-78-response":               {"page", 78},
		"connector-17":                   {"connector_request", 17},
		"agent-4-outcome":                {"agent", 4},
		"host-dispatch-6-outcome":        {"host_dispatch", 6},
		"dispatch-approved-host-6":       {"host_dispatch", 6},
		"dispatch-approved-worker-7":     {"", 0},
		"team-dispatch-worker-7":         {"", 0},
		"chief-reply-33":                 {"chat_session", 33},
		"pair-2":                         {"pair_request", 2},
		"app-3-lobby":                    {"app", 3},
		"morning-report":                 {"", 0},
		"muster-test":                    {"", 0},
		"muster-security":                {"", 0},
		"notify-0a1b2c3d4e5f":            {"", 0},
		"officer-cap-hold-mk:a-item":     {"", 0},
		"officer-restart-held-mk":        {"", 0},
		"officer-budget-mk:a-2000-01-01": {"", 0},
		"succession-12":                  {"", 0},
		"task-0-done":                    {"", 0},
		"task-99999999999999999999-done": {"", 0},
	} {
		item, id := pushItemRef(tag)
		if item != want.item || id != want.id {
			t.Errorf("pushItemRef(%q) = (%q, %d), want (%q, %d)", tag, item, id, want.item, want.id)
		}
	}
}

// TestEveryPushTagFamilyNamesItsItem: pushTagItems declares exactly the
// families pushTagFamilies does — a family sent and not declared here, or
// declared here and no longer sent, fails — each declares an item or why it
// has none, never both, and each declaration is what pushItemRef reads from
// a tag of the family's shape (every "*" replaced by a number): the declared
// Item type with that number as its id, or no item for a None. A family
// whose key is a Go expression rather than a tag shape (notifyTag(),
// morning.PushTag, w.tag, proposalEventID()) must be a None. "attention-*"
// declares one type per key shape (attentionShapes), each read and each
// covered.
func TestEveryPushTagFamilyNamesItsItem(t *testing.T) {
	var missing, extra []string
	for fam := range pushTagFamilies {
		if _, ok := pushTagItems[fam]; !ok {
			missing = append(missing, fam)
		}
	}
	for fam, it := range pushTagItems {
		if _, ok := pushTagFamilies[fam]; !ok {
			extra = append(extra, fam)
		}
		if (it.Item == "") == (it.None == "") {
			t.Errorf("family %q declares %+v: exactly one of Item and None", fam, it)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("push tag families with no item declaration: %v; declared and not a family: %v", missing, extra)
	}
	// attentionShapes are the attention-* tags whose key names an item, one
	// per type "attention-*" declares.
	attentionShapes := map[string]string{
		"attention-ask-7": "ask", "attention-episode-7": "episode",
		"attention-content-review-7": "content_set", "attention-draft-7": "draft",
	}
	for fam, it := range pushTagItems {
		if strings.ContainsAny(fam, "().") {
			if it.Item != "" {
				t.Errorf("family %q is not a tag shape, so it can declare no item (declares %q)", fam, it.Item)
			}
			continue
		}
		if fam == "attention-*" {
			want := strings.Split(it.Item, "|")
			sort.Strings(want)
			var got []string
			for tag, typ := range attentionShapes {
				if item, id := pushItemRef(tag); item != typ || id != 7 {
					t.Errorf("family %q: tag %q reads as (%q, %d), want (%q, 7)", fam, tag, item, id, typ)
				}
				got = append(got, typ)
			}
			sort.Strings(got)
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Errorf("family %q declares %v; its key shapes read %v", fam, want, got)
			}
			continue
		}
		tag := strings.ReplaceAll(fam, "*", "7")
		item, id := pushItemRef(tag)
		wantID := int64(7)
		if it.Item == "" {
			wantID = 0
		}
		if item != it.Item || id != wantID {
			t.Errorf("family %q: a tag of its shape (%q) reads as item (%q, %d); its declaration says (%q, %d)", fam, tag, item, id, it.Item, wantID)
		}
	}
}
