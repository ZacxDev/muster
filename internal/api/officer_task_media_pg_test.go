package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
)

// A TASK'S FILES AS AN OFFICER'S POST MEDIA (officer_task_media.go) over real
// Postgres: officer_post_draft takes task-<task>/<attachment> only for an
// image or video on a task this officer filed, and the plugin route serves
// its bytes only to the plugin of a draft naming it, while the draft is
// pending or approved. The ref shape, the route and the refusal words are
// literals here (the contract a plugin implements).

// attach puts a file on task id as its owner, and answers the attachment id.
func (w *outboundWorld) attach(id int64, name, ctype string, data []byte) int64 {
	w.t.Helper()
	a, err := w.srv.ext.Notes.AddAttachment(ownerSession(), id, notes.Attachment{Filename: name, ContentType: ctype, SizeBytes: int64(len(data)), Data: data})
	if err != nil {
		w.t.Fatal(err)
	}
	return a.ID
}

// taskMediaPost is officer_post_draft for a new post on example.forum naming
// media refs.
func taskMediaPost(refs ...string) string {
	b, _ := json.Marshal(map[string]any{"plugin": outboundPluginName, "venue": "example.forum", "target": map[string]string{"kind": "post"},
		"body": "Here is what it looks like.", "media": refs})
	return string(b)
}

func taskRef(task, att int64) string {
	return "task-" + strconv.FormatInt(task, 10) + "/" + strconv.FormatInt(att, 10)
}

// TestAnOfficerPostsOnlyItsOwnTasksImages: an image on a task the officer
// filed is accepted as a draft's medium; the same shape naming another
// officer's task, the owner's own task, a text file, a deleted attachment, a
// dismissed task or a malformed task ref is refused and files nothing; a
// plugin-resolved ref is unchanged (the control).
func TestAnOfficerPostsOnlyItsOwnTasksImages(t *testing.T) {
	w := officerTaskWorldWith(t, true, false)
	item := w.workItem("officer-task-media")
	mine := w.fileTask(item, "officer-task-fixture captures", "take captures").TaskID
	png := w.attach(mine, "capture-1.png", "image/png", outPNGBytes)
	text := w.attach(mine, "notes.txt", "text/plain", []byte("just some words, not an image"))
	gone := w.attach(mine, "capture-2.png", "image/png", outPNGBytes)
	owners := w.ownersOwnTask("officer-task-fixture owners")
	ownersPNG := w.attach(owners, "owner.png", "image/png", outPNGBytes)
	var others int64
	if err := w.f.pool.QueryRow(authz.System(context.Background()), `INSERT INTO notes (owner_id, title, body, created_by)
		VALUES (1, 'officer-task-fixture others', 'b', 'officer:marketing:another') RETURNING id`).Scan(&others); err != nil {
		t.Fatal(err)
	}
	othersPNG := w.attach(others, "other.png", "image/png", outPNGBytes)
	mine2 := w.fileTask(item, "officer-task-fixture second", "second").TaskID
	dropped := w.fileTask(item, "officer-task-fixture dropped", "dropped").TaskID
	droppedPNG := w.attach(dropped, "dropped.png", "image/png", outPNGBytes)
	if _, err := w.f.pool.Exec(authz.System(context.Background()), `DELETE FROM note_attachments WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	if err := w.srv.dismissTask(ownerSession(), dropped); err != nil {
		t.Fatal(err)
	}
	notMine := " is not a file on a task you filed"
	for _, c := range []struct{ ref, want string }{
		{taskRef(others, othersPNG), notMine},
		{taskRef(owners, ownersPNG), notMine},
		{taskRef(mine, text), " is not an image or a video (PNG, JPEG, WebP or MP4); it is text/plain"},
		{taskRef(mine, gone), notMine},
		{taskRef(dropped, droppedPNG), notMine},
		{taskRef(mine2, png), notMine}, // my attachment, named under my other task
		{"task-" + strconv.FormatInt(mine, 10) + "/0" + strconv.FormatInt(png, 10), notMine},
	} {
		id, out := w.postDraft(taskMediaPost(c.ref))
		if id != 0 || !strings.Contains(out, "media "+c.ref+c.want) {
			t.Errorf("media %s: %s; want refused with %q", c.ref, out, c.want)
		}
	}
	if id, out := w.postDraft(taskMediaPost(taskRef(mine, png))); id == 0 {
		t.Fatalf("its own task's image: %s", out)
	}
	if id, out := w.postDraft(taskMediaPost("launch/hero-1")); id == 0 {
		t.Fatalf("control: a plugin-resolved ref: %s", out)
	}
	var drafts int
	if err := w.f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM plugin_reply_drafts WHERE officer = 'marketing:example' AND message_id IS NULL`).Scan(&drafts); err != nil || drafts != 2 {
		t.Fatalf("drafts filed: %d (%v); want exactly the 2 accepted", drafts, err)
	}
}

// taskMediaGet is the route as token tok.
func (w *outboundWorld) taskMediaGet(tok string, draft, task, att int64) (int, string, http.Header) {
	rec := w.do("GET", "/plugin/v1/drafts/"+strconv.FormatInt(draft, 10)+"/task-media/"+strconv.FormatInt(task, 10)+"/"+strconv.FormatInt(att, 10), "", bearerTok(tok))
	return rec.Code, rec.Body.String(), rec.Header()
}

// TestTheTaskMediaRouteServesOnlyTheDraftsOwnPlugin: the draft's own plugin
// gets the bytes (typed, hashed, nosniff), and the checks listing names the
// route; another owner's plugin, an attachment the draft does not name, a
// draft past pending or approved, and a file whose task was dismissed are
// refused; the bytes then upload to the draft as any medium.
func TestTheTaskMediaRouteServesOnlyTheDraftsOwnPlugin(t *testing.T) {
	w := officerTaskWorldWith(t, true, false)
	item := w.workItem("officer-task-media-route")
	task := w.fileTask(item, "officer-task-fixture captures", "take captures").TaskID
	png := w.attach(task, "capture-1.png", "image/png", outPNGBytes)
	other := w.attach(task, "capture-2.png", "image/png", outPNGBytes)
	id, out := w.postDraft(taskMediaPost(taskRef(task, png)))
	if id == 0 {
		t.Fatal(out)
	}
	path := "/plugin/v1/drafts/" + strconv.FormatInt(id, 10) + "/task-media/" + strconv.FormatInt(task, 10) + "/" + strconv.FormatInt(png, 10)
	entry := w.checksEntry(id)
	if media, _ := entry["media"].([]any); len(media) != 1 || media[0].(map[string]any)["path"] != path {
		t.Fatalf("the checks listing's media: %v; want the ref with path %s", entry["media"], path)
	}
	code, body, h := w.taskMediaGet(w.tok, id, task, png)
	if code != http.StatusOK || body != string(outPNGBytes) || h.Get("Content-Type") != "image/png" ||
		h.Get(MediaSHA256Header) != sumHex(outPNGBytes) || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("the draft's own plugin: %d %q %v", code, body, h)
	}
	sameOwner, _, err := w.ps.CreatePlugin(ownerSession(), plugins.NewPlugin{Name: "example-mint", Label: "Another of the owner's", DataScope: "mint",
		Capabilities: []plugins.Capability{plugins.CapMessages, plugins.CapDraftChecks}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, tok string
		att       int64
		want      int
	}{
		{"another owner's plugin", w.outTok, png, http.StatusNotFound},
		{"another plugin of the same owner", sameOwner, png, http.StatusNotFound},
		{"an attachment the draft does not name", w.tok, other, http.StatusNotFound},
	} {
		if code, body, _ := w.taskMediaGet(c.tok, id, task, c.att); code != c.want || strings.Contains(body, string(outPNGBytes)) {
			t.Errorf("%s: %d %s; want %d and no bytes", c.name, code, body, c.want)
		}
	}
	// The bytes upload to the draft as any medium.
	if rec := w.upload(w.tok, id, taskRef(task, png), "image/png", outPNGBytes, sumHex(outPNGBytes)); rec.Code != http.StatusCreated {
		t.Fatalf("upload the served bytes: %d %s", rec.Code, rec.Body)
	}
	// A draft rejected: no longer served.
	if rec := w.rejectForm(id, ""); rec.Code >= 400 {
		t.Fatalf("reject: %d %s", rec.Code, rec.Body)
	}
	if code, body, _ := w.taskMediaGet(w.tok, id, task, png); code != http.StatusConflict || !strings.Contains(body, "the draft is rejected") {
		t.Errorf("a rejected draft: %d %s; want 409", code, body)
	}
	// A pending draft whose task is then dismissed: not served.
	id2, out := w.postDraft(taskMediaPost(taskRef(task, png)))
	if id2 == 0 {
		t.Fatal(out)
	}
	if err := w.srv.dismissTask(ownerSession(), task); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := w.taskMediaGet(w.tok, id2, task, png); code != http.StatusNotFound || strings.Contains(body, string(outPNGBytes)) {
		t.Errorf("a dismissed task's file: %d %s; want 404", code, body)
	}
}
