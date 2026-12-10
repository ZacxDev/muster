package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZacxDev/muster/internal/agentprovision"
	"github.com/ZacxDev/muster/internal/githubapp"
)

type fakePullStates struct {
	st  githubapp.PRState
	err error
}

func (f *fakePullStates) PullRequestState(context.Context, string, int64) (githubapp.PRState, error) {
	return f.st, f.err
}

// jobPullHeads: the App's read when it answers (no unauthenticated request);
// the unauthenticated read when the App fails or there is none; both errors
// when both fail. Either way the head comes from PRState's fields.
func TestJobPullHeadsPrefersTheAppAndFallsBackUnauthenticated(t *testing.T) {
	var anon atomic.Int32
	anonBody := `{"state":"open","head":{"sha":"` + strings.Repeat("a", 40) + `","ref":"feature","repo":{"full_name":"o/r"}},"base":{"repo":{"full_name":"o/r"}}}`
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		anon.Add(1)
		if req.URL.Path != "/repos/o/r/pulls/7" || req.Header.Get("Authorization") != "" {
			t.Errorf("unauthenticated read %s with Authorization %q", req.URL.Path, req.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(anonBody))
	}))
	defer srv.Close()
	base := func() string { return srv.URL }

	app := &fakePullStates{st: githubapp.PRState{State: "open", HeadSHA: strings.Repeat("b", 40), HeadRef: "x", HeadRepo: "o/r", BaseRepo: "o/r"}}
	wantApp := agentprovision.PullHead{SHA: strings.Repeat("b", 40), Ref: "x", Repo: "o/r", BaseRepo: "o/r"}
	if h, err := jobPullHeads(app, base)(context.Background(), "o/r", 7); err != nil || h != wantApp || anon.Load() != 0 {
		t.Fatalf("app answers: %+v, %v, %d unauthenticated read(s); want %+v and none", h, err, anon.Load(), wantApp)
	}
	wantAnon := agentprovision.PullHead{SHA: strings.Repeat("a", 40), Ref: "feature", Repo: "o/r", BaseRepo: "o/r"}
	for name, a := range map[string]pullStateReader{"app fails": &fakePullStates{err: errors.New("no installation")}, "no app": nil} {
		anon.Store(0)
		if h, err := jobPullHeads(a, base)(context.Background(), "o/r", 7); err != nil || h != wantAnon || anon.Load() != 1 {
			t.Fatalf("%s: %+v, %v, %d unauthenticated read(s); want %+v, 1", name, h, err, anon.Load(), wantAnon)
		}
	}
	status = http.StatusNotFound
	_, err := jobPullHeads(&fakePullStates{err: errors.New("no installation")}, base)(context.Background(), "o/r", 7)
	if err == nil || !strings.Contains(err.Error(), "no installation") || !strings.Contains(err.Error(), "404") {
		t.Fatalf("both fail: %v, want both errors", err)
	}
}
