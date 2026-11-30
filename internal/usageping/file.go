package usageping

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/atomicfile"
	"github.com/ZacxDev/muster/internal/mirrorpath"
)

// File is muster-mirror's Store: a small JSON file (mode 0600) in its config
// directory (mirrorpath.DefaultUsagePingFile), holding the install id and the
// last attempt. A missing or unreadable file starts a new install id.
type File struct {
	Path string

	mu sync.Mutex
}

// fileState is the file's content.
type fileState struct {
	InstallID string    `json:"install_id"`
	LastSent  time.Time `json:"last_sent,omitzero"`
}

func (f *File) read() (fileState, error) {
	var s fileState
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if json.Unmarshal(b, &s) != nil || !ValidInstallID(s.InstallID) {
		return fileState{}, nil
	}
	return s, nil
}

func (f *File) write(s fileState) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return atomicfile.Write(f.Path, append(b, '\n'))
}

// errRealConfig refuses a test binary's read or write of the user's real
// muster-mirror state file.
var errRealConfig = errors.New("usageping: a test binary never touches the default state file (" + mirrorpath.UsagePingFileName + " in the user's config directory)")

// guard is the File side of "a test never touches the real machine", like
// SendOnce's refusal of the real collector: under `go test`, the default
// path (mirrorpath.DefaultUsagePingFile, resolved from the PROCESS's own
// HOME / XDG_CONFIG_HOME, which an injected getenv does not change) is
// refused. A test uses a t.TempDir() path.
func (f *File) guard() error {
	if testing.Testing() && f.Path != "" && f.Path == mirrorpath.DefaultUsagePingFile() {
		return errRealConfig
	}
	return nil
}

// Load implements Store.
func (f *File) Load(context.Context) (State, error) {
	if err := f.guard(); err != nil {
		return State{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.read()
	if err != nil {
		return State{}, err
	}
	if s.InstallID == "" {
		s = fileState{InstallID: NewInstallID()}
		if err := f.write(s); err != nil {
			return State{}, err
		}
	}
	return State{InstallID: s.InstallID, LastSent: s.LastSent}, nil
}

// MarkSent implements Store.
func (f *File) MarkSent(_ context.Context, t time.Time) error {
	if err := f.guard(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.read()
	if err != nil {
		return err
	}
	if s.InstallID == "" {
		s.InstallID = NewInstallID()
	}
	s.LastSent = t.UTC()
	return f.write(s)
}
