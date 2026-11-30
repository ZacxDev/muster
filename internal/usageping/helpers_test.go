package usageping

import (
	"bytes"
	"log"
	"os"
	"sync"
)

func writeFile(path, s string) error { return os.WriteFile(path, []byte(s), 0o600) }

// syncBuf is a bytes.Buffer safe for a logger on another goroutine.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newLogger(b *syncBuf) *log.Logger { return log.New(b, "", 0) }
