package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorhost"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/uploads"
	"github.com/ZacxDev/muster/internal/uploads/uploadstest"
)

// fixedWindows is a host's listing.
type fixedWindows []mirrorhost.WindowInfo

func (w fixedWindows) Windows(context.Context) ([]mirrorhost.WindowInfo, error) { return w, nil }

// TestEveryRuntimesPageAndAskTakeFilesFromItsOwnDirectory: THE SEAM, for opencode
// and Codex, over the host's real proxy and a real muster: page_create reads
// blocks_path, page_asset_upload and attention_ask send a file, each from the
// bound session's directory; the page belongs to the session's window, and the
// files are where muster keeps a Claude Code session's.
func TestEveryRuntimesPageAndAskTakeFilesFromItsOwnDirectory(t *testing.T) {
	objs := &uploadstest.Objects{}
	f, ws, _, _ := newMirrorMCPFixture(t, func(ext *Extensions, pool *pgxpool.Pool) {
		sg, err := uploads.NewSigner("runtime-files-signing-key-0123456789abcdef")
		if err != nil {
			t.Fatal(err)
		}
		ext.Uploads = &uploads.Service{Store: uploads.NewPG(pool), Objects: objs, Signer: sg, PublicURL: "https://muster.example.test",
			MaxBytes: 25 << 20, LinkTTL: time.Hour}
		ext.Pages = pages.NewPG(pool)
	})
	f.mirror.mu.Lock()
	f.mirror.windows = append(append(f.mirror.windows, codexWindow("@20", cxHere)), ocMirrorWindows()...)
	f.mirror.mu.Unlock()
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = f.pool.Exec(sys, `DELETE FROM uploads WHERE owner_id = 1 AND filename LIKE 'rt-%'`)
		_, _ = f.pool.Exec(sys, `DELETE FROM pages WHERE owner_id = 1 AND mirror_host = 'ws' AND title LIKE 'Runtime %'`)
	})
	muster := httptest.NewServer(f.h)
	t.Cleanup(muster.Close)
	cwd := t.TempDir()
	for name, data := range map[string][]byte{"rt-shot.png": askMediaPNG, "page.json": []byte(`[{"type":"markdown","text":"from a file"}]`)} {
		if err := os.WriteFile(filepath.Join(cwd, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	proxy := &mirrorhost.MCPProxy{URL: muster.URL, Token: ws, AllowHTTP: true, Secret: "local-secret",
		OpenCodeDirectory: func(id string) (string, bool) { return cwd, id == "ses_launch" },
		Windows: fixedWindows{
			{Session: "cx", ID: "@20", Pane: "%20", Agent: &mirrorhost.AgentPane{Runtime: "codex", Pane: "%20", Gen: cxHere, Codex: &mirrorhost.CodexPane{Cwd: cwd}}},
			{Session: "oc", ID: "@5", Pane: "%5", Agent: &mirrorhost.AgentPane{Runtime: "opencode", Pane: "%5", Gen: "ses_launch", Send: true}},
		}}
	for client, c := range map[string]struct {
		meta        map[string]any
		key, window string
	}{
		"opencode": {map[string]any{mirror.OpenCodeSessionMeta: "ses_launch"}, "opencode:ses_launch", "@5"},
		"codex":    {map[string]any{"threadId": cxHere}, "codex:" + cxHere, "@20"},
	} {
		call := func(name string, args map[string]any) map[string]any {
			t.Helper()
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args, "_meta": c.meta}})
			r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(raw)))
			r.Header.Set("Authorization", "Bearer local-secret")
			r.Header.Set("X-Muster-Client", client)
			w := httptest.NewRecorder()
			proxy.ServeHTTP(w, r)
			var reply struct {
				Result struct {
					Content []struct{ Text string } `json:"content"`
					IsError bool                    `json:"isError"`
				} `json:"result"`
			}
			out := map[string]any{}
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.Result.Content) == 0 || reply.Result.IsError ||
				json.Unmarshal([]byte(reply.Result.Content[0].Text), &out) != nil {
				t.Fatalf("%s, %s: %d %s", client, name, w.Code, w.Body)
			}
			return out
		}
		id := pnum(call("page_create", map[string]any{"title": "Runtime " + client, "blocks_path": "page.json"})["page_id"])
		var session, window string
		if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT mirror_session, mirror_window FROM pages WHERE id = $1`, id).
			Scan(&session, &window); err != nil || session != c.key || window != c.window {
			t.Fatalf("%s: the page is %s's in %s (%v)", client, session, window, err)
		}
		if ref, _ := call("page_asset_upload", map[string]any{"page_id": id, "path": "rt-shot.png"})["ref"].(string); !strings.HasPrefix(ref, "asset:") {
			t.Errorf("%s: the asset's ref is %q", client, ref)
		}
		ask, err := f.attn.Get(asUser(1), pnum(call("attention_ask", map[string]any{"question": "Look right?", "attachments": []string{"rt-shot.png"}})["id"]))
		if err != nil || ask.Asker.MirrorSession != c.key || len(ask.Attachments) != 1 || ask.Attachments[0].Name != "rt-shot.png" {
			t.Errorf("%s: the ask is %+v (%v)", client, ask, err)
		}
	}
}
