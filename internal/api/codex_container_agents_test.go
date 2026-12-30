package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/codexspend"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/openaiprice"
)

// A container that runs Codex alone: an agent started for a task, whose row says so by its
// model, and an officer's instance, whose officer does.

const tokCodexTask = "tok-codex-task-agent"

// withTaskAgent adds an agent of the admin's whose container runs Codex.
func (r *codexRig) withTaskAgent() agents.Agent {
	a := agents.Agent{ID: 77, Name: "calm-heron", Kind: agents.KindClaudeCode, Model: "gpt-6.1-terra", OwnerID: 1, HooksToken: tokCodexTask, Status: agents.StatusRunning}
	r.ag.rows = append(r.ag.rows, a)
	return a
}

func TestAContainerThatRunsCodexIsKnownByMustersOwnRecord(t *testing.T) {
	r := newCodexRig(t, false, nil)
	a := r.withTaskAgent()
	// Its model is its row's, whatever session it names, or none.
	for _, session := range []string{"primary", "-", keyClaudeSide} {
		if st, out := r.ask(t, tokCodexTask, session); st != http.StatusOK {
			t.Errorf("named %q: %d %s", session, st, out)
		}
	}
	if !slices.Equal(r.held, []string{"calm-heron agent:77 gpt-6.1-terra", "calm-heron agent:77 gpt-6.1-terra", "calm-heron agent:77 gpt-6.1-terra"}) {
		t.Errorf("a name the container gives has a limit of its own: held for %q", r.held)
	}
	// It is on no Claude account: a refusal of OpenAI's cools none.
	if !r.s.NoClaudeAccount(context.Background(), a) || r.s.NoClaudeAccount(context.Background(), chiefRowByID(t, 10)) {
		t.Error("whose Claude account a failure is counted against")
	}
	// 🔴 A tool call that leaves the session's name out is still Codex's.
	for _, session := range []string{"-", "primary"} {
		if out := r.mcpCall(t, tokCodexTask, session, "attention_wait", `{"id":0}`); strings.Contains(out, "awaiting_owner") {
			t.Errorf("waiting for its own ask, named %q: %s", session, out)
		}
	}
	what, tap := containerTapAsks("a_tool_added_later", false)
	if !tap || what == "" {
		t.Error("a tool nobody decided about needs no tap")
	}
	// The same agent on another owner's account, or with Codex off, reaches nothing.
	r.ag.rows[len(r.ag.rows)-1].OwnerID = 2
	if st, out := r.ask(t, tokCodexTask, "primary"); st != http.StatusBadRequest || !strings.Contains(out, "admin's agents only") {
		t.Errorf("another owner's: %d %s", st, out)
	}
}

// What the chief is told of starting an agent names Codex only where one may be started.
func TestTheChiefIsToldOfCodexOnlyWhereItIsOffered(t *testing.T) {
	r := newCodexRig(t, false, nil)
	says := func(ctx context.Context) (when, next bool) {
		return strings.Contains(r.s.dispatchTargetWhen(ctx, "pod/claude-code"), "Codex"), strings.Contains(r.s.podCardNext(ctx), "Codex")
	}
	r.s.codex.tasks = true
	if when, next := says(chiefHostAs(1)); !when || !next {
		t.Errorf("offered: %v %v", when, next)
	}
	if when, next := says(chiefHostAs(2)); when || next {
		t.Errorf("a member's chief, which is not: %v %v", when, next)
	}
	r.s.codex.tasks = false
	if when, next := says(chiefHostAs(1)); when || next {
		t.Errorf("where agents ask before a command: %v %v", when, next)
	}
	r.s.codex = nil
	if when, next := says(chiefHostAs(1)); when || next {
		t.Errorf("off: %v %v", when, next)
	}
}

// trackerNotes is one task, of an outside tracker's or of muster's own, that takes writes.
type trackerNotes struct{ refFlipNotes }

func (trackerNotes) AddComment(_ context.Context, c notes.Comment) (notes.Comment, error) { return c, nil }

func (n trackerNotes) SetStatus(ctx context.Context, id int64, status string) (notes.Note, error) {
	out, err := n.Get(ctx, id)
	out.Status = status
	return out, err
}

// 🔴 NOR IS THE TAP SKIPPED OVER THE API: an agent that runs Codex reports on a task of
// muster's own there, and not on an outside tracker's, whose tool waits for its owner.
func TestACodexAgentWritesToNoOutsideTrackerOverTheAPI(t *testing.T) {
	r := newCodexRig(t, false, nil)
	const task = 41
	id := int64(task)
	r.withTaskAgent()
	codex := &r.ag.rows[len(r.ag.rows)-1]
	codex.NoteID = &id
	claude := *codex
	claude.ID, claude.Model, claude.HooksToken = 78, "opus", "tok-claude-task-agent"
	r.ag.rows = append(r.ag.rows, claude)
	call := func(tok string, reference bool, method, path, body string) (int, string) {
		var enqueued, added int
		r.s.ext.Notes = trackerNotes{refFlipNotes{ref: reference, enqueued: &enqueued, added: &added}}
		w := serveCall(t, r.h, method, path, strings.NewReader(body), map[string]string{"X-Muster-Token": tok})
		return w.Code, w.Body.String()
	}
	for _, c := range [][3]string{{http.MethodPost, "/agent/task/comment", `{"body":"done"}`}, {http.MethodPatch, "/agent/task/status", `{"status":"in_progress"}`}} {
		if st, out := call(tokCodexTask, true, c[0], c[1], c[2]); st != http.StatusForbidden || !strings.Contains(out, "task_comment") {
			t.Errorf("%s of an outside task from Codex: %d %s", c[1], st, out)
		}
		if st, out := call(tokCodexTask, false, c[0], c[1], c[2]); st >= 300 {
			t.Errorf("%s of muster's own from Codex: %d %s", c[1], st, out)
		}
		if st, out := call("tok-claude-task-agent", true, c[0], c[1], c[2]); st != http.StatusAccepted {
			t.Errorf("%s of an outside task from Claude Code, unchanged: %d %s", c[1], st, out)
		}
	}
}

func TestStartingAnAgentInCodex(t *testing.T) {
	ctx := chiefHostAs(1)
	r := newCodexRig(t, false, nil)
	const model = "gpt-6.2-sol"
	resolve := func(owner int64, pin string) (string, error) {
		return r.s.resolveAccount(chiefHostAs(owner), agents.KindClaudeCode, pin, model)
	}
	if _, err := resolve(1, ""); err == nil || !strings.Contains(err.Error(), "MUSTER_AGENT_CC_BYPASS_TASKS") {
		t.Errorf("where agents ask before a command: %v", err)
	}
	r.s.codex.tasks = true
	if account, err := resolve(1, ""); err != nil || account != "" {
		t.Errorf("offered: account %q, %v", account, err)
	}
	if _, err := resolve(1, "acct-one"); !errors.Is(err, ErrDispatchRefused) {
		t.Errorf("with a Claude account pinned: %v", err)
	}
	if _, err := resolve(2, ""); err == nil || !strings.Contains(err.Error(), "admin's agents only") {
		t.Errorf("a member's: %v", err)
	}
	if _, err := r.s.resolveAccount(ctx, agents.KindClaudeCode, "", "gpt-9-dear"); err == nil {
		t.Error("a model with no price was taken")
	}
	// Claude Code's, unchanged: no model, or one of Claude's, on an account of the pool's.
	for _, m := range []string{"", "opus"} {
		if account, err := r.s.resolveAccount(ctx, agents.KindClaudeCode, "", m); err != nil || account != "acct-one" {
			t.Errorf("model %q: account %q, %v", m, account, err)
		}
	}
	r.s.codex = nil
	if _, err := resolve(1, ""); err == nil || !strings.Contains(err.Error(), "is off on this server") {
		t.Errorf("off: %v", err)
	}
}

// codexPodOfficerRig is the officer rig whose first officer runs in Codex on muster's servers.
func codexPodOfficerRig(t *testing.T, on bool) *officerRig {
	t.Helper()
	r := newOfficerRigWith(t, map[string]string{offATok: offA, offBTok: offB}, func(hqURL string) []officers.Officer {
		a := officers.Officer{ID: offA, HQURL: hqURL, MaxInstances: 1, IdleAfter: 30 * time.Minute, PollInterval: time.Minute, Owner: 1, AgentCLI: "codex", Model: "gpt-6.3-astra"}.WithToken(offATok)
		b := officers.Officer{ID: offB, HQURL: hqURL, MaxInstances: 1, IdleAfter: 30 * time.Minute, PollInterval: time.Minute, Owner: 1, Model: "opus"}.WithToken(offBTok)
		return []officers.Officer{a, b}
	})
	if on {
		r.s.codex = &codexContainers{limits: codexspend.Limits{DailyUSD: 20}, now: time.Now}
	}
	return r
}

func TestAnOfficerInCodexOnMustersServers(t *testing.T) {
	r := codexPodOfficerRig(t, true)
	a := agents.Agent{Name: r.a.InstanceName(1), Kind: agents.KindClaudeCode, OwnerID: 1}
	b := agents.Agent{Name: r.b.InstanceName(1), Kind: agents.KindClaudeCode, OwnerID: 1}
	sess, ok := r.s.OfficerClaudeCodeSession(a)
	if !ok || sess.CodexModel != "gpt-6.3-astra" || sess.Model != "" || !sess.BypassPermissions {
		t.Errorf("its pod: %+v", sess)
	}
	if sess, _ := r.s.OfficerClaudeCodeSession(b); sess.CodexModel != "" || sess.Model != "opus" {
		t.Errorf("a Claude Code officer's pod changed: %+v", sess)
	}
	if r.s.codexAgentModel(a) != "gpt-6.3-astra" || r.s.codexAgentModel(b) != "" || !r.s.NoClaudeAccount(context.Background(), a) || r.s.NoClaudeAccount(context.Background(), b) {
		t.Error("which of the two is on Codex")
	}
	r.s.codex.limits.SessionUSD = 2
	if got := r.s.codexLimits(a); got != (codexspend.Limits{DailyUSD: 20}) {
		t.Errorf("held to %+v: a limit on one conversation would stop it for good", got)
	}
	if got := r.s.codexLimits(chiefRowByID(t, 10)); got.SessionUSD != 2 {
		t.Errorf("a chief's chat is held to %+v", got)
	}
	// Its own tools need no tap; a write an outside tracker would be sent is refused.
	r.s.ext.Attention = newMemAttention()
	if out := r.s.codexTool(context.Background(), a, "", officers.ToolBrief, `{}`); strings.Contains(out, "confirmation") {
		t.Errorf("an officer's own tool: %s", out)
	}
	if out := r.s.codexTool(context.Background(), chiefRowByID(t, 10), "", officers.ToolBrief, `{}`); !strings.Contains(out, "confirmation") {
		t.Errorf("the control, a name that is no tool of the caller's own: %s", out)
	}

	r = codexPodOfficerRig(t, false)
	err := officerFleet{s: r.s}.start(context.Background(), r.a, 1, "go")
	if err == nil || !strings.Contains(err.Error(), "is off on this server") || len(r.store.rows) != 2 {
		t.Errorf("started while Codex is off: %v, %d agents", err, len(r.store.rows))
	}
}

// 🔴 "Let muster choose" never spends money its owner did not choose to: an officer in Codex
// goes to one of their machines, or nowhere.
func TestAutoNeverPutsAnOfficerOnBilledCodex(t *testing.T) {
	r := codexPodOfficerRig(t, true)
	if why := r.s.podRuntimeRefusal(); why != "" {
		t.Fatal("this rig runs no pods, so it cannot say: " + why)
	}
	d := officers.Declaration{ID: "marketing:x", Owner: 1, InstanceSlug: "marketing-x-1", MaxInstances: 1}
	place := func(runtime, cli string) (string, string) {
		d.Runtime, d.AgentCLI = runtime, cli
		where, _, why := r.s.resolveRuntime(context.Background(), d, autoPlacement{})
		return where, why
	}
	if where, why := place(officers.RuntimeAuto, "claude"); where != officers.RuntimePod {
		t.Errorf("the control, Claude Code: %q %s", where, why)
	}
	if where, why := place(officers.RuntimeAuto, "codex"); where == officers.RuntimePod || !strings.Contains(why, "billed by use") {
		t.Errorf("Codex: %q %s", where, why)
	}
	if where, why := place(officers.RuntimePod, "codex"); where != officers.RuntimePod {
		t.Errorf("Codex on muster's servers, as chosen: %q %s", where, why)
	}
	r.s.codex = nil
	if where, why := place(officers.RuntimePod, "codex"); where != "" || !strings.Contains(why, "is off on this server") {
		t.Errorf("chosen while it is off: %q %s", where, why)
	}
}

func TestTheOfficerFormOffersCodexWithItsPrice(t *testing.T) {
	fp := formPage{f: formValues{}, opts: runtimeOptions{}}
	if got := agentCLIChoice(fp); got != "" {
		t.Errorf("offered where nothing runs it: %s", got)
	}
	fp.opts.PodCodex = true
	if got := agentCLIChoice(fp); !strings.Contains(got, `value="codex"`) || !strings.Contains(got, "billed by use") || !strings.Contains(got, `value="claude" selected`) {
		t.Errorf("%s", got)
	}
	if got := officerModelChoices("opus", true); !slices.Contains(got, openaiprice.DefaultModel) || slices.Contains(got, "opus") || slices.Contains(got, "") {
		t.Errorf("the models of an officer in Codex: %v", got)
	}
	v := declaredOfficerView{RunsOn: officers.RuntimePod, AgentCLI: "codex"}
	if got := plainWhere(v); got != plainWherePod+", with Codex, billed by use" {
		t.Errorf("its page says %q", got)
	}
	v.AgentCLI = "claude"
	if got := plainWhere(v); got != plainWherePod {
		t.Errorf("a Claude Code officer's page changed: %q", got)
	}
}
