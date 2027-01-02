package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"mime/multipart"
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
	"github.com/ZacxDev/muster/internal/uploads"
	"github.com/ZacxDev/muster/internal/uploads/uploadstest"
)

// ---------------------------------------------------------------------------
// ATTACHING FILES IN THE CHIEF'S CHAT (chief_attach.go), through the real mux,
// the real upload service and signer, over in-memory row and object stores
// whose rows are scoped to the request's user as row-level security scopes
// them (uploadstest). The chief is user 1's (authz.OperatorUserID); another
// user signs in through sessionUserOverride's header.
// ---------------------------------------------------------------------------

// chiefAttachAgents is sendAgents (keen-wren, plain-otter) plus user 1's
// chief, "chief" (id 9, its one chat session 63).
type chiefAttachAgents struct{ *sendAgents }

const chiefAttachSession = 63

func (s chiefAttachAgents) chief() agents.Agent {
	return agents.Agent{ID: 9, Name: "chief", DisplayName: "chief", OwnerID: authz.OperatorUserID, Kind: agents.KindGateway,
		Status: agents.StatusRunning}
}

func (s chiefAttachAgents) GetByName(ctx context.Context, name string) (agents.Agent, error) {
	if name == "chief" {
		return s.chief(), nil
	}
	return s.sendAgents.GetByName(ctx, name)
}

func (s chiefAttachAgents) List(ctx context.Context) ([]agents.Agent, error) {
	out, _ := s.sendAgents.List(ctx)
	return append(out, s.chief()), nil
}

func (s chiefAttachAgents) LatestOrCreateSession(ctx context.Context, agentID int64, k string) (agents.ChatSession, error) {
	if agentID == 9 {
		return agents.ChatSession{ID: chiefAttachSession, AgentID: 9, SessionKey: "key-63"}, nil
	}
	return s.sendAgents.LatestOrCreateSession(ctx, agentID, k)
}

func (s chiefAttachAgents) GetSession(ctx context.Context, id int64) (agents.ChatSession, error) {
	if id == chiefAttachSession {
		return agents.ChatSession{ID: chiefAttachSession, AgentID: 9, SessionKey: "key-63"}, nil
	}
	return s.sendAgents.GetSession(ctx, id)
}

func (s chiefAttachAgents) ListSessions(ctx context.Context, agentID int64) ([]agents.ChatSession, error) {
	sess, err := s.LatestOrCreateSession(ctx, agentID, "")
	if err != nil {
		return nil, err
	}
	return []agents.ChatSession{sess}, nil
}

// chiefAttachHeader names the user a test request signs in as (unset: user 1,
// the chief's owner).
const chiefAttachHeader = "X-Test-Chief-Attach-User"

type chiefAttachWorld struct {
	s     *Server
	ts    *httptest.Server
	store chiefAttachAgents
	gw    *turnGateway
	svc   *uploads.Service
	rows  *uploadstest.Store
	objs  *uploadstest.Objects
}

func chiefAttachServer(t *testing.T, max int64) *chiefAttachWorld {
	t.Helper()
	w := &chiefAttachWorld{store: chiefAttachAgents{newSendAgents()}, gw: &turnGateway{}, rows: &uploadstest.Store{}, objs: &uploadstest.Objects{}}
	sg, err := uploads.NewSigner("api-chief-attach-test-key-0123456789ab")
	if err != nil {
		t.Fatal(err)
	}
	w.svc = &uploads.Service{Store: w.rows, Objects: w.objs, Signer: sg, PublicURL: "https://muster.example.test", MaxBytes: max, LinkTTL: time.Hour}
	w.s = New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	w.s.UseExtensions(Extensions{Notes: stubNotesStore{}, Agents: w.store, SessionLiveness: stubLiveness{},
		Provisioner: newFakeTerminal(), Gateway: w.gw, Uploads: w.svc})
	w.s.sessionUserOverride = func(r *http.Request) int64 {
		if v := r.Header.Get(chiefAttachHeader); v != "" {
			uid, _ := strconv.ParseInt(v, 10, 64)
			return uid
		}
		return authz.OperatorUserID
	}
	w.ts = httptest.NewServer(w.s.Handler())
	t.Cleanup(w.ts.Close)
	return w
}

// req is a signed-in, same-origin script request as user (0: the owner).
func (w *chiefAttachWorld) req(t *testing.T, method, path string, body io.Reader, ct string, user int64) (int, string) {
	t.Helper()
	r, _ := http.NewRequest(method, w.ts.URL+path, body)
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}
	r.Header.Set("Cookie", sessionCookieFor(w.s))
	r.Header.Set("Origin", w.ts.URL)
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
	if user != 0 {
		r.Header.Set(chiefAttachHeader, strconv.FormatInt(user, 10))
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

// upload posts a file to the composer's route as user (0: the owner).
func (w *chiefAttachWorld) upload(t *testing.T, name string, data []byte, user int64) (int, string, uploadReply) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(data)
	_ = mw.Close()
	st, body := w.req(t, http.MethodPost, ui.UploadPath, &buf, mw.FormDataContentType(), user)
	var rep uploadReply
	if st == http.StatusCreated {
		if err := json.Unmarshal([]byte(body), &rep); err != nil {
			t.Fatalf("upload reply %q: %v", body, err)
		}
	}
	return st, body, rep
}

// send posts text to agent's send route as user (0: the owner).
func (w *chiefAttachWorld) send(t *testing.T, agent, session, text string, user int64) (int, string) {
	t.Helper()
	form := url.Values{"text": {text}, "session": {session}}
	return w.req(t, http.MethodPost, ui.AgentSendPath(agent), strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", user)
}

// fetch GETs path with no session, as the chief (or any agent) does a link.
func (w *chiefAttachWorld) fetch(t *testing.T, link string) (int, []byte) {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(w.ts.URL + u.RequestURI())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// linkOf is the signed link an attachment line carries.
func linkOf(t *testing.T, line string) string {
	t.Helper()
	i := strings.Index(line, ") ")
	if i < 0 {
		t.Fatalf("no link in %q", line)
	}
	return strings.Fields(line[i+2:])[0]
}

// TestAnUploadToTheChiefChatReachesTheChiefAsAnAgentsDoes: a file the owner
// attaches is stored, and the message sent to the chief carries its line
// exactly as the same message sent to an agent does — the turn's text is the
// typed words, then the line — and the link in it, fetched with no session as
// the chief fetches it, serves the file's bytes.
func TestAnUploadToTheChiefChatReachesTheChiefAsAnAgentsDoes(t *testing.T) {
	w := chiefAttachServer(t, 1<<20)
	st, body, rep := w.upload(t, "shot.png", pngBytes, 0)
	if st != http.StatusCreated {
		t.Fatalf("the owner's upload: %d %q", st, body)
	}
	if n := len(w.rows.Rows()); n != 1 {
		t.Fatalf("%d upload rows; want the one stored", n)
	}
	text := "look at this\n" + rep.Line
	if st, body := w.send(t, "chief", strconv.Itoa(chiefAttachSession), text, 0); st != http.StatusNoContent {
		t.Fatalf("the chief's send: %d %q", st, body)
	}
	if st, body := w.send(t, "keen-wren", "41", text, 0); st != http.StatusNoContent {
		t.Fatalf("CONTROL: the agent's send: %d %q", st, body)
	}
	eventuallyAPI(t, "both turns", func() bool { return len(w.gw.seen()) == 2 })
	turns := map[string]string{}
	for _, tn := range w.gw.seen() {
		name, rest, _ := strings.Cut(tn, " ")
		_, msg, _ := strings.Cut(rest, " ")
		turns[name] = msg
	}
	if turns["chief"] != text {
		t.Fatalf("the chief was sent %q; want the typed words then the line %q", turns["chief"], text)
	}
	if turns["chief"] != turns["keen-wren"] {
		t.Fatalf("the chief got %q, an agent %q: not the same delivery", turns["chief"], turns["keen-wren"])
	}
	refs := uploads.FindRefs(turns["chief"])
	if len(refs) != 1 || refs[0].PublicID != rep.ID {
		t.Fatalf("the chief's message names %+v; want the upload %s", refs, rep.ID)
	}
	code, got := w.fetch(t, linkOf(t, rep.Line))
	if code != http.StatusOK || !bytes.Equal(got, pngBytes) {
		t.Fatalf("the link the chief was sent: %d, %d bytes; want 200 and the %d uploaded", code, len(got), len(pngBytes))
	}
	eventuallyAPI(t, "the chief's turn stored", func() bool { return len(w.store.transcript(chiefAttachSession)) == 2 })
	if got := w.store.transcript(chiefAttachSession)[0]; got != "user: "+text {
		t.Fatalf("the chief's chat stored %q", got)
	}
}

// TestTheChiefChatsRefusalsAreTheComposersOwn: the chief's paperclip posts to
// the composer's own route, so a file over the cap and an empty one are
// refused with the composer's own words — and nothing is stored or sent.
func TestTheChiefChatsRefusalsAreTheComposersOwn(t *testing.T) {
	const max = 4096
	w := chiefAttachServer(t, max)
	if st, body, _ := w.upload(t, "big.bin", bytes.Repeat([]byte{0xff}, max+1), 0); st != http.StatusRequestEntityTooLarge || body != UploadTooLarge {
		t.Errorf("one byte over: %d %q; want 413 %q", st, body, UploadTooLarge)
	}
	if st, body, _ := w.upload(t, "empty.png", nil, 0); st != http.StatusBadRequest || body != UploadEmpty {
		t.Errorf("empty: %d %q; want 400 %q", st, body, UploadEmpty)
	}
	if n := len(w.objs.Keys()); n != 0 {
		t.Errorf("%d object(s) stored by refused uploads", n)
	}
	if n := len(w.gw.seen()); n != 0 {
		t.Errorf("%d turn(s) ran", n)
	}
	// CONTROL: exactly the cap is stored.
	if st, body, _ := w.upload(t, "ok.bin", bytes.Repeat([]byte{0xff}, max), 0); st != http.StatusCreated {
		t.Fatalf("CONTROL: a file at the cap: %d %q", st, body)
	}
}

// TestTheChiefsPagesDrawThePaperclipForItsOwnerOnly: the chief's chat page
// and its panel draw the paperclip, posting to the composer's own route, for
// the chief's owner — and for another signed-in user, none of it. An agent
// that is not the chief draws none either.
func TestTheChiefsPagesDrawThePaperclipForItsOwnerOnly(t *testing.T) {
	w := chiefAttachServer(t, 1<<20)
	paperclip := `id="chat-attach" type="button" data-upload="` + ui.UploadPath + `"`
	for _, path := range []string{"/agents/chief?session=" + strconv.Itoa(chiefAttachSession), "/ui/chief/panel"} {
		st, owner := w.req(t, http.MethodGet, path, nil, "", 0)
		if st != http.StatusOK || strings.Count(owner, paperclip) != 1 || !strings.Contains(owner, `id="chat-file"`) {
			t.Errorf("%s as the chief's owner: %d, paperclip drawn %d time(s); want 200 and once", path, st, strings.Count(owner, paperclip))
		}
		st, other := w.req(t, http.MethodGet, path, nil, "", 2)
		if strings.Contains(other, `id="chat-attach`) || strings.Contains(other, `id="chat-file"`) {
			t.Errorf("%s as another user (%d) draws the chief's paperclip", path, st)
		}
	}
	if _, page := w.req(t, http.MethodGet, "/agents/keen-wren?session=41", nil, "", 0); strings.Contains(page, `id="chat-attach`) ||
		!strings.Contains(page, `id="chat-form"`) {
		t.Error("an agent that is not the chief draws the chief's paperclip (or no chat form at all)")
	}
}

// TestAnUnsentMessageGivesNoLinkBackToTheBox: a message the chat socket gives
// back to the box (never sent: the agent stayed busy) carries the typed words
// only — its attachment lines, and so their signed links, are not put back
// where they would be seen. Control: a message with none comes back whole.
func TestAnUnsentMessageGivesNoLinkBackToTheBox(t *testing.T) {
	w := chiefAttachServer(t, 1<<20)
	_, _, rep := w.upload(t, "shot.png", pngBytes, 0)
	busy := &chatBusyError{waited: time.Minute}
	got := wsTurnError(busy, "look at this\n"+rep.Line)
	if got["unsent"] != true || got["text"] != "look at this" {
		t.Fatalf("the unsent message's text = %q; want only the typed words", got["text"])
	}
	if c := wsTurnError(busy, "plain words"); c["text"] != "plain words" {
		t.Fatalf("CONTROL: a message with no attachment came back as %q", c["text"])
	}
}

// TestOwnsChiefIsTheChiefsOwnPersonOnly: who may attach to a chief — and is
// drawn its paperclip — is its owner, a person, and nobody else: not a member
// of the team that owns a team's chief, not the team acting as itself, not a
// guest, not the system principal.
func TestOwnsChiefIsTheChiefsOwnPersonOnly(t *testing.T) {
	personal := agents.Agent{ID: 9, Name: "chief", OwnerID: 1}
	team := agents.Agent{ID: 10, Name: "chief-900", OwnerID: 900}
	for name, c := range map[string]struct {
		p    authz.Principal
		a    agents.Agent
		want bool
	}{
		"the owner":                      {authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession}, personal, true},
		"another user":                   {authz.Principal{UserID: 2, Role: authz.RoleMember, Via: authz.ViaSession}, personal, false},
		"a team's member on its chief":   {authz.Principal{UserID: 5, Role: authz.RoleMember, Via: authz.ViaSession}, team, false},
		"the team acting as itself":      {teamActingPrincipal(900, authz.ViaAgent), team, false},
		"a guest holding the owner's id": {authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession, Guest: true}, personal, false},
		"the system principal":           {authz.Principal{}, personal, false},
	} {
		ctx := authz.System(context.Background())
		if c.p.UserID != 0 {
			ctx = authz.WithPrincipal(context.Background(), c.p)
		}
		if got := ownsChief(ctx, c.a); got != c.want {
			t.Errorf("%s: ownsChief = %v; want %v", name, got, c.want)
		}
	}
}

// TestAGuestReachesNoneOfTheChiefsAttachRoutes: a guest account is answered
// 404 on the upload routes and on every chief chat door
// (refuseGuestElsewhere), before any handler runs. Control: a guest route is
// let through.
func TestAGuestReachesNoneOfTheChiefsAttachRoutes(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	guest := authz.Principal{UserID: 9, Role: authz.RoleMember, Via: authz.ViaSession, Guest: true}
	for _, pattern := range []string{
		"POST " + ui.UploadPath,
		"GET " + ui.UploadPath + "/{id}/file",
		"POST " + ui.UploadPath + "/{id}/revoke",
		"POST /agents/{name}/send",
		"GET /agents/{name}/ws",
		"GET /agents/{name}",
		"POST " + ui.MirrorChiefPath,
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Pattern = pattern
		rec := httptest.NewRecorder()
		if !s.refuseGuestElsewhere(rec, r, guest) || rec.Code != http.StatusNotFound {
			t.Errorf("a guest on %s: refused=%v %d; want refused 404", pattern, rec.Code == http.StatusNotFound, rec.Code)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/shared", nil)
	r.Pattern = "GET /shared"
	if s.refuseGuestElsewhere(httptest.NewRecorder(), r, guest) {
		t.Fatal("CONTROL: a guest's own route was refused")
	}
}
