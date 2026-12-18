package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// renameChat POSTs name to chat sid's rename route under chief id, with the
// query q (current=, surface=), as the operator (user 1).
func (f *chatsFixture) renameChat(t *testing.T, id, sid int64, q, name string) *httptest.ResponseRecorder {
	t.Helper()
	path := "/agents/" + strconv.FormatInt(id, 10) + "/sessions/" + strconv.FormatInt(sid, 10) + "/rename"
	if q != "" {
		path += "?" + q
	}
	body, hdr := form(url.Values{"name": {name}})
	return f.call(t, http.MethodPost, path, body, merge(f.operator(), hdr))
}

// chatNameRule is the rename route's refusal of a name, as it reads.
const chatNameRule = "a chat's name is 1 to 60 characters of plain text"

// titleOf is chat sid's stored title (system scope).
func (f *chatsFixture) titleOf(t *testing.T, sid int64) string {
	t.Helper()
	var title string
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT title FROM chat_sessions WHERE id = $1`, sid).Scan(&title); err != nil {
		t.Fatal(err)
	}
	return title
}

// TestARenameNamesTheChiefsChatWhereverTheOperatorIs: the sessions dropdown's
// Rename (POST /agents/{id}/sessions/{sid}/rename, name) stores the chat's
// title, trimmed, and answers with the chat the operator is ON (current=) —
// renaming ANOTHER chat never moves them: the page's HX-Redirect names the
// primary they were on, the panel's body is drawn on the chat it names. The
// new name is the row's on the next draw, and the bar's on that chat.
//
// The names are pairwise distinct and none is a chat's first-message title,
// so a write to the wrong chat, or no write, reads differently.
func TestARenameNamesTheChiefsChatWhereverTheOperatorIs(t *testing.T) {
	f := newChatsFixture(t, "")
	ctx := asUser(1)
	primary, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	mk := func() agents.ChatSession {
		s, err := f.srv.ext.Agents.CreateSession(ctx, f.chief.ID, f.chief.Name)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	side, other := mk(), mk()
	cur := func(id int64) string { return ui.ChiefCurrentParam + "=" + strconv.FormatInt(id, 10) }

	// On the page, from the primary: the side chat is named, the page stays on
	// the primary.
	w := f.renameChat(t, f.chief.ID, side.ID, cur(primary.ID), "  Release notes  ")
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") != ui.AgentSessionHref(f.chief.Name, primary.ID) {
		t.Fatalf("rename on the page: %d → %q, want 200 → %q", w.Code, w.Header().Get("HX-Redirect"), ui.AgentSessionHref(f.chief.Name, primary.ID))
	}
	if got := f.titleOf(t, side.ID); got != "Release notes" {
		t.Errorf("the side chat's title is %q, want %q", got, "Release notes")
	}
	if got := f.titleOf(t, other.ID); got != "" {
		t.Errorf("the other chat's title moved to %q", got)
	}

	// In the panel, from the other side chat: the panel body is drawn on it.
	w = f.renameChat(t, f.chief.ID, side.ID, "surface=chief-panel&"+cur(other.ID), "Ship list")
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") != "" ||
		!strings.Contains(w.Body.String(), `data-chief-active-session="`+strconv.FormatInt(other.ID, 10)+`"`) {
		t.Fatalf("rename in the panel: %d (HX-Redirect %q), want 200 and the panel body on chat %d", w.Code, w.Header().Get("HX-Redirect"), other.ID)
	}
	if got := f.titleOf(t, side.ID); got != "Ship list" {
		t.Errorf("the side chat's title is %q, want %q", got, "Ship list")
	}

	// The row says the new name; on the chat itself, so does the bar.
	page := f.call(t, http.MethodGet, ui.AgentSessionHref(f.chief.Name, side.ID), nil, f.operator())
	html := page.Body.String()
	if page.Code != http.StatusOK || !strings.Contains(html, `data-chief-chat-row="`+strconv.FormatInt(side.ID, 10)+`" title="Ship list"`) {
		t.Errorf("the page's row of the renamed chat does not say its name (%d)", page.Code)
	}
	if !strings.Contains(html, `data-chief-current-chat="`+strconv.FormatInt(side.ID, 10)+`"`) ||
		!strings.Contains(html, `<span class="sr-only">Session: </span><span data-chief-current-chat-name="" class="min-w-[4rem] truncate">Ship list</span>`) {
		t.Error("the bar does not name the renamed chat on screen by its new name")
	}

	// A later message does not rename it back (a title is derived only while
	// it is blank).
	if _, err := agents.NewPG(f.pool).AddChatMessage(ctx, agents.ChatMessage{AgentID: f.chief.ID, SessionID: side.ID, Role: "user", Content: "what is next"}); err != nil {
		t.Fatal(err)
	}
	if got := f.titleOf(t, side.ID); got != "Ship list" {
		t.Errorf("a later message renamed the chat to %q", got)
	}
}

// TestARenameIsRefusedOffItsRules: each refusal writes nothing — a name that
// is not 1 to 60 characters of one line (400, the name rule every session
// name has: focus.CleanName), another owner's chief (404), another owner's
// chat under your own chief's id (404), and your own non-chief agent's chat
// under your chief's id (404). 60 characters is a name (the boundary).
func TestARenameIsRefusedOffItsRules(t *testing.T) {
	f := newChatsFixture(t, "")
	ctx := asUser(1)
	primary, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	side, err := f.srv.ext.Agents.CreateSession(ctx, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	cur := ui.ChiefCurrentParam + "=" + strconv.FormatInt(primary.ID, 10)
	sys := authz.System(context.Background())
	if _, err := f.pool.Exec(sys, `UPDATE chat_sessions SET title = 'kept as it was' WHERE id = $1`, side.ID); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"", "   ", strings.Repeat("x", 61)} {
		w := f.renameChat(t, f.chief.ID, side.ID, cur, bad)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), chatNameRule) {
			t.Errorf("name %q: %d %q, want 400 saying %q", bad, w.Code, w.Body.String(), chatNameRule)
		}
	}
	if got := f.titleOf(t, side.ID); got != "kept as it was" {
		t.Errorf("a refused name was stored: %q", got)
	}

	// Another owner, with a chief and a chat of their own.
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
	var other int64
	if err := f.pool.QueryRow(sys, `INSERT INTO users (role, display_name) VALUES ('member', $1) RETURNING id`, "rename-other-"+stamp).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(sys, `DELETE FROM users WHERE id = $1`, other) })
	theirs, err := agents.NewPG(f.pool).Create(asUser(other), agents.Agent{Name: "otherrename-" + stamp, Namespace: "devpod-otherrename-" + stamp,
		DisplayName: "chief", Status: agents.StatusRunning, HooksToken: "other-rename-token-" + stamp})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(sys, `DELETE FROM agents WHERE id = $1`, theirs.ID) })
	theirChat, err := agents.NewPG(f.pool).CreateSession(asUser(other), theirs.ID, theirs.Name)
	if err != nil {
		t.Fatal(err)
	}
	// One of YOUR OWN agents that is not the chief, with a chat: only the
	// same-agent check tells it apart from one of the chief's.
	worker, err := agents.NewPG(f.pool).Create(ctx, agents.Agent{Name: "ownrenameworker-" + stamp, Namespace: "devpod-ownrenameworker-" + stamp,
		Status: agents.StatusRunning, HooksToken: "own-rename-worker-token-" + stamp})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(sys, `DELETE FROM agents WHERE id = $1`, worker.ID) })
	workerChat, err := agents.NewPG(f.pool).CreateSession(ctx, worker.ID, worker.Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what    string
		id, sid int64
	}{
		{"another owner's chief", theirs.ID, theirChat.ID},
		{"another owner's chat under your chief", f.chief.ID, theirChat.ID},
		{"your own non-chief agent's chat under your chief", f.chief.ID, workerChat.ID},
		{"your own worker as the chief", worker.ID, workerChat.ID},
	} {
		if w := f.renameChat(t, c.id, c.sid, cur, "taken over"); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", c.what, w.Code)
		}
	}
	for _, sid := range []int64{theirChat.ID, workerChat.ID} {
		if got := f.titleOf(t, sid); got == "taken over" {
			t.Errorf("chat %d was renamed by a refused request", sid)
		}
	}

	// The boundary: 60 characters is a name.
	sixty := strings.Repeat("y", 60)
	if w := f.renameChat(t, f.chief.ID, side.ID, cur, sixty); w.Code != http.StatusOK {
		t.Errorf("a 60-character name: %d, want 200", w.Code)
	}
	if got := f.titleOf(t, side.ID); got != sixty {
		t.Errorf("the 60-character name stored as %q", got)
	}
}

// TestARenamedNameIsStoredCleaned: the route cleans a name by the session-name
// rule (focus.CleanName) before storing it — a newline is a space, a control
// character and a bidi override (U+202E) are dropped, runs of space are one —
// so a name cannot reorder or break the row it is drawn on. RED if the route
// only trimmed it.
func TestARenamedNameIsStoredCleaned(t *testing.T) {
	f := newChatsFixture(t, "")
	ctx := asUser(1)
	primary, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	side, err := f.srv.ext.Agents.CreateSession(ctx, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	cur := ui.ChiefCurrentParam + "=" + strconv.FormatInt(primary.ID, 10)
	if w := f.renameChat(t, f.chief.ID, side.ID, cur, "  Ship‮  list\nnext\x07 "); w.Code != http.StatusOK {
		t.Fatalf("rename: %d %q", w.Code, w.Body.String())
	}
	if got, want := f.titleOf(t, side.ID), "Ship list next"; got != want {
		t.Errorf("stored %q, want %q", got, want)
	}
}

// TestPlusDoesNotHandBackARenamedEmptyChat: "+" reuses the newest side chat
// while it is empty (a double tap opens one chat) — but not once it is NAMED:
// "+", rename the empty chat, "+" again opens a NEW chat, not the named one.
// The control: with no rename, the second "+" does reuse it. RED while reuse
// looked at messages alone.
func TestPlusDoesNotHandBackARenamedEmptyChat(t *testing.T) {
	f := newChatsFixture(t, "")
	ctx := asUser(1)
	primary, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	plus := func() string {
		t.Helper()
		w := f.post(t, ui.ChiefSideChatPath(f.chief.ID))
		to := w.Header().Get("HX-Redirect")
		if w.Code != http.StatusOK || to == "" {
			t.Fatalf("+: %d → %q", w.Code, to)
		}
		return mustSessionOf(t, to)
	}
	first := plus()
	if again := plus(); again != first {
		t.Fatalf("control: a second + on an empty, unnamed chat opened %s, want it reused (%s)", again, first)
	}
	sid, _ := strconv.ParseInt(first, 10, 64)
	cur := ui.ChiefCurrentParam + "=" + strconv.FormatInt(primary.ID, 10)
	if w := f.renameChat(t, f.chief.ID, sid, cur, "Release notes"); w.Code != http.StatusOK {
		t.Fatalf("rename: %d", w.Code)
	}
	if next := plus(); next == first {
		t.Errorf("+ handed back the renamed empty chat %s (%q)", first, f.titleOf(t, sid))
	}
}

// mustSessionOf is the ?session= of a redirect address.
func mustSessionOf(t *testing.T, to string) string {
	t.Helper()
	u, err := url.Parse(to)
	if err != nil || u.Query().Get("session") == "" {
		t.Fatalf("no session in %q", to)
	}
	return u.Query().Get("session")
}
