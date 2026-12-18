package api

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/pins"
	"github.com/ZacxDev/muster/internal/ui"
)

// SESSION FOCUS ACROSS THE MIRROR SEAM: a window's Claude session id (the wire
// field) → the focus row keyed by it → the card; and a mirrored session's tail
// read through the host's transcript stream.

const focusSID = "0b2c3d4e-5f60-4718-8a9b-0c1d2e3f4a5b"

// memFocus is focus.Store in memory (one owner).
type memFocus struct {
	mu   sync.Mutex
	rows map[focus.Subject]focus.Focus
	// titleHits is what SearchTitles answers; titleQueries what it was asked.
	titleHits    []focus.HistoryHit
	titleQueries []string
	// history is what History answers per subject, newest first.
	history map[focus.Subject][]focus.HistoryEntry
}

func (m *memFocus) Get(_ context.Context, s focus.Subject) (focus.Focus, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.rows[s]
	return f, ok, nil
}
func (m *memFocus) List(context.Context) ([]focus.Focus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []focus.Focus
	for _, f := range m.rows {
		out = append(out, f)
	}
	return out, nil
}
func (m *memFocus) Search(context.Context, string, []string, int) ([]focus.Hit, error) {
	return nil, nil
}
func (m *memFocus) Upsert(_ context.Context, s focus.Subject, w focus.Write) (focus.Focus, error) {
	t, d, err := focus.Clean(w.Title, w.Description)
	if err != nil {
		return focus.Focus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f := focus.Focus{Subject: s, Title: t, Description: d, Source: w.Source, Fingerprint: w.Fingerprint, UpdatedAt: time.Now(),
		Name: m.rows[s].Name}
	// focus.PGStore.Upsert's name rule: the auto name freezes once.
	if f.Name.Auto == "" && w.Nameable && focus.NameableTitle(t) {
		f.Name.Auto, f.Name.AutoAt = t, f.UpdatedAt
	}
	m.rows[s] = f
	return f, nil
}
func (m *memFocus) DismissDrift(_ context.Context, s focus.Subject, title string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f, ok := m.rows[s]; ok {
		f.Name.DriftDismissed = title
		m.rows[s] = f
	}
	return nil
}

// SetTaskLink is a stand-in (the store's own semantics are pinned against
// Postgres in internal/focus).
func (m *memFocus) SetTaskLink(_ context.Context, s focus.Subject, l focus.TaskLink) (focus.TaskLink, error) {
	if s.Kind != focus.KindMirror {
		return focus.TaskLink{}, focus.ErrTaskLinkAgent
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.rows[s]
	l.SetAt = time.Now()
	f.Subject, f.Tasks = s, l
	m.rows[s] = f
	return l, nil
}

func (m *memFocus) SetManualName(_ context.Context, s focus.Subject, name string) (focus.Name, error) {
	if s.Kind != focus.KindMirror {
		return focus.Name{}, focus.ErrAgentManualName
	}
	if name != "" {
		var err error
		if name, err = focus.CleanName(name); err != nil {
			return focus.Name{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.rows[s]
	f.Subject, f.Name.Manual, f.Name.ManualAt = s, name, time.Now()
	if name == "" {
		f.Name.ManualAt = time.Time{}
	}
	m.rows[s] = f
	return f.Name, nil
}
func (m *memFocus) RecordError(_ context.Context, s focus.Subject, msg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.rows[s]
	f.Subject, f.LastError, f.ErrorAt = s, msg, time.Now()
	m.rows[s] = f
	return nil
}
func (m *memFocus) Owners(context.Context) ([]int64, error)              { return []int64{1}, nil }
func (m *memFocus) Touch(context.Context, []focus.Subject) error         { return nil }
func (m *memFocus) PruneAll(context.Context, time.Time) (int, error)     { return 0, nil }
func (m *memFocus) PruneHistory(context.Context, time.Time) (int, error) { return 0, nil }
func (m *memFocus) History(_ context.Context, s focus.Subject, _ string, limit int) (focus.HistoryPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.history[s]
	if limit > 0 && len(h) > limit {
		h = h[:limit]
	}
	return focus.HistoryPage{Entries: append([]focus.HistoryEntry{}, h...)}, nil
}
func (m *memFocus) SearchHistory(context.Context, string, focus.Live, time.Time, int) ([]focus.HistoryHit, error) {
	return nil, nil
}
func (m *memFocus) MatchHistory(context.Context, string, focus.Live, time.Time, int, int) ([]focus.Match, error) {
	return nil, nil
}
func (m *memFocus) RecentTitles(context.Context, focus.Live, time.Time, int) (map[focus.Subject][]focus.TitleAt, error) {
	return nil, nil
}
func (m *memFocus) SearchTitles(_ context.Context, q string, _ focus.Live, _ time.Time, _ int) ([]focus.HistoryHit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.titleQueries = append(m.titleQueries, q)
	return m.titleHits, nil
}
func (m *memFocus) SearchMeta(context.Context, string, []focus.SessionMeta, int) ([]focus.Subject, error) {
	return nil, nil
}
func (m *memFocus) WindowHistory(context.Context, time.Time, time.Time, int) (focus.WindowReport, error) {
	return focus.WindowReport{}, nil
}
func (m *memFocus) Labels(context.Context) ([]focus.SessionLabels, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []focus.SessionLabels
	for s, f := range m.rows {
		out = append(out, focus.SessionLabels{Subject: s, Title: f.Title, NameAuto: f.Name.Auto, NameManual: f.Name.Manual})
	}
	return out, nil
}

func focusMirrorServer(t *testing.T, fm *fakeMirror, store *memFocus, summ focus.Summarizer) (*Server, *httptest.Server) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Notes: noLinkNotes{}, Agents: mirrorAgents{}, SessionLiveness: stubLiveness{},
		Mirror: fm, Focus: store, FocusSummarizer: summ})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

// noLinkNotes is stubNotesStore answering the one task read fleet_list
// makes (its linked_tasks): no session has a linked task. Any other call
// still panics, as stubNotesStore's do.
type noLinkNotes struct{ stubNotesStore }

func (noLinkNotes) TasksForSessions(context.Context, []string, int, ...string) (map[string][]notes.TaskLink, error) {
	return map[string][]notes.TaskLink{}, nil
}

func operatorCtx() context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
}

// claudeWindows is a per-window host with one Claude window that reports a
// session id (@1) and one, as an older muster-mirror lists it, that does not (@2).
func claudeWindows() []mirror.Window {
	return []mirror.Window{
		{Session: "main", ID: "@1", Index: 1, Active: true, Claude: true, ClaudeSession: focusSID, Activity: 1_700_000_000},
		{Session: "main", ID: "@2", Index: 2, Claude: true, Activity: 1_700_000_000},
	}
}

// TestAMirrorCardShowsTheFocusOfItsClaudeSession: the focus keyed by the
// window's Claude session id reaches THAT window's entry — its sidebar row's
// title, what the palette finds it by (data-switcher-title; the retired list
// card's focus chip, with its description, has no successor) — and none
// reaches the window whose host reported no id.
func TestAMirrorCardShowsTheFocusOfItsClaudeSession(t *testing.T) {
	store := &memFocus{rows: map[focus.Subject]focus.Focus{
		focus.MirrorSubject(focusSID): {Subject: focus.MirrorSubject(focusSID), Title: "Porting the importer", Description: "Dates next.", UpdatedAt: time.Now()},
	}}
	fm := &fakeMirror{online: true, v2: &fakeMirrorV2{}, windows: claudeWindows()}
	s, ts := focusMirrorServer(t, fm, store, nil)
	_, body := mirrorGet(t, s, ts, ui.NavAgentsPath)
	// @1's row carries it twice — what the palette finds it by
	// (data-switcher-title) and its live line (data-nav-focus) — and @2's,
	// whose host reports no session id, not at all.
	if strings.Contains(cardFor(t, body, ref("main", "@2").ViewPath()), "Porting the importer") {
		t.Fatalf("the focus is on @2's row too (only @1 reports a session id):\n%s", body)
	}
	if row := cardFor(t, body, ref("main", "@1").ViewPath()); !strings.Contains(row, `data-switcher-title="Porting the importer"`) {
		t.Fatalf("the focus is not @1's row's title:\n%s", row)
	}
	cards := s.mirrorCards(operatorCtx(), pins.Set{}, s.focusIndex(operatorCtx()))
	for _, c := range cards {
		if (c.Window == "@1") != (c.Focus != nil) {
			t.Fatalf("window %s: focus %+v", c.Window, c.Focus)
		}
	}
}

type recordingSummarizer struct {
	mu    sync.Mutex
	tails []string
}

func (r *recordingSummarizer) Summarize(_ context.Context, _ int64, req focus.Request) (focus.Summary, error) {
	tail := req.Tail
	r.mu.Lock()
	r.tails = append(r.tails, tail)
	r.mu.Unlock()
	return focus.Summary{Title: "Fixing the mirror reconnect", Description: "Backoff is the suspect."}, nil
}

// TestAMirroredSessionsFocusIsRefreshedFromItsTranscriptStream: a refresh of
// mirror:<sid> reads the window's backfill through WatchWindow (prompts,
// replies and tool calls — not tool output), stops at the prompt index, and
// stores the summary under the session id; the window's sidebar row then
// carries it.
func TestAMirroredSessionsFocusIsRefreshedFromItsTranscriptStream(t *testing.T) {
	store := &memFocus{rows: map[focus.Subject]focus.Focus{}}
	summ := &recordingSummarizer{}
	fm := &fakeMirror{online: true, v2: &fakeMirrorV2{batches: []mirror.Msg{
		{Type: mirror.TypeEvents, Gen: focusSID, Reset: true, Events: []cctranscript.Event{
			{Kind: cctranscript.KindPrompt, Text: "why does the tunnel drop?"},
			{Kind: cctranscript.KindToolCall, Tool: "Bash", Target: "go test ./internal/mirror",
				Input: `{"command":"curl -H 'Authorization: Bearer FAKE-TOKEN-0001' https://x.invalid"}`},
			{Kind: cctranscript.KindToolCall, Tool: "Edit", Target: "hub.go", Input: `{"file_path":"internal/mirror/hub.go","new_string":"secret body"}`},
			{Kind: cctranscript.KindToolResult, Output: "SECRET-TOOL-OUTPUT"},
			{Kind: cctranscript.KindText, Text: "The backoff resets too early."},
		}},
		{Type: mirror.TypeEvents, Gen: focusSID, PromptIndex: true},
	}}, windows: claudeWindows()}
	s, ts := focusMirrorServer(t, fm, store, summ)
	start := time.Now()
	o, err := s.refresher().Refresh(operatorCtx(), 1, focus.MirrorSubject(focusSID))
	if err != nil || o != focus.OutcomeUpdated {
		t.Fatalf("refresh: %v %v", o, err)
	}
	if time.Since(start) > focusTailQuiet {
		t.Errorf("the tail read took %s: it did not stop at the prompt index", time.Since(start))
	}
	// A tool call is its name and file path — and a run of them one count
	// line (focus.RenderTail): the Bash command line (with its bearer token),
	// the Edit's body and the tool output never leave.
	want := "user: why does the tunnel drop?\ntool: 2 calls (Bash×1, Edit×1)\nassistant: The backoff resets too early."
	if len(summ.tails) != 1 || summ.tails[0] != want {
		t.Fatalf("tail = %q, want %q", summ.tails, want)
	}
	for _, secret := range []string{"FAKE-TOKEN-0001", "secret body", "SECRET-TOOL-OUTPUT"} {
		if strings.Contains(summ.tails[0], secret) {
			t.Errorf("the tail carries %q", secret)
		}
	}
	if fm.asked[len(fm.asked)-1] != "@1" {
		t.Fatalf("watched window %q, want @1", fm.asked)
	}
	_, body := mirrorGet(t, s, ts, ui.NavAgentsPath)
	if row := cardFor(t, body, ref("main", "@1").ViewPath()); !strings.Contains(row, `data-switcher-title="Fixing the mirror reconnect"`) {
		t.Fatalf("the refreshed focus is not on the window's row:\n%s", row)
	}
}

// TestAMirroredTailFromAnOlderHostEndsOnQuiet: a host that sends no prompt
// index (an older muster-mirror) still yields its backfill, once the stream
// has been quiet for focusTailQuiet.
func TestAMirroredTailFromAnOlderHostEndsOnQuiet(t *testing.T) {
	fm := &fakeMirror{online: true, v2: &fakeMirrorV2{batches: []mirror.Msg{
		{Type: mirror.TypeEvents, Gen: focusSID, Reset: true, Events: []cctranscript.Event{{Kind: cctranscript.KindPrompt, Text: "hello"}}},
	}}, windows: claudeWindows()}
	s, _ := focusMirrorServer(t, fm, &memFocus{rows: map[focus.Subject]focus.Focus{}}, nil)
	e, ok := s.mirrorEntryForSession(operatorCtx(), focusSID)
	if !ok {
		t.Fatal("no entry for the session id")
	}
	start := time.Now()
	got, err := s.mirrorTail(operatorCtx(), e, focusSID)
	if err != nil || len(got) != 1 || got[0].Text != "hello" {
		t.Fatalf("tail = %+v, %v", got, err)
	}
	if d := time.Since(start); d < focusTailQuiet || d > focusTailTimeout {
		t.Fatalf("took %s, want about %s", d, focusTailQuiet)
	}
	if _, ok := s.mirrorEntryForSession(operatorCtx(), "no-such-session"); ok {
		t.Fatal("an unknown session id resolved to a window")
	}
}

// TestThePeriodicPassRunsAsEachOwner is the SEAM the tests above skip: they
// call Refresh with a principal the test built, while the real pass
// (RunFocusRefresh → Refresher.Pass) builds its own through focusPrincipal for
// each owner Store.Owners names. That principal's door must be one
// authz.WithPrincipal accepts — measured: authz.ViaFocus missing from its
// request doors made the FIRST periodic pass panic (in a bare goroutine, so
// the whole server) — and it must act as THAT owner: the fake host answers
// only user 1, so a pass acting as anyone else reads no tail and writes nothing.
func TestThePeriodicPassRunsAsEachOwner(t *testing.T) {
	store := &memFocus{rows: map[focus.Subject]focus.Focus{}}
	summ := &recordingSummarizer{}
	fm := &fakeMirror{online: true, v2: &fakeMirrorV2{batches: []mirror.Msg{
		{Type: mirror.TypeEvents, Gen: focusSID, Reset: true, Events: []cctranscript.Event{{Kind: cctranscript.KindPrompt, Text: "fix the reconnect"}}},
		{Type: mirror.TypeEvents, Gen: focusSID, PromptIndex: true},
	}}, windows: claudeWindows()}
	s, _ := focusMirrorServer(t, fm, store, summ)
	// No dispatched agents: this pass is about the mirrored owner (the stub the
	// other tests use lists agents it cannot read chats for).
	s.ext.Agents = noAgents{}
	if err := s.refresher().Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	f, ok := store.rows[focus.MirrorSubject(focusSID)]
	if !ok || f.Title != "Fixing the mirror reconnect" || len(summ.tails) != 1 {
		t.Fatalf("the pass did not refresh the owner's session: %+v (summarizer saw %q)", f, summ.tails)
	}
}

// noAgents is an agents.Store that lists none.
type noAgents struct{ agents.Store }

func (noAgents) List(context.Context) ([]agents.Agent, error) { return nil, nil }

type failingSummarizer struct{ err error }

func (f failingSummarizer) Summarize(context.Context, int64, focus.Request) (focus.Summary, error) {
	return focus.Summary{}, f.err
}

// TestAFailedRefreshShowsItsReasonOnTheCard: the summarizer's failure reaches
// the window's focus view (ui.FocusView.Problem, the one composer mirrorCards
// feeds every surface from) as its short reason — never the provider's text,
// on any page — first as "no focus", then, after a success, as a stale one.
// (The retired list card drew the reason as its focus chip; no page draws it
// now, so the view is where it is pinned, and the sidebar is searched for the
// provider's text.)
func TestAFailedRefreshShowsItsReasonOnTheCard(t *testing.T) {
	store := &memFocus{rows: map[focus.Subject]focus.Focus{}}
	fm := &fakeMirror{online: true, v2: &fakeMirrorV2{batches: []mirror.Msg{
		{Type: mirror.TypeEvents, Gen: focusSID, Reset: true, Events: []cctranscript.Event{{Kind: cctranscript.KindPrompt, Text: "hello"}}},
		{Type: mirror.TypeEvents, Gen: focusSID, PromptIndex: true},
	}}, windows: claudeWindows()}
	s, ts := focusMirrorServer(t, fm, store, failingSummarizer{err: &focus.HTTPError{Status: 502, Body: "sk-or-v1-provider-secret"}})
	if _, err := s.refresher().Refresh(operatorCtx(), 1, focus.MirrorSubject(focusSID)); err == nil {
		t.Fatal("the failing refresh succeeded")
	}
	view := func() ui.FocusView {
		t.Helper()
		for _, c := range s.mirrorCards(operatorCtx(), pins.Set{}, s.focusIndex(operatorCtx())) {
			if c.Window == "@1" {
				if c.Focus == nil {
					t.Fatal("window @1 has no focus view")
				}
				return *c.Focus
			}
		}
		t.Fatal("no window @1")
		return ui.FocusView{}
	}
	if v := view(); v.Title != "" || v.Problem != "summarizer error (HTTP 502)" {
		t.Fatalf("the focus view = %+v, want no title and the short reason", v)
	}
	if _, body := mirrorGet(t, s, ts, ui.NavAgentsPath); strings.Contains(body, "sk-or-v1") || !strings.Contains(body, `data-nav-agent="mirror"`) {
		t.Fatalf("the provider's error text reached the sidebar, or it lists no window:\n%s", body)
	}
	// A focus, then a later failure: the view keeps both.
	store.mu.Lock()
	f := store.rows[focus.MirrorSubject(focusSID)]
	f.Title, f.UpdatedAt = "Fixing the reconnect", f.ErrorAt.Add(-time.Minute)
	store.rows[focus.MirrorSubject(focusSID)] = f
	store.mu.Unlock()
	if v := view(); v.Title != "Fixing the reconnect" || v.Problem != "summarizer error (HTTP 502)" {
		t.Fatalf("a stale focus view = %+v, want its title and the refresh's failure", v)
	}
	if _, body := mirrorGet(t, s, ts, ui.NavAgentsPath); !strings.Contains(body, `data-switcher-title="Fixing the reconnect"`) || strings.Contains(body, "sk-or-v1") {
		t.Fatalf("the stale focus is not the row's title (or the provider's text is there):\n%s", body)
	}
}

// TestAWindowHoldingAnotherConversationStoresNothing: the watch's transcript
// (Gen) is not the requested Claude session — a /clear or restart between the
// listing and the watch — so the read fails as not visible and NO focus is
// stored under the requested id, not even an error.
func TestAWindowHoldingAnotherConversationStoresNothing(t *testing.T) {
	store := &memFocus{rows: map[focus.Subject]focus.Focus{}}
	summ := &recordingSummarizer{}
	fm := &fakeMirror{online: true, v2: &fakeMirrorV2{batches: []mirror.Msg{
		{Type: mirror.TypeEvents, Gen: "ffffffff-another-conversation", Reset: true, Events: []cctranscript.Event{{Kind: cctranscript.KindPrompt, Text: "a different conversation"}}},
		{Type: mirror.TypeEvents, Gen: "ffffffff-another-conversation", PromptIndex: true},
	}}, windows: claudeWindows()}
	s, _ := focusMirrorServer(t, fm, store, summ)
	_, err := s.refresher().Refresh(operatorCtx(), 1, focus.MirrorSubject(focusSID))
	if !errors.Is(err, focus.ErrNoSession) {
		t.Fatalf("err = %v, want ErrNoSession", err)
	}
	if len(summ.tails) != 0 || len(store.rows) != 0 {
		t.Fatalf("summarized %q, stored %+v", summ.tails, store.rows)
	}
}
