package askq

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// THE LAST-RUN STAMP: `muster-mirror ask` writes the time it last ran to a
// small file (mirrorpath.AskLastRunFile), so `muster doctor` can tell that a
// PreToolUse hook WRAPPING it (a gate script that calls `muster-mirror ask`
// itself) really runs it — the settings file alone names only the wrapper.
//
// 🔴 THE STAMP NEVER COSTS THE HOOK ANYTHING: RecordRun reports no error,
// prints nothing, and a failed write leaves the hook exactly as it was.

// RecordRun writes now to path as one RFC 3339 line, creating its directory.
// It replaces the file whole (a temporary file renamed over it), so a reader
// never sees half a stamp. Every error is ignored; "" writes nothing.
func RecordRun(path string, now time.Time) {
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".ask-last-run-*")
	if err != nil {
		return
	}
	_, werr := f.WriteString(now.UTC().Format(time.RFC3339) + "\n")
	cerr := f.Close()
	if werr != nil || cerr != nil || os.Rename(f.Name(), path) != nil {
		_ = os.Remove(f.Name())
	}
}

// LastRun is the time RecordRun last wrote to path. An error when there is no
// stamp, or it does not hold one.
func LastRun(path string) (time.Time, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
}
