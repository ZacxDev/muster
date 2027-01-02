package askq

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordRunAndLastRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "ask-last-run")
	at := time.Date(2031, 7, 9, 4, 17, 53, 0, time.FixedZone("x", 5*3600))
	RecordRun(path, at)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "2031-07-08T23:17:53Z\n" {
		t.Fatalf("stamp %q, want the UTC RFC 3339 line", b)
	}
	got, err := LastRun(path)
	if err != nil || !got.Equal(at) {
		t.Fatalf("LastRun = %v, %v; want %v", got, err, at)
	}
	// A later run replaces it, leaving no temporary file behind.
	RecordRun(path, at.Add(26*time.Hour))
	if got, _ := LastRun(path); !got.Equal(at.Add(26 * time.Hour)) {
		t.Fatalf("second stamp %v", got)
	}
	if ents, _ := os.ReadDir(filepath.Dir(path)); len(ents) != 1 {
		t.Fatalf("stamp dir holds %d entries, want 1", len(ents))
	}
	RecordRun("", at) // no path: nothing, no panic
	if _, err := LastRun(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("a missing stamp read as a time")
	}
	junk := filepath.Join(t.TempDir(), "junk")
	_ = os.WriteFile(junk, []byte("yesterday\n"), 0o600)
	if _, err := LastRun(junk); err == nil {
		t.Fatal("a stamp holding no time read as one")
	}
}
