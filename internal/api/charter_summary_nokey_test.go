package api

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// keylessCharterSum is the charter summarizer of an owner with no model key:
// every call answers focus.ErrNoKey, as the real one does before any request.
type keylessCharterSum struct{}

func (keylessCharterSum) SummarizeCharter(context.Context, int64, string) (string, error) {
	return "", focus.ErrNoKey
}
func (keylessCharterSum) CanSummarize(context.Context, int64) error { return focus.ErrNoKey }

// TestAPassWithNoKeyLogsOneLineNotOnePerType: an install with no model key and
// three officer types runs a charter summary pass. The log holds ONE line
// saying the owner has no key, and no "failed" line.
//
// 🔴 RED at origin/main: one "the summary of type … failed; its previous
// summary is kept" line per type, at every CharterSummaryNoKeyWait.
func TestAPassWithNoKeyLogsOneLineNotOnePerType(t *testing.T) {
	r := rdRig(t)
	sys := authz.System(context.Background())
	for _, k := range []string{"courier", "ledger"} {
		if err := r.store.PutType(sys, 1, builtin.Type{Key: k, Name: "N", Charter: "Keep the " + k + " tidy."}); err != nil {
			t.Fatal(err)
		}
	}
	r.s.ext.CharterSummarizer = keylessCharterSum{}
	var logs bytes.Buffer
	r.s.logger = log.New(&syncWriter{w: &logs}, "", 0)
	r.s.charterSummaryPass(context.Background())
	got := logs.String()
	if strings.Count(got, "has no model key") != 1 || strings.Contains(got, "failed") {
		t.Fatalf("log:\n%s\nwant one no-key line and no failure", got)
	}
}

// TestTheNoKeyNoteIsOncePerOwnerUntilASummaryIsWritten: across passes the
// missing key is said once per owner; another owner gets its own line; a
// written summary forgets the note, so a key removed later is said again; a
// real failure is still one line per type.
func TestTheNoKeyNoteIsOncePerOwnerUntilASummaryIsWritten(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{logger: log.New(&syncWriter{w: &logs}, "", 0)}
	job := func(owner int64, key string) builtin.CharterSummaryJob {
		return builtin.CharterSummaryJob{Owner: owner, Key: key, Version: 1}
	}
	s.logCharterSummaryPass(builtin.CharterSummaryPass{NoKey: []builtin.CharterSummaryJob{job(3, "a"), job(3, "b"), job(4, "c")}})
	s.logCharterSummaryPass(builtin.CharterSummaryPass{NoKey: []builtin.CharterSummaryJob{job(3, "a"), job(3, "b"), job(4, "c")}})
	if n3, n4 := strings.Count(logs.String(), "owner 3 has no model key"), strings.Count(logs.String(), "owner 4 has no model key"); n3 != 1 || n4 != 1 {
		t.Fatalf("owner 3 said %d times, owner 4 %d; want once each:\n%s", n3, n4, logs.String())
	}
	logs.Reset()
	s.logCharterSummaryPass(builtin.CharterSummaryPass{Written: []builtin.CharterSummaryJob{job(3, "a")}})
	s.logCharterSummaryPass(builtin.CharterSummaryPass{NoKey: []builtin.CharterSummaryJob{job(3, "a"), job(4, "c")},
		Failed: []builtin.CharterSummaryJob{job(5, "d"), job(5, "e")}})
	got := logs.String()
	if strings.Count(got, "owner 3 has no model key") != 1 || strings.Contains(got, "owner 4 has no model key") ||
		strings.Count(got, "failed; its previous summary is kept") != 2 {
		t.Fatalf("after a written summary and a real failure:\n%s", got)
	}
}
