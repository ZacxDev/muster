package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/push"
)

// askSettledBy reads ask id's 0255 columns as the system: its answer's
// channel, and who withdrew it and why.
func askSettledBy(t *testing.T, pool *pgxpool.Pool, id int64) (channel, by, reason string) {
	t.Helper()
	if err := pool.QueryRow(authz.System(context.Background()), `SELECT coalesce(answered_channel, ''), coalesce(cancelled_by, ''),
		coalesce(cancel_reason, '') FROM attention_asks WHERE id = $1`, id).Scan(&channel, &by, &reason); err != nil {
		t.Fatalf("read ask %d: %v", id, err)
	}
	return
}

// TestAnAsksPushIsLoggedAndItsTapAttributed, over a real Postgres and the
// real routes: an agent's ask reaches the owner's browser with the tap
// marker on its url, and push_log holds ONE row for it — the owner, its tag,
// event attention, kind ask, type send, the ask as its item, one device tried
// and one delivered, not opened. A GET of that url by the owner's signed-in
// session stamps opened_at; pressing the notification's button records the
// answer's channel as web_shade; the withdrawal that follows is its own row
// (type withdraw, kind resolved, the same ask).
func TestAnAsksPushIsLoggedAndItsTapAttributed(t *testing.T) {
	f := newAttnFixture(t, func(ext *Extensions, pool *pgxpool.Pool) { ext.PushLog = push.NewLogPG(pool) })
	id := f.ask(t, f.opTok, "Log this push?", "yes", "no")
	tag := attentionTag(attentionAskKey(id))
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM push_log WHERE tag = $1`, tag)
	})
	f.srv.WaitForPushes()

	var link string
	for _, p := range f.pusher.to(ep("attn-operator")) {
		if p.Tag == tag && p.Type != push.TypeResolved {
			link = p.Data["url"]
		}
	}
	u, err := url.Parse(link)
	if err != nil || u.Query().Get("via") != "push" || !push.ValidOpenKey(u.Query().Get("p")) {
		t.Fatalf("the ask's push url %q carries no tap marker", link)
	}
	key := u.Query().Get("p")

	type row struct {
		owner              int64
		event, kind, typ   string
		itemType           string
		itemID             int64
		devices, delivered int
		opened             bool
	}
	read := func() row {
		t.Helper()
		var r row
		if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT owner_id, event, kind, type, coalesce(item_type, ''),
			coalesce(item_id, 0), coalesce(devices, -1), coalesce(delivered, -1), opened_at IS NOT NULL FROM push_log WHERE open_key = $1`, key).
			Scan(&r.owner, &r.event, &r.kind, &r.typ, &r.itemType, &r.itemID, &r.devices, &r.delivered, &r.opened); err != nil {
			t.Fatalf("read the push's row: %v", err)
		}
		return r
	}
	if got, want := read(), (row{owner: 1, event: push.EventAttention, kind: "ask", typ: push.OpSend, itemType: "ask", itemID: id,
		devices: 1, delivered: 1}); got != want {
		t.Fatalf("the push's row %+v, want %+v", got, want)
	}

	w := f.call(t, http.MethodGet, link, nil, map[string]string{"Cookie": sessionCookieFor(f.srv)})
	if w.Code >= 400 {
		t.Fatalf("the tap: %d", w.Code)
	}
	if !read().opened {
		t.Fatal("the owner's tap on the push's url did not stamp opened_at")
	}

	if code, st := f.pushPress(t, id, "yes", nil); code != http.StatusOK || st != pushAnswerAnswered {
		t.Fatalf("the press: %d %q", code, st)
	}
	if ch, _, _ := askSettledBy(t, f.pool, id); ch != "web_shade" {
		t.Fatalf("an answer from the browser notification's button: channel %q, want web_shade", ch)
	}
	f.srv.WaitForPushes()
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM push_log WHERE owner_id = 1 AND tag = $1
		AND type = 'withdraw' AND kind = 'resolved' AND event = 'resolved' AND item_type = 'ask' AND item_id = $2`, tag, id).Scan(&n); err != nil || n < 1 {
		t.Fatalf("the withdrawal's row: %d (%v)", n, err)
	}
}

// TestTheAsksPageDismissRecordsTheOwner: the Asks page's Dismiss records the
// owner as the canceller, for its own reason.
func TestTheAsksPageDismissRecordsTheOwner(t *testing.T) {
	f := newAttnFixture(t)
	id := f.ask(t, f.opTok, "Dismiss me from the page?", "a", "b")
	rd, ct := form(url.Values{"x": {""}})
	w := f.call(t, http.MethodPost, "/asks/asks/"+strconv.FormatInt(id, 10)+"/cancel", rd, merge(f.operator(), ct))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body.String())
	}
	if _, by, reason := askSettledBy(t, f.pool, id); by != "owner" || reason != "asks_dismiss" {
		t.Fatalf("the page's Dismiss: cancelled_by %q, cancel_reason %q; want owner, asks_dismiss", by, reason)
	}
}

// TestAttentionCancelRecordsTheAsker: the asker's attention_cancel records
// the asker as the canceller.
func TestAttentionCancelRecordsTheAsker(t *testing.T) {
	f := newAttnFixture(t)
	id := f.ask(t, f.opTok, "Withdraw me?", "a", "b")
	if text, isErr, rpc := f.tool(t, f.opTok, attentionCancelTool, map[string]any{"id": id}); rpc != nil || isErr {
		t.Fatalf("attention_cancel: %v %s", rpc, text)
	}
	if _, by, reason := askSettledBy(t, f.pool, id); by != "asker" || reason != "attention_cancel" {
		t.Fatalf("attention_cancel: cancelled_by %q, cancel_reason %q; want asker, attention_cancel", by, reason)
	}
}
