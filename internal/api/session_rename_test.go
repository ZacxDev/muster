package api

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionname"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// SESSION_RENAME (session_rename.go): the chief renames one of its owner's
// sessions through the routes' own writer.

// renameAgents is agents.Store in memory, scoped as row-level security scopes
// the real one: a principal reads and writes only its own rows (the system
// scope, all of them). It embeds the interface, so a read the code grows
// fails loudly here.
type renameAgents struct {
	agents.Store
	mu   sync.Mutex
	rows []agents.Agent
	// msgs is each agent's newest chat session's messages, oldest first.
	msgs map[int64][]agents.ChatMessage
	// getErr, when set, is what Get answers: a read that failed, not a
	// missing row.
	getErr error
}

// sees is migration 0131's rule: a principal's own rows, and — through a
// door that carries its team memberships (TeamScope: a person's browser
// session) — the rows of the teams it belongs to.
func (s *renameAgents) sees(ctx context.Context, a agents.Agent) bool {
	p, ok := authz.From(ctx)
	if !ok {
		return false
	}
	_, member := p.TeamScope().RoleIn(a.OwnerID)
	return p.All() || p.UserID == a.OwnerID || member
}

func (s *renameAgents) List(ctx context.Context) ([]agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []agents.Agent
	for _, a := range s.rows {
		if s.sees(ctx, a) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *renameAgents) find(ctx context.Context, match func(agents.Agent) bool) (int, error) {
	for i, a := range s.rows {
		if match(a) && s.sees(ctx, a) {
			return i, nil
		}
	}
	return -1, pgx.ErrNoRows
}

func (s *renameAgents) Get(ctx context.Context, id int64) (agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return agents.Agent{}, s.getErr
	}
	i, err := s.find(ctx, func(a agents.Agent) bool { return a.ID == id })
	if err != nil {
		return agents.Agent{}, err
	}
	return s.rows[i], nil
}

func (s *renameAgents) GetByName(ctx context.Context, name string) (agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.find(ctx, func(a agents.Agent) bool { return a.Name == name })
	if err != nil {
		return agents.Agent{}, err
	}
	return s.rows[i], nil
}

// SetDisplayName is agents.PGStore.SetDisplayName's rule: a name is manual;
// "" falls back to the slug, source default.
func (s *renameAgents) SetDisplayName(ctx context.Context, id int64, name string) (agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.find(ctx, func(a agents.Agent) bool { return a.ID == id })
	if err != nil {
		return agents.Agent{}, err
	}
	a := &s.rows[i]
	a.DisplayName, a.DisplayNameSource, a.DisplayNameAt = name, agents.NameManual, time.Now()
	if name == "" {
		a.DisplayName, a.DisplayNameSource = a.Name, agents.NameDefault
	}
	return *a, nil
}

func (s *renameAgents) ListSessions(ctx context.Context, agentID int64) ([]agents.ChatSession, error) {
	if _, err := s.Get(ctx, agentID); err != nil {
		return nil, err
	}
	return []agents.ChatSession{{ID: agentID, AgentID: agentID}}, nil
}

func (s *renameAgents) ListRecentChatMessages(_ context.Context, sessionID int64, _ int) ([]agents.ChatMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]agents.ChatMessage(nil), s.msgs[sessionID]...), nil
}

func (s *renameAgents) LastMessageByAgentIDs(context.Context, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

func (s *renameAgents) row(id int64) agents.Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.rows {
		if a.ID == id {
			return a
		}
	}
	return agents.Agent{}
}

// The fixture's agents: owner 1's chief and two workers, owner 2's chief
// and worker, team 9's agent, and owner 3's chief — a generated slug that is
// the chief only by its label (resolveChief).
var (
	rnChief   = agents.Agent{ID: 1, Name: "chief", OwnerID: 1, Kind: agents.KindGateway}
	rnWorker  = agents.Agent{ID: 2, Name: "keen-wren", OwnerID: 1, Kind: agents.KindGateway, DisplayName: "#42 · Fix the login bug", DisplayNameSource: agents.NameDispatch}
	rnBlank   = agents.Agent{ID: 3, Name: "calm-heron", OwnerID: 1, Kind: agents.KindGateway, DisplayName: "calm-heron", DisplayNameSource: agents.NameDefault}
	rnChief2  = agents.Agent{ID: 4, Name: "chief-2", OwnerID: 2, Kind: agents.KindGateway}
	rnOthers  = agents.Agent{ID: 5, Name: "bold-lark", OwnerID: 2, Kind: agents.KindGateway, DisplayName: "Their billing work", DisplayNameSource: agents.NameManual}
	rnTeam    = agents.Agent{ID: 6, Name: "steady-finch", OwnerID: 9, Kind: agents.KindGateway, DisplayName: "Team billing", DisplayNameSource: agents.NameManual}
	rnLabel   = agents.Agent{ID: 7, Name: "brisk-owl", OwnerID: 3, Kind: agents.KindGateway, DisplayName: "chief", DisplayNameSource: agents.NameSystem}
	rnPrompt  = "Port the invoice importer to the new schema"
	rnTalking = []agents.ChatMessage{{Role: "user", Content: rnPrompt}, {Role: "assistant", Content: "Reading the importer first."}}
)

type renameFixture struct {
	s     *Server
	focus *memFocus
	ags   *renameAgents
	fm    *fakeMirror
	// asOwner is the chief's door: its owner (user 1), as the agent door
	// builds it (no team memberships).
	asOwner, asOther context.Context
}

// newRenameFixture: owner 1's online window @1 shows conversation focusSID,
// auto-named "Billing migration", whose transcript has a real exchange; the
// window @2 shows no conversation.
func newRenameFixture(t *testing.T) *renameFixture {
	t.Helper()
	sub := focus.MirrorSubject(focusSID)
	store := &memFocus{rows: map[focus.Subject]focus.Focus{
		sub: {Subject: sub, Title: "Fixing the Stripe webhook retry", UpdatedAt: time.Now(), Name: focus.Name{Auto: "Billing migration"}},
	}, history: map[focus.Subject][]focus.HistoryEntry{}}
	fm := &fakeMirror{online: true, interactive: true, windows: claudeWindows(), v2: &fakeMirrorV2{batches: []mirror.Msg{
		{Type: mirror.TypeEvents, Gen: focusSID, Reset: true, Events: []cctranscript.Event{
			{Kind: cctranscript.KindPrompt, Text: "why does the webhook retry twice?"},
			{Kind: cctranscript.KindText, Text: "The retry queue re-enqueues on timeout."},
		}},
		{Type: mirror.TypeEvents, Gen: focusSID, PromptIndex: true},
	}}}
	ags := &renameAgents{rows: []agents.Agent{rnChief, rnWorker, rnBlank, rnChief2, rnOthers, rnTeam, rnLabel},
		msgs: map[int64][]agents.ChatMessage{rnWorker.ID: rnTalking, rnBlank.ID: rnTalking}}
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Notes: noLinkNotes{}, Agents: ags, SessionLiveness: stubLiveness{}, Mirror: fm, Focus: store})
	as := func(uid int64) context.Context {
		return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: authz.RoleMember, Via: authz.ViaAgent})
	}
	return &renameFixture{s: s, focus: store, ags: ags, fm: fm, asOwner: as(1), asOther: as(2)}
}

// renameOut is session_rename's answer.
type renameOut struct {
	Session  string            `json:"session"`
	Previous sessionRenameName `json:"previous"`
	Name     sessionRenameName `json:"name"`
	Changed  bool              `json:"changed"`
	Retitled bool              `json:"retitled"`
	Error    string            `json:"error"`
}

func (f *renameFixture) call(t *testing.T, ctx context.Context, chief agents.Agent, args string) renameOut {
	t.Helper()
	raw := f.s.dispatchAgentTool(ctx, chief, sessionRenameToolName, args)
	var out renameOut
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("session_rename %s: not JSON: %s", args, raw)
	}
	return out
}

func (f *renameFixture) manual() string {
	f.focus.mu.Lock()
	defer f.focus.mu.Unlock()
	return f.focus.rows[focus.MirrorSubject(focusSID)].Name.Manual
}

// TestSessionRenameRenamesAMirroredSessionAndAnAgent: the chief renames a
// mirrored session (by its bare key, and by its mirror: id) and an agent (by
// agent:<id> and agent:<name>); each answer carries the previous name and the
// new one, and what the session is called by the one name rule moves.
func TestSessionRenameRenamesAMirroredSessionAndAnAgent(t *testing.T) {
	f := newRenameFixture(t)
	out := f.call(t, f.asOwner, rnChief, `{"session":"`+focusSID+`","name":"Webhook retry fix"}`)
	want := renameOut{Session: "mirror:" + focusSID, Previous: sessionRenameName{Name: "Billing migration", Source: sessionname.SourceAuto},
		Name: sessionRenameName{Name: "Webhook retry fix", Source: sessionname.SourceManual}, Changed: true}
	if out != want {
		t.Fatalf("mirrored rename answered %+v,\nwant %+v", out, want)
	}
	if got := f.manual(); got != "Webhook retry fix" {
		t.Fatalf("the stored manual name is %q", got)
	}
	// Renaming it back sets the previous name — as a manual name, like any
	// rename (there is no undo that restores an automatic name).
	out = f.call(t, f.asOwner, rnChief, `{"session":"mirror:`+focusSID+`","name":"Billing migration"}`)
	if out.Previous.Name != "Webhook retry fix" || out.Name.Name != "Billing migration" || f.manual() != "Billing migration" {
		t.Fatalf("renaming back answered %+v, stored %q", out, f.manual())
	}

	out = f.call(t, f.asOwner, rnChief, `{"session":"agent:2","name":"Login fix"}`)
	if out.Session != "agent:2" || out.Previous != (sessionRenameName{Name: "#42 · Fix the login bug", Source: sessionname.SourceDispatch}) ||
		out.Name != (sessionRenameName{Name: "Login fix", Source: sessionname.SourceManual}) || !out.Changed {
		t.Fatalf("agent rename by id answered %+v", out)
	}
	if a := f.ags.row(rnWorker.ID); a.DisplayName != "Login fix" || a.DisplayNameSource != agents.NameManual {
		t.Fatalf("the agent's stored name is %q (%s)", a.DisplayName, a.DisplayNameSource)
	}
	out = f.call(t, f.asOwner, rnChief, `{"session":"agent:keen-wren","name":"Login fix two"}`)
	if out.Previous.Name != "Login fix" || out.Name.Name != "Login fix two" || f.ags.row(rnWorker.ID).DisplayName != "Login fix two" {
		t.Fatalf("agent rename by slug answered %+v", out)
	}
	// A name the dialog would refuse is refused the same way, and stores nothing.
	out = f.call(t, f.asOwner, rnChief, `{"session":"agent:2","name":"`+strings.Repeat("x", focus.MaxNameRunes+1)+`"}`)
	if out.Error != sessionRenameBadName || f.ags.row(rnWorker.ID).DisplayName != "Login fix two" {
		t.Fatalf("a 61-character name answered %+v, stored %q", out, f.ags.row(rnWorker.ID).DisplayName)
	}
}

// TestSessionRenameWithNoNameTakesTheCurrentFocusTitle: with no name the
// session is named after its CURRENT focus title when the name bar accepts
// it (focus.Nameable) — for a mirrored session and an agent. Never an older
// history title: a current focus that is no name, or a conversation with no
// real exchange yet, is a clear error asking for a name, and nothing is
// stored.
func TestSessionRenameWithNoNameTakesTheCurrentFocusTitle(t *testing.T) {
	f := newRenameFixture(t)
	out := f.call(t, f.asOwner, rnChief, `{"session":"`+focusSID+`"}`)
	if out.Error != "" || out.Name.Name != "Fixing the Stripe webhook retry" || !out.Retitled || f.manual() != "Fixing the Stripe webhook retry" {
		t.Fatalf("re-titling the mirrored session answered %+v, stored %q", out, f.manual())
	}

	sub := focus.AgentSubject(rnBlank.ID)
	now := time.Now()
	setFocus := func(title string) {
		f.focus.mu.Lock()
		f.focus.rows[sub] = focus.Focus{Subject: sub, Title: title, UpdatedAt: now}
		f.focus.history[sub] = []focus.HistoryEntry{
			{ID: 3, Title: title, CreatedAt: now},
			{ID: 2, Title: "Reading the refund docs", CreatedAt: now.Add(-time.Hour)},
		}
		f.focus.mu.Unlock()
	}
	setFocus("Wiring the refund flow")
	out = f.call(t, f.asOwner, rnChief, `{"session":"agent:3","name":"  "}`)
	if out.Error != "" || out.Name.Name != "Wiring the refund flow" || f.ags.row(rnBlank.ID).DisplayName != "Wiring the refund flow" {
		t.Fatalf("re-titling the agent answered %+v, stored %q", out, f.ags.row(rnBlank.ID).DisplayName)
	}

	// The current focus is no name ("Hi": an opener), though the history
	// holds one that is: an error naming the way out, nothing stored.
	f.ags.mu.Lock()
	f.ags.rows[2].DisplayName, f.ags.rows[2].DisplayNameSource = "calm-heron", agents.NameDefault
	f.ags.mu.Unlock()
	setFocus("Hi")
	if out = f.call(t, f.asOwner, rnChief, `{"session":"agent:3"}`); out.Error != "agent:3's current focus title is not fit to be a name "+
		"(it needs a real exchange and a title of a few plain words): pass name" || f.ags.row(rnBlank.ID).DisplayName != "calm-heron" {
		t.Fatalf("a current focus that is no name answered %+v, stored %q", out, f.ags.row(rnBlank.ID).DisplayName)
	}

	// A title that IS a name, but a conversation with no real exchange yet
	// (an opener): Nameable's other half refuses it.
	setFocus("Wiring the refund flow")
	f.ags.mu.Lock()
	f.ags.msgs[rnBlank.ID] = []agents.ChatMessage{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "Hello! What are we doing?"}}
	f.ags.mu.Unlock()
	if out = f.call(t, f.asOwner, rnChief, `{"session":"agent:3"}`); !strings.Contains(out.Error, "current focus title is not fit to be a name") ||
		f.ags.row(rnBlank.ID).DisplayName != "calm-heron" {
		t.Fatalf("a conversation with no real exchange answered %+v, stored %q", out, f.ags.row(rnBlank.ID).DisplayName)
	}
}

// TestSessionRenameRefusesASessionItsOwnerCannotRename: another owner's
// agent (by id and by name) and a mirrored session only another owner's
// window shows are refused exactly as a session that does not exist, and
// nothing of theirs is written; a TEAM's chief is neither offered the tool
// nor served it.
func TestSessionRenameRefusesASessionItsOwnerCannotRename(t *testing.T) {
	f := newRenameFixture(t)
	for _, ref := range []string{"agent:5", "agent:bold-lark", "agent:999"} {
		out := f.call(t, f.asOwner, rnChief, `{"session":"`+ref+`","name":"Mine now"}`)
		if want := strings.Replace(sessionRenameNotTheirs, "%s", ref, 1); out.Error != want {
			t.Errorf("%s answered %+v, want the refusal %q", ref, out, want)
		}
	}
	if a := f.ags.row(rnOthers.ID); a.DisplayName != "Their billing work" {
		t.Fatalf("another owner's agent was renamed to %q", a.DisplayName)
	}
	// Owner 2's chief cannot rename owner 1's mirrored session.
	out := f.call(t, f.asOther, rnChief2, `{"session":"`+focusSID+`","name":"Mine now"}`)
	if want := strings.Replace(sessionRenameNotTheirs, "%s", focusSID, 1); out.Error != want || f.manual() != "" {
		t.Fatalf("another owner's mirrored session answered %+v (manual %q), want the refusal %q", out, f.manual(), want)
	}
	// Control: the same calls as the owner's own chief are served.
	if out := f.call(t, f.asOwner, rnChief, `{"session":"`+focusSID+`","name":"Mine now"}`); out.Error != "" || f.manual() != "Mine now" {
		t.Fatalf("control: the owner's chief was refused its own session: %+v", out)
	}

	// A team's chief: the team acting principal (its owner IS a team).
	asTeam := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 2, Role: authz.RoleMember, Via: authz.ViaAgent, Team: true})
	for _, d := range f.s.AgentToolDefsFor(asTeam, rnChief2) {
		if d.Name == sessionRenameToolName {
			t.Fatal("a team's chief is offered session_rename")
		}
	}
	if out := f.call(t, asTeam, rnChief2, `{"session":"agent:5","name":"Team name"}`); out.Error != sessionRenameTeam ||
		f.ags.row(rnOthers.ID).DisplayName != "Their billing work" {
		t.Fatalf("a team's chief calling it answered %+v, stored %q", out, f.ags.row(rnOthers.ID).DisplayName)
	}
}

// TestAnOrdinaryAgentIsNotOfferedSessionRename: the owner's chief is offered
// session_rename on both transports; a worker of the same owner is offered it
// on neither, and its call by name is refused without writing anything.
func TestAnOrdinaryAgentIsNotOfferedSessionRename(t *testing.T) {
	f := newRenameFixture(t)
	offered := func(defs []agents.ToolDef) bool {
		for _, d := range defs {
			if d.Name == sessionRenameToolName {
				return true
			}
		}
		return false
	}
	if !offered(f.s.AgentToolDefsFor(f.asOwner, rnChief)) || !offered(f.s.MCPToolDefsFor(f.asOwner, rnChief)) {
		t.Fatal("control: the chief is not offered session_rename")
	}
	if offered(f.s.AgentToolDefsFor(f.asOwner, rnWorker)) || offered(f.s.MCPToolDefsFor(f.asOwner, rnWorker)) {
		t.Fatal("a worker is offered session_rename")
	}
	raw := f.s.dispatchAgentTool(f.asOwner, rnWorker, sessionRenameToolName, `{"session":"`+focusSID+`","name":"Worker name"}`)
	if raw != toolErr("%s is available to your owner's chief agent only", sessionRenameToolName) || f.manual() != "" {
		t.Fatalf("a worker's call answered %s, stored %q", raw, f.manual())
	}
}

// TestTheRenameRouteAndTheToolStoreTheSameName is the SEAM: the browser's
// rename route and session_rename, handed the same name for the same
// session, store the same thing and leave the session called the same by
// the one name rule (what the sidebar and the switcher draw) — for a
// mirrored session and for an agent. Each case includes the one input the
// two could most easily disagree on: the automatic name the session already
// has, which is NOT a rename.
func TestTheRenameRouteAndTheToolStoreTheSameName(t *testing.T) {
	for _, name := range []string{"Billing migration", "  Webhook   retry\tfix  ", "Fixing the Stripe webhook retry"} {
		route, tool := newRenameFixture(t), newRenameFixture(t)
		rec := pinPost(t, route.s, route.s.Handler(), ui.SessionNamePath, url.Values{"host": {"ws"}, "session": {"main"},
			"window": {"@1"}, "name": {name}}, false)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%q: the route answered %d %s", name, rec.Code, rec.Body)
		}
		if out := tool.call(t, tool.asOwner, rnChief, `{"session":"`+focusSID+`","name":`+strconv.Quote(name)+`}`); out.Error != "" {
			t.Fatalf("%q: the tool answered %+v", name, out)
		}
		rs, ts := route.focus.rows[focus.MirrorSubject(focusSID)].Name, tool.focus.rows[focus.MirrorSubject(focusSID)].Name
		if rs.Manual != ts.Manual || rs.Auto != ts.Auto {
			t.Errorf("%q: the route stored %+v, the tool %+v", name, rs, ts)
		}
		e, _ := route.s.mirrorFocusEntryFor(route.asOwner, focusSID)
		if rn, tn := route.s.mirrorName(route.asOwner, e), tool.s.mirrorName(tool.asOwner, e); rn != tn {
			t.Errorf("%q: the route leaves it called %+v, the tool %+v", name, rn, tn)
		}
	}
	for _, name := range []string{"#42 · Fix the login bug", "  Login   fix  "} {
		route, tool := newRenameFixture(t), newRenameFixture(t)
		rec := pinPost(t, route.s, route.s.Handler(), "/agents/2/name", url.Values{"name": {name}}, false)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%q: the agent route answered %d %s", name, rec.Code, rec.Body)
		}
		if out := tool.call(t, tool.asOwner, rnChief, `{"session":"agent:2","name":`+strconv.Quote(name)+`}`); out.Error != "" {
			t.Fatalf("%q: the tool answered %+v", name, out)
		}
		ra, ta := route.ags.row(rnWorker.ID), tool.ags.row(rnWorker.ID)
		if ra.DisplayName != ta.DisplayName || ra.DisplayNameSource != ta.DisplayNameSource {
			t.Errorf("%q: the route stored %q (%s), the tool %q (%s)", name, ra.DisplayName, ra.DisplayNameSource, ta.DisplayName, ta.DisplayNameSource)
		}
		if rn, tn := route.s.agentName(route.asOwner, ra), tool.s.agentName(tool.asOwner, ta); rn != tn {
			t.Errorf("%q: the route leaves it called %+v, the tool %+v", name, rn, tn)
		}
	}
}

// renameWriters are the only functions in this package that call a session
// name's store writers (Focus.SetManualName, Agents.SetDisplayName).
var renameWriters = []string{
	"session_rename.go Server.renameAgent",
	"session_rename.go Server.renameMirror",
}

// TestTheRenameWritersAreLedgered pins the one-writer rule structurally:
// exactly renameWriters call SetManualName or SetDisplayName — a second
// writer (a route, a tool) fails it whichever way it was added. A positive
// control proves the walk sees a call.
func TestTheRenameWritersAreLedgered(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		for _, fn := range nameLedgerCallers(t, path, func(c *ast.CallExpr) bool {
			sel, ok := c.Fun.(*ast.SelectorExpr)
			return ok && (sel.Sel.Name == "SetManualName" || sel.Sel.Name == "SetDisplayName")
		}) {
			got[path+" "+fn] = true
		}
	}
	if !got["session_rename.go Server.renameMirror"] {
		t.Fatalf("positive control FAILED: the walk did not see renameMirror's SetManualName (found %v)", got)
	}
	var keys []string
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, "\n") != strings.Join(renameWriters, "\n") {
		t.Errorf("callers of SetManualName / SetDisplayName:\n  got  %v\n  want %v\nA rename goes through renameMirror / renameAgent, "+
			"which the routes and session_rename share.", keys, renameWriters)
	}
}

// renameAudit is a users store that records audit rows (personalAuditor).
type renameAudit struct {
	users.Store
	mu   sync.Mutex
	rows []renameAuditRow
}

type renameAuditRow struct {
	by             users.Actor
	action, object string
	detail         map[string]any
}

func (u *renameAudit) Audit(_ context.Context, by users.Actor, action, object string, detail map[string]any) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rows = append(u.rows, renameAuditRow{by, action, object, detail})
	return nil
}

// TestAChiefRenameIsAudited: a rename the chief made writes one audit_log
// row on its owner's account naming the chief's agent and the session, never
// the names; a call that changed nothing writes none.
func TestAChiefRenameIsAudited(t *testing.T) {
	f := newRenameFixture(t)
	au := &renameAudit{}
	f.s.ext.Users = au
	f.call(t, f.asOwner, rnChief, `{"session":"agent:2","name":"Login fix"}`)
	f.call(t, f.asOwner, rnChief, `{"session":"agent:2","name":"Login fix"}`) // its name already: manual, so stored again
	f.call(t, f.asOwner, rnChief, `{"session":"`+focusSID+`","name":"Billing migration"}`)
	if len(au.rows) != 2 {
		t.Fatalf("%d audit rows, want 2 (the agent's twice; the unchanged auto name none): %+v", len(au.rows), au.rows)
	}
	r := au.rows[0]
	want := map[string]any{"chief_agent": "chief", "chief_agent_id": int64(1), "owner": int64(1), "source_before": "dispatch", "source_after": "manual",
		"door": "agent"}
	checkRow := func(what string, r renameAuditRow, object string, want map[string]any) {
		t.Helper()
		if r.by != (users.Actor{UserID: 1, Via: authz.ViaAgent}) || r.action != "chief.session.rename" || r.object != object || len(r.detail) != len(want) {
			t.Fatalf("%s: audit row %+v", what, r)
		}
		for k, v := range want {
			if r.detail[k] != v {
				t.Errorf("%s: audit detail %s = %v, want %v", what, k, r.detail[k], v)
			}
		}
	}
	checkRow("the agent door", r, "agent:2", want)

	// A chief turn started from the owner's browser chat runs under the
	// browser's principal (Via session): the row still says the chief acted
	// (Via agent), and records the door it came through.
	asBrowser := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession})
	f.call(t, asBrowser, rnChief, `{"session":"agent:3","name":"Refund flow"}`)
	if len(au.rows) != 3 {
		t.Fatalf("%d audit rows after the browser turn's rename, want 3", len(au.rows))
	}
	want = map[string]any{"chief_agent": "chief", "chief_agent_id": int64(1), "owner": int64(1), "source_before": "fallback", "source_after": "manual",
		"door": "session"}
	checkRow("a browser turn", au.rows[2], "agent:3", want)
}

// TestSessionRenameCannotMakeAnyAgentTheChief: the chief is found by its
// label (resolveChief: the lowest-id agent labelled "chief"), so a rename to
// that label — in any case, with the store's own cleaning — would make a
// worker the chief and hand it every chief-only tool. It is refused, and the
// worker stays a worker.
func TestSessionRenameCannotMakeAnyAgentTheChief(t *testing.T) {
	f := newRenameFixture(t)
	for _, name := range []string{"chief", "  Chief ", "CHIEF"} {
		out := f.call(t, f.asOwner, rnChief, `{"session":"agent:2","name":`+strconv.Quote(name)+`}`)
		if out.Error != sessionRenameChiefLabel {
			t.Errorf("renaming a worker to %q answered %+v, want the refusal %q", name, out, sessionRenameChiefLabel)
		}
	}
	if a := f.ags.row(rnWorker.ID); a.DisplayName != rnWorker.DisplayName {
		t.Fatalf("the worker was renamed to %q", a.DisplayName)
	}
	for _, d := range f.s.AgentToolDefsFor(f.asOwner, rnWorker) {
		if d.Name == askOwnerTool {
			t.Fatal("the worker is offered the chief-only ask_owner: it became the chief")
		}
	}
	// A mirrored session is never the chief, but the label is refused there
	// too: one rule for the tool.
	if out := f.call(t, f.asOwner, rnChief, `{"session":"`+focusSID+`","name":"chief"}`); out.Error != sessionRenameChiefLabel || f.manual() != "" {
		t.Fatalf("a mirrored session named chief answered %+v (manual %q)", out, f.manual())
	}
}

// TestSessionRenameRefusesTheChiefItself: renaming the agent the chief
// predicate calls the chief would, for a chief that is the chief only by its
// label, leave its owner with no chief. Refused — the reserved slug's chief
// and the labelled one alike — and the chief still resolves.
func TestSessionRenameRefusesTheChiefItself(t *testing.T) {
	f := newRenameFixture(t)
	as3 := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 3, Role: authz.RoleMember, Via: authz.ViaAgent})
	if out := f.call(t, as3, rnLabel, `{"session":"agent:7","name":"Jarvis"}`); out.Error != sessionRenameTheChief {
		t.Fatalf("the labelled chief renaming itself answered %+v, want the refusal %q", out, sessionRenameTheChief)
	}
	list, _ := f.ags.List(as3)
	if c, ok := resolveChief(list); !ok || c.ID != rnLabel.ID {
		t.Fatalf("after the refused rename the owner's chief resolves to %+v (%v)", c, ok)
	}
	if out := f.call(t, f.asOwner, rnChief, `{"session":"agent:chief","name":"Jarvis"}`); out.Error != sessionRenameTheChief {
		t.Fatalf("the reserved-slug chief renaming itself answered %+v", out)
	}
}

// TestSessionRenameRefusesATeamAgentFromABrowserTurn: a chief turn started
// from its owner's browser chat runs under the person's browser principal,
// WITH team memberships, so row-level security shows it the team's agents.
// The rename route refuses a team agent to every role (teamAgentRefused); so
// does the tool, by the one rule for a person acting on an agent they do not
// own (memberOnTeamAgent).
func TestSessionRenameRefusesATeamAgentFromABrowserTurn(t *testing.T) {
	f := newRenameFixture(t)
	asBrowser := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession,
		Teams: authz.Memberships("9:manager")})
	if _, err := f.ags.Get(asBrowser, rnTeam.ID); err != nil {
		t.Fatalf("control: the browser principal does not see the team agent (%v): the case is vacuous", err)
	}
	out := f.call(t, asBrowser, rnChief, `{"session":"agent:6","name":"Mine now"}`)
	if want := strings.Replace(sessionRenameNotTheirs, "%s", "agent:6", 1); out.Error != want {
		t.Fatalf("a team agent from a browser turn answered %+v, want the refusal %q", out, want)
	}
	if a := f.ags.row(rnTeam.ID); a.DisplayName != "Team billing" {
		t.Fatalf("the team agent was renamed to %q", a.DisplayName)
	}
	// Control: the owner's own agent, from the same turn, is served.
	if out := f.call(t, asBrowser, rnChief, `{"session":"agent:2","name":"Login fix"}`); out.Error != "" {
		t.Fatalf("control: the owner's own agent from a browser turn answered %+v", out)
	}
}

// TestSavingALongDispatchNameUnchangedIsNotARename: a task name longer than a
// typed name may be (95 characters) saved unchanged — the dialog's prefill —
// is no rename on the route or through the tool, as before the shared
// writer: not a 400 for its length.
func TestSavingALongDispatchNameUnchangedIsNotARename(t *testing.T) {
	long := "#42 · " + strings.Repeat("Fix the login bug ", 5)[:89]
	if n := len([]rune(long)); n != 95 {
		t.Fatalf("fixture: the name is %d runes, want 95", n)
	}
	for _, via := range []string{"route", "tool"} {
		f := newRenameFixture(t)
		f.ags.mu.Lock()
		f.ags.rows[1].DisplayName = long
		f.ags.mu.Unlock()
		if via == "route" {
			if rec := pinPost(t, f.s, f.s.Handler(), "/agents/2/name", url.Values{"name": {long}}, false); rec.Code != http.StatusSeeOther {
				t.Fatalf("route: saving the long task name unchanged answered %d %s", rec.Code, rec.Body)
			}
		} else if out := f.call(t, f.asOwner, rnChief, `{"session":"agent:2","name":`+strconv.Quote(long)+`}`); out.Error != "" || out.Changed {
			t.Fatalf("tool: the long task name unchanged answered %+v", out)
		}
		if a := f.ags.row(rnWorker.ID); a.DisplayName != long || a.DisplayNameSource != agents.NameDispatch {
			t.Fatalf("%s: the task name became %q (%s)", via, a.DisplayName, a.DisplayNameSource)
		}
	}
}

// TestSessionRenameAnswersNoUndo: the answer carries the previous name, but
// no "undo" — renaming back sets a manual name, which is not an undo.
func TestSessionRenameAnswersNoUndo(t *testing.T) {
	f := newRenameFixture(t)
	raw := f.s.dispatchAgentTool(f.asOwner, rnChief, sessionRenameToolName, `{"session":"`+focusSID+`","name":"Webhook retry fix"}`)
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := "changed name previous retitled session"; strings.Join(keys, " ") != want {
		t.Fatalf("the answer's keys are %v, want exactly %s", keys, want)
	}
}

// TestAnUnreadableAgentIsNotCalledSomeoneElses: a failed read of the agent
// is answered as a failed read, not as "not one of your owner's sessions".
func TestAnUnreadableAgentIsNotCalledSomeoneElses(t *testing.T) {
	f := newRenameFixture(t)
	f.ags.getErr = errors.New("connection reset")
	out := f.call(t, f.asOwner, rnChief, `{"session":"agent:2","name":"Login fix"}`)
	if want := strings.Replace(sessionRenameUnreadable, "%s", "agent:2", 1); out.Error != want {
		t.Fatalf("an unreadable agent answered %+v, want %q", out, want)
	}
}
