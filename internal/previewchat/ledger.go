package previewchat

// ledger.go — THE PER-PREVIEW DAILY CAP (MUSTER_PREVIEW_CHAT_DAILY_USD,
// default $1), enforced in muster's metering: a proxy Ledger
// (llmproxy.Caller.Ledger), the shape the chief sessions' budget has.
//
// 🔴 ONE LEDGER: the reservations are the chief sessions' own
// (chief_session_llm_reservations, through chiefusage), a preview's carrying
// its preview id and viewer; only the booked day is a preview's own table.
//
// Every model call reserves a PESSIMISTIC estimate of its cost before it is
// sent, under a per-preview advisory lock, so concurrent viewers cannot both
// take the last of a day:
//
//   - input: every body byte as a token, EXCEPT an image's base64, which is
//     counted as ImageTokens per image (a model is billed an image by its
//     pixels, not its bytes: a 4 MiB photo would otherwise reserve dollars);
//   - output: the request's max_tokens;
//   - each at the MODEL's rates: its catalogue list price × a margin, never
//     below a floor (Rates, the chief sessions' rule), so an expensive model on
//     the allowlist reserves what it costs.
//
// The reservation is replaced by the provider's billed cost when the response
// ends (Book), dropped when nothing was billed (Release), and lapses after
// ReservationTTL if its process died. The day is UTC.
//
// 🔴 THE CAP IS SHARED OUT, SO WATCHERS CANNOT LOCK THE OWNER OUT. Every
// viewer but the owner (each session share's holders, one viewer per share)
// together get at most WatchersShare of the day, and one share at most
// ViewerShare; the owner is bounded by the whole cap only, so whatever
// watchers do, the owner keeps at least 1 − WatchersShare of it. Watchers can
// still exhaust their share among themselves: two shares at their quarter
// leave a third share nothing that day.
//
// 🔴 WHAT HOLDS: at every admission, booked + reserved ≤ each applicable
// limit. A call billed above its own estimate is booked as billed, so a limit
// can be passed by that much; the next call is then refused.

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

// The cap's shares (see the header).
const (
	WatchersShare = 0.5
	ViewerShare   = 0.25
)

// Estimate bounds.
const (
	// FallbackUSDPerInputToken and FallbackUSDPerOutputToken price a model
	// whose rates are not known (no Rates, or the catalogue gave none): far
	// above an inexpensive model's, so it over-reserves.
	FallbackUSDPerInputToken  = 5e-6
	FallbackUSDPerOutputToken = 25e-6
	// ImageTokens is what one image is reserved as, in input tokens: above
	// what providers bill a full-size image.
	ImageTokens     = 3000
	MinOutputTokens = 256
	ReservationTTL  = 30 * time.Minute
	minReserveUSD   = 0.0001
)

// Ledger is one model call's view of its preview's cap on the proxy.
type Ledger struct {
	Budget   Budget
	Preview  string
	Viewer   string
	DailyUSD float64
	// InRate and OutRate are the model's USD per token (0: the fallbacks).
	InRate, OutRate float64
	// ImageBytes is how many of the body's bytes are images' base64, and
	// Images how many images there are: counted as ImageTokens each.
	ImageBytes, Images int
	// Refused is set when the cap refused the call.
	Refused bool
}

func (l *Ledger) rates() (float64, float64) {
	in, out := l.InRate, l.OutRate
	if !(in > 0) {
		in = FallbackUSDPerInputToken
	}
	if !(out > 0) {
		out = FallbackUSDPerOutputToken
	}
	return in, out
}

// room is what the cap leaves this viewer today, and which limit binds.
func (l *Ledger) room(sp chiefusage.PreviewSpend) (float64, string) {
	room, why := l.DailyUSD-sp.Spent-sp.Reserved, "preview"
	if l.Viewer != "owner" {
		if r := l.DailyUSD*WatchersShare - sp.WatchersSpent - sp.WatchersReserved; r < room {
			room, why = r, "watchers"
		}
		if r := l.DailyUSD*ViewerShare - sp.ViewerSpent - sp.ViewerReserved; r < room {
			room, why = r, "viewer"
		}
	}
	return room, why
}

// decide is THE cap decision for a body of bodyBytes asking for asked output
// tokens: the USD to reserve and the max_tokens to send, or a refusal.
func (l *Ledger) decide(sp chiefusage.PreviewSpend, bodyBytes int, asked int64, day time.Time) (float64, int64, string) {
	inRate, outRate := l.rates()
	room, why := l.room(sp)
	tokens := max(bodyBytes-l.ImageBytes, 0) + l.Images*ImageTokens
	in := float64(tokens) * inRate
	if room < in+MinOutputTokens*outRate {
		switch why {
		case "viewer":
			return 0, 0, fmt.Sprintf("this share's chat has spent its part of today's budget for this preview ($%.2f of $%.2f); "+
				"it resets at 00:00 UTC (UTC day %s); nothing was sent", l.DailyUSD*ViewerShare, l.DailyUSD, day.Format("2006-01-02"))
		case "watchers":
			return 0, 0, fmt.Sprintf("this preview's watchers have spent their part of today's budget ($%.2f of $%.2f); it resets "+
				"at 00:00 UTC (UTC day %s); nothing was sent", l.DailyUSD*WatchersShare, l.DailyUSD, day.Format("2006-01-02"))
		}
		return 0, 0, fmt.Sprintf("this preview's chat has spent $%.4f of today's $%.2f (MUSTER_PREVIEW_CHAT_DAILY_USD, UTC day %s; "+
			"it resets at 00:00 UTC); nothing was sent", sp.Spent, l.DailyUSD, day.Format("2006-01-02"))
	}
	want := asked
	if want <= 0 {
		want = MaxOutputTokens
	}
	if full := in + float64(want)*outRate; full <= room {
		return max(full, minReserveUSD), want, ""
	}
	cut := int64(math.Floor((room - in) / outRate))
	return max(in+float64(cut)*outRate, minReserveUSD), cut, ""
}

// Admit implements llmproxy.Ledger.
func (l *Ledger) Admit(ctx context.Context, req llmproxy.LedgerRequest) (llmproxy.LedgerAdmission, error) {
	var maxTok int64
	var refusal string
	id, err := l.Budget.ReservePreview(ctx, l.Preview, l.Viewer, req.Day, ReservationTTL, func(sp chiefusage.PreviewSpend) float64 {
		var amount float64
		amount, maxTok, refusal = l.decide(sp, req.BodyBytes, req.MaxTokens, req.Day)
		return amount
	})
	if err != nil {
		return llmproxy.LedgerAdmission{}, fmt.Errorf("preview chat: reserve: %w", err)
	}
	if refusal != "" {
		l.Refused = true
		return llmproxy.LedgerAdmission{Refusal: refusal}, nil
	}
	return llmproxy.LedgerAdmission{MaxTokens: maxTok, Ticket: id}, nil
}

// Book implements llmproxy.Ledger.
func (l *Ledger) Book(ctx context.Context, ticket any, u llmproxy.Usage) error {
	id, _ := ticket.(int64)
	return l.Budget.SettlePreview(ctx, id, chiefusage.PreviewUsage{Preview: l.Preview, Viewer: l.Viewer, Day: u.Day,
		Input: u.Input + u.CacheRead + u.CacheWrite, Output: u.Output, CostUSD: u.CostUSD, Estimated: u.Estimated})
}

// Release implements llmproxy.Ledger.
func (l *Ledger) Release(ctx context.Context, ticket any) {
	if id, _ := ticket.(int64); id > 0 {
		_ = l.Budget.Release(ctx, id)
	}
}
