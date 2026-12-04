package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionshare"
)

// A SHARED SESSION'S PREVIEWS, muster's half (session_preview.go): the share
// fixture plus a live viewer plugin of A's on an invented preview zone.

const sharePreviewZone = "https://*.previews.example.test"

// viewerPluginFor inserts a live viewer plugin of owner's and returns its id
// and token.
func viewerPluginFor(t *testing.T, w *isoWorld, owner int64) (int64, string) {
	t.Helper()
	tok, err := plugins.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	name := "previews-" + strconv.FormatInt(owner, 10) + "-" + w.suffix
	if err := w.pool.QueryRow(w.sys, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities, origin, entry_url)
		VALUES ($1, $2, 'Previews', $3, $2, '{viewer}', $4, 'https://w.previews.example.test/__muster/enter') RETURNING id`,
		owner, name, plugins.HashToken(tok), sharePreviewZone).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := authz.System(context.Background())
		_, _ = w.pool.Exec(bg, `DELETE FROM plugin_handoffs WHERE plugin_id = $1`, id)
		_, _ = w.pool.Exec(bg, `DELETE FROM plugins WHERE id = $1`, id)
	})
	return id, tok
}

func (f *shareFix) withPreviews(t *testing.T) {
	t.Helper()
	pats, err := plugins.ParseOrigins(sharePreviewZone)
	if err != nil {
		t.Fatal(err)
	}
	f.w.srv.ext.Plugins, f.w.srv.ext.PluginOrigins = plugins.NewPG(f.w.pool), pats
}

// pluginCall is a request with plugin token tok.
func (f *shareFix) pluginCall(path, tok, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Host = "muster.test"
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.w.h.ServeHTTP(rec, r)
	return rec
}

func shareCodeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct{ URL string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.URL == "" {
		t.Fatalf("hand-off answer %d %q", rec.Code, rec.Body.String())
	}
	u, err := url.Parse(out.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("muster_code")
}

// TestASharePreviewHandOffCarriesItsShare: a read link's holder's page has
// the owner's Preview control; its hand-off, minted on the OWNER's viewer
// plugin with no account, redeems to the share's window with the share (id,
// read, its expiry), and muster writes its OWN audit row of each hand-off it
// mints, as the owner's; the gateway's check answers only the owner's live
// shares (B's link is not) and writes nothing — a check that still carries an
// older gateway's events and in-use marks records none of them; after a
// revoke an unspent code redeems to nothing and the check answers it dead.
// CONTROL, the owner's own flow unchanged: A's own hand-off redeems with no
// share at all.
func TestASharePreviewHandOffCarriesItsShare(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	f.withPreviews(t)
	pid, ptok := viewerPluginFor(t, w, w.a.uid)
	tok := f.makeLink(t, w.a.uid, f.shared, "1h")
	id := f.linkID(t, tok)

	page := f.anon("GET", sessionshare.Path(tok))
	if !strings.Contains(page.Body.String(), sessionshare.Path(tok)+"/preview-handoff") ||
		!strings.Contains(page.Header().Get("Content-Security-Policy"), "https://*.previews.example.test") {
		t.Errorf("the holder's page has no Preview control on the owner's plugin (CSP %q)", page.Header().Get("Content-Security-Policy"))
	}
	mint := func() string {
		r := httptest.NewRequest("POST", sessionshare.Path(tok)+"/preview-handoff", strings.NewReader(`{"plugin":`+strconv.FormatInt(pid, 10)+`}`))
		r.Host = "muster.test"
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, r)
		return shareCodeOf(t, rec)
	}
	red := f.pluginCall("/plugin/v1/handoffs/redeem", ptok, `{"code":"`+mint()+`"}`)
	var h plugins.Handoff
	if err := json.Unmarshal(red.Body.Bytes(), &h); red.Code != http.StatusOK || err != nil {
		t.Fatalf("redeem: %d %s", red.Code, red.Body.String())
	}
	if h.Share == nil || h.Share.ID != id || h.Share.Role != "read" || h.Share.ExpiresAt.IsZero() ||
		h.OwnerID != w.a.uid || h.Target.Mirror == nil || h.Target.Mirror.Session != f.shared {
		t.Errorf("the redeemed share hand-off: %+v (target %+v); want share %d read, A's shared session", h, h.Target.Mirror, id)
	}
	var via, detail string
	if err := w.pool.QueryRow(w.sys, `SELECT via, detail::text FROM audit_log WHERE action = $1 AND object = $2 AND user_id = $3`,
		sessionshare.ActionGuestPreviewHandoff, sessionshare.Object(id), w.a.uid).Scan(&via, &detail); err != nil {
		t.Errorf("A's audit row of the holder's preview hand-off: %v; want one", err)
	} else if via != "session-link" || !strings.Contains(detail, `"plugin": `+strconv.FormatInt(pid, 10)) || strings.Contains(detail, `"guest"`) {
		t.Errorf("the hand-off's audit row: via %q detail %s; want session-link, the plugin, no guest", via, detail)
	}

	other, err := f.store.Create(ownerCtx(w.b.uid), sessionshare.Target{Host: "build-01", Session: f.bSession}, sessionshare.KindRead, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"shares":[` + strconv.FormatInt(id, 10) + `,` + strconv.FormatInt(other.ID, 10) + `],"in_use":[` + strconv.FormatInt(id, 10) +
		`],"events":[{"share":` + strconv.FormatInt(id, 10) + `,"action":"open","preview":"p1","port":5173}]}`
	chk := f.pluginCall(sharesCheckPath, ptok, body)
	if chk.Code != http.StatusOK || strings.TrimSpace(chk.Body.String()) != `{"live":[`+strconv.FormatInt(id, 10)+`]}` {
		t.Errorf("the check: %d %s; want only A's live share", chk.Code, chk.Body.String())
	}
	var reported int
	if err := w.pool.QueryRow(w.sys, `SELECT count(*) FROM audit_log WHERE object = $1 AND action LIKE 'session.share.guest.preview.%' AND action <> $2`,
		sessionshare.Object(id), sessionshare.ActionGuestPreviewHandoff).Scan(&reported); err != nil || reported != 0 {
		t.Errorf("audit rows written from the gateway's report: %d (%v); want 0", reported, err)
	}
	list := w.do(w.h, "GET", sessionSharesPath+"?"+url.Values{"host": {"build-01"}, "session": {f.shared}}.Encode(), "", cred{sessionUser: w.a.uid})
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), "data-share-previewing") {
		t.Errorf("A's Share page: %d, or it still says a preview is open from a plugin's report", list.Code)
	}

	unspent := mint()
	if n := f.auditCount(t, sessionshare.ActionGuestPreviewHandoff, id); n != 2 {
		t.Errorf("A's audit rows of the two hand-offs: %d; want 2", n)
	}
	if _, err := f.store.Revoke(ownerCtx(w.a.uid), id); err != nil {
		t.Fatal(err)
	}
	if rec := f.pluginCall("/plugin/v1/handoffs/redeem", ptok, `{"code":"`+unspent+`"}`); rec.Code != http.StatusNotFound {
		t.Errorf("a revoked share's unspent code: %d; want 404", rec.Code)
	}
	if rec := f.pluginCall(sharesCheckPath, ptok, `{"shares":[`+strconv.FormatInt(id, 10)+`]}`); strings.TrimSpace(rec.Body.String()) != `{"live":[]}` {
		t.Errorf("the check after the revoke: %s; want none live", rec.Body.String())
	}

	// (The owner's own mint route resolves a per-window host's window; this
	// fixture's hosts are per-session, so the owner's code is minted at the
	// store, as that route does, and redeemed through the real route.)
	ownCode, _, err := w.srv.ext.Plugins.MintHandoff(ownerCtx(w.a.uid), pid, plugins.HandoffIn{
		Target:  plugins.HandoffTarget{Mirror: &plugins.MirrorTarget{Host: "build-01", Session: f.sibling}},
		Origins: w.srv.ext.PluginOrigins}, time.Now())
	if err != nil {
		t.Fatalf("CONTROL: A's own hand-off: %v", err)
	}
	rec := f.pluginCall("/plugin/v1/handoffs/redeem", ptok, `{"code":"`+ownCode+`"}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"share"`) {
		t.Errorf("CONTROL: A's own redeem: %d %s; want no share", rec.Code, rec.Body.String())
	}
}
