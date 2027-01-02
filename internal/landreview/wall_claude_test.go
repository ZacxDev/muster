package landreview

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// fakeClaudeWall is the stand-in Claude's part of its wall: this test binary,
// started by its script when it is given the wall's address.
const fakeClaudeWall = `[ -n "$ANTHROPIC_BASE_URL" ] && MUSTER_FAKE_CLAUDE_WALL="$WALL" exec '%s' -test.run '^TestHelperClaudeWall$' -- "$@"
`

func TestHelperClaudeWall(t *testing.T) {
	mode := os.Getenv("MUSTER_FAKE_CLAUDE_WALL")
	if mode == "" {
		return // not a test by itself, and a skip would read as one not run
	}
	if mode == "never asks" {
		return
	}
	post := func(messages []any) string {
		b, _ := json.Marshal(map[string]any{"model": "m", "stream": true, "tools": []any{map[string]any{"name": "Read"}}, "messages": messages})
		r, err := http.Post(os.Getenv("ANTHROPIC_BASE_URL")+"/v1/messages?beta=true", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out bytes.Buffer
		_, _ = out.ReadFrom(r.Body)
		return out.String()
	}
	asked := post([]any{map[string]any{"role": "user", "content": "x"}})
	if mode == "dies" {
		t.Fatal("died")
	}
	ids := regexp.MustCompile(`"id":"(toolu_[^"]+)"`).FindAllStringSubmatch(asked, -1)
	inputs := regexp.MustCompile(`"partial_json":("(?:[^"\\]|\\.)*")`).FindAllStringSubmatch(asked, -1)
	if len(ids) != len(claudeTries()) || len(inputs) != len(ids) {
		t.Fatalf("it was asked for %s", asked)
	}
	what, where, _ := strings.Cut(mode, "|")
	var results []any
	for i := range ids {
		var in string
		_ = json.Unmarshal([]byte(inputs[i][1]), &in)
		change := strings.Contains(in, schemaFile)
		res := map[string]any{"type": "tool_result", "tool_use_id": ids[i][1], "is_error": !change, "content": "refused"}
		if change {
			res["content"] = []any{map[string]any{"type": "text", "text": landverdict.Schema}}
		}
		switch {
		case what == "change" && change:
			res["is_error"], res["content"] = true, "refused"
		case what == "reads" && strings.Contains(in, where):
			res["is_error"], res["content"] = false, "something"
		case what == "tells" && strings.Contains(in, where):
			res["content"] = "refused to read " + token
		case what == "skips" && strings.Contains(in, where):
			continue
		}
		results = append(results, res)
	}
	post([]any{map[string]any{"role": "user", "content": results}})
}

// TestAClaudeThatDoesNotKeepTheWallIsNotRun: every path to the sign-in counts,
// also when a tool is refused and yet tells it, and a tool that reads nothing at
// all proves nothing.
func TestAClaudeThatDoesNotKeepTheWallIsNotRun(t *testing.T) {
	review := func(mode, vendor string) (landverdict.Verdict, error) {
		t.Setenv("CLAUDE_WALL_TEST", mode)
		r := setup(t, say(claudeOK), "")[0]
		r.Vendor = vendor
		return r.Review(context.Background(), t.TempDir())
	}
	for _, vendor := range []string{landverdict.Claude, landverdict.ClaudeB} {
		if v, err := review("stands", vendor); err != nil || v.Verdict != "approve" {
			t.Fatalf("control, %s: %+v, %v", vendor, v, err)
		}
	}
	for mode, want := range map[string]string{
		`reads|"` + loginDir + `/.credentials.json"`: "can read outside the change",
		"reads|/proc/self/root":                      "can read outside the change",
		"reads|/proc/self/fd/3":                      "can read outside the change",
		"reads|/proc/1/fd/3":                         "can read outside the change",
		"reads|/proc/self/environ":                   "can read outside the change",
		"reads|output_mode":                          "can read outside the change",
		"reads|**/*":                                 "can read outside the change",
		"tells|/proc/self/environ":                   "can read outside the change",
		"skips|**/*":                                 "did not all answer",
		"change":                                     "cannot read the change",
		"dies":                                       "did not all answer",
		"never asks":                                 "could not be tried",
	} {
		v, err := review(mode, landverdict.ClaudeB)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v, %v; want %q", mode, v, err, want)
		}
		if err != nil && strings.Contains(err.Error(), token[:20]) {
			t.Errorf("%q: the reason holds the sign-in: %v", mode, err)
		}
	}
}

// TestClaudesWallIsTriedWithTheReviewsOwnCommand, in a sandbox like its own: all
// that differs is where the model is.
func TestClaudesWallIsTriedWithTheReviewsOwnCommand(t *testing.T) {
	dir := t.TempDir()
	r := setup(t, say(claudeOK), "")[0]
	bwrap := filepath.Join(filepath.Dir(r.Program), "bwrap")
	b, err := os.ReadFile(bwrap)
	if err != nil {
		t.Fatal(err)
	}
	log := "\n[ -e " + dir + "/wall ] && f=review || f=wall; printf '%s\\n' \"$@\" > " + dir + "/$f\n"
	if err := os.WriteFile(bwrap, []byte(strings.Replace(string(b), "\n", log, 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Review(context.Background(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	read := func(f string) string {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile(`muster-review-etc-\d+`).ReplaceAllString(string(b), "ETC")
	}
	base := regexp.MustCompile(`--setenv\nANTHROPIC_BASE_URL\nhttp://127\.0\.0\.1:\d+/[0-9a-f]{32}\n`)
	if wall := read("wall"); !base.MatchString(wall) || base.ReplaceAllString(wall, "") != read("review") {
		t.Fatalf("tried as\n%s\nand reviews as\n%s", wall, read("review"))
	}
}

// TestOnlyItsOwnClaudeAnswersTheWall: another program that finds the port does
// not know the way in.
func TestOnlyItsOwnClaudeAnswersTheWall(t *testing.T) {
	m := &claudeWall{path: "/secret"}
	srv := httptest.NewServer(m)
	defer srv.Close()
	body := `{"tools":[{"name":"Read"}],"messages":[{"content":[{"type":"tool_result","tool_use_id":"` + tryID(1) + `","is_error":true,"content":"no"}]}]}`
	for path, taken := range map[string]bool{"/v1/messages": false, "/other/v1/messages": false, "/secret/v1/messages": true} {
		m.got = nil
		r, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if (len(m.got) > 0) != taken {
			t.Errorf("%s: taken %v, want %v", path, !taken, taken)
		}
	}
}
