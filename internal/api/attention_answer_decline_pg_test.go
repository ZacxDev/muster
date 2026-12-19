package api

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
)

// DECLINING A "START THIS AGENT?" CARD OVER MCP (startCardDecline,
// attention.Store.DeclineCardFromSession, closeAnswerStepUps), over a real
// Postgres and the REAL mirror door (handleMirrorMCP, so the step-up gate runs).
//
// The calling session is the owner's own window on host-bravo (apSession), a
// machine that starts agents for the chief — the gate covers it — unless a
// case turns that off (setSpawnable(false)).
//
// ⚠ THESE TESTS NAME ONLY IDENTIFIERS THAT EXIST BEFORE THE FEATURE (the tool
// name, the card's labels, the fixture, the gate), and read outcomes with SQL,
// so the file compiles against the pre-feature tree and each regression test is
// red there for a BEHAVIOURAL reason.

// startCard files a chief's approval card for key in a turn the owner did not
// type, and returns it.
func (f *hostFixture) startCard(t *testing.T, key string) attention.Ask {
	t.Helper()
	f.untypedTurn(t)
	text := f.callRaw(f.chief, agentDispatchTool, apCall("host/host-bravo/claude", apRealRepo, key))
	if !strings.Contains(text, `"blanks":["approve"]`) {
		t.Fatalf("not an approval card: %s", text)
	}
	card := f.newestCard(t)
	if strings.Join(card.Options, "|") != approveLabel+"|"+changeRepoLabel+"|"+declineLabel {
		t.Fatalf("the approval card's options: %q", card.Options)
	}
	return card
}

// mcpAnswer is attention_answer {id, answer} through the mirror door from the
// owner's window on host-bravo: the tool's text.
func (f *hostFixture) mcpAnswer(t *testing.T, id int64, answer string) string {
	t.Helper()
	return notifyToolText(t, f.mirrorDoor(t, f.owner, "host-bravo", apSession,
		mcpToolCall(attentionAnswerTool, map[string]any{"id": id, "answer": answer})))
}

// openStepUps is how many step-up confirmation cards of the owner are open.
func (f *hostFixture) openStepUps(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks
		WHERE owner_id = $1 AND system_asker AND asker_label = 'step-up' AND status = 'open'`, f.owner).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// askRow is ask id's status, answer and door, read straight from the row.
func (f *hostFixture) askRow(t *testing.T, id int64) (status, answer, via, host, sess string) {
	t.Helper()
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT status, coalesce(answer, ''), coalesce(answered_via, ''),
		coalesce(answered_via_host, ''), coalesce(answered_via_session, '') FROM attention_asks WHERE id = $1`, id).
		Scan(&status, &answer, &via, &host, &sess); err != nil {
		t.Fatal(err)
	}
	return
}

// ownerCardRefusalFor is attention_answer's refusal of an open owner card,
// written out (never built from the function under test).
func ownerCardRefusalFor(id int64) string {
	return "ask " + strconv.FormatInt(id, 10) + " is a card only your owner answers themselves, on muster's Attention view or on their phone: " +
		"attention_answer cannot answer it, so nothing was recorded and it stays open. Tell your owner it is waiting for them there; do not call this again for it"
}

// TestDecliningAStartCardOverMCPSettlesItWithNoStepUp: the card's own refusal
// option, given through attention_answer, settles the card at once — answered,
// "Don't start", recorded as mcp from host-bravo and the calling session — with
// NO confirmation card, on a machine the step-up covers and on one it does
// not; and the chief's completing call is then refused as declined and starts
// nothing (completeHeld reads a decline from any door). RED at the base: the
// covered machine was refused as an owner card (and live, a card already
// settled filed a confirmation card); the uncovered one was refused by the
// store (ErrNotOwnerDoor).
func TestDecliningAStartCardOverMCPSettlesItWithNoStepUp(t *testing.T) {
	for _, covered := range []bool{true, false} {
		t.Run("covered="+strconv.FormatBool(covered), func(t *testing.T) {
			f := newApprovalFixture(t)
			card := f.startCard(t, "decline-1")
			// The card is filed on a machine that starts agents; the case then
			// sets whether the calling machine is still one (the gate covers it).
			f.setSpawnable(covered)
			out := f.mcpAnswer(t, card.ID, declineLabel)
			if !strings.Contains(out, `"status":"answered"`) || !strings.Contains(out, `"answered_via":"mcp"`) ||
				!strings.Contains(out, `"answered_from":"host-bravo/`+apSession+`"`) {
				t.Fatalf("attention_answer %q: %s", declineLabel, out)
			}
			if st, ans, via, host, sess := f.askRow(t, card.ID); st != "answered" || ans != "Don't start" || via != "mcp" ||
				host != "host-bravo" || sess != apSession {
				t.Fatalf("the card's row: (%s, %q, %s, %s, %s); want answered \"Don't start\" via mcp from host-bravo/%s", st, ans, via, host, sess, apSession)
			}
			if n := f.openStepUps(t); n != 0 {
				t.Fatalf("%d confirmation card(s) filed for a decline; want none", n)
			}
			// The host can start agents again, so only the decline can refuse
			// the completing call.
			f.setSpawnable(true)
			f.untypedTurn(t)
			if got := errorText(t, f.callRaw(f.chief, agentDispatchTool, apCall("host/host-bravo/claude", apRealRepo, "decline-1"))); got != agentDispatchHeldDeclined {
				t.Fatalf("the completing call after the decline: %q", got)
			}
			if f.allReservations(t) != 0 || len(f.m.spawnCalls()) != 0 {
				t.Fatal("a declined card started")
			}
		})
	}
}

// TestApprovingAStartCardOverMCPIsUnchanged — an INVARIANT GUARD (the bug never
// changed this; it pins that the decline's carve-out did not widen): "Approve
// and start" through attention_answer on an OPEN card is refused as an owner
// card with no confirmation card, the card left open; on a card already
// SETTLED it files a confirmation card (awaiting_owner_confirmation), exactly
// as before. Green at the base by design; mutation-tested instead.
func TestApprovingAStartCardOverMCPIsUnchanged(t *testing.T) {
	f := newApprovalFixture(t)
	card := f.startCard(t, "approve-1")
	if out := errorText(t, f.mcpAnswer(t, card.ID, approveLabel)); out != ownerCardRefusalFor(card.ID) {
		t.Fatalf("approve on an open card:\n got %s\nwant %s", out, ownerCardRefusalFor(card.ID))
	}
	if st, _, _, _, _ := f.askRow(t, card.ID); st != "open" || f.openStepUps(t) != 0 {
		t.Fatalf("approve on an open card: the card is %s, %d confirmation card(s)", st, f.openStepUps(t))
	}
	f.tap(t, card.ID, declineLabel, authz.ViaSession)
	out := f.mcpAnswer(t, card.ID, approveLabel)
	if !strings.Contains(out, `"status":"awaiting_owner_confirmation"`) || f.openStepUps(t) != 1 {
		t.Fatalf("approve on a settled card: %s (%d confirmation cards); want awaiting_owner_confirmation and one card", out, f.openStepUps(t))
	}
}

// TestFreeTextToAStartCardOverMCPIsUnchanged — an INVARIANT GUARD: an answer
// that is not the card's refusal — free text, even text that says "don't
// start", and the card's other option "Change repo" — is refused as an owner
// card on a covered machine with no confirmation card, the card left open, as
// before. Green at the base by design; mutation-tested instead.
func TestFreeTextToAStartCardOverMCPIsUnchanged(t *testing.T) {
	f := newApprovalFixture(t)
	card := f.startCard(t, "free-1")
	for _, answer := range []string{"please don't start it until Monday", "don't start", changeRepoLabel} {
		if out := errorText(t, f.mcpAnswer(t, card.ID, answer)); out != ownerCardRefusalFor(card.ID) {
			t.Errorf("%q:\n got %s\nwant %s", answer, out, ownerCardRefusalFor(card.ID))
		}
	}
	if st, _, _, _, _ := f.askRow(t, card.ID); st != "open" || f.openStepUps(t) != 0 {
		t.Fatalf("the card is %s with %d confirmation card(s); want open with none", st, f.openStepUps(t))
	}
}

// TestDecliningASettledStartCardIsRefused: a decline of a card the owner
// already answered (approved in the browser) is refused as no longer open, files
// NO confirmation card, and leaves the owner's answer as it was. RED at the
// base: the gate filed a confirmation card for it (the production symptom:
// "awaiting_owner_confirmation" for a card answered the day before).
func TestDecliningASettledStartCardIsRefused(t *testing.T) {
	f := newApprovalFixture(t)
	card := f.startCard(t, "settled-1")
	f.tap(t, card.ID, approveLabel, authz.ViaSession)
	want := "ask " + strconv.FormatInt(card.ID, 10) + " is no longer open (it is answered)"
	if raw := f.mcpAnswer(t, card.ID, declineLabel); errorText(t, raw) != want {
		t.Fatalf("decline of a settled card:\n got %s\nwant the refusal %s", raw, want)
	}
	if n := f.openStepUps(t); n != 0 {
		t.Fatalf("%d confirmation card(s) filed for a settled card; want none", n)
	}
	if st, ans, via, _, _ := f.askRow(t, card.ID); st != "answered" || ans != approveLabel || via != "browser" {
		t.Fatalf("the card's row: (%s, %q, %s); want the owner's browser approval kept", st, ans, via)
	}
}

// TestASettledStartCardClosesItsPendingConfirmationCard: a confirmation card
// that would answer the start card through attention_answer (filed through the
// gate by a call whose window muster could not place, so its owner-card
// precheck does not apply) is WITHDRAWN when the start card is settled — by
// the owner's browser, or by another session's MCP decline — and its decision
// dropped. The CONTROL: a confirmation card that would answer a DIFFERENT,
// still-open ask stays open. RED at the base: nothing closed it.
func TestASettledStartCardClosesItsPendingConfirmationCard(t *testing.T) {
	for _, door := range []string{"browser", "mcp"} {
		t.Run(door, func(t *testing.T) {
			f := newApprovalFixture(t)
			card := f.startCard(t, "close-1")
			other, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: callerOfAgent(f.chief).asker,
				Question: "Ship the ledger export tonight?", Options: []string{"tonight", "Monday"}})
			if err != nil {
				t.Fatal(err)
			}
			// A window muster cannot place: ownersOwnSession answers "unknown",
			// so the gate files a card for any answer.
			ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
			c := toolCaller{asker: attention.Asker{MirrorHost: "host-bravo", MirrorSession: apOtherSess, Label: "side:9"}, mirrorWindow: "@99"}
			file := func(id int64, answer string) int64 {
				out, ok := f.srv.hostStepUpGate(ctx, "host-bravo", c, attentionAnswerTool,
					`{"id":`+strconv.FormatInt(id, 10)+`,"answer":"`+answer+`"}`)
				if !ok {
					t.Fatalf("not gated: %s", out)
				}
				return stepUpCardOf(t, out)
			}
			pending := file(card.ID, declineLabel)
			control := file(other.ID, "tonight")
			// A second CONTROL: another owner's pending decision naming the same
			// ask id (asks are per owner) is not this ask's.
			const foreign = int64(1 << 40)
			f.srv.hostDecisions.put(foreign, hostDecision{owner: f.owner + 1000, host: "host-bravo", tool: attentionAnswerTool,
				args: `{"id":` + strconv.FormatInt(card.ID, 10) + `,"answer":"` + declineLabel + `"}`})
			t.Cleanup(func() { f.srv.hostDecisions.take(foreign) })
			if n := f.openStepUps(t); n != 2 {
				t.Fatalf("CONTROL: %d confirmation cards open; want 2", n)
			}
			switch door {
			case "browser":
				f.tap(t, card.ID, declineLabel, authz.ViaSession)
			case "mcp":
				if out := f.mcpAnswer(t, card.ID, declineLabel); !strings.Contains(out, `"status":"answered"`) {
					t.Fatalf("the MCP decline: %s", out)
				}
			}
			if st, _, _, _, _ := f.askRow(t, pending); st != "cancelled" {
				t.Fatalf("the confirmation card for the settled start card is %s; want cancelled", st)
			}
			if _, ok := f.srv.hostDecisions.peek(pending); ok {
				t.Fatal("its decision is still pending")
			}
			if st, _, _, _, _ := f.askRow(t, control); st != "open" {
				t.Fatalf("CONTROL: the confirmation card for another open ask is %s; want open", st)
			}
			if _, ok := f.srv.hostDecisions.peek(control); !ok {
				t.Fatal("CONTROL: the other card's decision was dropped")
			}
			if _, ok := f.srv.hostDecisions.peek(foreign); !ok {
				t.Fatal("CONTROL: another owner's pending decision was dropped")
			}
		})
	}
}

// TestADeclineNamingTheTaskGoesThroughTheGate: the carve-out is for a call
// that names the start card by id only. A decline naming it by task_id — the
// task's one open ask, which the tool resolves AGAIN when it runs and may then
// be another ask — takes the gate's ordinary path: on a covered machine an open
// owner card is refused at once, nothing is recorded, and no confirmation card
// is filed. (A start card carries no task today; the link is made by hand, as
// the case the audit named.) The CONTROL: the same decline naming the card by
// id is recorded. RED before the fix: the task_id call was let through and
// recorded with no confirmation.
func TestADeclineNamingTheTaskGoesThroughTheGate(t *testing.T) {
	f := newApprovalFixture(t)
	card := f.startCard(t, "task-1")
	n, err := f.srv.ext.Notes.Create(f.asOwner, notes.Note{Title: "Reconcile the ledger totals", Body: "The totals row is off.", Status: "open"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET task_id = $2 WHERE id = $1`, card.ID, n.ID); err != nil {
		t.Fatal(err)
	}
	raw := notifyToolText(t, f.mirrorDoor(t, f.owner, "host-bravo", apSession,
		mcpToolCall(attentionAnswerTool, map[string]any{"task_id": n.ID, "answer": declineLabel})))
	if got := errorText(t, raw); got != ownerCardRefusalFor(card.ID) {
		t.Fatalf("a decline naming the task:\n got %s\nwant the owner-card refusal %s", raw, ownerCardRefusalFor(card.ID))
	}
	if st, _, _, _, _ := f.askRow(t, card.ID); st != "open" || f.openStepUps(t) != 0 {
		t.Fatalf("a decline naming the task: the card is %s with %d confirmation card(s); want open with none", st, f.openStepUps(t))
	}
	if out := f.mcpAnswer(t, card.ID, declineLabel); !strings.Contains(out, `"status":"answered"`) {
		t.Fatalf("CONTROL: the same decline naming the card by id: %s", out)
	}
}
