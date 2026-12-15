package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionstate"
	)

// ONE HUB READ PER ASKS RENDER: the Asks list (the page, and its live refresh
// on every SSE event and 60 s tick) reads ctx's owner's hosts ONCE and draws
// every part from that snapshot — the items, which of them session state
// covers, the "Stalled / waiting" rows, the stops a card already shows, and
// the rows' session names. The point is ONE CONSISTENT SNAPSHOT per render,
// not cost (Hub.Hosts is an in-memory copy under a lock): a host flapping
// between two reads would be online in one part of the list and offline in
// another.
//
// 🔴 REGRESSION TEST. At origin/main the refresh read the hosts five times
// (attentionItems, pageAttentionItems, episodeCarded, episodeRowsHTML,
// episodeHosts) and ran waitingSessionsIn three times.

// countingMirror is fakeMirror counting its Hosts reads.
type countingMirror struct {
	*fakeMirror
	mu    sync.Mutex
	reads int
}

func (m *countingMirror) Hosts(ctx context.Context) []mirror.HostView {
	m.mu.Lock()
	m.reads++
	m.mu.Unlock()
	return m.fakeMirror.Hosts(ctx)
}

func (m *countingMirror) take() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.reads
	m.reads = 0
	return n
}

// oneEpisodeStore is session state holding one open episode; any other call
// panics (the embedded nil Store), so a render that writes is caught too.
type oneEpisodeStore struct {
	sessionstate.Store
	ep sessionstate.Episode
}

func (o oneEpisodeStore) OpenEpisodes(context.Context) ([]sessionstate.Episode, error) {
	return []sessionstate.Episode{o.ep}, nil
}

func TestTheAsksListReadsTheHostsOncePerRender(t *testing.T) {
	ws := []mirror.Window{
		// @1 waits plainly: covered by its episode, drawn as a row with its wait
		// line. Its codename label is the LIVE host's alone: the episode stores
		// no label, so only a row named over the render's hosts can show it.
		{Session: "main", ID: "@1", Index: 1, Label: "mango:1", Active: true, Command: "claude", Claude: true, ClaudeSession: "0b1e5c2a-1111-4a4a-8b8b-000000000001",
			Status: mirror.StatusWaiting, StatusSince: 1792000001111},
	}
	m := &countingMirror{fakeMirror: &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: ws}}
	key, _ := stateWindowKey(ws[0])
	if key == "" {
		t.Fatal("fixture: window @1 has no episode key")
	}
	s, ts := attentionServer(t, m)
	ext := s.ext
	ext.Episodes = oneEpisodeStore{ep: sessionstate.Episode{ID: 7, Owner: 1, Kind: sessionstate.KindMirror, Key: key, Host: "ws",
		TmuxSession: "main", Window: "@1", Index: 1, State: sessionstate.StateNeedsYou, OpenedAt: time.Now().Add(-5 * time.Minute)}}
	// The Done tab's page holds a closed ask of the window's mirrored session:
	// its card names the session and links to its window — from the render's
	// ONE snapshot (asks_done.go readDone's hosts), never a read per card.
	closedAt := time.Now().Add(-time.Hour)
	ext.Attention = closedMirrorAsks{asks: []attention.Ask{
		{ID: 9101, Owner: 1, Asker: attention.Asker{MirrorHost: "ws", MirrorSession: ws[0].ClaudeSession, Label: "main:1 @ ws"},
			Question: "Ship the closed one?", Status: attention.Cancelled, CreatedAt: closedAt.Add(-time.Hour), ExpiresAt: closedAt.Add(time.Hour), ResolvedAt: closedAt},
		{ID: 9102, Owner: 1, Asker: attention.Asker{MirrorHost: "ws", MirrorSession: ws[0].ClaudeSession, Label: "main:1 @ ws"},
			Question: "And the other closed one?", Status: attention.Cancelled, CreatedAt: closedAt.Add(-2 * time.Hour), ExpiresAt: closedAt.Add(time.Hour), ResolvedAt: closedAt.Add(-time.Minute)},
	}}
	s.UseExtensions(ext)

	for _, path := range []string{"/attention/items", attentionPath, asksHistoryPath} {
		// The page (not the partial) also draws the GLOBAL switcher bar and
		// the sidebar's first rows from one build (navFeatures, internal/ui
		// switcher_global.go): a separate component with its own reads of the
		// hosts (agentsListEntries', as on every session page). Measured here by building it alone, and allowed for,
		// so the claim stays the LIST's: one snapshot for every part of it.
		barReads := 0
		if path != "/attention/items" {
			m.take()
			if s.navFeatures(httptest.NewRequest("GET", attentionPath, nil).WithContext(authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession}))).Switcher == nil {
				t.Fatal("the global bar did not build")
			}
			// Positive control: the measurement sees the bar's reads.
			if barReads = m.take(); barReads == 0 {
				t.Fatal("building the global bar read no hosts — the allowance below would measure nothing")
			}
		}
		m.take()
		resp, body := mirrorGet(t, s, ts, path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d\n%s", path, resp.StatusCode, body)
		}
		// Positive control: the render drew what the reads feed — the
		// episode's row, named by the live window's codename (episodeWho over
		// the snapshot's hosts; with no hosts it falls back to the stored
		// "tmux main:1 @ ws"), with its window's wait line.
		if path != asksHistoryPath {
			row := itemLi(t, body, "episode-7")
			if !strings.Contains(row, "data-attention-episode-where>mango:1 · tmux main:1 @ ws<") || !strings.Contains(row, `data-attention-text>Waiting on you`) {
				t.Fatalf("%s: the episode row lacks its place or its wait line:\n%s", path, row)
			}
		}
		if path == asksHistoryPath {
			// Positive control: the Done page drew both closed mirrored asks,
			// each with its window's View in session — what the snapshot feeds.
			for _, id := range []string{"9101", "9102"} {
				card := itemLi(t, body, "answered-"+id)
				if !strings.Contains(card, "data-asks-view-session") || !strings.Contains(card, "/mirror/view") {
					t.Fatalf("the closed mirrored ask %s has no View in session to its window:\n%s", id, card)
				}
			}
		}
		if n := m.take(); n != 1+barReads {
			t.Errorf("%s read the hosts %d times, want 1 (and %d for the global bar)", path, n, barReads)
		}
	}
}

// closedMirrorAsks is an attention store with nothing open and a page of
// closed asks (the Done tab's read).
type closedMirrorAsks struct {
	emptyAttention
	asks []attention.Ask
}

func (c closedMirrorAsks) Closed(context.Context, attention.ClosedPage) ([]attention.Ask, error) {
	return c.asks, nil
}
