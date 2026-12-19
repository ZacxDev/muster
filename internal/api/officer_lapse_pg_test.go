package api

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestABuiltinOfficerHoldingALapsedItemCannotAttentionAsk: "ask it again
// once" holds for attention_ask, which is recorded on no item. Through the
// instance's own tools: CONTROL — holding an item with no lapse, its
// attention_ask is filed; holding one whose question lapsed and was not yet
// asked again, it is refused and sent to officer_ask_person on the item;
// holding one whose re-ask went unanswered, it is refused asked_again.
// RED at 84197d5a3: every attention_ask was filed.
func TestABuiltinOfficerHoldingALapsedItemCannotAttentionAsk(t *testing.T) {
	f := newConnFixture(t)
	srv, store := builtinOfficerServer(t, f, `[{"id":"`+builtinOfficerID+`","backend":"builtin"}]`, &bytes.Buffer{})
	defineBuiltin(t, store, "live")
	ctx := dbtest.AsOperator(context.Background())
	id, _, err := store.Enqueue(ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "release.post", SubjectKey: "lapsed-ask-1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a := startPoolInstance(t, f, srv, builtinOfficerID, "", 1, "fixture-lapse-attention-token")
	briefInstance(t, srv, a)
	if out := srv.dispatchAgentTool(ctx, a, officers.ToolClaim, `{}`); isToolErr(out) {
		t.Fatalf("claim: %s", out)
	}
	const ask = `{"question":"Which tone should the launch post take?","headline":"Which tone for the launch post?","context":"The draft is ready."}`
	if out := srv.dispatchAgentTool(ctx, a, attentionAskTool, ask); isToolErr(out) {
		t.Fatalf("control: holding an item with no lapse, attention_ask was refused: %s", out)
	}
	lapsed := `{"ask_id":1,"question":"Which tone?","asked_by":"muster","asked_at":"2001-01-01T00:00:00Z","status":"expired","lapsed":true}`
	dsn := dbtest.DSN(t)
	dbtest.OwnerExec(t, dsn, `UPDATE officer_items SET asks = $2::jsonb WHERE id = $1`, id, "["+lapsed+"]")
	out := srv.dispatchAgentTool(ctx, a, attentionAskTool, ask)
	if !isToolErr(out) || !strings.Contains(out, "not attention_ask") || !strings.Contains(out, "asked_again") {
		t.Fatalf("holding an item whose question lapsed: %s, want refused to officer_ask_person", out)
	}
	dbtest.OwnerExec(t, dsn, `UPDATE officer_items SET asks = $2::jsonb WHERE id = $1`, id,
		"["+lapsed+`,{"ask_id":2,"question":"Still: which tone?","asked_by":"i1","asked_at":"2001-01-02T00:00:00Z","status":"withdrawn"}]`)
	out = srv.dispatchAgentTool(ctx, a, attentionAskTool, ask)
	if !isToolErr(out) || !strings.Contains(out, "you already asked it again once, without an answer") || !strings.Contains(out, "asked_again") {
		t.Fatalf("holding an item whose re-ask went unanswered: %s, want refused asked_again", out)
	}
	if n := len(officerAsks(t, srv)); n != 1 {
		t.Fatalf("%d officer asks filed, want the control's one", n)
	}
}

// TestALapseSettlesByTheOwnersOwnAskDefault: the sweep's lapse, through the
// real path — the attention sweep raises the escalation, its owner's ask
// expires as a decision whose snapshot applies its no-answer default, its
// re-open cannot land then (another live item holds the subject), and 14
// days later, the subject free again, the sweep's lapse reads the OWNER'S
// ask, takes its default (escalationDefault) and settles the item by it:
// open, the default as its answer, marked defaulted, not lapsed. The clock
// is the officers' (officerNow), moved 15 days, never the wall clock.
// RED at 84197d5a3: the lapse read ran on time.Now(), so at a wall clock
// under 14 days nothing lapsed. (A default hardcoded to "" reads lapsed:
// true here, not the default: this test fails on it.)
func TestALapseSettlesByTheOwnersOwnAskDefault(t *testing.T) {
	f := newConnFixture(t)
	srv, store := builtinOfficerServer(t, f, `[{"id":"`+builtinOfficerID+`","backend":"builtin"}]`, &bytes.Buffer{})
	defineBuiltin(t, store, "live")
	clock := time.Now()
	srv.officerRT.now = func() time.Time { return clock }
	ctx := dbtest.AsOperator(context.Background())
	id, _, err := store.Enqueue(ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "release.post", SubjectKey: "lapse-default-1"}, clock)
	if err != nil {
		t.Fatal(err)
	}
	a := startPoolInstance(t, f, srv, builtinOfficerID, "", 1, "fixture-lapse-default-token")
	briefInstance(t, srv, a)
	if out := srv.dispatchAgentTool(ctx, a, officers.ToolClaim, `{}`); isToolErr(out) {
		t.Fatalf("claim: %s", out)
	}
	item := strconv.FormatInt(id, 10)
	if out := srv.dispatchAgentTool(ctx, a, officers.ToolComplete, `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"two tones fit",`+
		`"question":"Post it warm, or keep it held?","why":"Both tones fit the venue."}`); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	srv.SweepOfficerAttention(context.Background()) // raises the escalation
	got := officerAsks(t, srv)
	if len(got) != 1 {
		t.Fatalf("%d asks raised for the escalation, want one", len(got))
	}
	dsn := dbtest.DSN(t)
	// expired, as a decision whose own snapshot applies its no-answer default
	dbtest.OwnerExec(t, dsn, `UPDATE attention_asks SET status = 'expired', resolved_at = now(),
		options = '["Post it warm","Keep it held"]'::jsonb, headline = 'Post it warm, or keep it held?',
		why = jsonb_build_object('text', 'Both tones fit the venue.'),
		contract = '{"kind":"decision","recommend":"Post it warm","recommend_why":"The venue is friendly.","on_expiry":"Keep it held","default_applies":true}'::jsonb
		WHERE id = $1`, got[0].ID)
	other, _, err := store.Enqueue(ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "release.post", SubjectKey: "lapse-default-1"}, clock)
	if err != nil || other == 0 {
		t.Fatalf("a second live item of the subject: %d %v", other, err)
	}
	srv.SweepOfficerAttention(context.Background()) // settles it: its default cannot land
	if st := lapseItemStatus(t, f, id); st != officers.StatusEscalated {
		t.Fatalf("with the subject held, the item is %s after its ask expired, want still escalated", st)
	}
	if _, err := store.ResolveItem(ctx, 1, builtinOfficerID, other, "done", "", clock); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(13 * 24 * time.Hour)
	srv.SweepOfficerAttention(context.Background())
	if st := lapseItemStatus(t, f, id); st != officers.StatusEscalated {
		t.Fatalf("at 13 days the item is %s, want still escalated", st)
	}
	clock = clock.Add(2 * 24 * time.Hour)
	srv.SweepOfficerAttention(context.Background())
	var st string
	var raw []byte
	if err := f.pool.QueryRow(ctx, `SELECT status, asks FROM officer_items WHERE id = $1`, id).Scan(&st, &raw); err != nil {
		t.Fatal(err)
	}
	var asks []map[string]any
	_ = json.Unmarshal(raw, &asks)
	if st != officers.StatusOpen || len(asks) != 1 || asks[0]["answer"] != "Keep it held" || asks[0]["defaulted"] != true || asks[0]["lapsed"] != nil {
		t.Fatalf("at 15 days: %s with asks %s, want open with \"Keep it held\" as its defaulted answer, not lapsed", st, raw)
	}
}

// lapseItemStatus is item id's status.
func lapseItemStatus(t *testing.T, f *connFixture, id int64) string {
	t.Helper()
	var st string
	if err := f.pool.QueryRow(dbtest.AsOperator(context.Background()), `SELECT status FROM officer_items WHERE id = $1`, id).Scan(&st); err != nil {
		t.Fatal(err)
	}
	return st
}
