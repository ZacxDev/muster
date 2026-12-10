package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZacxDev/muster/internal/github"
)

type fakeHeads struct {
	h   github.PullHead
	err error
	n   atomic.Int32
}

func (f *fakeHeads) PullRequestHead(context.Context, string, int) (github.PullHead, error) {
	f.n.Add(1)
	return f.h, f.err
}

// jobPullHeads: the App's read when it answers (no unauthenticated request);
// the unauthenticated read when the App fails or there is none; both errors
// when both fail.
func TestJobPullHeadsPrefersTheAppAndFallsBackUnauthenticated(t *testing.T) {
	var anon atomic.Int32
	anonHead := `{"head":{"sha":"` + strings.Repeat("a", 40) + `","ref":"feature","repo":{"full_name":"o/r"}},"base":{"repo":{"full_name":"o/r"}}}`
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		anon.Add(1)
		if req.URL.Path != "/repos/o/r/pulls/7" || req.Header.Get("Authorization") != "" {
			t.Errorf("unauthenticated read %s with Authorization %q", req.URL.Path, req.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(anonHead))
	}))
	defer srv.Close()
	base := func() string { return srv.URL }
	appHead := github.PullHead{SHA: strings.Repeat("b", 40), Ref: "x", Repo: "o/r", BaseRepo: "o/r"}

	app := &fakeHeads{h: appHead}
	if h, err := jobPullHeads(app, base)(context.Background(), "o/r", 7); err != nil || h != appHead || anon.Load() != 0 {
		t.Fatalf("app answers: %+v, %v, %d unauthenticated read(s); want the App's head and none", h, err, anon.Load())
	}
	wantAnon := github.PullHead{SHA: strings.Repeat("a", 40), Ref: "feature", Repo: "o/r", BaseRepo: "o/r"}
	for name, a := range map[string]pullHeadReader{"app fails": &fakeHeads{err: errors.New("no installation")}, "no app": nil} {
		anon.Store(0)
		if h, err := jobPullHeads(a, base)(context.Background(), "o/r", 7); err != nil || h != wantAnon || anon.Load() != 1 {
			t.Fatalf("%s: %+v, %v, %d unauthenticated read(s); want the unauthenticated head, 1", name, h, err, anon.Load())
		}
	}
	status = http.StatusNotFound
	_, err := jobPullHeads(&fakeHeads{err: errors.New("no installation")}, base)(context.Background(), "o/r", 7)
	if err == nil || !strings.Contains(err.Error(), "no installation") || !strings.Contains(err.Error(), "status 404") {
		t.Fatalf("both fail: %v, want both errors", err)
	}
}
