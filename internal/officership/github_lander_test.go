package officership

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// answers serves canned JSON by "METHOD path" and records what was asked.
func answers(t *testing.T, m map[string]string, asked *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/repos/"+dInfra)
		*asked = append(*asked, k+"?"+r.URL.RawQuery)
		body, ok := m[k]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if code, rest, isCode := strings.Cut(body, "!"); isCode && code == "409" {
			w.WriteHeader(http.StatusConflict)
			body = rest
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestWorkflowRunsKeepsOnlyWhatWasAskedFor: the workflow file, commit and
// event are checked again on the answer, and the newest run is first.
func TestWorkflowRunsKeepsOnlyWhatWasAskedFor(t *testing.T) {
	run := func(id, path, event, sha string) string {
		return `{"id":` + id + `,"path":"` + path + `","event":"` + event + `","head_sha":"` + sha + `","head_branch":"b","status":"completed","conclusion":"success","run_attempt":2}`
	}
	const ci = ".github/workflows/ci.yml"
	var asked []string
	srv := answers(t, map[string]string{"GET /actions/runs": `{"total_count":6,"workflow_runs":[` + strings.Join([]string{
		run("1", ci, "push", "aaa"), run("9", ci+"@main", "push", "aaa"), run("3", ".github/workflows/other.yml", "push", "aaa"),
		run("4", ci, "pull_request", "aaa"), run("5", ci, "push", "bbb"), run("6", ci, "push", "aaa")}, ",") + `]}`}, &asked)
	rs, err := restFor(srv).WorkflowRuns(context.Background(), ci, "aaa", "push")
	if err != nil || len(rs) != 3 || rs[0].ID != 9 || rs[1].ID != 6 || rs[2].ID != 1 || rs[0].Path != ci || rs[0].Attempt != 2 {
		t.Fatalf("runs %+v, %v", rs, err)
	}
	if !strings.Contains(asked[0], "head_sha=aaa") || !strings.Contains(asked[0], "event=push") {
		t.Fatalf("asked %s", asked[0])
	}
	srv = answers(t, map[string]string{"GET /actions/runs": `{"total_count":101,"workflow_runs":[` + run("1", ci, "push", "aaa") + `]}`}, &asked)
	if _, err := restFor(srv).WorkflowRuns(context.Background(), ci, "aaa", "push"); err == nil {
		t.Fatal("a list cut short was read as whole")
	}
}

// TestRulesetsSayWhetherTheBypassListWasShown: GitHub leaves the list out for
// a caller who may not edit the ruleset, which is not an empty list.
func TestRulesetsSayWhetherTheBypassListWasShown(t *testing.T) {
	var asked []string
	one := func(id, more string) string {
		return `{"id":` + id + `,"name":"n","target":"branch","enforcement":"active","conditions":{"ref_name":{"include":["refs/heads/main"],"exclude":[]}},` +
			`"rules":[{"type":"update","parameters":{"update_allows_fetch_and_merge":false}},{"type":"deletion"}],"updated_at":"2000-01-02T03:04:05Z"` + more + `}`
	}
	srv := answers(t, map[string]string{"GET /rulesets": `[{"id":1},{"id":2}]`,
		"GET /rulesets/1": one("1", `,"current_user_can_bypass":"always"`),
		"GET /rulesets/2": one("2", `,"bypass_actors":[{"actor_id":7,"actor_type":"Integration","bypass_mode":"always"},{"actor_id":null,"actor_type":"OrganizationAdmin","bypass_mode":"always"}]`)}, &asked)
	rs, err := restFor(srv).Rulesets(context.Background())
	if err != nil || len(rs) != 2 {
		t.Fatalf("%+v, %v", rs, err)
	}
	if rs[0].BypassSeen || rs[0].CanBypass != "always" || rs[0].UpdatedAt.IsZero() || len(rs[0].Rules) != 2 || rs[0].Include[0] != "refs/heads/main" {
		t.Fatalf("the first: %+v", rs[0])
	}
	if !rs[1].BypassSeen || len(rs[1].Bypass) != 2 || rs[1].Bypass[0].ID != 7 {
		t.Fatalf("the second: %+v", rs[1])
	}
	// One that vanished between the two reads is an error, not a shorter list.
	srv = answers(t, map[string]string{"GET /rulesets": `[{"id":3}]`}, &asked)
	if _, err := restFor(srv).Rulesets(context.Background()); err == nil {
		t.Fatal("a ruleset that could not be read was left out")
	}
}

// TestCancellingAFinishedRunIsNoError, and any other refusal is.
func TestCancellingAFinishedRunIsNoError(t *testing.T) {
	var asked []string
	srv := answers(t, map[string]string{"POST /actions/runs/5/cancel": `409!{}`}, &asked)
	if err := restFor(srv).CancelRun(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	if err := restFor(srv).CancelRun(context.Background(), 6); err == nil {
		t.Fatal("a run that is not there was cancelled")
	}
}

// TestHeldBy: a person's /hold, a deleted account's included; never a bot's.
func TestHeldBy(t *testing.T) {
	for want, c := range map[string]Comment{
		"ann":     {Author: "ann", AuthorType: "User", Body: "wait\n/hold"},
		"someone": {Body: "/hold"},
		"":        {Author: "x[bot]", AuthorType: "Bot", Body: "/hold"},
	} {
		if got := HeldBy([]Comment{{Author: "b", AuthorType: "User", Body: "see x/hold.go"}, c}); got != want {
			t.Errorf("%+v: %q, want %q", c, got, want)
		}
	}
}

// TestCommentsAndCommitsAreNamed: GitHub numbers the three kinds of comment
// apart, so a hold is told from another by kind and number.
func TestCommentsAndCommitsAreNamed(t *testing.T) {
	var asked []string
	one := `[{"id":5,"body":"/hold","user":{"login":"a","type":"User"}}]`
	srv := answers(t, map[string]string{"GET /issues/7/comments": one, "GET /pulls/7/reviews": one, "GET /pulls/7/comments": one,
		"GET /pulls/7/commits": `[{"sha":"abc","commit":{"message":"m"}}]`}, &asked)
	cs, err := restFor(srv).PRComments(context.Background(), 7)
	keys := map[string]bool{}
	for _, c := range HoldComments(cs) {
		keys[c.Key] = true
	}
	if err != nil || len(cs) != 3 || len(keys) != 3 {
		t.Fatalf("%+v, %v: want three keys", cs, err)
	}
	commits, err := restFor(srv).PRCommits(context.Background(), 7)
	if err != nil || len(commits) != 1 || commits[0].SHA != "abc" || commits[0].Message != "m" {
		t.Fatalf("%+v, %v", commits, err)
	}
}

// TestAPullRequestsFilesCarryTheirDiffs: the same work under another number is
// recognised by them (internal/lander's diffKey).
func TestAPullRequestsFilesCarryTheirDiffs(t *testing.T) {
	var asked []string
	srv := answers(t, map[string]string{"GET /pulls/7/files": `[{"filename":"a.go","status":"modified","patch":"@@ -1 +1 @@","sha":"b1","changes":2},{"filename":"x.png","status":"added","sha":"b2"}]`}, &asked)
	fs, err := restFor(srv).PRFiles(context.Background(), 7)
	if err != nil || len(fs) != 2 || fs[0].Patch != "@@ -1 +1 @@" || fs[0].SHA != "b1" || fs[1].Patch != "" || fs[1].SHA != "b2" {
		t.Fatalf("%+v, %v", fs, err)
	}
}

func TestATreeIsWholeOrAnError(t *testing.T) {
	var asked []string
	tree := `"tree":[{"path":"d","mode":"040000","type":"tree","sha":"1"},{"path":"d/a.go","mode":"100644","type":"blob","sha":"2"},{"path":"m","mode":"160000","type":"commit","sha":"3"}]`
	srv := answers(t, map[string]string{"GET /git/trees/abc": `{"truncated":false,` + tree + `}`, "GET /git/trees/cut": `{"truncated":true,` + tree + `}`}, &asked)
	got, err := restFor(srv).Tree(context.Background(), "abc")
	if err != nil || len(got) != 2 || got["d/a.go"] != "100644 2" || got["m"] != "160000 3" {
		t.Fatalf("%v, %v", got, err)
	}
	if !strings.Contains(asked[0], "recursive=1") {
		t.Fatalf("asked %s", asked[0])
	}
	if _, err := restFor(srv).Tree(context.Background(), "cut"); err == nil {
		t.Fatal("a tree cut short was read as whole")
	}
}

// TestWhatBecameOfComments: the owner's deleted ones and those of nobody known,
// and people's that held before they were edited; every page of all three.
func TestWhatBecameOfComments(t *testing.T) {
	owner, _, _ := strings.Cut(dInfra, "/")
	page := func(gone, talk, said, more string) string {
		p := func(nodes, more string) string {
			return `{"pageInfo":{"hasNextPage":` + more + `,"endCursor":"C"},"nodes":[` + nodes + `]}`
		}
		return `{"data":{"repository":{"pullRequest":{"timelineItems":` + p(gone, more) + `,"comments":` + p(talk, "false") + `,"reviews":` + p(said, "false") + `}}}}`
	}
	c := func(id, author, edited string) string {
		return `{"id":"N` + id + `","databaseId":` + id + `,"lastEditedAt":` + edited + `,"author":{"__typename":"` + author + `"}`
	}
	const at = `"2000-01-01T00:00:00Z"`
	asked := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		switch {
		case !strings.HasSuffix(r.URL.Path, "/graphql"):
			http.NotFound(w, r)
		case strings.Contains(body, "userContentEdits"):
			asked = body[strings.Index(body, `"ids"`):]
			_, _ = io.WriteString(w, `{"data":{"nodes":[{"id":"N5","userContentEdits":{"nodes":[{"diff":"never mind"},{"diff":"/hold please"}]}},{"id":"N6","userContentEdits":{"nodes":[{"diff":"a typo"},{"diff":"a tpyo"}]}},null,{"id":"N21","userContentEdits":{"nodes":[{"diff":"/hold"}]}}]}}`)
		case strings.Contains(body, `"gone":"C"`):
			_, _ = io.WriteString(w, page(`{"id":"E3","deletedCommentAuthor":null}`, "", "", "false"))
		default:
			_, _ = io.WriteString(w, page(`{"id":"E1","deletedCommentAuthor":{"login":"`+strings.ToUpper(owner)+`"}},{"id":"E2","deletedCommentAuthor":{"login":"someone"}}`,
				c("5", "User", at)+`},`+c("6", "User", at)+`},`+c("7", "Bot", at)+`},`+c("8", "User", "null")+`}`,
				c("20", "User", "null")+`,"comments":{"nodes":[`+c("21", "User", at)+`}]}}`, "true"))
		}
	}))
	defer srv.Close()
	got, err := restFor(srv).CommentTrail(context.Background(), 7)
	if err != nil || strings.Join(got.Deleted, " ") != "E1 E3" || strings.Join(got.EditedHolds, " ") != "/issues/7/comments/5 /pulls/7/comments/21" {
		t.Fatalf("%+v, %v", got, err)
	}
	if !strings.HasPrefix(asked, `"ids":["N21","N5","N6"]`) {
		t.Fatalf("asked about %s", asked)
	}
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":null,"errors":[{"message":"no"}]}`)
	}))
	defer refused.Close()
	if _, err := restFor(refused).CommentTrail(context.Background(), 7); err == nil {
		t.Fatal("a refused question was read as nothing there")
	}
}

// TestAnEarlierTextThatIsNotShownMayHaveHeld: what cannot be read to its
// beginning counts as a hold.
func TestAnEarlierTextThatIsNotShownMayHaveHeld(t *testing.T) {
	for name, x := range map[string]struct {
		node string
		held bool
	}{
		"all of it is shown":        {`{"id":"A","userContentEdits":{"nodes":[{"diff":"b"},{"diff":"a"}]}}`, false},
		"one version is not":        {`{"id":"A","userContentEdits":{"nodes":[{"diff":"b"},{"diff":null}]}}`, true},
		"none is":                   {`{"id":"A","userContentEdits":{"nodes":[]}}`, true},
		"there is no history":       {`{"id":"A","userContentEdits":null}`, true},
		"there are more than read":  {`{"id":"A","userContentEdits":{"pageInfo":{"hasNextPage":true},"nodes":[{"diff":"a"}]}}`, true},
		"no answer about it at all": {`null`, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"data":{"nodes":[`+x.node+`]}}`)
		}))
		got, err := restFor(srv).editedHolds(context.Background(), []string{"A"})
		srv.Close()
		if err != nil || got["A"] != x.held {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

// TestWhoseDeletedCommentsCount: the accounts that were named, or else the one
// the repository belongs to.
func TestWhoseDeletedCommentsCount(t *testing.T) {
	g := &REST{Repo: "acme/widgets"}
	if !g.owns("Acme") || g.owns("someone") {
		t.Error("without names it is not the repository's account")
	}
	g.Owners = []string{"someone", "another"}
	if g.owns("acme") || !g.owns("Someone") || !g.owns("another") || g.owns("") {
		t.Error("with names it is not those")
	}
}

// TestAReviewsCommentsAreReadToTheEnd: more than the 50 the first answer holds.
func TestAReviewsCommentsAreReadToTheEnd(t *testing.T) {
	const at = `"lastEditedAt":"2000-01-01","author":{"__typename":"User"}`
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch body := string(b); {
		case strings.Contains(body, "userContentEdits"):
			_, _ = io.WriteString(w, `{"data":{"nodes":[{"id":"L51","userContentEdits":{"nodes":[{"diff":"/hold"}]}},{"id":"L151","userContentEdits":{"nodes":[{"diff":"/hold"}]}}]}}`)
		case strings.Contains(body, `"after":"P1"`):
			pages++
			_, _ = io.WriteString(w, `{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"P2"},"nodes":[{"id":"L51","databaseId":51,`+at+`}]}}}}`)
		case strings.Contains(body, `"after":"P2"`):
			pages++
			_, _ = io.WriteString(w, `{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"L151","databaseId":151,`+at+`}]}}}}`)
		default:
			_, _ = io.WriteString(w, `{"data":{"repository":{"pullRequest":{"timelineItems":{},"comments":{},"reviews":{"nodes":[{"id":"R","databaseId":1,"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"P1"},"nodes":[]}}]}}}}}`)
		}
	}))
	defer srv.Close()
	got, err := restFor(srv).CommentTrail(context.Background(), 7)
	if err != nil || pages != 2 || strings.Join(got.EditedHolds, " ") != "/pulls/7/comments/151 /pulls/7/comments/51" {
		t.Fatalf("%d pages, %+v, %v", pages, got, err)
	}
}

func TestAccessIsToTheRepository(t *testing.T) {
	var asked []string
	for body, want := range map[string]RepoOwner{
		`{"id":5,"owner":{"login":"o","type":"User"}}`:         {"o", false},
		`{"id":5,"owner":{"login":"o","type":"Organization"}}`: {"o", true},
		`{"id":5,"owner":{"login":"o"}}`:                       {"o", true}, // not known to be a person
	} {
		if got, err := restFor(answers(t, map[string]string{"GET ": body}, &asked)).Access(context.Background()); err != nil || got != want {
			t.Errorf("%s: %+v, %v", body, got, err)
		}
	}
	if _, err := restFor(answers(t, map[string]string{}, &asked)).Access(context.Background()); err == nil {
		t.Fatal("a 404 is access")
	}
}
