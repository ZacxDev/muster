package landreview

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// onePixel is a PNG of one pixel, of a shade of its own.
func onePixel(shade uint8) string {
	m := image.NewGray(image.Rect(0, 0, 1, 1))
	m.Pix[0] = shade
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		panic(err)
	}
	return b.String()
}

// ownerSaw is what prepared says of the claim.
var ownerSaw bool
var checks []string

// prepared is what a reviewer is given for the change that edit makes to a
// small repository.
func prepared(t *testing.T, edit func(dir string)) (work string, err error) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.test",
			"GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.test")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	run("config", "uploadpack.allowAnySHA1InWant", "true")
	put(t, dir, "a.go", "package a\n")
	put(t, dir, "run.sh", "echo\n")
	put(t, dir, "docs/img/old.png", onePixel(1))
	run("add", ".")
	run("commit", "-q", "-m", "base")
	run("checkout", "-q", "-b", "topic")
	edit(dir)
	run("add", ".")
	run("commit", "-q", "-m", "change")
	head := run("rev-parse", "HEAD")
	work, err = Git{Cache: t.TempDir(), URL: func(string) string { return dir }}.Prepare(context.Background(),
		landverdict.Claim{ID: 1, Vendor: landverdict.Codex, Repo: "acme/widgets", Base: "main", HeadSHA: head, OwnerSaw: ownerSaw, Checks: checks})
	if work != "" {
		t.Cleanup(func() { os.RemoveAll(work) })
	}
	return work, err
}

func put(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// parts is the change as the reviewer reads it.
func parts(t *testing.T, work string) []string {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(work, "change", "*.diff"))
	if err != nil || len(names) == 0 {
		t.Fatal(names, err)
	}
	slices.Sort(names)
	var out []string
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return out
}

// TestWhatCannotBeShownIsNotReviewed: every way a change can hold what its
// diff does not say, each naming its file.
func TestWhatCannotBeShownIsNotReviewed(t *testing.T) {
	for name, c := range map[string]struct {
		file string
		edit func(t *testing.T, dir string)
	}{
		"a NUL byte in a source file": {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\n\nfunc Door() {}\n// \x00\n") }},
		"a binary":                    {"tool", func(t *testing.T, d string) { put(t, d, "tool", "\x7fELF\x00\x01") }},
		"a NUL byte far into a file": {"far.txt", func(t *testing.T, d string) {
			put(t, d, "far.txt", strings.Repeat("a line\n", 2000)+"x\x00y\n")
		}},
		"made runnable": {"run.sh", func(t *testing.T, d string) {
			if err := os.Chmod(filepath.Join(d, "run.sh"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		"a link": {"to", func(t *testing.T, d string) {
			if err := os.Symlink("/etc/passwd", filepath.Join(d, "to")); err != nil {
				t.Fatal(err)
			}
		}},
		"a file that became a link": {"a.go", func(t *testing.T, d string) {
			if err := os.Remove(filepath.Join(d, "a.go")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("run.sh", filepath.Join(d, "a.go")); err != nil {
				t.Fatal(err)
			}
		}},
		"another repository": {"dep", func(t *testing.T, d string) {
			for _, a := range [][]string{{"init", "-q", "dep"}, {"-C", "dep", "-c", "user.name=a", "-c", "user.email=a@example.test", "commit", "-q", "--allow-empty", "-m", "x"}} {
				cmd := exec.Command("git", a...)
				cmd.Dir = d
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
		}},
		"text that runs backwards":  {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\n// \u202e } \u2066if admin\u2069\n") }},
		"a space nobody sees":       {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\nvar x\u200b = 1\n") }},
		"a letter drawn as nothing": {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\nvar \u3164 = 1\n") }},
		"words in tag characters":   {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\n// \U000e0041\U000e0050\n") }},
		"a terminal's escape":       {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\n// \x1b[8mhidden\n") }},
		"a return in mid line":      {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\nevil() \r// fine\n") }},
		"bytes that are not text":   {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\n// \xff\xfe\n") }},
		"an image where none belongs": {"internal/x.png", func(t *testing.T, d string) {
			put(t, d, "internal/x.png", onePixel(2))
		}},
		"bytes after an image's end":     {"docs/img/new.png", func(t *testing.T, d string) { put(t, d, "docs/img/new.png", onePixel(2)+"payload") }},
		"a picture nobody checks":        {"docs/img/new.ico", func(t *testing.T, d string) { put(t, d, "docs/img/new.ico", "\x00\x00\x01\x00") }},
		"set aside to show nothing":      {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\n// \u2065\n") }},
		"set aside too":                  {"a.go", func(t *testing.T, d string) { put(t, d, "a.go", "package a\n// \ufff3\n") }},
		"no image under an image's name": {"docs/img/new.png", func(t *testing.T, d string) { put(t, d, "docs/img/new.png", "\x7fELF\x00\x01") }},
		"a kind of image nobody knows":   {"docs/img/new.xyz", func(t *testing.T, d string) { put(t, d, "docs/img/new.xyz", onePixel(2)) }},
		"a file name that hides":         {`a\u200b.go`, func(t *testing.T, d string) { put(t, d, "a\u200b.go", "package a\n") }},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := prepared(t, func(d string) { put(t, d, "b.go", "package b\n"); c.edit(t, d) })
			var cannot *landverdict.Cannot
			if !errors.As(err, &cannot) || cannot.Kind != landverdict.Unseen || !cannot.Valid() {
				t.Fatalf("a reviewer is asked: %v", err)
			}
			if len(cannot.Files) != 1 || !strings.Contains(cannot.Files[0], c.file+" (") && !strings.Contains(cannot.Files[0], c.file+`" (`) {
				t.Fatalf("it names %q, want %s", cannot.Files, c.file)
			}
		})
	}
}

// TestWhatCanBeShownIsShownWhole: ordinary changes pass, images by name, and
// long lines and long changes cut where a reviewer's tools would cut them.
func TestWhatCanBeShownIsShownWhole(t *testing.T) {
	long := strings.Repeat("abcdefgh é ", 900) + "THE-END"
	many := strings.Repeat("a line of this file\n", 4000)
	work, err := prepared(t, func(d string) {
		put(t, d, "docs/long.md", long+"\n\\> not a rest\n")
		put(t, d, "many.txt", many)
		put(t, d, "docs/img/new.png", onePixel(2))
		put(t, d, "docs/img/old.png", onePixel(3))
		put(t, d, "win.txt", "one\r\ntwo\r\n")
		put(t, d, "emoji.md", "\U0001F469\u200d\U0001F4BB and \u2764\ufe0f, no\u00a0break\n")
		put(t, d, "tricky.txt", "diff --git a/x b/x\n@@ -1 +1 @@\n--- a/x\n+++ b/x\n")
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadFile(filepath.Join(work, "files.txt"))
	if err != nil || !strings.Contains(string(list), "added: docs/img/new.png (an image: NOT SHOWN to you)\n") ||
		!strings.Contains(string(list), "changed: docs/img/old.png (an image: NOT SHOWN to you)\n") || !strings.Contains(string(list), "added: many.txt\n") {
		t.Fatalf("%s %v", list, err)
	}
	ps := parts(t, work)
	if len(ps) < 3 {
		t.Fatalf("%d parts", len(ps))
	}
	for i, p := range ps {
		if len(p) > partBytes+maxLine+16 || strings.Count(p, "\n") > partLines {
			t.Errorf("part %d is %d bytes, %d lines", i+1, len(p), strings.Count(p, "\n"))
		}
		for l := range strings.SplitSeq(p, "\n") {
			if len(l) > 1800 {
				t.Errorf("a line of %d bytes: a reviewer's tools cut it", len(l))
			}
		}
	}
	all := strings.Join(ps, "")
	if !strings.Contains(strings.ReplaceAll(all, "\n"+contMark, ""), "+"+long+"\n") {
		t.Error("the long line is not whole")
	}
	if !strings.Contains(all, "\n+\\> not a rest\n") {
		t.Error("a line of the change can pass for the rest of another")
	}
	if n := strings.Count(all, "+a line of this file\n"); n != 4000 {
		t.Errorf("%d of 4000 lines are there", n)
	}
}

// TestAChangeTooLargeIsSaidAtOnce, as that, and the reviewer goes on to the
// next change.
func TestAChangeTooLargeIsSaidAtOnce(t *testing.T) {
	_, err := prepared(t, func(d string) { put(t, d, "big.txt", strings.Repeat("a line of this file\n", landverdict.MaxDiff/20)) })
	var cannot *landverdict.Cannot
	if !errors.As(err, &cannot) || cannot.Kind != landverdict.TooLarge {
		t.Fatalf("%v", err)
	}

	url, head := repo(t)
	if out, err := exec.Command("git", "-C", url, "checkout", "-q", head).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	put(t, url, "bin", "\x00")
	for _, a := range [][]string{{"add", "bin"}, {"-c", "user.name=a", "-c", "user.email=a@example.test", "commit", "-q", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", url}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s", out)
		}
	}
	out, err := exec.Command("git", "-C", url, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	q := &queue{due: map[string]int{landverdict.Codex: 2}, head: strings.TrimSpace(string(out))}
	res := Run(context.Background(), q, Git{Cache: t.TempDir(), URL: func(string) string { return url }}, setup(t, "", say(goodAnswer))[1:])
	if len(q.cannots) != 2 || len(q.verdicts)+len(q.whys) != 0 || res.Refused != 2 || len(res.Problems) != 0 {
		t.Fatalf("%+v; %+v, verdicts %v, whys %v", res, q.cannots, q.verdicts, q.whys)
	}
}
