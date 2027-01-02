package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// MIRRORED SESSIONS through the real mux: the plugin off is invisible, a
// mirrored session is a card of its own (never an agent), its terminal attaches
// through the mirror — never the pod — and only for its owner.
// ---------------------------------------------------------------------------

const plainName = "plain-otter"

// mirrorAgents serves one gateway agent (and no chief).
type mirrorAgents struct{ stubAgentsStore }

func (mirrorAgents) rows() []agents.Agent {
	return []agents.Agent{{ID: 8, Name: plainName, Kind: agents.KindGateway, Namespace: "devpod-" + plainName, Status: agents.StatusStopped}}
}
func (m mirrorAgents) List(context.Context) ([]agents.Agent, error) { return m.rows(), nil }
func (m mirrorAgents) Get(_ context.Context, id int64) (agents.Agent, error) {
	for _, a := range m.rows() {
		if a.ID == id {
			return a, nil
		}
	}
	return agents.Agent{}, pgx.ErrNoRows
}
func (m mirrorAgents) GetByName(_ context.Context, name string) (agents.Agent, error) {
	for _, a := range m.rows() {
		if a.Name == name {
			return a, nil
		}
	}
	return agents.Agent{}, pgx.ErrNoRows
}
func (mirrorAgents) LastMessageByAgentIDs(context.Context, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

// mirrorCall is one Attach the fake received.
type mirrorCall struct {
	user     int64
	host     string
	session  string
	readOnly bool
}

// fakeMirror is the plugin, played. Its host "ws" (sessions main and chief)
// belongs to user 1 only: Hosts and Attach act for ctx's principal, as
// mirror.Service does.
type fakeMirror struct {
	// teamHost, when set, is a TEAM id whose principal this fake treats as
	// owning "ws" as well (team sharing 2b.2's team host tests).
	teamHost    int64
	mu          sync.Mutex
	online      bool
	interactive bool
	refuse      error
	calls       []mirrorCall
	stdin       []byte
	// v2 is the rendered view's half (mirror_view_test.go); nil = a v1 host.
	v2 *fakeMirrorV2
	// oldMirror: the host's muster-mirror predates Msg.PanePaste — it pastes
	// only into a Claude Code pane. The zero value is a current one.
	oldMirror bool
	// labels is the host's session labels (HostView.Labels); nil = none.
	labels map[string]string
	// activity is the host's per-session last-active times (HostView.Activity);
	// nil = none (an older muster-mirror).
	activity map[string]int64
	// windows, when set, makes "ws" a PER-WINDOW host listing exactly these
	// (mirror_perwindow_test.go); nil = a per-session host, as every test written
	// before windows were addressable expects.
	windows []mirror.Window
	// asked is the window id each AttachWindow / WatchWindow / PasteWindow was
	// given, in order ("" = the request named only the session).
	asked []string
	// others are further hosts listed AFTER "ws", as given (mirror_labels_test.go:
	// two hosts listing the same label); nil = "ws" alone.
	others []mirror.HostView
	// scroll: the host advertised copy-mode scrolling (HostView.PaneScroll,
	// when online and interactive); scrolls records every ScrollWindow, and
	// scrollErr is what it answers.
	scroll    bool
	scrolls   []string
	scrollErr error
	// agentState is what AgentState answers (send_queue_fakes_test.go); nil =
	// a host that reports no status. statusReport is HostView.StatusReport.
	agentState   *mirror.AgentState
	statusReport bool
	// openCodeSend is HostView.OpenCodeSend (when online and interactive).
	openCodeSend bool
	// codexSend is HostView.CodexSend, the same way.
	codexSend bool
	// offlineSince is HostView.OfflineSince while offline (as the hub sets it
	// for a host that dropped); zero = a host that never was online here.
	offlineSince time.Time
	// agentStateVias is the principal's door on each AgentState call.
	agentStateVias []authz.Via
	// onPaste, when set, runs (under mu) after each paste the host accepted:
	// a test's stand-in for the hub recording the paste (AgentState.Pasted).
	onPaste func()
	// inPaste, when set, runs at the start of each PasteWindow with NO lock
	// held: a paste in flight, during which a test may race another sender.
	inPaste func()
	// ranks is what HostRanks answers for user 1 (nil = no ranks known).
	ranks map[string]int
	// liveHosts is what LiveTokenHosts answers for user 1; liveErr its error.
	liveHosts []string
	liveErr   error
	// hostTok is what HostToken answers for user 1 (host -> token id).
	hostTok map[string]int64
	// work is the host's per-window work counts (HostView.Work); nil = none.
	work map[string]mirror.WindowWork
	// previews is HostView.Previews (plugin_chip_test.go); nil = none.
	previews map[string]mirror.WindowPreviews
	// cairnArcs is HostView.CairnArcs, the host's pushed arcs
	// (fleet_arc_test.go); nil = none pushed.
	cairnArcs map[string]mirror.WindowArc
	// noHosts: Hosts lists nothing — a hub that has not seen the host (a
	// fresh process before the host reconnects).
	noHosts bool
	// repos and githubRepos are the host's per-window checkout folder names
	// and GitHub owner/names (HostView.Repos, HostView.GitHubRepos), by
	// window id; nil = none.
	repos, githubRepos map[string]string
	// shown is the mirror.ShownSession each PasteWindow named, in order.
	shown []string
	// teamHosts is what VisibleHosts lists beside nothing of the fake's own
	// (team sharing 2b.3): team hosts, each with its Owner.
	teamHosts []mirror.HostView
}

// VisibleHosts is the fake's TEAM hosts only (f.teamHosts, as given, for
// every principal): its callers read their own entries through Hosts, and a
// test of a team host's view sets this.
func (f *fakeMirror) VisibleHosts(context.Context) []mirror.HostView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mirror.HostView(nil), f.teamHosts...)
}

// HostToken answers f.hostTok for the host's owner.
func (f *fakeMirror) HostToken(ctx context.Context, host string) (int64, bool) {
	if f.user(ctx) != 1 {
		return 0, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.hostTok[host]
	return id, ok
}

// LiveTokenHosts answers f.liveHosts for the host's owner, nothing for anyone else.
func (f *fakeMirror) LiveTokenHosts(ctx context.Context) ([]string, error) {
	if f.user(ctx) != 1 {
		return []string{}, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.liveHosts, f.liveErr
}

// HostRanks answers f.ranks for the host's owner, nothing for anyone else.
func (f *fakeMirror) HostRanks(ctx context.Context) map[string]int {
	if f.user(ctx) != 1 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ranks
}

func (f *fakeMirror) ServeConnect(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusTeapot) // a status nothing else in the stack answers
}

func (f *fakeMirror) user(ctx context.Context) int64 {
	p, ok := authz.From(ctx)
	if !ok || p.All() {
		return 0
	}
	if f.teamHost != 0 && p.UserID == f.teamHost {
		// The team host fixture (team sharing 2b.2): the TEAM's principal
		// owns "ws" too, so a team token's calls bind to its windows.
		return 1
	}
	return p.UserID
}

func (f *fakeMirror) Hosts(ctx context.Context) []mirror.HostView {
	if f.user(ctx) != 1 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noHosts {
		return nil
	}
	hv := mirror.HostView{Host: "ws", Sessions: []string{"chief", "main"}, Labels: f.labels, Activity: f.activity, Online: f.online, Interactive: f.interactive}
	hv.StatusReport = f.statusReport && f.online
	hv.OpenCodeSend = f.openCodeSend && f.online && f.interactive
	hv.CodexSend = f.codexSend && f.online && f.interactive
	if !f.online {
		hv.OfflineSince = f.offlineSince
	}
	if f.v2 != nil {
		hv.Rendered, hv.Claude = f.online, []string{"main"}
		hv.PanePaste = f.online && f.interactive && !f.oldMirror
	}
	hv.PaneScroll = f.online && f.interactive && f.scroll
	hv.Work = f.work
	hv.Previews = f.previews
	if f.online {
		hv.CairnArcs = f.cairnArcs
	}
	if f.windows != nil {
		// A per-window host: its per-session view is derived from its windows,
		// exactly as the hub derives it.
		hv.Windows = mirror.NormalizeWindows(f.windows, 0)
		hv.Sessions, hv.Claude, hv.Labels, hv.Activity = mirror.SessionsOf(hv.Windows)
	}
	hv.Repos, hv.GitHubRepos = f.repos, f.githubRepos
	return append([]mirror.HostView{hv}, f.others...)
}

func (f *fakeMirror) AttachWindow(ctx context.Context, host, session, window string, readOnly bool, stdin io.Reader, stdout io.Writer, _ <-chan provision.TermSize) error {
	f.mu.Lock()
	f.asked = append(f.asked, window)
	f.calls = append(f.calls, mirrorCall{user: f.user(ctx), host: host, session: session, readOnly: readOnly})
	refuse := f.refuse
	f.mu.Unlock()
	if refuse != nil {
		return refuse
	}
	if _, err := fmt.Fprintf(stdout, "MIRROR ro=%t\r\n", readOnly); err != nil {
		return err
	}
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := stdin.Read(buf)
			if n > 0 {
				f.mu.Lock()
				f.stdin = append(f.stdin, buf[:n]...)
				f.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	<-ctx.Done()
	return nil
}

func (f *fakeMirror) snapshot() ([]mirrorCall, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mirrorCall(nil), f.calls...), string(f.stdin)
}

// mirrorServer builds a server whose plugin is m (nil = off) and whose pod
// terminal is pod.
func mirrorServer(t *testing.T, m Mirror, pod *fakeTerminal) (*Server, *httptest.Server) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{
		Notes:           stubNotesStore{},
		Agents:          mirrorAgents{},
		SessionLiveness: stubLiveness{},
		Provisioner:     pod,
		Mirror:          m,
	})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func mirrorGet(t *testing.T, s *Server, ts *httptest.Server, path string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	req.Header.Set("Cookie", sessionCookieFor(s))
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

var mainPage = ui.MirrorTerminalPath("ws", "main")

// TestTheMirrorPluginOffIsInvisible: with Extensions.Mirror nil every mirror
// route 404s and the sidebar (where agents are listed since the Agents list
// page was retired) draws no mirrored row — and the SAME requests with the
// plugin on reach it (the control that makes each 404 the off-state).
func TestTheMirrorPluginOffIsInvisible(t *testing.T) {
	for _, on := range []bool{false, true} {
		var m Mirror
		if on {
			m = &fakeMirror{online: true}
		}
		s, ts := mirrorServer(t, m, newFakeTerminal())
		if resp, _ := mirrorGet(t, s, ts, mirror.ConnectPath); resp.StatusCode != map[bool]int{false: 404, true: 418}[on] {
			t.Errorf("on=%v: GET %s = %d", on, mirror.ConnectPath, resp.StatusCode)
		}
		if resp, _ := mirrorGet(t, s, ts, mainPage); resp.StatusCode != map[bool]int{false: 404, true: 200}[on] {
			t.Errorf("on=%v: the mirror terminal page = %d", on, resp.StatusCode)
		}
		_, list := mirrorGet(t, s, ts, ui.NavAgentsPath)
		if got := strings.Contains(list, `data-nav-agent="mirror"`); got != on {
			t.Errorf("on=%v: a mirrored row is drawn = %v", on, got)
		}
		if !strings.Contains(list, plainName) {
			t.Errorf("on=%v: the gateway agent vanished from the sidebar", on)
		}
	}
	s, ts := mirrorServer(t, nil, newFakeTerminal())
	if _, resp, err := dialTerm(t, s, ts, ui.MirrorTerminalWSPath("ws", "main")); err == nil || resp == nil || resp.StatusCode != 404 {
		t.Fatalf("plugin off: the mirror socket did not 404 (%v)", err)
	}
}

// mirrorRowOf is the sidebar row (its whole <a>) of session's entry on host ws
// in a GET ui.NavAgentsPath answer.
func mirrorRowOf(t *testing.T, markup, session string) string {
	t.Helper()
	marker := `href="` + strings.ReplaceAll(ui.MirrorTerminalPath("ws", session), "&", "&amp;") + `"`
	i := strings.Index(markup, marker)
	if i < 0 {
		t.Fatalf("no mirrored row for %s (%s) in:\n%s", session, marker, markup)
	}
	start := strings.LastIndex(markup[:i], "<a ")
	rest := markup[start:]
	if j := strings.Index(rest, "</a>"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// TestAMirroredSessionIsACardOfItsOwnNotAnAgent: a mirrored session is an
// entry of its own — a sidebar row (data-nav-agent="mirror") linking its
// terminal, "offline" exactly while the host is not serving it, and its page
// badged "Mirrored · ws", saying "offline" too (#term-host-note) — and NO agent
// menu anywhere (nothing to start, stop, rename or delete). The gateway
// agent's row beside it is unchanged. (The retired list card drew a status
// dot from the host; neither the row nor the page draws one.)
func TestAMirroredSessionIsACardOfItsOwnNotAnAgent(t *testing.T) {
	for _, online := range []bool{false, true} {
		s, ts := mirrorServer(t, &fakeMirror{online: online}, newFakeTerminal())
		_, list := mirrorGet(t, s, ts, ui.NavAgentsPath)
		row := mirrorRowOf(t, list, "main")
		if !strings.Contains(row, `data-nav-agent="mirror"`) {
			t.Errorf("online=%v: the row is not a mirrored entry:\n%s", online, row)
		}
		if got := strings.Contains(row, "data-nav-offline"); got == online {
			t.Errorf("online=%v: the row's offline mark drawn = %v", online, got)
		}
		_, page := mirrorGet(t, s, ts, mainPage)
		if !strings.Contains(page, "data-term-badge") || !strings.Contains(page, "On ws") {
			t.Errorf("online=%v: the page has no On ws badge", online)
		}
		if got := strings.Contains(page, "data-mirror-offline"); got == online {
			t.Errorf("online=%v: the page's offline note drawn = %v", online, got)
		}
		for _, agentOnly := range []string{"Agent actions", "/start", "/stop", "hx-delete", "Rename agent"} {
			if strings.Contains(row, agentOnly) || strings.Contains(page, agentOnly) {
				t.Errorf("online=%v: a mirrored entry carries the agent control %q", online, agentOnly)
			}
		}
		if !strings.Contains(list, `id="nav-agent-8"`) || !strings.Contains(list, `href="/agents/plain-otter"`) {
			t.Errorf("control: the gateway agent's row changed")
		}
	}
}

// TestTheTerminalPageOffersInteractiveOnlyWhenTheHostAdvertisedIt: live keys
// are always on (no switch), EXCEPT on a host that did not advertise
// -interactive, whose terminal has its keys off (data-keys-off) — and either
// way the page says what live keys reach.
func TestTheTerminalPageOffersInteractiveOnlyWhenTheHostAdvertisedIt(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		s, ts := mirrorServer(t, &fakeMirror{online: true, interactive: interactive}, newFakeTerminal())
		_, page := mirrorGet(t, s, ts, mainPage)
		if strings.Contains(page, `id="term-mode"`) {
			t.Errorf("host interactive=%v: the page still draws the Live keys switch", interactive)
		}
		term := tagOf(page, "term")
		if term == "" {
			t.Fatalf("no terminal element:\n%s", page)
		}
		keysOff := strings.Contains(term, ` data-keys-off`)
		if keysOff == interactive {
			t.Errorf("host interactive=%v: the terminal's keys are off = %v (%s)", interactive, keysOff, term)
		}
		const note = `Typing here goes straight to ws: from here you can reach anything on that computer.`
		// Said where keys reach the host — and only there: a view-only
		// host's keys are off, so the note would be untrue.
		for _, id := range []string{"term-status", "term-keys"} {
			if tag := tagOf(page, id); strings.Contains(tag, `title="`+note+`"`) != interactive {
				t.Errorf("host interactive=%v: #%s says live keys reach the host = %v: %s", interactive, id, !interactive, tag)
			}
		}
		wantWS := strings.ReplaceAll(ui.MirrorTerminalWSPath("ws", "main"), "&", "&amp;")
		// Home LEAVING this window (ui.HomeLeavingMirrorPath): bare home would
		// be this very window, the session opened last.
		wantBack := strings.ReplaceAll(ui.HomeLeavingMirrorPath(ui.MirrorRef{Host: "ws", Session: "main"}), "&", "&amp;")
		if !strings.Contains(page, `data-ws="`+wantWS+`"`) || !strings.Contains(page, `href="`+wantBack+`" aria-label="Back`) {
			t.Errorf("the page does not point at the mirror socket / back home leaving the window (want %s)", wantBack)
		}
	}
}

// TestAMirroredTerminalAttachesThroughTheMirrorNeverThePod: the same socket
// bridge, read-only by default; mode=rw types through; the principal reaches
// the plugin; the pod's exec is never called.
func TestAMirroredTerminalAttachesThroughTheMirrorNeverThePod(t *testing.T) {
	fm := &fakeMirror{online: true, interactive: true}
	pod := newFakeTerminal()
	s, ts := mirrorServer(t, fm, pod)
	ws := ui.MirrorTerminalWSPath("ws", "main")

	c, _, err := dialTerm(t, s, ts, ws)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := readUntil(t, c, "ready"); m["mode"] != "ro" {
		t.Fatalf("default mode = %q, want ro", m["mode"])
	}
	_ = c.Write(context.Background(), websocket.MessageBinary, []byte("nope"))
	c.Close(websocket.StatusNormalClosure, "")

	c2, _, err := dialTerm(t, s, ts, ws+"&mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := readUntil(t, c2, "ready"); m["mode"] != "rw" {
		t.Fatalf("mode=rw answered %q", m["mode"])
	}
	_ = c2.Write(context.Background(), websocket.MessageBinary, []byte("ls\r"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, typed := fm.snapshot(); typed == "ls\r" {
			break
		}
		if time.Now().After(deadline) {
			_, typed := fm.snapshot()
			t.Fatalf("interactive input did not reach the mirror; it has %q", typed)
		}
		time.Sleep(10 * time.Millisecond)
	}
	c2.Close(websocket.StatusNormalClosure, "")

	calls, _ := fm.snapshot()
	if len(calls) != 2 || calls[0] != (mirrorCall{1, "ws", "main", true}) || calls[1] != (mirrorCall{1, "ws", "main", false}) {
		t.Fatalf("mirror attach calls = %+v, want [ro, rw] for user 1 ws/main", calls)
	}
	if podCalls, _, _, _, _ := pod.snapshot(); len(podCalls) != 0 {
		t.Fatalf("a MIRRORED terminal reached the pod's exec: %+v", podCalls)
	}
}

// TestAnOfflineHostAnswersItsOwnReason: the plugin's refusal reaches the browser
// verbatim, not wrapped as a generic terminal error.
func TestAnOfflineHostAnswersItsOwnReason(t *testing.T) {
	fm := &fakeMirror{online: false, refuse: fmt.Errorf("%w (host %q)", mirror.ErrHostOffline, "ws")}
	s, ts := mirrorServer(t, fm, newFakeTerminal())
	c, _, err := dialTerm(t, s, ts, ui.MirrorTerminalWSPath("ws", "main"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("no error frame: %v", err)
		}
		if typ != websocket.MessageText {
			continue
		}
		var m map[string]string
		_ = json.Unmarshal(data, &m)
		if m["type"] != "error" {
			continue
		}
		// Plain words on the line; the plugin's own text is the ⓘ's detail.
		if m["message"] != mirror.PlainWords(fm.refuse, "ws") || m["detail"] != fm.refuse.Error() {
			t.Fatalf("the browser was told %q / %q, want %q with the plugin's own %q as the detail", m["message"], m["detail"],
				mirror.PlainWords(fm.refuse, "ws"), fm.refuse.Error())
		}
		return
	}
}

// TestAnotherUsersHostIsNotFound: the same requests as a principal that does
// not own the host get 404 — page and socket — and the plugin is never asked to
// attach. User 1 is the control.
func TestAnotherUsersHostIsNotFound(t *testing.T) {
	fm := &fakeMirror{online: true, interactive: true}
	s, _ := mirrorServer(t, fm, newFakeTerminal())
	for _, path := range []string{mainPage, ui.MirrorTerminalWSPath("ws", "main")} {
		for _, user := range []int64{2, 1} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: user, Role: authz.RoleMember, Via: authz.ViaSession}))
			rec := httptest.NewRecorder()
			if strings.Contains(path, "/ws") {
				s.handleMirrorTerminalWS(rec, req)
			} else {
				s.handleMirrorTerminalPage(rec, req)
			}
			if user == 2 && rec.Code != http.StatusNotFound {
				t.Errorf("user 2 %s = %d, want 404", path, rec.Code)
			}
			if user == 1 && rec.Code == http.StatusNotFound {
				t.Errorf("control: user 1 %s = 404", path)
			}
		}
	}
	if calls, _ := fm.snapshot(); len(calls) != 0 {
		t.Fatalf("the plugin was asked to attach for a non-owner: %+v", calls)
	}
}

// TestAMirroredSessionNamedChiefIsNotTheChief: a host listing a tmux session
// called "chief" changes nothing about the chief — mirrored sessions are not
// agents, so no agent lookup can see one.
func TestAMirroredSessionNamedChiefIsNotTheChief(t *testing.T) {
	fm := &fakeMirror{online: true}
	s, ts := mirrorServer(t, fm, newFakeTerminal())
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
	if hs := fm.Hosts(ctx); len(hs) != 1 || hs[0].Sessions[0] != "chief" {
		t.Fatalf("fixture: the host does not list a session named chief: %+v", hs)
	}
	if a, err := s.chiefAgent(ctx); !errors.Is(err, ErrNoChief) {
		t.Fatalf("chiefAgent found %+v (%v); a mirrored tmux session named chief must not be the chief", a, err)
	}
	if resp, _ := mirrorGet(t, s, ts, "/agents/chief"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("/agents/chief = %d; a mirrored session must not resolve as an agent", resp.StatusCode)
	}
}

// ScrollWindow records "<user> <host>/<session>/<window> <lines>".
func (f *fakeMirror) ScrollWindow(ctx context.Context, host, session, window string, lines int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scrolls = append(f.scrolls, fmt.Sprintf("%d %s/%s/%s %d", f.user(ctx), host, session, window, lines))
	if f.user(ctx) != 1 {
		return mirror.ErrHostOffline
	}
	return f.scrollErr
}
