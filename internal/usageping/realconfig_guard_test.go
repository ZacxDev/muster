package usageping

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirrorpath"
)

// TestATestBinaryNeverTouchesTheDefaultStateFile: under `go test`, File
// refuses mirrorpath.DefaultUsagePingFile() for Load and MarkSent and creates
// nothing, while any other path works (the positive control). The process's
// config dir is a temp dir here, so even a broken guard writes only there.
func TestATestBinaryNeverTouchesTheDefaultStateFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("HOME", tmp)
	def := mirrorpath.DefaultUsagePingFile()
	if !strings.HasPrefix(def, tmp) {
		t.Fatalf("instrument check FAILED: the default state file %q is not under the test's temp dir", def)
	}
	ctx := context.Background()
	if _, err := (&File{Path: def}).Load(ctx); !errors.Is(err, errRealConfig) {
		t.Fatalf("Load of the default path: %v, want errRealConfig", err)
	}
	if err := (&File{Path: def}).MarkSent(ctx, time.Now()); !errors.Is(err, errRealConfig) {
		t.Fatalf("MarkSent of the default path: %v, want errRealConfig", err)
	}
	if _, err := os.Stat(def); err == nil {
		t.Fatalf("the default state file %s was created", def)
	}
	if st, err := (&File{Path: filepath.Join(tmp, "elsewhere.json")}).Load(ctx); err != nil || !ValidInstallID(st.InstallID) {
		t.Fatalf("control, another path: %+v %v", st, err)
	}
}

// TestRunTouchesNoStoreWhenItWillNeverSend: Run aimed at the real collector
// from a test binary, or with its context already ended, returns without
// reading the Store (a read creates the install id).
func TestRunTouchesNoStoreWhenItWillNeverSend(t *testing.T) {
	st := &memStore{}
	// Bounded, so a broken guard fails here instead of waiting out the start
	// delay: Run reads the store before its first wait.
	tctx, tcancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer tcancel()
	(&Pinger{Store: st, Build: mirrorPayload, Delay: func() time.Duration { return time.Hour }}).Run(tctx)
	if st.st.InstallID != "" {
		t.Fatal("Run aimed at the real collector read the store")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	(&Pinger{Endpoint: "http://127.0.0.1:9/v1/ping", Store: st, Build: mirrorPayload}).Run(ctx)
	if st.st.InstallID != "" {
		t.Fatal("Run with an ended context read the store")
	}
}
