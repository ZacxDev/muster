package main

import (
	"fmt"
	"strings"
	"time"
)

type report struct {
	base         string
	max          int
	files, lines int
	possible     int
	unbuilt      []string // changed files this machine does not build
	results      []result
	pkgs         []*pkg
	took         time.Duration
}

func (r *report) count(v verdict) (n int) {
	for _, x := range r.results {
		if x.verdict == v {
			n++
		}
	}
	return n
}

func (r *report) markdown() string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p("## Mutation probe (advisory)\n")
	p("%d changed lines in %d Go files that are not tests, against %.12s.", r.lines, r.files, r.base)
	cut := r.count(notTried)
	tried := len(r.results) - cut
	p("**%d small mistakes were possible there. %d were tried in %s, and %d were not** (%d over the limit of %d, %d out of time).\n",
		r.possible, tried, r.took.Round(time.Second), r.possible-tried, r.possible-len(r.results), r.max, cut)
	if r.possible > 0 {
		var head, line, row string
		for _, v := range verdicts {
			head, line, row = head+"| "+string(v)+" ", line+"|---", row+fmt.Sprintf("| %d ", r.count(v))
		}
		p("%s|\n%s|\n%s|\n", head, line, row)
	}
	for _, s := range []struct {
		v     verdict
		title string
	}{
		{survived, "No test noticed these"},
		{noTest, "No test of the package was seen to reach these"},
		{timedOut, "The tests did not finish with these (a loop that never ends, or a slow machine)"},
		{baselineRed, "Not answered: the tests are not green to begin with"},
		{flaky, "Not answered: a test failed once and not the next time"},
		{broke, "Not answered: the run broke"},
	} {
		if r.count(s.v) == 0 {
			continue
		}
		p("### %s\n", s.title)
		for _, x := range r.results {
			if x.verdict != s.v {
				continue
			}
			line := "- `" + x.file + fmt.Sprintf(":%d` in `%s`: %s", x.line, x.fn, x.what)
			if s.v == survived {
				line += fmt.Sprintf(" (ran %d of the %d tests that reach it: %s)", len(x.tests), x.of, some(x.tests, 5))
			}
			if x.detail != "" {
				line += ". " + tail(x.detail)
			}
			p("%s", line)
		}
		p("")
	}
	if len(r.pkgs) > 0 {
		p("### Whose tests were looked at\n")
	}
	for _, k := range r.pkgs {
		line := fmt.Sprintf("- `%s`: %d of its %d tests", k.dir, k.looked, len(k.tests))
		if n := len(k.red); n > 0 {
			line += fmt.Sprintf(", %d of them failing with nothing mutated", n)
		}
		if k.why != "" {
			line += ". " + tail(k.why)
		}
		p("%s", line)
	}
	if len(r.unbuilt) > 0 {
		p("\nNot looked at, this machine does not build them: %s", strings.Join(r.unbuilt, ", "))
	}
	p("\nOnly tests in the same package are looked at. A mistake that changes nothing a caller can see is listed too: read each one, do not count them.\n")
	return b.String()
}

// annotations is a GitHub warning at each line whose mistake went unnoticed.
func (r *report) annotations() string {
	var b strings.Builder
	esc := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	for _, x := range r.results {
		if x.verdict == survived {
			fmt.Fprintf(&b, "::warning file=%s,line=%d,title=No test noticed this change::%s\n", x.file, x.line, esc.Replace(x.what))
		}
	}
	return b.String()
}

func some(l []string, n int) string {
	if len(l) <= n {
		return strings.Join(l, ", ")
	}
	return strings.Join(l[:n], ", ") + fmt.Sprintf(" and %d more", len(l)-n)
}

// tail is the end of s on one line.
func tail(s string) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "\x16", "")), " ")
	if r := []rune(s); len(r) > 400 {
		s = "..." + string(r[len(r)-400:])
	}
	return s
}
