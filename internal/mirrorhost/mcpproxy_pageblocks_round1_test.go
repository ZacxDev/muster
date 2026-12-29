package mirrorhost

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// blocks_path, audit round 1: a call routed to another muster instance by its
// instance argument has its file read HERE first, as the primary's call does.

// TestARoutedCallsBlocksPathIsReadHereFirst: page_create with instance "la"
// reaches la with blocks holding the file's contents and no blocks_path; a
// refusal (a path outside) is the call's tool error and reaches no instance.
// Red before: the call went to la with blocks_path, which la cannot read.
func TestARoutedCallsBlocksPathIsReadHereFirst(t *testing.T) {
	page := tool("page_create", "title!", "blocks", "blocks_path")
	primary := newFakeInstance(t, []map[string]any{page}, []map[string]any{page}, true)
	la := newFakeInstance(t, nil, []map[string]any{page}, true)
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "page.json"), []byte(fileBlocks), 0o600); err != nil {
		t.Fatal(err)
	}
	p := proxyFor(primary.srv.URL)
	p.Primary = "default"
	p.Extras = []MCPInstance{{Name: "la", URL: la.srv.URL, Token: laToken}}
	p.Windows = attachWindows{}
	p.Cwd = func(pid int) (string, bool) { return cwd, pid == attachPID }

	texts, isErr := callResult(t, postBody(t, p, attachCaller, callBody("page_create", map[string]any{"instance": "la", "title": "T", "blocks_path": "page.json"})))
	if isErr {
		t.Fatalf("the routed call: %v", texts)
	}
	calls := la.calls()
	if len(calls) != 1 {
		t.Fatalf("la got %d calls", len(calls))
	}
	args := forwardedArgs(t, calls[0].Body)
	if _, still := args["blocks_path"]; still {
		t.Errorf("blocks_path reached la: %s", calls[0].Body)
	}
	if string(args["blocks"]) != fileBlocks {
		t.Errorf("la got blocks %s, want the file's contents", args["blocks"])
	}
	if len(primary.calls()) != 0 {
		t.Errorf("the primary got a call meant for la")
	}

	w := postBody(t, p, attachCaller, callBody("page_create", map[string]any{"instance": "la", "title": "T", "blocks_path": "../x.json"}))
	if w.Code != http.StatusOK || !strings.Contains(toolErrorText(t, w), "outside your workspace") {
		t.Errorf("a routed path outside: %d %s", w.Code, w.Body)
	}
	if len(la.calls()) != 1 {
		t.Errorf("a refused routed call reached la")
	}
}
