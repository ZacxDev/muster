package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
)

// Read-backs: when muster gives up on one (the timer, a plugin that was away,
// a live lease), what an answer needs, and what the claim hands the plugin.

// sweep is the server's timer pass (SweepOfficerAttention, every
// DefaultOfficerAttentionSweep in production): no filing and no claim runs.
func (w *outboundWorld) sweep() { w.srv.SweepOfficerAttention(w.ctx) }

// backdate rewrites read-back id's columns (set), as if time had passed.
func (w *outboundWorld) backdate(id int64, set string) {
	w.t.Helper()
	dbtest.OwnerExec(w.t, dbtest.DSN(w.t), `UPDATE plugin_readbacks SET `+set+` WHERE id = `+strconv.FormatInt(id, 10))
}

func (w *outboundWorld) claimN(tok string, limit int) readbackListing {
	w.t.Helper()
	rec := w.do("POST", "/plugin/v1/readbacks/claim", `{"limit":`+strconv.Itoa(limit)+`}`, bearerTok(tok))
	var l readbackListing
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &l) != nil {
		w.t.Fatalf("read-back claim: %d %s; want 200 {readbacks}", rec.Code, rec.Body.String())
	}
	return l
}

// TestTheTimerGivesUpOnAReadbackNoPluginClaims: a read-back its plugin never
// claims is answered unknown by muster's TIMER (no filing or claim needed to
// run the sweep) once ReadbackTTL has passed since it was filed — and not
// before.
func TestTheTimerGivesUpOnAReadbackNoPluginClaims(t *testing.T) {
	w := newOutboundWorld(t, true)
	id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","post_ref":"2122495152350453825"}`)
	if id == 0 {
		t.Fatalf("officer_post_readback: %s", out)
	}
	w.backdate(id, `created_at = now() - interval '5 hours'`)
	w.sweep()
	if p, n := w.readbackItem(id); n != 0 {
		t.Fatalf("given up 5 hours after filing: %v; want nothing before %s", p, plugins.ReadbackTTL)
	}
	w.backdate(id, `created_at = now() - interval '7 hours'`)
	w.sweep()
	p, n := w.readbackItem(id)
	if n != 1 || p["status"] != "unknown" || p["answered_by"] != "muster" ||
		!strings.Contains(p["detail"].(string), "no claim from the plugin for 6h0m0s") {
		t.Fatalf("the timer's answer: %d %v; want ONE unknown answered by muster, naming the 6h with no claim", n, p)
	}
	if l := w.claimReadbacks(w.tok); len(l.Readbacks) != 0 {
		t.Fatalf("a given-up read-back handed out: %+v", l)
	}
}

// TestASleepingPluginIsHandedItsReadbackOnWake: the plugin collected
// read-backs (one of two, limit 1) and went away; the other is now older
// than ReadbackTTL by FILING, but its plugin's last claim is recent, so
// neither the timer nor the plugin's own claim on waking gives it up: it is
// handed out. Only ReadbackTTL with no claim at all gives it up.
func TestASleepingPluginIsHandedItsReadbackOnWake(t *testing.T) {
	w := newOutboundWorld(t, true)
	var ids [2]int64
	for i := range ids {
		id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","text":"Post ` + strconv.Itoa(i) + `."}`)
		if id == 0 {
			t.Fatalf("officer_post_readback %d: %s", i, out)
		}
		ids[i] = id
	}
	if l := w.claimN(w.tok, 1); len(l.Readbacks) != 1 || l.Readbacks[0].ReadbackID != ids[0] {
		t.Fatalf("the first claim (limit 1): %+v; want read-back %d", l, ids[0])
	}
	if code, got := w.answerReadback(w.tok, ids[0], `{"status":"absent","detail":"read both places"}`); code != http.StatusOK {
		t.Fatalf("answer: %d %v", code, got)
	}
	// The plugin sleeps; the second was filed 7 hours ago.
	w.backdate(ids[1], `created_at = now() - interval '7 hours'`)
	w.sweep()
	if p, n := w.readbackItem(ids[1]); n != 0 {
		t.Fatalf("the timer gave up on a read-back whose plugin claimed just now: %v", p)
	}
	l := w.claimReadbacks(w.tok)
	if len(l.Readbacks) != 1 || l.Readbacks[0].ReadbackID != ids[1] {
		t.Fatalf("the claim on waking: %+v; want read-back %d handed out, not given up", l, ids[1])
	}
	if p, n := w.readbackItem(ids[1]); n != 0 {
		t.Fatalf("an item for a read-back just handed out: %v", p)
	}
	// Silent for ReadbackTTL since that claim, its lease long lapsed: given up.
	w.backdate(ids[1], `lease_until = now() - interval '6 hours', last_claim_at = now() - interval '7 hours'`)
	w.sweep()
	p, n := w.readbackItem(ids[1])
	if n != 1 || p["status"] != "unknown" || p["answered_by"] != "muster" ||
		!strings.Contains(p["detail"].(string), "no claim from the plugin for 6h0m0s") {
		t.Fatalf("after 7 hours with no claim: %d %v; want ONE unknown answered by muster", n, p)
	}
}

// TestALiveLeaseIsNeverGivenUp: the plugin holds a live lease on a read-back
// filed 7 hours ago; another filing's sweep and the timer leave it alone,
// and the plugin's found is recorded and reaches the officer.
func TestALiveLeaseIsNeverGivenUp(t *testing.T) {
	w := newOutboundWorld(t, true)
	id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","post_ref":"2122495152350453825"}`)
	if id == 0 {
		t.Fatalf("officer_post_readback: %s", out)
	}
	if l := w.claimReadbacks(w.tok); len(l.Readbacks) != 1 {
		t.Fatalf("claim: %+v", l)
	}
	w.backdate(id, `created_at = now() - interval '7 hours'`)
	if other, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","text":"Another post."}`); other == 0 {
		t.Fatalf("another filing: %s", out)
	}
	w.sweep()
	if p, n := w.readbackItem(id); n != 0 {
		t.Fatalf("given up under a live lease: %v", p)
	}
	code, got := w.answerReadback(w.tok, id, `{"status":"found","post_ref":"2122495152350453825","url":"https://x.example/a/status/2122495152350453825","detail":"read back"}`)
	if code != http.StatusOK || got["status"] != "found" {
		t.Fatalf("the plugin's answer under its lease: %d %v; want 200 found", code, got)
	}
	if p, n := w.readbackItem(id); n != 1 || p["status"] != "found" || p["answered_by"] != "plugin" {
		t.Fatalf("the officer's item: %d %v; want ONE found by the plugin", n, p)
	}
}

// TestTheLeaseClauseAloneKeepsALiveRead (INVARIANT GUARD of readbackDue's
// live-lease clause, not regression coverage): a claim stamps last_claim_at,
// so in production a live lease always has a recent claim and the TTL arm
// cannot reach it. Here the row is put in the state the clause alone must
// hold — a live lease with filing AND last claim 7 hours old, 3 hand-outs.
func TestTheLeaseClauseAloneKeepsALiveRead(t *testing.T) {
	w := newOutboundWorld(t, true)
	id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","post_ref":"2122495152350453825"}`)
	if id == 0 {
		t.Fatalf("officer_post_readback: %s", out)
	}
	if l := w.claimReadbacks(w.tok); len(l.Readbacks) != 1 {
		t.Fatalf("claim: %+v", l)
	}
	w.backdate(id, `created_at = now() - interval '7 hours', last_claim_at = now() - interval '7 hours', attempts = 3`)
	w.sweep()
	if p, n := w.readbackItem(id); n != 0 {
		t.Fatalf("given up under a live lease: %v", p)
	}
	// Control: the same row with its lease lapsed is given up.
	w.backdate(id, `lease_until = now() - interval '1 second'`)
	w.sweep()
	if p, n := w.readbackItem(id); n != 1 || p["status"] != "unknown" {
		t.Fatalf("control, the lease lapsed: %d %v; want ONE unknown", n, p)
	}
}

// TestAReadbackAnswerNeedsTheClaim: the plugin answers only a read-back it
// has claimed: before the claim, 409 and nothing reaches the officer.
func TestAReadbackAnswerNeedsTheClaim(t *testing.T) {
	w := newOutboundWorld(t, true)
	id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","post_ref":"2122495152350453825"}`)
	if id == 0 {
		t.Fatalf("officer_post_readback: %s", out)
	}
	if code, got := w.answerReadback(w.tok, id, `{"status":"absent","detail":"never claimed"}`); code != http.StatusConflict {
		t.Fatalf("an answer before the claim: %d %v; want 409", code, got)
	}
	if p, n := w.readbackItem(id); n != 0 {
		t.Fatalf("an unclaimed answer reached the officer: %v", p)
	}
	if l := w.claimReadbacks(w.tok); len(l.Readbacks) != 1 || l.Readbacks[0].ReadbackID != id {
		t.Fatalf("claim: %+v", l)
	}
	if code, got := w.answerReadback(w.tok, id, `{"status":"absent","detail":"read both places"}`); code != http.StatusOK || got["status"] != "absent" {
		t.Fatalf("the answer after the claim: %d %v; want 200 absent", code, got)
	}
}

// TestAReadbackNamingAReplyDraftCarriesItsTimeAndParent: the claim hands the
// plugin the draft's created_at (the post cannot be older: the bound of its
// search) and, for a reply, the parent it answers; not the draft's status.
func TestAReadbackNamingAReplyDraftCarriesItsTimeAndParent(t *testing.T) {
	w := newOutboundWorld(t, true)
	did, out := w.postDraft(replyWithContext)
	if did == 0 {
		t.Fatalf("file the reply draft: %s", out)
	}
	var created time.Time
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT created_at FROM plugin_reply_drafts WHERE id = $1`, did).Scan(&created); err != nil {
		t.Fatal(err)
	}
	id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","draft_id":"` + strconv.FormatInt(did, 10) + `"}`)
	if id == 0 {
		t.Fatalf("officer_post_readback: %s", out)
	}
	rec := w.do("POST", "/plugin/v1/readbacks/claim", `{"limit":1}`, bearerTok(w.tok))
	var raw struct {
		Readbacks []struct {
			Draft map[string]any `json:"draft"`
		} `json:"readbacks"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &raw) != nil || len(raw.Readbacks) != 1 || raw.Readbacks[0].Draft == nil {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body.String())
	}
	d := raw.Readbacks[0].Draft
	at, _ := d["created_at"].(string)
	got, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || !got.Equal(created) {
		t.Fatalf("the draft's created_at: %v (%v); want %s", d["created_at"], err, created.Format(time.RFC3339Nano))
	}
	if d["parent_ref"] != "2122495152350453825" || d["target_kind"] != "reply" {
		t.Fatalf("the draft: %v; want parent_ref 2122495152350453825 for a reply", d)
	}
	if _, ok := d["status"]; ok {
		t.Fatalf("the draft carries its status (nothing reads it): %v", d)
	}
}

// TestTheReadbackToolTakesNoItemID: item_id was accepted and ignored; the
// tool no longer offers it.
func TestTheReadbackToolTakesNoItemID(t *testing.T) {
	props := postReadbackToolDef().Parameters["properties"].(map[string]any)
	if _, ok := props["item_id"]; ok {
		t.Fatalf("officer_post_readback still offers item_id: %v", props)
	}
	if _, ok := props["draft_id"]; !ok {
		t.Fatalf("control: draft_id is not among %v", props)
	}
}
