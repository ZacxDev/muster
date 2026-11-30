package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/authz"
)

// A TEAM AGENT'S TERMINAL NAMING ONE OF ITS CHATS (?session=): the team gate
// (teamAgentTerminal) is the route's, whatever the chat — a viewer is refused
// 403 — and an operator's terminal is read-only unless it asks for mode=rw.
// Through admit (the request door, with the gate) and the real socket
// handler, over the team world (team_agents_pg_test.go), its chief's chat
// named explicitly.
func TestATeamTerminalNamingAChatKeepsTheGateAndTheMode(t *testing.T) {
	td := newTeamDispatchWorld(t)
	ft := newFakeTerminal()
	td.w.srv.ext.Provisioner = ft
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, _ := strconv.ParseInt(r.URL.Query().Get("as"), 10, 64)
		ctx := td.personCtx(uid, authz.ViaSession, true)
		r = r.WithContext(ctx)
		r.Pattern = "GET /agents/{name}/terminal/ws"
		r.SetPathValue("name", td.chief.Name)
		td.w.srv.admit(w, r, td.w.srv.handleAgentTerminalWS, td.w.srv.principalFor(context.Background(), uid, authz.ViaSession))
	}))
	t.Cleanup(ts.Close)
	dial := func(uid int64, mode string) (*websocket.Conn, *http.Response, error) {
		q := "?as=" + strconv.FormatInt(uid, 10) + "&session=" + strconv.FormatInt(td.session.ID, 10)
		if mode != "" {
			q += "&mode=" + mode
		}
		h := http.Header{}
		h.Set("Origin", ts.URL)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/agents/"+td.chief.Name+"/terminal/ws"+q,
			&websocket.DialOptions{HTTPHeader: h})
	}

	// V (viewer), naming the chat: 403, nothing attached.
	if _, resp, err := dial(td.v.uid, "rw"); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("V (viewer) with ?session=: %v %v; want 403", resp, err)
	}
	if calls, _, _, _, _ := ft.snapshot(); len(calls) != 0 {
		t.Fatalf("a viewer's terminal attached %+v", calls)
	}
	// B (operator), naming the chat: read-only by default, read-write on mode=rw.
	for _, c := range []struct {
		mode     string
		readOnly bool
	}{{"", true}, {"rw", false}} {
		conn, resp, err := dial(td.w.b.uid, c.mode)
		if err != nil {
			t.Fatalf("B (operator), mode %q: %v %v", c.mode, resp, err)
		}
		readUntil(t, conn, "ready")
		conn.CloseNow()
	}
	calls, _, _, _, _ := ft.snapshot()
	if len(calls) != 2 || !calls[0].readOnly || calls[1].readOnly || calls[0].agent != td.chief.Name {
		t.Fatalf("B's attaches %+v; want the team chief read-only, then read-write on mode=rw", calls)
	}
}
