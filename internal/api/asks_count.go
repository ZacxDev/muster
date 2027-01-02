package api

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/sessionstate"
)

// THE ONE OPEN COUNT. Four surfaces say how much waits on the reader — the ☰
// menu badge (handleNavWaiting, and a session switcher page's first count:
// switcher), the sidebar's Asks tab badge (handleAttentionBadge), the Asks page's
// "N open" (renderAsksPage, then the feed's script: ui asks_card.go count) and
// the Log tab's "Open" pill (askLogPanelHTML). They used to count four
// different things (the sidebar's waiting rows; the queue; the Open feed's
// cards without the drafts; the log's rows with no outcome yet), so one
// screen could say 4, 6, 6 and 3 at once. Every one of them now draws
// asksPendingOf, and TestEverySurfaceShowsTheSameOpenCount pins that they
// agree over one state.
//
// 🔴 AND THE ONE OPEN SET: the sidebar's Asks tab LISTS what this counts
// (nav_asks.go) — its items are asksCounted's and its session rows
// episodesCounted's, the very ones asksPendingOf counts — so the tab's list and
// its badge cannot disagree, and no second "what may this reader see" rule
// exists for the list (TestTheAsksTabListsWhatTheCountCounts).
//
// 🔴 IT COUNTS WHAT ONLY THE READER CAN SETTLE, STILL OPEN. A session that
// stopped and asked nothing (episodeRow.marked) and a notice that only reports
// (attentionItem.report) are listed on the Asks page and never counted.

// asksCounted is THE ONE OPEN SET's items: the Asks page's items (pageItems,
// asksPage's) without the asks the reader only watches (waitingOnReader),
// without a draft's request counted beside its draft (uncountedRequests) and
// without the notices that only report (attentionItem.report).
// asksPendingOf counts them; the sidebar's Asks tab lists them.
func asksCounted(ctx context.Context, pageItems []attentionItem) []attentionItem {
	return slices.DeleteFunc(waitingOnReader(ctx, uncountedRequests(pageItems)), func(it attentionItem) bool { return it.report })
}

// marked reports whether r is a stop that only marks its session in the list:
// stalled, and judged as asking nothing. 🔴 THE PUSH'S OWN RULE (stallMarkOnly):
// a stop nothing judged counts as asking, so it stays in the count.
func (r episodeRow) marked() bool {
	return stallMarkOnly(r.ep.State == sessionstate.StateStalled, r.ep.Waiting, episodeAsked(r.ep))
}

// episodesCounted is THE ONE OPEN SET's session rows: eps without the marked.
func episodesCounted(eps []episodeRow) []episodeRow {
	out := make([]episodeRow, 0, len(eps))
	for _, r := range eps {
		if !r.marked() {
			out = append(out, r)
		}
	}
	return out
}

// asksPendingOf is how many things wait on ctx's reader, over ONE read: the
// Asks page's items (pageAttentionItems — a waiting window session state
// covers is one of its stalled rows instead), reply drafts included, without
// the asks the reader only watches (waitingOnReader), plus session state's
// rows that ask (episodes: how many episodesCounted keeps). A session's request to
// decide a draft is the draft's own card, so it is not counted beside the
// draft (uncountedRequests).
func asksPendingOf(ctx context.Context, pageItems []attentionItem, episodes int) int {
	return len(asksCounted(ctx, pageItems)) + episodes
}

// asksPendingCount is asksPendingOf over a fresh read of ctx's principal's
// queue and hub (readAsks: one hub read), and the read's error, if any (the
// count is then of what could be read).
func (s *Server) asksPendingCount(ctx context.Context) (int, error) {
	rd := s.readAsks(ctx)
	items, err := s.attentionItemsWith(ctx, rd.hosts, rd.waiting)
	page, _, _, waits := s.asksPage(ctx, items, rd, s.now())
	return asksPendingOf(ctx, page, waits), err
}

// asksPage is the Asks page's items — what the Open feed and the drafts draw
// and THE ONE OPEN COUNT counts: pageAttentionItems, and an agent of the
// reader's blocked on a permission prompt (approvalItems) — and session
// state's stalled / waiting rows (rows, n of them, waits of which are counted:
// episodesCounted). One function for the feed
// (askFeedNow) and the count (asksPendingCount), so they cannot disagree.
//
// 🔴 ONE BLOCKED AGENT IS ONE CARD: an agent that has an approval card is not
// also a stalled row (episodeRowsHTMLExcept), though session state holds an
// episode for it — the approval card is the more specific of the two (it says
// the agent waits on a prompt). Counted twice before (audit of #787).
func (s *Server) asksPage(ctx context.Context, items []attentionItem, rd asksRead, now time.Time) (page []attentionItem, rows string, n, waits int) {
	page, eps, err := s.asksPageRows(ctx, items, rd)
	if err != nil {
		s.logger.Printf("attention: episodes: %v", err)
	}
	return page, episodeRowsListHTML(eps, err, now), len(eps), len(episodesCounted(eps))
}

// asksPageRows is asksPage before its stalled rows are drawn: the items, the
// rows themselves (episodeRowsExcept), and the rows' read error. The sidebar's
// Asks tab lists those of them that are counted (nav_asks.go).
func (s *Server) asksPageRows(ctx context.Context, items []attentionItem, rd asksRead) (page []attentionItem, eps []episodeRow, err error) {
	approvals := s.approvalItems(ctx, items)
	carded := make(map[int64]bool, len(approvals))
	for _, it := range approvals {
		carded[it.card.agentID] = true
	}
	eps, err = s.episodeRowsExcept(ctx, rd, carded)
	// 🔴 ONE DRAFT IS ONE CARD too: a draft's open requests are one item,
	// drawn as the draft's own card and counted once (foldDraftRequests).
	return append(foldDraftRequests(s.pageAttentionItems(items, rd.hosts)), approvals...), eps, err
}

// approvalKey is an approval-blocked agent's item key (approvalItems).
func approvalKey(agentID int64) string { return "approval-" + strconv.FormatInt(agentID, 10) }

// approvalItems is every provisioned agent of ctx's principal blocked at a
// permission prompt (AwaitingApproval: the "awaiting approval" badge, the
// sidebar's waiting mark) with no ask of its own already in items, as a
// waiting item (attentionKindSession) whose View in session is the agent's
// page. 🔴 IT IS NOT A QUEUE ITEM: it is not pushed and not in attention_list
// (the agent's own prompt is its push) — it is drawn and counted on the Asks
// page, so the one open count keeps every session the sidebar marks waiting
// (the audit of #787: the ☰ used to count it, then lost it).
func (s *Server) approvalItems(ctx context.Context, items []attentionItem) []attentionItem {
	if s.ext.Agents == nil {
		return nil
	}
	asked := map[int64]bool{}
	for _, it := range items {
		if it.Kind == attentionKindAsk && it.card.agentID > 0 {
			asked[it.card.agentID] = true
		}
	}
	var out []attentionItem
	// Only the agents the approval ledger holds as blocked (a handful at
	// most), each read as ctx's principal and kept only when it is the
	// reader's OWN (its prompt is its owner's to answer; a team's agent the
	// reader may see is not waiting on them). No list of every agent on each
	// count.
	owner := requestOwner(ctx)
	for _, id := range s.awaitingApprovalIDs() {
		if asked[id] {
			continue
		}
		a, err := s.ext.Agents.Get(ctx, id)
		if err != nil || !a.Provisioned() || a.OwnerID != owner {
			continue
		}
		it := attentionItem{Key: approvalKey(a.ID), Kind: attentionKindSession, Source: firstNonBlank(a.DisplayName, a.Name),
			Text: sessionWaitingText, Link: s.agentPageHref(ctx, a), subject: focus.AgentSubject(a.ID)}
		it.card.agentID = a.ID
		out = append(out, it)
	}
	s.withNames(ctx, out)
	return out
}

// menuCount is the ☰ badge's count where the Asks queue is served — THE ONE
// OPEN COUNT — and false where it is not (the badge then counts the sidebar's
// waiting rows, ui.NavWaitingCount). A failed read is logged and counts what
// could be read.
func (s *Server) menuCount(ctx context.Context) (int, bool) {
	if s.ext.Attention == nil {
		return 0, false
	}
	n, err := s.asksPendingCount(ctx)
	if err != nil {
		s.logger.Printf("nav waiting: asks: %v", err)
	}
	return n, true
}

// awaitingApprovalIDs is every agent id AwaitingApproval holds true for now
// (the same ledger, pruned the same way), in id order.
func (s *Server) awaitingApprovalIDs() []int64 {
	l := &s.approvals
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	l.pruneLocked(s.now())
	seen := map[int64]bool{}
	for id := range l.blocked {
		seen[id] = true
	}
	for _, o := range l.owners {
		seen[o.agentID] = true
	}
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
