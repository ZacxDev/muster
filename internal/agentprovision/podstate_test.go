package agentprovision

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// TestAContainersAnswerIsBounded: past its limit a write fails, and nothing of
// it is held.
func TestAContainersAnswerIsBounded(t *testing.T) {
	c := capped{left: 10}
	if n, err := c.Write([]byte("0123456789")); n != 10 || err != nil {
		t.Fatalf("up to the limit: %d, %v", n, err)
	}
	if n, err := c.Write([]byte(strings.Repeat("x", 1<<20))); n != 0 || !errors.Is(err, errTooMuch) || !c.over {
		t.Fatalf("past the limit: %d, %v", n, err)
	}
	if c.held.String() != "0123456789" {
		t.Errorf("it holds %d bytes", c.held.Len())
	}
	// io.Copy asks its writer for ReadFrom: there is none to go around Write.
	var w io.Writer = &c
	if _, ok := w.(io.ReaderFrom); ok {
		t.Error("ReadFrom goes around the limit")
	}
	if _, ok := w.(io.StringWriter); ok {
		t.Error("WriteString goes around the limit")
	}
}
