package api

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
)

// unreadableSpawns is a host-spawn store whose session read fails.
type unreadableSpawns struct{ officers.HostSpawnStore }

func (unreadableSpawns) HostSpawnForSession(context.Context, string, string) (officers.HostSpawn, error) {
	return officers.HostSpawn{}, errors.New("the spawn store is down")
}

// TestAHostOfficersSessionIsNeverWidenedToTheBoard: a session the officer
// spawn record names (a host officer's instance, which the mirror door did not
// bind to its agent row) keeps the narrow scope, and so does every session
// while that record cannot be read. CONTROL: a readable record naming no spawn
// widens it.
func TestAHostOfficersSessionIsNeverWidenedToTheBoard(t *testing.T) {
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Notes: everyOwnersNotes{}})
	spawns := officers.NewMemHostSpawnStore()
	s.officerRT = &officerRuntime{hostSpawns: spawns}
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
	c := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: focusSID, Label: "s"}}
	if sc, err := s.taskScopeOf(ctx, c); err != nil || !sc.all {
		t.Fatalf("CONTROL: no spawn recorded: scope %+v %v, want the board", sc, err)
	}
	sp, err := spawns.InsertHostSpawn(ctx, "watcher", "watcher-1", "ws", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := spawns.RecordHostSpawnWindow(ctx, sp.ID, "ws", "@4", focusSID); err != nil {
		t.Fatal(err)
	}
	if sc, err := s.taskScopeOf(ctx, c); err != nil || sc.all {
		t.Fatalf("an officer's spawned session: scope %+v %v, want the narrow one", sc, err)
	}
	s.officerRT.hostSpawns = unreadableSpawns{spawns}
	if sc, err := s.taskScopeOf(ctx, c); err != nil || sc.all {
		t.Fatalf("an unreadable spawn record: scope %+v %v, want the narrow one", sc, err)
	}
}

// everyOwnersNotes is a task store with NO row-level security: it answers
// every owner's rows to anyone, as the database would with its policies off.
// What it tests is the owner check taskScope.owner makes in code.
type everyOwnersNotes struct {
	notes.Store
	rows  []notes.Note
	links []notes.TaskLink
}

func (s everyOwnersNotes) TasksForSession(context.Context, string) ([]notes.TaskLink, error) {
	return s.links, nil
}

func (s everyOwnersNotes) ListSummaries(context.Context) ([]notes.Note, error) { return s.rows, nil }

func (s everyOwnersNotes) Get(_ context.Context, id int64) (notes.Note, error) {
	for _, n := range s.rows {
		if n.ID == id {
			return n, nil
		}
	}
	return notes.Note{}, pgx.ErrNoRows
}

// TestAnOwnersBoardIsThatOwnersTasksEvenWithoutRowLevelSecurity: a mirrored
// session's board is its owner's tasks, checked in code — with a store that
// answers another owner's task too, tasks_list leaves it out and task_get
// answers it as missing. The control: the owner's own task is listed and read.
func TestAnOwnersBoardIsThatOwnersTasksEvenWithoutRowLevelSecurity(t *testing.T) {
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	now := time.Now()
	s.UseExtensions(Extensions{Notes: everyOwnersNotes{rows: []notes.Note{
		{ID: 501, OwnerID: 7, Title: "mine", Status: notes.StatusOpen, UpdatedAt: now},
		{ID: 502, OwnerID: 8, Title: "theirs", Status: notes.StatusOpen, UpdatedAt: now},
	}}})
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
	c := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: focusSID, Label: "s"}}
	sc, err := s.taskScopeOf(ctx, c)
	if err != nil || !sc.all || sc.owner != 7 {
		t.Fatalf("scope %+v %v, want owner 7's board", sc, err)
	}
	ids := listedIDs(t, s.toolTasksList(ctx, c, `{}`))
	if len(ids) != 1 || ids[0] != 501 {
		t.Fatalf("tasks_list = %v, want only the owner's [501]", ids)
	}
	if text := s.toolTaskGet(ctx, c, `{"id": 502}`); text != `{"error":"no such task: 502"}` {
		t.Fatalf("task_get on another owner's task: %s", text)
	}
	if text := s.toolTaskGet(ctx, c, `{"id": 501}`); isToolErr(text) {
		t.Fatalf("CONTROL: task_get on the owner's task: %s", text)
	}
}

// TestAnOwnersBoardListsTheSessionsOwnTasksFirst: on a board past the list's
// cap, the task the calling session is linked to — the OLDEST here — is
// listed first, marked mine, so the cap never drops it.
func TestAnOwnersBoardListsTheSessionsOwnTasksFirst(t *testing.T) {
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	now := time.Now()
	var rows []notes.Note
	for i := 0; i < tasksListMax+5; i++ {
		rows = append(rows, notes.Note{ID: int64(1000 + i), OwnerID: 7, Title: "t", Status: notes.StatusOpen, UpdatedAt: now.Add(time.Duration(i) * time.Minute)})
	}
	s.UseExtensions(Extensions{Notes: everyOwnersNotes{rows: rows, links: []notes.TaskLink{{NoteID: 1000, Role: notes.RoleWorked}}}})
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
	c := toolCaller{asker: attention.Asker{MirrorHost: "ws", MirrorSession: focusSID, Label: "s"}}
	text := s.toolTasksList(ctx, c, `{}`)
	ids := listedIDs(t, text)
	if len(ids) != tasksListMax || ids[0] != 1000 || strings.Count(text, `"mine":true`) != 1 {
		t.Fatalf("tasks_list (%d rows) starts %v: want the session's own task 1000 first, the one marked mine: %s", len(ids), ids[:3], text)
	}
}
