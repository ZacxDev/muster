// Package updatecheck is muster-server's check for a newer release
// (docs/upgrading.md): about every six hours, and once shortly after it
// starts, one plain GET of GitHub's "latest release" address for
// ZacxDev/muster, whose redirect names the newest published release. The
// sidebar's More then says when a newer one is out (internal/api updates.go).
//
// 🔴 THE REQUEST IS THE WHOLE DISCLOSURE. Nothing about the install rides on
// it: no install id, no version, no header of muster's own, no query string,
// no cookie. GitHub sees that something at this address asked which release
// is newest — what any browser opening the releases page tells it. The
// request's shape is pinned by TestTheRequestCarriesNothingAboutTheInstall.
//
// 🔴 IT CAN NEVER HURT THE SERVER. Run is a background loop: no page or
// request waits on it, each attempt has a short timeout, a failure is logged
// once (until a later attempt succeeds) and simply retried at the next
// interval, and what the sidebar reads (Latest) is a copy in memory.
//
// It is ON by default and turned off by MUSTER_UPDATE_CHECK=off or by
// DO_NOT_TRACK (any value but 0/false): internal/cmd/server updatecheck.go
// decides, with the usage ping's own rule (usageping.Decide).
package updatecheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Repo is the repository whose releases are muster's.
const Repo = "ZacxDev/muster"

// LatestURL is GitHub's "latest release" address: it answers with a redirect
// to the newest release that is neither a draft nor a pre-release — the same
// address install.sh reads when it is not stamped with a release.
const LatestURL = "https://github.com/" + Repo + "/releases/latest"

// Interval is how often the check runs.
const Interval = 6 * time.Hour

// FirstDelay is how long after start the first check runs.
const FirstDelay = 2 * time.Minute

// requestTimeout bounds one check.
const requestTimeout = 10 * time.Second

// NotesURL is release v's page on GitHub (its notes), for a version as
// Parse reads it ("0.413.0" or "v0.413.0"); "" for anything else.
func NotesURL(v string) string {
	p, ok := Parse(v)
	if !ok {
		return ""
	}
	return "https://github.com/" + Repo + "/releases/tag/v" + p.String()
}

// Version is a release number: MAJOR.MINOR.PATCH.
type Version struct{ Major, Minor, Patch int }

// versionRE is a release number, with an optional leading v, and NOTHING
// after it: a pre-release ("0.414.0-rc.1") or a build suffix is not a
// release, and is refused.
var versionRE = regexp.MustCompile(`^v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// Parse reads a release number ("0.413.0" or "v0.413.0"). ok is false for
// anything else: "dev", a pre-release, a malformed string.
func Parse(s string) (Version, bool) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return Version{}, false
	}
	var v Version
	v.Major, _ = strconv.Atoi(m[1])
	v.Minor, _ = strconv.Atoi(m[2])
	v.Patch, _ = strconv.Atoi(m[3])
	return v, true
}

// String is v as "MAJOR.MINOR.PATCH".
func (v Version) String() string {
	return strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor) + "." + strconv.Itoa(v.Patch)
}

// Compare is -1, 0 or 1 as v is older than, the same as, or newer than o.
func (v Version) Compare(o Version) int {
	for _, d := range [][2]int{{v.Major, o.Major}, {v.Minor, o.Minor}, {v.Patch, o.Patch}} {
		switch {
		case d[0] < d[1]:
			return -1
		case d[0] > d[1]:
			return 1
		}
	}
	return 0
}

// Newer reports whether latest is a release newer than current. False when
// either is not a release number (a "dev" build is never told to update).
func Newer(current, latest string) bool {
	c, ok := Parse(current)
	if !ok {
		return false
	}
	l, ok := Parse(latest)
	return ok && l.Compare(c) > 0
}

// Behind is how many releases current is behind latest, and whether the two
// numbers say. Releases are 0.N.0 with N rising by one, so it is the
// difference of their N. ok is false when that would be a guess: either is
// not a release number (a "dev" build), latest is not newer, either is past
// major 0, or latest is a patch release (how many patches came between is not
// in the numbers).
func Behind(current, latest string) (n int, ok bool) {
	if !Newer(current, latest) {
		return 0, false
	}
	c, _ := Parse(current)
	l, _ := Parse(latest)
	if c.Major != 0 || l.Major != 0 || l.Patch != 0 {
		return 0, false
	}
	return l.Minor - c.Minor, true
}

// tagPathRE is the path GitHub's latest-release redirect points at.
var tagPathRE = regexp.MustCompile(`^/[^/]+/[^/]+/releases/tag/([^/]+)$`)

// ErrNotARelease is a redirect that names no release number.
var ErrNotARelease = errors.New("the latest-release redirect names no release number")

// LatestFromLocation is the release a latest-release redirect's Location
// names ("https://github.com/ZacxDev/muster/releases/tag/v0.413.0" is
// "0.413.0"), or ErrNotARelease: a pre-release tag, a malformed one, or any
// other address.
func LatestFromLocation(loc string) (string, error) {
	u, err := url.Parse(loc)
	if err != nil {
		return "", ErrNotARelease
	}
	m := tagPathRE.FindStringSubmatch(u.Path)
	if m == nil {
		return "", ErrNotARelease
	}
	v, ok := Parse(m[1])
	if !ok {
		return "", ErrNotARelease
	}
	return v.String(), nil
}

// Checker asks for the latest release about every Interval.
type Checker struct {
	// URL is the latest-release address; "" is LatestURL.
	URL string
	// Client is the HTTP client; nil is one with a short timeout that does
	// not follow the redirect (the redirect IS the answer).
	Client *http.Client
	// Logger gets one line when a check starts failing, and one when it
	// succeeds again.
	Logger *log.Logger
	// Interval and FirstDelay override the defaults (tests).
	Interval, FirstDelay time.Duration
	// Now is the clock; nil is the real one.
	Now func() time.Time

	mu      sync.Mutex
	latest  string
	checked time.Time
	failing bool
}

// errTestBinary refuses a check from a test binary to the real GitHub.
var errTestBinary = errors.New("updatecheck: a test binary never asks " + LatestURL)

func (c *Checker) url() string {
	if c.URL == "" {
		return LatestURL
	}
	return c.URL
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Latest is the newest release the last successful check found ("" before
// one has).
func (c *Checker) Latest() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.latest
}

// CheckedAt is when the last successful check ran (zero before one has).
func (c *Checker) CheckedAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checked
}

// Run checks FirstDelay after it starts, then every Interval, until ctx ends.
func (c *Checker) Run(ctx context.Context) {
	if (testing.Testing() && c.url() == LatestURL) || ctx.Err() != nil {
		return
	}
	wait := c.FirstDelay
	if wait <= 0 {
		wait = FirstDelay
	}
	every := c.Interval
	if every <= 0 {
		every = Interval
	}
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		_ = c.Check(ctx)
		wait = every
	}
}

// Check asks once and keeps the answer. A failure keeps the last answer,
// and is logged only when it follows a success (or is the first attempt).
func (c *Checker) Check(ctx context.Context) error {
	v, err := c.ask(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		if ctx.Err() == nil && !c.failing && c.Logger != nil {
			c.Logger.Printf("update check: could not read the latest release (retried every %s; docs/upgrading.md): %v", c.every(), err)
		}
		c.failing = true
		return err
	}
	if c.failing && c.Logger != nil {
		c.Logger.Printf("update check: reading the latest release works again (%s)", v)
	}
	c.failing = false
	c.latest, c.checked = v, c.now()
	return nil
}

func (c *Checker) every() time.Duration {
	if c.Interval > 0 {
		return c.Interval
	}
	return Interval
}

// ask is one plain GET of the latest-release address: the release its
// redirect names.
func (c *Checker) ask(ctx context.Context) (string, error) {
	if testing.Testing() && c.url() == LatestURL {
		return "", errTestBinary
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, c.url(), nil)
	if err != nil {
		return "", err
	}
	hc := c.Client
	if hc == nil {
		hc = &http.Client{Timeout: requestTimeout}
	}
	// The redirect is the answer: it is read, never followed.
	cl := *hc
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 3 {
		return "", fmt.Errorf("%s answered %s, not a redirect to the latest release", c.url(), resp.Status)
	}
	return LatestFromLocation(resp.Header.Get("Location"))
}
