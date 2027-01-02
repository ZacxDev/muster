package podstate

import (
	_ "embed" // the scripts
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ---------------------------------------------------------------------------
// FILES OUTSIDE THE VOLUME
// ---------------------------------------------------------------------------

// KeepDir is where a sleeping agent's files from outside its volume are: on the
// volume, beside its workspace and never in it.
const KeepDir = "/data/muster-kept"

// The bounds of one archive. Past them the agent stays awake.
const (
	KeepMaxBytes = 512 << 20
	KeepMaxFiles = 50_000
	// KeepTimeout bounds making and checking one, RestoreTimeout putting one back.
	KeepTimeout    = 60 * time.Second
	RestoreTimeout = 90 * time.Second
	// 🔴 EACH ENDS ITSELF THIS LONG BEFORE THAT, in the container: a command
	// goes on when muster stops waiting for it, and must not be writing files
	// once RestoreTimeout has passed since it began.
	endsBefore = 15 * time.Second
	// keepSpareKB is what must stay free on the volume beside the archive.
	keepSpareKB = 256 << 10
)

// KeptSuffix ends the agent's version of a file the new container holds a newer
// one of; both are there after a wake.
const KeptSuffix = ".kept"

// SkipRule is one thing a sleep does not carry.
//
// 🔴 EVERYTHING ELSE IS KEPT, AND A RULE NAMES ONE THING EXACTLY. Path matches
// the whole path, never a beginning: `/tmp/go-build-fix` is the agent's work,
// `/tmp/go-build123` is Go's. And unless Sure, a folder that holds a .git
// anywhere is kept whatever it is called.
type SkipRule struct {
	// Path is a regular expression for the whole path, relative to the root
	// ("./tmp/x"); Go and Perl read it the same.
	Path string
	// Beside, when set, must match a name in the same folder: the manifest the
	// thing is built again from.
	Beside string
	// Only, when set, must match every name directly in the folder.
	Only string
	// Kind is what it is: a folder ("d", which "" means), a file ("f"), a link
	// ("l") or any of them ("*"). Another kind under the same name is kept.
	Kind string
	// Sure: nothing an agent wrote can be in it, so it is not looked through.
	Sure bool
	// Built: Nix made it, which it marks with the time 1; a copy or a folder of
	// the agent's has another.
	Built bool
	// Doc is how docs/provisioner.md names it, and Like a path it matches.
	Doc, Like string
}

// SkipRules is every rule, for an image whose home is home.
func SkipRules(home string) []SkipRule {
	h := `\.` + regexp.QuoteMeta(strings.TrimRight(home, "/"))
	like := "." + strings.TrimRight(home, "/")
	return []SkipRule{
		// Not the container's own files.
		{Path: `\./proc`, Sure: true, Doc: "/proc", Like: "./proc"},
		{Path: `\./sys`, Sure: true, Doc: "/sys", Like: "./sys"},
		{Path: `\./data`, Sure: true, Doc: "/data", Like: "./data"},
		// Nix: a store path is named by its hash.
		{Path: `\./nix/store/[0-9a-z]{32}-[^/]+`, Kind: "*", Sure: true, Built: true, Doc: "/nix/store", Like: "./nix/store/0123456789abcdfghijklmnpqrsvwxyz-hello"},
		{Path: `\./nix/store/\.links`, Sure: true, Doc: "/nix/store", Like: "./nix/store/.links"},
		{Path: `\./nix/var/nix`, Doc: "/nix/var/nix", Like: "./nix/var/nix"},
		{Path: h + `/\.nix-profile`, Kind: "l", Doc: "~/.nix-profile", Like: like + "/.nix-profile"},
		{Path: h + `/\.nix-defexpr`, Doc: "~/.nix-defexpr", Like: like + "/.nix-defexpr"},
		{Path: h + `/\.local/state/nix`, Doc: "~/.local/state/nix", Like: like + "/.local/state/nix"},
		// Caches their own tool fills again.
		{Path: h + `/\.cache/(go-build|pip|uv|yarn|pnpm|node|node-gyp|corepack|ms-playwright|puppeteer|nix|deno|typescript)`,
			Doc: "~/.cache", Like: like + "/.cache/pip"},
		{Path: h + `/\.npm/_(cacache|logs|npx)`, Doc: "~/.npm", Like: like + "/.npm/_cacache"},
		{Path: h + `/go/pkg/mod`, Doc: "~/go/pkg/mod", Like: like + "/go/pkg/mod"},
		{Path: h + `/\.cargo/registry/(cache|src)`, Doc: "~/.cargo/registry", Like: like + "/.cargo/registry/src"},
		// What the image's own programs leave in /tmp.
		{Path: `\./tmp/go-build[0-9]+`, Only: `b[0-9]+`, Doc: "/tmp/go-build", Like: "./tmp/go-build123"},
		{Path: `\./tmp/node-compile-cache`, Only: `v[0-9]+\..*`, Doc: "/tmp/node-compile-cache", Like: "./tmp/node-compile-cache"},
		{Path: `\./tmp/\.bun-[0-9]+-[0-9a-f]+\.so`, Kind: "f", Doc: "/tmp/.bun-", Like: "./tmp/.bun-1000-313f968638ad6da0.so"},
		// Built again from the file beside them.
		{Path: `\./.*/node_modules`, Beside: `package\.json|package-lock\.json|yarn\.lock|pnpm-lock\.yaml|bun\.lockb?`,
			Doc: "node_modules", Like: "./tmp/app/node_modules"},
		{Path: `\./.*/target`, Beside: `Cargo\.toml|pom\.xml`, Doc: "target", Like: "./tmp/app/target"},
		{Path: `\./.*/\.venv`, Beside: `requirements\.txt|pyproject\.toml|uv\.lock|poetry\.lock|Pipfile(\.lock)?|setup\.py`,
			Doc: ".venv", Like: "./tmp/app/.venv"},
		{Path: `\./.*/__pycache__`, Beside: `[^/]*\.py`, Only: `[^/]*\.pyc`, Doc: "__pycache__", Like: "./tmp/app/__pycache__"},
	}
}

// Refused is why files were not kept; its text names no file.
type Refused struct {
	Why string
	// Files and Bytes are what there was to keep, 0 when it was not counted;
	// Folder holds the most of it.
	Files, Bytes int64
	Folder       string
}

func (r *Refused) Error() string {
	if r.Files > 0 {
		return fmt.Sprintf("%s: %d files, %d bytes", r.Why, r.Files, r.Bytes)
	}
	return r.Why
}

// Place is where a container's files are.
type Place struct {
	// Root is the container's root, Proc its /proc, Home its user's home (an
	// absolute path under Root), Dir the folder on its volume that keeps files.
	Root, Proc, Home, Dir string
}

// The scripts, in Perl, which the agent image has. A container without it, or
// without a program they run, gives no answer: its agent stays awake.
var (
	//go:embed common.pl
	commonScript string
	//go:embed keep.pl
	keepScript string
	//go:embed restore.pl
	restoreScript string
)

// bounded is script with args, ended in the container endsBefore its caller
// gives up on it, and everything it started with it.
func bounded(within time.Duration, script string, args ...string) []string {
	return append([]string{"timeout", "-k", "5", strconv.Itoa(int((within - endsBefore).Seconds())), "perl", "-e", commonScript + script}, args...)
}

// KeepCommand is the command that keeps p's files.
func KeepCommand(p Place, maxBytes, maxFiles int64) []string {
	args := []string{p.Root, p.Proc, p.Dir, "." + strings.TrimRight(p.Home, "/"),
		strconv.FormatInt(maxBytes, 10), strconv.FormatInt(maxFiles, 10), strconv.Itoa(keepSpareKB)}
	for _, r := range SkipRules(p.Home) {
		kind := r.Kind
		if kind == "" {
			kind = "d"
		}
		args = append(args, r.Path, r.Beside, r.Only, kind, strconv.FormatBool(r.Sure), strconv.FormatBool(r.Built))
	}
	return bounded(KeepTimeout, keepScript, args...)
}

// OneLine is what a container said, fit for a log line: no line break and no other
// control character.
func OneLine(s string) string {
	return strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) || c == unicode.ReplacementChar {
			return '?'
		}
		return c
	}, strings.ToValidUTF8(s, "?"))
}

// plain is OneLine, fit for a chat too: not long.
func plain(s string) string {
	s = OneLine(s)
	if rs := []rune(s); len(rs) > 120 {
		s = string(rs[:120]) + "…"
	}
	return s
}

// Kept is what a keep made: the archive's name, "" when there was nothing to
// keep.
type Kept struct {
	Files, Bytes int64
	Name         string
}

const archiveName = `[0-9]+-[0-9]+x[0-9a-f]{8}`

var (
	keptName  = regexp.MustCompile(`^(` + archiveName + `)?$`)
	olderName = regexp.MustCompile(`^older-` + archiveName + `$`)
	answered  = regexp.MustCompile(`^([0-9]+-[0-9]+)?$`)
)

// ReadKept reads KeepCommand's answer; the error of a refusal is a *Refused.
func ReadKept(out string) (Kept, error) {
	f := strings.Split(strings.TrimRight(out, "\n"), "\t")
	num := func(i int) int64 {
		if i >= len(f) {
			return -1
		}
		n, err := strconv.ParseInt(f[i], 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	switch {
	case f[0] == "kept" && len(f) == 4 && num(1) >= 0 && num(2) >= 0 && keptName.MatchString(f[3]) && (f[3] == "") == (num(1) == 0):
		return Kept{Files: num(1), Bytes: num(2), Name: f[3]}, nil
	case f[0] == "refused" && len(f) >= 2:
		r := &Refused{Why: plain(f[1]), Files: max(num(2), 0), Bytes: max(num(3), 0)}
		if len(f) > 4 {
			r.Folder = plain(f[4])
		}
		return Kept{}, r
	}
	return Kept{}, fmt.Errorf("podstate: keeping the files gave no answer")
}

// Restored is what a wake put back.
type Restored struct {
	// Number is the answer's, "" when there was nothing to put back.
	Number string
	// Archives were put back whole. Beside is how many files were put beside a
	// newer one (KeptSuffix). Aside is how many archives could not be put back
	// whole: what could be is back, and each stays in KeepDir, not tried again.
	Archives, Beside, Aside int
	// Older is the folders of KeepDir that each hold one older archive's files,
	// mixed with nothing.
	Older []string
}

// Empty: there was nothing to put back.
func (r Restored) Empty() bool { return r.Archives+r.Beside+r.Aside+len(r.Older) == 0 }

// Restore is what to put back.
type Restore struct {
	// Name is the archive (Kept.Name, "" for none), for a container that started
	// within Age; into an older one it is not put back. Never puts it back into
	// none. Any other archive goes apart in every case.
	Name string
	Age  time.Duration
	// Seen is the last answer recorded (Restored.Number).
	Seen string
}

// Never is the Age of an archive that is not to go to the real paths.
const Never = -time.Second

// Apart is the folder an archive of that name is in when it was not put back.
func Apart(name string) string { return "older-" + name }

// RestoreCommand is the command that puts what back in p. What it did stays on
// the volume, and is its answer again, until RecordedCommand.
func RestoreCommand(p Place, what Restore) []string {
	return bounded(RestoreTimeout, restoreScript, p.Root, p.Proc, p.Dir, KeptSuffix, "restore", what.Name,
		strconv.Itoa(int(what.Age.Seconds())), what.Seen)
}

// ErrOtherContainer: the container asked to forget an answer is not the one that
// gave it, so it has none of what that one was given.
var ErrOtherContainer = errors.New("podstate: another container was given the files")

// ReadRecorded reads RecordedCommand's answer.
func ReadRecorded(out string) error {
	switch out {
	case "recorded\n":
		return nil
	case "another container's\n":
		return ErrOtherContainer
	}
	return fmt.Errorf("podstate: a restore's answer stays: %q", plain(out))
}

// RecordedCommand forgets a restore's answer: muster has said what it had to.
func RecordedCommand(p Place) []string {
	return bounded(RestoreTimeout, restoreScript, p.Root, p.Proc, p.Dir, KeptSuffix, "recorded", "", "0", "")
}

// ErrOwnContainer: the archive asked for was made by the very container that was
// asked. It is ending, or it never ended and its files are live.
var ErrOwnContainer = errors.New("podstate: this container made the archive")

// ReadRestored reads RestoreCommand's answer.
func ReadRestored(out string) (r Restored, err error) {
	if out == "this container is ending\n" {
		return Restored{}, ErrOwnContainer
	}
	f := strings.Split(strings.TrimRight(out, "\n"), "\t")
	bad := func() (Restored, error) {
		return Restored{}, fmt.Errorf("podstate: putting the files back: %q", plain(out))
	}
	if len(f) < 5 || f[0] != "restored" || !answered.MatchString(f[1]) {
		return bad()
	}
	for i, n := range []*int{&r.Archives, &r.Beside, &r.Aside} {
		if *n, err = strconv.Atoi(f[i+2]); err != nil {
			return bad()
		}
	}
	for _, name := range f[5:] {
		if !olderName.MatchString(name) {
			return bad()
		}
		r.Older = append(r.Older, name)
	}
	r.Number = f[1]
	return r, nil
}
