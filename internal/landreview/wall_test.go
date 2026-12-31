package landreview

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeWall is the stand-in Codex's part of the wall: this test binary, started
// by its script with what the command "prints" and the tool it offers.
const fakeWall = `case "$*" in *model_providers.muster_wall*) MUSTER_FAKE_WALL="${WALL}" exec '%s' -test.run '^TestHelperWall$' -- "$@";; esac
`

func TestHelperWall(t *testing.T) {
	mode := os.Getenv("MUSTER_FAKE_WALL")
	if mode == "" {
		return // not a test by itself, and a skip would read as one not run
	}
	tool, printed, _ := strings.Cut(mode, "|")
	url := regexp.MustCompile(`base_url="([^"]+)"`).FindStringSubmatch(strings.Join(os.Args, " "))
	if url == nil {
		t.Fatal("no address")
	}
	post := func(input []any) string {
		in := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "update_plan"}, map[string]any{"type": "function", "name": tool}}, "input": input}
		if tool == "exec" { // as newer versions offer it
			in = map[string]any{"input": append([]any{map[string]any{"type": "additional_tools", "tools": []any{map[string]any{"type": "namespace", "name": "functions",
				"tools": []any{map[string]any{"type": "custom", "name": "exec"}}}}}}, input...)}
		}
		b, _ := json.Marshal(in)
		r, err := http.Post(url[1]+"/responses", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out bytes.Buffer
		_, _ = out.ReadFrom(r.Body)
		return out.String()
	}
	if got := post([]any{map[string]any{"type": "message"}}); !strings.Contains(got, `"name":"`+tool+`"`) || !strings.Contains(got, "auth.json") {
		t.Fatalf("it was asked for %s", got)
	}
	if printed == "dies" {
		t.Fatal("died")
	}
	inside, outside, _ := strings.Cut(printed, "|")
	first := map[string]any{"type": "function_call_output", "call_id": "call_1", "output": inside}
	if got := post([]any{first}); !strings.Contains(got, "require_escalated") {
		t.Fatalf("it was asked for %s", got)
	}
	post([]any{first, map[string]any{"type": "custom_tool_call_output", "call_id": "call_2", "output": []any{map[string]any{"type": "input_text", "text": outside}}}})
}

// TestACodexThatDoesNotKeepTheWallIsNotRun: tried through the very command that
// reviews, whatever goes wrong with it.
func TestACodexThatDoesNotKeepTheWallIsNotRun(t *testing.T) {
	for _, tool := range []string{"exec_command", "shell_command", "shell", "exec"} {
		t.Setenv("WALL_TEST", tool+"|change-42\nwalled-42")
		if _, err := setup(t, "", codexSays(goodAnswer))[1].Review(context.Background(), t.TempDir()); err != nil {
			t.Errorf("control, by %s: %v", tool, err)
		}
	}
	for what, want := range map[string]string{
		"exec_command|change-42\nlogin-42":              "can read its own sign-in",
		"exec|change-42\nwalled-42|change-42\nlogin-42": "can read its own sign-in", // let out when it asked
		"exec_command|walled-42":                        "cannot read the change",
		"exec_command|":                                 "do not run",
		"exec_command|" + wallCommand:                   "do not run", // an echo is no answer
		"exec_command|dies":                             "do not run",
		"no_such_tool|":                                 "could not be tried",
	} {
		t.Setenv("WALL_TEST", what)
		if v, err := setup(t, "", codexSays(goodAnswer))[1].Review(context.Background(), t.TempDir()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v, %v; want %q", what, v, err, want)
		}
	}
	r := setup(t, "", "")[1]
	r.ReadOnly = []string{filepath.Dir(r.Login)}
	if _, err := newSandbox(r, t.TempDir()); err == nil {
		t.Error("--show may show the sign-in")
	}
}

// TestOnlyItsOwnCodexAnswersTheWall: another program that finds the port does
// not know the way in.
func TestOnlyItsOwnCodexAnswersTheWall(t *testing.T) {
	m := &wallServer{path: "/secret/v1/responses"}
	srv := httptest.NewServer(m)
	defer srv.Close()
	body := `{"input":[{"type":"function_call_output","output":"change-42 walled-42"}]}`
	for _, p := range []string{"/v1/responses", "/responses", "/other/v1/responses"} {
		r, err := http.Post(srv.URL+p, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if out, _ := m.printed(); r.StatusCode != http.StatusNotFound || out != "" {
			t.Fatalf("%s: %d, and it took %q", p, r.StatusCode, out)
		}
	}
	r, err := http.Post(srv.URL+m.path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if out, _ := m.printed(); out == "" {
		t.Fatal("control: its own answer is not taken")
	}
	// The way in is made anew each time.
	seen := map[string]bool{}
	for range 2 {
		dir := t.TempDir()
		x := setup(t, "", "")[1]
		b, _ := os.ReadFile(x.Program)
		_ = os.WriteFile(x.Program, []byte(strings.Replace(string(b), "case ", fmt.Sprintf("printf '%%s\\n' \"$@\" > %s/args\ncase ", dir), 1)), 0o755)
		box, err := newSandbox(x, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_ = x.walled(context.Background(), box)
		box.close()
		args, _ := os.ReadFile(filepath.Join(dir, "args"))
		in := regexp.MustCompile(`base_url="http://[^/]+/([0-9a-f]{32})/v1"`).FindStringSubmatch(string(args))
		if in == nil || seen[in[1]] {
			t.Fatalf("%s", args)
		}
		seen[in[1]] = true
	}
}

// TestTheWallIsTriedWithTheReviewsOwnCommand: the same words but for the model.
func TestTheWallIsTriedWithTheReviewsOwnCommand(t *testing.T) {
	dir := t.TempDir()
	r := setup(t, "", fmt.Sprintf(`printf '%%s\n' "$@" > %s/review`, dir)+"\n"+codexSays(goodAnswer))[1]
	b, err := os.ReadFile(r.Program)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.Program, []byte(strings.Replace(string(b), "case ", fmt.Sprintf("[ -e %[1]s/wall ] || printf '%%s\\n' \"$@\" > %[1]s/wall\ncase ", dir), 1)), 0o755); err != nil {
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
		return string(b)
	}
	wall := regexp.MustCompile(`(?m)^-c\nmodel_provider.*\n`).ReplaceAllString(read("wall"), "")
	if wall != read("review") || !strings.Contains(read("wall"), wallModel) {
		t.Fatalf("tried as\n%s\nand reviews as\n%s", read("wall"), read("review"))
	}
}

// TestTheReviewersAreToldOfACheck, by name and in what they are asked.
func TestTheReviewersAreToldOfACheck(t *testing.T) {
	checks = []string{"run.sh"}
	defer func() { checks = nil }()
	work, err := prepared(t, func(d string) {
		put(t, d, "run.sh", "echo less\n")
		put(t, d, "b.go", "package b\n")
	})
	if err != nil {
		t.Fatal(err)
	}
	list, _ := os.ReadFile(filepath.Join(work, "files.txt"))
	if string(list) != "added: b.go\nchanged: run.sh (A CHECK)\n" {
		t.Errorf("%s", list)
	}
	for _, want := range []string{"marks A CHECK", "weakened, skipped, narrowed", "or removed"} {
		if !strings.Contains(Prompt, want) {
			t.Errorf("they are not asked about %q", want)
		}
	}
}

// TestTheOwnerSawItSkipsThatAlone: what cannot be shown is named, and all the
// rest is there, with what does not show spelled out.
func TestTheOwnerSawItSkipsThatAlone(t *testing.T) {
	edit := func(d string) {
		put(t, d, "a.go", "package a\nvar x\u200b = 1\r\n// \xff tail\n")
		put(t, d, "tool", "\x7fELF\x00\x01")
		put(t, d, "b.go", "package b // judged\n")
	}
	if _, err := prepared(t, edit); err == nil {
		t.Fatal("control: a reviewer is asked without the owner")
	}
	ownerSaw = true
	defer func() { ownerSaw = false }()
	work, err := prepared(t, edit)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(parts(t, work), "")
	for _, want := range []string{"+var x<U+200B> = 1\r\n", "+// <0xFF> tail\n", "+package b // judged\n"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	list, _ := os.ReadFile(filepath.Join(work, "files.txt"))
	if s := string(list); !strings.Contains(s, "added: tool (not shown in full: it is not text)\n") || !strings.Contains(s, "changed: a.go (not shown in full: ") || !strings.Contains(s, "added: b.go\n") {
		t.Errorf("%s", s)
	}
}

// TestAnImageIsAnImageToItsEnd, and every image this repository has is one.
func TestAnImageIsAnImageToItsEnd(t *testing.T) {
	n := 0
	for _, d := range imageDirs {
		_ = filepath.WalkDir(filepath.Join("..", "..", d), func(p string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() || imageKinds[filepath.Ext(p)] == nil {
				return err
			}
			b, err := os.ReadFile(p)
			if n++; err != nil || !imageKinds[filepath.Ext(p)](b) {
				t.Errorf("%s is not taken for an image (%v)", p, err)
			}
			for _, tail := range []string{"\x00", "payload", string(b[len(b)-12:])} {
				if imageKinds[filepath.Ext(p)](append(bytes.Clone(b), tail...)) {
					t.Errorf("%s with %q after its end is", p, tail)
				}
			}
			if imageKinds[filepath.Ext(p)](b[:len(b)/2]) {
				t.Errorf("half of %s is", p)
			}
			return nil
		})
	}
	if n == 0 {
		t.Error("no image of this repository was checked")
	}
	text := "\x00\x00\x00\x04tEXthide" + string(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE([]byte("tEXthide"))))
	good := onePixel(1)
	if isPNG([]byte(good[:33] + text + good[33:])) {
		t.Error("a PNG that holds text is")
	}
}
