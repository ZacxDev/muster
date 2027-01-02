package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/ui"
)

// anonPost is a same-origin form POST with no credential at all.
func (f *shareFix) anonPost(path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Host = "muster.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://muster.test")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	f.w.h.ServeHTTP(rec, r)
	return rec
}

// refusedWithoutAnAccount reports whether rec refused a request that carried
// no account: a 4xx/5xx, or a redirect to sign in.
func refusedWithoutAnAccount(rec *httptest.ResponseRecorder) bool {
	if rec.Code >= 400 {
		return true
	}
	return rec.Code >= 300 && strings.Contains(rec.Header().Get("Location"), "login")
}

// TestAClaimedFullLinkStillWatchesReadOnlyAndNeverTypes (operator decision:
// watching without an account stays open after the link is claimed, until it
// expires or is revoked; only the claimer types). On an -interactive host
// that takes pastes, a guest claims a full link. Then, with no credential:
// the join page still offers watching; /watch opens read-only (no join offer,
// no message box) and its screen shows the session; and every way to type or
// act is refused — live keys (403), a chat turn into the Rendered view and
// into the terminal, a send under the link's own path, a question's answer —
// with nothing reaching the pane; and its preview hand-off carries the READ
// role (the gateway then refuses Open and Close:
// TestOneShareHeldByItsAccountAndByAnAnonymousWatcher). The binding is still
// the claimer's. CONTROL: the claimer's own send lands.
func TestAClaimedFullLinkStillWatchesReadOnlyAndNeverTypes(t *testing.T) {
	f := newShareFixWith(t, true)
	w := f.w
	f.withPreviews(t)
	pid, ptok := viewerPluginFor(t, w, w.a.uid)
	session := "claimed" + w.suffix
	pb := &pasteBackend{shareBackend: &shareBackend{sessions: []string{session}, server: fixtureTmuxServer}}
	f.connectHost(t, w.a.uid, "build-24", pb, func() bool { return f.svc.Hub().Online(w.a.uid, "build-24", session) })
	guest := scanGuest(t, w, "Claimer "+w.suffix)
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-24", Session: session, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Redeem(context.Background(), l.Token, guest); err != nil {
		t.Fatal(err)
	}
	if rec := f.guestSend(guest, "build-24", session, "", "from the claimer"); rec.Code != http.StatusSeeOther || !slices.Equal(pb.pasted(), []string{"from the claimer"}) {
		t.Fatalf("CONTROL: the claimer's send: %d, pasted %q", rec.Code, pb.pasted())
	}

	if join := f.anon("GET", sessionshare.Path(l.Token)); join.Code != http.StatusOK || !strings.Contains(join.Body.String(), `id="shared-watch"`) {
		t.Errorf("the claimed link's join page: %d; want 200 still offering to watch without an account", join.Code)
	}
	page := f.anon("GET", sessionshare.Path(l.Token)+"/watch")
	body := page.Body.String()
	if page.Code != http.StatusOK || !strings.Contains(body, `data-ws="`+sessionshare.Path(l.Token)+`/terminal/ws"`) {
		t.Fatalf("watching the claimed link without an account: %d\n%s", page.Code, truncate(body, 600))
	}
	for _, leak := range []string{`id="share-join"`, `id="mv-input"`, `id="mv-send"`, `name="text"`, `data-keys=""`, `id="shared-asks"`} {
		if strings.Contains(body, leak) {
			t.Errorf("the read-only page of a claimed link carries %q", leak)
		}
	}
	screen, _ := f.openScreen(t, l.Token, "")
	shareWaitFor(t, "the read-only screen of the claimed link", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of "+session) })

	if rec := f.anon("GET", sessionshare.Path(l.Token)+"/terminal/ws?mode="+terminalModeInteractive); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), SessionLinkReadOnlyRefusal) {
		t.Errorf("live keys without an account on a claimed link: %d %q; want 403 %q", rec.Code, rec.Body.String(), SessionLinkReadOnlyRefusal)
	}
	owner := strconv.FormatInt(w.a.uid, 10)
	turn := url.Values{"host": {"build-24"}, "session": {session}, "text": {"from a stranger"}, "nonce": {newSendNonce()}}
	for _, path := range []string{ui.MirrorSendPath + "?owner=" + owner, ui.MirrorTerminalSendPath + "?owner=" + owner, sessionshare.Path(l.Token) + "/send"} {
		if rec := f.anonPost(path, turn); !refusedWithoutAnAccount(rec) {
			t.Errorf("a chat turn without an account to %s: %d → %q; want it refused", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := f.anonPost(sharedSessionPath(l.ID)+"/asks/1/answer", url.Values{"answer": {"yes"}}); !refusedWithoutAnAccount(rec) {
		t.Errorf("an answer without an account: %d → %q; want it refused", rec.Code, rec.Header().Get("Location"))
	}
	if got := pb.pasted(); !slices.Equal(got, []string{"from the claimer"}) {
		t.Errorf("🔴 pasted after the stranger's attempts: %q; want only the claimer's message", got)
	}

	mint := httptest.NewRequest("POST", sessionshare.Path(l.Token)+"/preview-handoff", strings.NewReader(`{"plugin":`+strconv.FormatInt(pid, 10)+`}`))
	mint.Host = "muster.test"
	mint.Header.Set("Content-Type", "application/json")
	mrec := httptest.NewRecorder()
	w.h.ServeHTTP(mrec, mint)
	red := f.pluginCall("/plugin/v1/handoffs/redeem", ptok, `{"code":"`+shareCodeOf(t, mrec)+`"}`)
	var h plugins.Handoff
	if err := json.Unmarshal(red.Body.Bytes(), &h); red.Code != http.StatusOK || err != nil || h.Share == nil || h.Share.Role != "read" {
		t.Errorf("the stranger's preview hand-off on a claimed link: %d %s; want role read", red.Code, red.Body.String())
	}
	if g, err := f.store.ByToken(context.Background(), l.Token); err != nil || g.RedeemedBy != guest {
		t.Errorf("the binding after the stranger's attempts: %+v, %v; want the claimer %d", g, err, guest)
	}
}
