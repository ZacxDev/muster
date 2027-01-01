package api

import (
	"context"
	"errors"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/usageping"
)

// THE VERSION AND UPDATING, SERVER HALF (updates.go), without a database:
// who sees what, who may start an update, the fresh sign-in, and what the
// page offers when no agent can do it. The start through a real reservation
// is updates_pg_test.go's.

// updateLedgerStub has the host-dispatch half of the ledger's type: the
// page reads only that it exists, and a reservation that reaches it (a
// guard mutated away) is refused, never a panic — so the guard's own
// assertion is what goes red.
type updateLedgerStub struct {
	plugins.DispatchStore
	hostDispatchStore
}

func (updateLedgerStub) ReserveHostDispatch(context.Context, string, map[string]any, func() error, plugins.HostDispatchNew) (plugins.ChiefDispatch, plugins.HostDispatch, error) {
	return plugins.ChiefDispatch{}, plugins.HostDispatch{}, errors.New("updateLedgerStub: no reservations here")
}

// fixedLatest is an update check that found one release.
type fixedLatest string

func (f fixedLatest) Latest() string { return string(f) }

// CheckedAt is a check that has just run.
func (f fixedLatest) CheckedAt() time.Time { return time.Now() }

// updateHost is a host that can start an update agent: spawnable, current
// readiness, Claude found and logged in.
func updateHost(name, build string) mirror.HostView {
	v := spawnableHost(name, true)
	v.Build = build
	v.SpawnReady = &mirror.SpawnReadiness{Scratch: true, Chief: true, Update: true, Repos: []string{}, Claude: mirror.ClaudeFound, Login: mirror.LoginYes}
	return v
}

// updateServer is a password-mode server running 0.413.0 whose update check
// found latest ("" for no check), deployed in mode, with m as its mirror (nil
// for none); the request picks its user (testMemberHeader: "2" is a member).
// The cookie is a sign-in from now (fresh).
func updateServer(t *testing.T, latest, mode string, m Mirror) (*Server, http.Handler, *http.Cookie) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	ext := Extensions{Notes: &pwaNotes{}}
	if m != nil {
		// A host start's ledger (never called here: a start through it is
		// updates_pg_test.go's), so the page offers the computers that can.
		ext.Mirror, ext.ChiefDispatch = m, updateLedgerStub{}
	}
	s.UseExtensions(ext)
	s.buildVersion = "0.413.0"
	if latest != "" {
		s.UseUpdates(fixedLatest(latest))
	}
	s.UseDeployMode(mode)
	s.sessionUserOverride = func(r *http.Request) int64 {
		if v := r.Header.Get(testMemberHeader); v != "" {
			uid, _ := strconv.ParseInt(v, 10, 64)
			return uid
		}
		return authz.OperatorUserID
	}
	h := s.Handler()
	return s, h, loginCookie(t, h)
}

func withCookie(c *http.Cookie) reqOpt { return func(r *http.Request) { r.AddCookie(c) } }

func asMember(r *http.Request) { r.Header.Set(testMemberHeader, "2") }

// asDocument marks a request as a browser's page navigation.
func asDocument(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "document") }

// preUpdateHost is a host whose muster-mirror reports its readiness — it
// starts the chief and officers in a scratch directory — but predates update
// agents (SpawnReady.Update false): spawnable in every other way.
func preUpdateHost(name string) mirror.HostView {
	v := updateHost(name, "0.412.0")
	v.SpawnReady.Update = false
	return v
}

// readyMirror is a mirror whose owner (the operator) has one computer that
// can start an update agent and one that cannot (an older muster-mirror).
func readyMirror() *spawnMirror {
	return &spawnMirror{fakeMirror: &fakeMirror{online: true, interactive: true}, owner: authz.OperatorUserID,
		hosts: []mirror.HostView{updateHost("host-bravo", "0.413.0"), preUpdateHost("host-oldmirror")}}
}

// TestTheVersionAndAnUpdateReachEverySidebarAndTheActionAnAdmins: a member's
// page and an admin's both carry the version and how far behind it is
// in More; only the admin's carries "Update with an agent". With no update
// check wired, the version is still there and nothing says a newer one is
// out.
func TestTheVersionAndAnUpdateReachEverySidebarAndTheActionAnAdmins(t *testing.T) {
	_, h, c := updateServer(t, "0.414.0", usageping.DeployCompose, nil)
	for _, who := range []struct {
		name   string
		opts   []reqOpt
		action bool
	}{{"member", []reqOpt{withCookie(c), asMember}, false}, {"admin", []reqOpt{withCookie(c)}, true}} {
		w := do(h, http.MethodGet, accountPath, nil, who.opts...)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: GET %s: %d", who.name, accountPath, w.Code)
		}
		body := w.Body.String()
		if !strings.Contains(body, `data-nav-version="0.413.0"`) || !strings.Contains(body, ">1 version behind</p>") {
			t.Errorf("%s: the sidebar lacks the version or the update line", who.name)
		}
		if got := strings.Contains(body, `id="sidebar-version-action"`); got != who.action {
			t.Errorf("%s: the action drawn %v, want %v", who.name, got, who.action)
		}
	}
	_, h, c = updateServer(t, "", usageping.DeployCompose, nil)
	body := do(h, http.MethodGet, accountPath, nil, withCookie(c)).Body.String()
	if !strings.Contains(body, `data-nav-version="0.413.0"`) || strings.Contains(body, "data-update-available") {
		t.Errorf("no update check: want the version and no update line")
	}
	// Equal and older releases are not newer.
	for _, l := range []string{"0.413.0", "0.412.9"} {
		_, h, c = updateServer(t, l, usageping.DeployCompose, nil)
		if strings.Contains(do(h, http.MethodGet, accountPath, nil, withCookie(c)).Body.String(), "data-update-available") {
			t.Errorf("latest %s on 0.413.0: an update was announced", l)
		}
	}
}

// TestTheUpdatePageAndItsStartAreAnAdminsOnly: a member is refused the page
// and the start (403, the admin-only refusal) and nothing is started, though
// a computer could; the admin gets the page with the start form.
func TestTheUpdatePageAndItsStartAreAnAdminsOnly(t *testing.T) {
	m := readyMirror()
	_, h, c := updateServer(t, "0.414.0", usageping.DeployCompose, m)
	if w := do(h, http.MethodGet, ui.UpdatePagePath, nil, withCookie(c), asMember, asDocument); w.Code != http.StatusForbidden {
		t.Errorf("a member's GET: %d, want 403", w.Code)
	}
	w := do(h, http.MethodPost, ui.UpdatePagePath, url.Values{"via": {"host"}, "host": {"host-bravo"}}, withCookie(c), asMember)
	if w.Code != http.StatusForbidden || !says(w.Body.String(), AdminOnlyRefusal) {
		t.Errorf("a member's start: %d %s, want 403 %q", w.Code, w.Body, AdminOnlyRefusal)
	}
	if n := len(m.spawnCalls()); n != 0 {
		t.Fatalf("a member's start reached a host: %d spawns", n)
	}
	w = do(h, http.MethodGet, ui.UpdatePagePath, nil, withCookie(c))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="update-form"`) {
		t.Fatalf("the admin's page: %d, no start form:\n%s", w.Code, w.Body)
	}
}

// TestStartingAnUpdateNeedsAFreshSignIn: an admin on a stale sign-in, or one
// another device approved, is refused with the step-up header and the
// page's own sentence, and nothing reaches a host; the page's form is drawn
// data-step-up-form with the dialog, so the admin confirms first.
func TestStartingAnUpdateNeedsAFreshSignIn(t *testing.T) {
	for _, who := range []string{"stale", "delegated"} {
		m := readyMirror()
		s, h, _ := updateServer(t, "0.414.0", usageping.DeployCompose, m)
		cookie := passwordCookie(s, time.Now().Add(-stepup.Window()-time.Minute))
		if who == "delegated" {
			cookie = delegatedCookie(s)
		}
		w := do(h, http.MethodPost, ui.UpdatePagePath, url.Values{"via": {"host"}, "host": {"host-bravo"}}, cookie)
		if w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") == "" || !says(w.Body.String(), UpdateStepUp) {
			t.Fatalf("%s: %d (X-Muster-Step-Up %q); want 403 with the header and %q:\n%s", who, w.Code, w.Header().Get("X-Muster-Step-Up"), UpdateStepUp, w.Body)
		}
		if n := len(m.spawnCalls()); n != 0 {
			t.Fatalf("%s: a stale start reached a host: %d spawns", who, n)
		}
	}
	_, h, c := updateServer(t, "0.414.0", usageping.DeployCompose, readyMirror())
	page := do(h, http.MethodGet, ui.UpdatePagePath, nil, withCookie(c)).Body.String()
	if !strings.Contains(page, `id="update-form" data-step-up-form data-step-up-why="`+html.EscapeString(UpdateStepUpWhy())+`"`) {
		t.Errorf("the start form is not drawn data-step-up-form with its sentence")
	}
	if !strings.Contains(page, "musterStepUp") {
		t.Errorf("the page draws no confirm dialog")
	}
}

// TestTheUpdatePageOffersOnlyTheComputersThatCanStartIt: the computer that
// can is in the picker (preselected, the only one); the one whose
// muster-mirror predates update agents is listed as not offered, with why.
func TestTheUpdatePageOffersOnlyTheComputersThatCanStartIt(t *testing.T) {
	_, h, c := updateServer(t, "0.414.0", usageping.DeployCompose, readyMirror())
	page := do(h, http.MethodGet, ui.UpdatePagePath, nil, withCookie(c)).Body.String()
	if !strings.Contains(page, `<option value="host-bravo" selected>`) {
		t.Errorf("host-bravo is not offered, preselected:\n%s", page)
	}
	if strings.Contains(page, `<option value="host-oldmirror"`) || !strings.Contains(page, "host-oldmirror: its muster-mirror predates update agents") {
		t.Errorf("the older muster-mirror is offered, or not listed with why:\n%s", page)
	}
}

// TestWithNoAgentTheUpdatePageGivesTheCommands: no computer can start an
// agent and there is no chief: the page says so, and the commands — the
// release's installer, the health check, the doctor — are open, with Copy
// carrying exactly them. A start by the chief is refused.
func TestWithNoAgentTheUpdatePageGivesTheCommands(t *testing.T) {
	_, h, c := updateServer(t, "0.414.0", usageping.DeployCompose, nil)
	page := do(h, http.MethodGet, ui.UpdatePagePath, nil, withCookie(c)).Body.String()
	if !strings.Contains(page, UpdateNoAgent) || strings.Contains(page, `id="update-form"`) {
		t.Errorf("no agent: want %q and no form:\n%s", UpdateNoAgent, page)
	}
	if !strings.Contains(page, `id="update-commands" open`) {
		t.Errorf("no agent: the commands are not open")
	}
	want := "curl -fsSL https://github.com/ZacxDev/muster/releases/download/v0.414.0/install.sh | sh"
	if !strings.Contains(page, html.EscapeString(want)) || !strings.Contains(page, "muster doctor") || !strings.Contains(page, "/health") {
		t.Errorf("the commands lack the installer, the health check or the doctor:\n%s", page)
	}
	if !strings.Contains(page, `id="update-copy"`) || !strings.Contains(page, `data-copy-text="`+html.EscapeString(updateCommands(usageping.DeployCompose, "0.414.0", "http://example.com"))+`"`) {
		t.Errorf("Copy does not carry the commands")
	}
	w := do(h, http.MethodPost, ui.UpdatePagePath, url.Values{"via": {"chief"}}, withCookie(c))
	if w.Code != http.StatusConflict || !says(w.Body.String(), UpdateNoAgent) {
		t.Errorf("a chief start with no chief: %d, want 409 %q", w.Code, UpdateNoAgent)
	}
}

// TestAnUnknownDeployModeGetsOnlyTheCommands: a binary install (a source
// checkout, a package, an archive) is offered no agent, even with a computer
// that could start one, and its start is refused before anything is sent.
func TestAnUnknownDeployModeGetsOnlyTheCommands(t *testing.T) {
	m := readyMirror()
	_, h, c := updateServer(t, "0.414.0", usageping.DeployBinary, m)
	page := do(h, http.MethodGet, ui.UpdatePagePath, nil, withCookie(c)).Body.String()
	if !strings.Contains(page, UpdateUnknownMode) || strings.Contains(page, `id="update-form"`) || !strings.Contains(page, `id="update-commands" open`) {
		t.Errorf("binary: want %q, no form, the commands open:\n%s", UpdateUnknownMode, page)
	}
	w := do(h, http.MethodPost, ui.UpdatePagePath, url.Values{"via": {"host"}, "host": {"host-bravo"}}, withCookie(c))
	if w.Code != http.StatusConflict || !says(w.Body.String(), UpdateUnknownMode) || len(m.spawnCalls()) != 0 {
		t.Errorf("binary start: %d (spawns %d), want 409 %q and none", w.Code, len(m.spawnCalls()), UpdateUnknownMode)
	}
}

// TestNothingNewerRefusesTheStart: with no newer release known the start is
// refused, whatever the form says.
func TestNothingNewerRefusesTheStart(t *testing.T) {
	m := readyMirror()
	_, h, c := updateServer(t, "0.413.0", usageping.DeployCompose, m)
	w := do(h, http.MethodPost, ui.UpdatePagePath, url.Values{"via": {"host"}, "host": {"host-bravo"}}, withCookie(c))
	if w.Code != http.StatusConflict || !says(w.Body.String(), UpdateUpToDate) || len(m.spawnCalls()) != 0 {
		t.Errorf("up to date: %d (spawns %d), want 409 %q", w.Code, len(m.spawnCalls()), UpdateUpToDate)
	}
}

// TestTheCommandsFollowTheDeployMode: Compose re-runs the release's
// installer (and joins other computers again); Kubernetes upgrades the
// chart of that release with its image tag; anything else names no command
// of muster's own guessing.
func TestTheCommandsFollowTheDeployMode(t *testing.T) {
	base := "https://muster.example.test"
	compose := updateCommands(usageping.DeployCompose, "0.414.0", base)
	for _, want := range []string{"curl -fsSL https://github.com/ZacxDev/muster/releases/download/v0.414.0/install.sh | sh",
		"MUSTER_JOIN_URL=" + base + " sh", "curl -fsS " + base + "/health", "muster doctor"} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose: no %q in:\n%s", want, compose)
		}
	}
	k := updateCommands(usageping.DeployKubernetes, "0.414.0", base)
	for _, want := range []string{
		"helm upgrade <release> https://github.com/ZacxDev/muster/releases/download/v0.414.0/muster-0.414.0.tgz -n <namespace> --reset-then-reuse-values --set image.tag=0.414.0 --set image.digest=\n",
		"-f <your values file> --set image.tag=0.414.0 --set image.digest=", "Helm 3.14 or later", "muster doctor --api-url " + base} {
		if !strings.Contains(k, want) {
			t.Errorf("kubernetes: no %q in:\n%s", want, k)
		}
	}
	// 🔴 never --reuse-values: it takes the OLD chart's defaults, so a key a
	// later chart adds is missing.
	if strings.Contains(strings.ReplaceAll(k, "--reset-then-reuse-values", ""), "--reuse-values") {
		t.Errorf("kubernetes: the commands use --reuse-values:\n%s", k)
	}
	if other := updateCommands(usageping.DeployBinary, "0.414.0", base); strings.Contains(other, "install.sh") || strings.Contains(other, "helm") {
		t.Errorf("binary: a command of another mode:\n%s", other)
	}
}

// TestTheUpdateAgentsPromptIsAnUpdateKind: the host reads it as the update
// kind (its scratch spawn), it fits a spawn prompt, and it carries the
// steps: stop where muster does not run, the release's installer, the
// checks, the report. Each mode's steps are its own.
func TestTheUpdateAgentsPromptIsAnUpdateKind(t *testing.T) {
	p := updateSpawnPrompt("host-bravo", "claude", usageping.DeployCompose, "0.413.0", "0.414.0", "https://muster.example.test", false)
	if k, ok := mirror.SpawnKindOf(p); !ok || k != mirror.SpawnKindUpdate {
		t.Fatalf("the prompt's kind is %q (%v), want %q", k, ok, mirror.SpawnKindUpdate)
	}
	if strings.Contains(p, "[fence-marker]") {
		t.Fatalf("a step spells the fence's marker, so the fence rewrote it:\n%s", p)
	}
	if len(p) > mirror.MaxSpawnPrompt {
		t.Fatalf("the prompt is %d bytes, over %d", len(p), mirror.MaxSpawnPrompt)
	}
	for _, want := range []string{"STOP: do not install muster here", "releases/download/v0.414.0/install.sh", "https://muster.example.test/health",
		// The installer restarts muster-mirror: the window's tmux server must
		// be outside its service, and the installer runs detached, its log
		// followed and /health polled.
		"grep -q muster-mirror.service /proc/$(tmux display -p '#{pid}')/cgroup", "STOP before installing",
		"nohup sh -c 'curl -fsSL https://github.com/ZacxDev/muster/releases/download/v0.414.0/install.sh | sh' > ~/muster-upgrade.log 2>&1 &",
		"`muster doctor` passes", "muster-mirror", "Report back", "releases/tag/v0.414.0"} {
		if !strings.Contains(p, want) {
			t.Errorf("compose prompt: no %q", want)
		}
	}
	k := updateSpawnPrompt("host-bravo", "claude", usageping.DeployKubernetes, "0.413.0", "0.414.0", "https://muster.example.test", false)
	for _, want := range []string{"muster-0.414.0.tgz -n <namespace> --reset-then-reuse-values --set image.tag=0.414.0 --set image.digest=",
		"`helm version`", "do NOT use --reuse-values", "-f <values file> --set image.tag=0.414.0 --set image.digest="} {
		if !strings.Contains(k, want) {
			t.Errorf("kubernetes prompt: no %q:\n%s", want, k)
		}
	}
	if strings.Contains(k, "/install.sh") && strings.Contains(k, "DETACHED") {
		t.Errorf("kubernetes prompt carries the Compose installer step:\n%s", k)
	}
	if updateSteps(usageping.DeployBinary, "0.413.0", "0.414.0", "x") != nil {
		t.Error("binary: the agent has steps, but muster cannot tell how it was installed")
	}
}

// TestOlderMirrorsAreTheConnectedOnesBehindTheServer: a connected host that
// names an older release, or none at all (a muster-mirror from before the
// field), is older; the same, a newer one, a dev build, and any offline host
// are not. A server that is not a release counts none.
func TestOlderMirrorsAreTheConnectedOnesBehindTheServer(t *testing.T) {
	off := updateHost("host-gone", "0.400.0")
	off.Online = false
	m := &spawnMirror{fakeMirror: &fakeMirror{}, owner: authz.OperatorUserID, hosts: []mirror.HostView{
		updateHost("host-a", "0.412.0"), updateHost("host-b", ""), updateHost("host-c", "0.413.0"), updateHost("host-d", "0.414.0"),
		updateHost("host-e", "dev"), updateHost("host-f", "0.9.0"), off}}
	s, _, _ := updateServer(t, "", usageping.DeployCompose, m)
	ctx := authz.WithPrincipal(t.Context(), authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin, Via: authz.ViaSession})
	var got []string
	for _, v := range s.olderMirrors(ctx) {
		got = append(got, v.Host)
	}
	if strings.Join(got, ",") != "host-a,host-b,host-f" {
		t.Errorf("older mirrors %v, want host-a, host-b, host-f", got)
	}
	s.buildVersion = "dev"
	if n := len(s.olderMirrors(ctx)); n != 0 {
		t.Errorf("a dev server counts %d older mirrors, want 0", n)
	}
}

// datedLatest is an update check that found one release at a time.
type datedLatest struct {
	latest string
	at     time.Time
}

func (d datedLatest) Latest() string       { return d.latest }
func (d datedLatest) CheckedAt() time.Time { return d.at }

// TestUpToDateNeedsACheckThatSaidSo: "Up to date" only when a check answered,
// lately, with nothing newer: not with the check off, before its first answer,
// a day after its last, for a build that is no release, or beside a newer one.
func TestUpToDateNeedsACheckThatSaidSo(t *testing.T) {
	now := time.Date(2031, 3, 2, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, version string
		check         UpdateSource
		want          bool
	}{
		{"the newest", "0.413.0", datedLatest{"0.413.0", now.Add(-23 * time.Hour)}, true},
		{"check off", "0.413.0", nil, false},
		{"no answer yet", "0.413.0", datedLatest{}, false},
		{"a day-old answer", "0.413.0", datedLatest{"0.413.0", now.Add(-24 * time.Hour)}, false},
		{"dev build", "dev", datedLatest{"0.413.0", now}, false},
		{"a newer one", "0.413.0", datedLatest{"0.414.0", now}, false},
	} {
		s, _, _ := updateServer(t, "", usageping.DeployCompose, nil)
		s.now = func() time.Time { return now }
		s.buildVersion = c.version
		if c.check != nil {
			s.UseUpdates(c.check)
		}
		var f ui.Features
		s.updateFeatures(context.Background(), &f)
		if f.UpToDate != c.want {
			t.Errorf("%s: UpToDate = %v, want %v", c.name, f.UpToDate, c.want)
		}
	}
}
