package api

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// ADDING A FILE TO A TASK THAT EXISTS (task_attach.go) on the isolation
// world's real Postgres, upload service and mux: the owner's "Add file" route
// and an agent's task_attach, each through its REAL door. The route, the tool
// name and the refusal words are literals here.

// attachFileRequest is POST /tasks/{id}/attachments with one `file` part as
// user uid's browser session; sameOrigin false drops the Origin header (a
// cross-site form).
func (w *isoWorld) attachFileRequest(id, uid int64, name string, data []byte, sameOrigin bool) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if data != nil {
		part, _ := mw.CreateFormFile("file", name)
		_, _ = part.Write(data)
	}
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/tasks/"+strconv.FormatInt(id, 10)+"/attachments", &buf)
	r.Host = "muster.test"
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Cookie", sessionCookieFor(w.srv))
	r.Header.Set(isoUserHeader, strconv.FormatInt(uid, 10))
	r.Header.Set("HX-Request", "true")
	if sameOrigin {
		r.Header.Set("Origin", "http://muster.test")
	} else {
		r.Header.Set("Origin", "http://evil.example")
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec
}

// taskFiles is task id's attachments as the system reads them: name → bytes.
func (w *isoWorld) taskFiles(t *testing.T, id int64) map[string]string {
	t.Helper()
	rows, err := w.pool.Query(authz.System(context.Background()), `SELECT filename, data FROM note_attachments WHERE note_id = $1`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name string
		var data []byte
		if err := rows.Scan(&name, &data); err != nil {
			t.Fatal(err)
		}
		out[name] = string(data)
	}
	return out
}

// TestTheOwnersAddFilePutsAFileOnTheirTask: the task page's Add file stores
// the file on the task and answers its card; another user's
// session, a cross-site form, a file over 10 MiB and no file at all add
// nothing.
func TestTheOwnersAddFilePutsAFileOnTheirTask(t *testing.T) {
	w := newIsoWorld(t)
	id := w.a.task.ID
	before := len(w.taskFiles(t, id))
	if rec := w.attachFileRequest(id, w.b.uid, "intruder.png", askMediaPNG, true); rec.Code != http.StatusNotFound {
		t.Errorf("another user's session: %d %s; want 404", rec.Code, rec.Body)
	}
	if rec := w.attachFileRequest(id, w.a.uid, "cross-site.png", askMediaPNG, false); rec.Code < 400 {
		t.Errorf("a cross-site form: %d; want refused", rec.Code)
	}
	big := bytes.Repeat([]byte{'a'}, 10<<20+1)
	if rec := w.attachFileRequest(id, w.a.uid, "big.txt", big, true); rec.Code != http.StatusRequestEntityTooLarge && rec.Code != http.StatusBadRequest {
		t.Errorf("an 10 MiB + 1 file: %d %.200s; want refused", rec.Code, rec.Body)
	}
	if rec := w.attachFileRequest(id, w.a.uid, "", nil, true); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "choose a file to add") {
		t.Errorf("no file: %d %s", rec.Code, rec.Body)
	}
	if got := len(w.taskFiles(t, id)); got != before {
		t.Fatalf("refused requests stored %d files", got-before)
	}
	rec := w.attachFileRequest(id, w.a.uid, "capture-1.png", askMediaPNG, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="task-`+strconv.FormatInt(id, 10)+`"`) {
		t.Fatalf("the owner's Add file: %d %.300s", rec.Code, rec.Body)
	}
	if files := w.taskFiles(t, id); files["capture-1.png"] != string(askMediaPNG) || len(files) != before+1 {
		t.Fatalf("the task's files after Add file: %v", len(files))
	}
}

// taskAttachCall calls task_attach over POST /mcp as tok's agent: the
// tool's text and whether it is a tool error.
func (w *isoWorld) taskAttachCall(t *testing.T, tok string, args map[string]any) (string, bool) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "task_attach", "arguments": args}})
	rec := w.do(w.h, http.MethodPost, "/mcp", string(raw), cred{agentToken: tok})
	var reply struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
		Error *struct{ Message string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Error != nil || len(reply.Result.Content) == 0 {
		t.Fatalf("task_attach: HTTP %d %s", rec.Code, rec.Body)
	}
	return reply.Result.Content[0].Text, reply.Result.IsError
}

// TestAnAgentAttachesFilesOnlyToTheTaskItWasStartedFor: an agent uploads a
// file as it would for an ask (POST /agent/ask-attachments, its own token)
// and task_attach puts it on the task it was started for, audited; the same
// call naming another task of its owner's, another user's upload, or paths
// is refused and adds nothing.
func TestAnAgentAttachesFilesOnlyToTheTaskItWasStartedFor(t *testing.T) {
	w := newIsoWorld(t)
	code, mine := w.askUpload(t, w.a.token, "capture-2.png", askMediaPNG)
	if code != http.StatusCreated || mine == "" {
		t.Fatalf("A's upload: %d", code)
	}
	code, theirs := w.askUpload(t, w.b.token, "theirs.png", askMediaPNG)
	if code != http.StatusCreated {
		t.Fatalf("B's upload: %d", code)
	}
	own, other := w.a.task.ID, w.aTask2.ID
	beforeOwn, beforeOther := len(w.taskFiles(t, own)), len(w.taskFiles(t, other))
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"another task of A's", map[string]any{"id": other, "attachment_ids": []string{mine}}, "no such task: " + strconv.FormatInt(other, 10)},
		{"B's upload", map[string]any{"id": own, "attachment_ids": []string{theirs}}, "no such upload to attach"},
		{"paths", map[string]any{"id": own, "attachments": []string{"shot.png"}}, "ccd ask-attach"},
	} {
		if text, isErr := w.taskAttachCall(t, w.a.token, c.args); !isErr || !strings.Contains(text, c.want) {
			t.Errorf("%s: %s; want refused with %q", c.name, text, c.want)
		}
	}
	if len(w.taskFiles(t, own)) != beforeOwn || len(w.taskFiles(t, other)) != beforeOther {
		t.Fatal("a refused task_attach stored a file")
	}
	text, isErr := w.taskAttachCall(t, w.a.token, map[string]any{"id": own, "attachment_ids": []string{mine}})
	if isErr {
		t.Fatalf("task_attach on its own task: %s", text)
	}
	files := w.taskFiles(t, own)
	if len(files) != beforeOwn+1 || files["capture-2.png"] != string(askMediaPNG) {
		t.Fatalf("its task's files: %d, capture-2.png present %v", len(files), files["capture-2.png"] != "")
	}
	var by string
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT detail->>'by' FROM audit_log WHERE action = 'task.attach' AND object = $1`,
		"task:"+strconv.FormatInt(own, 10)).Scan(&by); err != nil || by != w.a.agent.Name {
		t.Fatalf("the attach's audit row names %q (%v), want %q", by, err, w.a.agent.Name)
	}
}
