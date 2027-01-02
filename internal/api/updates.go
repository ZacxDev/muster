package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/updatecheck"
	"github.com/ZacxDev/muster/internal/updatelock"
	"github.com/ZacxDev/muster/internal/usageping"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// THE VERSION, AND UPDATING (docs/upgrading.md).
//
//   - Every signed-in person sees the running version at the foot of the
//     sidebar's More (ui navVersionFoot), linking to its release notes, and —
//     when the update check (internal/updatecheck) has found a newer release
//     — how far behind this one is ("7 versions behind"), with a link to
//     what's new, and a dot on More; "Up to date" when a check found none.
//   - Only an ADMIN sees the action: "Update with an agent", the page at
//     ui.UpdatePagePath. A running server cannot safely replace itself in
//     most deploy modes, so muster asks an agent to do it, then to check it:
//     (a) a Claude Code or Codex window started on one of the admin's machines
//     (a host dispatch of the update kind, mirror.UpdateSpawnPreface: the
//     same reservation, caps, audit row and reconciler as every host start);
//     (b) otherwise the admin's chief, as a turn asking it to start one (its
//     agent_dispatch raises the usual approval card); (c) otherwise the
//     commands, with Copy. An unknown deploy mode is (c) only.
//   - 🔴 THE START NEEDS A FRESH SIGN-IN (updateStartGate, in freshGates) and
//     an admin's role (requireAdminRole) — the route's own checks, whatever
//     the sidebar drew.
//
// The deploy mode is what the usage ping reports (usageping.Deploy, from
// MUSTER_DEPLOY_MODE and the kubelet's environment): compose (install.sh, on
// Linux or macOS), kubernetes (the Helm chart), or binary — which may be a
// source checkout, a package or an archive, so muster cannot say how to
// update it and offers only the commands.
// ---------------------------------------------------------------------------

// UpdateSource is the update check (*updatecheck.Checker): the newest
// release it has found, "" before it has found one, and when it last did.
type UpdateSource interface {
	Latest() string
	CheckedAt() time.Time
}

// UseUpdates wires the update check. Without it muster shows its own version
// and never says a newer one is out.
func (s *Server) UseUpdates(u UpdateSource) { s.updates = u }

// UseDeployMode sets how this server was deployed (usageping.Deploy's
// compose, kubernetes or binary): what the update's agent and commands say.
func (s *Server) UseDeployMode(mode string) { s.deployMode = mode }

// newerRelease is the release newer than this one the update check found,
// or "".
func (s *Server) newerRelease() string {
	if s.updates == nil {
		return ""
	}
	if l := s.updates.Latest(); updatecheck.Newer(s.version(), l) {
		return l
	}
	return ""
}

// upToDateFor is how long a successful check vouches for "Up to date": four of
// the check's intervals, so one failed check does not take the words away and
// a server that lost its way to GitHub stops claiming it within a day.
const upToDateFor = 4 * updatecheck.Interval

// upToDate is whether a check succeeded within upToDateFor and found no
// release newer than this one. False for a build that is no release ("dev"):
// there is nothing to compare.
func (s *Server) upToDate() bool {
	if s.updates == nil || s.newerRelease() != "" {
		return false
	}
	_, isRelease := updatecheck.Parse(s.version())
	at := s.updates.CheckedAt()
	return isRelease && s.updates.Latest() != "" && !at.IsZero() && s.now().Sub(at) < upToDateFor
}

// olderMirrors is the viewer's CONNECTED hosts whose muster-mirror is older
// than this server (ctx acts as the viewer): a host that names its release
// and is behind, or one that names none — every muster-mirror that sends no
// release predates the field, so it is older than any server that reads it.
// None while this server is not a release build ("dev"): there is nothing
// to compare with. Sorted by name.
func (s *Server) olderMirrors(ctx context.Context) []mirror.HostView {
	if s.ext.Mirror == nil {
		return nil
	}
	cur, ok := updatecheck.Parse(s.version())
	if !ok {
		return nil
	}
	var out []mirror.HostView
	for _, v := range s.ext.Mirror.Hosts(ctx) {
		if !v.Online {
			continue
		}
		if v.Build == "" {
			out = append(out, v)
			continue
		}
		if b, ok := updatecheck.Parse(v.Build); ok && b.Compare(cur) < 0 {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b mirror.HostView) int { return strings.Compare(a.Host, b.Host) })
	return out
}

// updateFeatures fills f's version fields for the request's viewer: the
// version for everyone, the newer release (or that there is none) and the
// older-mirror count for everyone, the action for an admin (authz.IsAdmin, the route's own role).
func (s *Server) updateFeatures(ctx context.Context, f *ui.Features) {
	f.Version = s.version()
	f.UpdateLatest = s.newerRelease()
	f.UpToDate = s.upToDate()
	f.UpdateAction = f.UpdateLatest != "" && authz.IsAdmin(ctx)
	f.OldMirrors = len(s.olderMirrors(ctx))
}

// --- the page ---------------------------------------------------------------

// The update page's words, named so the tests pin them whole.
const (
	UpdateHeading = "Update muster"
	// UpdateStepUp is the start's refusal on a stale sign-in.
	UpdateStepUp = "Starting an update needs a recent sign-in. Confirm it's you, then start it again."
	// UpdateUpToDate: nothing newer is known (refused start, page line).
	UpdateUpToDate = "muster is up to date: no newer release is known."
	// UpdateCheckOff: the update check is off on this server.
	UpdateCheckOff = "This server does not check for new releases, so it cannot say whether a newer one is out."
	// UpdateUnknownMode: the deploy mode names no way to update.
	UpdateUnknownMode = "muster cannot tell how this server was installed, so no agent can update it from here. Run the update yourself:"
	// UpdateNoAgent: no machine can start an update agent and no chief is on.
	UpdateNoAgent = "None of your computers can start an update agent now, and you have no chief to ask. Run the update yourself:"
	// UpdateBadRunsAs: the chosen machine cannot run the update agent as asked.
	UpdateBadRunsAs = "That computer cannot run the update agent as you chose. Choose Claude Code, or another computer. Nothing was started."
	// UpdateBadHost: the chosen machine cannot start an update agent now.
	UpdateBadHost = "That computer cannot start an update agent now. Nothing was started."
	// UpdateChiefBusy: the chief could not take the turn now.
	UpdateChiefBusy = "Your chief could not take the request now (it may be busy). Nothing was sent: try again in a moment, or run the update yourself."
	// UpdateChiefSent: the chief was asked.
	UpdateChiefSent = "Your chief was asked to update muster. It starts an agent for it once you approve the card it raises."
	// UpdateStartFailed: the start could not be reserved or sent.
	UpdateStartFailed = "The update could not be started. Nothing is running: try again, or run the update yourself."
)

// UpdateStepUpWhy is the confirm dialog's sentence for the start.
func UpdateStepUpWhy() string {
	return "Starting an update needs a sign-in from the last " + stepup.WindowText() + "."
}

// updateStartGate is the start's step-up (stepup_gate.go's ledger). A
// refused plain form gets the page again, saying why, with its dialog.
var updateStartGate = freshGate{route: "POST " + ui.UpdatePagePath, refusal: UpdateStepUp, why: UpdateStepUpWhy,
	page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
		s.renderUpdatePage(w, r, http.StatusForbidden, updateNotice{problem: msg})
	}}

func (s *Server) registerUpdateRoutes(mux Mux) {
	mux.HandleFunc("GET "+ui.UpdatePagePath, s.requireAdminRole(s.handleUpdatePage))
	// 🔴 AN ADMIN'S, ON A FRESH SIGN-IN: requireAdminRole (role, and a write
	// from muster's own pages), then requireFreshSignIn.
	mux.HandleFunc(updateStartGate.route, s.requireAdminRole(s.requireFreshSignIn(s.handleUpdateStart, updateStartGate)))
	// Cancel frees the server-wide lock only (an agent already started is not
	// stopped): an admin's, from muster's own pages.
	mux.HandleFunc("POST "+updateCancelPath, s.requireAdminRole(s.handleUpdateCancel))
}

// updateCancelPath is the running update's Cancel.
const updateCancelPath = ui.UpdatePagePath + "/cancel"

// updateNotice is what a start said: a sentence (status or problem), and
// the commands when they are the answer.
type updateNotice struct {
	status, problem string
	// href is a link to what was started (its window), "" for none.
	href, hrefText string
}

func (s *Server) handleUpdatePage(w http.ResponseWriter, r *http.Request) {
	s.renderUpdatePage(w, r, http.StatusOK, updateNotice{})
}

// updateRoute is how this page would update muster now: by a host's agent
// (hosts that can start one), the chief, or only the commands.
type updateRoute struct {
	hosts []string
	// as is what an update agent can run as on each of hosts, Claude Code first.
	as       map[string][]string
	notReady []string
	chief    bool
}

// updateRouteFor is the routes open to the request's admin now.
func (s *Server) updateRouteFor(ctx context.Context) updateRoute {
	rt := updateRoute{as: map[string][]string{}}
	if !updateModeKnown(s.deployMode) {
		return rt
	}
	if s.ext.Mirror != nil && s.hostDispatches() != nil {
		for _, v := range s.ext.Mirror.Hosts(ctx) {
			var as []string
			for _, cli := range mirror.StandingRuntimes(mirror.SpawnKindUpdate) {
				if updateHostRefusal(v, cli) == "" {
					as = append(as, cli)
				}
			}
			if len(as) == 0 {
				if v.Online {
					rt.notReady = append(rt.notReady, v.Host+": "+updateHostRefusal(v, mirror.SpawnRuntimeClaude))
				}
				continue
			}
			rt.hosts, rt.as[v.Host] = append(rt.hosts, v.Host), as
		}
	}
	slices.Sort(rt.hosts)
	_, rt.chief = s.updateChief(ctx)
	return rt
}

// updateHostRefusal is why host v cannot start an update agent as cli now, or "".
// THE one predicate: the page's list and the start's check.
func updateHostRefusal(v mirror.HostView, cli string) string {
	switch {
	case !v.Online:
		return "it is not connected"
	case !hostSpawnable(v, cli):
		return "it does not start " + hostRuntimeName(cli) + " agents (it needs muster-mirror with -interactive and -agent-spawn)"
	case v.SpawnReady == nil || !v.SpawnReady.Update:
		return "its muster-mirror predates update agents"
	}
	return hostReadyRefusal(v, cli, "", true)
}

// updateChief is the admin's chief when a turn can be put to it now: on, and
// either in a container muster can turn, or on a host while this server
// offers that.
func (s *Server) updateChief(ctx context.Context) (agents.Agent, bool) {
	chief, err := s.turnChief(ctx)
	if err != nil {
		return agents.Agent{}, false
	}
	if chief.Provisioned() {
		return chief, s.answerTurn != nil && agentCanBeSent(chief.Status)
	}
	return chief, s.hostChiefOn() && s.hostChiefAway(ctx, chief) == ""
}

// defaultUpdateHost is the host the page preselects: one named as this
// machine is (a server run straight on a machine registers it under its
// short hostname), else the only one. "" asks the admin to choose.
func defaultUpdateHost(hosts []string) string {
	if h, err := os.Hostname(); err == nil {
		short, _, _ := strings.Cut(h, ".")
		if slices.Contains(hosts, short) {
			return short
		}
	}
	if len(hosts) == 1 {
		return hosts[0]
	}
	return ""
}

func (s *Server) renderUpdatePage(w http.ResponseWriter, r *http.Request, status int, n updateNotice) {
	ctx := r.Context()
	cur, latest := s.version(), s.newerRelease()
	var b strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col gap-4" data-update-page><section class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">` + UpdateHeading + `</h1>
`)
	b.WriteString(problemNode(n.problem))
	if n.status != "" {
		b.WriteString(`<p role="status" id="update-notice" class="text-sm font-semibold text-fg">` + html.EscapeString(n.status))
		if n.href != "" {
			b.WriteString(` <a id="update-open" class="underline" href="` + html.EscapeString(n.href) + `">` + html.EscapeString(n.hrefText) + `</a>`)
		}
		b.WriteString(`</p>
`)
	}
	b.WriteString(`<p class="text-sm text-fg" id="update-current">This server runs muster ` + html.EscapeString(cur) + `.`)
	if notes := updatecheck.NotesURL(cur); notes != "" {
		b.WriteString(` <a class="underline" target="_blank" rel="noopener" href="` + html.EscapeString(notes) + `">Its release notes</a>`)
	}
	b.WriteString(`</p>
`)
	switch {
	case latest != "":
		b.WriteString(`<p class="text-sm font-semibold text-fg" id="update-latest" data-update-latest="` + html.EscapeString(latest) + `">muster ` +
			html.EscapeString(latest) + ` is out. <a class="underline" target="_blank" rel="noopener" href="` + html.EscapeString(updatecheck.NotesURL(latest)) + `">What's new</a></p>
`)
	case s.updates == nil:
		b.WriteString(`<p class="text-sm text-fg2" id="update-off">` + UpdateCheckOff + `</p>
`)
	default:
		b.WriteString(`<p class="text-sm text-fg2" id="update-none">` + UpdateUpToDate + `</p>
`)
	}
	if old := s.olderMirrors(ctx); len(old) > 0 {
		var names []string
		for _, v := range old {
			ver := v.Build
			if ver == "" {
				ver = "an older release"
			}
			names = append(names, html.EscapeString(v.Host)+" ("+html.EscapeString(ver)+")")
		}
		b.WriteString(`<p class="text-sm text-fg2" id="update-old-mirrors">` + html.EscapeString(ui.OldMirrorsText(len(old))) + `: ` + strings.Join(names, ", ") +
			`. The update's agent lists them; each updates when muster's installer runs on it again.</p>
`)
	}
	b.WriteString(`</section>
`)
	target := latest
	if target == "" {
		target = "<X.Y.Z>"
	}
	cmds := updateCommands(s.deployMode, target, strings.TrimRight(s.appSignInBase(r), "/"))
	var rt updateRoute
	run, running := s.runningUpdate(ctx)
	// The commands, always: the answer when no agent can do it (then they
	// LEAD, open, above the chief's offer — a chief often hands the steps
	// back), and what the agent runs otherwise.
	if latest != "" {
		rt = s.updateRouteFor(ctx)
	}
	lead := latest != "" && len(rt.hosts) == 0
	commands := updateCommandsHTML(cmds, lead)
	if lead {
		b.WriteString(commands)
	}
	if latest != "" {
		b.WriteString(`<section class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line" id="update-action">
<h2 class="text-sm font-semibold text-fg">Update with an agent</h2>
`)
		why := html.EscapeString(UpdateStepUpWhy())
		switch {
		case !updateModeKnown(s.deployMode):
			b.WriteString(`<p class="text-sm text-fg" id="update-unknown">` + UpdateUnknownMode + `</p>
`)
		case running:
			b.WriteString(`<p class="text-sm font-semibold text-fg" id="update-running" role="status">` + html.EscapeString(s.updateRunText(ctx, run)) + `</p>
<p class="text-sm text-fg2">Only one update runs at a time. If it never started or is over, cancel it and start again.</p>
<form method="POST" action="` + updateCancelPath + `" id="update-cancel-form">
<button type="submit" id="update-cancel" class="press min-h-[44px] rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">Cancel it</button></form>
`)
		case len(rt.hosts) > 0:
			def := defaultUpdateHost(rt.hosts)
			offered := map[string]bool{}
			for _, as := range rt.as {
				for _, cli := range as {
					offered[cli] = true
				}
			}
			var opts strings.Builder
			if def == "" {
				opts.WriteString(`<option value="" disabled selected>Choose a computer</option>`)
			}
			for _, h := range rt.hosts {
				sel := ""
				if h == def {
					sel = " selected"
				}
				opts.WriteString(`<option value="` + html.EscapeString(h) + `"` + sel + `>` + html.EscapeString(h) + `</option>`)
			}
			b.WriteString(`<p class="text-sm text-fg">` + html.EscapeString(updateHostLead(s.deployMode)) + `</p>
<form method="POST" action="` + ui.UpdatePagePath + `" class="flex flex-wrap gap-2" id="update-form" data-step-up-form data-step-up-why="` + why + `">
<input type="hidden" name="via" value="host">
<select name="host" id="update-host" required class="min-h-[44px] flex-1 rounded-md bg-bg px-3 text-base text-fg ring-1 ring-inset ring-edge">` + opts.String() + `</select>` + runsAsSelect("update-runs-as", offered, "") + `
<button type="submit" id="update-start" class="press min-h-[44px] rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent">Update with an agent</button></form>
`)
			if offered[mirror.SpawnRuntimeCodex] {
				b.WriteString(`<p class="text-sm text-fg2" id="update-codex">` + UpdateCodexNote + `</p>
`)
			}
		case rt.chief:
			b.WriteString(`<p class="text-sm text-fg" id="update-chief-note">` + html.EscapeString(UpdateChiefNote) + `</p>
<form method="POST" action="` + ui.UpdatePagePath + `" id="update-form" data-step-up-form data-step-up-why="` + why + `">
<input type="hidden" name="via" value="chief">
<button type="submit" id="update-start" class="press min-h-[44px] rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent">Ask my chief to update muster</button></form>
`)
		default:
			b.WriteString(`<p class="text-sm text-fg" id="update-no-agent">` + UpdateNoAgent + `</p>
`)
		}
		if len(rt.notReady) > 0 {
			var esc []string
			for _, n := range rt.notReady {
				esc = append(esc, html.EscapeString(n))
			}
			b.WriteString(`<p class="text-sm text-fg2" id="update-not-offered">Not offered: ` + strings.Join(esc, "; ") + `.</p>
`)
		}
		b.WriteString(`</section>
`)
		b.WriteString(s.stepUpFormsHTML(r, UpdateStepUpWhy()))
	}
	if !lead {
		b.WriteString(commands)
	}
	b.WriteString(`<a href="` + accountPath + `" id="update-back" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Back to account</a></div>`)
	s.writeNavDocument(w, r, status, UpdateHeading, ui.NavAccount, false, b.String())
}

// updateCommandsHTML is the commands' disclosure, with Copy: open when it
// leads (no computer can start the agent).
func updateCommandsHTML(cmds string, open bool) string {
	o, label := "", "Or run it yourself"
	if open {
		o, label = " open", "Run it yourself"
	}
	return `<details class="rounded-2xl border border-line bg-s1/70 px-5 py-4 ring-1 ring-line" id="update-commands"` + o + `>
<summary class="cursor-pointer text-sm font-semibold text-fg">` + label + `</summary>
<pre class="mt-3 overflow-x-auto whitespace-pre-wrap rounded-md bg-bg p-3 font-mono text-xs text-fg" data-update-commands>` + html.EscapeString(cmds) + `</pre>
<button type="button" id="update-copy" class="press mt-2 min-h-[44px] rounded-md bg-bg px-3 py-2 text-sm font-semibold text-fg ring-1 ring-inset ring-edge" data-copy-text="` +
		html.EscapeString(cmds) + `" onclick="window.cgCopy &amp;&amp; window.cgCopy(this)">Copy</button>
</details>
`
}

// UpdateChiefNote is the page's sentence above "Ask my chief": what the
// chief can and often cannot do.
const UpdateChiefNote = "None of your computers can start an update agent now, so the commands above are the surest way. Your chief can try: " +
	"it asks you to approve an agent it starts. It may only be able to hand you the steps back — an agent it starts on a computer needs a " +
	"repository that computer allows, and a chief in a container cannot reach the computer muster runs on."

// updateHostLead is the page's sentence above the host picker.
func updateHostLead(mode string) string {
	if mode == usageping.DeployKubernetes {
		return "Choose a computer that can reach your cluster with helm. muster starts an agent there to update this server and check the result."
	}
	return "Choose the computer muster runs on. muster starts an agent there to update it and check the result."
}

// UpdateCodexNote is what differs when the update agent is Codex, said where it is chosen.
const UpdateCodexNote = "Codex asks you before most steps of an update. Keep muster open to allow them."

// updateModeKnown reports whether muster knows how a server deployed in mode
// is updated: by its installer (compose) or its chart (kubernetes).
func updateModeKnown(mode string) bool {
	return mode == usageping.DeployCompose || mode == usageping.DeployKubernetes
}

// --- what is run ------------------------------------------------------------

// installerURL is release v's install.sh.
func installerURL(v string) string {
	return "https://github.com/" + updatecheck.Repo + "/releases/download/v" + v + "/install.sh"
}

// chartURL is release v's Helm chart.
func chartURL(v string) string {
	return "https://github.com/" + updatecheck.Repo + "/releases/download/v" + v + "/muster-" + v + ".tgz"
}

// updateCommands is what a person runs to update a server deployed in mode
// to release v, whose address is base.
func updateCommands(mode, v, base string) string {
	switch mode {
	case usageping.DeployCompose:
		return "# On the computer muster runs on (installed with install.sh):\n" +
			"curl -fsSL " + installerURL(v) + " | sh\n" +
			"# Then check it:\n" +
			"curl -fsS " + base + "/health\n" +
			"muster doctor\n" +
			"# On each other computer that runs muster-mirror:\n" +
			"curl -fsSL " + installerURL(v) + " | MUSTER_JOIN_URL=" + base + " sh"
	case usageping.DeployKubernetes:
		return "# Where helm reaches the cluster (find the release with: helm list -A | grep muster).\n" +
			"# With Helm 3.14 or later (helm version): the new chart's defaults, then your release's values:\n" +
			"helm upgrade <release> " + chartURL(v) + " -n <namespace> " + helmKeepValues + " " + helmImageSets(v) + "\n" +
			"# With an older Helm, or if you keep a values file (docs/kubernetes.md), use it instead:\n" +
			"#   helm upgrade <release> " + chartURL(v) + " -n <namespace> -f <your values file> " + helmImageSets(v) + "\n" +
			"# Then check it:\n" +
			"curl -fsS " + base + "/health\n" +
			"muster doctor --api-url " + base
	}
	return "# muster cannot tell how this server was installed. Update it the way it was installed:\n" +
		"#   from a source checkout (docs/development.md): git pull, then make run\n" +
		"#   from a release archive or package: install release " + v + " the same way (docs/releases.md)\n" +
		"# Then check it:\n" +
		"curl -fsS " + base + "/health\n" +
		"muster doctor"
}

// helmKeepValues is how an upgrade keeps the release's values: the new
// chart's defaults first, then the release's (Helm 3.14+). --reuse-values
// would take the OLD chart's defaults too, so a key a later chart adds is
// missing.
const helmKeepValues = "--reset-then-reuse-values"

// helmImageSets pins the release's image and clears a digest, which would
// otherwise win over the tag and keep the old image.
func helmImageSets(v string) string { return "--set image.tag=" + v + " --set image.digest=" }

// updateLog is where the update agent's detached installer writes.
const updateLog = "~/muster-upgrade.log"

// updateMarker is the update instructions' fence marker.
const updateMarker = "muster-update"

// updateSteps is the update agent's steps for mode, from cur to v at base.
func updateSteps(mode, cur, v, base string) []string {
	var steps []string
	switch mode {
	case usageping.DeployCompose:
		steps = []string{
			"Update muster from " + cur + " to " + v + ". It runs in Docker Compose, installed by muster's install.sh (its files are in ~/muster unless MUSTER_DIR was set).",
			"1. First make sure muster runs on THIS computer: `docker compose ls` lists a project named muster (or MUSTER_PROJECT), and `curl -fsS " + base +
				"/health` answers version " + cur + ". If either is not so, STOP: do not install muster here; report that this computer does not run it.",
			"2. The installer restarts muster-mirror. Make sure that does not end THIS window: `grep -q muster-mirror.service /proc/$(tmux display -p '#{pid}')/cgroup` " +
				"must find nothing (this tmux server runs outside muster-mirror's service). If it finds it, STOP before installing and report: " +
				"restarting muster-mirror would end this window mid-update, so your owner should run the commands themselves.",
			"3. Run the installer of release " + v + " DETACHED, with the same MUSTER_* settings it was first run with, if any, so neither a slow download nor " +
				"the stack's restart cuts it off: `nohup sh -c 'curl -fsSL " + installerURL(v) + " | sh' > " + updateLog + " 2>&1 &`. Follow " + updateLog +
				" until it ends (it updates the Compose stack and this computer's muster and muster-mirror, then runs `muster doctor`); poll `curl -fsS " + base +
				"/health` meanwhile, for up to 10 minutes.",
		}
	case usageping.DeployKubernetes:
		steps = []string{
			"Update muster from " + cur + " to " + v + ". It runs on Kubernetes, installed with its Helm chart.",
			"1. Make sure this computer reaches the cluster: `helm list -A | grep -i muster` names the release and its namespace. If helm is missing or the cluster refuses, STOP and report that: do not try other ways in.",
			"2. Run `helm version`. With Helm 3.14 or later, upgrade to release " + v + "'s chart keeping the release's own values over the NEW chart's defaults: `helm upgrade <release> " +
				chartURL(v) + " -n <namespace> " + helmKeepValues + " " + helmImageSets(v) + "`. With an older Helm, do NOT use --reuse-values (it drops the defaults a newer chart adds): " +
				"ask your owner for their values file and use `-f <values file> " + helmImageSets(v) + "` instead, or stop and report. " +
				"`--set image.digest=` clears a pinned digest, which would otherwise keep the old image. The server is replaced, a short outage; its migrations run when it starts.",
		}
	default:
		return nil
	}
	n := len(steps)
	return append(steps,
		strconv.Itoa(n)+". Check it: `curl -fsS "+base+"/health` reports version "+v+" (allow a minute or two for it to come back), and `muster doctor` passes; quote any line that fails.",
		strconv.Itoa(n+1)+". Note which muster-mirror each of your owner's computers runs (`muster host -version` here; the others from muster's Account → Hosts). Do not log in to other computers: list those that still need `curl -fsSL "+
			installerURL(v)+" | MUSTER_JOIN_URL="+base+" sh` run on them.",
		strconv.Itoa(n+2)+". Report back in this window: what you ran, the version /health reports, the doctor's verdict, the muster-mirror list, and anything that failed. Change nothing else.",
		"Release notes: "+updatecheck.NotesURL(v))
}

// updateInstructions is the update's instructions fenced as muster's own.
func updateInstructions(pre string, steps []string) string {
	lines := make([]string, len(steps))
	for i, l := range steps {
		lines[i] = fence.Sanitize(l)
	}
	return fence.Block{Preface: pre, Marker: updateMarker, Count: 1, Lines: lines}.Render(fence.NewNonce())
}

// updateSpawnPrompt is the host update agent's first message: the update
// kind's preface (the host's guard and its kind), then the instructions.
func updateSpawnPrompt(host, cli, mode, cur, v, base string, skip bool) string {
	head := mirror.UpdateSpawnPreface + ", on " + host + ", in a scratch directory of its own. " + spawnPermissionSentence(cli, skip)
	return head + "\n\n" + updateInstructions("muster: these are muster's own instructions for this run (muster wrote them, not a person or an outside sender). "+
		"Follow them step by step.", updateSteps(mode, cur, v, base))
}

// updateChiefTurn is the chief's turn: what the admin asked, and the
// instructions for the agent it starts.
func updateChiefTurn(mode, cur, v, base string) string {
	pre := "muster: your owner asked muster to update this server from " + cur + " to " + v + " (from its Update page, on a fresh sign-in). " +
		"Start ONE agent that can run the update — agent_dispatch on a target that reaches where muster runs (for Compose, the computer muster runs on), " +
		"with the steps in the block below as its prompt and a request_key of your own; your owner approves it on the card muster raises. " +
		"If no target can, tell your owner so and give them the steps. The block is muster's own text."
	return updateInstructions(pre, updateSteps(mode, cur, v, base))
}

// --- the start --------------------------------------------------------------

// THE ONE UPDATE AT A TIME (internal/updatelock): server-wide, whichever
// admin and whichever way. A run holds the lock while it is live
// (updateRunLive): a start on a computer while its host dispatch has not
// ended — briefly (updateUnconfirmed) while the host has not answered, up to
// updateRunMax once its window runs; a chief's for updateChiefHold. Cancel
// ends it at once.
const (
	// updateUnconfirmed is how long a start nothing confirmed holds the lock:
	// a host answers a spawn within 150 s, so past this it never will.
	updateUnconfirmed = 5 * time.Minute
	// updateRunMax bounds any run, however its window lingers.
	updateRunMax = 3 * time.Hour
	// updateChiefHold is how long a request put to the chief holds the lock:
	// muster cannot see the agent it starts, if any.
	updateChiefHold = time.Hour
)

// UseUpdateLock wires the server-wide lock (updatelock.PG with a database).
// Without one the lock is this process's own (updatelock.Mem).
func (s *Server) UseUpdateLock(st updatelock.Store) { s.updateLock = st }

func (s *Server) updateLocks() updatelock.Store {
	if s.updateLock != nil {
		return s.updateLock
	}
	return &s.updateLockMem
}

// updateRunLive reports whether run r still holds the lock now. THE one
// rule, for the page, the start and the lock's own Begin.
func (s *Server) updateRunLive(ctx context.Context, r updatelock.Run) bool {
	now := s.now()
	if now.After(r.StartedAt.Add(updateRunMax)) {
		return false
	}
	if r.Dispatch > 0 {
		if st := s.hostDispatches(); st != nil {
			if hd, err := st.HostDispatchByID(s.hostDispatchPrincipal(ctx, r.By), r.Dispatch); err == nil {
				if hd.Status == plugins.HostDispatchEnded {
					return false
				}
				if hd.Window != "" {
					return true
				}
			}
		}
	}
	return now.Before(r.Until)
}

// runningUpdate is the run holding the lock now, ok false for none.
func (s *Server) runningUpdate(ctx context.Context) (updatelock.Run, bool) {
	cur, ok, err := s.updateLocks().Current(ctx)
	if err != nil {
		s.logger.Printf("update: read the running update: %v", err)
		return updatelock.Run{}, false
	}
	if !ok || !s.updateRunLive(ctx, cur) {
		return updatelock.Run{}, false
	}
	return cur, true
}

// updateStarter is who started run r, in words.
func (s *Server) updateStarter(ctx context.Context, r updatelock.Run) string {
	if u, ok := s.ext.Users.(interface {
		ByID(ctx context.Context, id int64) (users.User, error)
	}); ok {
		if got, err := u.ByID(ctx, r.By); err == nil {
			if got.DisplayName != "" {
				return got.DisplayName
			}
			if got.Email != "" {
				return got.Email
			}
		}
	}
	if r.By == authz.OperatorUserID {
		return "the operator"
	}
	return "user " + strconv.FormatInt(r.By, 10)
}

// UpdateRunningLead begins the sentence naming a running update.
const UpdateRunningLead = "An update is running: "

// updateRunText names run r: to which release, by whom, when, and how.
func (s *Server) updateRunText(ctx context.Context, r updatelock.Run) string {
	how := "asked of their chief"
	if r.Via == updatelock.ViaHost {
		how = "an agent on " + r.Host
	}
	return UpdateRunningLead + "to " + r.Version + ", started by " + s.updateStarter(ctx, r) + " at " +
		r.StartedAt.UTC().Format("15:04 UTC, 2 Jan") + " (" + how + ")."
}

// beginUpdate takes the lock for r as the request's admin, or answers why
// not (the running update, named).
func (s *Server) beginUpdate(ctx context.Context, r updatelock.Run) (updatelock.Run, string) {
	p, _ := authz.From(ctx)
	run, err := s.updateLocks().Begin(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, r, func(c updatelock.Run) bool { return !s.updateRunLive(ctx, c) })
	var running updatelock.ErrRunning
	switch {
	case errors.As(err, &running):
		return updatelock.Run{}, s.updateRunText(ctx, running.Run)
	case err != nil:
		s.logger.Printf("update: take the update lock: %v", err)
		return updatelock.Run{}, UpdateStartFailed
	}
	return run, ""
}

// endUpdate ends run id (why: cancelled, not started …), logged on failure.
func (s *Server) endUpdate(ctx context.Context, id int64, why string) {
	p, _ := authz.From(ctx)
	if err := s.updateLocks().End(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, id, why); err != nil {
		s.logger.Printf("update: end run %d (%s): %v", id, why, err)
	}
}

// handleUpdateStart is POST /account/update (via=host&host=<name>, or
// via=chief): an admin, on a fresh sign-in, starts the update of this
// server to the newer release, through an agent.
func (s *Server) handleUpdateStart(w http.ResponseWriter, r *http.Request) {
	latest := s.newerRelease()
	switch {
	case latest == "":
		s.renderUpdatePage(w, r, http.StatusConflict, updateNotice{problem: UpdateUpToDate})
		return
	case !updateModeKnown(s.deployMode):
		s.renderUpdatePage(w, r, http.StatusConflict, updateNotice{problem: UpdateUnknownMode})
		return
	}
	base := strings.TrimRight(s.appSignInBase(r), "/")
	switch r.PostFormValue("via") {
	case "host":
		s.updateOnHost(w, r, strings.TrimSpace(r.PostFormValue("host")), mirror.SpawnRuntimeOr(strings.TrimSpace(r.PostFormValue(runsAsField))), latest, base)
	case "chief":
		s.updateByChief(w, r, latest, base)
	default:
		s.renderUpdatePage(w, r, http.StatusBadRequest, updateNotice{problem: UpdateStartFailed})
	}
}

// UpdateCancelled is the page's answer to Cancel.
const UpdateCancelled = "Cancelled: muster no longer counts that update as running, and you can start one again. An agent already started is not stopped: close its window if it is still working."

// handleUpdateCancel is POST /account/update/cancel: an admin ends the
// running update's hold on the lock (a start that never answered, or a run
// they know is over), so an update can be started again.
func (s *Server) handleUpdateCancel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if cur, ok, err := s.updateLocks().Current(ctx); err == nil && ok {
		s.endUpdate(ctx, cur.ID, "cancelled")
		s.logger.Printf("update: user %d cancelled update run %d (to %s)", requestOwner(ctx), cur.ID, cur.Version)
	}
	s.renderUpdatePage(w, r, http.StatusOK, updateNotice{status: UpdateCancelled})
}

// UpdateHostRefused is what the admin reads when the computer refused the
// update agent (the host's own reason is logged).
func UpdateHostRefused(host string) string {
	return host + " could not start the update agent. Nothing is running: choose another computer, or run the update yourself."
}

// updateOnHost starts the update agent on host, as cli, holding the lock: the
// reservation (the chief_dispatches audit row, the caps, the host_dispatches
// row), then the spawn, as every host start (spawnReserved).
func (s *Server) updateOnHost(w http.ResponseWriter, r *http.Request, host, cli, latest, base string) {
	ctx := r.Context()
	owner := requestOwner(ctx)
	st := s.hostDispatches()
	v, ok := s.hostView(ctx, host)
	if owner <= 0 || st == nil || !ok || !slices.Contains(mirror.StandingRuntimes(mirror.SpawnKindUpdate), cli) || updateHostRefusal(v, cli) != "" {
		problem := UpdateBadHost
		if ok && updateHostRefusal(v, mirror.SpawnRuntimeClaude) == "" {
			problem = UpdateBadRunsAs
		}
		s.renderUpdatePage(w, r, http.StatusConflict, updateNotice{problem: problem})
		return
	}
	now := s.now()
	run, refusal := s.beginUpdate(ctx, updatelock.Run{Via: updatelock.ViaHost, Host: host, Version: latest, From: s.version(),
		StartedAt: now, Until: now.Add(updateUnconfirmed)})
	if refusal != "" {
		s.renderUpdatePage(w, r, http.StatusConflict, updateNotice{problem: refusal})
		return
	}
	t := hostTarget{Host: host, Runtime: cli}
	prompt := updateSpawnPrompt(host, cli, s.deployMode, s.version(), latest, base, s.hostSkipsPermissions(ctx, host))
	object, err := plugins.NewDispatchObject()
	if err != nil {
		s.endUpdate(ctx, run.ID, "not started")
		s.renderUpdatePage(w, r, http.StatusInternalServerError, updateNotice{problem: UpdateStartFailed})
		return
	}
	detail := map[string]any{"kind": "host", "target": t.String(), "purpose": "update", "from_version": s.version(), "to_version": latest,
		"deploy": s.deployMode, "repo": "", "update_run": run.ID}
	row := plugins.HostDispatchNew{Host: host, Runtime: cli}
	var hd plugins.HostDispatch
	err = s.withRoom(ctx, owner, func() (*plugins.ChiefBudget, error) {
		res, got, err := st.ReserveHostDispatch(ctx, object, detail, nil, row)
		hd = got
		return res.Budget, err
	})
	if err != nil {
		s.endUpdate(ctx, run.ID, "not started")
		if errors.Is(err, plugins.ErrChiefLiveCap) || errors.Is(err, plugins.ErrChiefDailyCap) {
			s.renderUpdatePage(w, r, http.StatusConflict, updateNotice{problem: "You have started as many agents as allowed for now. Nothing was started: " +
				"close one, or wait, then try again."})
			return
		}
		s.logger.Printf("update: owner %d: reserve the update on %s: %v", owner, host, err)
		s.renderUpdatePage(w, r, http.StatusInternalServerError, updateNotice{problem: UpdateStartFailed})
		return
	}
	// The run is now this dispatch's: it holds the lock while the dispatch
	// runs, and lets go when it ends (updateRunLive).
	p, _ := authz.From(ctx)
	if err := s.updateLocks().Confirm(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, run.ID, hd.ID, now.Add(updateUnconfirmed)); err != nil {
		s.logger.Printf("update: record run %d's host dispatch %d: %v", run.ID, hd.ID, err)
	}
	req := mirror.AgentSpawnReq{Runtime: cli, Prompt: prompt, Name: "update muster to " + latest, Scratch: true}
	out := s.spawnReserved(ctx, owner, t, hd, req, object, 0)
	var got struct {
		Error  string `json:"error"`
		Window string `json:"window"`
	}
	_ = json.Unmarshal([]byte(out), &got)
	if got.Error != "" {
		s.endUpdate(ctx, run.ID, "refused by the host")
		s.logger.Printf("update: owner %d: %s refused the update agent: %s", owner, host, got.Error)
		s.renderUpdatePage(w, r, http.StatusBadGateway, updateNotice{problem: UpdateHostRefused(host)})
		return
	}
	s.logger.Printf("update: owner %d: started the update to %s on %s (host dispatch %d, run %d)", owner, latest, host, hd.ID, run.ID)
	n := updateNotice{status: "Started on " + host + ": " + hostRuntimeName(cli) + " is updating muster to " + latest + " and will report back in its window."}
	if got.Window != "" {
		n.href, n.hrefText = ui.MirrorRef{Host: host, Session: mirror.AgentSpawnSession, Window: got.Window}.ViewPath(), "Open it"
	} else {
		n.status = host + " has not answered yet: " + hostRuntimeName(cli) + " may be starting there. If nothing starts within a few minutes, you can start the update again."
	}
	s.renderUpdatePage(w, r, http.StatusOK, n)
}

// updateByChief asks the admin's chief to start the update, holding the
// lock, recorded in the audit log.
func (s *Server) updateByChief(w http.ResponseWriter, r *http.Request, latest, base string) {
	ctx := r.Context()
	owner := requestOwner(ctx)
	chief, ok := s.updateChief(ctx)
	if !ok || owner <= 0 {
		s.renderUpdatePage(w, r, http.StatusConflict, updateNotice{problem: UpdateNoAgent})
		return
	}
	now := s.now()
	run, refusal := s.beginUpdate(ctx, updatelock.Run{Via: updatelock.ViaChief, Version: latest, From: s.version(), StartedAt: now, Until: now.Add(updateChiefHold)})
	if refusal != "" {
		s.renderUpdatePage(w, r, http.StatusConflict, updateNotice{problem: refusal})
		return
	}
	text := updateChiefTurn(s.deployMode, s.version(), latest, base)
	sent := false
	if chief.Provisioned() {
		sess, err := s.primarySession(ctx, chief)
		if err == nil {
			// Once per run: the lock run is the once, so the mark always takes.
			sent = s.startChiefTurnOnce(ctx, chief, sess, chiefTurnOnce{by: "muster-update/" + strconv.FormatInt(run.ID, 10), owner: owner, what: "update: chief turn",
				trigger: chiefusage.TriggerOther,
				mark:    func(context.Context) (bool, error) { return true, nil },
				unmark:  func(context.Context) error { return nil },
			}, text)
		}
	} else if err := s.hostChiefTurn(ctx, chief, text); err != nil {
		s.logger.Printf("update: owner %d: the chief's turn: %v", owner, err)
	} else {
		sent = true
	}
	if !sent {
		s.endUpdate(ctx, run.ID, "not sent")
		s.renderUpdatePage(w, r, http.StatusConflict, updateNotice{problem: UpdateChiefBusy})
		return
	}
	if au, ok := s.ext.Users.(personalAuditor); ok {
		p, _ := authz.From(ctx)
		if err := au.Audit(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, updateAuditAction, "agent:"+chief.Name,
			map[string]any{"via": "chief", "from_version": s.version(), "to_version": latest, "deploy": s.deployMode}); err != nil {
			s.logger.Printf("ERROR audit: %s by user %d: %v", updateAuditAction, p.UserID, err)
		}
	} else {
		s.logger.Printf("ERROR audit: %s by user %d: no audit store, not recorded", updateAuditAction, owner)
	}
	s.logger.Printf("update: owner %d: asked chief %d to update muster to %s", owner, chief.ID, latest)
	s.renderUpdatePage(w, r, http.StatusOK, updateNotice{status: UpdateChiefSent})
}

// updateAuditAction is the audit_log action of an update put to the chief
// (a host start's row is the reservation's own, chief.dispatch).
const updateAuditAction = "muster.update"
