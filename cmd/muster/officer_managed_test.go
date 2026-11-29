package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// `muster officer type put --managed-source` (a type managed in git,
// migration 0195): the flag sends managed_source with the charter read from
// the file, verbatim; leaving it out sends no managed_source (so an ordinary
// put never asks to mark a type); a blank one is a usage error and sends
// nothing. The 423 a managed type answers reaches the caller as a failure
// carrying the server's sentence.
func TestOfficerTypePutManagedSource(t *testing.T) {
	const charter = "Scout the queue.\nNever post.\n"
	const source = "example-org/charters:officers/scout.md"
	bodyOf := func(t *testing.T, h *harness) map[string]any {
		t.Helper()
		reqs := h.nonHealthRequests()
		if len(reqs) != 1 {
			t.Fatalf("requests: %+v; want one", reqs)
		}
		var b map[string]any
		if err := json.Unmarshal([]byte(reqs[0].body), &b); err != nil {
			t.Fatalf("body %q: %v", reqs[0].body, err)
		}
		return b
	}

	h := newHarness(t)
	h.json("PUT /api/officers/types/scout", http.StatusOK, `{"key":"scout","charter_version":2,"managed":true}`)
	if res := h.runCLIStdin(strings.NewReader(charter), "officer", "type", "put", "scout", "--name", "Scout", "--charter-file", "-", "--managed-source", source); res.code != 0 {
		t.Fatalf("put --managed-source: exit %d, %s", res.code, res.stderr)
	}
	if b := bodyOf(t, h); b["managed_source"] != source || b["charter"] != charter || b["name"] != "Scout" {
		t.Fatalf("put --managed-source sent %v", b)
	}

	h = newHarness(t)
	h.json("PUT /api/officers/types/scout", http.StatusOK, `{"key":"scout","charter_version":2}`)
	if res := h.runCLIStdin(strings.NewReader(charter), "officer", "type", "put", "scout", "--charter-file", "-"); res.code != 0 {
		t.Fatalf("put: exit %d, %s", res.code, res.stderr)
	}
	if b := bodyOf(t, h); len(b) != 2 || b["charter"] != charter {
		t.Fatalf("a put with no --managed-source sent %v; want name and charter only", b)
	}

	h = newHarness(t)
	if res := h.runCLIStdin(strings.NewReader(charter), "officer", "type", "put", "scout", "--charter-file", "-", "--managed-source", "  "); res.code != exitUsage || !strings.Contains(res.stderr, "--managed-source is empty") {
		t.Fatalf("a blank --managed-source: exit %d, %q; want %d", res.code, res.stderr, exitUsage)
	}
	if reqs := h.nonHealthRequests(); len(reqs) != 0 {
		t.Fatalf("a blank --managed-source sent %+v", reqs)
	}

	h = newHarness(t)
	const refusal = "officer type scout is managed in git at " + source + "; change it there"
	h.json("PUT /api/officers/types/scout", http.StatusLocked, `{"error":"`+refusal+`","code":"managed","managed":true,"managed_source":"`+source+`"}`)
	res := h.runCLIStdin(strings.NewReader("A hand edit."), "officer", "type", "put", "scout", "--charter-file", "-")
	if res.code == 0 || !strings.Contains(res.stderr+res.stdout, refusal) {
		t.Fatalf("a put of a managed type: exit %d, stdout %q stderr %q; want a failure naming the source", res.code, res.stdout, res.stderr)
	}
}
