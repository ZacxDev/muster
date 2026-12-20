package push

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/ZacxDev/muster/internal/metrics"
)

// TestTheDeliveryCounterCarriesKindAndType: muster_push_delivery_total is
// counted under the push's kind and type as well as its result — a task
// push's replacement as {ok, task, update}, a withdrawal as {ok, resolved,
// withdraw} whatever Kind its payload names, and a payload whose Kind is not
// in Kinds as kind "none" (the label stays a closed set). The log line
// carries both too.
func TestTheDeliveryCounterCarriesKindAndType(t *testing.T) {
	const ep = "https://fcm.googleapis.com/fcm/send/owner7-labels"
	for _, c := range []struct {
		name       string
		p          Payload
		kind, typ  string
		logSuffix  string
		otherLabel [2]string // a series that must NOT move
	}{
		{"an update", Payload{Type: "review", Tag: "task-3-done", Kind: KindTask, Update: true}, "task", OpUpdate,
			"kind=task type=update", [2]string{"task", OpSend}},
		{"a send", Payload{Type: "page", Tag: "page-9-ready", Kind: KindPage}, "page", OpSend,
			"kind=page type=send", [2]string{"none", OpSend}},
		{"a withdrawal", Payload{Type: TypeResolved, Tag: "attention-ask-4", Kind: KindAsk}, "resolved", OpWithdraw,
			"kind=resolved type=withdraw", [2]string{"ask", OpWithdraw}},
		{"an unknown kind", Payload{Type: "notify", Tag: "x", Kind: Kind("not-a-kind")}, "none", OpSend,
			"kind=none type=send", [2]string{"not-a-kind", OpSend}},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := &memStore{devs: []Device{dev(1, 7, ep)}}
			want := metrics.PushDelivery.WithLabelValues(ResultOK, c.kind, c.typ)
			other := metrics.PushDelivery.WithLabelValues(ResultOK, c.otherLabel[0], c.otherLabel[1])
			before, otherBefore := testutil.ToFloat64(want), testutil.ToFloat64(other)
			var logs bytes.Buffer
			NewService(store, &scriptPusher{}, VAPIDConfig{}, log.New(&logs, "", 0)).SendTo(context.Background(), 7, c.p)
			if got := testutil.ToFloat64(want) - before; got != 1 {
				t.Errorf("{ok,%s,%s} moved %v, want 1", c.kind, c.typ, got)
			}
			if got := testutil.ToFloat64(other) - otherBefore; got != 0 {
				t.Errorf("{ok,%s,%s} moved %v, want 0", c.otherLabel[0], c.otherLabel[1], got)
			}
			if !strings.Contains(logs.String(), c.logSuffix) {
				t.Errorf("the delivery line does not say %q:\n%s", c.logSuffix, logs.String())
			}
		})
	}
}

// TestOpAndLedgerKind pins the two enumerations the push log and the counter
// read: Op from the payload's own fields, LedgerKind always in Kinds or "".
func TestOpAndLedgerKind(t *testing.T) {
	for _, c := range []struct {
		p    Payload
		op   string
		kind Kind
	}{
		{Payload{Type: "attention", Kind: KindAsk}, OpSend, KindAsk},
		{Payload{Type: "attention", Kind: KindAsk, Update: true}, OpUpdate, KindAsk},
		{Payload{Type: "attention", Kind: KindSession, Silent: true}, OpSend, KindSession},
		{Payload{Type: TypeResolved, Update: true, Kind: KindTask}, OpWithdraw, KindWithdraw},
		{Payload{Type: "notify"}, OpSend, ""},
		{Payload{Type: "notify", Kind: Kind("bogus")}, OpSend, ""},
	} {
		if got := c.p.Op(); got != c.op {
			t.Errorf("%+v: Op %q, want %q", c.p, got, c.op)
		}
		if got := LedgerKind(c.p); got != c.kind {
			t.Errorf("%+v: LedgerKind %q, want %q", c.p, got, c.kind)
		}
	}
}

// TestOpenKeys: a fresh key has the shape the URL check and the column's
// CHECK accept, two are different, and the check refuses near-misses.
func TestOpenKeys(t *testing.T) {
	a, err := NewOpenKey()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewOpenKey()
	if !ValidOpenKey(a) || !ValidOpenKey(b) || a == b {
		t.Fatalf("keys %q %q", a, b)
	}
	for _, bad := range []string{"", a[:OpenKeyLen-1], a + "x", "abcdefghijklmno=", "abcdefghijklmn/p", "abcdefghijklmn p"} {
		if ValidOpenKey(bad) {
			t.Errorf("ValidOpenKey(%q) = true", bad)
		}
	}
}
