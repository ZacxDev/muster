package api

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// THE ASK CONTRACT ON EACH OF ITS THREE PATHS (officer_ask_contract.go), end
// to end through the officer's own tools: refused in refuse mode with the
// structured code, filed with its problems recorded and shown in warn mode,
// and stored as a contract ask when it meets the contract.
// ---------------------------------------------------------------------------

// contractArgs is a decision ask's contract arguments (no why_now: the
// field the refusal cases leave out), as a JSON fragment.
const contractArgsNoWhy = `"kind":"decision","decision":"Retry the refused recap tonight?",` +
	`"options":[{"label":"Retry","effect":"I file it again at eight."},{"label":"Drop it","effect":"Nothing goes out today."}],` +
	`"recommend":"Retry","recommend_why":"The refusal was a timeout.","on_expiry":"Drop it","if_no_answer":"A late recap reads stale."`

const contractArgs = contractArgsNoWhy + `,"why_now":"Today's slot closes at nine."`

// setAskContractMode puts the world's officer in mode.
func setAskContractMode(t *testing.T, w *outboundWorld, mode string) {
	t.Helper()
	if _, err := w.store.SetAskContractPolicy(w.ctx, 1, builtinOfficerID, &mode, nil); err != nil {
		t.Fatal(err)
	}
}

// refusedForWhyNow asserts out is the contract's refusal of a missing why_now.
func refusedForWhyNow(t *testing.T, path, out string) {
	t.Helper()
	var r struct {
		Error  string   `json:"error"`
		Code   string   `json:"code"`
		Codes  []string `json:"codes"`
		Fields []string `json:"fields"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.Code != "ask_contract_refused" || !reflect.DeepEqual(r.Codes, []string{"ask_missing_fields"}) ||
		!reflect.DeepEqual(r.Fields, []string{"why_now"}) || !strings.HasPrefix(r.Error, "ask refused (ask_missing_fields)") {
		t.Fatalf("%s: %s; want the contract's refusal of a missing why_now", path, out)
	}
}

// TestEachAskPathIsRefusedWithoutWhyNow: in refuse mode, officer_ask_person,
// an escalating officer_complete and attention_ask each refuse an ask with no
// why_now with ask_missing_fields, and nothing is filed.
func TestEachAskPathIsRefusedWithoutWhyNow(t *testing.T) {
	w := newOutboundWorld(t, true)
	setAskContractMode(t, w, officers.AskContractRefuse)
	item := escalationClaim(t, w, "contract-refuse")
	refusedForWhyNow(t, "officer_ask_person", w.call("officer_ask_person", `{"item_id":"`+item+`","to":"owner",`+contractArgsNoWhy+`}`))
	refusedForWhyNow(t, "officer_complete", w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"s",`+contractArgsNoWhy+`}`))
	// attention_ask takes no decision: an opinion missing its why_now
	refusedForWhyNow(t, "attention_ask", w.call("attention_ask", `{"question":"Worth a reply?","kind":"opinion","decision":"Is this clip worth a reply?",`+
		`"used_for":"Whether I draft a reply.","if_no_answer":"I leave it."}`))
	w.srv.SweepOfficerAttention(context.Background())
	if asks := officerAsks(t, w.srv); len(asks) != 0 {
		t.Fatalf("%d asks filed after the refusals, want none", len(asks))
	}
}

// TestAWarnModeAskIsFiledWithItsProblems: in warn mode (the default) an
// officer_ask_person sent the old way is filed as before, its problems
// returned to the officer under ask_contract (no kind: the missing fields only, the
// kind's own rules need a kind); one that meets the contract is stored
// as a contract ask headed by its decision line.
func TestAWarnModeAskIsFiledWithItsProblems(t *testing.T) {
	w := newOutboundWorld(t, true)
	item := escalationClaim(t, w, "contract-warn")
	out := w.call("officer_ask_person", `{"item_id":"`+item+`","to":"owner","question":"Retry the recap?","options":["Retry","Drop it"]}`)
	var res struct {
		AskContract struct {
			Codes       []string `json:"codes"`
			RefusedFrom string   `json:"refused_from"`
		} `json:"ask_contract"`
	}
	if isToolErr(out) || json.Unmarshal([]byte(out), &res) != nil || !reflect.DeepEqual(res.AskContract.Codes, []string{"ask_missing_fields"}) ||
		res.AskContract.RefusedFrom == "" {
		t.Fatalf("warn-mode ask: %s", out)
	}
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 || asks[0].Contract != nil || asks[0].Question != "Retry the recap?" {
		t.Fatalf("the warn-mode ask as filed: %+v", asks)
	}
	// on another item, an ask that meets the contract
	item2 := escalationClaim(t, w, "contract-ok")
	if out := w.call("officer_ask_person", `{"item_id":"`+item2+`","to":"owner",`+contractArgs+`}`); isToolErr(out) || strings.Contains(out, `"ask_contract"`) {
		t.Fatalf("a contract ask: %s", out)
	}
	var got *struct{ head, kind, rec string }
	for _, a := range officerAsks(t, w.srv) {
		if a.Contract != nil {
			got = &struct{ head, kind, rec string }{a.Headline, a.Contract.Kind, a.Contract.Recommend}
			if a.Why == nil || a.Why.Text != "Today's slot closes at nine." || a.Contract.EffectOf(a.Options, "Drop it") != "Nothing goes out today." ||
				// its snapshot: the officer's first contract ask starts its 14
				// days now, so a day's deadline does not reach them
				a.Contract.OnExpiry != "Drop it" || a.Contract.DefaultNever || a.Contract.DefaultApplies || !a.Contract.DefaultFrom.After(a.CreatedAt) {
				t.Fatalf("the contract ask's why or effects: %+v %+v", a.Why, a.Contract)
			}
		}
	}
	if got == nil || got.head != "Retry the refused recap tonight?" || got.kind != "decision" || got.rec != "Retry" {
		t.Fatalf("the contract ask as stored: %+v", got)
	}
}

// TestAHostOfficerPastItsWarnWindowStillFilesAPlainAttentionAsk: a host
// officer's mirrored session asks with attention_ask, whose schema offers no
// contract: even with its officer in refuse mode, a plain ask is filed, with
// its problems returned and the officer told to put decisions through its
// officer tools — never refused.
func TestAHostOfficerPastItsWarnWindowStillFilesAPlainAttentionAsk(t *testing.T) {
	w := newHostOutboundWorld(t, true)
	setAskContractMode(t, w, officers.AskContractRefuse)
	out := w.call("attention_ask", `{"question":"Which slot works for the recap?","headline":"Which slot for the recap?"}`)
	var res struct {
		ID          int64 `json:"id"`
		AskContract struct {
			Codes []string `json:"codes"`
			Note  string   `json:"note"`
		} `json:"ask_contract"`
	}
	if isToolErr(out) || json.Unmarshal([]byte(out), &res) != nil || res.ID == 0 || len(res.AskContract.Codes) == 0 ||
		!strings.Contains(res.AskContract.Note, "never refused") {
		t.Fatalf("a host officer's plain attention_ask in refuse mode: %s", out)
	}
}
