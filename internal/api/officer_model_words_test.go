package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
)

// TestACustomModelIsPlainWordsWithItsIdBehindTheInfo: an officer on a model
// muster does not name (an id outside Claude's) says "A custom model" in the
// head's top layer — never the id — and the id is the ⓘ's model line.
// Control: an alias still reads by its name.
func TestACustomModelIsPlainWordsWithItsIdBehindTheInfo(t *testing.T) {
	const id = "acme-reasoner-7b-q4"
	v := declaredOfficerView{ID: "scout:main", Backend: officers.BackendBuiltin, Runtime: officers.RuntimePod, Model: id}
	if got := officerModelWords(v); got != "A custom model" {
		t.Errorf("the model in words: %q, want %q", got, "A custom model")
	}
	if got := officerModelWords(declaredOfficerView{Model: id + "[1m]"}); got != "A custom model, with the long context" {
		t.Errorf("with the long context: %q", got)
	}
	if uses := officerUsesHTML(officerScope{}, v); strings.Contains(uses, id) {
		t.Errorf("the head's top layer shows the id:\n%s", uses)
	}
	if got := officerModelSheetCode(v); got != " · model "+id {
		t.Errorf("the ⓘ's model line: %q, want the id", got)
	}
	if got := officerModelWords(declaredOfficerView{Model: "sonnet"}); got != "Sonnet" {
		t.Errorf("control: sonnet reads %q", got)
	}
}
