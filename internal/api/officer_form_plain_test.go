package api

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
)

// officerFormFixture draws the officer form (edit or the wizard) on a server
// where pods run, one machine is ready and one is not.
func officerFormFixture(t *testing.T, edit bool, errs fieldErrs) string {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	var opts runtimeOptions
	opts.Pod.Available = true
	opts.Auto.Runtime = officers.RuntimePod
	opts.Hosts = []hostOption{
		{Host: "ready-box", Online: true, Qualifies: true},
		{Host: "slow-box", Online: true, Reason: "claude is not found on PATH"},
	}
	fp := formPage{sc: officerScope{Owner: 1, Manage: true}, edit: edit, id: "ledger:main", opts: opts, errs: errs,
		f: formValues{Name: "Ledger", Charter: "Summarise the queue.", Runtime: officers.RuntimeHost, Host: "ready-box", Repo: "example-org/example-repo"}}
	r := httptest.NewRequest(http.MethodGet, "/officers/ledger:main/edit", nil).WithContext(asRole(authz.RoleAdmin))
	rec := httptest.NewRecorder()
	s.renderOfficerForm(rec, r, http.StatusOK, fp)
	return rec.Body.String()
}

var officerAdvancedRe = regexp.MustCompile(`(?s)<details class="[^"]*" id="officer-advanced"( open)?><summary class="[^"]*min-h-\[44px\][^"]*">Advanced</summary>.*?</details>`)

// TestTheOfficerEditFormFoldsTheTechnicalUnderAdvanced (UI audit B4): the
// edit form's top layer says where it runs in plain words — "On muster's
// servers", never a pod or Kubernetes — and its id, repository, connectors
// and public repositories fold under one closed Advanced (open when one of
// them needs another look). The wizard keeps them in their steps. Red
// before: the id line, "In a pod", "the Kubernetes agent plane" and the three
// fields were all in the top layer.
func TestTheOfficerEditFormFoldsTheTechnicalUnderAdvanced(t *testing.T) {
	edit := officerFormFixture(t, true, nil)
	m := officerAdvancedRe.FindStringSubmatch(edit)
	if m == nil {
		t.Fatalf("the edit form has no Advanced:\n%s", edit)
	}
	if m[1] != "" {
		t.Error("Advanced is open with nothing to look at")
	}
	top := strings.Replace(edit, m[0], "", 1)
	for _, inside := range []string{`id="officer-repo"`, `id="officer-connectors"`, `id="officer-read-repos"`, `<code>ledger:main</code>`} {
		if !strings.Contains(m[0], inside) || strings.Contains(top, inside) {
			t.Errorf("%s is not (only) under Advanced", inside)
		}
	}
	for _, gone := range []string{"In a pod", "locked-down pod", "Kubernetes", "the first by id", "pods only", "owner/name of a repository"} {
		if strings.Contains(edit, gone) {
			t.Errorf("the edit form still says %q", gone)
		}
	}
	for _, want := range []string{`data-label="On muster's servers">`, `>On muster's servers</span>`,
		`id="runtime-auto-now">Right now: on muster&#39;s own servers. On muster's own servers when it can, else one of your machines that is ready.</span>`} {
		if !strings.Contains(edit, want) {
			t.Errorf("the edit form lacks %s", want)
		}
	}
	// A field under it that needs another look opens it.
	if m := officerAdvancedRe.FindStringSubmatch(officerFormFixture(t, true, fieldErrs{"repo": "That is not a repository."})); m == nil || m[1] != " open" {
		t.Errorf("Advanced stays closed over a refused repository: %v", m)
	}
	// The wizard: no Advanced, the repository in its step.
	wiz := officerFormFixture(t, false, nil)
	if officerAdvancedRe.MatchString(wiz) || !regexp.MustCompile(`(?s)id="step-3".*id="officer-repo".*id="step-4"`).MatchString(wiz) {
		t.Errorf("the wizard folds its fields, or lost its repository step:\n%s", wiz)
	}
}

// TestAMachineIsPickedByItsName (UI audit B20): each machine option is its
// name ("(not ready)" when it cannot take an officer), never "— not ready:"
// and the host's own reason, which cut the option off; why it is not ready is
// under the picker in plain words, the exact reason behind its ⓘ. Red
// before: "slow-box — not ready: claude is not found on PATH" was the option.
func TestAMachineIsPickedByItsName(t *testing.T) {
	edit := officerFormFixture(t, true, nil)
	for _, want := range []string{
		`data-qualifies="true">ready-box</option>`,
		`data-qualifies="false">slow-box (not ready)</option>`,
		`id="officer-host-not-ready">Not ready: slow-box can&#39;t find Claude Code.</p>`,
		`slow-box — not ready: claude is not found on PATH`,
	} {
		if !strings.Contains(edit, want) {
			t.Errorf("the machine picker lacks %s", want)
		}
	}
	if regexp.MustCompile(`<option [^>]*>[^<]*(— ready|not ready:)[^<]*</option>`).MatchString(edit) {
		t.Error("an option still carries a readiness phrase")
	}
}

// TestTheEditFormEndsWithCancel (UI audit B21): the long edit form ends with
// Save and, beside it, a quiet Cancel back to the officer; the wizard (its
// own Back) draws none. Red before: no Cancel.
func TestTheEditFormEndsWithCancel(t *testing.T) {
	if !regexp.MustCompile(`id="officer-submit">Save</button><a href="/officers/ledger:main" class="` + regexp.QuoteMeta(adminQuiet) + ` inline-flex items-center" id="officer-cancel">Cancel</a></div></form>`).MatchString(officerFormFixture(t, true, nil)) {
		t.Error("the edit form does not end with Save and Cancel")
	}
	if strings.Contains(officerFormFixture(t, false, nil), `id="officer-cancel"`) {
		t.Error("the wizard draws a Cancel")
	}
}
