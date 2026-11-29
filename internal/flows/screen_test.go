package flows

import "testing"

// TestOnlyTheTaskIDIsExemptFromTheAgentTextScreen pins Param.ID: the screen in
// FileRequest skips exactly the parameters marked as closed identifiers, and
// that mark may sit only on a parameter whose pattern is the task-id pattern.
func TestOnlyTheTaskIDIsExemptFromTheAgentTextScreen(t *testing.T) {
	n := 0
	for _, f := range Catalogue() {
		for _, p := range f.Params {
			if p.ID != (p.Pattern == taskRE) {
				t.Errorf("%s.%s: ID=%v but its pattern is task-id=%v", f.Name, p.Name, p.ID, p.Pattern == taskRE)
			}
			n++
		}
	}
	if n < 5 {
		t.Fatalf("walked %d parameters", n)
	}
}
