package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// EXPIRING GRANTS (migration 0229) through the real doors: the Connectors
// tab's Approve with its expiry choice, a mirrored session's
// connector_request_decide with ttl_seconds, an agent's connector_request with
// ttl_seconds, and connector_status after the expiry. The proxy's own refusal
// is tested in internal/connectors (grant_expiry_test.go).

// expiresIn is how long grant id has left by the database's clock (false when
// it has no expiry).
func (f *decideFixture) expiresIn(t *testing.T, id int64) (time.Duration, bool) {
	t.Helper()
	var secs *float64
	if err := f.pool.QueryRow(authz.System(context.Background()),
		`SELECT extract(epoch FROM expires_at - now())::float8 FROM connector_grants WHERE id = $1`, id).Scan(&secs); err != nil {
		t.Fatalf("read grant %d: %v", id, err)
	}
	if secs == nil {
		return 0, false
	}
	return time.Duration(*secs * float64(time.Second)), true
}

// approveTTLOn approves request id for ttlSeconds through door ("tab" or "mcp").
func (f *decideFixture) approveTTLOn(t *testing.T, door string, id, ttlSeconds int64) string {
	t.Helper()
	if door == "mcp" {
		text, isErr := f.mirrorTool(t, f.ws, focusSID, "connector_request_decide",
			map[string]any{"id": id, "decision": "approve", "ttl_seconds": ttlSeconds})
		if isErr {
			t.Fatalf("connector_request_decide approve %d for %ds: %s", id, ttlSeconds, text)
		}
		return text
	}
	body, hdr := form(url.Values{"ttl": {strconv.FormatInt(ttlSeconds, 10)}})
	w := f.call(t, http.MethodPost, "/ui/connector-requests/"+strconv.FormatInt(id, 10)+"/approve", body, merge(f.operator(), hdr))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="connectors-notice"`) {
		t.Fatalf("approve %d for %ds on the tab: %d %s", id, ttlSeconds, w.Code, w.Body)
	}
	return w.Body.String()
}

// TestAnExpiringApprovalExpiresAndIsNotShared, through both approval doors:
// approved for an hour, the grant stores an expiry an hour out, records it on
// the audit line, and creates NO standing grant — another of the owner's
// agents asking next waits for the owner. The control is the plain approval
// the standing-grant tests pin (TestApprovingOnceApprovesEveryOtherAgentAutomatically).
func TestAnExpiringApprovalExpiresAndIsNotShared(t *testing.T) {
	for _, door := range []string{"tab", "mcp"} {
		t.Run(door, func(t *testing.T) {
			f := newDecideFixture(t)
			_, first := f.ask(t, f.opTok, "svc")
			out := f.approveTTLOn(t, door, first, 3600)
			left, ok := f.expiresIn(t, first)
			if !ok || left < 3500*time.Second || left > 3600*time.Second {
				t.Fatalf("approved for an hour: %s left (expiry set: %v); want about an hour", left, ok)
			}
			if door == "mcp" && (!strings.Contains(out, `"expires_at":"`) || strings.Contains(out, `"standing_grant"`)) {
				t.Fatalf("the tool's answer does not give the expiry, or claims a shared approval: %s", out)
			}
			if door == "tab" && (!strings.Contains(out, "not shared") || strings.Contains(out, "Shared with all your agents")) {
				t.Fatalf("the tab's notice does not say the expiring approval is not shared:\n%s", out)
			}
			if n := f.standingCount(t); n != 0 {
				t.Fatalf("an expiring approval created %d standing grant(s); want none", n)
			}
			if got := f.auditDetails(t, f.op.Name); len(got) != 2 || !strings.HasPrefix(got[1], "approved") ||
				!strings.Contains(got[1], " (expires ") || !strings.Contains(got[1], "; not shared)") {
				t.Fatalf("the approval's audit lines: %q; want one naming the expiry", got)
			}
			if st, _ := f.ask(t, f.op2Tok, "svc"); st != "pending" {
				t.Fatalf("another agent's request after an expiring approval is %s; want pending (not shared)", st)
			}
		})
	}
}

// TestAnExpiredGrantReadsExpiredAndIsRenewedByAskingAgain: past its expiry the
// agent's status reads expired with how to renew; the row is marked expired
// and audited, and nobody is prompted. Asking again files a NEW request,
// audited as the renewal of the expired grant, which prompts the owner.
func TestAnExpiredGrantReadsExpiredAndIsRenewedByAskingAgain(t *testing.T) {
	f := newDecideFixture(t)
	_, first := f.ask(t, f.opTok, "svc")
	f.approveTTLOn(t, "tab", first, 3600)
	if _, err := f.pool.Exec(authz.System(context.Background()),
		`UPDATE connector_grants SET expires_at = now() - interval '1 minute' WHERE id = $1`, first); err != nil {
		t.Fatal(err)
	}
	text, isErr, rpc := f.tool(t, f.opTok, "connector_status", map[string]any{"name": "svc"})
	if isErr || rpc != nil {
		t.Fatalf("connector_status: %s %+v", text, rpc)
	}
	var v struct {
		Grant     string     `json:"grant"`
		GrantID   int64      `json:"grantId"`
		ExpiresAt *time.Time `json:"expiresAt"`
		Usage     string     `json:"usage"`
	}
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatal(err)
	}
	if v.Grant != "expired" || v.GrantID != first || v.ExpiresAt == nil || !strings.Contains(v.Usage, `connector_request{name: "svc"`) {
		t.Fatalf("the agent's status after the expiry: %s", text)
	}
	if g := f.grantRow(t, first); g.status != "expired" || g.by != "operator" {
		t.Fatalf("the grant row after the expiry: %+v", g)
	}
	audit := f.auditDetails(t, f.op.Name)
	if len(audit) != 3 || !strings.HasPrefix(audit[2], "expired: the approval ran until ") {
		t.Fatalf("the audit lines after the expiry: %q", audit)
	}
	if n := f.prompts(first); n != 1 {
		t.Fatalf("the grant prompted the owner %d time(s); want 1 (its request), none for the expiry", n)
	}

	st, renewal := f.ask(t, f.opTok, "svc")
	if st != "pending" || renewal == first {
		t.Fatalf("asking again after the expiry: %s grant %d; want a NEW pending request", st, renewal)
	}
	audit = f.auditDetails(t, f.op.Name)
	if want := "requested (renewal of expired grant " + strconv.FormatInt(first, 10) + ")"; audit[len(audit)-1] != want {
		t.Fatalf("the renewal's audit line is %q; want %q", audit[len(audit)-1], want)
	}
	if n := f.prompts(renewal); n != 1 {
		t.Fatalf("the renewal prompted the owner %d time(s); want 1", n)
	}
	f.approveOn(t, "tab", renewal)
	if _, ok := f.expiresIn(t, renewal); ok {
		t.Fatal("the renewal, approved with no expiry, has one")
	}
}

// TestAnAgentMayAskForATimeToLive: connector_request's ttl_seconds is shown
// to the owner (connector_requests_list), applied by an approval that names
// none, and bounded (a minute is refused, as is a deny with one).
func TestAnAgentMayAskForATimeToLive(t *testing.T) {
	f := newDecideFixture(t)
	text, isErr, _ := f.tool(t, f.opTok, "connector_request", map[string]any{"name": "svc", "reason": "r", "ttl_seconds": 60})
	if !isErr || !strings.Contains(text, "time to live") {
		t.Fatalf("a request for one minute: %s (error=%v); want refused naming the time to live", text, isErr)
	}
	text, isErr, _ = f.tool(t, f.opTok, "connector_request", map[string]any{"name": "svc", "reason": "r", "ttl_seconds": 7200})
	if isErr {
		t.Fatalf("a request for two hours: %s", text)
	}
	var v struct {
		GrantID int64 `json:"grantId"`
	}
	if err := json.Unmarshal([]byte(text), &v); err != nil || v.GrantID == 0 {
		t.Fatalf("connector_request: %s", text)
	}
	listed := f.listedRequests(t, f.ws, focusSID)
	if len(listed) != 1 || listed[0]["requested_ttl_seconds"] != float64(7200) || listed[0]["shares"] != nil {
		t.Fatalf("connector_requests_list: %+v; want requested_ttl_seconds 7200 and no shares", listed)
	}
	if out, isErr := f.mirrorTool(t, f.ws, focusSID, "connector_request_decide",
		map[string]any{"id": v.GrantID, "decision": "deny", "ttl_seconds": 3600}); !isErr || !strings.Contains(out, "approval only") {
		t.Fatalf("a deny with ttl_seconds: %s (error=%v); want refused", out, isErr)
	}
	f.approveOn(t, "mcp", v.GrantID)
	if left, ok := f.expiresIn(t, v.GrantID); !ok || left < 7100*time.Second || left > 7200*time.Second {
		t.Fatalf("approved with no time to live of its own after a two-hour request: %s left (set: %v)", left, ok)
	}
	if n := f.standingCount(t); n != 0 {
		t.Fatalf("approving a request that asked for a time to live created %d standing grant(s)", n)
	}
}
