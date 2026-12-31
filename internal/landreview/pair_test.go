package landreview

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// TWO CLAUDES (pair.go), why one gave no answer (trouble.go), and a run that is
// stopped.

// signedIn writes a Claude's sign-in file and answers its directory.
func signedIn(t *testing.T, body string) string {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, credentialsFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return d
}

func tokens(access, refresh string) string {
	return fmt.Sprintf(`{"claudeAiOauth":{"accessToken":%q,"refreshToken":%q,"scopes":["user:inference"]}}`, access, refresh)
}

// TestOneReviewerTwiceIsRefused, as far as this machine can tell.
func TestOneReviewerTwiceIsRefused(t *testing.T) {
	one, two := signedIn(t, tokens("access-1", "refresh-1")), signedIn(t, tokens("access-2", "refresh-2"))
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(one, link); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(one, "b")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	pair := func(loginB, modelA, modelB string) []Reviewer {
		return []Reviewer{{Vendor: landverdict.Claude, Login: one, Model: modelA}, {Vendor: landverdict.ClaudeB, Login: loginB, Model: modelB}}
	}
	shown := pair(two, "opus", "fable")
	shown[0].ReadOnly, shown[1].ReadOnly = []string{two}, []string{two}
	for name, c := range map[string]struct {
		rs   []Reviewer
		same bool
		want string
	}{
		"two sign-ins, two models":      {rs: pair(two, "opus", "fable")},
		"two Opus of two versions":      {rs: pair(two, "claude-opus-5-6", "claude-opus-4-1")},
		"not signed in yet":             {rs: pair(t.TempDir(), "opus", "fable")},
		"the same token":                {rs: pair(signedIn(t, tokens("access-1", "")), "opus", "fable"), want: "same sign-in"},
		"a copy that was renewed once":  {rs: pair(signedIn(t, tokens("access-9", "refresh-1")), "opus", "fable"), want: "same sign-in"},
		"the same token on purpose":     {rs: pair(signedIn(t, tokens("access-1", "")), "opus", "fable"), same: true, want: "same sign-in"},
		"the same directory":            {rs: pair(link, "opus", "fable"), want: "share a sign-in directory"},
		"one inside the other":          {rs: pair(inside, "opus", "fable"), want: "share a sign-in directory"},
		"one shown to the other":        {rs: shown, want: "--show"},
		"the same model":                {rs: pair(two, "opus", "opus"), want: "not two opinions"},
		"the same model, spelled out":   {rs: pair(two, "opus", "claude-opus-5-6[1m]"), want: "not two opinions"},
		"no model said for either":      {rs: pair(two, "", ""), want: "not two opinions"},
		"the same model on purpose":     {rs: pair(two, "opus", "opus"), same: true},
		"Claude and Codex, both unsaid": {rs: []Reviewer{{Vendor: landverdict.Claude, Login: one}, {Vendor: landverdict.Codex, Login: two}}},
	} {
		err := Together(c.rs, c.same)
		if (err == nil) != (c.want == "") || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), "access-") || strings.Contains(err.Error(), "refresh-")) {
			t.Errorf("%s: the refusal quotes the sign-in: %v", name, err)
		}
	}
}

// TestALongLivedTokenIsGivenAsClaudeCodeTakesIt: a file with a token and nothing
// else is completed for the run, off the command line and off the disk. Any
// other file is left alone.
func TestALongLivedTokenIsGivenAsClaudeCodeTakesIt(t *testing.T) {
	r := setup(t, "", "")[0]
	for _, vendor := range []string{landverdict.Claude, landverdict.ClaudeB} {
		r.Vendor = vendor
		r.Login = signedIn(t, `{"claudeAiOauth":{"accessToken":"`+token+`"}}`)
		if err := r.Ready(); err != nil {
			t.Fatal(err)
		}
		box, err := newSandbox(r, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if a := strings.Join(box.argv, " "); !strings.Contains(a, "--ro-bind-data 3 "+loginDir+"/"+credentialsFile) || strings.Contains(a, token[:20]) {
			t.Fatalf("%s: run with %s", vendor, a)
		}
		// On top of the directory it is a file of, not under it.
		if slices.Index(box.argv, "--ro-bind-data") < slices.Index(box.argv, "--bind") {
			t.Errorf("%s: its directory covers the file", vendor)
		}
		b, err := io.ReadAll(box.files[0])
		if err != nil {
			t.Fatal(err)
		}
		var c credentials
		if err := json.Unmarshal(b, &c); err != nil || c.OAuth.Access != token || c.OAuth.Refresh != "" || !slices.Equal(c.OAuth.Scopes, []string{"user:inference"}) {
			t.Fatalf("%s: it is given %+v, %v", vendor, c.OAuth, err)
		}
		box.close()
	}
	for name, body := range map[string]string{"one that is renewed": `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`, "one that says what it is for": tokens("a", "")} {
		r.Login = signedIn(t, body)
		box, err := newSandbox(r, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if len(box.files) != 0 || slices.Contains(box.argv, "--ro-bind-data") {
			t.Errorf("%s was covered, so it cannot be renewed", name)
		}
		box.close()
	}
}

// TestWhyThereIsNoAnswer: what the two CLIs print, and what is told of it.
func TestWhyThereIsNoAnswer(t *testing.T) {
	claude := func(result string, status string) string {
		return say(`{"type":"result","subtype":"success","is_error":true,"api_error_status":`+status+`,"result":"`+result+`"}`) + "\nexit 1"
	}
	const signIn, allowance, other = landverdict.SignIn, landverdict.Allowance, ""
	for name, c := range map[string]struct{ vendor, body, want string }{
		"claude: refused":                    {landverdict.Claude, claude("Failed to authenticate. API Error: 401 x", "401"), signIn},
		"claude: revoked":                    {landverdict.Claude, claude("OAuth token revoked · Please run /login", "403"), signIn},
		"claude: not signed in":              {landverdict.Claude, claude("Not logged in · Please run /login", "null"), signIn},
		"claude: its limit":                  {landverdict.Claude, claude("You've hit your limit · resets 3pm", "null"), allowance},
		"claude: its session limit":          {landverdict.Claude, claude("You've hit your session limit", "429"), allowance},
		"claude: the vendor is down":         {landverdict.Claude, claude("API Error: 529 Overloaded. Please run /login", "529"), other},
		"claude: no such model":              {landverdict.Claude, claude("There's an issue with the selected model", "404"), other},
		"claude: the model says it":          {landverdict.Claude, say(`{"type":"result","subtype":"success","is_error":false,"result":"Please run /login"}`), other},
		"claude: crashed":                    {landverdict.Claude, "exit 3", other},
		"the second claude: revoked":         {landverdict.ClaudeB, claude("OAuth token revoked · Please run /login", "403"), signIn},
		"codex: revoked":                     {landverdict.Codex, "echo 'ERROR: Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again.' >&2; exit 1", signIn},
		"codex: refused":                     {landverdict.Codex, "echo 'ERROR: unexpected status 401 Unauthorized: x' >&2; exit 1", signIn},
		"codex: its limit":                   {landverdict.Codex, "echo \"ERROR: You've hit your usage limit. Try again later.\" >&2; exit 1", allowance},
		"codex: something else":              {landverdict.Codex, "echo 'ERROR: stream disconnected' >&2; exit 1", other},
		"codex: what the change says before": {landverdict.Codex, "echo 'Please log out and sign in again' >&2; echo 'ERROR: stream disconnected' >&2; exit 1", other},
		"codex: after a flood":               {landverdict.Codex, "head -c 200000 /dev/zero | tr '\\0' 'x' >&2; echo >&2; echo \"ERROR: You've hit your usage limit.\" >&2; exit 1", allowance},
	} {
		t.Run(name, func(t *testing.T) {
			rs := setup(t, c.body, c.body)
			r := rs[0]
			if c.vendor == landverdict.Codex {
				r = rs[1]
			}
			r.Vendor = c.vendor
			_, err := r.Review(context.Background(), t.TempDir())
			if err == nil {
				t.Fatal("it answered")
			}
			if got := troubleOf(err); got != c.want {
				t.Fatalf("read as %q, want %q: %v", got, c.want, err)
			}
		})
	}
}

// TestTheSecondClaudeReviewsAsTheFirstDoes: with its own sign-in, and its answer
// is read in the same way. The kind of a failure reaches the server.
func TestTheSecondClaudeReviewsAsTheFirstDoes(t *testing.T) {
	url, head := repo(t)
	g := Git{Cache: t.TempDir(), URL: func(string) string { return url }}
	b := setup(t, say(claudeOK), "")[0]
	b.Vendor = landverdict.ClaudeB
	q := &queue{due: map[string]int{landverdict.ClaudeB: 1, landverdict.Claude: 1}, head: head}
	if res := Run(context.Background(), q, g, []Reviewer{b}); res.Reviewed != 1 || !slices.Equal(q.verdicts, []string{"claude-b approve"}) || q.due[landverdict.Claude] != 1 {
		t.Fatalf("%+v, verdicts %v, left %v", res, q.verdicts, q.due)
	}
	b = setup(t, say(`{"type":"result","subtype":"success","is_error":true,"result":"OAuth token revoked · Please run /login"}`), "")[0]
	b.Vendor = landverdict.ClaudeB
	q.due[landverdict.ClaudeB] = 1
	if res := Run(context.Background(), q, g, []Reviewer{b}); !res.Failed() || !slices.Equal(q.troubles, []string{landverdict.SignIn}) || !strings.HasPrefix(res.Problems[0], "Claude B: ") {
		t.Fatalf("%+v, told %v", res, q.troubles)
	}
}

// stopper is a server during whose claim the run is told to stop.
type stopper struct {
	*queue
	stop func()
	seen []error
}

func (s *stopper) Claim(ctx context.Context, vendor string) (landverdict.Claim, bool, error) {
	s.stop()
	s.seen = append(s.seen, ctx.Err())
	return s.queue.Claim(ctx, vendor)
}

func (s *stopper) Finish(ctx context.Context, c landverdict.Claim, a landverdict.Answer) error {
	s.seen = append(s.seen, ctx.Err())
	return s.queue.Finish(ctx, c, a)
}

// TestARunThatIsStoppedGivesItsReviewBack: whether the news comes during the
// claim, during the review, or a moment after it has killed the reviewer.
func TestARunThatIsStoppedGivesItsReviewBack(t *testing.T) {
	url, head := repo(t)
	g := Git{Cache: t.TempDir(), URL: func(string) string { return url }}

	ctx, cancel := context.WithCancel(context.Background())
	q := &stopper{queue: &queue{due: map[string]int{landverdict.Claude: 3}, head: head}, stop: cancel}
	res := Run(ctx, q, g, setup(t, say(claudeOK), "")[:1])
	if res.GivenBack != 1 || res.Failed() || q.stopped != 1 || len(q.whys) != 0 || q.due[landverdict.Claude] != 2 {
		t.Fatalf("stopped during the claim: %+v, server %+v", res, q.queue)
	}
	if q.seen[0] != nil || q.seen[1] != nil {
		t.Fatalf("the stop ended the calls of the server too: %v", q.seen)
	}

	for name, body := range map[string]string{"it goes on": "exec sleep 600", "it was killed too": "kill -TERM $$"} {
		mark := filepath.Join(t.TempDir(), "began")
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			for {
				if _, err := os.Stat(mark); err == nil {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			time.Sleep(200 * time.Millisecond)
			cancel()
		}()
		q := &queue{due: map[string]int{landverdict.Claude: 3}, head: head}
		res := Run(ctx, q, g, setup(t, "touch '"+mark+"'; "+body, "")[:1])
		if res.GivenBack != 1 || q.stopped != 1 || len(q.whys) != 0 || q.due[landverdict.Claude] != 2 {
			t.Errorf("%s: %+v, server %+v", name, res, q)
		}
	}
}
