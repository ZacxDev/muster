package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/jobs"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/podstate"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/users"
)

// IDLE AGENTS SLEEP AND WAKE (agent_sleep.go, agent_wake.go,
// agent_start_queue.go), over a real Postgres — the conditional writes that
// race each other are the feature — with a provisioner that records what is up
// and a pod that says what its CLIs do.

// sleepProv is a provisioner whose instances are a map: Stop and Start move it
// and write the statuses agentprovision.Adapter writes.
type sleepProv struct {
	*recordingProvisioner
	f *sleepFixture

	pmu        sync.Mutex
	up         map[string]bool
	unreadable bool
	startErr   error
	stopErr    error
	pod        map[int64]*podFake
	onStart    func(int64)
	onStop     func(int64) // while a Stop runs
	stops      []int64
	starts     []int64
}

func (p *sleepProv) row(id int64) agents.Agent {
	a, err := agents.NewPG(p.f.pool).Get(authz.System(context.Background()), id)
	if err != nil {
		panic(err)
	}
	return a
}

func (p *sleepProv) Stop(_ context.Context, id int64) error {
	a := p.row(id)
	if p.onStop != nil {
		p.onStop(id)
	}
	if p.stopErr != nil {
		return p.stopErr
	}
	p.pmu.Lock()
	delete(p.up, a.Name)
	if f := p.pod[id]; f != nil {
		f.outside, f.left, f.timer = "", nil, "" // the container and its files are gone
		if f.real != nil {
			f.real.stop()
		}
	}
	p.stops = append(p.stops, id)
	p.pmu.Unlock()
	return agents.NewPG(p.f.pool).UpdateStatus(authz.System(context.Background()), id, agents.StatusStopped, "", "")
}

func (p *sleepProv) Start(_ context.Context, id int64) error {
	a := p.row(id)
	p.pmu.Lock()
	p.starts = append(p.starts, id)
	err := p.startErr
	if err == nil {
		p.up[a.Name] = true
		if f := p.pod[id]; f != nil && f.real != nil {
			f.real.start()
		}
	}
	p.pmu.Unlock()
	st, sys := agents.NewPG(p.f.pool), authz.System(context.Background())
	if p.onStart != nil {
		p.onStart(id)
	}
	if err != nil {
		_ = st.UpdateStatus(sys, id, agents.StatusError, "", err.Error())
		return err
	}
	if err := st.UpdateStatus(sys, id, agents.StatusProvisioning, "", ""); err != nil {
		return err
	}
	return st.UpdateStatus(sys, id, agents.StatusRunning, "", "")
}

// podFake is what is in an agent's container besides its CLIs.
type podFake struct {
	left       []podstate.Proc
	timer      string
	outside    string   // its files outside the volume
	real       *realPod // set: its files are real (agent_sleep_files_pg_test.go)
	unreadable error
	keepErr    error
	kept       []string // archives on the volume
	asked      int      // how often it was asked to keep its files
	restoreErr error
	restored   podstate.Restored // what a restore reports, until recorded
	recorded   bool
	onRecord   func()        // before it is
	look       chan struct{} // a look at it waits for this
}

// in is agent id's container, for a test to set up or read under the lock.
func (p *sleepProv) in(id int64, fn func(*podFake)) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if p.pod == nil {
		p.pod = map[int64]*podFake{}
	}
	if p.pod[id] == nil {
		p.pod[id] = &podFake{}
	}
	fn(p.pod[id])
}

func (p *sleepProv) Leftovers(_ context.Context, a agents.Agent, _ []agents.CLIState) (left []podstate.Proc, err error) {
	var look chan struct{}
	p.in(a.ID, func(f *podFake) { left, err, look = f.left, f.unreadable, f.look })
	if look != nil {
		<-look
	}
	return left, err
}

func (p *sleepProv) PendingTimer(_ context.Context, a agents.Agent) (at string, err error) {
	p.in(a.ID, func(f *podFake) { at = f.timer })
	if at == "?" {
		return "", errors.New("no answer")
	}
	return at, nil
}

func (p *sleepProv) KeepOutside(_ context.Context, a agents.Agent) (k podstate.Kept, err error) {
	p.in(a.ID, func(f *podFake) {
		f.asked++
		if f.real != nil {
			k, err = f.real.keep()
			return
		}
		if err = f.keepErr; err == nil && f.outside != "" {
			f.kept, k = append(f.kept, f.outside), podstate.Kept{Files: 1, Bytes: int64(len(f.outside)), Name: "1-1x00000001"}
		}
	})
	return k, err
}

func (p *sleepProv) RestoreRecorded(_ context.Context, a agents.Agent) (err error) {
	p.in(a.ID, func(f *podFake) {
		f.recorded = true
		if f.onRecord != nil {
			f.onRecord()
		}
		if f.real != nil {
			var out string
			if out, err = f.real.run(podstate.RecordedCommand(f.real.place)); err == nil {
				err = podstate.ReadRecorded(out)
			}
		}
	})
	return err
}

func (p *sleepProv) RestoreOutside(_ context.Context, a agents.Agent, what podstate.Restore) (n podstate.Restored, err error) {
	p.in(a.ID, func(f *podFake) {
		if f.real != nil {
			n, err = f.real.restore(what)
			return
		}
		if err = f.restoreErr; err == nil {
			n = f.restored
			if f.recorded {
				n = podstate.Restored{}
			}
			if what.Name == "" {
				return // muster names what goes back
			}
			for _, k := range f.kept {
				f.outside = k
				n.Archives++
			}
			f.kept = nil
		}
	})
	return n, err
}

func (p *sleepProv) Instances(context.Context) ([]provision.Instance, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if p.unreadable {
		return nil, errors.New("the backend does not answer")
	}
	out := []provision.Instance{}
	for name := range p.up {
		out = append(out, provision.Instance{Ref: provision.Ref{Name: name}, Phase: provision.PhaseRunning, Ready: true, InstanceID: "pod-" + name})
	}
	return out, nil
}

func (p *sleepProv) count(list *[]int64, id int64) int {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	n := 0
	for _, x := range *list {
		if x == id {
			n++
		}
	}
	return n
}

// sleepPod is the gateway: what each agent's CLIs do, and the turns it was sent.
type sleepPod struct {
	stubGateway
	mu     sync.Mutex
	status map[int64]string // "" idle; "?" cannot be asked
	turns  map[int64][]string
	err    error
	// onTurn runs once a turn is accepted, and its error ends it; acts: after it
	// called a tool.
	onTurn func(agents.Agent) error
	acts   bool
}

func (g *sleepPod) CLIActivity(_ context.Context, a agents.Agent) (agents.CLIActivity, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.status[a.ID]
	switch st {
	case "?":
		return agents.CLIActivity{}, errors.New("no answer")
	case "":
		st = agents.CLIStatusIdle
	}
	return agents.CLIActivity{Version: 1, CLIs: []agents.CLIState{{Primary: true, Known: true, Status: st}}}, nil
}

func (g *sleepPod) take(a agents.Agent, message string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.err != nil {
		return "", g.err
	}
	if g.turns == nil {
		g.turns = map[int64][]string{}
	}
	g.turns[a.ID] = append(g.turns[a.ID], message)
	return "ok", nil
}

func (g *sleepPod) Chat(_ context.Context, a agents.Agent, _, message string, _ func(string)) (string, error) {
	return g.take(a, message)
}

func (g *sleepPod) ChatWithTools(ctx context.Context, a agents.Agent, _, _, message string, _ []agents.ToolDef, _ agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	if g.onTurn != nil {
		agents.MarkTurnAccepted(ctx, agents.TurnAcceptance{})
		if g.acts {
			emit(agents.StreamEvent{Kind: "tool_call", ToolID: "c1", ToolName: "Bash"})
		}
		if err := g.onTurn(a); err != nil {
			return "", err
		}
	}
	return g.take(a, message)
}

func (g *sleepPod) sent(id int64) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.turns[id]...)
}

func (g *sleepPod) does(id int64, status string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.status == nil {
		g.status = map[int64]string{}
	}
	g.status[id] = status
}

type sleepFixture struct {
	*taskRouteFixture
	prov  *sleepProv
	pod   *sleepPod
	store *agents.PGStore
	sys   context.Context
	n     int
	log   agentsLog // what the server logged
}

func newSleepFixture(t *testing.T) *sleepFixture {
	t.Helper()
	f := &sleepFixture{pod: &sleepPod{}, sys: authz.System(context.Background())}
	f.taskRouteFixture = newTaskRouteFixture(t, true, true, func(ext *Extensions) {
		f.prov = &sleepProv{recordingProvisioner: ext.Provisioner.(*recordingProvisioner), f: f, up: map[string]bool{}}
		ext.Provisioner, ext.Gateway, ext.AgentSleep = f.prov, f.pod, DefaultAgentSleepAfter
	})
	f.store = agents.NewPG(f.pool)
	f.srv.ext.Users = users.NewPG(f.pool)
	f.prov.up[f.chief.Name] = true
	f.srv.logger = log.New(&f.log, "", 0)
	return f
}

// agentsLog is what the server logged, for a test to print.
type agentsLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *agentsLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// about is what was logged of agent a.
func (l *agentsLog) about(a agents.Agent) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range strings.Split(l.b.String(), "\n") {
		if strings.Contains(line, a.Name) {
			out = append(out, line)
		}
	}
	return "\nmuster logged of it:\n  " + strings.Join(out, "\n  ")
}

// sleeps puts a to sleep, or ends the test saying why it did not.
func (f *sleepFixture) sleeps(t *testing.T, a agents.Agent) {
	t.Helper()
	if !f.srv.putToSleep(f.sys, a, "test") {
		now := f.get(t, a.ID)
		t.Fatalf("agent %d did not go to sleep: %s, marked %v, waking %v%s", a.ID, now.Status, now.AsleepAt != nil, now.Waking(),
			f.log.about(a))
	}
}

// staysUp asks a to sleep, and ends the test if it does.
func (f *sleepFixture) staysUp(t *testing.T, a agents.Agent) {
	t.Helper()
	if slept := f.srv.putToSleep(f.sys, a, "test"); slept {
		t.Fatalf("agent %d went to sleep%s", a.ID, f.log.about(a))
	}
}

// agent makes a running claude-code agent, up, last alive idle ago, on task
// (nil for none), then changed by set (an SQL SET list, "" for none).
func (f *sleepFixture) agent(t *testing.T, idle time.Duration, task *notes.Note, set string) agents.Agent {
	t.Helper()
	f.n++
	name := "sleeper" + strconv.Itoa(f.n) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	in := agents.Agent{Name: name, Namespace: "devpod-" + name, Status: agents.StatusRunning, Kind: agents.KindClaudeCode, CCAccount: "acct"}
	if task != nil {
		in.NoteID = &task.ID
	}
	a, err := f.store.Create(f.asOwner, in)
	if err != nil {
		t.Fatal(err)
	}
	f.prov.pmu.Lock()
	f.prov.up[name] = true
	f.prov.pmu.Unlock()
	if _, err := f.pool.Exec(f.sys, `UPDATE agents SET kicked_off=true, first_started_at=now(), activity_at=now()-make_interval(secs => $2),
		updated_at=now()-make_interval(secs => $2) WHERE id=$1`, a.ID, idle.Seconds()); err != nil {
		t.Fatal(err)
	}
	if set != "" {
		f.exec(t, `UPDATE agents SET `+set+` WHERE id=$1`, a.ID)
	}
	return f.get(t, a.ID)
}

// slot is agent, holding one of the chief's slots.
func (f *sleepFixture) slot(t *testing.T, idle time.Duration) agents.Agent {
	t.Helper()
	f.n++
	n := f.task(t, "slot "+strconv.Itoa(f.n))
	object := plugins.NoteObject(n.ID)
	if _, err := f.plugins.ReserveChiefDispatch(f.asOwner, object, map[string]any{"target": "pod/claude-code"}, nil); err != nil {
		t.Fatal(err)
	}
	a := f.agent(t, idle, &n, "")
	if err := f.plugins.RecordChiefDispatchAgent(f.asOwner, object, a.ID); err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *sleepFixture) get(t *testing.T, id int64) agents.Agent {
	t.Helper()
	a, err := f.store.Get(f.sys, id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// wake runs one wake pass, long enough after the last for a message that was
// refused to be tried again, and waits for what it started.
func (f *sleepFixture) wake() {
	if _, err := f.pool.Exec(f.sys, `UPDATE agent_wake_queue SET claimed_at=claimed_at-interval '10 minutes' WHERE owner_id=$1 AND state='waiting'`, f.owner); err != nil {
		panic(err)
	}
	f.srv.AgentWakePass(f.sys)
	f.srv.WaitForWakeDeliveries()
}

// stop is a person's Stop on a's page.
func (f *sleepFixture) stop(t *testing.T, a agents.Agent) {
	t.Helper()
	if err := f.srv.runLifecycleStep(f.asOwner, a.ID, lifecycleStop); err != nil {
		t.Fatal(err)
	}
}

// chat is another chat of a's.
func (f *sleepFixture) sayIn(t *testing.T, a agents.Agent, sess agents.ChatSession, text string) {
	t.Helper()
	if held, err := f.srv.holdForWake(f.asOwner, a, sess, text, f.owner); err != nil || !held {
		t.Fatalf("a message to a sleeping agent: held %v, %v", held, err)
	}
}

func (f *sleepFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(f.sys, sql, args...); err != nil {
		t.Fatal(err)
	}
}

// say sends text to a as its owner does from the composer.
func (f *sleepFixture) say(t *testing.T, a agents.Agent, text string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/agents/"+a.Name+"/send", strings.NewReader("text="+text))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(f.asOwner)
	req.SetPathValue("name", a.Name)
	rec := httptest.NewRecorder()
	f.srv.handleAgentSend(rec, req)
	return rec
}

// TestIdleAgentsSleepOnTime: each class of idle agent sleeps past its own time
// and not before it, a few a pass, through the provisioner's Stop.
func TestIdleAgentsSleepOnTime(t *testing.T) {
	f := newSleepFixture(t)
	closed := f.task(t, "finished")
	if _, err := f.notes.SetStatus(f.asOwner, closed.ID, notes.StatusComplete); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		due  time.Duration
		task *notes.Note
		set  string
	}{
		{"done", 15 * time.Minute, nil, "outcome='done'"},
		{"task complete", 15 * time.Minute, &closed, "outcome='waiting'"},
		{"failed", time.Hour, nil, "outcome='failed', status='error'"},
		{"error, untracked", time.Hour, nil, "status='error'"},
		{"waiting for its owner", 2 * time.Hour, nil, "outcome='waiting'"},
		{"no outcome", 2 * time.Hour, nil, ""},
	} {
		early := f.agent(t, c.due-time.Minute, c.task, c.set)
		late := f.agent(t, c.due+time.Minute, c.task, c.set)
		f.srv.AgentSleepPass(f.sys)
		if got := f.get(t, late.ID); !got.Asleep() || f.prov.count(&f.prov.stops, late.ID) != 1 {
			t.Errorf("%s, idle past %s: status %s, asleep %v, stops %d; want asleep by one Stop", c.name, c.due, got.Status, got.Asleep(), f.prov.count(&f.prov.stops, late.ID))
		}
		if got := f.get(t, early.ID); got.AsleepAt != nil || got.Status == agents.StatusStopped {
			t.Errorf("%s, idle for less than %s, was put to sleep", c.name, c.due)
		}
		f.exec(t, `DELETE FROM agents WHERE id = ANY($1)`, []int64{early.ID, late.ID})
	}
	var ids []int64
	for range agentSleepsPerPass + 1 {
		ids = append(ids, f.agent(t, 3*time.Hour, nil, "").ID)
	}
	if n := f.srv.AgentSleepPass(f.sys); n != agentSleepsPerPass {
		t.Errorf("one pass put %d agents to sleep, want %d", n, agentSleepsPerPass)
	}
	f.srv.AgentSleepPass(f.sys)
	for _, id := range ids {
		if !f.get(t, id).Asleep() {
			t.Errorf("agent %d is still awake after the second pass", id)
		}
	}
	f.srv.ext.AgentSleep = AgentSleepAfter{}
	if n := f.agent(t, 9*time.Hour, nil, ""); f.srv.AgentSleepPass(f.sys) != 0 || f.get(t, n.ID).AsleepAt != nil {
		t.Error("an agent was put to sleep with sleeping turned off")
	}
}

// TestABusyOrUnreadableAgentStaysAwake: every reason of rule 2, each on an
// agent idle for a day, both on time and when a slot is wanted.
func TestABusyOrUnreadableAgentStaysAwake(t *testing.T) {
	f := newSleepFixture(t)
	js := jobs.NewPG(f.pool)
	for _, c := range []struct {
		name string
		set  string
		busy func(agents.Agent)
		undo func(agents.Agent)
	}{
		{name: "a CLI in a turn", busy: func(a agents.Agent) { f.pod.does(a.ID, "busy") }},
		{name: "a background command", busy: func(a agents.Agent) { f.pod.does(a.ID, "shell") }},
		{name: "at a permission prompt", busy: func(a agents.Agent) { f.pod.does(a.ID, "waiting") }},
		{name: "its pod cannot be asked", busy: func(a agents.Agent) { f.pod.does(a.ID, "?") }},
		{name: "its instance cannot be read", busy: func(agents.Agent) { f.prov.unreadable = true }, undo: func(agents.Agent) { f.prov.unreadable = false }},
		{name: "its first turn is owed", set: "kicked_off=false, pending_note='do it'"},
		{name: "a turn of this process", busy: func(a agents.Agent) { f.srv.turns.enter(a.ID) }},
		{name: "a delivery holds its session", set: "kickoff_claim_owner='someone', kickoff_claim_expires_at=now()+interval '1 minute'"},
		{name: "a message was just handed to it", set: "message_at=now()"},
		{name: "its terminal is open", set: "terminal_at=now()"},
		{name: "a job is queued on it", busy: func(a agents.Agent) {
			f.srv.ext.Jobs = js
			if _, _, err := js.Create(f.asOwner, jobs.NewJob{AgentID: a.ID, Agent: a.Name, Prompt: "x", TimeoutSeconds: 60}); err != nil {
				t.Fatal(err)
			}
		}, undo: func(agents.Agent) { f.srv.ext.Jobs = nil }},
		{name: "a program it left running", busy: func(a agents.Agent) {
			f.prov.in(a.ID, func(p *podFake) { p.left = []podstate.Proc{{PID: 9, Comm: "make"}} })
		}},
		{name: "its processes cannot be read", busy: func(a agents.Agent) {
			f.prov.in(a.ID, func(p *podFake) { p.unreadable = errors.New("no answer") })
		}},
		{name: "it set itself a timer", busy: func(a agents.Agent) { f.prov.in(a.ID, func(p *podFake) { p.timer = "it set itself a wake-up" }) }},
		{name: "its timers cannot be read", busy: func(a agents.Agent) { f.prov.in(a.ID, func(p *podFake) { p.timer = "?" }) }},
		{name: "its files cannot be kept", busy: func(a agents.Agent) {
			f.prov.in(a.ID, func(p *podFake) { p.outside, p.keepErr = "work", errors.New("too much") })
		}},
		{name: "a job worker", set: "worker_pool='pool'"},
	} {
		a := f.agent(t, 24*time.Hour, nil, c.set)
		if c.busy != nil {
			c.busy(a)
		}
		f.srv.AgentSleepPass(f.sys)
		f.staysUp(t, f.get(t, a.ID))
		if got := f.get(t, a.ID); got.AsleepAt != nil || got.Status != agents.StatusRunning || f.prov.count(&f.prov.stops, a.ID) != 0 {
			t.Errorf("%s: it was put to sleep (status %s)", c.name, got.Status)
		}
		if c.undo != nil {
			c.undo(a)
		}
		f.exec(t, `DELETE FROM agents WHERE id=$1`, a.ID)
	}
	// Control: with nothing in the way the same agent sleeps.
	if a := f.agent(t, 24*time.Hour, nil, ""); !f.srv.putToSleep(f.sys, a, "control") {
		t.Fatal("control: an agent doing nothing was not put to sleep")
	}
}

// TestTheChiefOfficersAndGatewayAgentsNeverSleep: who may not sleep, whatever
// they are doing.
func TestTheChiefOfficersAndGatewayAgentsNeverSleep(t *testing.T) {
	f := newSleepFixture(t)
	f.exec(t, `UPDATE agents SET kicked_off=true, activity_at=now()-interval '9 days', updated_at=now()-interval '9 days', kind=kind WHERE id=$1`, f.chief.ID)
	chief := f.agent(t, 24*time.Hour, nil, "display_name='chief'")
	f.exec(t, `UPDATE agents SET display_name='old chief' WHERE id=$1`, f.chief.ID)
	gateway := f.worker // KindGateway: no volume, and nothing says what it does
	f.exec(t, `UPDATE agents SET activity_at=now()-interval '9 days', updated_at=now()-interval '9 days' WHERE id=$1`, gateway.ID)
	for range 3 {
		f.srv.AgentSleepPass(f.sys)
	}
	for name, id := range map[string]int64{"the chief": chief.ID, "a gateway agent": gateway.ID} {
		if a := f.get(t, id); a.AsleepAt != nil || a.Status != agents.StatusRunning {
			t.Errorf("%s was put to sleep", name)
		}
	}
}

// TestAMessageThatRacesASleepIsDeliveredOnce: a message that lands between the
// sleep's mark and its Stop waits, wakes the agent and is handed over once;
// one that landed before the mark stops the sleep.
func TestAMessageThatRacesASleepIsDeliveredOnce(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	var code int
	f.srv.sleepMarked = func(got agents.Agent) { code = f.say(t, got, "are-you-there").Code }
	f.srv.AgentSleepPass(f.sys)
	f.srv.sleepMarked = nil
	if code != http.StatusNoContent {
		t.Fatalf("a message sent while its agent was falling asleep answered HTTP %d, want 204", code)
	}
	if got := f.pod.sent(a.ID); len(got) != 0 {
		t.Fatalf("the message was sent to a pod being stopped: %q", got)
	}
	for range 3 {
		f.wake()
	}
	if got := f.pod.sent(a.ID); len(got) != 1 || got[0] != "are-you-there" {
		t.Fatalf("the agent was sent %q, want the message once", got)
	}
	if got := f.get(t, a.ID); got.Status != agents.StatusRunning || got.AwaitsWake() {
		t.Fatalf("after the message the agent is %s (asleep %v, waking %v), want running", got.Status, got.AsleepAt != nil, got.Waking())
	}
	var rows int
	if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id=$1 AND role='user'`, a.ID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("the chat holds the message %d times (%v), want once", rows, err)
	}
	// Before the mark: the row moved, so there is no sleep.
	b := f.agent(t, 3*time.Hour, nil, "")
	if ok, err := f.store.NoteMessage(f.asOwner, b.ID, 0); err != nil || !ok {
		t.Fatalf("a message to an awake agent: %v %v", ok, err)
	}
	if f.srv.putToSleep(f.sys, b, "it read the row before the message") {
		t.Fatal("an agent handed a message a moment ago was put to sleep")
	}
}

// TestASleepCutOffByACrashIsSettled: the process died after the mark. The next
// pass, once the claim lapsed, takes the mark back from an instance still up
// and finishes the stop of one already down; an instance it cannot read is
// left alone.
func TestASleepCutOffByACrashIsSettled(t *testing.T) {
	f := newSleepFixture(t)
	mark := func(a agents.Agent) {
		if ok, err := f.store.BeginSleep(f.sys, a, "agent-sleep/dead", agentSleepQuiet, time.Hour); err != nil || !ok {
			t.Fatalf("mark: %v %v", ok, err)
		}
	}
	up, down := f.agent(t, 20*time.Minute, nil, ""), f.agent(t, 20*time.Minute, nil, "")
	mark(up)
	mark(down)
	f.prov.pmu.Lock()
	delete(f.prov.up, down.Name)
	f.prov.pmu.Unlock()
	f.srv.AgentSleepPass(f.sys)
	if f.get(t, up.ID).AsleepAt == nil {
		t.Fatal("a sleep whose claim is still held was settled by another process")
	}
	f.exec(t, `UPDATE agents SET kickoff_claim_expires_at=now()-interval '1 second' WHERE id = ANY($1)`, []int64{up.ID, down.ID})
	f.prov.unreadable = true
	f.srv.AgentSleepPass(f.sys)
	f.prov.unreadable = false
	if f.get(t, up.ID).AsleepAt == nil || f.get(t, down.ID).Status == agents.StatusStopped {
		t.Fatal("an interrupted sleep was settled without reading the instance")
	}
	f.srv.AgentSleepPass(f.sys)
	if a := f.get(t, up.ID); a.AsleepAt != nil || a.Status != agents.StatusRunning {
		t.Errorf("still up: status %s, marked %v; want awake again", a.Status, a.AsleepAt != nil)
	}
	if a := f.get(t, down.ID); !a.Asleep() {
		t.Errorf("already down: status %s, marked %v; want asleep", a.Status, a.AsleepAt != nil)
	}
}

// TestTwoReplicasActOnce: two passes over one agent stop it once, and two over
// one waiting message send it once.
func TestTwoReplicasActOnce(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	both := func(fn func() bool) (won int) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if fn() {
					mu.Lock()
					won++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		return won
	}
	n := 0
	var nmu sync.Mutex
	if won := both(func() bool {
		nmu.Lock()
		n++
		claim := "agent-sleep/" + strconv.Itoa(n)
		nmu.Unlock()
		ok, err := f.store.BeginSleep(f.sys, a, claim, agentSleepQuiet, time.Minute)
		if err != nil {
			t.Error(err)
		}
		return ok
	}); won != 1 {
		t.Fatalf("%d of two replicas began one sleep, want 1", won)
	}
	f.exec(t, `UPDATE agents SET asleep_at=NULL, kickoff_claim_expires_at=NULL WHERE id=$1`, a.ID)
	f.sleeps(t, a)
	if rec := f.say(t, a, "hello"); rec.Code != http.StatusNoContent {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	list, err := f.store.WaitingWakes(f.asOwner)
	if err != nil || len(list) != 1 {
		t.Fatalf("waiting: %+v %v", list, err)
	}
	if won := both(func() bool {
		ok, err := f.store.ClaimWaiting(f.asOwner, list[0].ID)
		if err != nil {
			t.Error(err)
		}
		return ok
	}); won != 1 {
		t.Fatalf("%d of two replicas took one message, want 1", won)
	}
	// The one that took it died: it is never sent again, and that is said.
	f.exec(t, `UPDATE agent_wake_queue SET claimed_at=now()-interval '2 hours' WHERE id=$1`, list[0].ID)
	for range 3 {
		f.wake()
	}
	if got := f.pod.sent(a.ID); len(got) != 0 {
		t.Fatalf("a message a dead process may have sent was sent again: %q", got)
	}
	if !strings.Contains(f.lastReply(t, a), wakeLostText) {
		t.Errorf("the chat does not say the message may be lost: %q", f.lastReply(t, a))
	}
}

func (f *sleepFixture) lastReply(t *testing.T, a agents.Agent) string {
	t.Helper()
	var out string
	if err := f.pool.QueryRow(f.sys, `SELECT COALESCE((SELECT content FROM chat_messages WHERE agent_id=$1 AND role='assistant' ORDER BY id DESC LIMIT 1), '')`,
		a.ID).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAMessageTheRuntimeRefusedWaits: a pod up but not ready takes nothing;
// the message goes back to waiting and is sent when it is.
func TestAMessageTheRuntimeRefusedWaits(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.sleeps(t, a)
	f.pod.err = &agents.RuntimeError{Status: http.StatusServiceUnavailable, Type: "not_ready"}
	f.say(t, a, "hello")
	f.say(t, a, "again")
	f.wake()
	f.wake()
	f.pod.mu.Lock()
	f.pod.err = nil
	f.pod.mu.Unlock()
	f.wake()
	if got := f.pod.sent(a.ID); strings.Join(got, ",") != "hello,again" {
		t.Fatalf("sent %q, want both messages, in order, once", got)
	}
}

// TestAPersonsStopIsNotUndoneByAWake: Stop pressed while the agent wakes wins,
// and the message that was waiting is said not to have arrived.
func TestAPersonsStopIsNotUndoneByAWake(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.sleeps(t, a)
	f.pod.err = &agents.RuntimeError{Status: http.StatusServiceUnavailable, Type: "not_ready"}
	f.say(t, a, "hello")
	f.wake()
	f.stop(t, a)
	f.pod.err = nil
	starts := f.prov.count(&f.prov.starts, a.ID)
	for range 3 {
		f.wake()
	}
	if got := f.get(t, a.ID); got.Status != agents.StatusStopped || got.AwaitsWake() || f.prov.count(&f.prov.starts, a.ID) != starts {
		t.Fatalf("a stopped agent was started again: %s", got.Status)
	}
	if !strings.Contains(f.lastReply(t, a), wakeStoppedText) {
		t.Errorf("the chat does not say the message did not arrive: %q", f.lastReply(t, a))
	}
}

// TestAMessageDoesNotWaitForAFailedAgent: an agent that failed once it was up
// takes no message, and one left waiting would keep it from ever sleeping: it
// is said not to have arrived.
func TestAMessageDoesNotWaitForAFailedAgent(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.sleeps(t, a)
	f.pod.err = &agents.RuntimeError{Status: http.StatusServiceUnavailable, Type: "not_ready"}
	f.say(t, a, "hello")
	f.wake()
	f.wake()
	f.exec(t, `UPDATE agents SET status='error' WHERE id=$1`, a.ID)
	f.wake()
	if left, err := f.store.WaitingWakes(f.asOwner); err != nil || len(left) != 0 {
		t.Fatalf("a message still waits for a failed agent: %+v %v", left, err)
	}
	if !strings.Contains(f.lastReply(t, a), wakeFailedText) {
		t.Errorf("the chat does not say the message did not arrive: %q", f.lastReply(t, a))
	}
}

// TestAWakeThatKeepsFailingIsGivenUp: five starts that fail leave the agent
// asleep, holding no slot, and the message said not to have arrived.
func TestAWakeThatKeepsFailingIsGivenUp(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.sleeps(t, a)
	f.prov.startErr = errors.New("no image")
	f.say(t, a, "hello")
	for range 3 * wakeMaxTries {
		f.wake()
		f.exec(t, `UPDATE agents SET wake_tried_at=now()-interval '1 hour' WHERE id=$1`, a.ID)
	}
	if got := f.prov.count(&f.prov.starts, a.ID); got != wakeMaxTries {
		t.Errorf("started %d times, want %d", got, wakeMaxTries)
	}
	if got := f.get(t, a.ID); !got.Asleep() || got.Waking() {
		t.Errorf("after giving up the agent is %s (asleep %v, waking %v), want asleep", got.Status, got.Asleep(), got.Waking())
	}
	if !strings.Contains(f.lastReply(t, a), wakeGaveUpText) {
		t.Errorf("the chat does not say the message did not arrive: %q", f.lastReply(t, a))
	}
}

// fill takes every slot of the chief's with agents last alive idle ago.
func (f *sleepFixture) fill(t *testing.T, idle ...time.Duration) []agents.Agent {
	t.Helper()
	var out []agents.Agent
	for i := range plugins.MaxChiefLiveAgents {
		d := time.Duration(0)
		if i < len(idle) {
			d = idle[i]
		}
		out = append(out, f.slot(t, d))
	}
	return out
}

func (f *sleepFixture) cards(t *testing.T) (open []attention.Ask) {
	t.Helper()
	list, err := f.srv.ext.Attention.Open(f.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.ChiefSlots {
			open = append(open, a)
		}
	}
	return open
}

// TestAtTheCapTheLongestIdleAgentMakesRoom: the start goes ahead, the
// longest-idle agent that may sleep does, before its time, and nobody is told.
func TestAtTheCapTheLongestIdleAgentMakesRoom(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t, 5*time.Minute, 10*time.Minute, 9*time.Minute)
	f.pod.does(held[1].ID, "busy") // the longest idle by the clock, but working
	out := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "one more").ID})
	if strings.Contains(out, `"error"`) || !strings.Contains(out, `"agent_id"`) {
		t.Fatalf("the start was not made: %s", out)
	}
	for i, a := range held {
		if got, want := f.get(t, a.ID).Asleep(), i == 2; got != want {
			t.Errorf("agent %d asleep: %v, want %v", i, got, want)
		}
	}
	if c := f.cards(t); len(c) != 0 {
		t.Errorf("the owner was shown a slots card though there was room: %q", c[0].Question)
	}
}

// TestAStartThatFindsEverySlotWorkingWaitsAndGoesAhead: it is kept, the owner
// told once with nothing to do, and it starts by itself — once — when an agent
// frees its slot; then the card goes away and the chief is told.
func TestAStartThatFindsEverySlotWorkingWaitsAndGoesAhead(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t)
	n := f.task(t, "must wait")
	for range 2 {
		out := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": n.ID})
		if !strings.Contains(out, `"waiting":true`) || strings.Contains(out, `"error"`) {
			t.Fatalf("the start at the cap answered %s; want it to wait", out)
		}
	}
	card := f.cards(t)
	if len(card) != 1 || !strings.Contains(card[0].Question, "You don't need to do anything") {
		t.Fatalf("the owner's cards: %+v; want one that asks for nothing", card)
	}
	f.wake()
	started := func() (ids []int64) {
		list, err := f.srv.liveOnTask(f.asOwner, f.owner, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			ids = append(ids, a.ID)
		}
		return ids
	}
	if got := started(); len(got) != 0 {
		t.Fatalf("started %v with every slot working", got)
	}
	if err := f.prov.Stop(f.sys, held[4].ID); err != nil {
		t.Fatal(err)
	}
	f.wake()
	f.wake()
	if got := started(); len(got) != 1 {
		t.Fatalf("after a slot was freed the task has %d agents, want 1", len(got))
	}
	var notes int
	if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id=$1 AND content LIKE '%has gone ahead by itself%'`,
		f.chief.ID).Scan(&notes); err != nil || notes != 1 {
		t.Errorf("the chief was told %d times (%v), want once", notes, err)
	}
	if err := f.prov.Stop(f.sys, held[5].ID); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE attention_asks SET created_at=now()-interval '11 minutes' WHERE owner_id=$1`, f.owner)
	f.wake()
	if c := f.cards(t); len(c) != 0 {
		t.Errorf("the card stays open with room and nothing waiting: %q", c[0].Question)
	}
}

// TestAWaitingStartIsCheckedAgain: a task closed meanwhile starts nothing, and
// the chief is told.
func TestAWaitingStartIsCheckedAgain(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t)
	n := f.task(t, "closed while it waits")
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": n.ID})
	if _, err := f.notes.SetStatus(f.asOwner, n.ID, notes.StatusComplete); err != nil {
		t.Fatal(err)
	}
	if err := f.prov.Stop(f.sys, held[0].ID); err != nil {
		t.Fatal(err)
	}
	f.wake()
	if list, _ := f.srv.liveOnTask(f.asOwner, f.owner, n.ID); len(list) != 0 {
		t.Fatalf("a start on a closed task went ahead")
	}
	if left, err := f.store.WaitingWakes(f.asOwner); err != nil || len(left) != 0 {
		t.Fatalf("the refused start still waits: %+v %v", left, err)
	}
}

// TestACarriedSaySoIsCheckedAgain: a waiting start carries its owner's typed
// message and nothing wider: only on its own retry, only while its typer
// speaks for the chief's owner, never for a chief that asks before it acts.
func TestACarriedSaySoIsCheckedAgain(t *testing.T) {
	f := newSleepFixture(t)
	msg := agents.ChatMessage{ID: 7, AgentID: f.chief.ID, TypedBy: f.owner, CreatedAt: time.Now()}
	on := func(m agents.ChatMessage) context.Context {
		return context.WithValue(f.asOwner, startRetryKey{}, &startRetry{so: saySo{msg: m}})
	}
	if so, why := f.srv.dispatchTurnFor(on(msg), f.chief); why != "" || so.msg.ID != 7 {
		t.Fatalf("the carried message was refused: %q", why)
	}
	stranger := msg
	stranger.TypedBy = f.newMember(t)
	for name, ctx := range map[string]context.Context{
		"no retry":            f.asOwner,
		"no message":          on(agents.ChatMessage{}),
		"typed by a stranger": on(stranger),
		"a card-only chief":   withOwnersCardOnly(on(msg)),
	} {
		if so, why := f.srv.dispatchTurnFor(ctx, f.chief); why == "" {
			t.Errorf("%s: a start was authorised by message %d", name, so.msg.ID)
		}
	}
}

// TestAWakeWaitsWhileEverySlotWorks: a wake makes room as a start does; with
// none to make, it waits, holding its message, and goes ahead by itself.
func TestAWakeWaitsWhileEverySlotWorks(t *testing.T) {
	f := newSleepFixture(t)
	a := f.slot(t, 3*time.Hour)
	f.sleeps(t, a)
	held := f.fill(t)
	f.say(t, a, "wake-up")
	f.wake()
	if got := f.get(t, a.ID); !got.Asleep() || !got.Waking() {
		t.Fatalf("with every slot working the agent is %s, waking %v; want asleep and waiting", got.Status, got.Waking())
	}
	if b := f.srv.chiefBudgetNow(f.asOwner); b.Live != plugins.MaxChiefLiveAgents {
		t.Fatalf("live %d, want %d", b.Live, plugins.MaxChiefLiveAgents)
	}
	if c := f.cards(t); len(c) != 1 {
		t.Fatalf("%d cards, want the owner told once", len(c))
	}
	f.exec(t, `UPDATE agents SET activity_at=now()-interval '5 minutes', updated_at=now()-interval '5 minutes' WHERE id=$1`, held[3].ID)
	f.wake()
	f.wake()
	if !f.get(t, held[3].ID).Asleep() {
		t.Error("the idle agent was not put to sleep to make room for the wake")
	}
	if got := f.pod.sent(a.ID); len(got) != 1 {
		t.Fatalf("sent %q, want the message once", got)
	}
	if b := f.srv.chiefBudgetNow(f.asOwner); b.Live != plugins.MaxChiefLiveAgents {
		t.Errorf("live %d after the wake, want %d", b.Live, plugins.MaxChiefLiveAgents)
	}
}

// TestTheReaperNeverTakesASleepingAgentsOpenWork: which stopped agents are due
// after the window. A person's stop is as it always was.
func TestTheReaperNeverTakesASleepingAgentsOpenWork(t *testing.T) {
	f := newSleepFixture(t)
	const window = 14 * 24 * time.Hour
	row := func(asleep, wanted bool, status string, closedFor time.Duration) int64 {
		var task *notes.Note
		if status != "" {
			n := f.task(t, "reap "+status)
			f.exec(t, `UPDATE notes SET status=$2, updated_at=now()-make_interval(secs => $3) WHERE id=$1`, n.ID, status, closedFor.Seconds())
			task = &n
		}
		a := f.agent(t, time.Hour, task, "")
		if asleep {
			f.exec(t, `UPDATE agents SET asleep_at=now()-interval '30 days' WHERE id=$1`, a.ID)
		}
		f.exec(t, `UPDATE agents SET status='stopped' WHERE id=$1`, a.ID)
		f.exec(t, `UPDATE agents SET stopped_at=now()-interval '30 days' WHERE id=$1`, a.ID)
		if wanted {
			f.exec(t, `UPDATE agents SET wake_wanted_at=now() WHERE id=$1`, a.ID)
		}
		return a.ID
	}
	want := map[int64]bool{
		row(false, false, notes.StatusOpen, 0):                   true, // stopped by a person: today's rule
		row(false, false, "", 0):                                 true,
		row(true, false, notes.StatusInProgress, window*2):       false,
		row(true, false, notes.StatusReadyForReview, window*2):   false,
		row(true, false, "", 0):                                  false,
		row(true, false, notes.StatusComplete, window-time.Hour): false,
		row(true, false, notes.StatusComplete, window+time.Hour): true,
		row(true, true, notes.StatusComplete, window+time.Hour):  false,
	}
	due, err := f.store.ListReapableStopped(f.asOwner, window)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]bool{}
	for _, d := range due {
		got[d.ID] = true
	}
	for id, w := range want {
		a := f.get(t, id)
		if got[id] != w {
			t.Errorf("agent asleep=%v task=%v: due %v, want %v", a.AsleepAt != nil, a.NoteID != nil, got[id], w)
		}
		if claimed, err := f.store.ClaimStoppedReap(f.asOwner, id, window); err != nil || claimed != w {
			t.Errorf("agent asleep=%v task=%v: claimed %v (%v), want %v", a.AsleepAt != nil, a.NoteID != nil, claimed, err, w)
		}
	}
}

// TestTheSlotsCardIsNotRaisedWithRoom: the measured case. The chief asks for
// the card at 2 of 10: nothing is shown, and it is told what is free.
func TestTheSlotsCardIsNotRaisedWithRoom(t *testing.T) {
	f := newSleepFixture(t)
	f.slot(t, 0)
	f.slot(t, 0)
	var got struct {
		Free   int   `json:"free"`
		Raised bool  `json:"raised"`
		Card   int64 `json:"slots_card"`
	}
	out := f.call(f.chief, chiefSlotsCardTool, map[string]any{})
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Free != plugins.MaxChiefLiveAgents-2 || got.Raised || got.Card != 0 {
		t.Fatalf("at 2 live the tool answered %s; want %d free and no card", out, plugins.MaxChiefLiveAgents-2)
	}
	if c := f.cards(t); len(c) != 0 {
		t.Fatalf("a card was raised at 2 of %d: %q", plugins.MaxChiefLiveAgents, c[0].Question)
	}
	// Nor with every slot taken and some of them idle, which it leaves alone.
	var idle agents.Agent
	for range plugins.MaxChiefLiveAgents - 2 {
		idle = f.slot(t, 10*time.Minute)
	}
	if out := f.call(f.chief, chiefSlotsCardTool, map[string]any{}); !strings.Contains(out, `"raised":false`) || len(f.cards(t)) != 0 {
		t.Fatalf("with idle agents to make room the tool answered %s and the owner has %d cards", out, len(f.cards(t)))
	}
	if a := f.get(t, idle.ID); a.AsleepAt != nil {
		t.Fatal("the chief's tool put an agent to sleep")
	}
	f.exec(t, `UPDATE agents SET status='stopped' WHERE id=$1`, idle.ID)
	if _, _, err := f.srv.raiseChiefSlotsCard(f.asOwner, *f.srv.chiefBudgetNow(f.asOwner)); !errors.Is(err, errSlotsFree) {
		t.Fatalf("raising the card itself with room: %v, want errSlotsFree", err)
	}
}

// TestAForwardWakesASleepingAgent: the chief's task_forward reaches a sleeping
// agent, and its task still counts as worked.
func TestAForwardWakesASleepingAgent(t *testing.T) {
	f := newSleepFixture(t)
	n := f.task(t, "forwarded")
	a := f.agent(t, 3*time.Hour, &n, "")
	f.sleeps(t, a)
	if out := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": n.ID}); !strings.Contains(out, chiefDispatchHasAgent) {
		t.Errorf("a second start on a task whose agent sleeps answered %s", out)
	}
	if out := f.call(f.chief, taskForwardTool, map[string]any{"task_id": n.ID, "note": "see the new comment"}); strings.Contains(out, `"error"`) {
		t.Fatalf("task_forward to a sleeping agent: %s", out)
	}
	f.wake()
	f.wake()
	if got := f.pod.sent(a.ID); len(got) != 1 || !strings.Contains(got[0], "see the new comment") {
		t.Fatalf("sent %q, want the forward once", got)
	}
}

// TestAnAnswerWakesASleepingAgent: the owner's answer to a sleeping agent's
// question starts it, and the answer's own delivery hands it over.
func TestAnAnswerWakesASleepingAgent(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	ask, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: attention.Asker{AgentID: a.ID, Label: a.Name}, Question: "Which one?"})
	if err != nil {
		t.Fatal(err)
	}
	f.sleeps(t, a)
	if _, err := f.srv.ext.Attention.Answer(f.asOwner, ask.ID, "the first"); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE attention_asks SET resolved_at=now()-interval '1 hour' WHERE id=$1`, ask.ID)
	if got := f.srv.deliverAnswer(f.sys, f.owner, ask.ID); got != answerLeftQueued {
		t.Fatalf("the delivery to a sleeping agent: %s, want it left queued", got)
	}
	f.wake()
	f.wake()
	if got := f.srv.deliverAnswer(f.sys, f.owner, ask.ID); got != answerDelivered {
		t.Fatalf("the delivery once it is awake: %s, want delivered", got)
	}
	if got := f.pod.sent(a.ID); len(got) != 1 || !strings.Contains(got[0], "the first") {
		t.Fatalf("sent %q, want the answer once", got)
	}
}

// TestTheWakeButton: it wakes a sleeping agent and refuses one a person
// stopped, which needs Start and its fresh sign-in.
func TestTheWakeButton(t *testing.T) {
	f := newSleepFixture(t)
	press := func(ctx context.Context, a agents.Agent) int {
		req := httptest.NewRequest(http.MethodPost, "/agents/"+strconv.FormatInt(a.ID, 10)+"/wake", nil).WithContext(ctx)
		req.SetPathValue("id", strconv.FormatInt(a.ID, 10))
		rec := httptest.NewRecorder()
		f.srv.handleAgentWake(rec, req)
		return rec.Code
	}
	stopped := f.agent(t, time.Hour, nil, "status='stopped'")
	if code := press(f.asOwner, stopped); code != http.StatusConflict {
		t.Errorf("Wake on an agent a person stopped: HTTP %d, want 409", code)
	}
	// The store refuses it too: a person's Stop between the button's read and
	// its write stands.
	if ok, err := f.store.WantWake(f.asOwner, stopped.ID, askedNow()); err != nil || ok {
		t.Errorf("an agent a person stopped can be asked to wake: %v %v", ok, err)
	}
	a := f.agent(t, 3*time.Hour, nil, "")
	f.sleeps(t, a)
	if code := press(f.as(f.newMember(t)), a); code != http.StatusNotFound || f.get(t, a.ID).Waking() {
		t.Errorf("another person's Wake: HTTP %d, want 404 and nothing woken", code)
	}
	if code := press(f.asOwner, a); code != http.StatusOK {
		t.Fatalf("Wake on a sleeping agent: HTTP %d, want 200", code)
	}
	f.wake()
	f.wake()
	if got := f.get(t, a.ID); got.Status != agents.StatusRunning || got.AwaitsWake() {
		t.Errorf("after Wake the agent is %s, want running", got.Status)
	}
	if f.get(t, stopped.ID).Status != agents.StatusStopped {
		t.Error("the agent a person stopped was started")
	}
}

// TestASleepingAgentHasNoTerminalToOpen: opening one is refused, and an open
// one marks its agent.
func TestASleepingAgentHasNoTerminalToOpen(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	if !f.srv.holdTerminal(f.asOwner, a) || f.get(t, a.ID).TerminalAt == nil {
		t.Fatal("a terminal opened on an awake agent is not marked")
	}
	f.staysUp(t, f.get(t, a.ID))
	f.exec(t, `UPDATE agents SET terminal_at=now()-interval '1 hour' WHERE id=$1`, a.ID)
	f.sleeps(t, f.get(t, a.ID))
	if f.srv.holdTerminal(f.asOwner, a) {
		t.Error("a terminal may be opened on a sleeping agent")
	}
}

// TestAnInterruptedSleepThatIsCalledOffIsNotBegunAgainAtOnce: the pass that
// settles it reads the idle agents too, and which comes first is chance. Asked
// again a minute later, as every agent that stayed awake.
func TestAnInterruptedSleepThatIsCalledOffIsNotBegunAgainAtOnce(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.prov.stopErr = errors.New("no answer")
	f.staysUp(t, a)
	f.prov.stopErr = nil
	for range 3 { // the second reads it settled for sure
		f.srv.AgentSleepPass(f.sys)
	}
	if got := f.get(t, a.ID); got.AsleepAt != nil || got.Status != agents.StatusRunning {
		t.Fatalf("it is %s, asleep %v; want it awake for a minute%s", got.Status, got.Asleep(), f.log.about(a))
	}
	f.srv.sleepAsked = askAgain{} // as a minute later
	f.srv.AgentSleepPass(f.sys)
	if !f.get(t, a.ID).Asleep() {
		t.Errorf("a minute later it does not sleep%s", f.log.about(a))
	}
}

// TestAShorterWaitDoesNotReplaceALongerOne: files that could not be kept put an
// agent off for longer than a sleep that was called off.
func TestAShorterWaitDoesNotReplaceALongerOne(t *testing.T) {
	var l askAgain
	now := time.Now()
	l.wait(1, now.Add(agentSleepKeepAgain))
	l.wait(1, now.Add(agentSleepAskAgain))
	if !l.waits(1, now.Add(2*agentSleepAskAgain)) {
		t.Error("the shorter wait replaced the longer one")
	}
	if l.waits(1, now.Add(agentSleepKeepAgain)) {
		t.Error("it waits past the longer one")
	}
}
