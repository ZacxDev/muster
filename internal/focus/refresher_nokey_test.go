package focus

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"
	"time"
)

// switchableKey is a summarizer whose owner has a key only while has is true.
type switchableKey struct {
	fakeSummarizer
	has bool
}

func (s *switchableKey) CanSummarize(context.Context, int64) error {
	if s.has {
		return nil
	}
	return ErrNoKey
}

// TestNoKeyIsASkipLoggedOncePerOwnerNotPerSession: an owner with no OpenRouter
// key is a configuration, not a failure. Over two passes of three sessions the
// log holds ONE line naming the owner's missing key and the two pass lines,
// which count the sessions as no-key, not failed; each session's row still
// records the reason (the card's focus_problem). Once a key is seen the note is
// forgotten, so a key removed later is said again — once.
//
// Regression: origin/main logged "refresh failed: focus: no OpenRouter key for
// this owner" once per session per pass and counted every one as failed.
func TestNoKeyIsASkipLoggedOncePerOwnerNotPerSession(t *testing.T) {
	base := time.Now().Truncate(time.Minute)
	r, st, src, _, now := skipFixture(base)
	sm := &switchableKey{fakeSummarizer: fakeSummarizer{sum: Summary{Title: "Reworking the parser", Description: "Splitting the lexer out."}}}
	r.Summarizer = sm
	var buf bytes.Buffer
	r.Logger = log.New(&buf, "", 0)
	subs := []Subject{AgentSubject(1), AgentSubject(2), MirrorSubject("m3")}
	for i, s := range subs {
		src.tails[s] = []Entry{{Role: "user", Text: "work " + s.Key}}
		src.cands = append(src.cands, Candidate{Subject: s, ActiveAt: base.Add(-time.Duration(i+1) * time.Minute)})
	}
	for i := 0; i < 2; i++ {
		*now = base.Add(time.Duration(i) * 15 * time.Minute)
		if err := r.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	note := "focus: owner 1 has no OpenRouter key: its sessions get no focus until one is added (each pass counts them as no-key; said once)\n"
	line := "focus: pass: owners=1 candidates=3 skipped=0 deferred=0 updated=0 unchanged=0 empty=0 failed=0 no-key=3 rate-limited=false\n"
	if got, want := buf.String(), note+line+line; got != want {
		t.Fatalf("log:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range subs {
		if st.errs[s] != ReasonNoKey {
			t.Fatalf("%s recorded %q, want %q", s, st.errs[s], ReasonNoKey)
		}
	}
	if len(src.reads) != 0 || sm.calls != 0 {
		t.Fatalf("reads=%v calls=%d with no key", src.reads, sm.calls)
	}

	// A key is added (one refresh sees it), then removed: said once again.
	sm.has = true
	*now = base.Add(time.Hour)
	if _, err := r.Refresh(context.Background(), 1, subs[0]); err != nil {
		t.Fatal(err)
	}
	sm.has = false
	buf.Reset()
	*now = base.Add(2 * time.Hour)
	if err := r.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Count(buf.String(), note) != 1 || strings.Contains(buf.String(), "refresh failed") {
		t.Fatalf("after a key came and went, log:\n%s", buf.String())
	}
}

// TestARealFailureStillLogsPerSession: the no-key rule is narrow — an owner
// WITH a key whose summarizer fails still logs each session's failure and
// counts it as failed. (An invariant guard: origin/main did this too.)
func TestARealFailureStillLogsPerSession(t *testing.T) {
	base := time.Now().Truncate(time.Minute)
	r, _, src, _, _ := skipFixture(base)
	sm := &switchableKey{has: true, fakeSummarizer: fakeSummarizer{err: errors.New("provider exploded")}}
	r.Summarizer = sm
	var buf bytes.Buffer
	r.Logger = log.New(&buf, "", 0)
	for i, s := range []Subject{AgentSubject(1), AgentSubject(2)} {
		src.tails[s] = []Entry{{Role: "user", Text: "work " + s.Key}}
		src.cands = append(src.cands, Candidate{Subject: s, ActiveAt: base.Add(-time.Duration(i+1) * time.Minute)})
	}
	if err := r.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), "refresh failed: provider exploded"); n != 2 {
		t.Fatalf("%d per-session failure lines, want 2:\n%s", n, buf.String())
	}
	if !strings.Contains(buf.String(), " failed=2 ") || strings.Contains(buf.String(), "has no OpenRouter key") {
		t.Fatalf("pass line:\n%s", buf.String())
	}
}
