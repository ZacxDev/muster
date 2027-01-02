package updatecheck

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestParseAcceptsOnlyReleaseNumbers: a release number, with or without its
// v, and nothing else — a pre-release, a build suffix, "dev", a leading zero,
// a fourth part, an empty part.
func TestParseAcceptsOnlyReleaseNumbers(t *testing.T) {
	for in, want := range map[string]string{"0.413.0": "0.413.0", "v0.413.0": "0.413.0", "12.0.7": "12.0.7", "v1.20.300": "1.20.300"} {
		v, ok := Parse(in)
		if !ok || v.String() != want {
			t.Errorf("Parse(%q) = %v, %v; want %s", in, v, ok, want)
		}
	}
	for _, in := range []string{"", "dev", "0.414.0-rc.1", "v0.414.0-beta", "0.413.0+abc", "0.413", "0.413.0.1", "00.413.0", "0.0413.0",
		"0..1", "x.y.z", " 0.413.0", "0.413.0\n", "V0.413.0", "vv0.413.0"} {
		if v, ok := Parse(in); ok {
			t.Errorf("Parse(%q) = %v, accepted; want refused", in, v)
		}
	}
}

// TestNewerComparesEachPartAsANumber: newer only when the latest is a
// strictly greater release; equal and older are not, and a "dev" or
// malformed side never is. The pairs differ in exactly one part each, and
// 0.9.0 → 0.10.0 catches a string comparison.
func TestNewerComparesEachPartAsANumber(t *testing.T) {
	for _, c := range []struct {
		cur, latest string
		want        bool
	}{
		{"0.413.0", "0.414.0", true},
		{"0.413.0", "0.413.1", true},
		{"0.413.0", "1.0.0", true},
		{"0.9.0", "0.10.0", true},
		{"0.413.0", "0.413.0", false},
		{"0.414.0", "0.413.0", false},
		{"0.413.2", "0.413.1", false},
		{"1.0.0", "0.999.999", false},
		{"0.10.0", "0.9.0", false},
		{"dev", "0.414.0", false},
		{"0.413.0", "", false},
		{"0.413.0", "0.414.0-rc.1", false},
		{"0.413.0", "garbage", false},
	} {
		if got := Newer(c.cur, c.latest); got != c.want {
			t.Errorf("Newer(%q, %q) = %v; want %v", c.cur, c.latest, got, c.want)
		}
	}
}

// TestLatestFromLocationReadsOnlyAReleaseTag: GitHub's redirect to a
// release's tag page is read; a pre-release tag (GitHub never redirects
// /latest to one, but a proxy or a stub could), the bare releases page (a
// repository with no release), and anything malformed are refused.
func TestLatestFromLocationReadsOnlyAReleaseTag(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/ZacxDev/muster/releases/tag/v0.413.0": "0.413.0",
		"https://github.com/ZacxDev/muster/releases/tag/0.7.12":   "0.7.12",
		"/ZacxDev/muster/releases/tag/v2.0.0":                     "2.0.0",
	} {
		got, err := LatestFromLocation(in)
		if err != nil || got != want {
			t.Errorf("LatestFromLocation(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "https://github.com/ZacxDev/muster/releases", "https://github.com/ZacxDev/muster/releases/tag/v0.414.0-rc.1",
		"https://github.com/ZacxDev/muster/releases/tag/nightly", "https://github.com/ZacxDev/muster/releases/tag/v0.413.0/extra",
		"https://github.com/ZacxDev/muster/tree/v0.413.0", "::not a url", "https://github.com/releases/tag/v0.413.0",
	} {
		if got, err := LatestFromLocation(in); !errors.Is(err, ErrNotARelease) {
			t.Errorf("LatestFromLocation(%q) = %q, %v; want ErrNotARelease", in, got, err)
		}
	}
}

// fakeGitHub answers the latest-release address with location (a 302), or
// with status when it is not 0; it records each request.
type fakeGitHub struct {
	mu       sync.Mutex
	reqs     []*http.Request
	location string
	status   int
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Clone(context.Background()))
	loc, st := f.location, f.status
	f.mu.Unlock()
	if st != 0 {
		w.WriteHeader(st)
		return
	}
	http.Redirect(w, r, loc, http.StatusFound)
}

func (f *fakeGitHub) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeGitHub) set(loc string, st int) {
	f.mu.Lock()
	f.location, f.status = loc, st
	f.mu.Unlock()
}

// TestACheckReadsTheRedirectWithoutFollowingIt: the answer is the redirect's
// target; the tag page itself is never fetched (one request), and Latest
// keeps it.
func TestACheckReadsTheRedirectWithoutFollowingIt(t *testing.T) {
	f := &fakeGitHub{location: "/ZacxDev/muster/releases/tag/v0.414.0"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &Checker{URL: srv.URL + "/ZacxDev/muster/releases/latest"}
	if err := c.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := c.Latest(); got != "0.414.0" {
		t.Fatalf("Latest() = %q; want 0.414.0", got)
	}
	if n := f.count(); n != 1 {
		t.Fatalf("%d requests; want exactly 1 (the redirect read, not followed)", n)
	}
	if c.CheckedAt().IsZero() {
		t.Error("CheckedAt is zero after a successful check")
	}
}

// TestTheRequestCarriesNothingAboutTheInstall pins the request's shape: a
// GET of exactly the configured path, no query, no body, and no header but
// the Go client's own (User-Agent, Accept-Encoding) — no cookie, no
// authorization, nothing of muster's.
func TestTheRequestCarriesNothingAboutTheInstall(t *testing.T) {
	f := &fakeGitHub{location: "/ZacxDev/muster/releases/tag/v0.414.0"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &Checker{URL: srv.URL + "/ZacxDev/muster/releases/latest"}
	if err := c.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := f.reqs[0]
	if r.Method != http.MethodGet || r.URL.Path != "/ZacxDev/muster/releases/latest" || r.URL.RawQuery != "" || r.ContentLength > 0 {
		t.Errorf("request %s %s?%s (length %d); want a plain GET of the latest-release path", r.Method, r.URL.Path, r.URL.RawQuery, r.ContentLength)
	}
	var names []string
	for k := range r.Header {
		names = append(names, k)
	}
	slices.Sort(names)
	if want := []string{"Accept-Encoding", "User-Agent"}; !slices.Equal(names, want) {
		t.Errorf("request headers %v; want exactly %v", names, want)
	}
	if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "Go-http-client/") {
		t.Errorf("User-Agent %q; want the Go client's own, naming nothing of this install", ua)
	}
}

// TestAFailureIsLoggedOnceAndKeepsTheLastAnswer: a check that fails (an
// error status, a malformed redirect, a pre-release tag) keeps the last
// release found and logs one line for the whole failing stretch; a success
// after it says so once.
func TestAFailureIsLoggedOnceAndKeepsTheLastAnswer(t *testing.T) {
	f := &fakeGitHub{location: "/ZacxDev/muster/releases/tag/v0.414.0"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	var buf bytes.Buffer
	c := &Checker{URL: srv.URL + "/latest", Logger: log.New(&buf, "", 0)}
	ctx := context.Background()
	if err := c.Check(ctx); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		loc string
		st  int
	}{{"", http.StatusServiceUnavailable}, {"/ZacxDev/muster/releases", 0}, {"/ZacxDev/muster/releases/tag/v0.415.0-rc.1", 0}, {"", http.StatusOK}} {
		f.set(bad.loc, bad.st)
		if err := c.Check(ctx); err == nil {
			t.Fatalf("a check against %+v succeeded", bad)
		}
		if got := c.Latest(); got != "0.414.0" {
			t.Fatalf("after a failed check Latest() = %q; want the last answer, 0.414.0", got)
		}
	}
	if n := strings.Count(buf.String(), "could not read the latest release"); n != 1 {
		t.Fatalf("logged %d failure lines over four failed checks; want 1:\n%s", n, buf.String())
	}
	f.set("/ZacxDev/muster/releases/tag/v0.415.0", 0)
	if err := c.Check(ctx); err != nil || c.Latest() != "0.415.0" {
		t.Fatalf("recovery: %v, Latest %q", err, c.Latest())
	}
	if n := strings.Count(buf.String(), "works again"); n != 1 {
		t.Fatalf("logged %d recovery lines; want 1:\n%s", n, buf.String())
	}
}

// TestRunChecksAfterItsFirstDelayThenEveryInterval: nothing before the first
// delay; then one check, then one per interval; nothing after ctx ends.
func TestRunChecksAfterItsFirstDelayThenEveryInterval(t *testing.T) {
	f := &fakeGitHub{location: "/ZacxDev/muster/releases/tag/v0.414.0"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &Checker{URL: srv.URL + "/latest", FirstDelay: 150 * time.Millisecond, Interval: 300 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	if n := f.count(); n != 0 {
		t.Fatalf("%d requests before the first delay; want 0", n)
	}
	deadline := time.Now().Add(5 * time.Second)
	for f.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if n := f.count(); n < 2 {
		t.Fatalf("%d requests; want the first check and at least one more", n)
	}
	after := f.count()
	time.Sleep(400 * time.Millisecond)
	if f.count() != after {
		t.Fatal("a check ran after Run returned")
	}
}

// TestATestBinaryNeverAsksTheRealGitHub: the default address is refused in a
// test binary, before any request.
func TestATestBinaryNeverAsksTheRealGitHub(t *testing.T) {
	c := &Checker{}
	if err := c.Check(context.Background()); !errors.Is(err, errTestBinary) {
		t.Fatalf("Check with the default address in a test binary: %v; want errTestBinary", err)
	}
}

// TestNotesURLNamesTheReleasesTag: the release page of a release number;
// nothing for anything else.
func TestNotesURLNamesTheReleasesTag(t *testing.T) {
	if got := NotesURL("0.413.0"); got != "https://github.com/ZacxDev/muster/releases/tag/v0.413.0" {
		t.Errorf("NotesURL = %q", got)
	}
	if got := NotesURL("dev"); got != "" {
		t.Errorf("NotesURL(dev) = %q; want empty", got)
	}
}

// TestBehindCountsOnlyWhatTheNumbersSay: the count is the difference of N in
// 0.N.0; anything the two numbers do not settle is no count, never a guess.
func TestBehindCountsOnlyWhatTheNumbersSay(t *testing.T) {
	for _, c := range []struct {
		have, latest string
		n            int
		ok           bool
	}{
		{"0.413.0", "0.414.0", 1, true},
		{"0.413.0", "v0.420.0", 7, true},
		{"0.413.2", "0.414.0", 1, true},
		{"0.9.0", "0.10.0", 1, true},
		{"0.413.0", "0.413.0", 0, false}, // the same
		{"0.414.0", "0.413.0", 0, false}, // older
		{"0.413.0", "0.413.1", 0, false}, // only a patch differs
		{"0.413.0", "0.415.3", 0, false}, // patches between, uncounted
		{"0.413.0", "1.0.0", 0, false},   // another major
		{"1.2.0", "1.4.0", 0, false},     // the rule is 0.N.0's
		{"dev", "0.414.0", 0, false},
		{"0.414.0-rc.1", "0.415.0", 0, false},
		{"0.413.0", "", 0, false},
	} {
		if n, ok := Behind(c.have, c.latest); n != c.n || ok != c.ok {
			t.Errorf("Behind(%q, %q) = %d, %v; want %d, %v", c.have, c.latest, n, ok, c.n, c.ok)
		}
	}
}
