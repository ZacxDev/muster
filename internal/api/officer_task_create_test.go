package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/notes"
)

// TestATaskAnOfficerFiledNamesTheOfficerInWords: the task's notifications
// name the officer that filed it (created_by "officer:<id>") in words — never
// its id, and never nothing.
func TestATaskAnOfficerFiledNamesTheOfficerInWords(t *testing.T) {
	by := "officer:marketing:example"
	if got := taskCreator(notes.Note{ID: 7, Title: "Take captures", CreatedBy: &by}); got != "Marketing officer (Example)" {
		t.Fatalf("taskCreator = %q, want %q", got, "Marketing officer (Example)")
	}
}
