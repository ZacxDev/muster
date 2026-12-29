package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
)

// THE CHIEF, OFFICERS AND THE UPDATE AGENT AS CODEX, where a real Postgres decides
// (standing_codex_test.go has the rest).

// TestACodexChiefStartsNothingOnItsOwnersTaskWithoutACard: the owner's own task is Claude
// Code's chief's say-so (TestAPersonsOwnTaskIsStillTheirSaySo), and so is a turn the
// owner typed. For a chief that asks before it acts, in a container or on a machine,
// neither is: it is told to give a request_key, and then the owner's card is raised.
func TestACodexChiefStartsNothingOnItsOwnersTaskWithoutACard(t *testing.T) {
	f := newReleaseFixture(t)
	asCodex := *f.taskRouteFixture
	asCodex.asOwner = withOwnersCardOnly(f.asOwner)
	before := len(f.ownersAgents(t))
	for name, args := range map[string]map[string]any{
		"no request_key":            {"target": "pod/claude-code"},
		"owner_asked and no key":    {"target": "pod/claude-code", "owner_asked": true},
		"a request_key":             {"target": "pod/claude-code", "request_key": "k-codex-task"},
		"owner_asked, in their own": {"target": "pod/claude-code", "request_key": "k-codex-typed", "owner_asked": true},
	} {
		n := f.task(t, "codex "+name)
		args["task_id"] = n.ID
		if args["owner_asked"] == true {
			f.ownerTurn(t, f.chief, f.owner, "Start an agent on it.")
		}
		text := asCodex.callRaw(f.chief, agentDispatchTool, args)
		if args["request_key"] == nil {
			if !strings.Contains(text, chiefReleaseCardOnly) {
				t.Errorf("%s: %s", name, truncate(text, 300))
			}
		} else if heldCard(text) <= 0 {
			t.Errorf("%s: no card: %s", name, truncate(text, 300))
		}
	}
	if n := len(f.ownersAgents(t)); n != before {
		t.Fatalf("%d agents started", n-before)
	}
}

// TestAnUpdateRunsAsWhatTheAdminChose: Codex where the computer says it can, recorded so;
// refused where it cannot, saying what to do, with nothing started or held.
func TestAnUpdateRunsAsWhatTheAdminChose(t *testing.T) {
	f := newUpdateFixture(t)
	f.m.mu.Lock()
	codexReadyHost(&f.m.hosts[0])
	f.m.mu.Unlock()
	for _, form := range []url.Values{
		{"via": {"host"}, "host": {"host-charlie"}, "runs_as": {"codex"}},
		{"via": {"host"}, "host": {"host-bravo"}, "runs_as": {"opencode"}},
	} {
		if w := f.startUpdate(t, form); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "cannot run the update agent as you chose") {
			t.Errorf("%v: %d", form, w.Code)
		}
	}
	if n := len(f.m.spawnCalls()); n != 0 {
		t.Fatalf("%d spawns for a refused choice", n)
	}
	w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-bravo"}, "runs_as": {"codex"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Codex is updating muster") {
		t.Fatalf("start: %d\n%s", w.Code, w.Body)
	}
	c := f.m.spawnCalls()[0]
	if k, _ := mirror.SpawnKindOf(c.req.Prompt); c.req.Runtime != "codex" || !c.req.Scratch || k != mirror.SpawnKindUpdate || !strings.Contains(c.req.Prompt, spawnPermissionCodex) {
		t.Errorf("asked for %+v", c.req)
	}
	if rows := f.allHostRows(t); len(rows) != 1 || rows[0].Runtime != "codex" {
		t.Errorf("recorded %+v", rows)
	}
}

// TestAnOfficerIsDeclaredToRunAsCodex: from its form and its API, kept by an edit that
// does not show the choice, and only on a machine.
func TestAnOfficerIsDeclaredToRunAsCodex(t *testing.T) {
	host := spawnableHost(hostOffHost, true)
	host.AgentClose = true
	codexReadyHost(&host)
	r := newPageRig(t, declRigOpts{hosts: []mirror.HostView{host}})
	stored := func() officers.Declaration {
		t.Helper()
		row, err := r.store.GetDeclared(authz.System(context.Background()), 1, declID)
		if err != nil {
			t.Fatal(err)
		}
		return row.Fields
	}
	f := wizardForm()
	f.Set("runtime", "host")
	f.Set("host", hostOffHost)
	f.Set("agent_cli", "codex")
	if rec := r.page(t, 1, http.MethodPost, "/officers/new", f); rec.Code != http.StatusSeeOther {
		t.Fatalf("create: %d %.600s", rec.Code, rec.Body.String())
	}
	if d := stored(); d.AgentCLI != "codex" {
		t.Fatalf("stored %+v", d)
	}
	if o := r.officerFor(t, 1, declID); o.CLI() != "codex" || !o.OnHost() {
		t.Fatalf("runs as %+v", o)
	}
	form := r.page(t, 1, http.MethodGet, "/officers/"+declID+"/edit", nil).Body.String()
	sub := browserForm(t, form, "officer-form")
	if sub.Get("agent_cli") != "codex" {
		t.Errorf("the edit form submits %q", sub.Get("agent_cli"))
	}
	sub.Del("agent_cli")
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", sub); rec.Code != http.StatusSeeOther || stored().AgentCLI != "codex" {
		t.Errorf("an edit that shows no choice: %d, stored %q", rec.Code, stored().AgentCLI)
	}
	sub.Set("agent_cli", "sh")
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", sub); rec.Code != http.StatusBadRequest || stored().AgentCLI != "codex" {
		t.Errorf("a CLI muster does not know: %d, stored %q", rec.Code, stored().AgentCLI)
	}
	sub.Set("agent_cli", "claude")
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", sub); rec.Code != http.StatusSeeOther || stored().AgentCLI != "claude" {
		t.Errorf("back to Claude Code: %d, stored %q", rec.Code, stored().AgentCLI)
	}

	// Without a machine that runs Codex the form says nothing of it.
	plain := spawnableHost(hostOffHost, true)
	plain.AgentClose = true
	r.m.mu.Lock()
	r.m.hosts = []mirror.HostView{plain}
	r.m.mu.Unlock()
	if form := r.page(t, 1, http.MethodGet, "/officers/"+declID+"/edit", nil).Body.String(); strings.Contains(form, `name="agent_cli"`) || !strings.Contains(form, `id="officer-host"`) {
		t.Error("the form offers a choice of one")
	}
}

// upstreamNotes reads every task as one an outside tracker owns.
type upstreamNotes struct{ notes.Store }

func (u upstreamNotes) Get(ctx context.Context, id int64) (notes.Note, error) {
	n, err := u.Store.Get(ctx, id)
	n.Ref = &notes.Reference{}
	return n, err
}

// TestACodexOfficerWritesNothingToAnOutsideTracker: on its own task, once an outside
// tracker owns it. Such a write needs the owner's tap, which an officer cannot ask for.
// On a task of muster's own it writes, and Claude Code's officer writes as before.
func TestACodexOfficerWritesNothingToAnOutsideTracker(t *testing.T) {
	w := officerTaskWorld(t, true)
	id := w.fileTask(w.workItem("codex-upstream"), "officer-task-fixture codex", "Run it on a machine.").TaskID
	args := `{"id":` + strconv.FormatInt(id, 10) + `,"body":"looked at it"}`
	comment := func(key string) string {
		return w.srv.toolHostOfficerInstance(w.mirrorCtx(), w.agent, chiefCaller(hostOffHost, key, w.spawn.Window), "task_comment", args)
	}
	if out := comment(cxChiefKey); isToolErr(out) {
		t.Fatalf("on muster's own task: %s", out)
	}
	w.srv.ext.Notes = upstreamNotes{w.srv.ext.Notes}
	if out := comment(cxChiefKey); !isToolErr(out) {
		t.Errorf("on an outside tracker's: %s", out)
	}
	if out := comment(hostOffSess); isToolErr(out) {
		t.Errorf("Claude Code's officer: %s", out)
	}
}
