package mirrorhost

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// A PAGE'S BLOCKS FROM A FILE (mcpproxy_pageblocks.go): page_create's and
// page_update's blocks_path is read on this host, against the calling
// session's working directory, and the call is forwarded with blocks holding
// the file's contents. A refusal is the call's tool error, and nothing is
// forwarded.

func blocksCall(name string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	return string(b)
}

// blocksForwarded is the one forwarded call's arguments.
func blocksForwarded(t *testing.T, f *fakeMusterForAsk) map[string]json.RawMessage {
	t.Helper()
	if len(f.calls) != 1 {
		t.Fatalf("%d forwarded calls, want 1", len(f.calls))
	}
	var fwd struct {
		Params struct {
			Name      string                     `json:"name"`
			Arguments map[string]json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(f.calls[0]), &fwd); err != nil {
		t.Fatal(err)
	}
	return fwd.Params.Arguments
}

const fileBlocks = `[{"type":"markdown","text":"# Module A"},{"type":"review","id":"posts","items":[{"id":"tip-1","title":"Tip 1","body":"One"}]}]`

func TestABlocksFileIsReadFromTheSessionsWorkingDirectoryIntoBlocks(t *testing.T) {
	for _, tool := range []string{"page_create", "page_update"} {
		f, srv := newFakeMusterForAsk(t)
		cwd := t.TempDir()
		if err := os.MkdirAll(filepath.Join(cwd, "out"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, "out", "page.json"), []byte(fileBlocks), 0o600); err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"title": "Module A", "blocks_path": "out/page.json"}
		if tool == "page_update" {
			args = map[string]any{"page_id": 12, "blocks_path": filepath.Join(cwd, "out", "page.json")}
		}
		if w := postBody(t, attachProxy(srv.URL, cwd), attachCaller, blocksCall(tool, args)); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tool, w.Code, w.Body)
		}
		got := blocksForwarded(t, f)
		if _, still := got["blocks_path"]; still {
			t.Errorf("%s: blocks_path was forwarded: %s", tool, f.calls[0])
		}
		if string(got["blocks"]) != fileBlocks {
			t.Errorf("%s: blocks forwarded as %s, want the file's contents", tool, got["blocks"])
		}
		if tool == "page_create" && string(got["title"]) != `"Module A"` {
			t.Errorf("the title was not forwarded as it was: %s", got["title"])
		}
		if tool == "page_update" && string(got["page_id"]) != "12" {
			t.Errorf("page_id was not forwarded as it was: %s", got["page_id"])
		}
	}
}

func TestARefusedBlocksFileFailsTheCallAndNothingIsForwarded(t *testing.T) {
	parent := t.TempDir()
	cwd := filepath.Join(parent, "repo")
	if err := os.MkdirAll(filepath.Join(cwd, ".secret"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "page.json")
	write := func(p string, b []byte) {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(outside, []byte(fileBlocks))
	write(filepath.Join(cwd, ".secret", "page.json"), []byte(fileBlocks))
	write(filepath.Join(cwd, "ok.json"), []byte(fileBlocks))
	write(filepath.Join(cwd, "not.json"), []byte("# a markdown file, not JSON"))
	// One byte over the cap: a JSON string, so only its size is wrong.
	big := make([]byte, pages.MaxBlocksInputBytes+1)
	for i := range big {
		big[i] = ' '
	}
	big[0], big[len(big)-1] = '"', '"'
	write(filepath.Join(cwd, "big.json"), big)
	if err := os.Symlink(outside, filepath.Join(cwd, "link.json")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		tool string
		args map[string]any
		want string
	}{
		"both given":         {"page_create", map[string]any{"title": "T", "blocks_path": "ok.json", "blocks": json.RawMessage(fileBlocks)}, "give blocks or blocks_path, not both"},
		"a path outside":     {"page_create", map[string]any{"title": "T", "blocks_path": "../page.json"}, "outside your workspace"},
		"an absolute one":    {"page_update", map[string]any{"page_id": 3, "blocks_path": outside}, "outside your workspace"},
		"a symlink out":      {"page_create", map[string]any{"title": "T", "blocks_path": "link.json"}, "outside your workspace"},
		"a hidden directory": {"page_create", map[string]any{"title": "T", "blocks_path": ".secret/page.json"}, "hidden"},
		"a missing file":     {"page_create", map[string]any{"title": "T", "blocks_path": "gone.json"}, "cannot read gone.json"},
		"not JSON":           {"page_create", map[string]any{"title": "T", "blocks_path": "not.json"}, "it is not JSON"},
		"not a string":       {"page_create", map[string]any{"title": "T", "blocks_path": 7}, "blocks_path must be the file's path, a string"},
		"an over-cap file": {"page_update", map[string]any{"page_id": 3, "blocks_path": "big.json"},
			`big.json\": the file is 4097 KiB; blocks_path takes at most 4096 KiB (a version holds at most 2048 KiB of blocks as stored)`},
	}
	for name, c := range cases {
		f, srv := newFakeMusterForAsk(t)
		text := toolErrorText(t, postBody(t, attachProxy(srv.URL, cwd), attachCaller, blocksCall(c.tool, c.args)))
		if !strings.Contains(text, c.want) {
			t.Errorf("%s: %q, want %q", name, text, c.want)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s: %d call(s) forwarded", name, len(f.calls))
		}
	}
	// The control: the same cwd's good file is read and forwarded.
	f, srv := newFakeMusterForAsk(t)
	if w := postBody(t, attachProxy(srv.URL, cwd), attachCaller, blocksCall("page_create", map[string]any{"title": "T", "blocks_path": "ok.json"})); w.Code != http.StatusOK {
		t.Fatalf("control: %d %s", w.Code, w.Body)
	}
	if got := blocksForwarded(t, f); string(got["blocks"]) != fileBlocks {
		t.Errorf("control: forwarded %s", got["blocks"])
	}
}

// TestACallWithBlocksOrNeitherIsForwardedAsItWas: blocks_path absent, the
// proxy does nothing — blocks inline go on as they were, and a call with
// neither reaches muster, whose page tools refuse it ("blocks is required").
func TestACallWithBlocksOrNeitherIsForwardedAsItWas(t *testing.T) {
	for _, args := range []map[string]any{
		{"title": "T", "blocks": json.RawMessage(fileBlocks)},
		{"title": "T"},
		{"title": "T", "blocks_path": nil, "blocks": json.RawMessage(fileBlocks)},
	} {
		f, srv := newFakeMusterForAsk(t)
		body := blocksCall("page_create", args)
		if w := postBody(t, attachProxy(srv.URL, t.TempDir()), attachCaller, body); w.Code != http.StatusOK {
			t.Fatalf("%v: %d %s", args, w.Code, w.Body)
		}
		if len(f.calls) != 1 || f.calls[0] != body {
			t.Errorf("%v: forwarded %q, want the call as it was", args, f.calls)
		}
	}
	// Another tool's blocks_path is not this proxy's to read.
	f, srv := newFakeMusterForAsk(t)
	body := blocksCall("page_get", map[string]any{"page_id": 3, "blocks_path": "x.json"})
	if w := postBody(t, attachProxy(srv.URL, t.TempDir()), attachCaller, body); w.Code != http.StatusOK || len(f.calls) != 1 || f.calls[0] != body {
		t.Errorf("page_get with blocks_path: %d, forwarded %q", w.Code, f.calls)
	}
}
