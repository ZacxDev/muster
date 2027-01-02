package api

import (
	"reflect"
	"testing"
)

// TestARepoIsReadOutOfTextStructurallyOnly: textRepos reads "<owner>/<name>"
// tokens and github.com URLs, lower-cased, URLs first, each once; never a bare
// word, a longer path's middle, a pull request mention ("<owner>/<repo>#N",
// which prroute reads), or the path after a URL's repository.
//
// RED by mutation: the left boundary dropped (internal/api read out of
// "src/internal/api/x.go"), the '#' exclusion dropped (acme/tool from
// "acme/tool#12"), or the URL's case kept.
func TestARepoIsReadOutOfTextStructurallyOnly(t *testing.T) {
	text := "The session working on HQ itself. Build of acme-labs/ledger-core failed; see " +
		"https://github.com/Acme-Labs/Parcel-UI/pull/3 and (acme-labs/ledger-core). Path src/internal/api/x.go, " +
		"pull request acme/tool#12, branch feat/quill-index. A trailing one: acme-labs/orbit-sched."
	want := []string{"acme-labs/parcel-ui", "acme-labs/ledger-core", "feat/quill-index", "acme-labs/orbit-sched"}
	if got := textRepos(text); !reflect.DeepEqual(got, want) {
		t.Fatalf("textRepos =\n  %q\nwant\n  %q", got, want)
	}
	if got := textRepos("HQ ledger-core parcel"); len(got) != 0 {
		t.Fatalf("bare words read as repositories: %q", got)
	}
}

// TestAnyMentionOfAPullRequestTurnsTheRepoFallbackOff: namesPullRequest is
// "mentions a pull request at all", by Unicode, not a list of shapes; and a
// text with no such word or sign is not one (so it may route by repository).
//
// RED at a67ec20b6 from "PR number 9917" on. RED by mutation: the '#'/'!'
// arm dropped ("Item #９９１７", "(!9917)"), the glued arm dropped ("pr1431",
// "mr-12", "pr_12"), or the whole-word arm reduced to a shape list.
func TestAnyMentionOfAPullRequestTurnsTheRepoFallbackOff(t *testing.T) {
	for _, text := range []string{
		"acme/x#12", "https://github.com/acme/x/pull/12", "PR #9917", "pull/9917", "pr1431", "pull request 9917",
		"PR number 9917", "pull request number 9917", "PR no. 9917", "The 9917 PR", "PR\u00a09917", "MR 9917",
		"MR\u00a09917", "PR #９９１７", "Item #９９１７", "(!9917)", "merge-request 4", "two PRs landed", "mr-12", "pr_12",
		"Please pull the latest.", "Mrs. Robinson", // conservative: "MRs" in any case is a mention
	} {
		if !namesPullRequest(text) {
			t.Errorf("namesPullRequest(%q) = false, want true", text)
		}
	}
	for _, text := range []string{
		"The nightly build of acme-labs/ledger-core failed at the migrate step.",
		"See https://github.com/acme-labs/ledger-core/actions for the failed run.",
		"Spring cleanup of the parcel prompts; 3 imports failed.", "a prism and a primer", "the primary premise",
	} {
		if namesPullRequest(text) {
			t.Errorf("namesPullRequest(%q) = true, want false", text)
		}
	}
}

// TestRound3PullRequestShapesTurnTheRepoFallbackOff (REGRESSION, #1431's
// round 3): CJK text (Han, Hiragana, Katakana, Hangul are word sides, not
// letters), full-width ASCII, GitHub's "GH-N" autolink, the pull_request
// family and an API "pulls/N" path each mention a pull request; a CJK or
// full-width text with none of them still does not.
//
// RED at ee1997feb for every positive case. RED by mutation, each arm by its
// own cases: the CJK side dropped ("的PR9917", "のPR9917", "PR需要", "PRを",
// "PR을"), the full-width read dropped ("ＰＲ 9917", "ｐｒ９９１７", "Item ＃9917"),
// "gh-" dropped ("GH-9917"), the pull/merge-request arm reduced to merge
// ("pull_request 9917", "pullrequest", "PullRequest"), "pulls/" dropped
// ("/pulls/9917"). "Item ＃9917" was green at ee1997feb (its '＃' was listed
// then): it guards the full-width read, it is not a regression case.
func TestRound3PullRequestShapesTurnTheRepoFallbackOff(t *testing.T) {
	for _, text := range []string{
		"仓库 acme-labs/ledger-core 的PR9917需要rebase",
		"リポジトリ acme-labs/ledger-core のPR9917はリベースが必要です",
		"仓库 acme-labs/ledger-core 的 PR需要rebase",
		"acme-labs/ledger-core のPRをレビューしてください",
		"acme-labs/ledger-core PR을 리뷰해 주세요",
		"ＰＲ 9917 on acme-labs/ledger-core needs a rebase",
		"ｐｒ９９１７ needs a rebase",
		"Item ＃9917 needs a rebase",
		"GH-9917 needs a rebase", "see gh-9917",
		"pull_request 9917", "the pullrequest needs a rebase", "PullRequest 9917",
		"see /repos/acme-labs/ledger-core/pulls/9917",
	} {
		if !namesPullRequest(text) {
			t.Errorf("namesPullRequest(%q) = false, want true", text)
		}
	}
	for _, text := range []string{
		"仓库 acme-labs/ledger-core 的夜间构建失败了",
		"リポジトリ acme-labs/ledger-core の夜間ビルドが失敗しました",
		"ａｃｍｅ build failed at step ３", "a high-5 for the 3.2GHz build", "see /repos/acme-labs/ledger-core/pulls",
		"the upull_requests table",
	} {
		if namesPullRequest(text) {
			t.Errorf("namesPullRequest(%q) = true, want false", text)
		}
	}
}

// TestCJKWordsAndTheProlongedMarkTurnTheRepoFallbackOff (REGRESSION, #1440's
// round 1): "pull request" or "merge request" written in Japanese, Chinese
// or Korean, and "PR" after the prolonged sound mark 'ー' (full or
// half-width: a Script=Common letter, so not a CJK side by script) each
// mention a pull request; a full-width '＿' stays a side ("x＿PR 9917"); a
// CJK text naming none of them still does not.
//
// RED at ee1997feb and at 92fc67e89 for the native words and the 'ー' cases;
// "x＿PR 9917" is RED at 92fc67e89 only (that commit's full-width read made
// '＿' a '_'). "テストPR 9917" (its side is the Katakana 'ト') is green at
// 92fc67e89: it pins \p{Katakana} in prSideChar, which no other case did.
// RED by mutation: prNativeWords dropped (the native words), U+30FC/U+FF70
// dropped from prSideChar (the 'ー'/'ｰ' cases), \p{Katakana} dropped
// ("テストPR 9917"), '＿' folded again ("x＿PR 9917").
func TestCJKWordsAndTheProlongedMarkTurnTheRepoFallbackOff(t *testing.T) {
	for _, text := range []string{
		"プルリク9917をレビュー", "acme-labs/ledger-core のプルリクエストを確認してください",
		"マージリクエスト 9917", "仓库的拉取请求9917需要rebase", "合并请求 9917", "合併請求 9917",
		"풀 리퀘스트 9917", "풀리퀘스트 9917", "머지 리퀘스트 9917",
		"サーバーPR9917を確認", "データーPRをレビュー", "ｻｰﾊﾞｰPR9917",
		"テストPR 9917",
		"x＿PR 9917",
	} {
		if !namesPullRequest(text) {
			t.Errorf("namesPullRequest(%q) = false, want true", text)
		}
	}
	for _, text := range []string{
		"サーバーの夜間ビルドが失敗しました", "プルーフを確認してください", "풀 빌드가 실패했습니다",
		"仓库的请求超时了", "x＿PRINT 9917",
	} {
		if namesPullRequest(text) {
			t.Errorf("namesPullRequest(%q) = true, want false", text)
		}
	}
}

// TestRepoExtractionSkipsHTMLCodeAndIndentedLines: a repository inside an
// HTML <pre> or <blockquote>, an inline code span, or a line indented with a
// non-breaking space is not read; one in prose beside them is.
func TestRepoExtractionSkipsHTMLCodeAndIndentedLines(t *testing.T) {
	text := "<pre>acme/pre-one</pre> <blockquote>\nacme/quote-two\n</blockquote> Use `acme/code-three` here.\n" +
		"\u00a0\u00a0acme/nbsp-four\nThe build of acme/prose-five failed."
	if got, want := textRepos(text), []string{"acme/prose-five"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("textRepos = %q, want %q", got, want)
	}
}

// TestOnlyAReferenceToOnePullRequestBarsJudging: judging a task's session is
// barred by a reference to one pull request, never by the subject coming up. The
// repository fallback's wider rule (namesPullRequest) is unchanged: every text
// here is still one to it.
func TestOnlyAReferenceToOnePullRequestBarsJudging(t *testing.T) {
	for text, one := range map[string]bool{
		"Follow-up on acme/x#12.": true, "See https://github.com/acme/x/pull/12": true, "PR 123 needs a look": true, "PR #9917": true,
		"pull request 4 is stale": true, "pull request no. 4": true, "merge-request 4": true, "pr1431": true, "MR-12": true, "GH-9917": true,
		"pulls/9917": true, "Finish #123.": true, "(!9917)": true, "的PR9917": true, "PR\u00a0#９９１７": true, "プルリク 12": true,

		"Open a PR when done.": false, "Pull the usage numbers for 3 teams": false, "Make the button #1a73e8": false,
		"Two PRs landed last week": false, "Send a pull request for each of the 4 regions": false, "Please pull the latest.": false,
	} {
		if got := namesOnePullRequest(text); got != one {
			t.Errorf("namesOnePullRequest(%q) = %v, want %v", text, got, one)
		}
		if !namesPullRequest(text) {
			t.Errorf("the repository fallback's rule no longer sees %q", text)
		}
	}
}
