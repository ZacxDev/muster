package api

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
)

// THE TASK TOOLS' SCOPE WITHOUT THE CHIEF (taskScopeOf): one of the owner's own
// mirrored sessions works the owner's whole board, whatever the chief's state;
// a session muster started, a dispatched agent and a chief its owner turned
// off do not. Over a real Postgres.

// boardTask files a task of uid's, removed at the end of the test.
func boardTask(t *testing.T, f *attnFixture, uid int64, title string) notes.Note {
	t.Helper()
	n, err := f.notes.Create(asUser(uid), notes.Note{Title: title, Body: title, Status: notes.StatusOpen})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM notes WHERE id = $1`, n.ID)
	})
	return n
}

// listedIDs is a tasks_list answer's ids.
func listedIDs(t *testing.T, text string) []int64 {
	t.Helper()
	var out struct{ Tasks []struct{ ID int64 } }
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("tasks_list: %v: %s", err, text)
	}
	var ids []int64
	for _, tk := range out.Tasks {
		ids = append(ids, tk.ID)
	}
	return ids
}

// TestAMirroredOpenCodeSessionWorksItsOwnersWholeBoard: an opencode session
// is one of the owner's own sessions too — it lists and comments on a task no
// session of its created, and never sees another owner's.
func TestAMirroredOpenCodeSessionWorksItsOwnersWholeBoard(t *testing.T) {
	f, ws := newOpenCodeMirrorFixture(t)
	mine := boardTask(t, f, 1, "oc board mine")
	theirs := boardTask(t, f, f.member, "oc board theirs")
	call := func(name string, args map[string]any) string {
		t.Helper()
		_, r, body := f.mirrorRPC(t, mirrorAsOpenCode(ws, "opencode:ses_launch"), mcpToolCall(name, args))
		if r == nil {
			t.Fatalf("%s: %s", name, body)
		}
		text, _ := toolText(t, r)
		return text
	}
	ids := listedIDs(t, call(tasksListTool, map[string]any{}))
	if !slices.Contains(ids, mine.ID) || slices.Contains(ids, theirs.ID) {
		t.Fatalf("opencode tasks_list = %v: want the owner's %d, never another owner's %d", ids, mine.ID, theirs.ID)
	}
	if text := call(taskCommentTool, map[string]any{"id": mine.ID, "body": "from opencode"}); !json.Valid([]byte(text)) || isToolErr(text) {
		t.Fatalf("opencode comment on the owner's task: %s", text)
	}
	if text := call(taskCommentTool, map[string]any{"id": theirs.ID, "body": "x"}); text != `{"error":"no such task: `+itoa(theirs.ID)+`"}` {
		t.Fatalf("opencode comment on another owner's task: %s", text)
	}
}

// TestASessionMusterStartedKeepsItsNarrowTaskScope: a session the server
// recorded as a host dispatch's is no owner's own session — it reaches only
// the tasks it created (and its running dispatch's), never the board — while
// the owner's own window on the same host reaches the board. A team host's
// principal is never widened either, nor any principal but the owner's mirror door.
func TestASessionMusterStartedKeepsItsNarrowTaskScope(t *testing.T) {
	f := newSpawnFixture(t, false, false)
	f.recordDispatch(t, spawnSID, "@9", "ended", 0) // ended: no dispatch task in scope
	owner := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	spawned := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: spawnSID, Label: "s"}, mirrorWindow: "@9"}
	own := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: focusSID, Label: "s"}, mirrorWindow: "@1"}
	sc, err := f.srv.taskScopeOf(owner, spawned)
	if err != nil || sc.all || len(sc.ids) != 0 {
		t.Fatalf("a session muster started: scope %+v %v, want no task", sc, err)
	}
	// An opencode session muster started: its dispatch records the BARE id,
	// its key carries the runtime's prefix — still read as muster's own.
	f.recordDispatch(t, "ses_spawned", "@8", "ended", 0)
	ocSpawned := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: "opencode:ses_spawned", Label: "oc"}}
	if sc, err := f.srv.taskScopeOf(owner, ocSpawned); err != nil || sc.all {
		t.Fatalf("an opencode session muster started: scope %+v %v, want the narrow one", sc, err)
	}
	sc, err = f.srv.taskScopeOf(owner, own)
	if err != nil || !sc.all || sc.owner != 1 {
		t.Fatalf("CONTROL: the owner's own window: scope %+v %v, want the owner's board", sc, err)
	}
	// The same own window through a principal that is not the owner's own
	// mirror door: never the board.
	for name, ctx := range map[string]context.Context{
		"a browser session": authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession}),
		"system":            authz.System(context.Background()),
		// a team host's token acts as the team: a team's board is not widened
		"a team host": authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaMirrorHost, Team: true}),
	} {
		if sc, err := f.srv.taskScopeOf(ctx, own); err != nil || sc.all {
			t.Errorf("%s: scope %+v %v, want the narrow one", name, sc, err)
		}
	}
}

// TestAChiefTurnedOffHasNoBoardScope: a chief its owner turned off — still
// running — reaches only what any agent reaches (its own task: none), not the
// board. CONTROL: turned on again, the same call lists the board.
func TestAChiefTurnedOffHasNoBoardScope(t *testing.T) {
	f, _, _, _ := newMirrorMCPFixture(t)
	n := boardTask(t, f, f.member, "chief board task")
	prefs := &memChiefPrefs{}
	f.srv.ext.ChiefPrefs = prefs
	list := func() []int64 {
		t.Helper()
		text, isErr, rpc := f.tool(t, f.chiefTok, tasksListTool, map[string]any{})
		if rpc != nil || isErr {
			t.Fatalf("tasks_list: %+v %s", rpc, text)
		}
		return listedIDs(t, text)
	}
	_ = prefs.SetEnabled(context.Background(), f.member, true)
	if ids := list(); !slices.Contains(ids, n.ID) {
		t.Fatalf("CONTROL: the chief on lists %v, want its owner's task %d", ids, n.ID)
	}
	_ = prefs.SetEnabled(context.Background(), f.member, false)
	if ids := list(); len(ids) != 0 {
		t.Fatalf("a chief turned off lists %v, want nothing", ids)
	}
	if text, _, _ := f.tool(t, f.chiefTok, taskGetTool, map[string]any{"id": n.ID}); text != `{"error":"no such task: `+itoa(n.ID)+`"}` {
		t.Fatalf("a chief turned off reads task %d: %s", n.ID, text)
	}
}
