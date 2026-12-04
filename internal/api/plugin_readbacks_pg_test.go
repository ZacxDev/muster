package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// postReadback is the instance's officer_post_readback: the readback_id, or 0
// and the refusal.
func (w *outboundWorld) postReadback(args string) (int64, string) {
	out := w.call(officers.ToolPostReadback, args)
	var got struct {
		ReadbackID int64 `json:"readback_id"`
	}
	if isToolErr(out) || json.Unmarshal([]byte(out), &got) != nil {
		return 0, out
	}
	return got.ReadbackID, out
}

type readbackListing struct {
	Readbacks []struct {
		ReadbackID int64   `json:"readback_id"`
		Venue      string  `json:"venue"`
		Account    *string `json:"account"`
		PostRef    *string `json:"post_ref"`
		Text       *string `json:"text"`
		Draft      *struct {
			DraftID    int64  `json:"draft_id"`
			Body       string `json:"body"`
			TargetKind string `json:"target_kind"`
			Status     string `json:"status"`
		} `json:"draft"`
		Attempts int `json:"attempts"`
	} `json:"readbacks"`
}

func (w *outboundWorld) claimReadbacks(tok string) readbackListing {
	w.t.Helper()
	rec := w.do("POST", "/plugin/v1/readbacks/claim", `{"limit":5}`, bearerTok(tok))
	var l readbackListing
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &l) != nil {
		w.t.Fatalf("read-back claim: %d %s; want 200 {readbacks}", rec.Code, rec.Body.String())
	}
	return l
}

func (w *outboundWorld) answerReadback(tok string, id int64, body string) (int, map[string]any) {
	rec := w.do("POST", "/plugin/v1/readbacks/"+strconv.FormatInt(id, 10)+"/answer", body, bearerTok(tok))
	var got map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	return rec.Code, got
}

// readbackItem is the payload of the officer's plugin.readback item for id
// (nil when there is none), and how many there are.
func (w *outboundWorld) readbackItem(id int64) (map[string]any, int) {
	w.t.Helper()
	var n int
	if err := w.f.pool.QueryRow(w.ctx, `SELECT count(*) FROM officer_items WHERE officer = $1 AND kind = $2 AND subject_key = $3`,
		builtinOfficerID, plugins.ReadbackItemKind, "readback:"+strconv.FormatInt(id, 10)).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	if n == 0 {
		return nil, 0
	}
	var raw []byte
	if err := w.f.pool.QueryRow(w.ctx, `SELECT payload FROM officer_items WHERE officer = $1 AND kind = $2 AND subject_key = $3`,
		builtinOfficerID, plugins.ReadbackItemKind, "readback:"+strconv.FormatInt(id, 10)).Scan(&raw); err != nil {
		w.t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		w.t.Fatal(err)
	}
	return p, n
}

func (w *outboundWorld) countDrafts() int {
	var n int
	if err := w.f.pool.QueryRow(w.ctx, `SELECT count(*) FROM plugin_reply_drafts WHERE plugin_id = $1`, w.plugin.ID).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// TestAReadbackRoundTripsToTheOfficersQueue: the officer files a read-back
// naming a post and the account it expects; its bound plugin collects it,
// answers found with the post's URL and the account it saw, and the answer is
// ONE plugin.readback item in the officer's queue (account_matches false: the
// session was on another account). A repeat answer is the same item; the
// claim then hands nothing out.
func TestAReadbackRoundTripsToTheOfficersQueue(t *testing.T) {
	w := newOutboundWorld(t, true)
	id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","post_ref":"2122495152350453825","account":"@ExampleMain"}`)
	if id == 0 {
		t.Fatalf("officer_post_readback: %s", out)
	}
	if p, n := w.readbackItem(id); n != 0 {
		t.Fatalf("an item before any answer: %v", p)
	}
	l := w.claimReadbacks(w.tok)
	if len(l.Readbacks) != 1 || l.Readbacks[0].ReadbackID != id || l.Readbacks[0].Venue != "x" ||
		l.Readbacks[0].PostRef == nil || *l.Readbacks[0].PostRef != "2122495152350453825" ||
		l.Readbacks[0].Account == nil || *l.Readbacks[0].Account != "ExampleMain" || l.Readbacks[0].Attempts != 1 {
		t.Fatalf("the plugin's claim: %+v; want read-back %d for post 2122495152350453825 on ExampleMain, attempt 1", l, id)
	}
	if again := w.claimReadbacks(w.tok); len(again.Readbacks) != 0 {
		t.Fatalf("a leased read-back handed out again: %+v", again)
	}
	code, got := w.answerReadback(w.tok, id, `{"status":"found","post_ref":"2122495152350453825","url":"https://x.example/ExampleMain/status/2122495152350453825","account_seen":"@ExampleOther","detail":"read back on the profile"}`)
	if code != http.StatusOK || got["status"] != "found" || got["item_id"] == nil {
		t.Fatalf("answer: %d %v; want 200 found with an item_id", code, got)
	}
	p, n := w.readbackItem(id)
	if n != 1 || p["status"] != "found" || p["post_ref"] != "2122495152350453825" || p["url"] != "https://x.example/ExampleMain/status/2122495152350453825" ||
		p["account_seen"] != "ExampleOther" || p["account_matches"] != false || p["answered_by"] != "plugin" ||
		p["readback_id"] != float64(id) {
		t.Fatalf("the officer's item: %d %v; want ONE found item naming the post, account_seen ExampleOther, account_matches false", n, p)
	}
	code2, got2 := w.answerReadback(w.tok, id, `{"status":"absent","detail":"changed my mind"}`)
	if code2 != http.StatusOK || got2["status"] != "found" || got2["item_id"] != got["item_id"] {
		t.Fatalf("a repeat answer: %d %v; want the stored found answer and the same item", code2, got2)
	}
	if _, n := w.readbackItem(id); n != 1 {
		t.Fatalf("%d items after a repeat answer; want 1", n)
	}
	if l := w.claimReadbacks(w.tok); len(l.Readbacks) != 0 {
		t.Fatalf("an answered read-back handed out: %+v", l)
	}
}

// TestAReadbackNamingADraftCarriesItsTextAndSendsNothing: draft_id hands the
// plugin the draft's exact text and target; answering it changes no draft,
// files none, and leaves the claim with nothing to post. A draft that is not
// the officer's on that plugin is refused.
func TestAReadbackNamingADraftCarriesItsTextAndSendsNothing(t *testing.T) {
	w := newOutboundWorld(t, true)
	did, out := w.postDraft(`{"plugin":"` + outboundPluginName + `","venue":"example.forum","target":{"kind":"post"},"body":"A plain post."}`)
	if did == 0 {
		t.Fatalf("file the draft: %s", out)
	}
	// Another officer's draft on the same plugin (a copy of the officer's own
	// written behind the store's back: one owner, one plugin, another officer).
	var other int64
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, status, expires_at,
			check_state, check_due_at, plugin_id, venue, target_kind, target_ref, media_refs, media, officer)
		SELECT owner_id, agent_id, agent_name, 'Another officer''s post.', status, expires_at,
			check_state, check_due_at, plugin_id, venue, target_kind, target_ref, media_refs, media, 'marketing:elsewhere'
		  FROM plugin_reply_drafts WHERE id = $1 RETURNING id`, did).Scan(&other); err != nil {
		t.Fatalf("another officer's draft: %v", err)
	}
	before := w.draft(did)
	drafts := w.countDrafts()
	for _, d := range []int64{did + 1000, other} {
		if id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"example.forum","draft_id":"` + strconv.FormatInt(d, 10) + `"}`); id != 0 ||
			!strings.Contains(out, "not one of your drafts") {
			t.Fatalf("draft %d, not the officer's: %s; want refused", d, out)
		}
	}
	if id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","draft_id":"` + strconv.FormatInt(did, 10) + `"}`); id != 0 ||
		!strings.Contains(out, "not on venue x") {
		t.Fatalf("a draft on another venue: %s; want refused", out)
	}
	id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"example.forum","draft_id":"` + strconv.FormatInt(did, 10) + `"}`)
	if id == 0 {
		t.Fatalf("officer_post_readback: %s", out)
	}
	l := w.claimReadbacks(w.tok)
	if len(l.Readbacks) != 1 || l.Readbacks[0].Draft == nil || l.Readbacks[0].Draft.DraftID != did ||
		l.Readbacks[0].Draft.Body != "A plain post." || l.Readbacks[0].Draft.TargetKind != "post" {
		t.Fatalf("the claim: %+v; want the draft's id, exact body and target kind", l)
	}
	if code, got := w.answerReadback(w.tok, id, `{"status":"absent","account_seen":"ExampleMain","detail":"not on the profile and not on the replies list"}`); code != http.StatusOK {
		t.Fatalf("answer: %d %v", code, got)
	}
	after := w.draft(did)
	if after.Status != before.Status || after.ClaimedAt != nil || after.ExternalRef != before.ExternalRef || w.countDrafts() != drafts {
		t.Fatalf("the draft after a read-back: %s claimed %v ref %q, %d drafts; want it untouched (%s), none filed",
			after.Status, after.ClaimedAt, after.ExternalRef, w.countDrafts(), before.Status)
	}
	if rec := w.claim(); rec.Code != http.StatusNoContent {
		t.Fatalf("the draft claim after a read-back: %d %s; want nothing to post", rec.Code, rec.Body.String())
	}
	if p, _ := w.readbackItem(id); p == nil || p["status"] != "absent" || p["request"].(map[string]any)["draft_id"] != float64(did) {
		t.Fatalf("the item: %v; want absent, naming draft %d", p, did)
	}
}

// TestReadbacksAreTheOwnersOfficerAndPluginOnly (security guard): without the
// outbound_drafts grant the tool is not listed and refuses; the officer cannot
// name another owner's plugin, nor one of its owner's that is not bound to it;
// another owner's plugin collects none of its read-backs and cannot answer
// one (404), and nothing it sends reaches the officer.
func TestReadbacksAreTheOwnersOfficerAndPluginOnly(t *testing.T) {
	w := newOutboundWorld(t, false)
	listed := func() bool {
		for _, d := range w.srv.MCPToolDefsFor(w.ctx, w.agent) {
			if d.Name == officers.ToolPostReadback {
				return true
			}
		}
		return false
	}
	args := `{"plugin":"` + outboundPluginName + `","venue":"x","text":"Hello there."}`
	if listed() {
		t.Fatal("officer_post_readback is listed for an officer whose type does not grant outbound_drafts")
	}
	if id, out := w.postReadback(args); id != 0 || !strings.Contains(out, "does not grant outbound_drafts") {
		t.Fatalf("without the grant: %s; want refused naming the grant", out)
	}
	if err := w.store.PutType(w.ctx, 1, builtin.Type{Key: "marketing", Name: "Example", Charter: "neutral fixture charter",
		Policy: json.RawMessage(`{"capabilities":["outbound_drafts"]}`)}); err != nil {
		t.Fatal(err)
	}
	if !listed() {
		t.Fatal("officer_post_readback is not listed once the type grants outbound_drafts")
	}
	if id, out := w.postReadback(`{"plugin":"example-other","venue":"x","text":"Hello there."}`); id != 0 || !strings.Contains(out, "not a live plugin of your owner's") {
		t.Fatalf("another owner's plugin: %s; want refused", out)
	}
	sess1 := authz.WithPrincipal(w.ctx, authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
	unboundTok, _, err := w.ps.CreatePlugin(sess1, plugins.NewPlugin{Name: "example-mint", Label: "Unbound", DataScope: "example",
		Capabilities: []plugins.Capability{plugins.CapMessages}})
	if err != nil {
		t.Fatal(err)
	}
	if id, out := w.postReadback(`{"plugin":"example-mint","venue":"x","text":"Hello there."}`); id != 0 || !strings.Contains(out, "not a live plugin of your owner's bound to") {
		t.Fatalf("an unbound plugin of the owner's: %s; want refused", out)
	}
	// Bound, but to ANOTHER officer (set behind the store's back: the door
	// that binds checks the officer is defined).
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugins SET deliver_to = 'officer:marketing:elsewhere' WHERE name = 'example-mint' AND owner_id = 1`)
	if id, out := w.postReadback(`{"plugin":"example-mint","venue":"x","text":"Hello there."}`); id != 0 || !strings.Contains(out, "not a live plugin of your owner's bound to") {
		t.Fatalf("a plugin of the owner's bound to another officer: %s; want refused", out)
	}
	id, out := w.postReadback(args)
	if id == 0 {
		t.Fatalf("control, the bound plugin: %s", out)
	}
	for name, tok := range map[string]string{"another owner's plugin": w.outTok, "the owner's plugin bound elsewhere": unboundTok} {
		if l := w.claimReadbacks(tok); len(l.Readbacks) != 0 {
			t.Fatalf("%s collected %+v; want none", name, l)
		}
		if code, got := w.answerReadback(tok, id, `{"status":"found","post_ref":"1","detail":"x"}`); code != http.StatusNotFound {
			t.Fatalf("%s answering: %d %v; want 404", name, code, got)
		}
	}
	if p, n := w.readbackItem(id); n != 0 {
		t.Fatalf("an outsider's answer reached the officer: %v", p)
	}
	if l := w.claimReadbacks(w.tok); len(l.Readbacks) != 1 || l.Readbacks[0].ReadbackID != id {
		t.Fatalf("control, the bound plugin's claim: %+v", l)
	}
	if code, got := w.answerReadback(w.tok, id, `{"status":"absent","post_ref":"1","detail":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("absent naming a post: %d %v; want 400", code, got)
	}
	if code, got := w.answerReadback(w.tok, id, `{"status":"posted","detail":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("a status that is not a read-back's: %d %v; want 400", code, got)
	}
}

// TestAReadbackThePluginNeverAnswersIsAnsweredUnknown: handed out
// MaxReadbackAttempts times with its lease lapsed, muster answers it unknown
// itself, so the officer always hears back.
func TestAReadbackThePluginNeverAnswersIsAnsweredUnknown(t *testing.T) {
	w := newOutboundWorld(t, true)
	id, out := w.postReadback(`{"plugin":"` + outboundPluginName + `","venue":"x","post_ref":"2122495152350453825"}`)
	if id == 0 {
		t.Fatalf("officer_post_readback: %s", out)
	}
	dsn := dbtest.DSN(t)
	for i := 1; i <= plugins.MaxReadbackAttempts; i++ {
		l := w.claimReadbacks(w.tok)
		if len(l.Readbacks) != 1 || l.Readbacks[0].Attempts != i {
			t.Fatalf("hand-out %d: %+v", i, l)
		}
		if p, n := w.readbackItem(id); n != 0 {
			t.Fatalf("an item after %d hand-outs: %v", i, p)
		}
		dbtest.OwnerExec(t, dsn, `UPDATE plugin_readbacks SET lease_until = now() - interval '1 second' WHERE id = `+strconv.FormatInt(id, 10))
	}
	if l := w.claimReadbacks(w.tok); len(l.Readbacks) != 0 {
		t.Fatalf("a read-back past its attempts handed out again: %+v", l)
	}
	p, n := w.readbackItem(id)
	if n != 1 || p["status"] != "unknown" || p["answered_by"] != "muster" || !strings.Contains(p["detail"].(string), "no answer from the plugin") {
		t.Fatalf("the officer's item: %d %v; want ONE unknown answered by muster", n, p)
	}
	if code, got := w.answerReadback(w.tok, id, `{"status":"found","post_ref":"2122495152350453825","detail":"late"}`); code != http.StatusOK || got["status"] != "unknown" {
		t.Fatalf("a late answer: %d %v; want the stored unknown", code, got)
	}
}
