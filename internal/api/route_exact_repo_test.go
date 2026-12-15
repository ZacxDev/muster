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
