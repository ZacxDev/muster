package githubapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// PULL-REQUEST STATE (PullRequestState), against the fake GitHub, whose every
// repository is PRIVATE: a pull request is a 404 to a token not minted with
// pull_requests read for that repository, as on GitHub. Fixtures are invented
// (example-org/widget, numbers distinct per case).

const (
	mergedBody   = `{"number":11,"state":"closed","merged":true}`
	unmergedBody = `{"number":12,"state":"closed","merged":false}`
	openBody     = `{"number":13,"state":"open","merged":false}`
)

func TestPullRequestStateReadsClosedMergedUnmergedAndOpen(t *testing.T) {
	app, f, _ := newTestApp(t)
	f.setPull("example-org/widget", 11, pull{body: mergedBody})
	f.setPull("example-org/widget", 12, pull{body: unmergedBody})
	f.setPull("example-org/widget", 13, pull{body: openBody})
	for _, tc := range []struct {
		n    int64
		want PRState
	}{
		{11, PRState{State: "closed", Merged: true}},
		{12, PRState{State: "closed", Merged: false}},
		{13, PRState{State: "open", Merged: false}},
	} {
		got, err := app.PullRequestState(context.Background(), "example-org/widget", tc.n)
		if err != nil || got != tc.want {
			t.Fatalf("#%d: %+v, %v; want %+v", tc.n, got, err, tc.want)
		}
	}
}

// 🔴 REGRESSION (audit of #417, 🟡-1): the read's token must carry
// pull_requests read for THAT repository only. The listing token (metadata
// read) gets a 404 for a private repository's pull request, so a read made
// with it fails — and the feature is inert for every private repository.
func TestPullRequestStateMintsARepoScopedPullRequestsReadToken(t *testing.T) {
	app, f, _ := newTestApp(t)
	f.setPull("example-org/widget", 11, pull{body: mergedBody})
	if _, err := app.PullRequestState(context.Background(), "example-org/widget", 11); err != nil {
		t.Fatalf("read: %v", err)
	}
	ms := f.mintsSoFar()
	if len(ms) != 1 {
		t.Fatalf("%d mint(s); want 1", len(ms))
	}
	var body struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(ms[0].body), &body); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body.Repositories, []string{"widget"}) {
		t.Errorf("mint repositories %v; want exactly [widget]", body.Repositories)
	}
	if want := map[string]string{"metadata": "read", "pull_requests": "read"}; !reflect.DeepEqual(body.Permissions, want) {
		t.Errorf("mint permissions %v; want exactly %v", body.Permissions, want)
	}
	// Cached: a second read of the same repository mints nothing more.
	if _, err := app.PullRequestState(context.Background(), "example-org/widget", 11); err != nil {
		t.Fatal(err)
	}
	if n := len(f.mintsSoFar()); n != 1 {
		t.Fatalf("%d mints after a second read; want the token reused (1)", n)
	}
}

// The fleet digest's read (internal/api fleet_read.go): the head commit and
// when a closed pull request was closed, as GitHub names them, and its title
// (the morning report's merged line). A head that is
// not a full hex commit id is left out, and an open pull request carries no
// closed time even when the body names one. Invented values, pairwise distinct.
func TestPullRequestStateCarriesTheHeadAndTheClosedTime(t *testing.T) {
	app, f, _ := newTestApp(t)
	const head = "0123456789abcdef0123456789abcdef01234567"
	f.setPull("example-org/widget", 21, pull{body: `{"number":21,"state":"closed","merged":true,"head":{"sha":"` + head + `"},"closed_at":"2000-01-02T03:04:05Z","title":"Teach the widget to whistle"}`})
	f.setPull("example-org/widget", 22, pull{body: `{"number":22,"state":"open","merged":false,"head":{"sha":"not-a-sha"},"closed_at":"2000-01-03T03:04:05Z"}`})
	for _, tc := range []struct {
		n    int64
		want PRState
	}{
		{21, PRState{State: "closed", Merged: true, HeadSHA: head, ClosedAt: time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC), Title: "Teach the widget to whistle"}},
		{22, PRState{State: "open"}},
	} {
		got, err := app.PullRequestState(context.Background(), "example-org/widget", tc.n)
		if err != nil || got != tc.want {
			t.Fatalf("#%d: %+v, %v; want %+v", tc.n, got, err, tc.want)
		}
	}
}

func TestPullRequestStateFailuresAreErrors(t *testing.T) {
	app, f, _ := newTestApp(t)
	f.setPull("example-org/widget", 21, pull{status: http.StatusBadGateway, body: `{"message":"Server Error"}`})
	f.setPull("example-org/widget", 22, pull{body: `{"number":22,"state":"","merged":false}`})
	for _, tc := range []struct {
		name, repo string
		n          int64
	}{
		{"404", "example-org/widget", 20},
		{"5xx", "example-org/widget", 21},
		{"no state", "example-org/widget", 22},
		{"no installation", "other-org/widget", 1},
	} {
		got, err := app.PullRequestState(context.Background(), tc.repo, tc.n)
		if err == nil {
			t.Errorf("%s: %+v, nil error; want an error", tc.name, got)
		}
	}
}

// The caller's deadline bounds the read: a GitHub that answers late is an
// error well before its answer would arrive.
func TestPullRequestStateHonoursTheDeadline(t *testing.T) {
	app, f, _ := newTestApp(t)
	f.setPull("example-org/widget", 31, pull{body: mergedBody, delay: 3 * time.Second})
	// Mint first, so the deadline below covers the pull read itself.
	f.setPull("example-org/widget", 30, pull{body: openBody})
	if _, err := app.PullRequestState(context.Background(), "example-org/widget", 30); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := app.PullRequestState(ctx, "example-org/widget", 31)
	if err == nil {
		t.Fatal("a read past the deadline returned no error")
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("the read took %s; want it cut at the 150ms deadline", el)
	}
}

// 🟢 (audit of #417): a mint in progress elsewhere is not waited for — the
// read fails at once with ErrMintBusy, so the caller's deadline holds.
func TestPullRequestStateDoesNotWaitForABusyMintLock(t *testing.T) {
	app, f, _ := newTestApp(t)
	f.setPull("example-org/widget", 41, pull{body: mergedBody})
	app.mintMu.Lock()
	start := time.Now()
	_, err := app.PullRequestState(context.Background(), "example-org/widget", 41)
	app.mintMu.Unlock()
	if !errors.Is(err, ErrMintBusy) {
		t.Fatalf("err %v; want ErrMintBusy", err)
	}
	if el := time.Since(start); el > time.Second {
		t.Fatalf("waited %s on the busy lock", el)
	}
	// Control: with the lock free, the same read succeeds.
	if got, err := app.PullRequestState(context.Background(), "example-org/widget", 41); err != nil || got.State != "closed" {
		t.Fatalf("control: %+v, %v", got, err)
	}
}

// PullRequestState also reads the head's branch and repository and the base
// repository (PRState.HeadRef/HeadRepo/BaseRepo), for a job whose pull ref
// lags; a deleted fork's head names no repository.
func TestPullRequestStateReadsTheHeadsBranchAndRepositories(t *testing.T) {
	app, f, _ := newTestApp(t)
	f.setPull("example-org/widget", 14, pull{body: headBody14})
	f.setPull("example-org/widget", 15, pull{body: `{"number":15,"state":"open",` +
		`"head":{"sha":"2222222222222222222222222222222222222222","ref":"gone","repo":null},` +
		`"base":{"repo":{"full_name":"example-org/widget"}}}`})
	got, err := app.PullRequestState(context.Background(), "example-org/widget", 14)
	if err != nil || got != headState14 {
		t.Fatalf("#14: %+v, %v; want %+v", got, err, headState14)
	}
	got, err = app.PullRequestState(context.Background(), "example-org/widget", 15)
	want := PRState{State: "open", HeadSHA: "2222222222222222222222222222222222222222", HeadRef: "gone", BaseRepo: "example-org/widget"}
	if err != nil || got != want {
		t.Fatalf("#15 (deleted fork): %+v, %v; want %+v", got, err, want)
	}
}

const headBody14 = `{"number":14,"state":"open","title":"t",` +
	`"head":{"sha":"1111111111111111111111111111111111111111","ref":"fix/thing","repo":{"full_name":"someone/widget"}},` +
	`"base":{"repo":{"full_name":"example-org/widget"}}}`

var headState14 = PRState{State: "open", Title: "t", HeadSHA: "1111111111111111111111111111111111111111", HeadRef: "fix/thing",
	HeadRepo: "someone/widget", BaseRepo: "example-org/widget"}

// PublicPullRequestState sends NO credential and parses the answer exactly as
// PullRequestState does; an error status is an error.
func TestPublicPullRequestStateIsUnauthenticatedAndParsesTheSame(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/repos/example-org/widget/pulls/14" || req.Header.Get("Authorization") != "" {
			t.Errorf("request %s with Authorization %q", req.URL.Path, req.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(headBody14))
	}))
	defer srv.Close()
	got, err := PublicPullRequestState(context.Background(), srv.Client(), srv.URL, "example-org/widget", 14)
	if err != nil || got != headState14 {
		t.Fatalf("%+v, %v; want %+v", got, err, headState14)
	}
	status = http.StatusNotFound
	if _, err := PublicPullRequestState(context.Background(), srv.Client(), srv.URL, "example-org/widget", 14); err == nil ||
		!strings.Contains(err.Error(), "404") {
		t.Fatalf("a 404 = %v, want an error naming it", err)
	}
}
