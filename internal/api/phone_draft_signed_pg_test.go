package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
)

// A draft_media PHONE OVER THE WIRE (push.CapDraftMedia): what its
// registration stores, and the signed answer carrying the hashes it drew —
// the challenge, the step-up key's signature over shownAnswerText, the spend
// and the card's check — over the real stores and the browser listener.

// pushCaps is the stored capabilities of owner's push rows, read raw.
func pushCaps(t *testing.T, r *deviceRig) []string {
	t.Helper()
	var caps []string
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT capabilities FROM push_subscriptions WHERE owner_id = $1`, r.uid).Scan(&caps); err != nil {
		t.Fatal(err)
	}
	return caps
}

// TestAPhoneRegistersWhatItCanShow: PUT /api/device/push stores the known
// capabilities the app sent and drops the rest; a registration without the
// field (an older app, or one downgraded) clears them; a list longer than
// push.MaxCapabilities is refused.
func TestAPhoneRegistersWhatItCanShow(t *testing.T) {
	r := newDeviceRig(t)
	at, rt := r.login()
	tok, _ := r.pair(at, rt, "phone that shows drafts")
	reg := func(extra string) string {
		return `{"endpoint":"https://` + devNtfyHost + `/upCaps1?up=1","p256dh":"BPk","auth":"au"` + extra + `}`
	}
	if w := r.call(r.edge, "PUT", devicePushPath, tok, reg(`,"capabilities":["draft_media","teleport"]`)); w.Code != http.StatusOK {
		t.Fatalf("register with capabilities: %d %s", w.Code, w.Body.String())
	}
	if got := pushCaps(t, r); !slices.Equal(got, []string{"draft_media"}) {
		t.Fatalf("stored capabilities %v; want [draft_media] (the unknown name dropped)", got)
	}
	// THE SEAM: the stored row, read back through the store the sends read,
	// is what decides a draft's card (ownerPhoneView).
	if v := r.s.ownerPhoneView(r.uid); v != draftMediaPhone {
		t.Fatalf("the owner's view after a draft_media registration: %+v; want %+v", v, draftMediaPhone)
	}
	if w := r.call(r.edge, "PUT", devicePushPath, tok, reg("")); w.Code != http.StatusOK {
		t.Fatalf("register without capabilities: %d %s", w.Code, w.Body.String())
	}
	if got := pushCaps(t, r); len(got) != 0 {
		t.Fatalf("after a registration that advertises nothing the row still says %v; want none", got)
	}
	if v := r.s.ownerPhoneView(r.uid); v != basicPhone {
		t.Fatalf("the owner's view after a registration that advertises nothing: %+v; want %+v", v, basicPhone)
	}
	many, _ := json.Marshal(make([]string, 17))
	if w := r.call(r.edge, "PUT", devicePushPath, tok, reg(`,"capabilities":`+string(many))); w.Code != http.StatusBadRequest {
		t.Fatalf("17 capability names: %d %s; want 400", w.Code, w.Body.String())
	}
}

// actShown POSTs a signed answer whose body carries shown; status and code.
func (a *actionRig) actShown(t *testing.T, id int64, nonce, sig, answer string, shown *ShownDraft) (int, string, string) {
	t.Helper()
	body := map[string]any{"nonce": nonce, "signature": sig, "answer": answer}
	if shown != nil {
		body["shown"] = shown
	}
	b, _ := json.Marshal(body)
	w := a.call(a.edge, "POST", deviceActionsPrefix+"/attention/asks/"+strconv.FormatInt(id, 10)+"/answer", a.tok, string(b))
	var out struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out.Code, out.Error
}

// TestASignedApproveCarriesTheHashesThePhoneDrew: a Shown draft card's
// Approve is refused — and the card stays open — when the phone signs the
// answer alone (an older app), signs the answer alone but sends hashes,
// signs other hashes than the card's, or sends hashes to an ask that is not
// a draft's card; signed over the card's own hashes it passes the card's
// check and the answer is recorded (the fixture's draft does not exist, so
// the decision itself is then refused by the draft's own path).
func TestASignedApproveCarriesTheHashesThePhoneDrew(t *testing.T) {
	// The draft's own store, so the decision after the card's check is the
	// draft path's (its refusal of a draft that does not exist), not a nil one.
	a := newActionRig(t, func(ext *Extensions, pool *pgxpool.Pool) { ext.Plugins = plugins.NewPG(pool) })
	body, img := strings.Repeat("a", 64), strings.Repeat("b", 64)
	card, err := a.attn.Create(asUser(a.uid), attention.New{Asker: attention.Asker{System: true, Label: phoneCardLabel},
		Question: "Officer drafted this. Send it?\n\nA fixture post.", Options: []string{PhoneApprove, PhoneReject},
		PhoneDecision: &attention.PhoneDecision{Kind: phoneDecideDraft, Subject: "987654321", Officer: "marketing:example",
			Verbs: []string{verbApprove, verbReject}, BodySHA256: body, MediaSHA256: []string{img}, Shown: true}})
	if err != nil {
		t.Fatal(err)
	}
	drew := ShownDraft{BodySHA256: body, MediaSHA256: []string{img}}
	other := ShownDraft{BodySHA256: body, MediaSHA256: []string{strings.Repeat("c", 64)}}
	open := func(what string) {
		t.Helper()
		if got := a.status(t, a.uid, card.ID); got.Status != attention.Open {
			t.Fatalf("%s: the card is %s; want open", what, got.Status)
		}
	}

	plain := PhoneApprove
	nonce, msg := a.challenge(t, a.tok, actionAskAnswer, card.ID, &plain)
	if c, code, why := a.actShown(t, card.ID, nonce, sign(t, a.key, msg), PhoneApprove, nil); c != http.StatusBadRequest || code != actionCodeInvalidAnswer || !strings.Contains(why, PhoneDraftShownNeeded) {
		t.Fatalf("an Approve signed alone (an older app): %d %s %q; want 400 invalid_answer %q", c, code, why, PhoneDraftShownNeeded)
	}
	open("an Approve signed alone")

	nonce, msg = a.challenge(t, a.tok, actionAskAnswer, card.ID, &plain)
	if c, _, _ := a.actShown(t, card.ID, nonce, sign(t, a.key, msg), PhoneApprove, &drew); c != http.StatusUnauthorized {
		t.Fatalf("hashes sent with an answer signed alone: %d; want 401 (the signature does not cover them)", c)
	}
	open("hashes the signature did not cover")

	otherText := shownAnswerText(PhoneApprove, other)
	nonce, msg = a.challenge(t, a.tok, actionAskAnswer, card.ID, &otherText)
	if c, code, why := a.actShown(t, card.ID, nonce, sign(t, a.key, msg), PhoneApprove, &other); c != http.StatusBadRequest || code != actionCodeInvalidAnswer || !strings.Contains(why, PhoneDraftShownOther) {
		t.Fatalf("an Approve signed over another image: %d %s %q; want 400 invalid_answer %q", c, code, why, PhoneDraftShownOther)
	}
	open("an Approve of another image")

	plainAsk := a.askFor(t, a.uid, "Not a draft's card?")
	onPlain := shownAnswerText("yes", drew)
	nonce, msg = a.challenge(t, a.tok, actionAskAnswer, plainAsk, &onPlain)
	if c, code, _ := a.actShown(t, plainAsk, nonce, sign(t, a.key, msg), "yes", &drew); c != http.StatusBadRequest || code != actionCodeInvalidAnswer {
		t.Fatalf("hashes sent to a plain ask: %d %s; want 400 invalid_answer", c, code)
	}
	if got := a.status(t, a.uid, plainAsk); got.Status != attention.Open {
		t.Fatalf("the plain ask after hashes were sent to it: %s; want open", got.Status)
	}

	drewText := shownAnswerText(PhoneApprove, drew)
	nonce, msg = a.challenge(t, a.tok, actionAskAnswer, card.ID, &drewText)
	c, code, why := a.actShown(t, card.ID, nonce, sign(t, a.key, msg), PhoneApprove, &drew)
	if c != http.StatusConflict || code != actionCodeNotOpen || !strings.Contains(why, "No such draft") {
		t.Fatalf("an Approve signed over the card's own hashes: %d %s %q; want it past the card's check, the fixture draft refused (409, No such draft)", c, code, why)
	}
	if got := a.status(t, a.uid, card.ID); got.Status != attention.Answered || got.Answer != PhoneApprove {
		t.Fatalf("the card after the Approve of what the phone drew: %s %q; want answered Approve", got.Status, got.Answer)
	}
}
