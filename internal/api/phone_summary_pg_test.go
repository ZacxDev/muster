package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/githubapp"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plainscan"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/prroute"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// THE PHONE'S SUMMARY (phone_summary.go) over the real stores, a really paired
// phone and the browser listener. Every name, question and number is invented.

// phoneRig is an action rig (a phone paired with a step-up key, a signed-in
// owner) whose owner has a chief, mirrored sessions and dispatched agents.
type phoneRig struct {
	*actionRig
	mirror *digestMirror
	prs    *fakeFleetPRs
	eps    *sessionstate.PG
	focus  *focus.PGStore
	plug   *plugins.PGStore
	store  *agents.PGStore
	gw     *markerGateway
	chief  agents.Agent
	n      int
	// clock is read by goroutines the server starts too: only advance moves it,
	// and only the test reads it bare.
	clock   time.Time
	clockMu sync.Mutex
}

func newPhoneRig(t *testing.T) *phoneRig {
	t.Helper()
	p := &phoneRig{gw: &markerGateway{mode: runtimeAccepts}, prs: &fakeFleetPRs{states: map[string]githubapp.PRState{}},
		mirror: &digestMirror{routeMirror: &routeMirror{interactive: true, statusReport: true}, own: map[int64][]mirror.Window{}}}
	appOwners := map[int64]bool{}
	p.actionRig = newActionRig(t, func(ext *Extensions, pool *pgxpool.Pool) {
		p.eps, p.focus, p.plug, p.store = sessionstate.NewPG(pool), focus.NewPG(pool), plugins.NewPG(pool), agents.NewPG(pool)
		p.gw.pool = pool
		ext.Agents, ext.Gateway, ext.Mirror, ext.Focus, ext.Plugins = p.store, p.gw, p.mirror, p.focus, p.plug
		ext.Episodes, ext.SendQueue = p.eps, sendqueue.NewPG(pool)
		ext.PRSessions, ext.FleetPRStates, ext.FleetDigest = p.plug, p.prs, true
		ext.GitHubApp, ext.GitHubAppTeams = stubGitHubApp{}, appOwners
	})
	appOwners[p.uid] = true
	p.clock = time.Now()
	p.s.now = func() time.Time { p.clockMu.Lock(); defer p.clockMu.Unlock(); return p.clock }
	t.Cleanup(func() { p.wipe(p.uid) })
	p.chief = p.agent(t, p.uid, "chief", agents.StatusRunning)
	return p
}

func (p *phoneRig) wipe(uid int64) {
	sys := authz.System(context.Background())
	for _, q := range []string{`DELETE FROM session_prs WHERE owner_id = $1`, `DELETE FROM send_queue WHERE owner_id = $1`,
		`DELETE FROM session_episodes WHERE owner_id = $1`, `DELETE FROM session_focus WHERE owner_id = $1`,
		`DELETE FROM attention_asks WHERE owner_id = $1`, `DELETE FROM agents WHERE owner_id = $1`} {
		_, _ = p.pool.Exec(sys, q, uid)
	}
}

// agent is one of uid's dispatched agents.
func (p *phoneRig) agent(t *testing.T, uid int64, display, status string) agents.Agent {
	t.Helper()
	p.n++
	name := "ph" + strconv.Itoa(p.n) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	a, err := p.store.Create(asUser(uid), agents.Agent{Name: name, Namespace: "devpod-" + name, DisplayName: display, Status: status, HooksToken: "tok-" + name})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// session is one of uid's mirrored Claude Code windows in status, called name
// ("" for one nobody named).
func (p *phoneRig) session(t *testing.T, uid int64, name, status string) string {
	t.Helper()
	p.n++
	sid := "5e55a1d0-0000-4000-8000-0000000f" + strconv.Itoa(1000+p.n)
	p.mirror.mu.Lock()
	n := len(p.mirror.own[uid])
	p.mirror.own[uid] = append(p.mirror.own[uid], mirror.Window{Session: "work", ID: "@" + strconv.Itoa(10+n), Index: n + 1,
		Claude: true, ClaudeSession: sid, Status: status, StatusSince: 1700000000000})
	p.mirror.mu.Unlock()
	if name != "" {
		if _, err := p.focus.SetManualName(asUser(uid), focus.MirrorSubject(sid), name); err != nil {
			t.Fatal(err)
		}
	}
	return sid
}

// stop opens an episode for uid's session sid.
func (p *phoneRig) stop(t *testing.T, uid int64, sid, state string, waiting bool) sessionstate.Episode {
	t.Helper()
	ep, ok, err := p.eps.Open(asUser(uid), sessionstate.Episode{Kind: sessionstate.KindMirror, Key: sid, State: state, Waiting: waiting, Asked: true,
		Host: "bench-" + strconv.FormatInt(uid, 10), TmuxSession: "work", Window: "@10", StreakKey: "since:1700000000000"})
	if err != nil || !ok {
		t.Fatalf("open %s: %v %v", sid, ok, err)
	}
	return ep
}

// merged records sid's pull request and GitHub saying it is merged.
func (p *phoneRig) merged(t *testing.T, uid int64, sid string, n int64) {
	t.Helper()
	if _, err := p.plug.RecordPRSession(asUser(uid), sid, "", prroute.Signal{Kind: prroute.KindPRCreate, Repo: "acme/shop", PR: n}); err != nil {
		t.Fatal(err)
	}
	p.prs.mu.Lock()
	p.prs.states["acme/shop#"+strconv.FormatInt(n, 10)] = githubapp.PRState{State: "closed", Merged: true, HeadSHA: "0123456789abcdef"}
	p.prs.mu.Unlock()
}

// asks files an ask of agent a's.
func (p *phoneRig) asks(t *testing.T, uid int64, a agents.Agent, n attention.New) attention.Ask {
	t.Helper()
	n.Asker = attention.Asker{AgentID: a.ID, Label: a.Name}
	ask, err := p.attn.Create(asUser(uid), n)
	if err != nil {
		t.Fatal(err)
	}
	return ask
}

// later moves the clock past one computation's reuse.
func (p *phoneRig) later() { p.advance(phoneSummaryReuse + time.Second) }

func (p *phoneRig) advance(d time.Duration) {
	p.clockMu.Lock()
	defer p.clockMu.Unlock()
	p.clock = p.clock.Add(d)
}

// read is the phone's GET, on a fresh computation.
func (p *phoneRig) read(t *testing.T, tok string) (phoneState, *httptest.ResponseRecorder) {
	t.Helper()
	p.later()
	w := p.call(p.edge, "GET", deviceStatePath, tok, "")
	var st phoneState
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
		t.Fatalf("the summary: %d %s", w.Code, w.Body.String())
	}
	return st, w
}

func countWord(v *int) string {
	if v == nil {
		return "null"
	}
	return strconv.Itoa(*v)
}

func (c phoneCounts) String() string {
	return countWord(c.NeedsYou) + "/" + countWord(c.Working) + "/" + countWord(c.Finished) + "/" + countWord(c.Quiet)
}

func agentNames(st phoneState) []string {
	var out []string
	for _, a := range st.Agents {
		out = append(out, a.State+":"+a.Name)
	}
	return out
}

// TestThePhoneReadsItsOwnersSummaryAndNoOneElses: the whole response over a
// fleet with one session in each state and a question; nothing of another
// owner's, though they have the same things; and the credential that read it
// opens no page of the web app.
func TestThePhoneReadsItsOwnersSummaryAndNoOneElses(t *testing.T) {
	p := newPhoneRig(t)
	shop := p.agent(t, p.uid, "Shop redesign", agents.StatusRunning)
	p.agent(t, p.uid, "Old importer", agents.StatusStopped)
	ask := p.asks(t, p.uid, shop, attention.New{Question: "Which header should the new page use?", Options: []string{"Compact", "With photo"}})
	p.session(t, p.uid, "Search speed-up", mirror.StatusBusy)
	stalled := p.session(t, p.uid, "Docs pass", mirror.StatusIdle)
	p.stop(t, p.uid, stalled, sessionstate.StateStalled, false)
	done := p.session(t, p.uid, "Login fix", mirror.StatusIdle)
	p.stop(t, p.uid, done, sessionstate.StateStalled, false)
	p.merged(t, p.uid, done, 41)
	blocked := p.session(t, p.uid, "Billing move", mirror.StatusIdle)
	ep := p.stop(t, p.uid, blocked, sessionstate.StateNeedsYou, false)
	sess, err := p.store.LatestOrCreateSession(asUser(p.uid), p.chief.ID, p.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.store.AddChatMessage(asUser(p.uid), agents.ChatMessage{AgentID: p.chief.ID, SessionID: sess.ID, Role: "assistant", Content: "CHATCANARY done"}); err != nil {
		t.Fatal(err)
	}

	// Another person with the same things, each named so it would show.
	var other int64
	if err := p.pool.QueryRow(authz.System(context.Background()), `INSERT INTO users (role, display_name) VALUES ('member', 'someone else') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.wipe(other)
		_, _ = p.pool.Exec(authz.System(context.Background()), `DELETE FROM users WHERE id = $1`, other)
	})
	theirs := p.agent(t, other, "OTHERCANARY agent", agents.StatusRunning)
	p.asks(t, other, theirs, attention.New{Question: "OTHERCANARY question?", Options: []string{"a"}})
	p.stop(t, other, p.session(t, other, "OTHERCANARY session", mirror.StatusIdle), sessionstate.StateNeedsYou, false)

	// Theirs, computed at the same moment: one person's computation is never
	// served to another.
	st, w := p.read(t, p.tok)
	theirCtx := authz.WithPrincipal(context.Background(), p.s.principalFor(context.Background(), other, authz.ViaDevice))
	if b, _ := json.Marshal(p.s.phoneSnapshotFor(theirCtx).view(devices.Device{SummaryDetail: devices.SummaryNames})); !strings.Contains(string(b), "OTHERCANARY question?") ||
		strings.Contains(string(b), "Shop redesign") {
		t.Errorf("the other person's own summary: %s", b)
	}
	raw := w.Body.String()
	for _, canary := range []string{"OTHERCANARY", "CHATCANARY"} {
		if strings.Contains(raw, canary) {
			t.Errorf("the summary carries %s:\n%s", canary, raw)
		}
	}
	if w.Header().Get("Cache-Control") != "no-store" || st.V != 1 || st.Detail != "summary" || st.Partial {
		t.Errorf("envelope: %q v=%d detail=%q partial=%v", w.Header().Get("Cache-Control"), st.V, st.Detail, st.Partial)
	}
	// needs_you is the badge's: the ask, the stop that asks, and the two
	// stalled sessions (open items of the Asks page too).
	if got := st.Counts.String(); got != "4/1/1/2" {
		t.Errorf("needs_you/working/finished/quiet = %s, want 4/1/1/2\n%s", got, raw)
	}
	want := []string{"working:Search speed-up", "quiet:Docs pass", "quiet:Old importer", "finished:Login fix"}
	if got := agentNames(st); !slices.Equal(got, want) {
		t.Errorf("agents %q, want %q", got, want)
	}
	if len(st.Decisions) != 2 {
		t.Fatalf("decisions: %+v", st.Decisions)
	}
	byID := map[string]phoneDecision{}
	for _, d := range st.Decisions {
		byID[d.ID] = d
	}
	id := strconv.FormatInt(ask.ID, 10)
	d := byID["ask:"+id]
	if d.Who != "Shop redesign" || d.Line != "Which header should the new page use?" || d.Path != "/asks/asks/"+id || d.Since == nil ||
		d.Answer == nil || d.Answer.Ask != ask.ID || !slices.Equal(d.Answer.Options, []string{"Compact", "With photo"}) {
		t.Errorf("the ask: %+v (answer %+v)", d, d.Answer)
	}
	d = byID["episode-"+strconv.FormatInt(ep.ID, 10)]
	if d.Who != "Billing move" || d.Line != "Waiting for you in the session" || d.Answer != nil {
		t.Errorf("the stop that asks: %+v", d)
	}
	if st.Chief == nil || countWord(st.Chief.Unread) != "1" || st.Chief.Path != "/agents/"+p.chief.Name+"?session="+strconv.FormatInt(sess.ID, 10) {
		t.Errorf("chief: %+v", st.Chief)
	}
	// Plain words, and paths the app's link check takes.
	for _, s := range append(agentNames(st), byID["ask:"+id].Who, d.Who, d.Line) {
		if strings.Contains(s, "bench-") || plainscan.Address.MatchString(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(s, "working:"), "quiet:"), "finished:")) {
			t.Errorf("%q names a machine or an address", s)
		}
	}
	appPath := regexp.MustCompile(`^/[A-Za-z0-9\-._~!$&'()*+,;=:@%/?#]*$`)
	paths := []string{st.Chief.Path}
	for _, a := range st.Agents {
		paths = append(paths, a.Path)
	}
	for _, d := range st.Decisions {
		paths = append(paths, d.Path)
	}
	for _, path := range paths {
		if !appPath.MatchString(path) || strings.HasPrefix(path, "//") {
			t.Errorf("path %q is not one the app opens", path)
		}
	}

	// The same credential on the web's own pages.
	for _, path := range []string{"/asks", ui.FleetDigestPath, "/agents/" + p.chief.Name, "/account"} {
		if w := p.call(p.edge, "GET", path, p.tok, ""); w.Code == http.StatusOK || strings.Contains(w.Body.String(), "Shop redesign") {
			t.Errorf("GET %s with the device credential: %d", path, w.Code)
		}
	}
	// And no credential, or a browser's session, on the summary.
	at, rt := p.login()
	if w := p.call(p.edge, "GET", deviceStatePath, "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no credential: %d", w.Code)
	}
	if w := do(p.edge, "GET", deviceStatePath, nil, withCookies(at, rt)); w.Code != http.StatusUnauthorized {
		t.Errorf("a session cookie: %d", w.Code)
	}
}

// badge is the number the web app's Asks badge draws for the owner.
func (p *phoneRig) badge(t *testing.T, at, rt string) string {
	t.Helper()
	w := do(p.edge, "GET", ui.AttentionBadgePath, nil, withCookies(at, rt), asXHR)
	if m := regexp.MustCompile(`data-count="(\d+)"`).FindStringSubmatch(w.Body.String()); w.Code == http.StatusOK && m != nil {
		return m[1]
	}
	if w.Code == http.StatusOK {
		return "0"
	}
	t.Fatalf("the badge: %d %s", w.Code, w.Body.String())
	return ""
}

// TestNeedsYouIsTheWebBadgeInEveryState: after each change the summary's count
// is the badge's, and both are the literal.
func TestNeedsYouIsTheWebBadgeInEveryState(t *testing.T) {
	p := newPhoneRig(t)
	at, rt := p.login()
	check := func(what, want string) {
		t.Helper()
		st, _ := p.read(t, p.tok)
		if badge := p.badge(t, at, rt); countWord(st.Counts.NeedsYou) != want || badge != want {
			t.Errorf("%s: the summary says %s, the badge %s, want %s", what, countWord(st.Counts.NeedsYou), badge, want)
		}
	}
	check("nothing", "0")
	a := p.agent(t, p.uid, "Importer", agents.StatusRunning)
	ask := p.asks(t, p.uid, a, attention.New{Question: "Ship it?"})
	check("a question", "1")
	sid := p.session(t, p.uid, "Docs pass", mirror.StatusIdle)
	ep := p.stop(t, p.uid, sid, sessionstate.StateStalled, false)
	check("and a stalled session", "2")
	p.stop(t, p.uid, p.session(t, p.uid, "Prompted", mirror.StatusWaiting), sessionstate.StateNeedsYou, true)
	check("and a session at a prompt", "3")
	quiet := p.stop(t, p.uid, p.session(t, p.uid, "Judged", mirror.StatusIdle), sessionstate.StateStalled, false)
	if err := p.eps.SetClassification(asUser(p.uid), quiet.ID, quiet.StreakKey, sessionstate.Classification{Label: "neither"}, false); err != nil {
		t.Fatal(err)
	}
	check("and a stalled session judged as asking nothing", "3")
	blockAgent(p.s, a.ID)
	check("and its agent at a permission prompt too: the ask is its card", "3")
	b := p.agent(t, p.uid, "Exporter", agents.StatusRunning)
	blockAgent(p.s, b.ID)
	check("and an agent at a permission prompt", "4")
	if _, err := p.attn.Create(asUser(p.uid), attention.New{Asker: attention.Asker{AgentID: a.ID, Label: a.Name}, Question: "For the chief?", ToChief: true}); err != nil {
		t.Fatal(err)
	}
	check("a question put to the chief is not the owner's", "4")
	if _, err := p.pool.Exec(authz.System(context.Background()), `DELETE FROM session_episodes WHERE id = $1`, ep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.attn.Answer(asUser(p.uid), ask.ID, "yes"); err != nil {
		t.Fatal(err)
	}
	check("the stop over and the question answered (its agent still at its prompt)", "3")
}

// TestNumbersOnlyIsTheWebPagesToSet: the page's switch takes the names out of
// the response and leaves the numbers; the device credential cannot reach the
// switch, nor another person's phone.
func TestNumbersOnlyIsTheWebPagesToSet(t *testing.T) {
	p := newPhoneRig(t)
	a := p.agent(t, p.uid, "NAMECANARY", agents.StatusRunning)
	p.asks(t, p.uid, a, attention.New{Question: "LINECANARY?", Options: []string{"yes"}, Why: &attention.AskWhy{Text: "WHYCANARY."}})
	p.session(t, p.uid, "NAMECANARY two", mirror.StatusBusy)
	at, rt := p.login()
	path := "/account/devices/" + strconv.FormatInt(p.dev, 10) + "/summary"
	set := func(detail string) int {
		return do(p.edge, "POST", path, url.Values{"detail": {detail}}, withCookies(at, rt)).Code
	}
	if st, w := p.read(t, p.tok); st.Detail != "summary" || !strings.Contains(w.Body.String(), "NAMECANARY") || !strings.Contains(w.Body.String(), "LINECANARY") ||
		!strings.Contains(w.Body.String(), "WHYCANARY") {
		t.Fatalf("control: the default shows names: %s", w.Body.String())
	}
	if page := do(p.edge, "GET", "/account", nil, withCookies(at, rt)).Body.String(); !strings.Contains(page, `data-testid="device-summary" data-state="summary"`) ||
		!strings.Contains(page, "Show numbers only") {
		t.Error("Account → Devices does not offer numbers only")
	}
	if c := set("numbers"); c != http.StatusSeeOther {
		t.Fatalf("numbers only: %d", c)
	}
	numbersOnly := func(when string) {
		t.Helper()
		st, w := p.read(t, p.tok)
		if st.Detail != "numbers" || strings.Contains(w.Body.String(), "CANARY") ||
			!strings.Contains(w.Body.String(), `"decisions":[]`) || !strings.Contains(w.Body.String(), `"agents":[]`) {
			t.Errorf("%s: %s", when, w.Body.String())
		}
		if st.Links.Settings != "/account#devices" || st.Links.NeedsYou != "/asks" {
			t.Errorf("%s: the links went too: %+v", when, st.Links)
		}
		if st.Counts.String() != "1/1/0/0" || st.Chief == nil || countWord(st.Chief.Unread) != "0" {
			t.Errorf("%s: the numbers went too: %s %+v", when, st.Counts, st.Chief)
		}
	}
	numbersOnly("set on the page")
	if page := do(p.edge, "GET", "/account", nil, withCookies(at, rt)).Body.String(); !strings.Contains(page, "Pairing the phone again sets this back.") {
		t.Error("the page does not say that pairing again resets it")
	}

	// The device credential, in every way it can be sent there.
	form := "detail=summary"
	for name, r := range map[string]*http.Request{
		"as a form":  httptest.NewRequest("POST", path, strings.NewReader(form)),
		"as a query": httptest.NewRequest("POST", path+"?"+form, nil),
	} {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Authorization", "Bearer "+p.tok)
		w := httptest.NewRecorder()
		p.edge.ServeHTTP(w, r)
		if w.Code < 400 {
			t.Errorf("the credential raised its own detail %s: %d", name, w.Code)
		}
	}
	// And under the route tier: the store refuses the device's own principal.
	dctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: p.uid, Role: authz.RoleMember, Via: authz.ViaDevice})
	if _, err := p.s.ext.Devices.SetSummaryDetail(dctx, p.dev, devices.SummaryNames); !errors.Is(err, devices.ErrInvalid) {
		t.Errorf("the store under the device's principal: %v", err)
	}
	numbersOnly("after the credential tried")

	if c := set("everything"); c != http.StatusBadRequest {
		t.Errorf("an unknown detail: %d", c)
	}
	numbersOnly("after an unknown detail")
	other := newActionRig(t)
	oat, ort := other.login()
	if w := do(other.edge, "POST", path, url.Values{"detail": {"summary"}}, withCookies(oat, ort)); w.Code != http.StatusNotFound {
		t.Errorf("another person's page on this phone: %d", w.Code)
	}
	numbersOnly("after another person tried")
	if c := set("summary"); c != http.StatusSeeOther {
		t.Fatalf("names again: %d", c)
	}
	if st, w := p.read(t, p.tok); st.Detail != "summary" || !strings.Contains(w.Body.String(), "LINECANARY") {
		t.Errorf("names turned back on: %s", w.Body.String())
	}
}

// unreadableAsks, unreadableStops: a store whose list read fails.
type unreadableAsks struct{ attention.Store }

func (unreadableAsks) Open(context.Context) ([]attention.Ask, error) {
	return nil, errors.New("the database went away")
}

type unreadableStops struct{ sessionstate.Store }

func (unreadableStops) OpenEpisodes(context.Context) ([]sessionstate.Episode, error) {
	return nil, errors.New("the database went away")
}

// TestWhatCouldNotBeReadIsNullAndNeverZero: each source off is null and not
// partial; each source failing is null and partial. The controls are the same
// fleet read whole, before and after.
func TestWhatCouldNotBeReadIsNullAndNeverZero(t *testing.T) {
	p := newPhoneRig(t)
	a := p.agent(t, p.uid, "Importer", agents.StatusRunning)
	p.asks(t, p.uid, a, attention.New{Question: "Ship it?"})
	p.session(t, p.uid, "Search speed-up", mirror.StatusBusy)
	done := p.session(t, p.uid, "Login fix", mirror.StatusIdle)
	p.stop(t, p.uid, done, sessionstate.StateStalled, false)
	p.merged(t, p.uid, done, 7)
	whole := p.s.ext
	for _, c := range []struct {
		name    string
		change  func(*Extensions)
		counts  string
		partial bool
	}{
		{"everything on", func(*Extensions) {}, "2/1/1/0", false},
		{"no questions on this server", func(e *Extensions) { e.Attention = nil }, "null/2/1/0", false},
		{"no session state on this server", func(e *Extensions) { e.Episodes = nil }, "1/null/null/null", false},
		{"no digest on this server", func(e *Extensions) { e.FleetDigest = false }, "2/1/null/1", false},
		{"no GitHub for this owner", func(e *Extensions) { e.GitHubApp = nil }, "2/1/null/1", false},
		{"the questions cannot be read", func(e *Extensions) { e.Attention = unreadableAsks{e.Attention} }, "null/2/1/0", true},
		{"the stops cannot be read", func(e *Extensions) { e.Episodes = unreadableStops{e.Episodes} }, "null/null/null/null", true},
		{"the stops cannot be read, and there are no questions", func(e *Extensions) { e.Attention, e.Episodes = nil, unreadableStops{e.Episodes} }, "null/null/null/null", true},
		{"everything on again", func(*Extensions) {}, "2/1/1/0", false},
	} {
		p.s.ext = whole
		c.change(&p.s.ext)
		st, w := p.read(t, p.tok)
		if st.Counts.String() != c.counts || st.Partial != c.partial {
			t.Errorf("%s: %s partial=%v, want %s partial=%v\n%s", c.name, st.Counts, st.Partial, c.counts, c.partial, w.Body.String())
		}
	}
	p.s.ext = whole
	// No chief is null, and it is not a failure.
	if _, err := p.pool.Exec(authz.System(context.Background()), `DELETE FROM agents WHERE id = $1`, p.chief.ID); err != nil {
		t.Fatal(err)
	}
	if st, w := p.read(t, p.tok); st.Chief != nil || st.Partial || !strings.Contains(w.Body.String(), `"chief":null`) {
		t.Errorf("no chief: %s", w.Body.String())
	}
}

// TestOptionsAreOfferedOnlyWhereTheyAreSafeToAnswerBlind: the phone is given an
// ask's options only when the line it shows is the whole question and nothing
// else on the ask's card is missing from it.
func TestOptionsAreOfferedOnlyWhereTheyAreSafeToAnswerBlind(t *testing.T) {
	p := newPhoneRig(t)
	long := strings.Repeat("word ", 40) + "?"
	for _, c := range []struct {
		name  string
		ask   attention.New
		line  string
		offer bool
	}{
		{"a short question with short options", attention.New{Question: "Compact or wide?", Options: []string{"Compact", "Wide"}}, "Compact or wide?", true},
		{"four options", attention.New{Question: "Which?", Options: []string{"a", "b", "c", "d"}}, "Which?", true},
		{"an option of 40", attention.New{Question: "Which of two?", Options: []string{strings.Repeat("x", 40), "b"}}, "Which of two?", true},
		{"five options", attention.New{Question: "Which of five?", Options: []string{"a", "b", "c", "d", "e"}}, "Which of five?", false},
		{"an option of 41", attention.New{Question: "Which one?", Options: []string{strings.Repeat("x", 41), "b"}}, "Which one?", false},
		{"no options", attention.New{Question: "What now?"}, "What now?", false},
		{"several to pick", attention.New{Question: "Which ones?", Options: []string{"a", "b"}, Multi: true}, "Which ones?", false},
		{"more than the line says", attention.New{Question: "Delete it?\nIt is the only copy.", Options: []string{"Yes", "No"}}, "Delete it?", false},
		{"longer than the line", attention.New{Question: long, Options: []string{"Yes", "No"}}, push.CutClusters(strings.TrimSpace(long), 140), false},
		{"markup the line does not show", attention.New{Question: "Run `rm -r build` now?", Options: []string{"Yes", "No"}}, "Run rm -r build now?", true},
		{"a link whose address the line loses", attention.New{Question: "Merge [this](https://example.com/7)?", Options: []string{"Yes", "No"}}, "Merge this?", false},
		{"the asker's reason", attention.New{Question: "Go on?", Options: []string{"Yes", "No"}, Why: &attention.AskWhy{Text: "It will email every customer."}}, "Go on?", true},
		{"a reason too long to show whole", attention.New{Question: "Go ahead?", Options: []string{"Yes", "No"}, Why: &attention.AskWhy{Text: strings.Repeat("a reason ", 40)}}, "Go ahead?", false},
		{"what the session said last", attention.New{Question: "Proceed?", Options: []string{"Yes", "No"}, Why: &attention.AskWhy{Focus: "Clean up", Last: "I will drop the customers table next."}}, "Proceed?", false},
		{"an owner card", attention.New{Question: "Start it?", Options: []string{"Yes", "No"}, OwnerCard: true}, "Start it?", false},
	} {
		a := p.agent(t, p.uid, "Asker", agents.StatusRunning)
		ask := p.asks(t, p.uid, a, c.ask)
		st, _ := p.read(t, p.tok)
		i := slices.IndexFunc(st.Decisions, func(d phoneDecision) bool { return d.ID == "ask:"+strconv.FormatInt(ask.ID, 10) })
		if i < 0 {
			t.Fatalf("%s: not listed: %+v", c.name, st.Decisions)
		}
		d := st.Decisions[i]
		if d.Line != c.line || (d.Answer != nil) != c.offer {
			t.Errorf("%s: line %q answer %+v, want %q offered %v", c.name, d.Line, d.Answer, c.line, c.offer)
		}
		// With an answer goes everything the card says about why.
		if d.Answer != nil && c.ask.Why != nil && d.Context != c.ask.Why.Text {
			t.Errorf("%s: offered with context %q, want %q", c.name, d.Context, c.ask.Why.Text)
		}
		if strings.Contains(d.Context, "customers table") || strings.Contains(d.Context, "Clean up") {
			t.Errorf("%s: a chat's words, or half of the why, reached the phone: %q", c.name, d.Context)
		}
		if d.Answer != nil && !slices.Equal(d.Answer.Options, c.ask.Options) {
			t.Errorf("%s: options %q", c.name, d.Answer.Options)
		}
		if _, err := p.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE id = $1`, ask.ID); err != nil {
			t.Fatal(err)
		}
	}

	// A question muster asks for itself, and a secret in a question.
	sys := p.askFor(t, p.uid, "Muster asks?")
	st, _ := p.read(t, p.tok)
	if len(st.Decisions) != 1 || st.Decisions[0].ID != "ask:"+strconv.FormatInt(sys, 10) || st.Decisions[0].Answer != nil {
		t.Errorf("muster's own ask: %+v", st.Decisions)
	}
	if _, err := p.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE id = $1`, sys); err != nil {
		t.Fatal(err)
	}
	secret := "ghp_" + strings.Repeat("aB3dE6gH9", 4)
	p.asks(t, p.uid, p.agent(t, p.uid, "Asker", agents.StatusRunning), attention.New{Question: "Use " + secret + " ?", Options: []string{"Yes"}})
	if st, w := p.read(t, p.tok); strings.Contains(w.Body.String(), secret) || len(st.Decisions) != 1 || st.Decisions[0].Answer != nil {
		t.Errorf("a secret in a question: %s", w.Body.String())
	}

	// A phone that cannot sign is offered no answer to anything.
	if _, err := p.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE owner_id = $1`, p.uid); err != nil {
		t.Fatal(err)
	}
	p.asks(t, p.uid, p.agent(t, p.uid, "Asker", agents.StatusRunning), attention.New{Question: "Compact?", Options: []string{"Yes", "No"}})
	at, rt := p.login()
	readOnly, _ := p.pair(at, rt, "no key")
	if st, _ := p.read(t, p.tok); len(st.Decisions) != 1 || st.Decisions[0].Answer == nil {
		t.Fatalf("control: the keyed phone: %+v", st.Decisions)
	}
	if st, _ := p.read(t, readOnly); len(st.Decisions) != 1 || st.Decisions[0].Answer != nil {
		t.Errorf("a phone with no step-up key: %+v", st.Decisions)
	}
}

// TestTheETagIsTheContents: two computations of an unchanged summary have one
// ETag and different as_of, a conditional read is a 304 with no body, and a
// change ends it.
func TestTheETagIsTheContents(t *testing.T) {
	p := newPhoneRig(t)
	a := p.agent(t, p.uid, "Importer", agents.StatusRunning)
	p.asks(t, p.uid, a, attention.New{Question: "Ship it?"})
	p.session(t, p.uid, "Search speed-up", mirror.StatusBusy)
	p.stop(t, p.uid, p.session(t, p.uid, "Docs pass", mirror.StatusIdle), sessionstate.StateStalled, false)
	one, w1 := p.read(t, p.tok)
	two, w2 := p.read(t, p.tok)
	etag := w1.Header().Get("ETag")
	if etag == "" || w2.Header().Get("ETag") != etag || one.AsOf == two.AsOf {
		t.Fatalf("ETag %q then %q, as_of %s then %s", etag, w2.Header().Get("ETag"), one.AsOf, two.AsOf)
	}
	conditional := func() *httptest.ResponseRecorder {
		p.later()
		r := httptest.NewRequest("GET", deviceStatePath, nil)
		r.Header.Set("Authorization", "Bearer "+p.tok)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		p.edge.ServeHTTP(w, r)
		return w
	}
	if w := conditional(); w.Code != http.StatusNotModified || w.Body.Len() != 0 || w.Header().Get("ETag") != etag || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("unchanged: %d %q", w.Code, w.Body.String())
	}
	if _, err := p.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET why = '{"text":"Because."}' WHERE owner_id = $1`, p.uid); err != nil {
		t.Fatal(err)
	}
	if w := conditional(); w.Code != http.StatusOK || w.Header().Get("ETag") == etag || !strings.Contains(w.Body.String(), `"context":"Because."`) {
		t.Errorf("a reason that changed: %d %s", w.Code, w.Body.String())
	}
	p.asks(t, p.uid, a, attention.New{Question: "And then?"})
	if w := conditional(); w.Code != http.StatusOK || w.Header().Get("ETag") == etag {
		t.Errorf("changed: %d %s", w.Code, w.Header().Get("ETag"))
	}
}

// TestOneSummaryCostsTheSameQueriesHoweverManySessions: a computation over 2
// and over 14 sessions of every kind sends the same number of statements, and
// a read inside phoneSummaryReuse sends none for the summary.
func TestOneSummaryCostsTheSameQueriesHoweverManySessions(t *testing.T) {
	p := newPhoneRig(t)
	tr := &countingTracer{}
	cfg := p.pool.Config()
	cfg.ConnConfig.Tracer = tr
	traced, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(traced.Close)
	plug := plugins.NewPG(traced)
	p.s.ext.Agents, p.s.ext.Attention, p.s.ext.Episodes, p.s.ext.Focus = agents.NewPG(traced), attention.NewPG(traced), sessionstate.NewPG(traced), focus.NewPG(traced)
	p.s.ext.Plugins, p.s.ext.PRSessions, p.s.ext.SendQueue = plug, plug, sendqueue.NewPG(traced)
	grow := func(n int) {
		for range n {
			k := int64(100 + p.n)
			a := p.agent(t, p.uid, "Agent "+strconv.FormatInt(k, 10), agents.StatusRunning)
			p.asks(t, p.uid, a, attention.New{Question: "Question " + strconv.FormatInt(k, 10) + "?"})
			p.session(t, p.uid, "Busy "+strconv.FormatInt(k, 10), mirror.StatusBusy)
			p.stop(t, p.uid, p.session(t, p.uid, "Stalled "+strconv.FormatInt(k, 10), mirror.StatusIdle), sessionstate.StateStalled, false)
			done := p.session(t, p.uid, "Done "+strconv.FormatInt(k, 10), mirror.StatusIdle)
			p.stop(t, p.uid, done, sessionstate.StateStalled, false)
			p.merged(t, p.uid, done, k)
			p.stop(t, p.uid, p.session(t, p.uid, "Asks "+strconv.FormatInt(k, 10), mirror.StatusIdle), sessionstate.StateNeedsYou, false)
		}
	}
	ctx := context.WithValue(authz.WithPrincipal(context.Background(), p.s.principalFor(context.Background(), p.uid, authz.ViaDevice)), countedKey{}, true)
	count := func() (int64, phoneSnapshot) {
		tr.n.Store(0)
		snap := p.s.phoneSnapshotFor(ctx)
		return tr.n.Load(), snap
	}
	grow(2)
	p.later()
	few, snap := count()
	if countWord(snap.counts.Finished) != "2" || countWord(snap.counts.Quiet) != "2" || snap.partial {
		t.Fatalf("instrument: %s partial=%v", snap.counts, snap.partial)
	}
	again, _ := count()
	grow(12)
	p.later()
	many, snap := count()
	// Of the 14 closed pull requests the 2 are known and one computation asks
	// GitHub about 4 more; the other 8 sessions are quiet until it is asked.
	if snap.counts.String() != "56/14/6/22" {
		t.Fatalf("instrument: %s", snap.counts)
	}
	t.Logf("one computation: %d queries over 2 of each kind, %d over 14; a second read %d", few, many, again)
	if few == 0 || few != many {
		t.Errorf("%d queries over 2 of each kind, %d over 14: want the same, and not none", few, many)
	}
	if again != 0 {
		t.Errorf("a read right after another made %d queries for the summary, want 0", again)
	}
	// 🔴 AND NO MORE THAN THIS: raise it only for a read worth making at every
	// one of a phone's reads. (18 queries; the rest are each connection's own scope,
	// set as it is taken, and two transactions' begin and commit.)
	if many > 38 {
		t.Errorf("one computation makes %d queries", many)
	}
}

// TestTheLinksOpenWhatTheySay: each link is a page of its own for the signed-in
// owner, not a redirect, and a path the app opens.
func TestTheLinksOpenWhatTheySay(t *testing.T) {
	p := newPhoneRig(t)
	at, rt := p.login()
	st, _ := p.read(t, p.tok)
	if st.Links != (phoneLinks{NeedsYou: "/asks", Working: "/tasks#menu", Finished: "/tasks#menu", Settings: "/account#devices"}) {
		t.Errorf("links: %+v", st.Links)
	}
	marks := map[string]string{st.Links.NeedsYou: "data-asks-open-count", st.Links.Working: `id="sidebar-root"`, st.Links.Settings: `<section id="devices"`}
	for path, mark := range marks {
		page, _, _ := strings.Cut(path, "#")
		w := do(p.edge, "GET", page, nil, withCookies(at, rt))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), mark) {
			t.Errorf("GET %s: %d, with %s: %v", page, w.Code, mark, strings.Contains(w.Body.String(), mark))
		}
	}
	p.s.ext.Attention = nil
	if st, _ := p.read(t, p.tok); st.Links.NeedsYou != "/tasks#menu" {
		t.Errorf("with no questions on this server needs_you opens %q", st.Links.NeedsYou)
	}
}

// TestANoticeAboutAComputerNamesNoComputer: what muster raises about a
// scheduled job, or a window it lost, is listed in fixed words.
func TestANoticeAboutAComputerNamesNoComputer(t *testing.T) {
	p := newPhoneRig(t)
	for _, n := range []struct{ label, text, who, line string }{
		{hostJobLabel("nightly", "HOSTCANARY"), "It failed: dial HOSTCANARY: ERRCANARY", "A scheduled job", "A scheduled job needs a look"},
		{"jobs on HOSTCANARY", "The jobs file on HOSTCANARY could not be read: ERRCANARY", "A scheduled job", "A scheduled job needs a look"},
		{attention.SystemAskerLabel, "An agent window on HOSTCANARY (agents:@4) is still running", "muster", "Something on one of your computers needs a look"},
		{"the Lander", "It landed three changes.", "the Lander", "It landed three changes."},
	} {
		a, err := p.attn.Create(asUser(p.uid), attention.New{Asker: attention.Asker{System: true, Label: n.label}, Question: n.text, Notice: true})
		if err != nil {
			t.Fatal(err)
		}
		st, w := p.read(t, p.tok)
		if strings.Contains(w.Body.String(), "CANARY") || len(st.Decisions) != 1 || st.Decisions[0].Who != n.who || st.Decisions[0].Line != n.line {
			t.Errorf("%s: %s", n.label, w.Body.String())
		}
		if _, err := p.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE id = $1`, a.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// TestTheSummaryDoesNotAgeAnotherReadersPullRequests: the summary keeps a
// closed pull request's answer a day; fleet_list and the digest still ask
// again after their two minutes, and see it reopened.
func TestTheSummaryDoesNotAgeAnotherReadersPullRequests(t *testing.T) {
	p := newPhoneRig(t)
	sid := p.session(t, p.uid, "Login fix", mirror.StatusIdle)
	p.stop(t, p.uid, sid, sessionstate.StateStalled, false)
	p.merged(t, p.uid, sid, 41)
	if st, _ := p.read(t, p.tok); countWord(st.Counts.Finished) != "1" {
		t.Fatalf("control: %s", st.Counts)
	}
	p.prs.mu.Lock()
	p.prs.states["acme/shop#41"] = githubapp.PRState{State: "open"}
	p.prs.mu.Unlock()
	asked := p.prs.count()
	p.advance(3 * time.Minute)
	if st, _ := p.read(t, p.tok); countWord(st.Counts.Finished) != "1" || p.prs.count() != asked {
		t.Errorf("the summary asked GitHub again after 3 minutes: %s", st.Counts)
	}
	fr, err := p.s.readFleet(asUser(p.uid), fleetListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range fr.subjects {
		if sub.key == sid && (len(sub.prs) != 1 || sub.prs[0].State != "open") {
			t.Errorf("fleet_list still has %+v three minutes after it was reopened", sub.prs)
		}
	}
}

// --- the silent signal ----------------------------------------------------------

// handTimer is an afterFunc the test fires.
type handTimer struct {
	d    time.Duration
	f    func()
	dead bool
}

func (h *handTimer) Reset(d time.Duration) bool { h.d = d; return true }
func (h *handTimer) Stop() bool                 { h.dead = true; return true }

// signalRig is a phone rig whose signal timers are the test's.
type signalRig struct {
	*phoneRig
	timers []*handTimer
}

func newSignalRig(t *testing.T) *signalRig {
	t.Helper()
	r := &signalRig{phoneRig: newPhoneRig(t)}
	r.s.setPhoneSignalLook(r.s.phoneSignalLook) // RunPhoneSignals, without its wait
	r.s.phoneSignals.after = func(d time.Duration, f func()) resettableTimer {
		h := &handTimer{d: d, f: f}
		r.timers = append(r.timers, h)
		return h
	}
	return r
}

// register registers the phone's push endpoint with caps.
func (r *signalRig) register(t *testing.T, tok, endpoint string, caps ...string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"endpoint": "https://" + devNtfyHost + "/" + endpoint, "p256dh": "BPk", "auth": "au", "capabilities": caps})
	if w := r.call(r.edge, "PUT", devicePushPath, tok, string(body)); w.Code != http.StatusOK {
		t.Fatalf("register %s: %d %s", endpoint, w.Code, w.Body.String())
	}
}

// due is the one live timer's wait, and fire lets it pass.
func (r *signalRig) due(t *testing.T) time.Duration {
	t.Helper()
	if len(r.timers) != 1 {
		t.Fatalf("%d timers are armed, want 1", len(r.timers))
	}
	return r.timers[0].d
}

func (r *signalRig) fire(t *testing.T) {
	t.Helper()
	h := r.timers[0]
	r.timers = r.timers[1:]
	r.advance(h.d)
	h.f()
}

// signals is the endpoints sent a status push, in order; any other body sent
// after a registration's probe fails the test.
func (r *signalRig) signals(t *testing.T) []string {
	t.Helper()
	r.pusher.mu.Lock()
	defer r.pusher.mu.Unlock()
	var out []string
	for i, b := range r.pusher.bodies {
		switch b {
		case `{"v":2,"type":"status"}`:
			out = append(out, strings.TrimPrefix(r.pusher.sent[i], "https://"+devNtfyHost+"/"))
		case string(devicePushProbe):
		default:
			t.Errorf("a push that is neither the signal nor the probe: %s", b)
		}
	}
	return out
}

// TestAChangeIsSignalledOnceAThirtySecondsAndTheLastOneAlways: the first change
// is signalled after the settle; the ones inside the next 30 seconds are one
// signal at its end, which the last of them is in; an event that changes
// nothing sends nothing; and the phone's reads start nothing.
func TestAChangeIsSignalledOnceAThirtySecondsAndTheLastOneAlways(t *testing.T) {
	r := newSignalRig(t)
	r.register(t, r.tok, "up-one", "status-v1")
	a := r.agent(t, r.uid, "Importer", agents.StatusRunning)
	change := func(q string) {
		ask := r.asks(t, r.uid, a, attention.New{Question: q})
		r.s.attentionChanged(r.uid, attentionAskKey(ask.ID))
	}
	change("one?")
	change("two?")
	if d := r.due(t); d != time.Second {
		t.Errorf("the first change waits %s, want 1s", d)
	}
	r.fire(t)
	if got := r.signals(t); !slices.Equal(got, []string{"up-one"}) {
		t.Fatalf("after the first look: %q", got)
	}
	// A burst, spread over the window.
	change("three?")
	if d := r.due(t); d != 30*time.Second {
		t.Errorf("the next look is in %s, want 30s", d)
	}
	r.advance(10 * time.Second)
	r.timers[0].d -= 10 * time.Second
	change("four?")
	r.advance(19 * time.Second)
	r.timers[0].d -= 19 * time.Second
	change("the last?")
	if got := r.signals(t); len(got) != 1 {
		t.Errorf("signalled inside the 30 seconds: %q", got)
	}
	r.fire(t)
	if got := r.signals(t); len(got) != 2 {
		t.Fatalf("after the burst: %q, want one more", got)
	}
	// What the phone was told of holds the last change: nothing more is owed.
	if len(r.timers) != 0 {
		t.Errorf("a look is still armed after the last change was signalled")
	}
	w := r.call(r.edge, "GET", deviceStatePath, r.tok, "")
	if !strings.Contains(w.Body.String(), "the last?") {
		t.Errorf("the read after the signal misses the last change: %s", w.Body.String())
	}

	// Reads, and an event that changes nothing.
	for range 3 {
		r.read(t, r.tok)
	}
	if len(r.timers) != 0 || len(r.signals(t)) != 2 {
		t.Errorf("reading the summary armed %d looks and sent %d signals", len(r.timers), len(r.signals(t))-2)
	}
	r.s.attentionChanged(r.uid, "")
	r.fire(t)
	if got := r.signals(t); len(got) != 2 {
		t.Errorf("an event that changed nothing was signalled: %q", got)
	}

	// A question asked and withdrawn before the look: what was told last still
	// holds, so nothing is sent — unless the phone read the summary in between
	// and holds the one with the question.
	for _, c := range []struct {
		read bool
		want int
	}{{false, 2}, {true, 3}} {
		ask := r.asks(t, r.uid, a, attention.New{Question: "never mind?"})
		r.s.attentionChanged(r.uid, "")
		if c.read {
			r.read(t, r.tok)
		}
		if _, err := r.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE id = $1`, ask.ID); err != nil {
			t.Fatal(err)
		}
		r.s.attentionChanged(r.uid, "")
		r.fire(t)
		if got := r.signals(t); len(got) != c.want {
			t.Fatalf("a question come and gone, read in between %v: %d signals, want %d", c.read, len(got), c.want)
		}
	}
	base := len(r.signals(t))

	// A change that lands WHILE the phones are being looked at is not lost.
	r.s.phoneSignals.m[r.uid].running = true
	change("during a look?")
	if len(r.timers) != 0 || !r.s.phoneSignals.m[r.uid].again {
		t.Errorf("a change during a look: %d timers, again=%v", len(r.timers), r.s.phoneSignals.m[r.uid].again)
	}
	r.s.phoneSignals.m[r.uid].running = false
	r.s.attentionChanged(r.uid, "")
	r.fire(t)
	if got := r.signals(t); len(got) != base+1 {
		t.Errorf("the change during a look: %q", got)
	}
	if len(r.timers) != 1 { // again was set: one more look, which finds nothing
		t.Fatalf("%d timers", len(r.timers))
	}
	r.fire(t)

	// A send that fails is tried again, and not for ever.
	r.pusher.mu.Lock()
	r.pusher.status = http.StatusServiceUnavailable
	r.pusher.mu.Unlock()
	change("unlucky?")
	tries := 0
	for len(r.timers) > 0 && tries < 10 {
		r.fire(t)
		tries++
	}
	if tries != 3 {
		t.Errorf("a failing endpoint was tried %d times, want 3", tries)
	}
}

// TestTheSignalReachesOnlyAPhoneThatTakesIt: a phone whose app did not say so,
// and one no longer paired, are sent nothing; each phone is told of its own
// view; and the owner's notifications keep every one of their budget.
func TestTheSignalReachesOnlyAPhoneThatTakesIt(t *testing.T) {
	r := newSignalRig(t)
	at, rt := r.login()
	oldTok, _ := r.pair(at, rt, "an older app")
	numbers, numbersID := r.pair(at, rt, "numbers only")
	r.register(t, r.tok, "up-new", "status-v1", "draft_media")
	r.register(t, oldTok, "up-old", "draft_media")
	r.register(t, numbers, "up-numbers", "status-v1")
	if _, err := r.s.ext.Devices.SetSummaryDetail(asUser(r.uid), numbersID, devices.SummaryNumbers); err != nil {
		t.Fatal(err)
	}
	a := r.agent(t, r.uid, "Importer", agents.StatusRunning)
	ask := r.asks(t, r.uid, a, attention.New{Question: "one?"})
	r.s.attentionChanged(r.uid, "")
	r.fire(t)
	got := r.signals(t)
	slices.Sort(got)
	if !slices.Equal(got, []string{"up-new", "up-numbers"}) {
		t.Fatalf("signalled %q, want the two phones that take it and never up-old", got)
	}
	// 🔴 The sender refuses it by itself too, whoever asks.
	subs, err := r.s.ext.Push.Store().ForOwner(context.Background(), r.uid)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range subs {
		if want := map[bool]string{true: push.ResultOK, false: push.ResultSkipped}[d.Caps.Has(push.CapStatus)]; r.s.ext.Push.(statusSender).SendStatus(context.Background(), d) != want {
			t.Errorf("SendStatus to %s: not %q", d.UserAgent, want)
		}
	}
	base := len(r.signals(t))

	// Only a name changes: the numbers-only phone's view did not.
	if _, err := r.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET question = 'another?' WHERE id = $1`, ask.ID); err != nil {
		t.Fatal(err)
	}
	r.s.attentionChanged(r.uid, "")
	r.fire(t)
	if got := r.signals(t)[base:]; !slices.Equal(got, []string{"up-new"}) {
		t.Errorf("a changed line: signalled %q, want up-new alone", got)
	}

	// The shared cap: not one of the owner's notifications was spent.
	if ok, _ := r.s.pushLimit.allow(r.uid, r.clock); !ok || r.s.pushLimit.wins[r.uid].count != 1 {
		t.Errorf("the signals spent the notifications' budget: %+v", r.s.pushLimit.wins[r.uid])
	}
	// Nor does an exhausted one, or a mute of everything, stop the signal.
	r.s.pushLimit.wins[r.uid].count = pushOwnerBurst
	var all []string
	for _, e := range push.Events {
		all = append(all, e.Name)
	}
	if err := r.s.ext.Push.Store().SetMuted(asUser(r.uid), all); err != nil {
		t.Fatal(err)
	}
	base = len(r.signals(t))
	r.asks(t, r.uid, a, attention.New{Question: "two?"})
	r.s.attentionChanged(r.uid, "")
	r.fire(t)
	if got := r.signals(t)[base:]; len(got) != 2 {
		t.Errorf("with the budget spent and everything muted: %q, want both phones", got)
	}

	// Unpaired: gone with its registration.
	if w := r.call(r.edge, "DELETE", deviceAPIPrefix, r.tok, ""); w.Code != http.StatusNoContent {
		t.Fatalf("unpair: %d", w.Code)
	}
	base = len(r.signals(t))
	r.asks(t, r.uid, a, attention.New{Question: "three?"})
	r.s.attentionChanged(r.uid, "")
	r.fire(t)
	if got := r.signals(t)[base:]; !slices.Equal(got, []string{"up-numbers"}) {
		t.Errorf("after one phone was unpaired: %q", got)
	}
}

// TestAnOwnerWithNoPhoneToSignalIsLeftAlone: with none, the next look is ten
// minutes off however much happens; a phone that registers is signalled
// normally at once.
func TestAnOwnerWithNoPhoneToSignalIsLeftAlone(t *testing.T) {
	r := newSignalRig(t)
	r.s.attentionChanged(r.uid, "")
	r.fire(t)
	r.s.attentionChanged(r.uid, "")
	r.s.attentionChanged(r.uid, "")
	if d := r.due(t); d != 10*time.Minute {
		t.Errorf("the next look is in %s, want 10m", d)
	}
	old := r.timers[0]
	r.register(t, r.tok, "up-late", "status-v1")
	if !old.dead {
		t.Error("the ten-minute wait was not ended by the registration")
	}
	r.timers = r.timers[1:]
	if d := r.due(t); d != time.Second {
		t.Errorf("after it registered the next look is in %s, want 1s", d)
	}
	old.f() // a timer that was already firing: it finds itself replaced
	if len(r.signals(t)) != 0 {
		t.Error("the replaced timer looked")
	}
	r.fire(t)
	if got := r.signals(t); !slices.Equal(got, []string{"up-late"}) {
		t.Errorf("signalled %q", got)
	}
}

// teamReadFails is a users store whose team read fails while down.
type teamReadFails struct {
	*users.PGStore
	down *bool
}

func (u teamReadFails) TeamPushTargets(ctx context.Context, owner int64) (users.TeamPushTargets, error) {
	if *u.down {
		return users.TeamPushTargets{}, errors.New("the database went away")
	}
	return u.PGStore.TeamPushTargets(ctx, owner)
}

// TestATeamsChangeOutlivesAFailedRead: a team that could not be read is neither
// a person with no phone nor a team with no member: it is looked at again, and
// its member's phone is told.
func TestATeamsChangeOutlivesAFailedRead(t *testing.T) {
	r := newSignalRig(t)
	r.register(t, r.tok, "up-member", "status-v1")
	team := newTeam(t, r.pool, r.uid)
	t.Cleanup(func() { r.wipe(team) })
	down := true
	r.s.ext.Users = teamReadFails{users.NewPG(r.pool), &down}
	teamCtx := authz.WithPrincipal(context.Background(), teamActingPrincipal(team, authz.ViaAttention))
	if _, err := r.attn.Create(teamCtx, attention.New{Asker: attention.Asker{System: true, Label: "muster"}, Question: "The team's question?"}); err != nil {
		t.Fatal(err)
	}
	r.s.attentionChanged(team, "")
	r.fire(t)
	if d := r.due(t); d != 30*time.Second {
		t.Fatalf("after the failed read the next look is in %s, want 30s", d)
	}
	down = false
	r.fire(t) // the team's, read
	r.fire(t) // the member's
	if got := r.signals(t); !slices.Equal(got, []string{"up-member"}) {
		t.Errorf("signalled %q", got)
	}
}

// TestPhonesAreSignalledOnlyWhileTheLoopRuns: a server that does not run
// RunPhoneSignals arms no timer, one that does arms them, and none is armed
// once it has stopped.
func TestPhonesAreSignalledOnlyWhileTheLoopRuns(t *testing.T) {
	r := newSignalRig(t)
	r.s.setPhoneSignalLook(nil)
	r.s.attentionChanged(r.uid, "")
	if len(r.timers) != 0 {
		t.Fatal("a server that does not run the loop armed a timer")
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.s.RunPhoneSignals(ctx) }()
	running := func() bool {
		r.s.phoneSignals.mu.Lock()
		defer r.s.phoneSignals.mu.Unlock()
		return r.s.phoneSignals.look != nil
	}
	for deadline := time.Now().Add(5 * time.Second); !running() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	r.s.attentionChanged(r.uid, "")
	if len(r.timers) != 1 {
		t.Errorf("the running loop armed %d timers, want 1", len(r.timers))
	}
	stop()
	<-done
	r.s.attentionChanged(r.uid, "")
	r.fire(t) // the one armed before: it looks, and arms no other
	if len(r.timers) != 0 {
		t.Errorf("the stopped loop armed %d timers", len(r.timers))
	}
}

// TestATeamsQuestionReachesItsOperatorsPhone: a team's question is in the
// summary, the badge's count and the signal of a person who may answer it.
func TestATeamsQuestionReachesItsOperatorsPhone(t *testing.T) {
	r := newSignalRig(t)
	r.register(t, r.tok, "up-member", "status-v1")
	at, rt := r.login()
	team := newTeam(t, r.pool, r.uid)
	t.Cleanup(func() { r.wipe(team) })
	teamCtx := authz.WithPrincipal(context.Background(), teamActingPrincipal(team, authz.ViaAttention))
	ask, err := r.attn.Create(teamCtx, attention.New{Asker: attention.Asker{System: true, Label: "muster"}, Question: "The team's question?", Options: []string{"yes"}})
	if err != nil {
		t.Fatal(err)
	}
	r.s.attentionChanged(team, attentionAskKey(ask.ID))
	r.fire(t) // the team's: hands it to its members
	r.fire(t) // the member's
	if got := r.signals(t); !slices.Equal(got, []string{"up-member"}) {
		t.Errorf("signalled %q", got)
	}
	st, w := r.read(t, r.tok)
	if badge := r.badge(t, at, rt); badge != "1" || countWord(st.Counts.NeedsYou) != "1" {
		t.Errorf("the badge says %s, the summary %s, want 1", badge, countWord(st.Counts.NeedsYou))
	}
	if len(st.Decisions) != 1 || st.Decisions[0].Line != "The team's question?" || st.Decisions[0].Answer != nil {
		t.Errorf("a team's question is listed, and opened to answer: %s", w.Body.String())
	}
}

// --- the signed message to the chief ----------------------------------------------

// say posts a signed message; its status and code.
func (p *phoneRig) say(t *testing.T, tok, nonce, sig, text string) (int, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"nonce": nonce, "signature": sig, "text": text})
	w := p.call(p.edge, "POST", "/api/device/chief/message", tok, string(b))
	var out struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out.Code
}

// chiefChallenge asks for a challenge over text.
func (p *phoneRig) chiefChallenge(t *testing.T, tok, text string) (nonce, message string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"action": "chief_message", "target": "chief", "text_sha256": hexHash(text)})
	w := p.call(p.edge, "POST", deviceChallengePath, tok, string(b))
	var out struct{ Nonce, Message string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("challenge: %d %s", w.Code, w.Body.String())
	}
	return out.Nonce, out.Message
}

func hexHash(text string) string {
	return strings.Split(devices.Message("", devices.Challenge{TextSHA256: devices.TextHash(text)}), "\n")[4]
}

// said is how many lines the chief was sent.
func (p *phoneRig) said(t *testing.T) int {
	t.Helper()
	var n int
	if err := p.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM chat_messages WHERE agent_id = $1 AND role = 'user'`, p.chief.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestASignedMessageWakesASleepingChief: a chief muster put to sleep is asked to
// wake, and the message is kept once, as its owner's own; a replay keeps no
// second one. (A chief a PERSON stopped takes none:
// TestASignedMessageIsTheOwnerTypingToTheirChief.)
func TestASignedMessageWakesASleepingChief(t *testing.T) {
	p := newPhoneRig(t)
	sys := authz.System(context.Background())
	if _, err := p.pool.Exec(sys, `UPDATE agents SET status = 'stopped', asleep_at = now() WHERE id = $1`, p.chief.ID); err != nil {
		t.Fatal(err)
	}
	if a, err := p.store.Get(asUser(p.uid), p.chief.ID); err != nil || !a.Asleep() || a.Waking() {
		t.Fatalf("instrument: the chief is not asleep: %+v %v", a, err)
	}
	t.Cleanup(func() { _, _ = p.pool.Exec(sys, `DELETE FROM agent_wake_queue WHERE owner_id = $1`, p.uid) })
	const text = "Good morning. What is left?"
	nonce, msg := p.chiefChallenge(t, p.tok, text)
	sig := sign(t, p.key, msg)
	b, _ := json.Marshal(map[string]string{"nonce": nonce, "signature": sig, "text": text})
	if w := p.call(p.edge, "POST", "/api/device/chief/message", p.tok, string(b)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"waking"`) {
		t.Fatalf("a message to a sleeping chief: %d %s", w.Code, w.Body.String())
	}
	if c, code := p.say(t, p.tok, nonce, sig, text); c != http.StatusUnauthorized || code != "challenge_used" {
		t.Errorf("a replay: %d %s", c, code)
	}
	if a, err := p.store.Get(asUser(p.uid), p.chief.ID); err != nil || !a.Waking() {
		t.Errorf("the chief was not asked to wake: %+v %v", a, err)
	}
	var kept, typed int64
	if err := p.pool.QueryRow(sys, `SELECT count(*), coalesce(max(m.typed_by), 0) FROM agent_wake_queue q JOIN chat_messages m ON m.id = q.message_id
		WHERE q.agent_id = $1 AND q.kind = 'message' AND m.content = $2`, p.chief.ID, text).Scan(&kept, &typed); err != nil {
		t.Fatal(err)
	}
	if kept != 1 || typed != p.uid || p.said(t) != 1 {
		t.Errorf("%d kept, typed by %d, %d lines in the chat; want 1, %d, 1", kept, typed, p.said(t), p.uid)
	}
	p.gw.mu.Lock()
	defer p.gw.mu.Unlock()
	if len(p.gw.during) != 0 {
		t.Errorf("a turn was started on a sleeping chief: %v", p.gw.during)
	}
}

// markGateway records whether a turn's context carries a signed action's mark.
type markGateway struct {
	*markerGateway
	marked chan bool
}

func (g markGateway) ChatWithTools(ctx context.Context, a agents.Agent, k, m, text string, defs []agents.ToolDef, d agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	_, signed := verifiedDeviceActionAt(ctx)
	g.marked <- signed
	return g.markerGateway.ChatWithTools(ctx, a, k, m, text, defs, d, emit)
}

// TestTheMessagesSignatureEndsWithTheMessage: the turn it starts runs on a fresh
// sign-in and does not carry the mark a signed ACTION is known by, which a tool
// called later in it would read as its own.
func TestTheMessagesSignatureEndsWithTheMessage(t *testing.T) {
	p := newPhoneRig(t)
	g := markGateway{p.gw, make(chan bool, 1)}
	p.s.ext.Gateway = g
	nonce, msg := p.chiefChallenge(t, p.tok, "Start, please.")
	if c, code := p.say(t, p.tok, nonce, sign(t, p.key, msg), "Start, please."); c != http.StatusOK {
		t.Fatalf("%d %s", c, code)
	}
	select {
	case marked := <-g.marked:
		if marked {
			t.Error("the turn carries the signed action's mark")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no turn ran")
	}
}

// TestASignedMessageIsTheOwnerTypingToTheirChief: the message is stored on the
// chief's primary chat as typed by the owner and runs as their turn; a
// signature for other words, a replay, a bare request, another action's
// signature and a text out of bounds each send nothing.
func TestASignedMessageIsTheOwnerTypingToTheirChief(t *testing.T) {
	p := newPhoneRig(t)
	p.s.logger = log.New(io.Discard, "", 0)
	if w := p.call(p.edge, "GET", deviceConfigPath, p.tok, ""); !strings.Contains(w.Body.String(), `"chief_message":true`) || !strings.Contains(w.Body.String(), `"state":true`) {
		t.Errorf("the config does not offer them: %s", w.Body.String())
	}
	const text = "Start on the header, please. ✓"
	nonce, msg := p.chiefChallenge(t, p.tok, text)
	if want := "muster-device-action-v1\n" + nonce + "\nchief_message\nchief\n" + hexHash(text); msg != want {
		t.Fatalf("the message to sign is %q, want %q", msg, want)
	}
	sig := sign(t, p.key, msg)
	if c, code := p.say(t, p.tok, nonce, sig, text); c != http.StatusOK {
		t.Fatalf("a signed message: %d %s", c, code)
	}
	// The turn: marked as the owner's while it ran.
	if turn := p.gw.seen(t, text); turn.By != p.uid {
		t.Errorf("the turn is marked as %+v, want user %d's", turn, p.uid)
	}
	var row, typed, session int64
	if err := p.pool.QueryRow(authz.System(context.Background()), `SELECT id, coalesce(typed_by, 0), session_id FROM chat_messages
		WHERE agent_id = $1 AND role = 'user' AND content = $2`, p.chief.ID, text).Scan(&row, &typed, &session); err != nil {
		t.Fatal(err)
	}
	if !p.s.freshTurns.fresh(row, time.Now()) {
		t.Error("the signature did not count as a sign-in made for this message")
	}
	prim, err := p.s.primarySession(asUser(p.uid), p.chief)
	if err != nil || typed != p.uid || session != prim.ID {
		t.Errorf("stored as typed by %d in session %d, want %d in %d (%v)", typed, session, p.uid, prim.ID, err)
	}
	if n := p.said(t); n != 1 {
		t.Fatalf("control: %d lines sent, want 1", n)
	}

	refused := func(name string, wantStatus int, wantCode string, status int, code string) {
		t.Helper()
		if status != wantStatus || code != wantCode {
			t.Errorf("%s: %d %s, want %d %s", name, status, code, wantStatus, wantCode)
		}
		if n := p.said(t); n != 1 {
			t.Errorf("%s: the chief was sent %d lines, want still 1", name, n)
		}
	}
	c, code := p.say(t, p.tok, nonce, sig, text)
	refused("a replay", 401, "challenge_used", c, code)
	nonce, msg = p.chiefChallenge(t, p.tok, text)
	c, code = p.say(t, p.tok, nonce, sign(t, p.key, msg), text+" And delete the old one.")
	refused("a signature that does not cover the text", 401, "challenge_invalid", c, code)
	c, code = p.say(t, p.tok, nonce, sign(t, p.key, msg), text)
	refused("that challenge again, with the right text", 401, "challenge_used", c, code)
	nonce, _ = p.chiefChallenge(t, p.tok, text)
	c, code = p.say(t, p.tok, nonce, sign(t, p.key, "something else"), text)
	refused("a signature over something else", 401, "bad_signature", c, code)
	nonce, _ = p.chiefChallenge(t, p.tok, text)
	c, code = p.say(t, p.tok, nonce, "", text)
	refused("no signature", 401, "bad_signature", c, code)
	c, code = p.say(t, p.tok, "", "", text)
	refused("the credential alone", 401, "bad_signature", c, code)
	ask := p.askFor(t, p.uid, "Ship it?")
	nonce, msg = p.challenge(t, p.tok, actionAskAnswer, ask, strp(text))
	c, code = p.say(t, p.tok, nonce, sign(t, p.key, msg), text)
	refused("an answer's signature", 401, "challenge_invalid", c, code)
	for name, bad := range map[string]string{"4001 characters": strings.Repeat("é", 4001), "nothing": "", "only spaces": "  \n"} {
		nonce, msg = p.chiefChallenge(t, p.tok, bad)
		c, code = p.say(t, p.tok, nonce, sign(t, p.key, msg), bad)
		refused(name, 400, "invalid_text", c, code)
	}
	// Another phone of the owner's cannot use this one's challenge.
	otherKey, otherTok, _ := p.pairKeyed(t, "second phone")
	nonce, msg = p.chiefChallenge(t, p.tok, text)
	c, code = p.say(t, otherTok, nonce, sign(t, otherKey, msg), text)
	refused("another phone's challenge", 401, "challenge_invalid", c, code)

	// 4000 characters is a message; a stopped chief takes none.
	whole := strings.Repeat("é", 4000)
	nonce, msg = p.chiefChallenge(t, p.tok, whole)
	if c, code := p.say(t, p.tok, nonce, sign(t, p.key, msg), whole); c != http.StatusOK {
		t.Errorf("4000 characters: %d %s", c, code)
	}
	p.gw.seen(t, whole)
	if _, err := p.pool.Exec(authz.System(context.Background()), `UPDATE agents SET status = 'stopped' WHERE id = $1`, p.chief.ID); err != nil {
		t.Fatal(err)
	}
	nonce, msg = p.chiefChallenge(t, p.tok, text)
	if c, code := p.say(t, p.tok, nonce, sign(t, p.key, msg), text); c != http.StatusConflict || code != "chief_not_running" || p.said(t) != 2 {
		t.Errorf("a stopped chief: %d %s, %d lines", c, code, p.said(t))
	}
}
