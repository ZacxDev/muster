// Package atomicfile writes a whole file so that no reader ever sees half of
// it: a temp file unique to this write, in the same directory, 0600 from
// creation, synced, then renamed into place. Concurrent writers never
// interleave — the file is always one whole write, the last one's.
//
// The ONE such writer muster-mirror has: the hook config (`muster-mirror
// ask`'s record) goes through it.
package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
)

// Write replaces path with b, mode 0600. An error names path, never only the
// temp file, whose name means nothing to whoever reads it.
func Write(path string, b []byte) error {
	if err := replace(path, b); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func replace(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp") // 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = fill(f, b)
	if err == nil {
		err = os.Chmod(tmp, 0o600)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// fill writes b to f, syncs it and closes it.
func fill(f *os.File, b []byte) (err error) {
	defer func() { err = f.Close() }()
	if _, err := f.Write(b); err != nil {
		return err
	}
	return f.Sync()
}
