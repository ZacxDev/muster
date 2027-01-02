package push

import (
	"context"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// pushLogRow is one push_log row as the system reads it.
type pushLogRow struct {
	owner              int64
	tag, event, kind   string
	typ, itemType      string
	itemID             int64
	devices, delivered int
	opened             bool
}

func readPushLog(t *testing.T, l *LogPG, key string) pushLogRow {
	t.Helper()
	var r pushLogRow
	if err := l.pool.QueryRow(authz.System(context.Background()), `SELECT owner_id, tag, event, kind, type,
		coalesce(item_type, ''), coalesce(item_id, 0), coalesce(devices, -1), coalesce(delivered, -1), opened_at IS NOT NULL
		FROM push_log WHERE open_key = $1`, key).Scan(&r.owner, &r.tag, &r.event, &r.kind, &r.typ, &r.itemType, &r.itemID,
		&r.devices, &r.delivered, &r.opened); err != nil {
		t.Fatalf("read push_log %s: %v", key, err)
	}
	return r
}

// TestThePushLogRecordsSettlesAndMarksOnlyItsOwnersOpen (migration 0255):
// Begin stores a push's tag, event, kind, type and item with a fresh open
// key; Settle records its devices; Opened stamps the first open by the
// owner's OWN principal only — another person's principal with the same key
// marks nothing (row-level security and the owner filter), a second open is
// not a first, and the system scope is no one's tap; Prune deletes by age.
func TestThePushLogRecordsSettlesAndMarksOnlyItsOwnersOpen(t *testing.T) {
	_, pool, dsn := pgStore(t)
	dbtest.OwnerExec(t, dsn, `TRUNCATE push_log`)
	l := NewLogPG(pool)
	ctx := context.Background()

	key, err := l.Begin(ctx, LogEntry{Owner: 2, Tag: "attention-ask-41", Event: EventAttention, Kind: KindAsk, Op: OpSend, ItemType: "ask", ItemID: 41})
	if err != nil || !ValidOpenKey(key) {
		t.Fatalf("begin: %q %v", key, err)
	}
	other, err := l.Begin(ctx, LogEntry{Owner: 3, Tag: "muster-test", Event: "test", Op: OpSend})
	if err != nil {
		t.Fatal(err)
	}
	if r := readPushLog(t, l, key); r != (pushLogRow{owner: 2, tag: "attention-ask-41", event: EventAttention, kind: "ask", typ: OpSend,
		itemType: "ask", itemID: 41, devices: -1, delivered: -1}) {
		t.Fatalf("begun: %+v", r)
	}
	if r := readPushLog(t, l, other); r.itemType != "" || r.itemID != 0 || r.kind != "" {
		t.Fatalf("a push naming no item: %+v", r)
	}
	if _, err := l.Begin(ctx, LogEntry{Tag: "x", Event: "test", Op: OpSend}); err == nil {
		t.Fatal("a record naming no owner was stored")
	}

	if err := l.Settle(ctx, 3, key, 9, 9); err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(ctx, 2, key, 2, 1); err != nil {
		t.Fatal(err)
	}
	if r := readPushLog(t, l, key); r.devices != 2 || r.delivered != 1 {
		t.Fatalf("settled: %+v (another owner's settle must not land)", r)
	}

	for name, c := range map[string]context.Context{
		"another person": as(3),
		"the system":     authz.System(ctx),
		"no principal":   ctx,
		"the admin":      as(authz.OperatorUserID),
	} {
		if first, err := l.Opened(c, key); err != nil || first {
			t.Fatalf("%s opened owner 2's push: %v %v", name, first, err)
		}
	}
	if readPushLog(t, l, key).opened {
		t.Fatal("marked opened by someone else")
	}
	if first, err := l.Opened(as(2), key); err != nil || !first {
		t.Fatalf("the owner's first open: %v %v", first, err)
	}
	if first, err := l.Opened(as(2), key); err != nil || first {
		t.Fatalf("a second open reads as first: %v %v", first, err)
	}
	if !readPushLog(t, l, key).opened {
		t.Fatal("not marked opened")
	}

	dbtest.OwnerExec(t, dsn, `UPDATE push_log SET sent_at = now() - interval '100 days' WHERE open_key = '`+other+`'`)
	n, err := l.Prune(ctx, time.Now().Add(-90*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("prune: %d %v; want the one old row", n, err)
	}
	readPushLog(t, l, key)
}
