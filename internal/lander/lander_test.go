package lander_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

func cfg() lander.Config {
	return lander.Config{Repo: testRepo, Base: "main", AppID: appID, Workflow: workflow, RequiredJobs: []string{gateJob}}
}

// TestARequestTheLanderDoesNotTake: a fork above all.
func TestARequestTheLanderDoesNotTake(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(pr *officership.PR)
		sha  string
	}{
		"a fork":              {edit: func(pr *officership.PR) { pr.HeadRepo = "someone/widgets" }},
		"a deleted fork":      {edit: func(pr *officership.PR) { pr.HeadRepo = "" }},
		"another base":        {edit: func(pr *officership.PR) { pr.BaseRef = "release" }},
		"a draft":             {edit: func(pr *officership.PR) { pr.Draft = true }},
		"closed":              {edit: func(pr *officership.PR) { pr.State = "closed" }},
		"merged":              {edit: func(pr *officership.PR) { pr.Merged, pr.State = true, "closed" }},
		"not where you think": {edit: func(*officership.PR) {}, sha: strings.Repeat("b", 40)},
		"half a commit":       {edit: func(*officership.PR) {}, sha: "abc1234"},
	} {
		gh := newGitHub(t)
		gh.open(1)
		c.edit(gh.prs[1])
		var no *lander.Refusal
		if got, err := lander.Prepare(context.Background(), cfg(), gh, lander.Request{PR: 1, SHA: c.sha}, t0); !errors.As(err, &no) {
			t.Errorf("%s: taken as %+v, %v", name, got, err)
		}
	}
	gh := newGitHub(t)
	head := gh.open(1)
	if c, err := lander.Prepare(context.Background(), cfg(), gh, lander.Request{PR: 1, SHA: head}, t0); err != nil || c.HeadSHA != head {
		t.Fatalf("a plain request: %+v, %v", c, err)
	}
}

func exclude(p string) func([]officership.Ruleset) []officership.Ruleset {
	return func(rs []officership.Ruleset) []officership.Ruleset {
		rs[0].Exclude = []string{p}
		return rs
	}
}

// TestTheRuleIsWatched: every way the ruleset can stop being the Lander's
// lock.
func TestTheRuleIsWatched(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(rs []officership.Ruleset) []officership.Ruleset
		want string
	}{
		"as it should be": {edit: func(rs []officership.Ruleset) []officership.Ruleset { return rs }},
		"gone":            {edit: func([]officership.Ruleset) []officership.Ruleset { return nil }, want: "No rule"},
		"switched off": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			rs[0].Enforcement = "disabled"
			return rs
		}, want: "switched off"},
		"only evaluating": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			rs[0].Enforcement = "evaluate"
			return rs
		}, want: "switched off"},
		"about another branch": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			rs[0].Include = []string{"refs/heads/release"}
			return rs
		}, want: "No rule"},
		"main excluded": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			rs[0].Exclude = []string{"refs/heads/main"}
			return rs
		}, want: "No rule"},
		// What may or may not take the branch out again is read as doing it.
		"every branch excluded": {edit: exclude("~ALL"), want: "No rule"},
		"the default excluded":  {edit: exclude("~DEFAULT_BRANCH"), want: "No rule"},
		"a pattern is excluded": {edit: exclude("refs/heads/m*"), want: "No rule"},
		"another branch is not": {edit: exclude("refs/heads/release")},
		"anyone may update": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			delete(rs[0].Rules, "update")
			return rs
		}, want: "does not stop others"},
		"history may be rewritten": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			delete(rs[0].Rules, "non_fast_forward")
			return rs
		}, want: "rewritten"},
		"the Lander may not pass": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			rs[0].CanBypass = "never"
			return rs
		}, want: "does not let the Lander"},
		"GitHub does not say whether it may": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			rs[0].CanBypass = ""
			return rs
		}, want: "does not let the Lander"},
		"someone else may too": {edit: func(rs []officership.Ruleset) []officership.Ruleset {
			rs[0].BypassSeen = true
			rs[0].Bypass = []officership.BypassActor{{Type: "Integration", ID: appID, Mode: "always"}, {Type: "RepositoryRole", ID: 5, Mode: "always"}}
			return rs
		}, want: "someone other"},
	} {
		_, _, why := lander.JudgeRule(c.edit([]officership.Ruleset{goodRule()}), cfg())
		if (c.want == "") != (why == "") || !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", name, why, c.want)
		}
	}
	// A bypass list GitHub does not show changes only the edit time.
	r := goodRule()
	was, _, _ := lander.JudgeRule([]officership.Ruleset{r}, cfg())
	r.UpdatedAt = r.UpdatedAt.Add(time.Second)
	if now, _, _ := lander.JudgeRule([]officership.Ruleset{r}, cfg()); now == was {
		t.Fatal("an edited rule has the same fingerprint")
	}
}

// TestTheConfigurationIsReadStrictly.
func TestTheConfigurationIsReadStrictly(t *testing.T) {
	good := `{"repo":"acme/widgets","app_id":1,"workflow":".github/workflows/ci.yml","required_jobs":["gate"]}`
	c, err := lander.ParseConfig(good)
	if err != nil || c.Base != "main" || c.Mode != lander.ModeShadow || len(c.CorePaths) == 0 {
		t.Fatalf("%+v, %v: want main, practice mode and the default core paths", c, err)
	}
	for _, bad := range []string{``, `[]`, good + `{}`,
		strings.Replace(good, `"app_id":1`, `"app_id":0`, 1),
		strings.Replace(good, `["gate"]`, `[]`, 1),
		strings.Replace(good, `["gate"]`, `[" "]`, 1),
		strings.Replace(good, `acme/widgets`, `acme`, 1),
		strings.Replace(good, `.github/workflows/ci.yml`, `.github/workflows/../../ci.yml`, 1),
		strings.Replace(good, `{"repo"`, `{"mode":"yes","repo"`, 1),
		strings.Replace(good, `{"repo"`, `{"base":"lander-batch/1","repo"`, 1),
		strings.Replace(good, `{"repo"`, `{"typo":1,"repo"`, 1),
	} {
		if _, err := lander.ParseConfig(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// TestTheScoreboardSaysWhatItDidNotMeasure, and counts what it did.
func TestTheScoreboardSaysWhatItDidNotMeasure(t *testing.T) {
	from := lander.WeekStart(t0)
	to := from.AddDate(0, 0, 7)
	if from.Weekday() != time.Monday || !lander.WeekStart(to.Add(-time.Second)).Equal(from) {
		t.Fatalf("the week starts %s", from)
	}
	on := []lander.Event{{Kind: lander.EventMode, Detail: "on", At: from.Add(-time.Hour)}}
	row := func(s lander.Score, name string) string {
		for _, r := range s.Rows {
			if strings.HasPrefix(r.Name, name) {
				return r.Text()
			}
		}
		t.Fatalf("no row %q", name)
		return ""
	}
	watched := from.Add(-time.Hour)

	off := lander.Tally(from, to, watched, nil, nil, nil)
	for _, r := range off.Rows {
		if r.Value == "0" && !strings.Contains(r.Name, "took an earlier") && !strings.Contains(r.Name, "went around") {
			t.Errorf("%s: 0 for a week the Lander did not run", r.Name)
		}
	}
	if got := row(lander.Tally(from, to, time.Time{}, nil, nil, nil), "Changes to the main version"); !strings.HasPrefix(got, "Not measured") {
		t.Errorf("went around: %q before it was watching", got)
	}
	idle := lander.Tally(from, to, watched, nil, on, nil)
	if got := row(idle, "Changes landed"); got != "0" {
		t.Errorf("a week with nothing landed: %q, want a measured 0", got)
	}
	if got := row(idle, "Time from"); !strings.HasPrefix(got, "Not measured") {
		t.Errorf("the middle of nothing: %q", got)
	}

	at := func(h int) time.Time { return from.Add(time.Duration(h) * time.Hour) }
	cs := []lander.Change{
		{PR: 1, State: lander.Landed, AskedAt: at(1), EndedAt: at(3), Round: 1, HasTests: true, MergeSHA: strings.Repeat("1", 40)},
		{PR: 2, State: lander.Rejected, Kind: lander.KindReview, AskedAt: at(1), EndedAt: at(2), Round: 1},
		{PR: 2, State: lander.Landed, AskedAt: at(4), EndedAt: at(5), Round: 2, MergeSHA: strings.Repeat("2", 40)},
		{PR: 3, State: lander.Rejected, Kind: lander.KindChecks, AskedAt: at(1), EndedAt: at(2), Round: 1},
		{PR: 4, State: lander.Landed, AskedAt: at(6), EndedAt: at(7), Round: 1, HasTests: true, RevertsPRs: []int{1}, MergeSHA: strings.Repeat("4", 40)},
		// Next week, outside the count, but it takes #2 back.
		{PR: 5, State: lander.Landed, AskedAt: at(200), EndedAt: at(201), Round: 1, RevertsSHAs: []string{"2222222"}, MergeSHA: strings.Repeat("5", 40)},
	}
	es := append(on, lander.Event{Kind: lander.EventDirect, Count: 2, At: at(8)})
	s := lander.Tally(from, to, watched, cs, es, []lander.Batch{{Flaky: []string{"e2e"}, EndedAt: at(3)}})
	for name, want := range map[string]string{
		"Changes landed":                       "3",
		"Landed and not reverted":              "1 of 3 (33%)",
		"Changes that took":                    "1",
		"Caught before landing, by tests":      "1",
		"Caught before landing, by a reviewer": "1",
		"Landed with tests":                    "2 of 3 (66%)",
		"Review rounds":                        "1 (the middle one of 3)",
		"Time from":                            "2 h 0 min (the middle one of 3)",
		"Changes to the main version":          "2",
		"Tests that failed once":               "1",
	} {
		if got := row(s, name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if s.Partial != "" {
		t.Errorf("partial: %q", s.Partial)
	}
	half := lander.Tally(from, to, watched, cs, []lander.Event{{Kind: lander.EventMode, Detail: "on", At: at(30)}}, nil)
	if half.Partial == "" {
		t.Error("a week it was on for only part of does not say so")
	}
	if md := s.Markdown([]lander.Score{off}); !strings.Contains(md, "not measured") || !strings.Contains(md, "does not mean the change has no defects") {
		t.Errorf("the page: %s", md)
	}
}
