package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/itemorigin"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// THE BUILT-IN OFFICER BACKEND'S ATTENTION SIDE (docs/officers-builtin.md)
//
//   - officerAsker raises a builtin officer's officer_ask_person as an
//     Attention ask to the officer's OWNER (muster's own: no agent waits on
//     its answer — the item does);
//   - RunOfficerAttentionSweep delivers HELD draft.refused items (filed past
//     their bound) once their officer is back under it, settles those asks
//     back onto their items (re-open on answer or withdrawal, escalate on
//     expiry), raises each escalated item's recipients' Attention asks once
//     per recipient, and carries an answer to one back to the officer (the
//     item re-opens).
//
// Both act through the store (internal/officers/builtin), whose rows are the
// truth, so they hold across a restart and across replicas.
// ---------------------------------------------------------------------------

// EnableOfficerStore turns on the built-in officer backend's store: the admin
// API (/api/officers/…, officer_admin.go) and the Attention sweep. Called by
// muster-server when MUSTER_OFFICERS is set — `[]` included, the empty
// roster — and there is a database; EnableOfficers takes the same store for
// the builtin officers it declares.
func (s *Server) EnableOfficerStore(store *builtin.Store) {
	s.officerStore = store
	// A plugin can now be bound to one of the store's officers
	// (plugin_outbound.go).
	s.linkPluginsToOfficers(store)
}

// OfficerStoreOn reports whether EnableOfficerStore was called.
func (s *Server) OfficerStoreOn() bool { return s.officerStore != nil }

// officerAskLabel is the Attention label of an ask or notice a builtin
// officer raises.
func officerAskLabel(o string) string { return "officer " + o }

// officerAsker is builtin.Asker over the attention store.
type officerAsker struct{ s *Server }

var _ builtin.Asker = officerAsker{}

// Raise implements builtin.Asker: the ask, as the officer's OWNER, with
// muster as its asker (nothing waits on its answer in a session: the sweep
// carries it to the item) and what it is about (officerItemContext), and the
// owner's devices told.
func (a officerAsker) Raise(ctx context.Context, o officers.Officer, about builtin.AskAbout, question, headline string, options []string, multi bool, timeout time.Duration,
	contract *officers.AskContract) (int64, error) {
	s := a.s
	if s.ext.Attention == nil {
		return 0, fmt.Errorf("%w: no attention store", officers.ErrHQUnavailable)
	}
	ask, err := s.ext.Attention.Create(s.attentionPrincipal(ctx, o.Owner), attention.New{
		Asker:    attention.Asker{System: true, Label: officerAskLabel(o.ID)},
		Question: question, Headline: headline, Options: options, Multi: multi, Timeout: timeout,
		Context: s.officerItemContext(ctx, o.Owner, o.ID, about),
		// the ask contract (officer_ask_contract.go): its why_now is the
		// ask's why; a warn-mode ask's problems are recorded instead
		// its snapshot was taken when it was checked (snapshotDefault)
		Why: contractWhy(contract), Contract: attentionContract(contract),
	})
	switch {
	case errors.Is(err, attention.ErrInvalid):
		return 0, officerDecision(http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, attention.ErrTooMany):
		return 0, officerDecision(http.StatusConflict, "too_many_asks", err.Error())
	case err != nil:
		return 0, err
	}
	// Where it was asked from: the bound caller's (itemorigin), never a
	// value from the call's arguments.
	if origin, ok := itemorigin.Resolve(ctx); ok {
		s.recordAskOrigin(s.attentionPrincipal(ctx, o.Owner), o.Owner, ask.ID, origin)
	}
	s.officerAskFiled(officerPushAsk, ask)
	return ask.ID, nil
}

// Withdraw implements builtin.Asker.
func (a officerAsker) Withdraw(ctx context.Context, o officers.Officer, id int64) {
	if _, err := a.s.cancelAsk(a.s.attentionPrincipal(ctx, o.Owner), id); err != nil && !errors.Is(err, attention.ErrNotOpen) {
		a.s.logger.Printf("officers: %s: withdraw ask %d after its item could not be set waiting: %v", o.ID, id, err)
	}
}

// officerDecision is the contract's decision: an *officers.HQError with a
// {code, error} body.
func officerDecision(status int, code, msg string) error {
	raw, _ := json.Marshal(map[string]string{"code": code, "error": msg})
	return &officers.HQError{Status: status, Body: raw}
}

// officerAttentionBatch bounds one sweep's asks and notices.
const officerAttentionBatch = 100

// DefaultOfficerAttentionSweep is how often the sweep runs.
const DefaultOfficerAttentionSweep = 15 * time.Second

// RunOfficerAttentionSweep runs SweepOfficerAttention every interval until
// ctx ends; nothing without the store.
func (s *Server) RunOfficerAttentionSweep(ctx context.Context, interval time.Duration) {
	if s.officerStore == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.SweepOfficerAttention(ctx)
		}
	}
}

// SweepOfficerAttention is one pass: every open ask on a waiting builtin
// item whose Attention ask has settled is recorded on the item (answered,
// withdrawn or expired) — re-opening it once none is open, escalating it on
// expiry — every escalated item's recipient not yet asked is raised an
// Attention ask, recorded once (NoticeRaised: a replica that loses the race
// withdraws its duplicate), and every settled escalation ask is carried back
// (settleOfficerEscalation). First, with or without the attention store,
// every HELD draft.refused item whose officer is back under the bound is
// delivered (promoteHeldRefusals), and every read-back its plugin will not
// answer is answered unknown (sweepReadbacks), and the post-metric reads
// are filed and the overdue ones settled missing (sweepPostMetrics), and
// what a trial run held back for 14 days is closed (expireHeldBack). Last,
// every item escalated and unanswered for 14 days lapses (lapseOfficerItem).
func (s *Server) SweepOfficerAttention(ctx context.Context) {
	if s.officerStore == nil {
		return
	}
	sys := authz.System(ctx)
	s.promoteHeldRefusals(sys)
	// Read-backs no plugin will answer (plugin_readbacks.go): with or
	// without the attention store, as the held refusals.
	s.sweepReadbacks(ctx, sys)
	// Post-metric reads to file and to settle missing (plugin_post_metrics.go):
	// likewise with or without the attention store.
	s.sweepPostMetrics(ctx, sys)
	lapse := s.officerLapseDue()
	// What a trial run held back for 14 days expires, silently
	// (builtin.ExpireHeldBack): likewise with or without the attention store.
	if lapse {
		s.expireHeldBack(sys)
	}
	if s.ext.Attention == nil {
		return
	}
	pageThrough(func(after int64) ([]builtin.OpenAsk, error) {
		return s.officerStore.OpenAsks(sys, after, officerAttentionBatch)
	},
		func(oa builtin.OpenAsk) int64 { return oa.Item }, s.settleOfficerAsk, "asks", s.logger.Printf)
	pageThrough(func(after int64) ([]builtin.DueNotice, error) {
		return s.officerStore.DueNotices(sys, after, officerAttentionBatch)
	},
		func(n builtin.DueNotice) int64 { return n.Item }, func(n builtin.DueNotice) { s.raiseOfficerNotice(ctx, sys, n) }, "escalations", s.logger.Printf)
	pageThrough(func(after int64) ([]builtin.OpenEscalation, error) {
		return s.officerStore.OpenEscalations(sys, after, officerAttentionBatch)
	}, func(e builtin.OpenEscalation) int64 { return e.Item }, func(e builtin.OpenEscalation) { s.settleOfficerEscalation(ctx, sys, e) },
		"escalation asks", s.logger.Printf)
	// An item escalated and unanswered for 14 days lapses (builtin.Lapse),
	// read every officerLapseEvery.
	// At most officerLapsesPerOwner of one owner's items lapse in one read,
	// so a backlog is spread across reads, never handed back at once.
	if lapse {
		pageThrough(func(after int64) ([]builtin.LapseCandidate, error) {
			return s.officerStore.LapseDue(sys, s.officerNow(), after, officerAttentionBatch)
		}, func(c builtin.LapseCandidate) int64 { return c.Item },
			lapsesCapped(func(c builtin.LapseCandidate) builtin.Lapsed { return s.lapseOfficerItem(ctx, sys, c) }),
			"unanswered escalations", s.logger.Printf)
	}
	// A host instance that never claimed its item (officer_unclaimed.go).
	s.sweepUnclaimedInstances(ctx)
}

// officerLapseEvery is how often the sweep reads the items due to lapse: the
// bound is 14 days, so a sweep every 15 s need not read them each time.
const officerLapseEvery = 10 * time.Minute

// officerLapsesPerOwner bounds how many of ONE owner's items a single read
// lapses (officerLapseEvery apart): a backlog that came due together — the
// items escalated before the lapse was deployed, 14 days after it — reaches
// its owner a few at a time, never all in one sweep.
const officerLapsesPerOwner = 5

// lapsedAttentionAskRefusal is attention_ask's refusal from built-in officer
// o's instance (c; host: its host's mirrored session, which names no
// instance, so every item the officer holds is read) while it holds an item
// whose question lapsed (builtin.Store.AttentionAskRefusal): "" for none. An
// unreadable store refuses too (fail closed): the ask would otherwise be the
// very bypass the rule closes.
func (s *Server) lapsedAttentionAskRefusal(ctx context.Context, c toolCaller, o officers.Officer, host bool) string {
	if s.officerStore == nil {
		return ""
	}
	instance := ""
	if !host && c.agent != nil {
		instance = c.agent.Name
	}
	text, err := s.officerStore.AttentionAskRefusal(s.officerPrincipal(ctx, o.Owner), o.Owner, o.ID, instance, s.officerNow())
	if err != nil {
		s.logger.Printf("officers: %s: attention_ask: its held items could not be read: %v", o.ID, err)
		return toolErr("the question could not be filed")
	}
	if text != "" {
		return toolErr("%s (%s)", text, builtin.AskedAgainCode)
	}
	return ""
}

// lapsesCapped is one read's per-candidate step: lapse (lapseOfficerItem)
// each candidate until officerLapsesPerOwner of its owner's items have lapsed
// in this read; the rest of that owner's are left due for the next read. A
// candidate that did not lapse (stale, or an error) does not count.
func lapsesCapped(lapse func(builtin.LapseCandidate) builtin.Lapsed) func(builtin.LapseCandidate) {
	lapsed := map[int64]int{}
	return func(c builtin.LapseCandidate) {
		if lapsed[c.Owner] >= officerLapsesPerOwner {
			return
		}
		if lapse(c) != builtin.LapseStale {
			lapsed[c.Owner]++
		}
	}
}

// officerLapseDue reports whether this sweep reads the items due to lapse (the
// first sweep does), and if so moves the next read officerLapseEvery on, on
// the officers' clock (officerNow).
func (s *Server) officerLapseDue() bool {
	now := s.officerNow()
	s.officerLapseMu.Lock()
	defer s.officerLapseMu.Unlock()
	if now.Before(s.officerLapseNext) {
		return false
	}
	s.officerLapseNext = now.Add(officerLapseEvery)
	return true
}

// lapseOfficerItem lapses candidate c (builtin.Store.Lapse): settled by its
// no-answer default when its owner's own escalation ask's snapshot applies
// one (escalationDefault: THE rule SettleEscalation's caller reads), else
// sent back to its officer to ask again once, or closed for good; every
// escalation ask still open is withdrawn.
func (s *Server) lapseOfficerItem(ctx, sys context.Context, c builtin.LapseCandidate) builtin.Lapsed {
	def := ""
	if c.OwnerAsk > 0 {
		a, err := s.ext.Attention.Get(s.attentionPrincipal(ctx, c.Owner), c.OwnerAsk)
		switch {
		case errors.Is(err, attention.ErrNotFound):
		case err != nil:
			s.logger.Printf("officers: %s: item %d: its escalation ask %d could not be read before its lapse: %v", c.Officer, c.Item, c.OwnerAsk, err)
			return builtin.LapseStale
		default:
			def = escalationDefault(a, c.Owner, c.Owner)
		}
	}
	got, withdraw, err := s.officerStore.Lapse(sys, c.Owner, c.Item, c.OwnerAsk, def, s.officerNow())
	if err != nil {
		s.logger.Printf("officers: %s: item %d: lapse after 14 days unanswered: %v", c.Officer, c.Item, err)
		return builtin.LapseStale
	}
	switch got {
	case builtin.LapseReopened:
		s.logger.Printf("officers: %s: item %d: unanswered for 14 days, sent back to the officer to ask again once", c.Officer, c.Item)
	case builtin.LapseClosed:
		s.logger.Printf("officers: %s: item %d: unanswered for 14 days, closed", c.Officer, c.Item)
	case builtin.LapseDefaulted:
		s.logger.Printf("officers: %s: item %d: unanswered for 14 days, settled by its no-answer default", c.Officer, c.Item)
	}
	for _, w := range withdraw {
		if _, err := s.cancelAsk(s.attentionPrincipal(ctx, w.Recipient), w.AttentionID); err != nil && !errors.Is(err, attention.ErrNotOpen) {
			s.logger.Printf("officers: %s: item %d: withdraw user %d's escalation ask %d after its lapse: %v", w.Officer, w.Item, w.Recipient, w.AttentionID, err)
		}
	}
	return got
}

// officerAttentionPages bounds the pages one sweep reads of each kind
// (officerAttentionBatch items a page).
const officerAttentionPages = 50

// pageThrough reads page after page (each a page of items above the last
// one's id) and handles every row, until a page holds fewer than a batch of
// items or officerAttentionPages pages are read. Paging is what keeps rows
// that are still waiting (an ask nobody has answered yet) from crowding
// settled ones out of every sweep.
func pageThrough[T any](read func(after int64) ([]T, error), item func(T) int64, handle func(T), what string, logf func(string, ...any)) {
	var after int64
	for page := 0; page < officerAttentionPages; page++ {
		rows, err := read(after)
		if err != nil {
			logf("officers: the built-in %s could not be read: %v", what, err)
			return
		}
		items := map[int64]bool{}
		for _, r := range rows {
			handle(r)
			items[item(r)] = true
			if id := item(r); id > after {
				after = id
			}
		}
		if len(items) < officerAttentionBatch {
			return
		}
	}
}

// settleOfficerAsk carries open ask oa's settled Attention ask back onto its
// item (ResolveAsk); still open: nothing.
func (s *Server) settleOfficerAsk(oa builtin.OpenAsk) {
	ctx := context.Background()
	a, err := s.ext.Attention.Get(s.attentionPrincipal(ctx, oa.Owner), oa.AskID)
	status, answer := "", ""
	switch {
	case errors.Is(err, attention.ErrNotFound):
		status = builtin.AskWithdrawn // gone from the owner's asks: nothing will answer it
	case err != nil:
		s.logger.Printf("officers: %s: item %d: ask %d could not be read: %v", oa.Officer, oa.Item, oa.AskID, err)
		return
	case a.Status == attention.Answered || a.Status == attention.AnsweredInSession:
		status, answer = builtin.AskAnswered, a.Answer
	case a.Status == attention.Cancelled:
		status = builtin.AskWithdrawn
	case a.Status == attention.Expired:
		status = builtin.AskExpired
	default:
		return // still open
	}
	got, err := s.officerStore.ResolveAsk(s.officerPrincipal(ctx, oa.Owner), oa.Owner, oa.Item, oa.AskID, status, answer, s.officerNow())
	if err != nil {
		s.logger.Printf("officers: %s: item %d: record ask %d (%s): %v", oa.Officer, oa.Item, oa.AskID, status, err)
		return
	}
	switch got {
	case builtin.Reopened:
		s.logger.Printf("officers: %s: item %d re-opened: its owner's ask %d was %s", oa.Officer, oa.Item, oa.AskID, status)
	case builtin.Escalated:
		s.logger.Printf("officers: %s: item %d escalated: its ask %d to the owner expired unanswered", oa.Officer, oa.Item, oa.AskID)
	}
}

// settleOfficerEscalation carries recipient e's settled escalation ask back
// to its item: an ANSWER re-opens the item for the officer with the answer on
// it, and the other recipients' asks are withdrawn; a dismissal or expiry
// only records it settled (the item stays escalated). Still open: nothing.
func (s *Server) settleOfficerEscalation(ctx, sys context.Context, e builtin.OpenEscalation) {
	rctx := s.attentionPrincipal(ctx, e.Recipient)
	a, err := s.ext.Attention.Get(rctx, e.AttentionID)
	answered, answer := false, ""
	switch {
	case errors.Is(err, attention.ErrNotFound):
	case err != nil:
		s.logger.Printf("officers: %s: item %d: escalation ask %d could not be read: %v", e.Officer, e.Item, e.AttentionID, err)
		return
	case a.Status == attention.Answered || a.Status == attention.AnsweredInSession:
		answered, answer = true, a.Answer
	case a.Status == attention.Open:
		return
	}
	// an EXPIRED decision escalation whose own snapshot applies its
	// no-answer default (what its card showed) — the owner's own ask only —
	// is settled with it, unless the override is off now (SettleEscalation)
	expiredDefault := ""
	if err == nil {
		expiredDefault = escalationDefault(a, e.Recipient, e.Owner)
	}
	got, withdraw, err := s.officerStore.SettleEscalation(sys, e.Owner, e.Item, e.Recipient, e.AttentionID, answered, answer, expiredDefault, s.officerNow())
	if err != nil {
		s.logger.Printf("officers: %s: item %d: record escalation ask %d: %v", e.Officer, e.Item, e.AttentionID, err)
		return
	}
	switch {
	case got == builtin.EscalationReopened:
		s.logger.Printf("officers: %s: item %d sent back to the officer: user %d answered its escalation", e.Officer, e.Item, e.Recipient)
	case got == builtin.EscalationDropped:
		s.logger.Printf("officers: %s: item %d closed with nothing done: user %d chose to drop it", e.Officer, e.Item, e.Recipient)
	case answered:
		s.logger.Printf("officers: %s: item %d: user %d answered its escalation, but the item could not be re-opened (no longer escalated, or another live item holds its subject); the answer is recorded on the escalation only", e.Officer, e.Item, e.Recipient)
	}
	for _, w := range withdraw {
		if _, err := s.cancelAsk(s.attentionPrincipal(ctx, w.Recipient), w.AttentionID); err != nil && !errors.Is(err, attention.ErrNotOpen) {
			s.logger.Printf("officers: %s: item %d: withdraw user %d's escalation ask %d: %v", w.Officer, w.Item, w.Recipient, w.AttentionID, err)
		}
	}
}

// raiseOfficerNotice raises escalation n as an Attention ask to its
// recipient and records it; the loser of a race withdraws its copy.
//
// 🔴 THE SEND-TIME HALF OF THE ONE ESCALATION RULE (Q1): a recipient outside
// the officer's reach, read NOW (escalationReachesNow — the same reach the
// write doors refuse against), is not asked: its notice is given up
// (NoticeAbandoned) with one log line naming the officer, the item and the
// recipient id, never the item's text. That covers an escalate_to id stored
// before the write-time rule, and a member who left the team after the
// officer was saved. The owner is always in the reach, so the owner's own
// notice is raised as with an empty escalate_to. A reach that cannot be read
// raises nothing this sweep; the next sweep tries again.
func (s *Server) raiseOfficerNotice(ctx, sys context.Context, n builtin.DueNotice) {
	ok, err := s.escalationReachesNow(sys, n.Owner, n.Recipient)
	if err != nil {
		s.logger.Printf("officers: %s: item %d: the escalation to user %d is held: its officer's reach could not be read: %v", n.Officer, n.Item, n.Recipient, err)
		return
	}
	if !ok {
		s.logger.Printf("officers: %s: item %d: the escalation to user %d is dropped: that user cannot see the officer", n.Officer, n.Item, n.Recipient)
		if aerr := s.officerStore.NoticeAbandoned(sys, n.Owner, n.Item, n.Recipient); aerr != nil {
			s.logger.Printf("officers: %s: item %d: give up the escalation to user %d: %v", n.Officer, n.Item, n.Recipient, aerr)
		}
		return
	}
	rctx := s.attentionPrincipal(ctx, n.Recipient)
	nw := officerNoticeAsk(n, officerNoticeContext(s.officerItemContext(ctx, n.Owner, n.Officer, n.About()), n))
	// a contract escalation (a re-ask included) takes its own no-answer
	// snapshot as it is raised — what its card shows and what its expiry
	// applies (settleOfficerEscalation) — and counts as a contract ask
	if e := n.Escalation; e != nil && e.Contract != nil {
		cc := *e.Contract
		s.snapshotDefault(ctx, n.Owner, n.Officer, &cc, nw.Timeout)
		recipientSnapshot(&cc, n.Recipient, n.Owner)
		nw.Contract = attentionContract(&cc)
	}
	a, err := s.ext.Attention.Create(rctx, nw)
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, attention.ErrInvalid) || errors.As(err, &pg) && pg.Code == "23503":
		// Never raisable (no such user to ask, or a text Attention refuses):
		// given up for good, so it cannot hold the queue or retry for ever.
		s.logger.Printf("officers: %s: item %d: the escalation to user %d cannot be raised and is given up: %v", n.Officer, n.Item, n.Recipient, err)
		if aerr := s.officerStore.NoticeAbandoned(sys, n.Owner, n.Item, n.Recipient); aerr != nil {
			s.logger.Printf("officers: %s: item %d: give up the escalation to user %d: %v", n.Officer, n.Item, n.Recipient, aerr)
		}
		return
	case err != nil:
		s.logger.Printf("officers: %s: item %d: the escalation to user %d could not be raised: %v", n.Officer, n.Item, n.Recipient, err)
		return
	}
	won, err := s.officerStore.NoticeRaised(sys, n.Owner, n.Item, n.Recipient, a.ID)
	if err != nil || !won {
		if _, cerr := s.cancelAsk(rctx, a.ID); cerr != nil && !errors.Is(cerr, attention.ErrNotOpen) {
			s.logger.Printf("officers: %s: item %d: withdraw a duplicate escalation notice %d: %v", n.Officer, n.Item, a.ID, cerr)
		}
		if err != nil {
			s.logger.Printf("officers: %s: item %d: record the escalation notice to user %d: %v", n.Officer, n.Item, n.Recipient, err)
		}
		return
	}
	if n.Recipient == n.Owner {
		// Where the escalating call was made, recorded on the owner's own
		// notice only (builtin.noticesFor): the ask's origin_* (0185).
		s.recordAskOrigin(rctx, n.Owner, a.ID, n.Origin)
	}
	if nw.Contract != nil {
		// filed: its officer's clock starts at its first contract ask
		s.markContractShown(ctx, n.Owner, n.Officer)
	}
	s.officerAskFiled(officerPushEscalation, a)
}

// recordAskOrigin writes origin o (the officer tool dispatcher's bound
// caller's, internal/itemorigin) on owner's ask askID it just raised
// (builtin.Store.SetAskOrigin), logging a failure: the ask stands, and its
// "Show session" then opens the instance's session as a whole.
func (s *Server) recordAskOrigin(ctx context.Context, owner, askID int64, o itemorigin.Origin) {
	if o.AgentID <= 0 || s.officerStore == nil {
		return
	}
	if err := s.officerStore.SetAskOrigin(ctx, owner, askID, o); err != nil {
		s.logger.Printf("officers: record where ask %d was made: %v", askID, err)
	}
}

// officerNoticeAsk is escalation notice n's Attention ask, with c (what it
// is about: officerItemContext, as its recipient may see it).
//
// 🔴 THE QUESTION IS THE OFFICER'S OWN (officers.EscalationAsk, required on
// officer_complete): the card's headline and the push text, with its why, its
// answer labels and its references as the ask's own parts. Which officer and
// item it is, and what answering does, are NOT in it: the asker names the
// officer, the item's ids are the context's (behind the card's ⓘ), the
// mechanics are the card's line under its buttons (c.Escalated), and the
// officer's summary is folded under "More from <officer>" (c.More).
//
// An item escalated before 0206 carries no question (n.Escalation nil): its
// ask asks officers.FallbackEscalationQuestion, with the summary's first
// line as its why.
func officerNoticeAsk(n builtin.DueNotice, c *attention.ItemContext) attention.New {
	nw := attention.New{Asker: attention.Asker{System: true, Label: officerAskLabel(n.Officer)}}
	sum := strings.TrimSpace(n.Summary)
	if e := n.Escalation; e != nil {
		nw.Question, nw.Options, nw.Refs = e.Question, e.Options, e.Refs
		nw.Multi = e.Multi && len(e.Options) > 0
		if w := strings.TrimSpace(e.Why); w != "" {
			nw.Why = &attention.AskWhy{Text: cutRunes(w, attention.MaxWhyRunes)}
		}
		// 🔴 AN ESCALATION THAT MET THE ASK CONTRACT (officers.EscalationAsk.
		// Contract): its decision line heads the card, its detail (when it
		// has one) is the question, and the rest is the ask's contract.
		if c := e.Contract; c != nil {
			nw.Headline, nw.Question = c.Decision, orStr(c.Detail, c.Decision)
			nw.Contract = attentionContract(c)
		}
	} else {
		nw.Question = officers.FallbackEscalationQuestion
		if first, _, _ := strings.Cut(sum, "\n"); strings.TrimSpace(first) != "" {
			nw.Why = &attention.AskWhy{Text: cutRunes(strings.TrimSpace(first), officers.MaxEscalationWhyRunes)}
		}
	}
	if c != nil {
		cc := *c
		cc.Escalated, cc.More = true, sum
		if e := n.Escalation; e != nil {
			cc.Closes = append([]string(nil), e.DropOn...)
		}
		nw.Context = &cc
	}
	return nw
}

// contractWhy is the why of an ask that met the contract (its why_now), nil
// for none.
func contractWhy(c *officers.AskContract) *attention.AskWhy {
	if c == nil {
		return nil
	}
	return &attention.AskWhy{Text: c.WhyNow}
}

// officerNow is the officer runtime's clock, or time.Now without one.
func (s *Server) officerNow() time.Time {
	if s.officerRT != nil {
		return s.officerRT.clock()
	}
	return time.Now()
}
