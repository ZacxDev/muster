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
	"sync"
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
	// 🔴 The form part says octet-stream (multipart.CreateFormFile), so what is
	// stored is the SNIFFED type — what the task card draws a viewer item from
	// (ui noteAttachments; pinned there, from the stored type).
	rec = w.attachFileRequest(id, w.a.uid, "brief.pdf", []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n"), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("Add file of a PDF: %d %.300s", rec.Code, rec.Body)
	}
	types := map[string]string{}
	rows, err := w.pool.Query(authz.System(context.Background()), `SELECT filename, content_type FROM note_attachments WHERE note_id = $1`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, ct string
		if err := rows.Scan(&name, &ct); err != nil {
			t.Fatal(err)
		}
		types[name] = ct
	}
	if types["capture-1.png"] != "image/png" || types["brief.pdf"] != "application/pdf" {
		t.Errorf("stored types: %v; want the PNG image/png and the PDF application/pdf", types)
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

// TestAgentsCannotRacePastATasksFileCap: with 12 files on a task (added by
// its owner, whose door is not capped), 16 concurrent task_attach calls of one
// file each leave EXACTLY 20 — the count and the insert share the task row's
// lock — and each of the 8 calls that lost says why. (A race test: without
// the lock it fails most runs, not every one — measured 4 of 4 at 16 calls.)
func TestAgentsCannotRacePastATasksFileCap(t *testing.T) {
	w := newIsoWorld(t)
	id := w.a.task.ID
	for i := len(w.taskFiles(t, id)); i < 12; i++ {
		if rec := w.attachFileRequest(id, w.a.uid, "owner-"+strconv.Itoa(i)+".png", askMediaPNG, true); rec.Code != http.StatusOK {
			t.Fatalf("owner file %d: %d", i, rec.Code)
		}
	}
	ids := make([]string, 16)
	for i := range ids {
		code, up := w.askUpload(t, w.a.token, "race-"+strconv.Itoa(i)+".png", askMediaPNG)
		if code != http.StatusCreated {
			t.Fatalf("upload %d: %d", i, code)
		}
		ids[i] = up
	}
	var wg sync.WaitGroup
	refused := make([]string, len(ids))
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "task_attach", "arguments": map[string]any{"id": id, "attachment_ids": []string{ids[i]}}}})
			refused[i] = w.do(w.h, http.MethodPost, "/mcp", string(raw), cred{agentToken: w.a.token}).Body.String()
		}(i)
	}
	wg.Wait()
	if n := len(w.taskFiles(t, id)); n != 20 {
		t.Fatalf("after 16 concurrent attaches the task holds %d files, want exactly 20", n)
	}
	lost := 0
	for _, body := range refused {
		// refused either by the early count or, racing past it, by the
		// count under the task's lock
		if strings.Contains(body, "the most a task takes from agents") || strings.Contains(body, "a task holds at most 20") {
			lost++
		}
	}
	if lost != 8 {
		t.Fatalf("%d calls said the task is full, want 8", lost)
	}
}

// apiAttachRequest is POST /api/tasks/{id}/attachments with `file` parts
// (name → bytes, in order) and auth set on the request.
func (w *isoWorld) apiAttachRequest(id int64, files [][2]string, auth func(*http.Request)) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		part, _ := mw.CreateFormFile("file", f[0])
		_, _ = part.Write([]byte(f[1]))
	}
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/api/tasks/"+strconv.FormatInt(id, 10)+"/attachments", &buf)
	r.Host = "muster.test"
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if auth != nil {
		auth(r)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec
}

// bearerAuth sets tok as the request's bearer credential.
func bearerAuth(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

// TestTheOwnersTokenAddsAFileToTheirTask: POST /api/tasks/{id}/attachments
// with the task owner's own personal token stores the file on the task, as
// the browser's Add file does (the sniffed type, a media ref per file). Every
// other credential adds nothing: another user's personal token (404, as the
// browser door answers a task the caller cannot see), the shared hook token
// and the owner's agent's own token (403), the owner's plugin and device
// credentials (401) and a browser session (401). The browser door's checks
// hold: a file over 10 MiB, an empty file and none at all are refused.
func TestTheOwnersTokenAddsAFileToTheirTask(t *testing.T) {
	w := newIsoWorld(t)
	id := w.a.task.ID
	png := [][2]string{{"capture-api.png", string(askMediaPNG)}}
	before := len(w.taskFiles(t, id))
	for _, c := range []struct {
		who  string
		auth func(*http.Request)
		want int
	}{
		{"another user's personal token", bearerAuth(w.apiTokens[w.b.uid]), http.StatusNotFound},
		{"the shared hook token", func(r *http.Request) { r.Header.Set("X-Muster-Token", isoHookToken) }, http.StatusForbidden},
		{"the owner's agent's own token", func(r *http.Request) { r.Header.Set("X-Muster-Token", w.a.token) }, http.StatusForbidden},
		{"the owner's plugin token", bearerAuth(w.pluginTokens[w.a.uid]), http.StatusUnauthorized},
		{"the owner's device credential", bearerAuth(w.deviceTokens[w.a.uid]), http.StatusUnauthorized},
		{"the owner's browser session", func(r *http.Request) {
			r.Header.Set("Cookie", sessionCookieFor(w.srv))
			r.Header.Set("Origin", "http://muster.test")
			r.Header.Set(isoUserHeader, strconv.FormatInt(w.a.uid, 10))
		}, http.StatusUnauthorized},
	} {
		if rec := w.apiAttachRequest(id, png, c.auth); rec.Code != c.want {
			t.Errorf("%s: %d %.200s; want %d", c.who, rec.Code, rec.Body, c.want)
		}
	}
	mine := bearerAuth(w.apiTokens[w.a.uid])
	big := strings.Repeat("a", 10<<20+1)
	if rec := w.apiAttachRequest(id, [][2]string{{"big.txt", big}}, mine); rec.Code != http.StatusRequestEntityTooLarge ||
		!strings.Contains(rec.Body.String(), `over the 10 MiB limit for a single file. Nothing was added.`) {
		t.Errorf("a 10 MiB + 1 file: %d %.200s; want 413 in the browser door's words", rec.Code, rec.Body)
	}
	if rec := w.apiAttachRequest(id, [][2]string{{"empty.txt", ""}}, mine); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), `is empty: nothing was added`) {
		t.Errorf("an empty file: %d %s", rec.Code, rec.Body)
	}
	if rec := w.apiAttachRequest(id, nil, mine); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "choose a file to add") {
		t.Errorf("no file: %d %s", rec.Code, rec.Body)
	}
	if got := len(w.taskFiles(t, id)); got != before {
		t.Fatalf("refused requests stored %d files", got-before)
	}
	rec := w.apiAttachRequest(id, png, mine)
	if rec.Code != http.StatusOK {
		t.Fatalf("the owner's token: %d %.300s", rec.Code, rec.Body)
	}
	var out struct {
		TaskID      int64 `json:"task_id"`
		Attachments []struct {
			ID          int64  `json:"id"`
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			MediaRef    string `json:"media_ref"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.TaskID != id || len(out.Attachments) != 1 {
		t.Fatalf("the answer: %s (%v)", rec.Body, err)
	}
	a := out.Attachments[0]
	if a.Filename != "capture-api.png" || a.ContentType != "image/png" || a.MediaRef != "task-"+strconv.FormatInt(id, 10)+"/"+strconv.FormatInt(a.ID, 10) {
		t.Fatalf("the stored file: %+v; want capture-api.png, image/png (sniffed), its media ref", a)
	}
	if files := w.taskFiles(t, id); files["capture-api.png"] != string(askMediaPNG) || len(files) != before+1 {
		t.Fatalf("the task's files after the owner's token: %d", len(files))
	}
}
