package landreview

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// WHAT A REVIEWER IS SHOWN IS THE WHOLE CHANGE, OR IT IS NOT REVIEWED.
//
// A diff can leave things out without saying so: git answers "Binary files
// differ" for a source file holding one NUL byte, a file can become a link or
// runnable with no line changed, a character can be invisible, and a
// reviewer's own tools cut a very long line. A model that approves such a
// change approved something it did not see. So every entry is checked here
// (shown), and one that is not plain text in full makes the change Unseen: its
// owner decides, told which file. Known images in known places are the one
// exception: they are named to the reviewers as not shown.

const (
	// maxDiff is the largest change a reviewer is given. (Measured on a month
	// of this repository's changes: 99 in 100 are under it.)
	maxDiff = 700 << 10
	// maxLine is the longest line written to a part: reviewers' file tools cut
	// longer ones (Claude Code's at 2000 characters). The rest of the line goes
	// on lines of its own, each starting with contMark.
	maxLine = 1500
	// contMark starts the rest of a long line. 🔴 NO LINE OF A CHANGE CAN FORGE
	// IT: in a unified diff every line of content starts with a space, + or -.
	contMark = `\> `
	// A part is as much as one read of a reviewer's tools takes whole.
	partLines = 1200
	partBytes = 60 << 10
)

// imageDirs are where an image may change without its owner's word, and
// imageKinds how each kind's file starts.
var (
	imageDirs  = []string{"docs/img/", "docs/brand/", "web/static/"}
	imageKinds = map[string]func(b []byte) bool{
		".png":  func(b []byte) bool { return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) },
		".jpg":  func(b []byte) bool { return bytes.HasPrefix(b, []byte("\xff\xd8\xff")) },
		".gif":  func(b []byte) bool { return bytes.HasPrefix(b, []byte("GIF8")) },
		".ico":  func(b []byte) bool { return bytes.HasPrefix(b, []byte("\x00\x00\x01\x00")) },
		".webp": func(b []byte) bool { return len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" },
	}
)

// entry is one changed file as git's raw listing has it.
type entry struct {
	oldMode, newMode string
	oldSHA, newSHA   string
	status           string
	path, old        string // old is a rename's or copy's former path
	binary           bool
}

const (
	modeLink   = "120000"
	modeModule = "160000"
	modeRun    = "100755"
)

// entries lists what changed between base and head, in the diff's own order.
func (g Git) entries(ctx context.Context, clone, base, head string) ([]entry, error) {
	raw, err := g.git(ctx, clone, "diff", "--raw", "-z", "--no-abbrev", "--no-ext-diff", "--no-textconv", "--find-renames", base, head)
	if err != nil {
		return nil, err
	}
	var out []entry
	f := strings.Split(string(raw), "\x00")
	for i := 0; i < len(f) && f[i] != ""; {
		m := strings.Fields(strings.TrimPrefix(f[i], ":"))
		if len(m) != 5 || i+1 >= len(f) {
			return nil, errors.New("git's list of changed files could not be read")
		}
		e := entry{oldMode: m[0], newMode: m[1], oldSHA: m[2], newSHA: m[3], status: m[4][:1], path: f[i+1]}
		i += 2
		if e.status == "R" || e.status == "C" {
			if i >= len(f) {
				return nil, errors.New("git's list of changed files could not be read")
			}
			e.old, e.path = e.path, f[i]
			i++
		}
		out = append(out, e)
	}
	num, err := g.git(ctx, clone, "diff", "--numstat", "-z", "--no-ext-diff", "--no-textconv", "--find-renames", base, head)
	if err != nil {
		return nil, err
	}
	n := 0
	f = strings.Split(string(num), "\x00")
	for i := 0; i < len(f) && f[i] != ""; n++ {
		c := strings.SplitN(f[i], "\t", 3)
		if len(c) != 3 || n >= len(out) {
			return nil, errors.New("git's count of changed lines could not be read")
		}
		p := c[2]
		i++
		if p == "" { // a rename: the two paths follow
			if i+1 >= len(f) {
				return nil, errors.New("git's count of changed lines could not be read")
			}
			p = f[i+1]
			i += 2
		}
		if p != out[n].path {
			return nil, errors.New("git's two lists of changed files do not agree")
		}
		out[n].binary = c[0] == "-"
	}
	if n != len(out) {
		return nil, errors.New("git's two lists of changed files do not agree")
	}
	return out, nil
}

// shown writes the change into dir as numbered parts and a list of its files,
// or answers a *landverdict.Cannot.
func (g Git) shown(ctx context.Context, clone, base, head, dir string) error {
	diff, err := g.git(ctx, clone, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--find-renames", base, head)
	switch {
	case err != nil:
		return err
	case len(diff) == 0:
		return errors.New("the change is empty")
	case len(diff) > maxDiff:
		return &landverdict.Cannot{Kind: landverdict.TooLarge}
	}
	es, err := g.entries(ctx, clone, base, head)
	if err != nil {
		return err
	}
	var hidden []string
	hide := func(e entry, why string) { hidden = append(hidden, name1(e.path)+" ("+why+")") }
	var list strings.Builder
	for _, e := range es {
		line := map[string]string{"A": "added", "D": "removed", "M": "changed", "R": "moved", "C": "copied", "T": "changed its kind"}[e.status] + ": " + name1(e.path)
		if e.old != "" {
			line += ", from " + name1(e.old)
		}
		switch {
		case e.oldMode == modeModule || e.newMode == modeModule:
			hide(e, "it points to another repository")
		case e.oldMode == modeLink || e.newMode == modeLink:
			hide(e, "it is a link")
		case e.status == "T":
			hide(e, "it became another kind of file")
		case e.newMode == modeRun && e.oldMode != modeRun && e.status != "A" && e.oldSHA == e.newSHA:
			hide(e, "it was only made runnable")
		case !plain(e.path) || !plain(e.old):
			hide(e, "its name holds characters that do not show")
		case e.binary:
			ok, err := g.image(ctx, clone, e)
			if err != nil {
				return err
			}
			if !ok {
				hide(e, "it is not text")
			}
			line += " (an image: NOT SHOWN to you)"
		}
		list.WriteString(line + "\n")
	}
	bad, err := unreadable(diff, es)
	if err != nil {
		return err
	}
	hidden = append(hidden, bad...)
	if len(hidden) > 0 {
		if n := 20; len(hidden) > n {
			hidden = append(hidden[:n], fmt.Sprintf("and %d more", len(hidden)-n))
		}
		return &landverdict.Cannot{Kind: landverdict.Unseen, Files: hidden}
	}
	if err := os.WriteFile(filepath.Join(dir, filesFile), []byte(list.String()), 0o600); err != nil {
		return err
	}
	return writeParts(filepath.Join(dir, changeDir), diff)
}

func name1(p string) string {
	if q := strconv.QuoteToGraphic(p); q != `"`+p+`"` {
		return q
	}
	return p
}

// image reports whether e is an image of a known kind, before and after, where
// images are kept.
func (g Git) image(ctx context.Context, clone string, e entry) (bool, error) {
	for _, p := range []string{e.path, e.old} {
		if p != "" && !slices.ContainsFunc(imageDirs, func(d string) bool { return strings.HasPrefix(p, d) }) {
			return false, nil
		}
	}
	for _, x := range []struct{ sha, path string }{{e.newSHA, e.path}, {e.oldSHA, cmp.Or(e.old, e.path)}} {
		if strings.Trim(x.sha, "0") == "" {
			continue // it was not there
		}
		ext := strings.ToLower(path.Ext(x.path))
		if ext == ".jpeg" {
			ext = ".jpg"
		}
		is := imageKinds[ext]
		if is == nil {
			return false, nil
		}
		b, err := g.git(ctx, clone, "cat-file", "blob", x.sha)
		if err != nil {
			return false, err
		}
		if !is(b) {
			return false, nil
		}
	}
	return true, nil
}

var hunkRE = regexp.MustCompile(`^@@ -[0-9]+(?:,([0-9]+))? \+[0-9]+(?:,([0-9]+))? @@`)

// unreadable walks the diff and names each file with an added line that does
// not show all it holds. It follows the hunks' own counts, so a line of content
// that looks like a header is content.
func unreadable(diff []byte, es []entry) ([]string, error) {
	var out []string
	var sections []entry // git writes a file that changed its kind as two
	for _, e := range es {
		if sections = append(sections, e); e.status == "T" {
			sections = append(sections, e)
		}
	}
	es = sections
	file, old, now := -1, 0, 0
	said := map[int]bool{}
	for _, l := range bytes.Split(bytes.TrimSuffix(diff, []byte("\n")), []byte("\n")) {
		if old == 0 && now == 0 {
			if bytes.HasPrefix(l, []byte("diff --git ")) {
				file++
			} else if m := hunkRE.FindSubmatch(l); m != nil {
				old, now = count(m[1]), count(m[2])
			}
			continue
		}
		if len(l) == 0 || file < 0 || file >= len(es) {
			return nil, errors.New("the diff could not be followed")
		}
		switch l[0] {
		case ' ':
			old, now = old-1, now-1
		case '-':
			old--
		case '\\':
			continue
		case '+':
			now--
			if why := hides(l[1:]); why != "" && !said[file] {
				said[file] = true
				out = append(out, name1(es[file].path)+" ("+why+")")
			}
		default:
			return nil, errors.New("the diff could not be followed")
		}
		if old < 0 || now < 0 {
			return nil, errors.New("the diff could not be followed")
		}
	}
	if file+1 != len(es) || old != 0 || now != 0 {
		return nil, errors.New("the diff does not show every changed file")
	}
	return out, nil
}

func count(b []byte) int {
	if b == nil {
		return 1
	}
	n, _ := strconv.Atoi(string(b))
	return n
}

// hides says why a line of text does not show all it holds, "" when it does.
func hides(l []byte) string {
	l = bytes.TrimSuffix(l, []byte("\r")) // a file with Windows line ends
	if !utf8.Valid(l) {
		return "it is not readable text"
	}
	rs := []rune(string(l))
	for i, r := range rs {
		if !invisible(r) {
			continue
		}
		// An emoji made of several is joined by one: 👩‍💻.
		if r == 0x200d && i > 0 && i+1 < len(rs) && (rs[i-1] >= 0x2190 && !invisible(rs[i-1])) && rs[i+1] >= 0x2190 && !invisible(rs[i+1]) {
			continue
		}
		return fmt.Sprintf("it holds a character that does not show, U+%04X", r)
	}
	return ""
}

func plain(s string) bool { return hides([]byte(s)) == "" && !strings.ContainsAny(s, "\r\t") }

// invisible is a character a reader does not see, or that changes the order
// the ones around it are seen in.
func invisible(r rune) bool {
	switch {
	case r == '\t':
		return false
	case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs, unicode.Zl, unicode.Zp):
		return true
	case r >= 0xfe00 && r <= 0xfe0d, r >= 0xe0100 && r <= 0xe01ef: // variation selectors, but for text and emoji style
		return true
	}
	switch r {
	case 0x034f, 0x115f, 0x1160, 0x17b4, 0x17b5, 0x180b, 0x180c, 0x180d, 0x180f, 0x2800, 0x3164, 0xffa0: // drawn as nothing
		return true
	}
	return false
}

// writeParts writes the diff to dir/001.diff and on, each small enough to be
// read whole, and no line longer than a reviewer's tools show.
func writeParts(dir string, diff []byte) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	var part bytes.Buffer
	n, lines := 0, 0
	flush := func() error {
		if part.Len() == 0 {
			return nil
		}
		n++
		err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%03d.diff", n)), part.Bytes(), 0o600)
		part.Reset()
		lines = 0
		return err
	}
	put := func(l []byte) error {
		if lines >= partLines || (lines > 0 && part.Len()+len(l) > partBytes) {
			if err := flush(); err != nil {
				return err
			}
		}
		part.Write(l)
		part.WriteByte('\n')
		lines++
		return nil
	}
	for _, l := range bytes.Split(bytes.TrimSuffix(diff, []byte("\n")), []byte("\n")) {
		for first := true; first || len(l) > 0; first = false {
			cut := min(len(l), maxLine)
			for cut < len(l) && cut > 0 && !utf8.RuneStart(l[cut]) {
				cut--
			}
			if cut == 0 {
				cut = min(len(l), maxLine) // not text: it never got here
			}
			p := l[:cut]
			l = l[cut:]
			if !first {
				p = append([]byte(contMark), p...)
			}
			if err := put(p); err != nil {
				return err
			}
		}
	}
	return flush()
}
