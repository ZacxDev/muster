package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// POST /api/pages/{id}/assets (page_asset_api.go) through the real server
// against a real Postgres: the page OWNER's personal token attaches a file to
// any page they own — an agent's included — and the next version uses it;
// every other credential is refused by the publish API's door, another
// owner's page is the 404 of no such page, and the bytes are checked as a
// session's are. Every name and byte is invented.

func assetAPIPath(id int64) string {
	return "/api/pages/" + strconv.FormatInt(id, 10) + "/assets?filename=app.js"
}

// attachOverAPI posts data, declared ct, to page id with hdr.
func (f *pageFixture) attachOverAPI(t *testing.T, id int64, ct string, data []byte, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	h := map[string]string{}
	if ct != "" {
		h["Content-Type"] = ct
	}
	w := f.call(t, http.MethodPost, assetAPIPath(id), bytes.NewReader(data), merge(h, hdr))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// assetCount is how many assets page id holds.
func (f *pageFixture) assetCount(t *testing.T, id int64) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM page_assets WHERE page_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTheOwnersTokenAttachesAFileToTheirPage: the owner's personal token
// attaches a script to a page their AGENT made (201, its type and ref), and a
// version published over the API runs it; a PNG declared as a script is
// refused (415) and nothing is stored.
func TestTheOwnersTokenAttachesAFileToTheirPage(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "App", `[{"type":"markdown","text":"v1"}]`)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	code, out := f.attachOverAPI(t, id, "text/javascript", []byte("document.title = 'ready';\n"), tok)
	if code != http.StatusCreated || out["type"] != "text/javascript" || out["name"] != "app.js" || out["ref"] != "asset:"+out["asset_id"].(string) {
		t.Fatalf("the owner's token: %d %v", code, out)
	}
	ref := out["ref"].(string)
	body, _ := json.Marshal(map[string]any{"blocks": []map[string]any{{"type": "html", "html": `<script src="` + ref + `"></script>`}}})
	if w, a := f.publish(t, id, string(body), tok); w.Code != http.StatusCreated || a.Version != 2 {
		t.Fatalf("a version using the attached script: %d %+v", w.Code, a)
	}
	if code, out := f.attachOverAPI(t, id, "text/javascript", askMediaPNG, tok); code != http.StatusUnsupportedMediaType ||
		out["error"] != "the file was sent as text/javascript, but its bytes are image/png" {
		t.Errorf("a PNG sent as a script: %d %v", code, out)
	}
	if n := f.assetCount(t, id); n != 1 {
		t.Errorf("the page holds %d assets, want the one", n)
	}
}

// TestAnAPIAttachIsRefusedToEveryOtherCredential: a session or none is 401,
// the hook token and any other bearer 403, another member's own personal
// token the 404 of no such page — and nothing is stored by any of them.
func TestAnAPIAttachIsRefusedToEveryOtherCredential(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Owner's app", `[{"type":"markdown","text":"v1"}]`)
	js := []byte("console.log(1)\n")
	for name, c := range map[string]struct {
		hdr  map[string]string
		code int
	}{
		"the owner's session": {map[string]string{"Cookie": sessionCookieFor(f.srv)}, http.StatusUnauthorized},
		"the owner's browser": {f.ownerHdr(), http.StatusUnauthorized},
		"no credential":       {nil, http.StatusUnauthorized},
		"the hook token":      {pageBearer(connTestHookToken), http.StatusForbidden},
		"a wrong secret":      {pageBearer("not-the-hook-token-0123456789"), http.StatusForbidden},
	} {
		if code, out := f.attachOverAPI(t, id, "text/javascript", js, c.hdr); code != c.code || out["error"] != PageAssetNeedPersonalToken {
			t.Errorf("%s: %d %v, want %d", name, code, out, c.code)
		}
	}
	other := pageBearer(mintPersonalToken(t, f.connFixture, f.other))
	if code, out := f.attachOverAPI(t, id, "text/javascript", js, other); code != http.StatusNotFound || out["error"] != pageResponsesNotFound {
		t.Errorf("another member's token: %d %v", code, out)
	}
	if n := f.assetCount(t, id); n != 0 {
		t.Fatalf("refused attaches stored %d asset(s)", n)
	}
}
