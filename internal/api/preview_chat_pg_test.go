package api

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/credentials"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/previewchat"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// Chat inside a preview, end to end through the real store: the gateway's
// plugin route mints a chat token, the frame's API opens a chat and runs
// turns against a FAKE OpenRouter (its key-management API and its messages
// endpoint). Nothing here calls the real provider or holds a real key.
// ---------------------------------------------------------------------------

const (
	pcZone      = "https://*.preview.example.net"
	pcEntry     = "https://w.preview.example.net/__muster/enter"
	pcMgmtKey   = "sk-or-mgmt-example-not-a-real-management-key"
	pcPreviewX  = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	pcPreviewY  = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	pcMintedFmt = "sk-or-v1-minted-preview-chat-key-%d"
)

// pcCatalog is OpenRouter's catalogue as these tests see it: the allowlist's
// first two and the vision model, NOT example/gone (listed on the allowlist,
// gone from the catalogue) nor example/unlisted (in the catalogue, off the list).
type pcCatalog struct{}

func (pcCatalog) Models(context.Context) ([]CatalogModel, error) {
	return []CatalogModel{{ID: "example/model", Name: "Example Model", Pricing: CatalogPricing{Prompt: "0.0000001", Completion: "0.0000004"}},
		// example/other is priced 200× example/model: its reservations scale.
		{ID: "example/other", Name: "Example Other", Pricing: CatalogPricing{Prompt: "0.00002", Completion: "0.00008"}},
		{ID: "example/vision", Name: "Example Vision", Pricing: CatalogPricing{Prompt: "0.0000001", Completion: "0.0000004"}},
		{ID: "example/unlisted", Name: "Example Unlisted"}}, nil
}

func pcOriginOf(preview string) string { return "https://p-" + preview + ".preview.example.net" }

// fakeOpenRouter is the provider: POST /v1/keys mints keys, POST /v1/messages
// answers from a script and records each request's Authorization.
type fakeOpenRouter struct {
	srv *httptest.Server

	mu       sync.Mutex
	mints    []map[string]any
	mintAuth []string
	msgAuth  []string
	msgBody  []map[string]any
	script   []string // each a whole SSE body; the last repeats
	cost     float64
	revoked  map[string]bool // keys the provider now refuses
	// forbid answers a key's model calls 403 with this body (a spent key
	// limit, or a moderation refusal).
	forbid map[string]string
	// spent marks a key hash whose limit is used up (GET /keys/{hash}).
	spent map[string]bool
	// keyReads counts GET /v1/key and GET /v1/keys/{hash}.
	keyReads int
	// deleted lists the key hashes deleted (DELETE /v1/keys/{hash}).
	deleted []string
	// gate, when set, holds each mint until gate's count of mints arrived
	// (two processes minting at once).
	gate *sync.WaitGroup
}

// The provider's 403 bodies (OpenRouter's shapes).
const (
	pcKeyLimit403   = `{"error":{"code":403,"message":"Key limit exceeded","metadata":{"limit_source":"openrouter_key_limit"}}}`
	pcModeration403 = `{"error":{"code":403,"message":"Your input was flagged","metadata":{"reasons":["harassment"],"provider_name":"Example"}}}`
)

func newFakeOpenRouter(t *testing.T) *fakeOpenRouter {
	f := &fakeOpenRouter{cost: 0.0005}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		f.mu.Lock()
		gate := f.gate
		f.mu.Unlock()
		if gate != nil && r.Method == "POST" && r.URL.Path == "/v1/keys" {
			gate.Done()
			done := make(chan struct{})
			go func() { gate.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/v1/keys/"):
			f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/v1/keys/"))
			_, _ = io.WriteString(w, `{}`)
		case r.Method == "POST" && r.URL.Path == "/v1/keys":
			f.mints = append(f.mints, body)
			f.mintAuth = append(f.mintAuth, r.Header.Get("Authorization"))
			if r.Header.Get("Authorization") != "Bearer "+pcMgmtKey {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			n := len(f.mints)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"hash": fmt.Sprintf("hash-%d", n), "limit": body["limit"]},
				"key": fmt.Sprintf(pcMintedFmt, n)})
		case r.Method == "GET" && r.URL.Path == "/v1/key":
			f.keyReads++
			a := r.Header.Get("Authorization")
			if !strings.HasPrefix(a, "Bearer sk-or-v1-minted-") || f.revoked[a] {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			rem := 5.0
			if f.forbid[a] == pcKeyLimit403 {
				rem = 0
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"limit": 5, "limit_remaining": rem}})
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/keys/"):
			f.keyReads++
			h := strings.TrimPrefix(r.URL.Path, "/v1/keys/")
			if r.Header.Get("Authorization") != "Bearer "+pcMgmtKey || !f.spent[h] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"hash": h, "limit": 5, "limit_remaining": 0}})
		case r.Method == "POST" && r.URL.Path == "/v1/messages":
			f.msgAuth = append(f.msgAuth, r.Header.Get("Authorization"))
			f.msgBody = append(f.msgBody, body)
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer sk-or-v1-minted-") || f.revoked[r.Header.Get("Authorization")] {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":{"type":"authentication_error","message":"bad key"}}`)
				return
			}
			if b, ok := f.forbid[r.Header.Get("Authorization")]; ok {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, b)
				return
			}
			out := `answer`
			if len(f.script) > 0 {
				out = f.script[0]
				if len(f.script) > 1 {
					f.script = f.script[1:]
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, out)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func pcSSE(typ string, data any) string {
	b, _ := json.Marshal(data)
	return "event: " + typ + "\ndata: " + string(b) + "\n\n"
}

// pcText is a streamed answer: text, then usage with the provider's cost.
func pcText(text string, cost float64) string {
	return pcSSE("message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_1", "model": "example/model",
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 0}}}) +
		pcSSE("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}}) +
		pcSSE("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}}) +
		pcSSE("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}) +
		pcSSE("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn"},
			"usage": map[string]any{"output_tokens": 5, "cost": cost}}) +
		pcSSE("message_stop", map[string]any{"type": "message_stop"})
}

// pcToolUse is a streamed tool call.
func pcToolUse(id, name, input string) string {
	return pcSSE("message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_2", "model": "example/model",
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 0}}}) +
		pcSSE("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{}}}) +
		pcSSE("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": input}}) +
		pcSSE("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}) +
		pcSSE("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use"},
			"usage": map[string]any{"output_tokens": 5, "cost": 0.0001}}) +
		pcSSE("message_stop", map[string]any{"type": "message_stop"})
}

type pcFixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	srv      *Server
	h        http.Handler
	or       *fakeOpenRouter
	a, b     int64
	tokA     string // owner A's viewer plugin token
	tokB     string // owner B's
	now      time.Time
	logs     *strings.Builder
	keysLogs *strings.Builder
}

// newPCFixture: owners A and B, each with a viewer plugin; preview chats on
// with a daily cap of dailyUSD (setUp false: no management key).
func newPCFixture(t *testing.T, setUp bool, dailyUSD float64) *pcFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := db.Connect(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := &pcFixture{t: t, pool: pool, now: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC), logs: &strings.Builder{}, keysLogs: &strings.Builder{}}
	sys := authz.System(ctx)
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	for _, id := range []*int64{&f.a, &f.b} {
		if err := pool.QueryRow(sys, `INSERT INTO users (role, display_name) VALUES ('member', $1) RETURNING id`, "pc"+suffix).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		ids := []int64{f.a, f.b}
		for _, q := range []string{`DELETE FROM preview_chat_messages WHERE owner_id = ANY($1)`, `DELETE FROM preview_chats WHERE owner_id = ANY($1)`,
			`DELETE FROM preview_chat_closed WHERE owner_id = ANY($1)`, `DELETE FROM preview_chat_llm_usage WHERE owner_id = ANY($1)`,
			`DELETE FROM chief_session_llm_reservations WHERE owner_id = ANY($1)`, `DELETE FROM plugins WHERE owner_id = ANY($1)`,
			`DELETE FROM audit_log WHERE user_id = ANY($1)`, `DELETE FROM users WHERE id = ANY($1)`} {
			_, _ = pool.Exec(authz.System(context.Background()), q, ids)
		}
		_, _ = pool.Exec(authz.System(context.Background()), `DELETE FROM preview_chat_key`)
	})
	ps := plugins.NewPG(pool)
	for _, o := range []struct {
		uid *int64
		tok *string
	}{{&f.a, &f.tokA}, {&f.b, &f.tokB}} {
		as := authz.WithPrincipal(ctx, authz.Principal{UserID: *o.uid, Role: authz.RoleMember, Via: authz.ViaSession})
		tok, _, err := ps.CreatePlugin(as, plugins.NewPlugin{Name: "pc-viewer", Label: "Example viewer", DataScope: plugins.ViewerOnlyDataScope,
			Capabilities: []plugins.Capability{plugins.CapViewer}, Origin: pcZone, EntryURL: pcEntry})
		if err != nil {
			t.Fatal(err)
		}
		*o.tok = tok
	}
	pats, err := plugins.ParseOrigins(pcZone)
	if err != nil {
		t.Fatal(err)
	}
	f.srv = New(nil, AuthConfig{HookToken: tokTestHook, UIPassword: "preview-chat-operator-pw"}, log.New(f.logs, "", 0))
	f.srv.UseExtensions(Extensions{Users: users.NewPG(pool), Plugins: ps, PluginOrigins: pats, ModelCatalog: pcCatalog{}})
	f.srv.now = func() time.Time { return f.now }
	f.or = newFakeOpenRouter(t)
	if setUp {
		store := previewchat.NewPGStore(pool)
		sealer, err := credentials.NewServerSealer([]byte("0123456789abcdef0123456789abcdef"))
		if err != nil {
			t.Fatal(err)
		}
		keys, err := previewchat.NewKeys(previewchat.KeysConfig{Management: pcMgmtKey, LimitUSD: 5, API: f.or.srv.URL + "/v1",
			Store: store, Sealer: sealer, Logger: log.New(f.keysLogs, "", 0)})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.srv.EnablePreviewChat(PreviewChat{Store: store, Budget: chiefusage.NewPG(pool), Keys: keys,
			Models: []string{"example/model", "example/other", "example/gone"}, VisionModel: "example/vision", DailyUSD: dailyUSD,
			Upstream: f.or.srv.URL}); err != nil {
			t.Fatal(err)
		}
	}
	f.h = f.srv.Handler()
	return f
}

func (f *pcFixture) post(path, bearer, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Host = "muster.test"
	r.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, r)
	return rec
}

// mint is the gateway asking for a chat token for viewer of preview with
// plugin token tok.
func (f *pcFixture) mint(tok, preview, viewer string) (string, *httptest.ResponseRecorder) {
	f.t.Helper()
	rec := f.post(previewChatTokensPath, tok, `{"preview":"`+preview+`","origin":"`+pcOriginOf(preview)+`","viewer":"`+viewer+`"}`)
	var out struct {
		State, Token string
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Token, rec
}

func (f *pcFixture) mustMint(tok, preview, viewer string) string {
	f.t.Helper()
	ct, rec := f.mint(tok, preview, viewer)
	if rec.Code != http.StatusOK || !previewchat.TokenShapeOK(ct) {
		f.t.Fatalf("mint a chat token for %s: %d %s", preview, rec.Code, rec.Body.String())
	}
	return ct
}

// open opens chat (or a new one) with chat token ct framed by origin.
func (f *pcFixture) open(ct, origin, chat string) (string, *httptest.ResponseRecorder) {
	rec := f.post(previewChatOpenPath, ct, `{"origin":"`+origin+`","chat":"`+chat+`"}`)
	var out struct{ Chat, HTML string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Chat, rec
}

type pcEvent struct {
	Kind string
	Data map[string]any
}

// turn runs one turn and reads its events.
func (f *pcFixture) turn(ct, origin, chat, body string) ([]pcEvent, *httptest.ResponseRecorder) {
	f.t.Helper()
	full := `{"origin":"` + origin + `","chat":"` + chat + `",` + strings.TrimPrefix(body, "{")
	rec := f.post(previewChatTurnPath, ct, full)
	var evs []pcEvent
	sc := bufio.NewScanner(strings.NewReader(rec.Body.String()))
	var kind string
	for sc.Scan() {
		l := sc.Text()
		if k, ok := strings.CutPrefix(l, "event: "); ok {
			kind = k
		} else if d, ok := strings.CutPrefix(l, "data: "); ok {
			var m map[string]any
			_ = json.Unmarshal([]byte(d), &m)
			evs = append(evs, pcEvent{kind, m})
		}
	}
	return evs, rec
}

// kinds is a turn's event kinds but the closing spend line, which every
// turn ends with (TestTheSpendShownIsTheLedgers reads it).
func kinds(evs []pcEvent) string {
	var k []string
	for _, e := range evs {
		if e.Kind != "spend" {
			k = append(k, e.Kind)
		}
	}
	return strings.Join(k, ",")
}

// TestAChatTokenAdmitsOnlyItsOwnLivePreview is the chat token's auth: no
// token, a token of ANOTHER preview (in this preview's frame), an expired
// token and a token of a closed preview are each refused before any chat is
// opened or any model called; the live token of this preview is the control.
// A closed preview mints no new token either.
func TestAChatTokenAdmitsOnlyItsOwnLivePreview(t *testing.T) {
	f := newPCFixture(t, true, 1)
	x := f.mustMint(f.tokA, pcPreviewX, "owner")
	y := f.mustMint(f.tokA, pcPreviewY, "owner")
	// CONTROL: X's token, in X's frame.
	if chat, rec := f.open(x, pcOriginOf(pcPreviewX), ""); rec.Code != http.StatusOK || chat == "" {
		t.Fatalf("CONTROL: X's token in X's frame: %d %s", rec.Code, rec.Body.String())
	}
	for name, c := range map[string]struct {
		bearer, origin string
		code           int
		err            string
	}{
		"no token":                   {"", pcOriginOf(pcPreviewX), http.StatusUnauthorized, "bad_token"},
		"a malformed token":          {"mpc_nope", pcOriginOf(pcPreviewX), http.StatusUnauthorized, "bad_token"},
		"an unknown token":           {"mpc_" + strings.Repeat("A", 52), pcOriginOf(pcPreviewX), http.StatusUnauthorized, "token_expired"},
		"Y's token in X's frame":     {y, pcOriginOf(pcPreviewX), http.StatusForbidden, "wrong_origin"},
		"a plugin token as a bearer": {f.tokA, pcOriginOf(pcPreviewX), http.StatusUnauthorized, "bad_token"},
	} {
		if _, rec := f.open(c.bearer, c.origin, ""); rec.Code != c.code || !strings.Contains(rec.Body.String(), `"`+c.err+`"`) {
			t.Errorf("%s: open %d %s; want %d %s", name, rec.Code, rec.Body.String(), c.code, c.err)
		}
		if _, rec := f.turn(c.bearer, c.origin, "", `{"message":"hello"}`); rec.Code != c.code {
			t.Errorf("%s: turn %d %s; want %d", name, rec.Code, rec.Body.String(), c.code)
		}
	}
	// Expired: 15 minutes on, X's token is refused (one second before, not).
	f.now = f.now.Add(previewchat.TokenTTL - time.Second)
	if _, rec := f.open(x, pcOriginOf(pcPreviewX), ""); rec.Code != http.StatusOK {
		t.Fatalf("a second before expiry: %d %s; want 200", rec.Code, rec.Body.String())
	}
	f.now = f.now.Add(time.Second)
	if _, rec := f.open(x, pcOriginOf(pcPreviewX), ""); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "token_expired") {
		t.Fatalf("at expiry: %d %s; want 401 token_expired", rec.Code, rec.Body.String())
	}
	// Closed: the gateway says Y closed; Y's live token is refused, and no
	// new token is minted for Y.
	if rec := f.post(previewChatClosePath, f.tokA, `{"preview":"`+pcPreviewY+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("close Y: %d %s", rec.Code, rec.Body.String())
	}
	if _, rec := f.open(y, pcOriginOf(pcPreviewY), ""); rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "preview_closed") {
		t.Fatalf("Y's token after Y closed: %d %s; want 410 preview_closed", rec.Code, rec.Body.String())
	}
	if _, rec := f.mint(f.tokA, pcPreviewY, "owner"); rec.Code != http.StatusGone {
		t.Fatalf("minting for closed Y: %d %s; want 410", rec.Code, rec.Body.String())
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if len(f.or.msgAuth) != 0 {
		t.Fatalf("the model was called %d times; no refused request may reach it", len(f.or.msgAuth))
	}
}

// TestTheGatewayMayMintOnlyForItsOwnZoneAndAViewer: the token route checks the
// origin is EXACTLY the preview's under the plugin's own zone, and the viewer's
// shape.
func TestTheGatewayMayMintOnlyForItsOwnZoneAndAViewer(t *testing.T) {
	f := newPCFixture(t, true, 1)
	for _, body := range []string{
		`{"preview":"` + pcPreviewX + `","origin":"` + pcOriginOf(pcPreviewY) + `","viewer":"owner"}`,
		`{"preview":"` + pcPreviewX + `","origin":"https://p-` + pcPreviewX + `.other.example.net","viewer":"owner"}`,
		`{"preview":"` + pcPreviewX + `","origin":"` + pcOriginOf(pcPreviewX) + `","viewer":"admin"}`,
		`{"preview":"` + pcPreviewX + `","origin":"` + pcOriginOf(pcPreviewX) + `","viewer":"share:0"}`,
		`{"preview":"NOTANID","origin":"https://p-NOTANID.preview.example.net","viewer":"owner"}`,
	} {
		if rec := f.post(previewChatTokensPath, f.tokA, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s; want 400", body, rec.Code, rec.Body.String())
		}
	}
	if _, rec := f.mint(f.tokA, pcPreviewX, "share:12"); rec.Code != http.StatusOK {
		t.Fatalf("CONTROL: a share's viewer: %d %s", rec.Code, rec.Body.String())
	}
}

// TestAViewerOfOnePreviewReachesNoOtherChat is the seam across previews,
// viewers and owners: a chat token of preview X cannot read or post to a chat
// of preview Y (the same owner's), nor another viewer's chat of X, nor
// another owner's; a stale or foreign handle opens a NEW, empty chat, never
// theirs, and a turn naming one is 404. Each owner's tokens act as their own
// owner (rows land under that owner, under row-level security).
func TestAViewerOfOnePreviewReachesNoOtherChat(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText("Y's secret answer", 0.0001)}
	y := f.mustMint(f.tokA, pcPreviewY, "owner")
	ychat, _ := f.open(y, pcOriginOf(pcPreviewY), "")
	if evs, rec := f.turn(y, pcOriginOf(pcPreviewY), ychat, `{"message":"Y's question"}`); rec.Code != http.StatusOK || kinds(evs) != "user,delta,message,done" {
		t.Fatalf("CONTROL: a turn on Y: %d %s", rec.Code, kinds(evs))
	}
	shareX := f.mustMint(f.tokA, pcPreviewX, "share:7")
	ownerX := f.mustMint(f.tokA, pcPreviewX, "owner")
	ownerXchat, _ := f.open(ownerX, pcOriginOf(pcPreviewX), "")
	otherOwnerX := f.mustMint(f.tokB, pcPreviewX, "owner")
	for name, c := range map[string]struct{ ct, handle string }{
		"X's share viewer naming Y's chat":       {shareX, ychat},
		"X's share viewer naming X owner's chat": {shareX, ownerXchat},
		"X's owner naming Y's chat":              {ownerX, ychat},
		"owner B's X naming A's X chat":          {otherOwnerX, ownerXchat},
	} {
		chat, rec := f.open(c.ct, pcOriginOf(pcPreviewX), c.handle)
		if rec.Code != http.StatusOK || chat == "" || chat == c.handle || strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "question") {
			t.Errorf("%s: open %d chat %q %s; want a NEW empty chat", name, rec.Code, chat, rec.Body.String())
		}
		if _, rec := f.turn(c.ct, pcOriginOf(pcPreviewX), c.handle, `{"message":"leak?"}`); rec.Code != http.StatusNotFound {
			t.Errorf("%s: turn %d %s; want 404 no_such_chat", name, rec.Code, rec.Body.String())
		}
	}
	// Y's chat is unchanged: exactly its two messages, under owner A.
	var n int
	var owner int64
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*), min(m.owner_id) FROM preview_chat_messages m
		JOIN preview_chats c ON c.id = m.chat_id WHERE c.handle = $1`, ychat).Scan(&n, &owner); err != nil || n != 2 || owner != f.a {
		t.Fatalf("Y's chat: %d messages of owner %d (%v); want 2 of %d", n, owner, err, f.a)
	}
	// B's chat on (B's own) preview X is B's row.
	bchat, _ := f.open(otherOwnerX, pcOriginOf(pcPreviewX), "")
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT owner_id FROM preview_chats WHERE handle = $1`, bchat).Scan(&owner); err != nil || owner != f.b {
		t.Fatalf("B's chat's owner: %d (%v); want %d", owner, err, f.b)
	}
}

// TestPreviewChatsRunOnlyOnTheMintedKey: every model call of a preview chat
// carries the key minted with the management key, as the fake provider saw
// it in Authorization (the fake refuses any other key, so a call on another
// key would fail the turn too). The mint was asked once, on the management
// key, with the configured limit, and the model offered no tool.
func TestPreviewChatsRunOnlyOnTheMintedKey(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText("first", 0.0001), pcText("second", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	for _, q := range []string{"one", "two"} {
		if evs, rec := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"`+q+`"}`); rec.Code != http.StatusOK || kinds(evs) != "user,delta,message,done" {
			t.Fatalf("turn %q: %d %s %s", q, rec.Code, kinds(evs), rec.Body.String())
		}
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	want := "Bearer " + fmt.Sprintf(pcMintedFmt, 1)
	if len(f.or.msgAuth) != 2 {
		t.Fatalf("the provider saw %d model calls; want 2", len(f.or.msgAuth))
	}
	for i, a := range f.or.msgAuth {
		if a != want {
			t.Errorf("model call %d carried %q; want the minted key %q", i, a, want)
		}
	}
	if len(f.or.mints) != 1 || f.or.mints[0]["limit"] != 5.0 || f.or.mintAuth[0] != "Bearer "+pcMgmtKey {
		t.Fatalf("mints %v with %v; want ONE, limit 5, on the management key", f.or.mints, f.or.mintAuth)
	}
	// The model is offered no tool the page did not declare (none here).
	if _, has := f.or.msgBody[0]["tools"]; has {
		t.Fatalf("the model was offered tools no page declared: %v", f.or.msgBody[0]["tools"])
	}
}

// TestADeclaredToolRoundTripsThroughThePage: the model calls the tool the page
// declared; the turn ends with tool_calls (muster runs nothing itself); the
// page's result is the next request, and the model then sees exactly that
// result and answers, citing it.
func TestADeclaredToolRoundTripsThroughThePage(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcToolUse("toolu_1", "search_documents", `{"query":"total"}`),
		pcText("The total is 412.50 USD [invoice-example.pdf, p. 1].", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	tools := `"tools":[{"name":"search_documents","description":"Find passages","input_schema":{"type":"object","properties":{"query":{"type":"string"}}}}]`
	evs, rec := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"What is the total?",`+tools+`}`)
	if rec.Code != http.StatusOK || kinds(evs) != "user,message,tool_calls" {
		t.Fatalf("first turn: %d %s %s", rec.Code, kinds(evs), rec.Body.String())
	}
	calls := evs[len(evs)-2].Data["calls"].([]any) // the last is the spend line
	call := calls[0].(map[string]any)
	if call["id"] != "toolu_1" || call["name"] != "search_documents" || call["input"].(map[string]any)["query"] != "total" {
		t.Fatalf("the tool call: %v", call)
	}
	evs, rec = f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"tool_results":[{"id":"toolu_1","ok":true,"content":"invoice-example.pdf p.1: TOTAL 412.50 USD"}],`+tools+`}`)
	if rec.Code != http.StatusOK || kinds(evs) != "delta,message,done" || !strings.Contains(fmt.Sprint(evs[len(evs)-3].Data["bubble"]), "[invoice-example.pdf, p. 1]") {
		t.Fatalf("second turn: %d %s %v", rec.Code, kinds(evs), evs)
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	second := f.or.msgBody[1]
	msgs := second["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	block := last["content"].([]any)[0].(map[string]any)
	if last["role"] != "user" || block["type"] != "tool_result" || block["tool_use_id"] != "toolu_1" || block["content"] != "invoice-example.pdf p.1: TOTAL 412.50 USD" {
		t.Fatalf("the model was sent %v; want the page's tool result", last)
	}
	if tl := second["tools"].([]any); len(tl) != 1 || tl[0].(map[string]any)["name"] != "search_documents" {
		t.Fatalf("the model was offered %v; want exactly the page's one tool", second["tools"])
	}
	// A result for a call that is not pending is refused.
	if evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"tool_results":[{"id":"toolu_9","ok":true,"content":"x"}]}`); kinds(evs) != "error" {
		t.Fatalf("an unasked tool result: %s; want an error", kinds(evs))
	}
}

// TestThePerPreviewDailyCapRefusesOnceReached: the provider's billed cost is
// booked per preview and day; once a preview's day has no room for a minimal
// call, its next turn is refused with the cap's sentence and NOTHING reaches
// the provider. Another preview of the same owner still chats (the cap is the
// preview's), and the next UTC day the first does again.
func TestThePerPreviewDailyCapRefusesOnceReached(t *testing.T) {
	f := newPCFixture(t, true, 0.05)
	f.or.script = []string{pcText("costly", 0.0499)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	if evs, rec := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"one"}`); rec.Code != http.StatusOK || kinds(evs) != "user,delta,message,done" {
		t.Fatalf("the first turn: %d %s", rec.Code, kinds(evs))
	}
	evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"two"}`)
	last := evs[len(evs)-2] // the last is the spend line
	if last.Kind != "error" || last.Data["code"] != previewchat.CodeDailyCap || !strings.Contains(fmt.Sprint(last.Data["message"]), "MUSTER_PREVIEW_CHAT_DAILY_USD") {
		t.Fatalf("past the cap: %s %v; want a daily_cap error", kinds(evs), last.Data)
	}
	f.or.mu.Lock()
	calls := len(f.or.msgAuth)
	f.or.mu.Unlock()
	if calls != 1 {
		t.Fatalf("the provider saw %d calls; the refused turn must send nothing", calls)
	}
	// Another preview's day is its own.
	ct2 := f.mustMint(f.tokA, pcPreviewY, "owner")
	chat2, _ := f.open(ct2, pcOriginOf(pcPreviewY), "")
	if evs, _ := f.turn(ct2, pcOriginOf(pcPreviewY), chat2, `{"message":"other"}`); kinds(evs) != "user,delta,message,done" {
		t.Fatalf("another preview: %s; want answered", kinds(evs))
	}
}

// TestTheChatIsNotSetUpWithoutAManagementKey: no management key, so no
// preview chat runtime: the gateway's mint answers state not_set_up (no
// token), the API answers not_set_up, and the provider sees no call at all
// (neither a mint nor a model call).
func TestTheChatIsNotSetUpWithoutAManagementKey(t *testing.T) {
	f := newPCFixture(t, false, 1)
	_, rec := f.mint(f.tokA, pcPreviewX, "owner")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"not_set_up"`) || strings.Contains(rec.Body.String(), "mpc_") {
		t.Fatalf("mint with no key: %d %s; want state not_set_up and no token", rec.Code, rec.Body.String())
	}
	if _, rec := f.open("mpc_"+strings.Repeat("A", 52), pcOriginOf(pcPreviewX), ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_set_up") {
		t.Fatalf("open with no key: %d %s", rec.Code, rec.Body.String())
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if len(f.or.mints)+len(f.or.msgAuth) != 0 {
		t.Fatalf("the provider saw %d mints and %d model calls; want none", len(f.or.mints), len(f.or.msgAuth))
	}
}

// TestAModelOffTheAllowlistIsRefused: a viewer picks from
// MUSTER_PREVIEW_CHAT_MODELS only — a model off the list (even one the
// catalogue has) is refused, and so is one on the list the catalogue no longer
// lists; a pick on the list is stored and the next turn is sent on it.
func TestAModelOffTheAllowlistIsRefused(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText("on the other model", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "share:4")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	pick := func(m string) *httptest.ResponseRecorder {
		return f.post(previewChatModelPath, ct, `{"origin":"`+pcOriginOf(pcPreviewX)+`","chat":"`+chat+`","model":"`+m+`"}`)
	}
	for m, code := range map[string]string{"example/unlisted": "model_not_allowed", "example/vision": "model_not_allowed",
		"openrouter/example/model": "model_not_allowed", "example/gone": "model_unavailable"} {
		if rec := pick(m); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"`+code+`"`) {
			t.Errorf("pick %s: %d %s; want 400 %s", m, rec.Code, rec.Body.String(), code)
		}
	}
	if rec := pick("example/other"); rec.Code != http.StatusOK {
		t.Fatalf("CONTROL: pick example/other: %d %s", rec.Code, rec.Body.String())
	}
	if evs, rec := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"hi"}`); rec.Code != http.StatusOK || kinds(evs) != "user,delta,message,done" {
		t.Fatalf("a turn: %d %s", rec.Code, kinds(evs))
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if got := f.or.msgBody[0]["model"]; got != "example/other" {
		t.Fatalf("the turn was sent on %v; want the viewer's pick, example/other", got)
	}
}

// TestTheSpendShownIsTheLedgers: the chat header's spend line — answered by
// open and at the end of every turn — says today's booked spend of the
// preview, read from the one reservation ledger, against the daily cap.
func TestTheSpendShownIsTheLedgers(t *testing.T) {
	f := newPCFixture(t, true, 0.5)
	f.or.script = []string{pcText("one", 0.0123), pcText("two", 0.0204)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, rec := f.open(ct, pcOriginOf(pcPreviewX), "")
	if !strings.Contains(rec.Body.String(), `data-pc-spent=\"0.0000\"`) || !strings.Contains(rec.Body.String(), `Today $0.0000 of $0.50`) {
		t.Fatalf("open's spend before any turn: %s", rec.Body.String())
	}
	var last string
	for _, q := range []string{"one", "two"} {
		evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"`+q+`"}`)
		if e := evs[len(evs)-1]; e.Kind != "spend" {
			t.Fatalf("turn %s ended with %s; want the spend line", q, e.Kind)
		} else {
			last = fmt.Sprint(e.Data["html"])
		}
	}
	as := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.a, Role: authz.RoleMember, Via: authz.ViaSession})
	sp, err := chiefusage.NewPG(f.pool).PreviewSpendOf(as, pcPreviewX, "owner", f.now)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`data-pc-spent="%.4f"`, sp.Spent)
	if sp.Spent < 0.0327-1e-9 || sp.Spent > 0.0327+1e-9 || !strings.Contains(last, want) || !strings.Contains(last, "Today $0.0327 of $0.50") {
		t.Fatalf("the ledger says %v; the header says %s", sp.Spent, last)
	}
}

// TestAnImageIsReadOnTheMintedKeyUnderTheCap: the page's image goes to the
// vision model ONCE through the proxy — on the minted key, as an image block —
// and only the four fields come back, each in its shape; the call is booked
// to the preview's day, and once the cap is spent the next image is refused
// with nothing sent.
func TestAnImageIsReadOnTheMintedKeyUnderTheCap(t *testing.T) {
	f := newPCFixture(t, true, 0.05)
	f.or.script = []string{pcText(`Here: {"vendor":"Example Bakery","date":"2026-03-09","total":"18.7","currency":"usd","notes":"ignored"}`, 0.049)}
	ct := f.mustMint(f.tokA, pcPreviewX, "share:9")
	img := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nexample-image-bytes"))
	read := func() *httptest.ResponseRecorder {
		return f.post(previewChatImagePath, ct, `{"origin":"`+pcOriginOf(pcPreviewX)+`","media_type":"image/png","data":"`+img+`"}`)
	}
	rec := read()
	var out struct {
		Fields map[string]string
		Model  string
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out.Model != "example/vision" || out.Fields["vendor"] != "Example Bakery" || out.Fields["date"] != "2026-03-09" ||
		out.Fields["total"] != "18.70" || out.Fields["currency"] != "USD" || len(out.Fields) != 4 {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	f.or.mu.Lock()
	auth, body := f.or.msgAuth[0], f.or.msgBody[0]
	f.or.mu.Unlock()
	block := body["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	src, _ := block["source"].(map[string]any)
	if auth != "Bearer "+fmt.Sprintf(pcMintedFmt, 1) || body["model"] != "example/vision" || block["type"] != "image" || src["data"] != img {
		t.Fatalf("the vision call: auth %q, model %v, first block %v", auth, body["model"], block)
	}
	if rec := read(); rec.Code != http.StatusPaymentRequired || !strings.Contains(rec.Body.String(), "daily_cap") {
		t.Fatalf("past the cap: %d %s; want 402 daily_cap", rec.Code, rec.Body.String())
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if len(f.or.msgAuth) != 1 {
		t.Fatalf("the provider saw %d calls; the refused image must send nothing", len(f.or.msgAuth))
	}
}

// TestARefusedKeyIsRotated: when the provider refuses the minted key (it was
// revoked at OpenRouter), the turn says so — never as the daily cap — and
// muster mints another with the management key; the next turn runs on it.
func TestARefusedKeyIsRotated(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText("answered", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	if evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"one"}`); kinds(evs) != "user,delta,message,done" {
		t.Fatalf("CONTROL: the first turn: %s", kinds(evs))
	}
	f.or.mu.Lock()
	f.or.revoked = map[string]bool{"Bearer " + fmt.Sprintf(pcMintedFmt, 1): true}
	f.or.mu.Unlock()
	evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"two"}`)
	if e := evs[len(evs)-2]; e.Kind != "error" || e.Data["code"] != previewchat.CodeKey {
		t.Fatalf("a refused key: %s %v; want a key error", kinds(evs), e.Data)
	}
	if evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"three"}`); kinds(evs) != "user,delta,message,done" {
		t.Fatalf("after the rotation: %s", kinds(evs))
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	last := f.or.msgAuth[len(f.or.msgAuth)-1]
	if len(f.or.mints) != 2 || last != "Bearer "+fmt.Sprintf(pcMintedFmt, 2) {
		t.Fatalf("%d mints, the last call on %q; want a second mint and the turn on it", len(f.or.mints), last)
	}
}

// pcLastError is a turn's error event (the one before the spend line).
func pcLastError(t *testing.T, evs []pcEvent) map[string]any {
	t.Helper()
	if len(evs) < 2 || evs[len(evs)-2].Kind != "error" {
		t.Fatalf("the turn ended %s; want an error", kinds(evs))
	}
	return evs[len(evs)-2].Data
}

// TestA403MintsNoKey: OpenRouter answers 403 for a SPENT KEY LIMIT and for
// input its MODERATION flagged. Neither may mint a key — a fresh key would
// come with a fresh limit, so MUSTER_PREVIEW_CHAT_KEY_LIMIT_USD would cap
// nothing, and anyone can trigger moderation. The key limit reads as the
// server's budget being used up, moderation as this turn's refusal; the key
// minted for the first turn is the only one, in both cases (and for images).
func TestA403MintsNoKey(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText("answered", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	if evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"one"}`); kinds(evs) != "user,delta,message,done" {
		t.Fatalf("CONTROL: the first turn: %s", kinds(evs))
	}
	minted := "Bearer " + fmt.Sprintf(pcMintedFmt, 1)
	img := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nexample-image-bytes"))
	for _, c := range []struct {
		name, body, code, words string
		status                  int
	}{
		{"key limit", pcKeyLimit403, previewchat.CodeServerBudget, "budget is used up", http.StatusPaymentRequired},
		{"moderation", pcModeration403, previewchat.CodeRefused, "flagged", http.StatusUnprocessableEntity},
	} {
		f.or.mu.Lock()
		f.or.forbid = map[string]string{minted: c.body}
		f.or.mu.Unlock()
		evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"two"}`)
		if e := pcLastError(t, evs); e["code"] != c.code || !strings.Contains(fmt.Sprint(e["message"]), c.words) {
			t.Errorf("%s: %v; want %s", c.name, e, c.code)
		}
		rec := f.post(previewChatImagePath, ct, `{"origin":"`+pcOriginOf(pcPreviewX)+`","media_type":"image/png","data":"`+img+`"}`)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"`+c.code+`"`) {
			t.Errorf("%s, an image: %d %s; want %d %s", c.name, rec.Code, rec.Body.String(), c.status, c.code)
		}
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if len(f.or.mints) != 1 {
		t.Fatalf("%d keys minted; a 403 must mint none (only the first turn's key)", len(f.or.mints))
	}
}

// TestARefusedKeyWhoseLimitIsSpentIsNotReplaced: even a 401 does not mint
// when OpenRouter says the old key's limit is spent (GET /keys/{hash}): the
// chat says the server's budget is used up, and no key is minted.
func TestARefusedKeyWhoseLimitIsSpentIsNotReplaced(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText("answered", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	if evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"one"}`); kinds(evs) != "user,delta,message,done" {
		t.Fatalf("CONTROL: the first turn: %s", kinds(evs))
	}
	f.or.mu.Lock()
	f.or.revoked = map[string]bool{"Bearer " + fmt.Sprintf(pcMintedFmt, 1): true}
	f.or.spent = map[string]bool{"hash-1": true}
	f.or.mu.Unlock()
	evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"two"}`)
	if e := pcLastError(t, evs); e["code"] != previewchat.CodeServerBudget {
		t.Fatalf("a refused key whose limit is spent: %v; want server_budget", e)
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if len(f.or.mints) != 1 || f.or.keyReads == 0 {
		t.Fatalf("%d keys minted after %d key reads; want the key read and none minted", len(f.or.mints), f.or.keyReads)
	}
}

// TestKeyMintsAreBoundedPerHour: however often the provider refuses keys,
// this server mints at most previewchat.MaxMintsPerHour in an hour — the
// bound kept in the database, so a new process (a restart) honours it too.
func TestKeyMintsAreBoundedPerHour(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText("answered", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	revoked := map[string]bool{}
	var codes []string
	for i := 1; i <= previewchat.MaxMintsPerHour+2; i++ {
		evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"q"}`)
		if kinds(evs) == "user,delta,message,done" {
			codes = append(codes, "ok")
		} else {
			codes = append(codes, fmt.Sprint(pcLastError(t, evs)["code"]))
		}
		f.or.mu.Lock()
		for n := 1; n <= len(f.or.mints); n++ {
			revoked["Bearer "+fmt.Sprintf(pcMintedFmt, n)] = true
		}
		f.or.revoked = revoked
		f.or.mu.Unlock()
	}
	f.or.mu.Lock()
	mints := len(f.or.mints)
	f.or.mu.Unlock()
	if mints != previewchat.MaxMintsPerHour {
		t.Fatalf("%d keys minted (turns: %v); want the bound, %d", mints, codes, previewchat.MaxMintsPerHour)
	}
	// A fresh Keys on the same database (a restarted server) mints nothing.
	sealer, _ := credentials.NewServerSealer([]byte("0123456789abcdef0123456789abcdef"))
	keys, err := previewchat.NewKeys(previewchat.KeysConfig{Management: pcMgmtKey, LimitUSD: 5, API: f.or.srv.URL + "/v1",
		Store: previewchat.NewPGStore(f.pool), Sealer: sealer})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Rotate(authz.System(context.Background()), fmt.Sprintf(pcMintedFmt, mints)); !errors.Is(err, previewchat.ErrMintBound) {
		t.Fatalf("a restarted server's rotation: %v; want ErrMintBound", err)
	}
}

// TestAnImageIsReservedAsAnImageNotItsBytes: a ~2 MiB photo fits a $1 day —
// an image is reserved as previewchat.ImageTokens, not as its base64 read as
// tokens (which would reserve dollars and refuse every photo).
func TestAnImageIsReservedAsAnImageNotItsBytes(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText(`{"vendor":"Example","date":"2026-03-09","total":"1.00","currency":"USD"}`, 0.001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	raw := make([]byte, 2<<20)
	copy(raw, "\x89PNG\r\n\x1a\n")
	for i := 8; i < len(raw); i++ {
		raw[i] = byte(i * 7)
	}
	rec := f.post(previewChatImagePath, ct, `{"origin":"`+pcOriginOf(pcPreviewX)+`","media_type":"image/png","data":"`+
		base64.StdEncoding.EncodeToString(raw)+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("a 2 MiB image under a $1 cap: %d %s", rec.Code, rec.Body.String()[:min(400, rec.Body.Len())])
	}
}

// TestAnExpensiveModelReservesWhatItCosts: the reservation is at the chosen
// model's catalogue price (× margin, floored), so on a $0.03 day the cheap
// example/model answers and example/other (priced 200×) is refused before
// anything is sent.
func TestAnExpensiveModelReservesWhatItCosts(t *testing.T) {
	f := newPCFixture(t, true, 0.03)
	f.or.script = []string{pcText("cheap", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	if evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"hi"}`); kinds(evs) != "user,delta,message,done" {
		t.Fatalf("CONTROL: example/model: %s", kinds(evs))
	}
	if rec := f.post(previewChatModelPath, ct, `{"origin":"`+pcOriginOf(pcPreviewX)+`","chat":"`+chat+`","model":"example/other"}`); rec.Code != http.StatusOK {
		t.Fatalf("pick example/other: %d %s", rec.Code, rec.Body.String())
	}
	evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"hi"}`)
	if e := pcLastError(t, evs); e["code"] != previewchat.CodeDailyCap {
		t.Fatalf("example/other on a $0.03 day: %v; want daily_cap", e)
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if len(f.or.msgAuth) != 1 {
		t.Fatalf("the provider saw %d calls; the refused turn must send nothing", len(f.or.msgAuth))
	}
}

// TestTheDailyCapIsSharedOutAmongViewers: one share's holders get at most a
// quarter of the day and all watchers half: one share cannot take a second
// share's quarter, two shares can exhaust the watchers' half between them
// (a third is refused), and the owner still answers.
func TestTheDailyCapIsSharedOutAmongViewers(t *testing.T) {
	f := newPCFixture(t, true, 0.1)
	f.or.script = []string{pcText("costly", 0.03)}
	turn := func(viewer string) []pcEvent {
		ct := f.mustMint(f.tokA, pcPreviewX, viewer)
		chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
		evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"q"}`)
		return evs
	}
	ok := func(name string, evs []pcEvent) {
		t.Helper()
		if kinds(evs) != "user,delta,message,done" {
			t.Fatalf("%s: %s; want answered", name, kinds(evs))
		}
	}
	refused := func(name string, evs []pcEvent, words string) {
		t.Helper()
		if e := pcLastError(t, evs); e["code"] != previewchat.CodeDailyCap || !strings.Contains(fmt.Sprint(e["message"]), words) {
			t.Fatalf("%s: %v; want daily_cap (%s)", name, e, words)
		}
	}
	ok("share 1's first turn", turn("share:1"))
	refused("share 1 past its quarter", turn("share:1"), "this share's chat")
	ok("share 2 (its own quarter)", turn("share:2"))
	refused("share 3 (the watchers' half is spent)", turn("share:3"), "watchers")
	ok("the owner", turn("owner"))
}

// TestOneTurnOfAChatRunsAtATime: while a turn of a chat holds its lease (from
// any process: preview_chats.turn_until in the database), a second send to that chat is
// refused with nothing sent, and another chat is not held up; once the turn
// ends, the chat answers again.
func TestOneTurnOfAChatRunsAtATime(t *testing.T) {
	f := newPCFixture(t, true, 1)
	f.or.script = []string{pcText("answered", 0.0001)}
	ct := f.mustMint(f.tokA, pcPreviewX, "owner")
	chat, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	other, _ := f.open(ct, pcOriginOf(pcPreviewX), "")
	var id int64
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT id FROM preview_chats WHERE handle = $1`, chat).Scan(&id); err != nil {
		t.Fatal(err)
	}
	unlock, ok, err := previewchat.NewPGStore(f.pool).LockChat(authz.WithPrincipal(context.Background(),
		authz.Principal{UserID: f.a, Role: authz.RoleMember, Via: authz.ViaSession}), id)
	if err != nil || !ok {
		t.Fatalf("CONTROL: take the chat's lock: %v %v", ok, err)
	}
	rec := f.post(previewChatTurnPath, ct, `{"origin":"`+pcOriginOf(pcPreviewX)+`","chat":"`+chat+`","message":"two at once"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "turn_running") {
		t.Fatalf("a send while a turn runs: %d %s; want 409 turn_running", rec.Code, rec.Body.String())
	}
	if evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), other, `{"message":"elsewhere"}`); kinds(evs) != "user,delta,message,done" {
		t.Fatalf("CONTROL: another chat: %s", kinds(evs))
	}
	unlock()
	if evs, _ := f.turn(ct, pcOriginOf(pcPreviewX), chat, `{"message":"after"}`); kinds(evs) != "user,delta,message,done" {
		t.Fatalf("after the turn ended: %s", kinds(evs))
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if len(f.or.msgAuth) != 2 {
		t.Fatalf("the provider saw %d calls; the refused send must send nothing", len(f.or.msgAuth))
	}
}

// TestTwoProcessesRotatingOneDeadKeyLeaveOneLiveKey: two servers (two Keys
// on one database) are refused the same key and rotate it AT ONCE: both see
// it gone and both mint, but only one key is stored; the other process
// deletes the key it minted and adopts the stored one, so exactly one key is
// live at OpenRouter and both processes use it.
func TestTwoProcessesRotatingOneDeadKeyLeaveOneLiveKey(t *testing.T) {
	f := newPCFixture(t, true, 1)
	sys := authz.System(context.Background())
	sealer, _ := credentials.NewServerSealer([]byte("0123456789abcdef0123456789abcdef"))
	newKeys := func() *previewchat.Keys {
		k, err := previewchat.NewKeys(previewchat.KeysConfig{Management: pcMgmtKey, LimitUSD: 5, API: f.or.srv.URL + "/v1",
			Store: previewchat.NewPGStore(f.pool), Sealer: sealer})
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	a, b := newKeys(), newKeys()
	first, err := a.Key(sys)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Key(sys); err != nil || got != first {
		t.Fatalf("CONTROL: the second process reads the stored key: %q %v", got, err)
	}
	f.or.mu.Lock()
	f.or.revoked = map[string]bool{"Bearer " + first: true}
	f.or.gate = &sync.WaitGroup{}
	f.or.gate.Add(2)
	f.or.mu.Unlock()
	var wg sync.WaitGroup
	got := make([]string, 2)
	errs := make([]error, 2)
	for i, k := range []*previewchat.Keys{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); got[i], errs[i] = k.Rotate(sys, first) }()
	}
	wg.Wait()
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if errs[0] != nil || errs[1] != nil || got[0] == "" || got[0] != got[1] {
		t.Fatalf("the two rotations: %q %v; want one key for both", got, errs)
	}
	if len(f.or.mints) != 3 {
		t.Fatalf("%d mints; CONTROL: want the first and one per process (both raced)", len(f.or.mints))
	}
	var stored string
	if err := f.pool.QueryRow(sys, `SELECT key_hash FROM preview_chat_key WHERE id = 1`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	live := map[string]bool{"hash-1": true, "hash-2": true, "hash-3": true}
	for _, h := range f.or.deleted {
		delete(live, h)
	}
	if len(live) != 1 || !live[stored] {
		t.Fatalf("live at OpenRouter %v (deleted %v), stored %s; want exactly the stored key live", live, f.or.deleted, stored)
	}
}

// TestASecondProcessAdoptsTheKeyAnotherRotated: one server replaced the dead
// key; a second server still holding the dead one is refused it next and
// takes the stored replacement — no mint, no delete, one live key.
func TestASecondProcessAdoptsTheKeyAnotherRotated(t *testing.T) {
	f := newPCFixture(t, true, 1)
	sys := authz.System(context.Background())
	sealer, _ := credentials.NewServerSealer([]byte("0123456789abcdef0123456789abcdef"))
	newKeys := func() *previewchat.Keys {
		k, err := previewchat.NewKeys(previewchat.KeysConfig{Management: pcMgmtKey, LimitUSD: 5, API: f.or.srv.URL + "/v1",
			Store: previewchat.NewPGStore(f.pool), Sealer: sealer})
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	a, b := newKeys(), newKeys()
	first, _ := a.Key(sys)
	if got, _ := b.Key(sys); got != first {
		t.Fatalf("CONTROL: the second process reads the stored key: %q", got)
	}
	f.or.mu.Lock()
	f.or.revoked = map[string]bool{"Bearer " + first: true}
	f.or.mu.Unlock()
	second, err := a.Rotate(sys, first)
	if err != nil || second == first {
		t.Fatalf("CONTROL: the first process rotates: %q %v", second, err)
	}
	f.or.mu.Lock()
	mints, deletes := len(f.or.mints), len(f.or.deleted)
	f.or.mu.Unlock()
	if got, err := b.Rotate(sys, first); err != nil || got != second {
		t.Fatalf("the second process: %q %v; want the key the first stored", got, err)
	}
	f.or.mu.Lock()
	defer f.or.mu.Unlock()
	if len(f.or.mints) != mints || len(f.or.deleted) != deletes {
		t.Fatalf("the second process minted %d and deleted %d; want none", len(f.or.mints)-mints, len(f.or.deleted)-deletes)
	}
}
