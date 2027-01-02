package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPagePublishSendsTheBlocksAndFlags: `page publish` posts one JSON
// object to the page's versions route with the ordinary credential: the
// file's blocks as they are, and each flag only when given — quiet and
// always rolling, so a bare publish sends no notify and there is no rolling
// field at all.
func TestPagePublishSendsTheBlocksAndFlags(t *testing.T) {
	blocks := `[{"type":"markdown","text":"# Sign-ups\n\n42 today."}]`
	file := filepath.Join(t.TempDir(), "blocks.json")
	if err := os.WriteFile(file, []byte(blocks+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		args []string
		want map[string]any
	}{
		{"bare", nil, map[string]any{}},
		{"every flag", []string{"--title", "Sign-ups today", "--notify", "--if-version", "7"},
			map[string]any{"title": "Sign-ups today", "notify": true, "if_version": float64(7)}},
		{"a summary and a cover", []string{"--summary", "Where we are", "--cover", "asset:AAAAAAAAAAAAAAAAAAAAAA"},
			map[string]any{"summary": "Where we are", "cover": "asset:AAAAAAAAAAAAAAAAAAAAAA"}},
		{"a preview", []string{"--preview", "title", "--preview-video", "asset:BBBBBBBBBBBBBBBBBBBBBB"},
			map[string]any{"preview": "title", "preview_video": "asset:BBBBBBBBBBBBBBBBBBBBBB"}},
		{"an empty one is sent, to remove it", []string{"--summary", "", "--cover", "", "--preview", "", "--preview-video", ""},
			map[string]any{"summary": "", "cover": "", "preview": "", "preview_video": ""}},
		{"if-version 0 is still sent", []string{"--if-version", "0"}, map[string]any{"if_version": float64(0)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.json("POST /api/pages/412/versions", http.StatusCreated, `{"page_id":412,"version":8,"size":"1 KiB of 512 KiB"}`)
			got := h.runCLI(append([]string{"page", "publish", "412", "--blocks", file}, c.args...)...)
			if got.code != exitOK || !strings.Contains(got.stdout, `"version": 8`) {
				t.Fatalf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
			}
			rs := h.nonHealthRequests()
			if len(rs) != 1 || rs[0].method != http.MethodPost || rs[0].uri != "/api/pages/412/versions" ||
				rs[0].headers.Get("Content-Type") != "application/json" || rs[0].auth == "" {
				t.Fatalf("the request: %+v", rs)
			}
			var sent map[string]any
			if err := json.Unmarshal([]byte(rs[0].body), &sent); err != nil {
				t.Fatalf("the body is not JSON: %q", rs[0].body)
			}
			var raw map[string]json.RawMessage
			_ = json.Unmarshal([]byte(rs[0].body), &raw)
			if string(raw["blocks"]) != blocks {
				t.Fatalf("blocks sent %s; want the file's %s", raw["blocks"], blocks)
			}
			delete(sent, "blocks")
			if len(sent) != len(c.want) {
				t.Fatalf("fields %v; want exactly %v", sent, c.want)
			}
			for k, v := range c.want {
				if sent[k] != v {
					t.Fatalf("%s = %v; want %v (body %s)", k, sent[k], v, rs[0].body)
				}
			}
		})
	}
}

// TestPagePublishChangesThePreviewWithoutBlocks: with no --blocks, only what
// the flags name is sent; with nothing to change, --blocks is required.
func TestPagePublishChangesThePreviewWithoutBlocks(t *testing.T) {
	h := newHarness(t)
	h.json("POST /api/pages/412/versions", http.StatusCreated, `{"page_id":412,"version":8}`)
	got := h.runCLI("page", "publish", "412", "--cover", "asset:AAAAAAAAAAAAAAAAAAAAAA", "--preview-video", "asset:BBBBBBBBBBBBBBBBBBBBBB")
	rs := h.nonHealthRequests()
	if got.code != exitOK || len(rs) != 1 || rs[0].body != `{"cover":"asset:AAAAAAAAAAAAAAAAAAAAAA","preview_video":"asset:BBBBBBBBBBBBBBBBBBBBBB"}` {
		t.Fatalf("exit %d, stderr %q, sent %+v", got.code, got.stderr, rs)
	}
	for _, args := range [][]string{{"--notify"}, {"--title", "New"}, {"--if-version", "3"}, {"--blocks", "", "--cover", ""}} {
		h := newHarness(t)
		if got := h.runCLI(append([]string{"page", "publish", "412"}, args...)...); got.code != exitUsage || len(h.nonHealthRequests()) != 0 || !strings.Contains(got.stderr, "--blocks is required") {
			t.Errorf("%v: exit %d, %q", args, got.code, got.stderr)
		}
	}
}

// TestPagePublishExitCodes: the server's refusals are the CLI's codes — a
// stale if_version (409, error_code stale_version) is 5, a rolling page with
// nothing to drop (409, error_code page_full) is 14, the hook token's 403 is 3, a
// page that is not yours (404) is 4 — and blocks that are not JSON, or a bad
// id, are refused before any request (2).
func TestPagePublishExitCodes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "blocks.json")
	if err := os.WriteFile(file, []byte(`[{"type":"markdown","text":"x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		status int
		body   string
		want   int
	}{
		{http.StatusConflict, `{"error":"if_version is 6, and the page's current version is 7: nothing was published","error_code":"stale_version","current_version":7}`, exitConflict},
		{http.StatusConflict, `{"error":"page 412 holds 1000 versions, the most a page may, and every older one is the current version or has a response","error_code":"page_full"}`, exitPageFull},
		{http.StatusForbidden, `{"error":"publishing a page's version over the API takes its owner's own personal API token"}`, exitAuth},
		{http.StatusNotFound, `{"error":"no such page"}`, exitNotFound},
	} {
		h := newHarness(t)
		h.json("POST /api/pages/412/versions", c.status, c.body)
		got := h.runCLI("page", "publish", "412", "--blocks", file, "--if-version", "6")
		if got.code != c.want {
			t.Errorf("%d: exit %d; want %d (stderr %q)", c.status, got.code, c.want, got.stderr)
		}
		if c.want == exitConflict && !strings.Contains(got.stderr, "current version is 7") {
			t.Errorf("409: stderr %q does not carry the server's sentence", got.stderr)
		}
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`[{"type":`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"page", "publish", "412", "--blocks", bad}, "is not JSON"},
		{[]string{"page", "publish", "x", "--blocks", file}, "is not a positive whole number"},
		{[]string{"page", "publish", "412"}, "--blocks is required"},
		// Every API publish rolls: there is no opt-out flag.
		{[]string{"page", "publish", "412", "--blocks", file, "--no-rolling"}, "unknown flag: --no-rolling"},
	} {
		h := newHarness(t)
		if got := h.runCLI(c.args...); got.code != exitUsage || len(h.nonHealthRequests()) != 0 || !strings.Contains(got.stderr, c.says) {
			t.Errorf("%v: exit %d with %d request(s), stderr %q; want the usage exit, none, and %q", c.args, got.code, len(h.nonHealthRequests()), got.stderr, c.says)
		}
	}
}

// TestPageAssetAddSendsTheFileAsItIs: `page asset add` posts the file's bytes
// as the body, typed by its extension (or --type), named by its own name (or
// --name), with the ordinary credential; an empty file and a bad id are
// refused before any request.
func TestPageAssetAddSendsTheFileAsItIs(t *testing.T) {
	dir := t.TempDir()
	js := filepath.Join(dir, "spin.js")
	if err := os.WriteFile(js, []byte("export const spin = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		args     []string
		ct, file string
	}{
		{"by extension", nil, "text/javascript", "spin.js"},
		{"--type and --name", []string{"--type", "text/plain", "--name", "notes.txt"}, "text/plain", "notes.txt"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.json("POST /api/pages/412/assets", http.StatusCreated, `{"asset_id":"AAAAAAAAAAAAAAAAAAAAAA","ref":"asset:AAAAAAAAAAAAAAAAAAAAAA"}`)
			got := h.runCLI(append([]string{"page", "asset", "add", "412", js}, c.args...)...)
			if got.code != exitOK || !strings.Contains(got.stdout, `"ref": "asset:AAAAAAAAAAAAAAAAAAAAAA"`) {
				t.Fatalf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
			}
			rs := h.nonHealthRequests()
			if len(rs) != 1 || rs[0].method != http.MethodPost || rs[0].uri != "/api/pages/412/assets?filename="+c.file ||
				rs[0].headers.Get("Content-Type") != c.ct || rs[0].body != "export const spin = 1;\n" || rs[0].auth == "" {
				t.Fatalf("the request: %+v", rs)
			}
		})
	}
	empty := filepath.Join(dir, "empty.js")
	_ = os.WriteFile(empty, nil, 0o600)
	for _, args := range [][]string{{"412", empty}, {"x", js}, {"0", js}} {
		h := newHarness(t)
		if got := h.runCLI(append([]string{"page", "asset", "add"}, args...)...); got.code != exitUsage || len(h.nonHealthRequests()) != 0 {
			t.Errorf("page asset add %v: exit %d with %d request(s)", args, got.code, len(h.nonHealthRequests()))
		}
	}
}
