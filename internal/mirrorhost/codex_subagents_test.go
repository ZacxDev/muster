package mirrorhost

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/mirror"
)

// agentLog is the session file of agent id beside l, in another day's directory, whose
// first record says that parent spawned it.
func agentLog(t *testing.T, l *codexLog, id, parent, name string) *codexLog {
	t.Helper()
	sessions := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(l.path))))
	dir := filepath.Join(sessions, "2026", "01", "03")
	must(t, os.MkdirAll(dir, 0o755))
	a := &codexLog{t: t, path: filepath.Join(dir, "rollout-2026-01-03T00-00-00-"+id+".jsonl")}
	must(t, os.WriteFile(a.path, nil, 0o644))
	return a.add("session_meta", fmt.Sprintf(`{"id":%q,"cwd":"/work/a","thread_source":"subagent","parent_thread_id":%q,"agent_nickname":"Ada","agent_path":%q}`,
		id, parent, "/root/"+name))
}

func (l *codexLog) spawned(call, id, name string) *codexLog {
	return l.item(fmt.Sprintf(`{"type":"SubAgentActivity","id":%q,"kind":"started","agent_thread_id":%q,"agent_path":%q}`, call, id, "/root/"+name))
}

// ran is a finished command.
func (l *codexLog) ran(id, command string) *codexLog {
	return l.item(fmt.Sprintf(`{"type":"CommandExecution","id":%q,"command":["bash","-lc",%q],"exit_code":0,"status":"completed"}`, id, command))
}

// lastAgents is the newest subagent list d's host sent.
func lastAgents(d *drivenMuster) []mirror.Subagent {
	var out []mirror.Subagent
	for _, m := range d.of(mirror.TypeEvents) {
		if m.SubagentList && !m.Reset {
			out = m.Subagents
		}
	}
	return out
}

// TestACodexSessionsSubagentsAreItsCards, end to end through the host: a spawn's row gets
// what the agent's own file says of it, running, done and running again; an agent whose
// file names another session as its parent gets no card and shows no steps, whoever
// asks; and what the agent said is redacted before it is cut.
func TestACodexSessionsSubagentsAreItsCards(t *testing.T) {
	const secret = "hunter2hunter2hunter2hunter2"
	l := newCodexLog(t, cxRoot).start("t1").user("go").spawned("call_1", cxSub, "map_the_code").spawned("call_2", cxSub2, "foreign")
	foreign := agentLog(t, l, cxSub2, cxSecond, "foreign").start("f1").agent("not this window's")
	a := agentLog(t, l, cxSub, cxRoot, "map_the_code").start("a1").ran("c1", "ls fixtures")
	d, _, _ := watchCodex(t, NewCodexSource(), l, mirror.Msg{})
	card := func(state, last string) {
		t.Helper()
		waitUntil(t, "the card: "+state+", "+last, func() bool {
			list := lastAgents(d)
			return len(list) == 1 && list[0].State == state && list[0].Last == last
		})
	}
	card("running", "exec_command: ls fixtures")
	if !d.of(mirror.TypeEvents)[0].SubagentList {
		t.Error("the first batch does not say that this host reports subagents")
	}
	if got := lastAgents(d)[0]; got.Agent != cxSub || got.ToolID != "call_1" || got.Type != "Ada" || got.Description != "map_the_code" || got.Started != codexAt(0) {
		t.Errorf("the card: %+v", got)
	}
	a.exec("c2", "x({cmd:'go test ./x'})")
	card("running", "Command: go test ./x")
	a.execDone("c2").agent(strings.Repeat("word ", 33)+"postgres://app:"+secret+"@db.example/x").done("a1", "")
	waitUntil(t, "the agent's end", func() bool { return lastAgents(d)[0].State == "done" })
	if got := lastAgents(d)[0]; strings.Contains(got.Last, "hunter2") || !strings.HasPrefix(got.Last, "word word") {
		t.Errorf("the newest step shows a password: %q", got.Last)
	}
	a.start("a2")
	waitUntil(t, "the agent given more work", func() bool { return lastAgents(d)[0].State == "running" })
	a.done("a2", `{"message":"x"}`)
	waitUntil(t, "the agent's failure", func() bool { return lastAgents(d)[0].State == "failed" })

	tail := func(id uint32, agent string) mirror.Msg {
		t.Helper()
		d.send(t, mirror.Msg{Type: mirror.TypeSubagentTail, ID: id, Session: "c", Window: "@7", Agent: agent})
		var out mirror.Msg
		waitUntil(t, "the steps", func() bool {
			i := slices.IndexFunc(d.of(mirror.TypeSubagentTailed), func(m mirror.Msg) bool { return m.ID == id })
			if i >= 0 {
				out = d.of(mirror.TypeSubagentTailed)[i]
			}
			return i >= 0
		})
		return out
	}
	got := tail(41, cxSub)
	if got.Tail == nil || len(got.Tail.Steps) < 2 || got.Tail.Steps[0].Tool != "exec_command" || got.Tail.Steps[0].Text != "ls fixtures" ||
		strings.Contains(fmt.Sprint(got.Tail.Steps), "hunter2") {
		t.Errorf("its steps: %+v (%s)", got.Tail, got.Error)
	}
	// 🔴 Only this session's agents, whatever id is asked for.
	for i, id := range []string{cxSub2, cxSecond, cxRoot, "rollout"} {
		if got := tail(uint32(50+i), id); got.Tail != nil || got.Error != "this session has no subagent "+id {
			t.Errorf("the steps of %s: %+v (%s)", id, got.Tail, got.Error)
		}
	}
	if _, err := os.Stat(foreign.path); err != nil {
		t.Fatal(err)
	}
}

// TestACodexAgentsNameAndPathAreRedacted: the model wrote both.
func TestACodexAgentsNameAndPathAreRedacted(t *testing.T) {
	name, path := "gh"+"p_"+strings.Repeat("a1B2", 9), "gh"+"p_"+strings.Repeat("c3D4", 9)
	l := newCodexLog(t, cxRoot).start("t1").spawned("call_1", cxSub, "one")
	a := agentLog(t, l, cxSub, cxRoot, path)
	b, err := os.ReadFile(a.path)
	must(t, err)
	must(t, os.WriteFile(a.path, []byte(strings.Replace(string(b), `"Ada"`, `"`+name+`"`, 1)), 0o644))
	as := newCodexAgents(AgentPane{Gen: cxRoot, Transcript: l.path})
	as.observe([]cctranscript.Line{{Events: []cctranscript.Event{{Kind: "tool_call", ToolID: "call_1", Tool: "spawn_agent"}, {Kind: "tool_result", ToolID: "call_1", Agent: cxSub}}}})
	list, _ := as.changed()
	if len(list) != 1 || list[0].Type != "«redacted»" || list[0].Description != "«redacted»" {
		t.Errorf("the card: %+v", list)
	}
}

// TestSixtyFourAgentsAreFoundInOneListing: a look lists each day once, however many
// agents have no file yet, and the next look waits.
func TestSixtyFourAgentsAreFoundInOneListing(t *testing.T) {
	l := newCodexLog(t, cxRoot).start("t1")
	as := newCodexAgents(AgentPane{Gen: cxRoot, Transcript: l.path})
	var evs []cctranscript.Event
	for i := range 64 {
		id, call := fmt.Sprintf("01900000-0000-7000-8000-%012x", 0xd00+i), fmt.Sprintf("call_%d", i)
		if i%2 == 0 {
			agentLog(t, l, id, cxRoot, "one").start("a1")
		}
		evs = append(evs, cctranscript.Event{Kind: "tool_call", ToolID: call, Tool: "spawn_agent"}, cctranscript.Event{Kind: "tool_result", ToolID: call, Agent: id})
	}
	real, listed := listCodexDay, 0
	t.Cleanup(func() { listCodexDay = real })
	listCodexDay = func(d string) []string { listed++; return real(d) }
	as.observe([]cctranscript.Line{{Events: evs}})
	list, _ := as.changed()
	as.changed()
	if len(list) != 32 || listed != 2 { // the parent's day and the agents'
		t.Errorf("%d agents found in %d listings, want 32 in 2", len(list), listed)
	}
}

// TestACodexSubagentThatDiedWithItsProcessIsNotRunning: a turn left open from before the
// window's Codex started is over.
func TestACodexSubagentThatDiedWithItsProcessIsNotRunning(t *testing.T) {
	l := newCodexLog(t, cxRoot).start("t1").spawned("call_1", cxSub, "one")
	agentLog(t, l, cxSub, cxRoot, "one").start("a1")
	for started, want := range map[int64]string{codexAt(0): "running", codexAt(500): "failed"} {
		a := newCodexAgents(AgentPane{Gen: cxRoot, Transcript: l.path, Codex: &CodexPane{Started: started}})
		a.calls = []codexAgentCall{{"call_1", cxSub}}
		if list, _ := a.changed(); len(list) != 1 || list[0].State != want {
			t.Errorf("a Codex started at %d: %+v, want %s", started, list, want)
		}
	}
}
