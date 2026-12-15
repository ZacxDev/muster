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
