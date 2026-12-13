//go:build unix

package mirrorhost

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE REAL SEARCH RUNNER (execCairnSearch) against a fake client script, no
// real Cairn: the argv the client receives, one element per line, exactly; an
// old client's usage exit with its stderr read as too old; and a client that
// prints past the stdout cap answered as an error, not parsed.

// fakeSearchClientScript writes each argument it receives on its own line
// to $ARGV_FILE (NUL-free, so a line per element is exact), then acts on the
// mode in $MODE.
const fakeSearchClientScript = `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a" >> "$ARGV_FILE"; done
case "$MODE" in
ok)   printf '{"schema":1,"verb":"search","status":"search-hit","served_from":"live","threshold":0.5,"entries_searched":2,"hunks_total":5,"hunks":[{"entry":"a/b.md","score":1,"text":"hit"}]}' ; exit 0 ;;
old)  printf 'cairn: search does not accept "--json" (accepts: --scope, --repo)\n' >&2; exit 2 ;;
big)  head -c 1100000 /dev/zero | tr '\0' 'x'; exit 0 ;;
esac
exit 9
`

func fakeSearchClient(t *testing.T, mode string) (bin, argvFile string) {
	t.Helper()
	dir := t.TempDir()
	bin = filepath.Join(dir, "cairn")
	if err := os.WriteFile(bin, []byte(fakeSearchClientScript), 0o755); err != nil {
		t.Fatal(err)
	}
	argvFile = filepath.Join(dir, "argv")
	t.Setenv("ARGV_FILE", argvFile)
	t.Setenv("MODE", mode)
	return bin, argvFile
}

func realSearchReader(bin string) *CairnReader {
	return &CairnReader{On: true, Bin: bin, Stat: func(string) (os.FileInfo, error) { return dirInfo{}, nil }}
}

func TestTheRealSearchRunnerHandsTheClientExactlyItsArgv(t *testing.T) {
	bin, argvFile := fakeSearchClient(t, "ok")
	query := `plan; rm -rf "$HOME" $(id) --scope other`
	got := realSearchReader(bin).Search(context.Background(), "/work/projects/gadget", query)
	if got.Status != mirror.CairnHits || len(got.Hunks) != 1 || got.Hunks[0].Text != "hit" {
		t.Fatalf("answer %+v", got)
	}
	raw, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "search\n--json\n--repo\n/work/projects/gadget\n--\n" + query + "\n"
	if string(raw) != want {
		t.Fatalf("the client received\n%q\nwant\n%q", raw, want)
	}
}

func TestTheRealSearchRunnerReadsAnOldClientsStderr(t *testing.T) {
	bin, _ := fakeSearchClient(t, "old")
	if got := realSearchReader(bin).Search(context.Background(), "/work/projects/gadget", "q"); got.Status != mirror.CairnTooOld {
		t.Fatalf("an old client: %+v, want %s", got, mirror.CairnTooOld)
	}
}

func TestTheRealSearchRunnerBoundsWhatItReads(t *testing.T) {
	bin, _ := fakeSearchClient(t, "big")
	got := realSearchReader(bin).Search(context.Background(), "/work/projects/gadget", "q")
	if got.Status != mirror.CairnError || !strings.Contains(got.Detail, "more than 1048576 bytes") {
		t.Fatalf("a client past the cap: %+v", got)
	}
}
