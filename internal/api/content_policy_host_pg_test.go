package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/plugins"
)

// A POLICY'S TRUSTED HOST AND AUTO-START (content_policy_host.go,
// internal/plugins content_policy_host.go) over real Postgres. Part one, in
// the content world: a session muster launched on the trusted host for the
// authoring officer's hand-off files through the agent door with its launch
// token; nothing else on that host does. Part two, in the hand-off world: the
// launch carries the token only under a trusting policy, and an auto-start
// policy starts only its officer's hand-offs to its host and repository,
// within its weekly cap.

const trustedHost = "host-trusted"

// launchedSession is a host dispatch muster launched on host for task, the
// task filed by officer and (when handoff) handed off by it; tok is its
// launch token, minted as the launch mints it ("" when no policy trusts that
// host for that officer). force stores a token anyway, as an attacker that
// got a row its hash would need.
func (w *policyWorld) launchedSession(t *testing.T, name, officer, host string, handoff, force bool) (int64, int64, string) {
	t.Helper()
	sys := authz.System(context.Background())
	var task, id int64
	if err := w.f.pool.QueryRow(sys, `INSERT INTO notes (owner_id, title, body, created_by) VALUES (1, $1, 'body', $2) RETURNING id`,
		"policy fixture "+name, *notes.CreatedByOfficer(officer)).Scan(&task); err != nil {
		t.Fatal(err)
	}
	if handoff {
		if _, err := w.f.pool.Exec(sys, `INSERT INTO officer_task_handoffs (owner_id, officer, task_id, instance, why) VALUES (1, $1, $2, 'officer-x-1', 'needs the renderer')`,
			officer, task); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.f.pool.QueryRow(sys, `INSERT INTO host_dispatches (owner_id, host, runtime, repo, task_id, reservation_id, status)
		VALUES (1, $1, 'claude', 'example/render', $2, $2, 'running') RETURNING id`, host, task).Scan(&id); err != nil {
		t.Fatal(err)
	}
	tok, err := w.ps.MintContentAuthorToken(w.ctx, id, task, officer, host)
	if err != nil {
		t.Fatal(err)
	}
	if tok == "" && force {
		tok = plugins.ContentTokenPrefix + strings.Repeat("F", 39) + strconv.FormatInt(id%10000, 10)
		dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE host_dispatches SET content_token_hash = '`+plugins.HashContentToken(tok)+`' WHERE id = `+strconv.FormatInt(id, 10))
	}
	return id, task, tok
}

func newHostPolicyWorld(t *testing.T) *policyWorld {
	w := newPolicyWorld(t)
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM host_dispatches WHERE owner_id = 1 AND repo = 'example/render'`)
	})
	return w
}

// TestAHostLaunchedHandOffSessionsTokenQualifies: under a policy that
// trusts the host, the session muster launched for the authoring officer's
// hand-off files with its launch token, and the set is APPROVED, recorded as
// that dispatch's; it binds its pinned media with the same token.
func TestAHostLaunchedHandOffSessionsTokenQualifies(t *testing.T) {
	w := newHostPolicyWorld(t)
	img := webp(41)
	w.enabledPolicy(t, map[string]any{"trusted_host": trustedHost})
	id, _, tok := w.launchedSession(t, "launched", authorOfficerID, trustedHost, true, false)
	if !strings.HasPrefix(tok, plugins.ContentTokenPrefix) {
		t.Fatalf("no launch token minted under a trusting policy: %q", tok)
	}
	code, cs, why := w.agentFile(tok, 2, pinned("d-001", img))
	if code != http.StatusCreated || cs.Status != plugins.ContentSetApproved {
		t.Fatalf("the launched session's set: %d %s (%s); want approved", code, cs.Status, why)
	}
	got, _ := w.ps.ContentSet(w.ctx, cs.ID)
	if got.AuthorDispatchID == nil || *got.AuthorDispatchID != id || got.AuthorAgentID != nil || got.AuthorOfficer == nil || *got.AuthorOfficer != authorOfficerID {
		t.Fatalf("the set's author: dispatch %v agent %v officer %v; want dispatch %d", got.AuthorDispatchID, got.AuthorAgentID, got.AuthorOfficer, id)
	}
	if c := w.agentBind(tok, got.Entries[0].ID, img); c != http.StatusOK {
		t.Fatalf("the launched session binding its pinned media: %d", c)
	}
}

// TestOnlyTheSessionMusterLaunchedForTheHandOffQualifies: on the same host,
// a session muster did not launch for that hand-off has no token to present
// (the launch mints none without the hand-off's origin), a made-up token is
// the unknown token's 401, a dispatch with no hand-off or another officer's
// hand-off files nothing (403), and a session on a host the policy does not
// trust is left pending. CONTROL: the launched session is approved.
func TestOnlyTheSessionMusterLaunchedForTheHandOffQualifies(t *testing.T) {
	w := newHostPolicyWorld(t)
	img := webp(42)
	w.enabledPolicy(t, map[string]any{"trusted_host": trustedHost})
	// the launch path itself: no hand-off origin, no token
	id, task, _ := w.launchedSession(t, "no-origin", authorOfficerID, trustedHost, true, false)
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE host_dispatches SET content_token_hash = NULL WHERE id = `+strconv.FormatInt(id, 10))
	hd := plugins.HostDispatch{ID: id}
	target := hostTarget{Host: trustedHost, Runtime: mirror.SpawnRuntimeClaude}
	if tok := w.srv.contentTokenForLaunch(w.ctx, hd, target, task, true); tok != "" {
		t.Fatal("a launch with no hand-off origin minted a token")
	}
	origin := withHandoffOrigin(w.ctx, handoffCard{ID: 1, Officer: authorOfficerID, TaskID: task})
	if tok := w.srv.contentTokenForLaunch(origin, hd, target, task, true); !strings.HasPrefix(tok, plugins.ContentTokenPrefix) {
		t.Fatal("control: the hand-off's launch minted no token")
	}
	before := w.setCount(t)
	if code, _, body := w.agentFile(plugins.ContentTokenPrefix+strings.Repeat("Z", 43), 2, pinned("d-001", img)); code != http.StatusUnauthorized {
		t.Errorf("a made-up launch token: %d %s; want 401", code, body)
	}
	_, _, noHandoff := w.launchedSession(t, "no-handoff", authorOfficerID, trustedHost, false, true)
	_, _, otherOfficer := w.launchedSession(t, "other-officer", builtinOfficerID, trustedHost, true, true)
	for name, tok := range map[string]string{"a dispatch with no hand-off": noHandoff, "another officer's hand-off": otherOfficer} {
		if code, _, body := w.agentFile(tok, 2, pinned("d-001", img)); code != http.StatusForbidden {
			t.Errorf("%s: %d %s; want 403", name, code, body)
		}
	}
	if n := w.setCount(t); n != before {
		t.Fatalf("%d sets after the refused filings; want %d", n, before)
	}
	_, _, untrusted := w.launchedSession(t, "untrusted", authorOfficerID, "host-other", true, true)
	if code, cs, why := w.agentFile(untrusted, 2, pinned("d-001", img)); code != http.StatusCreated || cs.Status != plugins.ContentSetPending ||
		!strings.Contains(why, "host host-other, which content policy") {
		t.Errorf("a session on a host the policy does not trust: %d %s (%s); want pending naming the host", code, cs.Status, why)
	}
	_, _, ok := w.launchedSession(t, "control", authorOfficerID, trustedHost, true, false)
	if code, cs, why := w.agentFile(ok, 2, pinned("d-001", img)); code != http.StatusCreated || cs.Status != plugins.ContentSetApproved {
		t.Fatalf("control: the launched session: %d %s (%s)", code, cs.Status, why)
	}
}

// TestALaunchTokenDiesWithItsTaskAndItsDispatch: a working token is the
// unknown token's 401 once its task is complete, and once its dispatch ended.
func TestALaunchTokenDiesWithItsTaskAndItsDispatch(t *testing.T) {
	w := newHostPolicyWorld(t)
	img := webp(43)
	w.enabledPolicy(t, map[string]any{"trusted_host": trustedHost, "max_sets_per_day": 5, "max_sets_per_week": 10})
	_, task, tok := w.launchedSession(t, "closing", authorOfficerID, trustedHost, true, false)
	if code, _, why := w.agentFile(tok, 2, pinned("d-001", img)); code != http.StatusCreated {
		t.Fatalf("control: the live token: %d %s", code, why)
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE notes SET status = 'complete' WHERE id = `+strconv.FormatInt(task, 10))
	if code, _, body := w.agentFile(tok, 2, pinned("d-001", img)); code != http.StatusUnauthorized {
		t.Fatalf("the token after its task closed: %d %s; want 401", code, body)
	}
	id2, _, tok2 := w.launchedSession(t, "ending", authorOfficerID, trustedHost, true, false)
	if code, _, why := w.agentFile(tok2, 2, pinned("d-001", img)); code != http.StatusCreated {
		t.Fatalf("control: the second live token: %d %s", code, why)
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE host_dispatches SET status = 'ended', ended_at = now() WHERE id = `+strconv.FormatInt(id2, 10))
	if code, _, body := w.agentFile(tok2, 2, pinned("d-001", img)); code != http.StatusUnauthorized {
		t.Fatalf("the token after its dispatch ended: %d %s; want 401", code, body)
	}
}

// TestTheEnablePageStatesTheTrustedHostsRiskAndTheAutoStart: a policy that
// trusts a host shows, on the page its Enable is on, the risk sentence the
// owner accepts — the whole sentence, literally — and its auto-start's
// terms. CONTROL: a policy naming no host shows neither.
func TestTheEnablePageStatesTheTrustedHostsRiskAndTheAutoStart(t *testing.T) {
	w := newHostPolicyWorld(t)
	page := func() string {
		rec := w.do("GET", "/plugins/content-policies", "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
		return rec.Body.String()
	}
	w.putPolicy(t, nil)
	if body := page(); strings.Contains(body, "data-content-policy-trusted-host") || strings.Contains(body, "data-content-policy-auto-start") {
		t.Fatal("control: a policy naming no host shows a host risk or an auto-start")
	}
	w.putPolicy(t, map[string]any{"trusted_host": trustedHost, "auto_start": true, "auto_start_repo": "example/render", "max_starts_per_week": 4})
	body := page()
	const risk = "any process on host-trusted running as your user could file a set this policy approves. Sets filed from a session muster " +
		"launched on host-trusted for this officer&#39;s hand-off are approved like a pod agent&#39;s."
	const auto = "this officer&#39;s hand-offs to host-trusted in example/render start with no tap from you, at most 4 in any 7 days. You are told of each one."
	if !strings.Contains(body, risk) || !strings.Contains(body, auto) {
		t.Fatalf("the page lacks the host's risk or the auto-start's terms:\n%s", body)
	}
}

// TestWithoutATrustedHostNoLaunchTokenIsMinted: opt-in absent — an enabled
// policy naming no host, or a proposed one naming it — mints nothing.
func TestWithoutATrustedHostNoLaunchTokenIsMinted(t *testing.T) {
	w := newHostPolicyWorld(t)
	w.enabledPolicy(t, nil)
	if _, _, tok := w.launchedSession(t, "no-host", authorOfficerID, trustedHost, true, false); tok != "" {
		t.Fatal("a policy naming no host minted a launch token")
	}
	w.putPolicy(t, map[string]any{"trusted_host": trustedHost}) // proposed again
	if _, _, tok := w.launchedSession(t, "proposed", authorOfficerID, trustedHost, true, false); tok != "" {
		t.Fatal("a PROPOSED trusting policy minted a launch token")
	}
}

// --- part two: the hand-off world ---------------------------------------------------

// handoffPolicy inserts the hand-off world's owner's content policy for
// marketing:example, trusting host-bravo, with an auto-start in apWidgets of
// maxStarts a week (0: none). It answers its id.
func (w *handoffWorld) handoffPolicy(t *testing.T, maxStarts int) int64 {
	t.Helper()
	_, p, err := w.plugins.CreatePlugin(w.asOwner, plugins.NewPlugin{Name: "example-autostart", Label: "Example", DataScope: "example",
		Capabilities: []plugins.Capability{plugins.CapMessages, plugins.CapDraftChecks}})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	repo := any(nil)
	if maxStarts > 0 {
		repo = strings.ToLower(apWidgets)
	}
	if err := w.pool.QueryRow(authz.System(context.Background()), `INSERT INTO plugin_content_policies (owner_id, plugin_id, posting_officer,
			author_officer, status, max_entries_per_set, max_sets_per_day, max_sets_per_week, venues, min_veto_hours, expires_at, policy_sha256,
			enabled_at, trusted_host, auto_start, auto_start_repo, max_starts_per_week)
		VALUES ($1, $2, 'social:example', 'marketing:example', 'enabled', 3, 1, 3, '{example.social}', 2, now() + interval '7 days', repeat('a', 64),
			now(), 'host-bravo', $3, $4, $5) RETURNING id`, w.owner, p.ID, maxStarts > 0, repo, maxStarts).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = w.pool.Exec(sys, `DELETE FROM plugin_content_policies WHERE id = $1`, id)
		_, _ = w.pool.Exec(sys, `DELETE FROM plugins WHERE id = $1`, p.ID)
	})
	return id
}

// TestAHostHandOffIsLaunchedWithATokenOnlyUnderATrustingPolicy: approved by
// the owner, a hand-off to host-bravo is spawned with NO content token when
// no policy trusts the host (opt-in absent), and with one under a trusting
// policy — whose hash is that dispatch row's.
func TestAHostHandOffIsLaunchedWithATokenOnlyUnderATrustingPolicy(t *testing.T) {
	w := newHandoffWorld(t)
	launch := func(title string) mirror.AgentSpawnReq {
		t.Helper()
		n := w.officerNote(t, title)
		if out := w.handoff(n.ID, map[string]any{"target": "host/host-bravo/claude", "repo": apWidgets}); isToolErr(out) {
			t.Fatalf("the hand-off: %s", out)
		}
		w.tap(t, w.newestCard(t).ID, approveLabel, authz.ViaSession)
		w.srv.WaitForAttentionDeliveries()
		calls := w.m.spawnCalls()
		if len(calls) == 0 {
			t.Fatal("no spawn")
		}
		return calls[len(calls)-1].req
	}
	if req := launch("officer-task-fixture no policy"); req.ContentToken != "" {
		t.Fatal("a hand-off launched with no trusting policy carried a content token")
	}
	w.handoffPolicy(t, 0)
	req := launch("officer-task-fixture trusting policy")
	if !strings.HasPrefix(req.ContentToken, plugins.ContentTokenPrefix) {
		t.Fatalf("the hand-off under a trusting policy: token %q", req.ContentToken)
	}
	var stored string
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT coalesce(content_token_hash, '') FROM host_dispatches
		WHERE owner_id = $1 ORDER BY id DESC LIMIT 1`, w.owner).Scan(&stored); err != nil || stored != plugins.HashContentToken(req.ContentToken) {
		t.Fatalf("the dispatch row's hash %q (%v); want the sent token's", stored, err)
	}
}

// handoffAs is officer_task_handoff by officer id (its instance), on a task
// that officer filed.
func (w *handoffWorld) handoffAs(t *testing.T, id, title string, args map[string]any) string {
	t.Helper()
	n, err := w.notes.Create(w.asOwner, notes.Note{Title: title, Body: "take captures", CreatedBy: notes.CreatedByOfficer(id)})
	if err != nil {
		t.Fatal(err)
	}
	// The officer's own daily hand-off cap (builtin.MaxHandoffsPerDay) is
	// not this test's subject: earlier hand-offs are moved out of its day.
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_task_handoffs SET created_at = created_at - interval '2 days' WHERE owner_id = `+
		strconv.FormatInt(w.owner, 10))
	args["task_id"] = n.ID
	args["why"] = "needs the renderer"
	b, _ := json.Marshal(args)
	o := officers.Officer{ID: id, Owner: w.owner, Backend: officers.BackendBuiltin}
	out := w.srv.officerTaskHandoff(w.asOwner, agents.Agent{Name: "officer-" + strings.ReplaceAll(id, ":", "-") + "-1", OwnerID: w.owner}, o, string(b))
	w.srv.WaitForAttentionDeliveries()
	return out
}

// TestAPolicyAutoStartsOnlyItsOfficersHandOffsWithinItsCap: with an
// auto-start policy (host-bravo, apWidgets, 2 a week), another officer's
// hand-off and a hand-off in another repository each file the owner's card;
// the officer's hand-off to its host and repository STARTS with no card,
// named on the reservation; a disabled policy starts nothing; re-enabled,
// the second start of the week happens, and the third is a card (the cap).
func TestAPolicyAutoStartsOnlyItsOfficersHandOffsWithinItsCap(t *testing.T) {
	w := newHandoffWorld(t)
	pid := w.handoffPolicy(t, 2)
	carded := func(name, out string) {
		t.Helper()
		if isToolErr(out) || !strings.Contains(out, `"status":"approval card filed for your owner"`) {
			t.Fatalf("%s: %s; want the owner's card", name, out)
		}
	}
	started := func(name, out string) {
		t.Helper()
		if isToolErr(out) || !strings.Contains(out, `"status":"started by your owner's policy"`) {
			t.Fatalf("%s: %s; want an auto-start", name, out)
		}
	}
	host := map[string]any{"target": "host/host-bravo/claude", "repo": apWidgets}
	carded("another officer's hand-off", w.handoffAs(t, "marketing:other", "officer-task-fixture other officer", map[string]any{"target": "host/host-bravo/claude", "repo": apWidgets}))
	carded("another repository", w.handoffAs(t, "marketing:example", "officer-task-fixture other repo", map[string]any{"target": "host/host-bravo/claude", "repo": apTooling}))
	spawns := len(w.m.spawnCalls())
	cards := len(w.cards(t))
	out := w.handoffAs(t, "marketing:example", "officer-task-fixture auto one", copyArgs(host))
	started("the officer's hand-off", out)
	if len(w.m.spawnCalls()) != spawns+1 || len(w.cards(t)) != cards {
		t.Fatalf("spawns %d→%d, cards %d→%d; want one spawn and no card", spawns, len(w.m.spawnCalls()), cards, len(w.cards(t)))
	}
	var tid int64
	_ = json.Unmarshal([]byte(gjsonField(out, "task_id")), &tid)
	if r := w.reservationOf(t, tid); r["auto_started_by_policy"] != float64(pid) {
		t.Fatalf("the reservation %v; want it to name policy %d", r, pid)
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_content_policies SET status = 'disabled', disabled_at = now() WHERE id = `+strconv.FormatInt(pid, 10))
	carded("under the disabled policy", w.handoffAs(t, "marketing:example", "officer-task-fixture disabled", copyArgs(host)))
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_content_policies SET status = 'enabled', disabled_at = NULL WHERE id = `+strconv.FormatInt(pid, 10))
	started("the second of the week", w.handoffAs(t, "marketing:example", "officer-task-fixture auto two", copyArgs(host)))
	// The cap, isolated: the starts so far are ended and moved out of the
	// day, so no chief or lane cap can be what cards the next one.
	settle := func() {
		dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE host_dispatches SET status = 'ended', ended_at = now() WHERE owner_id = `+strconv.FormatInt(w.owner, 10)+
			` AND status <> 'ended'`)
		dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE audit_log SET at = at - interval '2 days' WHERE user_id = `+strconv.FormatInt(w.owner, 10)+
			` AND action = '`+plugins.ActionChiefDispatch+`'`)
	}
	settle()
	carded("past the weekly cap", w.handoffAs(t, "marketing:example", "officer-task-fixture auto three", copyArgs(host)))
	// CONTROL: the same hand-off with the cap raised by one starts, so the
	// cap — nothing else — carded the one before.
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_content_policies SET max_starts_per_week = 3 WHERE id = `+strconv.FormatInt(pid, 10))
	settle()
	started("the cap raised by one", w.handoffAs(t, "marketing:example", "officer-task-fixture auto four", copyArgs(host)))
}

// TestAnAutoStartSendsNoPush: the owner chose pushes for decisions only, and
// an auto-start leaves nothing to decide — so it sends ZERO pushes: no FYI and
// no dispatch card. CONTROL (same pusher, same fixture): the same officer's
// hand-off with no auto-start policy pushes its approval card.
func TestAnAutoStartSendsNoPush(t *testing.T) {
	w := newHandoffWorld(t)
	pusher := w.withPush(t)
	host := map[string]any{"target": "host/host-bravo/claude", "repo": apWidgets}
	pushes := func() int {
		w.srv.WaitForPushes()
		pusher.mu.Lock()
		defer pusher.mu.Unlock()
		return len(pusher.got)
	}
	if out := w.handoffAs(t, "marketing:example", "officer-task-fixture push control", copyArgs(host)); !strings.Contains(out, "approval card filed") {
		t.Fatalf("control: the hand-off: %s", out)
	}
	control := pushes()
	if control < 1 {
		t.Fatalf("control: the approval card pushed %d times; want at least 1 (the pusher sees nothing)", control)
	}
	w.handoffPolicy(t, 2)
	if out := w.handoffAs(t, "marketing:example", "officer-task-fixture push auto", copyArgs(host)); !strings.Contains(out, `"status":"started by your owner's policy"`) {
		t.Fatalf("the auto-start: %s", out)
	}
	if got := pushes(); got != control {
		t.Fatalf("pushes after the auto-start: %d; want %d (none of its own)", got, control)
	}
}

func copyArgs(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// gjsonField is the raw JSON of out's top-level field name ("" when absent).
func gjsonField(out, name string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(out), &m) != nil {
		return ""
	}
	return string(m[name])
}
