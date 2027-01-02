package api

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/asklog"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestEverySurfaceShowsTheSameOpenCount: ONE state — an agent's open ask, the
// fixture's waiting window, a pending reply draft, and the ask log holding
// four stale rows that never got an outcome — and every surface that says how
// much is open says the same literal 3: the Asks page's header, the sidebar's
// Asks tab badge (/asks/badge; on More's header before Asks became a
// tab), the ☰ menu badge (/ui/nav/waiting) — and the Asks tab LISTS that many
// rows (ui.NavAsksPath, the one open set: nav_asks.go). (The
// Log tab's "How it ended" "No answer" row is the log's own breakdown: 5.) And the Open feed is not "All clear" while a draft
// waits.
//
// RED at origin/main d1ff2dbe: the header said 2 (drafts left out), the ☰
// counted the sidebar's waiting rows, and the Log's Open pill counted the
// log's own unresolved rows (the four stale ones and the live ask's).
func TestEverySurfaceShowsTheSameOpenCount(t *testing.T) {
	f := newAttnFixture(t, func(ext *Extensions, pool *pgxpool.Pool) {
		dbtest.OwnerExec(t, dbtest.DSN(t), `TRUNCATE asks`)
		ext.AskLog = &AskLog{Store: asklog.NewPG(pool)}
	})
	f.ask(t, f.opTok, "Ship it?")
	f.pendingDraft(t, "Thanks, it ships Friday.")
	// Rows the log never closed: history, not what is open now.
	for _, q := range []string{"one?", "two?", "three?", "four?"} {
		if _, _, err := f.srv.askLogStore().Open(asUser(1), asklog.Ask{Kind: asklog.KindAttention, Runtime: asklog.RuntimeAgent, Question: q,
			AskedAt: time.Now().Add(-48 * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	const want = "3"

	page := f.page(t, "/asks")
	if !strings.Contains(page, `data-asks-open-count aria-live="polite">`+want+` open</span>`) {
		t.Errorf("the page header: %s", regexp.MustCompile(`data-asks-open-count[^<]*<`).FindString(page))
	}
	if strings.Contains(askList(page), `data-testid="attention-empty"`) {
		t.Errorf("the Open feed draws All clear while a draft waits")
	}
	if got := regexp.MustCompile(`data-testid="attention-badge" data-count="(\d+)"`).FindStringSubmatch(f.page(t, ui.AttentionBadgePath)); got == nil || got[1] != want {
		t.Errorf("the Asks tab's badge: %v", got)
	}
	if rows := regexp.MustCompile(`data-nav-ask="[^"]+"`).FindAllString(f.page(t, ui.NavAsksPath), -1); len(rows) != 3 {
		t.Errorf("the sidebar's Asks tab lists %d rows %v, want the count's 3", len(rows), rows)
	}
	if got := regexp.MustCompile(`id="nav-waiting-badge" data-nav-waiting="" data-count="(\d+)"`).FindStringSubmatch(f.page(t, ui.NavWaitingPath)); got == nil || got[1] != want {
		t.Errorf("the ☰ badge: %v", got)
	}
	// The Log's "How it ended" is the LOG's own breakdown (it adds up to its
	// Total): its "No answer" is the rows with no outcome yet — the four stale
	// rows and the live ask's — never the live open count (audit of #787, 🟡4),
	// and never worded "Open" (TestTheLogNeverSaysTheHeadersOpenWord).
	logPanel := f.page(t, "/asks/history?tab=log")
	if got := regexp.MustCompile(`data-count="open"><dt[^>]*>No answer</dt><dd[^>]*>(\d+)</dd>`).FindStringSubmatch(logPanel); got == nil || got[1] != "5" {
		t.Errorf("the Log's No answer row: %v, want the log's own 5", got)
	}
	// The SAME definition, called directly: what the four surfaces drew.
	if n, err := f.srv.asksPendingCount(f.srv.attentionPrincipal(context.Background(), 1)); err != nil || n != 3 {
		t.Errorf("asksPendingCount = %d, %v", n, err)
	}
}

// TestTheFeedIsNotAllClearWhileADraftWaits: with no other card and a reply
// draft pending, the queue's list draws no empty state at all — never All
// clear, and no "drafts wait over there" line: the draft is a card of the same
// feed (asks_history.go) — only the drafts marker the feed's script counts;
// with nothing at all it is All clear. CHANGED (the one feed): a "Nothing
// else is open" state linked to the Drafts tab.
func TestTheFeedIsNotAllClearWhileADraftWaits(t *testing.T) {
	draft := designItems()[5:6]
	out, n := askFeedHTML(draft, "", 0, designNow)
	if n != 0 || out != `<li hidden aria-hidden="true" data-asks-drafts="1"></li>` {
		t.Fatalf("a draft alone: %s", out)
	}
	two := append(append([]attentionItem{}, draft...), draft...)
	if out, _ := askFeedHTML(two, "", 0, designNow); out != `<li hidden aria-hidden="true" data-asks-drafts="2"></li>` {
		t.Errorf("two drafts: %s", out)
	}
	if out, _ := askFeedHTML(nil, "", 0, designNow); !strings.Contains(out, ">All clear</p>") || strings.Contains(out, "data-asks-drafts") {
		t.Errorf("nothing at all: %s", out)
	}
}

// blockAgent marks agent id as blocked at a permission prompt, as POST
// /agent/blocked records it (the "awaiting approval" badge).
func blockAgent(s *Server, id int64) {
	l := &s.approvals
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	now := s.now()
	l.blocked[id] = blockedReport{since: now, seen: now}
}

// TestAnAgentAwaitingApprovalIsOneOpenItem (audit of #787, 🟡1): an agent
// blocked at a permission prompt with no ask open is waiting on its owner — the
// sidebar marks its row, the old ☰ counted it — so the ONE OPEN COUNT counts it
// (the ☰ badge and the page header both say 1) and the Open tab lists it, as a
// waiting card whose View in session opens the agent. RED before: the count
// read only the asks queue, so the ☰ said 0 for a session blocked on you.
func TestAnAgentAwaitingApprovalIsOneOpenItem(t *testing.T) {
	f := newAttnFixture(t)
	f.setWindows(mirror.StatusIdle) // no waiting window: the blocked agent is the one item
	blockAgent(f.srv, f.op.ID)
	if got := regexp.MustCompile(`id="nav-waiting-badge" data-nav-waiting="" data-count="(\d+)"`).FindStringSubmatch(f.page(t, ui.NavWaitingPath)); got == nil || got[1] != "1" {
		t.Errorf("the ☰ badge: %v, want 1", got)
	}
	page := f.page(t, "/asks")
	if !strings.Contains(page, `data-asks-open-count aria-live="polite">1 open</span>`) {
		t.Errorf("the page header: %s", regexp.MustCompile(`data-asks-open-count[^<]*<`).FindString(page))
	}
	card := itemLi(t, askList(page), "approval-"+strconv.FormatInt(f.op.ID, 10))
	for _, want := range []string{`data-kind="session"`, `href="/agents/` + f.op.Name + `"`, `data-asks-view-session`} {
		if !strings.Contains(card, want) {
			t.Errorf("the blocked agent's card lacks %q:\n%s", want, card)
		}
	}
	// One item per agent: an open ask of the same agent is the card, not two.
	f.ask(t, f.opTok, "Ship it?")
	if page := f.page(t, "/asks"); strings.Contains(askList(page), `id="`+"approval-"+strconv.FormatInt(f.op.ID, 10)+`"`) ||
		!strings.Contains(page, `data-asks-open-count aria-live="polite">1 open</span>`) {
		t.Errorf("a blocked agent with an open ask is drawn or counted twice:\n%s", askList(page))
	}
}

// TestAPairingRequestIsNotADraft (audit of #787, 🟡2): a plugin's pairing
// request is an attention item of the plugin kind, as a reply draft is, but
// the Drafts tab does not list it. It is never counted as a draft ("1 draft
// waits", a link to a tab that does not show it): it is its own card on the
// Open feed, linking to where it is approved. And the empty state says
// "drafts", not "reply drafts" (an officer's post is a draft too). RED before:
// a pairing request alone drew "1 reply draft waits for your decision.".
func TestAPairingRequestIsNotADraft(t *testing.T) {
	pair := attentionItem{Key: pairKey(9), Kind: attentionKindPlugin, Source: "plugin pairing", Text: "A plugin named inbox asks for a token",
		Since: designNow.Add(-time.Minute), Link: pairLink(9)}
	out, n := askFeedHTML([]attentionItem{pair}, "", 0, designNow)
	if strings.Contains(out, "data-asks-drafts") || strings.Contains(out, "draft") || n != 1 {
		t.Errorf("a pairing request alone (%d cards) is counted as a draft:\n%s", n, out)
	}
	card := itemLi(t, out, pairKey(9))
	if !strings.Contains(card, `data-asks-card`) || !strings.Contains(card, `href="`+pairLink(9)+`"`) {
		t.Errorf("the pairing request is not a card linking to its approval:\n%s", card)
	}
	// Beside a draft: one draft, and the pairing request its card.
	out, _ = askFeedHTML([]attentionItem{pair, designItems()[5]}, "", 0, designNow)
	if !strings.Contains(out, `data-asks-drafts="1"`) || !strings.Contains(out, `id="`+pairKey(9)+`"`) {
		t.Errorf("a draft and a pairing request:\n%s", out)
	}
}

// openCounts is what every surface says is open, by surface, and the rows the
// sidebar's Asks tab lists.
func (f *attnFixture) openCounts(t *testing.T) (map[string]string, []string) {
	t.Helper()
	one := func(re, body string) string {
		m := regexp.MustCompile(re).FindStringSubmatch(body)
		if m == nil {
			return "none"
		}
		return m[1]
	}
	badge := one(`data-testid="attention-badge" data-count="(\d+)"`, f.page(t, ui.AttentionBadgePath))
	menu := one(`id="nav-waiting-badge" data-nav-waiting="" data-count="(\d+)"`, f.page(t, ui.NavWaitingPath))
	return map[string]string{
		"header": one(`data-asks-open-count aria-live="polite">(\d+) open<`, f.page(t, "/asks")),
		"tab":    badge, "menu": menu,
	}, navAskKeys(f.page(t, ui.NavAsksPath))
}

// noNotices removes the operator's notices, now and after the test.
func (f *attnFixture) noNotices(t *testing.T) {
	t.Helper()
	clean := func() {
		if _, err := f.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE owner_id = $1 AND kind = 'notice'`, authz.OperatorUserID); err != nil {
			t.Error(err)
		}
	}
	clean()
	t.Cleanup(clean)
}

// TestOnlyWhatTheOwnerCanSettleIsCounted: a session judged to have stopped
// asking nothing, and the Lander's report of what was let through, are cards on
// the Asks page marked as not counted, and are in no count and not in the
// sidebar's tab. A session that asks, one nothing judged, and the Lander's
// question about a change are in all of them. RED before: 5 everywhere.
func TestOnlyWhatTheOwnerCanSettleIsCounted(t *testing.T) {
	f := newAttnFixture(t)
	f.setWindows(mirror.StatusIdle)
	f.noNotices(t)
	eps := sessionstate.NewPG(f.pool)
	f.srv.ext.Episodes = eps
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM session_episodes WHERE owner_id = $1`, authz.OperatorUserID)
	})
	octx := f.srv.attentionPrincipal(context.Background(), authz.OperatorUserID)
	stop := func(key, state string, judged, asked bool) string {
		t.Helper()
		ep, ok, err := eps.Open(octx, sessionstate.Episode{Kind: sessionstate.KindMirror, Key: key, Host: "ws", TmuxSession: "main", Window: "@9",
			State: state, StreakKey: "since:1", Asked: true})
		if err != nil || !ok {
			t.Fatalf("open %s: %v %v", key, ok, err)
		}
		if judged {
			if err := eps.SetClassification(octx, ep.ID, "since:1", sessionstate.Classification{Label: "neither"}, asked); err != nil {
				t.Fatal(err)
			}
		}
		return episodeKey(ep.ID)
	}
	stalled := stop("judged-idle", sessionstate.StateStalled, true, false)
	asks := stop("judged-asking", sessionstate.StateNeedsYou, true, true)
	unjudged := stop("nobody-judged", sessionstate.StateStalled, false, true)
	voice := landerVoice{f.srv}
	for _, e := range []lander.Event{{Kind: lander.EventLet, Key: "let:allow_gate:5:1", Text: "let through"}, {Kind: lander.EventOwner, Key: "owner:5:1", Text: "needs you"}} {
		if err := voice.TellOwner(octx, e); err != nil {
			t.Fatal(err)
		}
	}
	notice := map[string]string{}
	open, err := f.attn.Open(octx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range open {
		notice[a.Question] = attentionAskKey(a.ID)
	}

	counts, rows := f.openCounts(t)
	for where, n := range counts {
		if n != "3" {
			t.Errorf("the %s says %s, want 3", where, n)
		}
	}
	slices.Sort(rows)
	want := []string{asks, unjudged, notice["needs you"]}
	slices.Sort(want)
	if !slices.Equal(rows, want) {
		t.Errorf("the sidebar's tab lists %v, want %v", rows, want)
	}
	// Every one is on the page; the script's own count skips the marked.
	list := askList(f.page(t, "/asks"))
	for key, uncounted := range map[string]bool{stalled: true, notice["let through"]: true, asks: false, unjudged: false, notice["needs you"]: false} {
		tag := regexp.MustCompile(`<li id="` + key + `"[^>]*>`).FindString(list)
		if tag == "" || strings.Contains(tag, "data-asks-uncounted") != uncounted {
			t.Errorf("%s: want uncounted %v: %q", key, uncounted, tag)
		}
	}
}

// TestABlockedAgentThatIsAlsoStalledIsOneCard (audit of #787, the gap it
// left): with session state on (MUSTER_SESSION_STATE=1, as production runs) an
// agent blocked at a permission prompt that is ALSO an open stalled episode,
// with no ask of its own, is ONE card — the approval card, the more specific
// one — and ONE in the count (the ☰ and the header say 1), never also a
// "Stalled / waiting" row. RED before: the approval card and the episode row,
// counted 2.
func TestABlockedAgentThatIsAlsoStalledIsOneCard(t *testing.T) {
	f := newAttnFixture(t)
	f.setWindows(mirror.StatusIdle)
	eps := sessionstate.NewPG(f.pool)
	f.srv.ext.Episodes = eps
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM session_episodes WHERE owner_id = $1`, authz.OperatorUserID)
	})
	octx := f.srv.attentionPrincipal(context.Background(), authz.OperatorUserID)
	ep, claimed, err := eps.Open(octx, sessionstate.Episode{Kind: sessionstate.KindAgent, Key: chiefnudge.AgentKey(f.op.ID, 0), AgentID: f.op.ID,
		State: sessionstate.StateStalled, Asked: true})
	if err != nil || !claimed {
		t.Fatalf("open the stalled episode: %v %v", claimed, err)
	}
	// Control: stalled alone, it is the one row and the one count.
	page := f.page(t, "/asks")
	if !strings.Contains(askList(page), `id="`+episodeKey(ep.ID)+`"`) || !strings.Contains(page, `data-asks-open-count aria-live="polite">1 open</span>`) {
		t.Fatalf("control: a stalled agent alone is not one row and 1 open:\n%s", askList(page))
	}
	blockAgent(f.srv, f.op.ID)
	page = f.page(t, "/asks")
	list := askList(page)
	if strings.Contains(list, `id="`+episodeKey(ep.ID)+`"`) || !strings.Contains(list, `id="approval-`+strconv.FormatInt(f.op.ID, 10)+`"`) {
		t.Errorf("want the approval card alone, not the stalled row too:\n%s", list)
	}
	if !strings.Contains(page, `data-asks-open-count aria-live="polite">1 open</span>`) {
		t.Errorf("the page header: %s", regexp.MustCompile(`data-asks-open-count[^<]*<`).FindString(page))
	}
	if got := regexp.MustCompile(`id="nav-waiting-badge" data-nav-waiting="" data-count="(\d+)"`).FindStringSubmatch(f.page(t, ui.NavWaitingPath)); got == nil || got[1] != "1" {
		t.Errorf("the ☰ badge: %v, want 1", got)
	}
}
