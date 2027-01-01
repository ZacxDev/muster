package podstatetest

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMissingPerlIsSaid: in the same words by every test that needs it.
func TestMissingPerlIsSaid(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if got := missing(); got != "perl is needed to run this test: install it" {
		t.Errorf("without perl: %q", got)
	}
	if err := os.WriteFile(filepath.Join(bin, "perl"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := missing(); got != "" {
		t.Errorf("with perl: %q", got)
	}
}
