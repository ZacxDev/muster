package mirrorhost

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// ocSpawn is a finished call of opencode's subagent tool that started session child.
func ocSpawn(id, child string) map[string]any {
	c := ocTool(id, "subagent", "completed", map[string]any{"agent": "explore", "description": "map the code", "prompt": "p"})
	c["state"].(map[string]any)["metadata"] = map[string]any{"sessionID": child, "status": "running"}
	return c
}

// TestAnOpenCodeSessionsSubagentsAreItsCards, through the real client and a fake server:
// a call's card gets what the session it started does, running, done and failed. A call
// that names a session of another parent gets no card, its steps are shown to nobody, and
// what an agent said is redacted before it is cut. Every request is a GET.
func TestAnOpenCodeSessionsSubagentsAreItsCards(t *testing.T) {
	const sid, child, foreign = "ses_fixtureA", "ses_fixtureChild", "ses_fixtureForeign"
	const secret = "hunter2hunter2hunter2hunter2"
	srv, src := ocServer(t, map[string]string{sid: "Fix the flaky fixture", "ses_fixtureB": "Another one"})
	srv.PutSession(child, "map", sid)
	srv.PutSession(foreign, "not yours", "ses_fixtureB")
	srv.PutMessage(foreign, ocAssistant("msg_f1", 5, ocText("not this window's")))
	srv.PutMessage(child, ocUser("msg_c0", 1700000000000, "go"))
	srv.PutMessage(sid, ocUser("msg_01", 1700000000001, "look around"))
	srv.PutMessage(sid, ocAssistant("msg_02", 5, ocSpawn("call_1", child), ocSpawn("call_2", foreign)))
	_ = src.state()
	waitUntil(t, "the event stream", func() bool { s, _ := src.status("x"); return s != "" })
	srv.SetStatus(child, "busy")
	d := newDrivenMuster(t)
	d.run(t, NoShrink(ocBackend{&windowsBackend{windows: []WindowInfo{ocWindowInfo(src, "OC | Fix the flaky fixture")}}, src}), nil, true)
	d.send(t, mirror.Msg{Type: mirror.TypeWatch, ID: 4, Session: "o", Window: "@7"})
	card := func(state string) mirror.Subagent {
		t.Helper()
		waitUntil(t, "the card, "+state, func() bool { l := lastAgents(d); return len(l) == 1 && l[0].State == state })
		return lastAgents(d)[0]
	}
	if got := card("running"); got.Agent != child || got.ToolID != "call_1" || got.Type != "explore" || got.Description != "map the code" || got.Started <= 0 {
		t.Errorf("the card: %+v", got)
	}
	if !d.of(mirror.TypeEvents)[0].SubagentList {
		t.Error("the first batch does not say that this host reports subagents")
	}
	srv.PutMessage(child, ocAssistant("msg_c1", 1700000000009, ocTool("call_9", "read", "completed", map[string]any{"filePath": "/srv/fixture/a.go"}),
		ocText(strings.Repeat("word ", 33)+"postgres://app:"+secret+"@db.example/x")))
	srv.SetStatus(child, "idle")
	if got := card("done"); strings.Contains(got.Last, "hunter2") || !strings.HasPrefix(got.Last, "word word") || got.Updated != 1700000000009 {
		t.Errorf("the finished card: %+v", got)
	}
	srv.PutMessage(child, map[string]any{"id": "msg_c2", "type": "idle", "outcome": "failed", "time": map[string]any{"created": 1700000000010}})
	card("failed")

	tail := func(id uint32, agent string) mirror.Msg {
		t.Helper()
		d.send(t, mirror.Msg{Type: mirror.TypeSubagentTail, ID: id, Session: "o", Window: "@7", Agent: agent})
		var out mirror.Msg
		waitUntil(t, "the steps", func() bool {
			ms := d.of(mirror.TypeSubagentTailed)
			i := slices.IndexFunc(ms, func(m mirror.Msg) bool { return m.ID == id })
			if i >= 0 {
				out = ms[i]
			}
			return i >= 0
		})
		return out
	}
	got := tail(41, child)
	if got.Tail == nil || len(got.Tail.Steps) != 3 || got.Tail.Steps[0].Tool != "read" || got.Tail.Steps[0].Text != "/srv/fixture/a.go" ||
		strings.Contains(fmt.Sprint(got.Tail.Steps), "hunter2") || got.Tail.Steps[2].Text != "The turn failed." {
		t.Errorf("its steps: %+v (%s)", got.Tail, got.Error)
	}
	// 🔴 Only this session's agents, whatever id is asked for.
	for i, id := range []string{foreign, "ses_fixtureB", sid, "ses_none"} {
		if got := tail(uint32(50+i), id); got.Tail != nil || got.Error != "this session has no subagent "+id {
			t.Errorf("the steps of %s: %+v (%s)", id, got.Tail, got.Error)
		}
	}
	for _, r := range srv.Requests() {
		if r.Method != "GET" {
			t.Fatalf("the host sent %s %s", r.Method, r.Path)
		}
	}
}

// TestAnOpenCodeAgentsTypeAndDescriptionAreRedacted: the model wrote both.
func TestAnOpenCodeAgentsTypeAndDescriptionAreRedacted(t *testing.T) {
	kind, about := "gh"+"p_"+strings.Repeat("a1B2", 9), "gh"+"p_"+strings.Repeat("c3D4", 9)
	a := newOpenCodeAgents(nil, "ses_fixtureA")
	a.observe(ocMsgs(t, `{"type":"assistant","content":[{"type":"tool","id":"call_1","name":"subagent","state":{"status":"completed","input":{"agent":"`+kind+
		`","description":"`+about+`"},"metadata":{"sessionID":"ses_fixtureChild"}}}]}`))
	if len(a.calls) != 1 || a.calls[0].kind != "«redacted»" || a.calls[0].description != "«redacted»" {
		t.Errorf("the call: %+v", a.calls)
	}
}

// TestAHostReadsSubagentsExactlyWhereTheServerDrawsThem: a runtime other than Claude Code
// shows an agent's steps on the host exactly when the server's table names its tool.
func TestAHostReadsSubagentsExactlyWhereTheServerDrawsThem(t *testing.T) {
	for name, r := range hostRuntimesBySpec(t) {
		spec, _ := mirror.LookupRuntime(name)
		if _, ok := r.(subagentReader); ok != (spec.SubagentTool != "") {
			t.Errorf("%s: the host reads subagents %v, the server's tool is %q", name, ok, spec.SubagentTool)
		}
	}
	for tool, want := range map[string]bool{"Agent": true, "Task": true, "spawn_agent": true, "subagent": true, "send_message": false, "": false} {
		if got := mirror.IsSubagentTool(tool); got != want {
			t.Errorf("%q starts a subagent: %v, want %v", tool, got, want)
		}
	}
}
