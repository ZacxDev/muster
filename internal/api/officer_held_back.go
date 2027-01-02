package api

import (
	"context"
	"strconv"
)

// What a trial run holds back (builtin held_back.go): the line its page says
// it in, and the sweep's expiry of what it held back for 14 days.

// officerHeldBackBatch bounds how many held-back items one read closes
// (officerLapseEvery apart); the next read takes the rest.
const officerHeldBackBatch = 200

// expireHeldBack closes what a trial run held back for 14 days
// (builtin.Store.ExpireHeldBack), for every owner. It tells nobody.
func (s *Server) expireHeldBack(sys context.Context) {
	n, err := s.officerStore.ExpireHeldBack(sys, s.officerNow(), officerHeldBackBatch)
	if err != nil {
		s.logger.Printf("officers: the items held back on a trial run could not be expired: %v", err)
		return
	}
	if n > 0 {
		s.logger.Printf("officers: %d item(s) held back on a trial run for 14 days expired", n)
	}
}

// officerHeldBackHTML is the head card's line on what v holds back while it
// is on a trial run; "" when it holds back nothing, when it is live, or when
// the count could not be read (logged).
func (s *Server) officerHeldBackHTML(ctx context.Context, sc officerScope, v declaredOfficerView) string {
	n, err := s.officerStore.HeldBack(ctx, sc.Owner, v.ID)
	if err != nil {
		s.logger.Printf("officers: count what %s holds back for its page: %v", v.ID, err)
		return ""
	}
	return heldBackHTML(n)
}

// heldBackHTML is that line for n items.
func heldBackHTML(n int) string {
	if n <= 0 {
		return ""
	}
	count := strconv.Itoa(n)
	words, rest := count+" problems held back", "you were not asked about them. Each is closed after 14 days."
	if n == 1 {
		words, rest = "1 problem held back", "you were not asked about it. It is closed after 14 days."
	}
	return `<p class="text-sm text-fg2" id="officer-held-back" data-held-back="` + count + `"><span class="font-semibold text-fg">` + words +
		`</span> while it is on a trial run: ` + rest + `</p>`
}
