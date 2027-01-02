package api

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionstate"
)

// WHAT A PHONE ASKS FOR BESIDES (phone_summary_more.go), over the real stores.
// Every name, title and number is invented.

const phoneMorePath = deviceStatePath + "?include=chief_work,pages"

type moreRig struct {
	*signalRig
	notes *notes.PGStore
	pages *pages.PGStore
}

func newMoreRig(t *testing.T) *moreRig {
	t.Helper()
	m := &moreRig{}
	m.signalRig = newSignalRig(t, func(ext *Extensions, pool *pgxpool.Pool) {
		m.notes, m.pages = notes.NewPG(pool), pages.NewPG(pool)
		plug := ext.Plugins.(*plugins.PGStore)
		ext.Notes, ext.Pages, ext.Routes, ext.ChiefDispatch, ext.Routing = m.notes, m.pages, plug, plug, &Routing{}
	})
	t.Cleanup(func() { m.clean(m.uid) })
	return m
}

func (m *moreRig) clean(uid int64) {
	for _, q := range []string{`DELETE FROM session_routes WHERE owner_id = $1`, `DELETE FROM agent_wake_queue WHERE owner_id = $1`,
		`DELETE FROM host_dispatches WHERE owner_id = $1`, `DELETE FROM pages WHERE owner_id = $1`, `DELETE FROM notes WHERE owner_id = $1`} {
		_, _ = m.pool.Exec(authz.System(context.Background()), q, uid)
	}
}

func (m *moreRig) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := m.pool.Exec(authz.System(context.Background()), q, args...); err != nil {
		t.Fatal(err)
	}
}

func (m *moreRig) task(t *testing.T, uid int64, title string) int64 {
	t.Helper()
	n, err := m.notes.Create(asUser(uid), notes.Note{Title: title, Body: "BODYCANARY"})
	if err != nil {
		t.Fatal(err)
	}
	return n.ID
}

// started is an agent of uid's that chief started on task (0 for none), whose
// work stands at outcome.
func (m *moreRig) started(t *testing.T, uid, chief int64, name string, task int64, outcome string) agents.Agent {
	t.Helper()
	a := m.agent(t, uid, name, agents.StatusRunning)
	if _, err := m.store.LatestOrCreateSession(asUser(uid), a.ID, a.Name); err != nil {
		t.Fatal(err)
	}
	m.exec(t, `UPDATE agents SET dispatched_by = $2, outcome = $3, outcome_at = now(), note_id = nullif($4::bigint, 0) WHERE id = $1`, a.ID, chief, outcome, task)
	return a
}

// placed is a task put in the mirrored session sid.
func (m *moreRig) placed(t *testing.T, uid, chief int64, sid string, task int64) plugins.Route {
	t.Helper()
	r, err := m.plug.CreateTaskRouteFrom(asUser(uid), chief, uid, task, plugins.RouteTarget{Kind: plugins.RouteTargetMirror, Key: sid, Label: "LABELCANARY"}, time.Hour, plugins.RouteOrigin{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (m *moreRig) page(t *testing.T, uid int64, title string) pages.Page {
	t.Helper()
	blocks, size, err := pages.Parse([]byte(`[{"type":"question","id":"q1","label":"PAGECANARY"}]`))
	if err != nil {
		t.Fatal(err)
	}
	list, err := m.store.List(asUser(uid))
	if err != nil || len(list) == 0 {
		t.Fatalf("no agent to make it: %v", err)
	}
	p, _, err := m.pages.Create(asUser(uid), pages.Creator{AgentID: list[0].ID, Label: "tester"}, title, blocks, size)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// more is the phone's read with include, on a fresh computation.
func (m *moreRig) more(t *testing.T) (phoneState, string) {
	t.Helper()
	m.later()
	w := m.call(m.edge, "GET", phoneMorePath, m.tok, "")
	var st phoneState
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
		t.Fatalf("the summary: %d %s", w.Code, w.Body.String())
	}
	return st, w.Body.String()
}

func workRows(st phoneState) []string {
	out := []string{}
	if st.ChiefWork.V != nil {
		for _, w := range st.ChiefWork.V.Items {
			out = append(out, w.State+"|"+w.Title+"|"+w.Who)
		}
	}
	return out
}

// TestAPhoneReadsItsChiefsWorkAndItsPages: each kind of work in its state, over a
// fleet that also has work the chief did not place, work that is over, and another
// owner's of everything; the pages, newest activity first; each path opens as it
// is; and no text but titles and names.
func TestAPhoneReadsItsChiefsWorkAndItsPages(t *testing.T) {
	m := newMoreRig(t)
	var other int64
	if err := m.pool.QueryRow(authz.System(context.Background()), `INSERT INTO users (role, display_name) VALUES ('member', 'someone else') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		m.clean(other)
		m.wipe(other)
		_, _ = m.pool.Exec(authz.System(context.Background()), `DELETE FROM users WHERE id = $1`, other)
	})
	chief := m.chief.ID
	if _, err := m.store.LatestOrCreateSession(asUser(m.uid), chief, m.chief.Name); err != nil {
		t.Fatal(err)
	}

	m.started(t, m.uid, chief, "Importer", m.task(t, m.uid, "Import the old orders"), "running")
	m.started(t, m.uid, chief, "Painter", m.task(t, m.uid, "Repaint the header"), "waiting")
	m.started(t, m.uid, chief, "Loner", 0, "running")
	// Ended: one its owner has not read, one they have, one of two days ago.
	unseen := m.started(t, m.uid, chief, "Sweeper", m.task(t, m.uid, "Sweep the logs"), "done")
	m.started(t, m.uid, chief, "Seen", m.task(t, m.uid, "ENDEDCANARY seen"), "done")
	old := m.started(t, m.uid, chief, "Old", m.task(t, m.uid, "ENDEDCANARY old"), "done")
	m.exec(t, `UPDATE agents SET outcome_at = now() - interval '2 days' WHERE id = $1`, old.ID)
	for _, a := range []agents.Agent{unseen, old} {
		ses, err := m.store.LatestOrCreateSession(asUser(m.uid), a.ID, a.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.store.AddChatMessage(asUser(m.uid), agents.ChatMessage{AgentID: a.ID, SessionID: ses.ID, Role: "assistant", Content: "CHATCANARY done"}); err != nil {
			t.Fatal(err)
		}
	}
	// An agent nobody's chief started.
	m.agent(t, m.uid, "OWNCANARY", agents.StatusRunning)

	busy := m.session(t, m.uid, "Search speed-up", mirror.StatusBusy)
	idle := m.session(t, m.uid, "Docs pass", mirror.StatusIdle)
	m.stop(t, m.uid, idle, sessionstate.StateStalled, false)
	m.placed(t, m.uid, chief, busy, m.task(t, m.uid, "Make the search faster"))
	m.placed(t, m.uid, chief, idle, m.task(t, m.uid, "Write the guide"))
	back := m.placed(t, m.uid, chief, busy, m.task(t, m.uid, "ENDEDCANARY handed back"))
	if _, err := m.plug.DeclineRoute(asUser(m.uid), back.RouteID, "WHYCANARY not mine"); err != nil {
		t.Fatal(err)
	}
	finished := m.task(t, m.uid, "ENDEDCANARY complete")
	m.placed(t, m.uid, chief, busy, finished)
	if _, err := m.notes.SetStatus(asUser(m.uid), finished, notes.StatusComplete); err != nil {
		t.Fatal(err)
	}
	queued := m.placed(t, m.uid, chief, busy, m.task(t, m.uid, "Tidy the menu"))
	var qid int64
	if err := m.pool.QueryRow(asUser(m.uid), `INSERT INTO send_queue (mirror_host, mirror_session, mirror_window, body, stepup_at)
		VALUES ('bench', 'work', '@10', 'PASTECANARY', now()) RETURNING id`).Scan(&qid); err != nil {
		t.Fatal(err)
	}
	m.exec(t, `UPDATE session_routes SET send_queue_id = $2 WHERE id = $1`, queued.ID, qid)

	// A start that waits for a slot, and the chief's card about a task.
	payload, _ := json.Marshal(waitingDispatch{In: agentDispatchIn{TaskID: m.task(t, m.uid, "Check the backups"), Prompt: "PROMPTCANARY"}})
	if _, err := m.store.EnqueueWake(asUser(m.uid), agents.Waiting{OwnerID: m.uid, Kind: agents.WaitingDispatch, AgentID: chief, Payload: payload, Dedupe: "d1"}); err != nil {
		t.Fatal(err)
	}
	bare, _ := json.Marshal(waitingDispatch{In: agentDispatchIn{Prompt: "PROMPTCANARY"}})
	if _, err := m.store.EnqueueWake(asUser(m.uid), agents.Waiting{OwnerID: m.uid, Kind: agents.WaitingDispatch, AgentID: chief, Payload: bare, Dedupe: "d2"}); err != nil {
		t.Fatal(err)
	}
	m.asks(t, m.uid, m.chief, attention.New{Question: "QUESTIONCANARY which vendor?", TaskID: m.task(t, m.uid, "Pick a vendor")})

	first, second := m.page(t, m.uid, "Weekly report"), m.page(t, m.uid, "Launch plan")
	m.exec(t, `UPDATE pages SET updated_at = now() - interval '1 hour' WHERE id = $1`, second.ID)

	// The other owner has one of each.
	theirs := m.agent(t, other, "chief", agents.StatusRunning)
	m.started(t, other, theirs.ID, "OTHERCANARY agent", m.task(t, other, "OTHERCANARY task"), "running")
	m.placed(t, other, theirs.ID, m.session(t, other, "OTHERCANARY session", mirror.StatusBusy), m.task(t, other, "OTHERCANARY placed"))
	m.page(t, other, "OTHERCANARY page")

	st, raw := m.more(t)
	want := []string{
		"waiting|Pick a vendor|chief", "waiting|Repaint the header|Painter", "waiting|Write the guide|Docs pass",
		"working|Import the old orders|Importer", "working|Loner|Loner", "working|Make the search faster|Search speed-up",
		"queued|A new agent|", "queued|Check the backups|", "queued|Tidy the menu|Search speed-up",
		"finished|Sweep the logs|Sweeper",
	}
	got := workRows(st)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) || st.ChiefWork.V.Total != len(want) || st.Partial {
		t.Errorf("chief_work (partial %v): %+v\n got %q\nwant %q", st.Partial, st.ChiefWork.V, got, want)
	}
	var order []string
	for _, w := range st.ChiefWork.V.Items {
		if len(order) == 0 || order[len(order)-1] != w.State {
			order = append(order, w.State)
		}
		if w.Since == nil || w.ID == "" {
			t.Errorf("no id or since: %+v", w)
		}
	}
	if !slices.Equal(order, []string{"waiting", "working", "queued", "finished"}) {
		t.Errorf("order %q", order)
	}
	pgs := st.Pages.V
	if pgs == nil || pgs.Total != 2 || len(pgs.Items) != 2 || pgs.Items[0].Title != "Weekly report" || pgs.Items[1].Title != "Launch plan" ||
		pgs.Items[0].Path != "/pages/"+strconv.FormatInt(first.ID, 10) || pgs.Items[0].ID != strconv.FormatInt(first.ID, 10) || pgs.Items[0].UpdatedAt == nil {
		t.Errorf("pages: %+v", pgs)
	}
	parts, _ := json.Marshal(map[string]any{"w": st.ChiefWork, "p": st.Pages})
	for _, c := range []string{"CANARY", "bench", "host="} {
		if strings.Contains(string(parts), c) {
			t.Errorf("the parts carry %s: %s", c, parts)
		}
	}
	if strings.Contains(raw, "OTHERCANARY") {
		t.Errorf("another owner's: %s", raw)
	}

	at, rt := m.login()
	for _, w := range st.ChiefWork.V.Items {
		if r := do(m.edge, "GET", w.Path, nil, withCookies(at, rt)); r.Code != http.StatusOK {
			t.Errorf("%s opens with %d %s", w.Path, r.Code, r.Header().Get("Location"))
		}
	}
	for _, p := range pgs.Items {
		if r := do(m.edge, "GET", p.Path, nil, withCookies(at, rt)); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), p.Title) {
			t.Errorf("%s opens with %d", p.Path, r.Code)
		}
	}
	t.Logf("sample: %s", raw)
}

// TestTheRarerWorkOfTheChief: how each other end and hold of a piece of work is
// listed, or is not.
func TestTheRarerWorkOfTheChief(t *testing.T) {
	m := newMoreRig(t)
	chief := m.chief.ID
	state := func(name, outcome, set string) {
		a := m.started(t, m.uid, chief, name, 0, outcome)
		if set != "" {
			m.exec(t, `UPDATE agents SET `+set+` WHERE id = $1`, a.ID)
		}
	}
	state("Failed", "failed", `status = 'error'`)
	state("Dismissed", "failed", `status = 'error', outcome_dismissed_at = now()`)
	state("Stuck", "stuck", "")
	state("Stopped", "waiting", `status = 'stopped'`)
	state("Asleep", "waiting", `status = 'stopped', asleep_at = now()`)
	state("Starting", "", `status = 'pending'`)

	// A window on a host, known by its session's name; one not open yet; and a start
	// with no agent yet.
	m.session(t, m.uid, "Host window", mirror.StatusBusy)
	host := "bench-" + strconv.FormatInt(m.uid, 10)
	for i, win := range []string{"@10", ""} {
		m.exec(t, `INSERT INTO host_dispatches (owner_id, host, runtime, repo, reservation_id, tmux_window, status, task_id) VALUES ($1, $2, 'claude', 'acme/shop', $3, $4, 'running', $5)`,
			m.uid, host, 900000+m.chief.ID*10+int64(i), win, m.task(t, m.uid, "On a host "+strconv.Itoa(i)))
	}
	if _, err := m.plug.ReserveChiefDispatch(asUser(m.uid), plugins.NoteObject(m.task(t, m.uid, "Just starting")), nil, nil); err != nil {
		t.Fatal(err)
	}

	// A session that answered and let the task go, one that has it, and one that is
	// not open now.
	sid := m.session(t, m.uid, "Keeper", mirror.StatusBusy)
	answered := func(title, sid string) int64 {
		task := m.task(t, m.uid, title)
		r := m.placed(t, m.uid, chief, sid, task)
		if _, _, err := m.plug.AnswerRoute(asUser(m.uid), r.RouteID, "ANSWERCANARY"); err != nil {
			t.Fatal(err)
		}
		return task
	}
	answered("Kept", sid)
	m.exec(t, `INSERT INTO task_sessions (owner_id, note_id, session_id, role, claim_host) VALUES ($1, $2, $3, 'worked', 'bench')`, m.uid, answered("ENDEDCANARY let go", sid), sid)
	answered("ENDEDCANARY its session ended", "5e55a1d0-0000-4000-8000-00000000dead")
	m.placed(t, m.uid, chief, "5e55a1d0-0000-4000-8000-00000000beef", m.task(t, m.uid, "Out of sight"))
	review := m.task(t, m.uid, "ENDEDCANARY at review")
	m.placed(t, m.uid, chief, sid, review)
	if _, err := m.notes.SetStatus(asUser(m.uid), review, notes.StatusReadyForReview); err != nil {
		t.Fatal(err)
	}
	if _, err := m.plug.CreateRequestRouteFrom(asUser(m.uid), chief, m.uid, plugins.RouteRequest{Text: "REQUESTCANARY", MessageID: 1, SessionID: 1},
		plugins.RouteTarget{Kind: plugins.RouteTargetMirror, Key: sid}, time.Hour); err != nil {
		t.Fatal(err)
	}

	// The chief's card for a start, and a question about nothing it placed.
	m.asks(t, m.uid, m.chief, attention.New{Question: "Start it?", OwnerCard: true, With: &attention.WithAudit{Action: plugins.ActionDispatchHeld,
		Object: "held:" + strings.Repeat("ab", 16), Detail: func(id int64) map[string]any {
			return map[string]any{"door": "card", "ask_id": id, "target": "host/HOSTCANARY/claude"}
		}}})
	m.asks(t, m.uid, m.chief, attention.New{Question: "Tea?", OwnerCard: true})

	// A page of a team of theirs is not their own.
	team := newTeam(t, m.pool, m.uid)
	t.Cleanup(func() { m.clean(team); m.wipe(team) })
	m.agent(t, team, "Team agent", agents.StatusRunning)
	m.page(t, team, "TEAMCANARY page")

	st, raw := m.more(t)
	got, want := workRows(st), []string{
		"waiting|Failed|Failed", "waiting|Stuck|Stuck", "waiting|Asleep|Asleep", "working|Starting|Starting",
		"working|On a host 0|Host window", "queued|On a host 1|", "queued|Just starting|",
		"working|Kept|Keeper", "working|Out of sight|A session", "working|A request of yours|Keeper", "waiting|A new agent|chief",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	parts, _ := json.Marshal(map[string]any{"w": st.ChiefWork, "p": st.Pages})
	if strings.Contains(string(parts), "CANARY") || strings.Contains(string(parts), "bench") || st.Pages.V.Total != 0 {
		t.Errorf("the parts: %s", raw)
	}
}

// TestWithoutIncludeTheSummaryIsAsItWas: the same bytes and ETag whether or not a
// phone asked for more just before, with exactly the fields it had; an unknown
// name is ignored.
func TestWithoutIncludeTheSummaryIsAsItWas(t *testing.T) {
	m := newMoreRig(t)
	m.started(t, m.uid, m.chief.ID, "Importer", m.task(t, m.uid, "Import the old orders"), "running")
	m.page(t, m.uid, "Weekly report")
	get := func(path string) *httptest.ResponseRecorder { return m.call(m.edge, "GET", path, m.tok, "") }
	plain := get(deviceStatePath)
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(plain.Body.Bytes(), &keys); err != nil {
		t.Fatal(err)
	}
	var names []string
	for k := range keys {
		names = append(names, k)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"agents", "as_of", "chief", "counts", "decisions", "detail", "links", "partial", "v"}) {
		t.Errorf("fields without include: %q", names)
	}
	more := get(phoneMorePath)
	if !strings.Contains(more.Body.String(), "Weekly report") || more.Header().Get("ETag") == plain.Header().Get("ETag") {
		t.Errorf("control: with include: %s %s", more.Header().Get("ETag"), more.Body.String())
	}
	for _, path := range []string{deviceStatePath, deviceStatePath + "?include=", deviceStatePath + "?include=secrets,Pages"} {
		if w := get(path); w.Body.String() != plain.Body.String() || w.Header().Get("ETag") != plain.Header().Get("ETag") {
			t.Errorf("%s: %s %s\nwant %s %s", path, w.Header().Get("ETag"), w.Body.String(), plain.Header().Get("ETag"), plain.Body.String())
		}
	}
	if b := get(deviceStatePath + "?include=pages,secrets").Body.String(); strings.Contains(b, "chief_work") || !strings.Contains(b, `"pages":{"total":1`) {
		t.Errorf("pages alone: %s", b)
	}
}

type unreadablePages struct{ *pages.PGStore }

func (unreadablePages) Latest(context.Context, int64, int) ([]pages.Page, int, error) {
	return nil, 0, context.DeadlineExceeded
}

// TestNullIsUnknownAndEmptyIsNone: with nothing to list each part is an empty
// list; off, or unreadable, it is null, and only the second is partial — and only
// for a phone that asked.
func TestNullIsUnknownAndEmptyIsNone(t *testing.T) {
	m := newMoreRig(t)
	if st, raw := m.more(t); !strings.Contains(raw, `"chief_work":{"total":0,"items":[]},"pages":{"total":0,"items":[]}`) || st.Partial {
		t.Errorf("nothing: %s", raw)
	}
	m.s.ext.Pages = unreadablePages{m.pages}
	if st, raw := m.more(t); !strings.Contains(raw, `"pages":null`) || !st.Partial {
		t.Errorf("unreadable pages: %s", raw)
	}
	if st, _ := m.read(t, m.tok); st.Partial {
		t.Error("a part that failed made a summary without it partial")
	}
	m.s.ext.Pages = nil
	if st, raw := m.more(t); !strings.Contains(raw, `"pages":null`) || st.Partial {
		t.Errorf("pages off: %s", raw)
	}
	eps := m.s.ext.Episodes
	m.s.ext.Episodes = unreadableStops{eps}
	if st, raw := m.more(t); !strings.Contains(raw, `"chief_work":null`) || !st.Partial {
		t.Errorf("unreadable stops: %s", raw)
	}
	m.s.ext.Episodes = eps
	m.exec(t, `UPDATE agents SET display_name = 'someone' WHERE id = $1`, m.chief.ID)
	if st, raw := m.more(t); !strings.Contains(raw, `"chief_work":null`) || st.Partial {
		t.Errorf("no chief: %s", raw)
	}
}

// TestThePartsAreCutAndCountedInFull: 20 of each at most, total the real number;
// numbers only keeps the totals and nothing else.
func TestThePartsAreCutAndCountedInFull(t *testing.T) {
	m := newMoreRig(t)
	for i := range 23 {
		m.started(t, m.uid, m.chief.ID, "NAMECANARY", m.task(t, m.uid, "NAMECANARY "+strconv.Itoa(i)), "running")
		m.page(t, m.uid, "NAMECANARY "+strconv.Itoa(i))
	}
	st, _ := m.more(t)
	if w, p := st.ChiefWork.V, st.Pages.V; w.Total != 23 || len(w.Items) != 20 || p.Total != 23 || len(p.Items) != 20 {
		t.Errorf("work %d of %d, pages %d of %d", len(w.Items), w.Total, len(p.Items), p.Total)
	}
	m.exec(t, `UPDATE devices SET summary_detail = 'numbers' WHERE id = $1`, m.dev)
	if _, raw := m.more(t); strings.Contains(raw, "CANARY") || !strings.Contains(raw, `"chief_work":{"total":23,"items":[]},"pages":{"total":23,"items":[]}`) {
		t.Errorf("numbers only: %s", raw)
	}
}

// TestTitlesAreOnePlainLine: markdown, line breaks, secrets, invisible and
// direction-changing characters, and length, in a task's and a page's title; and a
// name made from a task, here and in agents[].name.
func TestTitlesAreOnePlainLine(t *testing.T) {
	m := newMoreRig(t)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	dirty := "## **Ship**\u202e it\u200b with " + secret + " now " + strings.Repeat("x", 130)
	a := m.started(t, m.uid, m.chief.ID, "#1397 · ## Finding (measured", m.task(t, m.uid, dirty), "running")
	m.page(t, m.uid, dirty)
	st, raw := m.more(t)
	work, page := st.ChiefWork.V.Items[0], st.Pages.V.Items[0]
	for _, title := range []string{work.Title, page.Title} {
		if !strings.HasPrefix(title, "Ship") || strings.ContainsAny(title, "#*\n\u202e\u200b") || len([]rune(title)) > 140 {
			t.Errorf("title %q", title)
		}
	}
	if strings.Contains(raw, secret) {
		t.Errorf("a secret: %s", raw)
	}
	if work.Who != "#1397 · Finding (measured" || len(st.Agents) != 1 || st.Agents[0].Name != "#1397 · Finding (measured" {
		t.Errorf("who %q, agents %+v (agent %d)", work.Who, st.Agents, a.ID)
	}
}

// TestOnlyALeadingMarkOfATasksNameIsDropped: every other name is unchanged.
func TestOnlyALeadingMarkOfATasksNameIsDropped(t *testing.T) {
	for in, want := range map[string]string{
		"#7 · ## Finding (x": "#7 · Finding (x", "#7 · > - [ ] Do it": "#7 · Do it", "#7 · ##": "#7",
		"#7 · Fix #12 ## now": "#7 · Fix #12 ## now", "#7 · #12 is broken": "#7 · #12 is broken", "#7": "#7",
		"## Not a task's": "## Not a task's", "C# · ## x": "C# · ## x", "#7 · 2 * 3": "#7 · 2 * 3", "": "",
	} {
		if got := phoneTidy(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestAChangeToAPartIsSignalledOnlyToAPhoneThatReadsIt: a page's or the chief's
// work's change looks at nothing while no phone reads that part; once one does it
// is signalled, no sooner than 30 seconds after the last, and only to that phone.
func TestAChangeToAPartIsSignalledOnlyToAPhoneThatReadsIt(t *testing.T) {
	m := newMoreRig(t)
	at, rt := m.login()
	plainTok, _ := m.pair(at, rt, "another phone")
	m.register(t, m.tok, "up-more", "status-v1")
	m.register(t, plainTok, "up-plain", "status-v1")
	busy := m.session(t, m.uid, "Search speed-up", mirror.StatusBusy)
	pageChanged := func(title string) { m.s.phonePagesChanged(m.page(t, m.uid, title).OwnerID) }

	m.read(t, m.tok)
	m.read(t, plainTok)
	pageChanged("Unread")
	m.s.phoneWorkChanged(m.uid)
	if len(m.timers) != 0 {
		t.Fatal("a look is armed for a part no phone reads")
	}
	// Both phones are told of the summary as it is.
	m.s.attentionChanged(m.uid, "")
	m.fire(t)
	base := len(m.signals(t))
	m.more(t)
	m.s.attentionChanged(m.uid, "")
	m.fire(t)
	base = len(m.signals(t))

	pageChanged("Weekly report")
	if d := m.due(t); d <= time.Second || d > 30*time.Second {
		t.Errorf("the look is in %s, want up to 30s after the last", d)
	}
	m.fire(t)
	if got := m.signals(t)[base:]; !slices.Equal(got, []string{"up-more"}) {
		t.Errorf("a new page: %q", got)
	}
	m.more(t)
	task := m.task(t, m.uid, "Make the search faster")
	m.placed(t, m.uid, m.chief.ID, busy, task)
	m.s.phoneWorkChanged(m.uid)
	m.fire(t)
	if got := m.signals(t)[base:]; !slices.Equal(got, []string{"up-more", "up-more"}) {
		t.Errorf("new work: %q", got)
	}
	m.more(t)
	if _, err := m.notes.SetStatus(asUser(m.uid), task, notes.StatusComplete); err != nil {
		t.Fatal(err)
	}
	m.s.broadcastTo(m.uid, EventTaskChanged, strconv.FormatInt(task, 10))
	m.fire(t)
	if got := m.signals(t)[base:]; len(got) != 3 || got[2] != "up-more" {
		t.Errorf("a task completed: %q", got)
	}
	m.more(t)
	m.s.phoneWorkChanged(m.uid)
	m.fire(t)
	if got := m.signals(t)[base:]; len(got) != 3 {
		t.Errorf("nothing changed: %q", got)
	}
}

// TestThePartsCostTheSameQueriesHoweverMany: a computation with both parts over 2
// and over 14 of each kind sends the same number of statements; one without them,
// what it always did; and a read of them right after sends none.
func TestThePartsCostTheSameQueriesHoweverMany(t *testing.T) {
	m := newMoreRig(t)
	tr := &countingTracer{}
	cfg := m.pool.Config()
	cfg.ConnConfig.Tracer = tr
	traced, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(traced.Close)
	plug := plugins.NewPG(traced)
	m.s.ext.Agents, m.s.ext.Attention, m.s.ext.Episodes, m.s.ext.Focus = agents.NewPG(traced), attention.NewPG(traced), sessionstate.NewPG(traced), focus.NewPG(traced)
	m.s.ext.Plugins, m.s.ext.PRSessions, m.s.ext.SendQueue = plug, plug, sendqueue.NewPG(traced)
	m.s.ext.Routes, m.s.ext.ChiefDispatch, m.s.ext.Notes, m.s.ext.Pages = plug, plug, notes.NewPG(traced), pages.NewPG(traced)
	grow := func(n int) {
		for range n {
			k := strconv.Itoa(m.n)
			m.started(t, m.uid, m.chief.ID, "Agent "+k, m.task(t, m.uid, "Agent task "+k), "running")
			m.placed(t, m.uid, m.chief.ID, m.session(t, m.uid, "Session "+k, mirror.StatusBusy), m.task(t, m.uid, "Placed "+k))
			m.asks(t, m.uid, m.chief, attention.New{Question: "Which?", TaskID: m.task(t, m.uid, "Asked "+k)})
			payload, _ := json.Marshal(waitingDispatch{In: agentDispatchIn{TaskID: m.task(t, m.uid, "Queued "+k)}})
			if _, err := m.store.EnqueueWake(asUser(m.uid), agents.Waiting{OwnerID: m.uid, Kind: agents.WaitingDispatch, AgentID: m.chief.ID, Payload: payload, Dedupe: k}); err != nil {
				t.Fatal(err)
			}
			m.page(t, m.uid, "Page "+k)
		}
	}
	ctx := context.WithValue(authz.WithPrincipal(context.Background(), m.s.principalFor(context.Background(), m.uid, authz.ViaDevice)), countedKey{}, true)
	count := func(inc phoneInclude) (int64, phoneSnapshot) {
		tr.n.Store(0)
		snap := m.s.phoneSnapshotFor(ctx, inc)
		return tr.n.Load(), snap
	}
	both := phoneIncludeWork | phoneIncludePages
	grow(2)
	m.later()
	plain, _ := count(0)
	m.later()
	few, snap := count(both)
	if snap.more.work == nil || snap.more.work.Total != 8 || snap.more.pages.Total != 2 {
		t.Fatalf("instrument: %+v", snap.more)
	}
	again, _ := count(both)
	less, _ := count(0)
	grow(12)
	m.later()
	many, snap := count(both)
	if snap.more.work.Total != 56 || snap.more.pages.Total != 14 {
		t.Fatalf("instrument: %+v", snap.more)
	}
	t.Logf("without the parts %d queries; with them %d over 2 of each kind, %d over 14; again %d and %d", plain, few, many, again, less)
	if plain == 0 || few != many || again != 0 || less != 0 {
		t.Errorf("without %d; with %d then %d; again %d, and without %d", plain, few, many, again, less)
	}
	// 🔴 RAISE IT ONLY FOR A READ WORTH MAKING AT EVERY ONE OF A PHONE'S READS (it
	// counts each connection's own scope and a transaction's begin and commit).
	if many-plain > 20 {
		t.Errorf("the parts cost %d queries", many-plain)
	}
}

// TestEveryWriterOfAPageOrARouteTellsThePhones: a function that calls one of the
// stores' writes that change a part calls its phone…Changed too. ⚠ It looks at
// whole functions: one that writes twice and tells once passes.
func TestEveryWriterOfAPageOrARouteTellsThePhones(t *testing.T) {
	writes := map[string]string{}
	for _, w := range []string{"Create", "AddVersion", "AddVersionAsOwner", "PublishOfficerPage", "SetCurrent", "Delete", "AddResponse", "AddOwnerResponse", "AddAsset"} {
		writes["Pages."+w] = "phonePagesChanged"
	}
	for _, w := range []string{"CreateTaskRouteFrom", "CreateRequestRouteFrom", "AnswerRoute", "TimeOutRoute", "FailRoute", "DeclineRoute"} {
		writes["Routes."+w] = "phoneWorkChanged"
	}
	// Ends only routes that are no part of chief_work: a plugin message's, a call
	// invite's, and an answered task's, whose comment announces the task.
	exempt := map[string]bool{"takeBack": true, "callInvitePasteGate": true, "relayTaskRoute": true}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			calls, need := map[string]bool{}, map[string]string{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				calls[sel.Sel.Name] = true
				if on, ok := sel.X.(*ast.SelectorExpr); ok {
					if tell := writes[on.Sel.Name+"."+sel.Sel.Name]; tell != "" {
						need[on.Sel.Name+"."+sel.Sel.Name] = tell
					}
				}
				return true
			})
			for w, tell := range need {
				found[w] = true
				if !calls[tell] && !exempt[fn.Name.Name] {
					t.Errorf("%s %s calls %s and not %s", f.Name(), fn.Name.Name, w, tell)
				}
			}
		}
	}
	if len(found) != len(writes) {
		t.Errorf("found %d of the %d writes: %v", len(found), len(writes), found)
	}
}
