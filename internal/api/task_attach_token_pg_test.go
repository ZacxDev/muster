package api

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/notes"
)

// A SESSION DELIVERS AN OFFICER'S TASK'S FILES WITH THE OWNER'S TOKEN
// (task_attach.go, POST /api/tasks/{id}/attachments; `muster task attach`),
// over real Postgres and the real mux. The route and the kind are literals.

// TestAFileAddedWithTheOwnersTokenReachesTheOfficersTaskDone: a file added to
// an officer's task with its owner's personal token is a file of the task
// like any other — the task.done item its completion queues lists it, under
// the name it was given.
func TestAFileAddedWithTheOwnersTokenReachesTheOfficersTaskDone(t *testing.T) {
	w := officerTaskWorld(t, false)
	tok, _, err := apitokens.NewPG(w.f.pool).Create(ownerSession(), "cli", 0, apitokens.ScopeFull)
	if err != nil {
		t.Fatal(err)
	}
	item := w.workItem("officer-task-token-attach")
	id := w.fileTask(item, "officer-task-fixture token attach", "capture it").TaskID
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("file", "capture-token.png")
	_, _ = part.Write(outPNGBytes)
	_ = mw.Close()
	rec := w.do("POST", "/api/tasks/"+strconv.FormatInt(id, 10)+"/attachments", buf.String(), func(r *http.Request) {
		r.Header.Set("Content-Type", mw.FormDataContentType())
		r.Header.Set("Authorization", "Bearer "+tok)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("the owner's token adding a file: %d %.300s", rec.Code, rec.Body)
	}
	if _, err := w.srv.setNoteStatus(ownerSession(), writerHumanUI, id, notes.StatusComplete); err != nil {
		t.Fatal(err)
	}
	got := w.taskDoneItems(id)
	if len(got) != 1 {
		t.Fatalf("task.done items: %v; want 1", got)
	}
	atts, _ := got[0]["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("the task.done item's files: %v; want the one added with the token", got[0])
	}
	if a, _ := atts[0].(map[string]any); a["filename"] != "capture-token.png" || a["content_type"] != "image/png" {
		t.Fatalf("its file: %v; want capture-token.png, image/png", atts[0])
	}
}
