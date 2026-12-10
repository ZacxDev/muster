package previewchat

// ledger.go — THE PER-PREVIEW DAILY CAP (MUSTER_PREVIEW_CHAT_DAILY_USD,
// default $1), enforced in muster's metering: a proxy Ledger
// (llmproxy.Caller.Ledger), the shape the chief sessions' budget has.
//
// Every model call reserves a PESSIMISTIC estimate of its cost before it is
// sent — every body byte as an input token and its max_tokens as output, at
// rates above any model this is meant to run on — under a per-preview
// advisory lock, so concurrent viewers of one preview cannot both take the
// last of its day. The reservation is replaced by the provider's billed cost
// when the response ends (Book), dropped when nothing was billed (Release),
// and lapses after ReservationTTL if its process died. When the day's room
// cannot pay for MinOutputTokens of output, the call is refused (a 400,
// nothing sent). The day is UTC.
//
// 🔴 ONE LEDGER: the reservations are the chief sessions' own
// (chief_session_llm_reservations, through chiefusage), a preview's carrying
// its preview id; only the booked day is a preview's own table.
//
// 🔴 WHAT HOLDS: at every admission, booked + reserved ≤ the cap. A call billed
// above its own estimate is booked as billed, so the cap can be passed by that
// much; the next call is then refused.
//
// The cap protects the minted key's own limit (MUSTER_PREVIEW_CHAT_KEY_LIMIT_USD)
// from one preview: the key's limit is the whole server's.

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/llmproxy"
)

// DefaultDailyUSD is MUSTER_PREVIEW_CHAT_DAILY_USD's default.
const DefaultDailyUSD = 1.0

// Estimate rates and bounds (see the header).
const (
	EstimateUSDPerInputToken  = 5e-6
	EstimateUSDPerOutputToken = 25e-6
	MinOutputTokens           = 256
	ReservationTTL            = 30 * time.Minute
	minReserveUSD             = 0.0001
)

// Ledger is one preview's cap on the proxy.
type Ledger struct {
	Budget   Budget
	Preview  string
	DailyUSD float64
}

// decide is THE cap decision for a body of bodyBytes asking for asked output
// tokens: the USD to reserve and the max_tokens to send, or a refusal.
func decide(daily float64, sp chiefusage.PreviewSpend, bodyBytes int, asked int64, day time.Time) (float64, int64, string) {
	room := daily - sp.Spent - sp.Reserved
	in := float64(bodyBytes) * EstimateUSDPerInputToken
	if room < in+MinOutputTokens*EstimateUSDPerOutputToken {
		return 0, 0, fmt.Sprintf("this preview's chat has spent $%.4f of today's $%.2f (MUSTER_PREVIEW_CHAT_DAILY_USD, UTC day %s; "+
			"it resets at 00:00 UTC); nothing was sent", sp.Spent, daily, day.Format("2006-01-02"))
	}
	want := asked
	if want <= 0 {
		want = MaxOutputTokens
	}
	if full := in + float64(want)*EstimateUSDPerOutputToken; full <= room {
		return max(full, minReserveUSD), want, ""
	}
	cut := int64(math.Floor((room - in) / EstimateUSDPerOutputToken))
	return max(in+float64(cut)*EstimateUSDPerOutputToken, minReserveUSD), cut, ""
}

// Admit implements llmproxy.Ledger.
func (l *Ledger) Admit(ctx context.Context, req llmproxy.LedgerRequest) (llmproxy.LedgerAdmission, error) {
	var maxTok int64
	var refusal string
	id, err := l.Budget.ReservePreview(ctx, l.Preview, req.Day, ReservationTTL, func(sp chiefusage.PreviewSpend) float64 {
		var amount float64
		amount, maxTok, refusal = decide(l.DailyUSD, sp, req.BodyBytes, req.MaxTokens, req.Day)
		return amount
	})
	if err != nil {
		return llmproxy.LedgerAdmission{}, fmt.Errorf("preview chat: reserve: %w", err)
	}
	if refusal != "" {
		return llmproxy.LedgerAdmission{Refusal: refusal}, nil
	}
	return llmproxy.LedgerAdmission{MaxTokens: maxTok, Ticket: id}, nil
}

// Book implements llmproxy.Ledger.
func (l *Ledger) Book(ctx context.Context, ticket any, u llmproxy.Usage) error {
	id, _ := ticket.(int64)
	return l.Budget.SettlePreview(ctx, id, chiefusage.PreviewUsage{Preview: l.Preview, Day: u.Day, Input: u.Input + u.CacheRead + u.CacheWrite,
		Output: u.Output, CostUSD: u.CostUSD, Estimated: u.Estimated})
}

// Release implements llmproxy.Ledger.
func (l *Ledger) Release(ctx context.Context, ticket any) {
	if id, _ := ticket.(int64); id > 0 {
		_ = l.Budget.Release(ctx, id)
	}
}
