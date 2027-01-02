package api

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// askPageSubmitFixture is where the ask page's submit listeners are written for
// e2e/ask-page-stepup.test.mjs, which runs them together, as the browser does,
// on a fake document.
const askPageSubmitFixture = "ask-page-submit-scripts.json"

// inlineScript is one inline <script> body of a rendered page.
var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// askPageSubmitScripts is every script of the ask page — drawn for a chief's
// approval card on a STALE sign-in, so its answer form is data-step-up-form
// and the page carries the confirm dialog — that listens on the document for
// a form's submit, in the page's order: its inline scripts, then the shell's
// answer gate (ui.AskSendGateJS, a static file every page loads). The step-up
// dialog's own script (window.musterStepUp) is not one — its submit listener
// is on the dialog's own form — and the node test stands in for it.
func askPageSubmitScripts(t *testing.T) []string {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Attention: pageAsks{}, ChiefDispatch: approvalHolds{}, Users: stubUsers{}})
	stale := passwordCookie(s, time.Now().Add(-stepup.Window()-time.Minute))
	page := do(s.Handler(), http.MethodGet, askPagePath(41), nil, stale, asNavigation)
	if page.Code != http.StatusOK {
		t.Fatalf("the ask page: %d", page.Code)
	}
	body := page.Body.String()
	if !strings.Contains(body, `id="ask-answer"`) || !strings.Contains(body, `data-step-up-form`) {
		t.Fatalf("CONTROL: the ask page draws no step-up answer form #ask-answer")
	}
	var out []string
	for _, m := range inlineScript.FindAllStringSubmatch(body, -1) {
		if strings.Contains(m[1], "document.addEventListener('submit'") {
			out = append(out, m[1])
		}
	}
	return append(out, ui.AskSendGateJS)
}

// TestTheAskPageSubmitScriptsFixtureIsCurrent keeps the node test's fixture
// the scripts the ask page really draws. It is a freshness guard; the
// behaviour (a stale answer asks "Confirm it's you" and never posts or
// navigates under it) is the node test's.
func TestTheAskPageSubmitScriptsFixtureIsCurrent(t *testing.T) {
	scripts := askPageSubmitScripts(t)
	// CONTROL: both listeners whose race this fixture exists for are in it.
	var hasPage, hasStepUp bool
	for _, sc := range scripts {
		hasPage = hasPage || strings.Contains(sc, "f.id !== 'ask-answer'")
		hasStepUp = hasStepUp || strings.Contains(sc, "window.musterStepUpForms")
	}
	if !hasPage || !hasStepUp {
		t.Fatalf("CONTROL: the ask page's answer script (%v) or the step-up form script (%v) is missing", hasPage, hasStepUp)
	}
	got, err := json.MarshalIndent(scripts, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("..", "..", "e2e", "testdata", askPageSubmitFixture)
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != string(got) {
		t.Errorf("%s is not the ask page's current submit scripts (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/api -run TestTheAskPageSubmitScriptsFixtureIsCurrent", path, err)
	}
}
