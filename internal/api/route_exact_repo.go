package api

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/prroute"
)

// ---------------------------------------------------------------------------
// WHICH LIVE SESSIONS ARE ON A REPOSITORY (route_exact_target.go's banner,
// its repository rule; fleet_find's repo).
//
// A session is on repository R ("<owner>/<name>", lower-cased) when:
//
//   - its window's checkout's origin is R, as its host reports it
//     (mirror.SessionView.GitHubRepo), or
//   - muster recorded it creating a pull request of R, still inside
//     plugins.PRSessionRetention (session_prs: PRSessionStore.SessionPRs; a push
//     counts only through its pull request, so a branch merely pushed to R does
//     not put a session on R).
//
// The checkout FOLDER's name (SessionView.Repo) is never matched: it is a
// folder, not a repository, and the same word can name both.
//
// A repository is read out of a text STRUCTURALLY only (textRepos): an
// "<owner>/<name>" token, or an http(s)://github.com/<owner>/<name> URL, in
// the text's prose — never inside a fenced code block or a quoted or indented
// line (a log, a Go stack trace's "github.com/<owner>/<name>/pkg.Func", which
// also has no scheme). A bare word ("HQ", "ledger") names none, and a token
// that names no repository one of the owner's live sessions is on finds
// nothing.
//
// 🔴 A TEXT THAT MENTIONS A PULL REQUEST AT ALL NEVER ROUTES BY ITS
// REPOSITORY (namesPullRequest). Not a list of shapes — a list of shapes is
// walked by the next shape ("PR number 9917", "The 9917 PR", "MR 9917", a
// non-breaking space, full-width digits): the fallback is OFF whenever the
// text, its full-width ASCII read as ASCII ("ＰＲ 9917"; the full-width '＿'
// excepted, which stays a side), holds
//
//   - as a whole word in any case, PR, PRs, MR or MRs, or pull — "whole"
//     meaning no letter, digit or '_' on either side, where a Han, Hiragana,
//     Katakana or Hangul character, or the prolonged sound mark 'ー' (or its
//     half-width 'ｰ'), counts as a side, not a letter ("的PR9917需要",
//     "PRをレビュー", "サーバーPR9917");
//   - pull request or merge request, in any case, the two words apart or
//     joined by spaces, '_' or '-' ("pull_request", "PullRequest",
//     "merge-requests"), after such a side, or as Japanese, Chinese or
//     Korean write them (プルリク, プルリクエスト, マージリクエスト, 拉取请求,
//     合并请求, 合併請求, 풀 리퀘스트, 머지 리퀘스트);
//   - "pr"/"mr" glued to a number ("pr1431", "MR-12"), GitHub's autolink
//     "GH-N", or "pulls/N" (an API path), after such a side;
//   - a '#' or '!' right before a digit;
//   - or a "<owner>/<repo>#N" or its URL (prroute.Mentions),
//
// spaces and digits read as Unicode. Such an item may be about one pull
// request; the repository's one live session may be on another of its pull
// requests, the misroute the exact route was built against. A text that only
// says "pull" or "Mr" in passing is refused too, ON PURPOSE: a refusal puts the
// item in front of the owner, the safe side.
// ---------------------------------------------------------------------------

var (
	// repoURL is a GitHub repository's URL, with its scheme, any path after it.
	repoURL = regexp.MustCompile(`(?i)\bhttps?://(?:www\.)?github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)`)
	// repoToken is an "<owner>/<name>" token standing alone: not part of a
	// longer path or URL on either side, and not a pull request mention
	// ("<owner>/<repo>#N", which prroute.Mentions reads).
	repoToken = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.\-/:@])([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)(?:$|[^A-Za-z0-9_.\-/#@])`)
	// prWord is a mention of a pull request (namesPullRequest's rule, on
	// fullWidthToASCII's text): one of its words standing alone (prSide on
	// either side), "pull"/"merge" "request(s)" in any joining, "pr"/"mr"
	// glued to a number ("pr1431", "MR-12"), "GH-N", "pulls/N", or a '#' or
	// '!' right before a digit.
	prWord = regexp.MustCompile(`(?i)` + prSide + `(?:prs?|mrs?|pull)(?:$|` + prSideChar + `)` +
		`|` + prSide + `(?:pull|merge)[\s\p{Z}_-]*requests?` +
		`|` + prSide + `(?:(?:pr|mr)[#:_-]*|gh-|pulls/)\p{Nd}` +
		`|` + prNativeWords +
		`|[#!]\p{Nd}`)
)

const (
	// prSideChar is a character that ends a word for prWord: anything but a
	// letter, digit or '_' (by Unicode), or a Han, Hiragana, Katakana or Hangul
	// character — those scripts write no space between words, so "的PR9917"
	// holds the word PR.
	// The katakana prolonged sound mark (U+30FC, and its half-width U+FF70)
	// is a letter of Script=Common, so it is listed by hand: "サーバーPR9917".
	prSideChar = `[^\p{L}\p{N}_]|[\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}\x{30FC}\x{FF70}]`
	// prNativeWords is "pull request" or "merge request" as Japanese,
	// Chinese and Korean write them: プルリク(エスト), マージリクエスト, 拉取请求
	// (請求), 合并请求, 合併請求, 풀 리퀘스트, 머지 리퀘스트 (spaced or not). Those
	// scripts need no side: the words are distinctive by themselves.
	prNativeWords = `(?:プルリク|マージリクエスト|拉取[请請]求|合[并併][请請]求|(?:풀|머지)[\s\p{Z}]*리퀘스트)`
	// prSide is the start of the text or a prSideChar.
	prSide = `(?:^|` + prSideChar + `)`
)

// fullWidthToASCII is text with every full-width ASCII form (U+FF01–U+FF5E:
// "ＰＲ", "＃", "９") read as its ASCII character, except the full-width low
// line '＿' (U+FF3F): it stays a word's side, as it was before this read
// ("x＿PR 9917"), where '_' would join "x" and "PR" into one word.
func fullWidthToASCII(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0xFF01 && r <= 0xFF5E && r != 0xFF3F {
			return r - 0xFEE0
		}
		return r
	}, text)
}

// namesPullRequest reports whether text mentions a pull request at all (the
// banner's rule: prroute.Mentions, or prWord, on the text with its full-width
// ASCII read as ASCII). THE one predicate the repository fallback and
// fleet_find's pr argument share.
func namesPullRequest(text string) bool {
	text = fullWidthToASCII(text)
	return len(prroute.Mentions(text)) > 0 || prWord.MatchString(text)
}

// oneRef is a reference to ONE pull request for namesOnePullRequest: "PR 123",
// "pull request #123", "MR!12", "pr1431", "GH-12", "pulls/12", or "#123" (or
// "!123") standing alone as a number, which "#1a73e8" is not.
var oneRef = regexp.MustCompile(`(?i)` + prSide + `(?:(?:pr|mr|(?:pull|merge)[\s\p{Z}_-]*request)[\s\p{Z}#!:_/-]*(?:(?:number|no\.?)[\s\p{Z}]*)?|gh-|pulls?/)\p{Nd}+(?:$|` + prSideChar + `)` +
	`|` + prNativeWords + `[\s\p{Z}#!:]*\p{Nd}` +
	`|` + prSide + `[#!]\p{Nd}+(?:$|` + prSideChar + `)`)

// namesOnePullRequest reports whether text refers to a PARTICULAR pull request:
// "<owner>/<repo>#N" or its URL (prroute.Mentions), or oneRef.
//
// 🔴 NARROWER THAN namesPullRequest ON PURPOSE, AND FOR judgeTask ALONE. There, a
// mention of pull requests in general ("open a PR when done", "pull the usage
// numbers") only turned the repository fallback off, the safe side. As a bar to
// judging it sent plain requests to the owner's board. What must never be judged
// is a task about one pull request, which may be another session's.
func namesOnePullRequest(text string) bool {
	text = fullWidthToASCII(text)
	return len(prroute.Mentions(text)) > 0 || oneRef.MatchString(text)
}

var (
	// htmlPre and htmlQuote are an HTML <pre> and <blockquote> element, its
	// content included (RE2 has no backreference, so one pattern each).
	htmlPre   = regexp.MustCompile(`(?is)<pre\b[^>]*>.*?</pre\s*>`)
	htmlQuote = regexp.MustCompile(`(?is)<blockquote\b[^>]*>.*?</blockquote\s*>`)
	// inlineCode is a Markdown code span on one line.
	inlineCode = regexp.MustCompile("`[^`\n]*`")
)

// proseLines is text without what is not prose — where logs, stack traces
// and pasted output sit: HTML <pre> and <blockquote> elements, fenced code
// blocks (``` or ~~~), quoted (">") or indented lines (a tab, four spaces, or
// any indent with a non-ASCII space such as a non-breaking one), and inline
// code spans.
func proseLines(text string) string {
	text = htmlQuote.ReplaceAllString(htmlPre.ReplaceAllString(text, "\n"), "\n")
	var b strings.Builder
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || strings.HasPrefix(t, ">") || indentedLine(line) {
			continue
		}
		b.WriteString(inlineCode.ReplaceAllString(line, " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// indentedLine reports whether line is indented as code or a quoted log is:
// its leading space holds a tab or a non-ASCII space (a non-breaking one),
// or is four spaces or more.
func indentedLine(line string) bool {
	n := 0
	for _, r := range line {
		if !unicode.IsSpace(r) {
			break
		}
		if r == '\t' || r > unicode.MaxASCII {
			return true
		}
		n++
	}
	return n >= 4
}

// maxTextRepos bounds how many repositories textRepos reads from one text: a
// message is bounded work however many paths it spells.
const maxTextRepos = 20

// textRepos is the repositories text names structurally, lower-cased and
// distinct, in order (URLs first), at most maxTextRepos. A trailing '.' ends a
// sentence, not the name.
func textRepos(text string) []string {
	text = proseLines(text)
	var out []string
	add := func(owner, name string) {
		out = appendRepo(out, owner+"/"+strings.TrimRight(name, "."))
	}
	for _, g := range repoURL.FindAllStringSubmatch(text, -1) {
		if len(out) >= maxTextRepos {
			break
		}
		add(g[1], strings.TrimSuffix(g[2], ".git"))
	}
	// Word by word: the token pattern takes the character on each side, so
	// over the whole text two tokens one character apart would hide the second.
	for _, w := range strings.FieldsFunc(text, isRepoWordBreak) {
		if len(out) >= maxTextRepos {
			break
		}
		if g := repoToken.FindStringSubmatch(w); g != nil {
			add(g[1], g[2])
		}
	}
	return out
}

// isRepoWordBreak is what separates textRepos' words: space, and the
// punctuation prose puts around a name.
func isRepoWordBreak(r rune) bool {
	return strings.ContainsRune(" \t\r\n,;()[]<>`\"'", r)
}

// appendRepo is out with repo appended, lower-cased, when it is a GitHub
// repository's name (mirror.ValidGitHubRepo) and not already in out.
func appendRepo(out []string, repo string) []string {
	r := strings.ToLower(strings.TrimSpace(repo))
	if !mirror.ValidGitHubRepo(r) || slices.Contains(out, r) || len(out) >= maxTextRepos {
		return out
	}
	return append(out, r)
}

// addRepoTargets adds to x every one of the owner's online mirrored Claude
// Code sessions on one of repos (the rule above), with why: "repo <R>: its
// checkout's origin" and "repo <R>: created pull request <R>#N". A failed read
// of the sessions' pull requests fails x (failed, failedRepos): nothing is
// known, never a partial answer that could read as exactly one. ctx acts as
// the owner.
func (s *Server) addRepoTargets(ctx context.Context, q exactQuery, x *exactTargets) {
	var keys []string
	origin := map[string]string{}
	for _, e := range s.exactEntries(ctx, q) {
		key := e.SessionKey()
		if _, seen := origin[key]; seen {
			continue
		}
		origin[key] = strings.ToLower(e.GitHubRepo)
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return
	}
	var prs map[string][]plugins.PRSession
	if s.ext.PRSessions != nil {
		var err error
		if prs, err = s.ext.PRSessions.SessionPRs(ctx, keys, s.now().Add(-plugins.PRSessionRetention)); err != nil {
			s.logger.Printf("routes: the sessions' pull requests, for a repository: %v", err)
			x.failed, x.failedRepos = true, true
			return
		}
	}
	for _, repo := range q.repos {
		for _, sid := range keys {
			sub := focus.MirrorSubject(sid).String()
			if origin[sid] == repo {
				x.add(sub, "repo "+repo+": its checkout's origin")
			}
			for _, p := range prs[sid] {
				if ref := p.Ref(); strings.HasPrefix(ref, repo+"#") {
					x.add(sub, "repo "+repo+": created pull request "+ref)
				}
			}
		}
	}
}
