package main

import (
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestContentSetPutSendsTheFileUnchanged: `content-set put` posts the file's
// bytes exactly (no re-encoding: the server decides what it accepts), typed
// JSON, to the plugin's route, with the ordinary credential.
func TestContentSetPutSendsTheFileUnchanged(t *testing.T) {
	h := newHarness(t)
	h.json("POST /api/plugins/example-relay/content-sets", http.StatusCreated, `{"id":3,"status":"pending"}`)
	file := filepath.Join(t.TempDir(), "set.json")
	const set = `{"officer":"marketing:main",  "title":"Posts","entries":[{"key":"d-001"}], "unknown_field": 1}`
	if err := os.WriteFile(file, []byte(set), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := h.runCLI("content-set", "put", "example-relay", "--file", file); got.code != exitOK {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	rs := h.nonHealthRequests()
	if len(rs) != 1 || rs[0].body != set || rs[0].headers.Get("Content-Type") != "application/json" || rs[0].auth == "" {
		t.Fatalf("the request: %+v; want the file's bytes exactly, typed application/json, with the token", rs)
	}
}

// TestContentSetMediaSendsTheFilesInOrder: `content-set media` sends one
// multipart "media" part per file, in the order given, each with its bytes.
func TestContentSetMediaSendsTheFilesInOrder(t *testing.T) {
	h := newHarness(t)
	h.json("POST /api/content-entries/412/media", http.StatusOK, `{"id":412}`)
	dir := t.TempDir()
	var files []string
	for _, f := range []struct{ name, data string }{{"cover.jpg", "first"}, {"slide-1.jpg", "second"}, {"slide-2.jpg", "third"}} {
		p := filepath.Join(dir, f.name)
		if err := os.WriteFile(p, []byte(f.data), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
	}
	if got := h.runCLI(append([]string{"content-set", "media", "412"}, files...)...); got.code != exitOK {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	rs := h.nonHealthRequests()
	if len(rs) != 1 {
		t.Fatalf("%d requests; want 1", len(rs))
	}
	mt, params, err := mime.ParseMediaType(rs[0].headers.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		t.Fatalf("Content-Type %q (%v); want multipart/form-data", rs[0].headers.Get("Content-Type"), err)
	}
	mr := multipart.NewReader(strings.NewReader(rs[0].body), params["boundary"])
	var got []string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(part)
		got = append(got, part.FormName()+"="+string(b))
	}
	if want := "media=first,media=second,media=third"; strings.Join(got, ",") != want {
		t.Fatalf("parts %v; want %s", got, want)
	}
	if got := h.runCLI("content-set", "media", "x", files[0]); got.code != exitUsage {
		t.Errorf("a non-numeric entry id: exit %d; want the usage exit", got.code)
	}
}
