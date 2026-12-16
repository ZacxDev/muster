package api

import (
	"net/http"
	"net/url"
	"strings"
)

// ---------------------------------------------------------------------------
// THE ASKS PAGE'S OLD ADDRESS, /attention (operator decision: the page and
// every page under it move to /asks). A link to the old address already lives
// where muster cannot reach it — a delivered notification's tap target, a
// bookmark, a doc, an agent's message — so it keeps working, for good:
//
//   - every GET under /attention (the page, an ask's page, an attachment, the
//     live fragments an open page re-reads) is answered 301 Moved Permanently
//     to the same address under /asks, the rest of the path and the query
//     kept (legacyAsksTarget). A redirect carries no fragment, so the browser
//     keeps the link's own (#ask-12, #draft-4): it lands on its card. An old
//     ?tab= is kept like any query: /asks itself sends it on to where that
//     tab now lives (asksTabDestination) — one rule, in one place.
//   - 🔴 THE 301 IS NOT CACHED (Cache-Control: no-store). A browser keeps an
//     uncached 301 indefinitely; if this release were rolled back, every
//     /attention link a browser had seen would still go to /asks — a 404 on
//     the older server. Uncached, each old link asks again.
//   - 🔴 A POST IS NEVER REDIRECTED: a 301 turns a form's POST into a GET and
//     drops its body. Every form route that existed at the old address is
//     still taken there, with the same door and the same handler, so a page
//     drawn before the move, and a service worker installed before it (its
//     notification's answer action posts to the ask's answer route), still
//     answer. legacyAttentionPosts is that list.
//
// The device actions (/api/device/actions/attention/…) and the status bar's
// summary (/api/attention/summary) are machine doors, not browser pages: they
// keep their addresses. So does a delivery lease's process name (deliveryBy),
// which is no address at all.
// ---------------------------------------------------------------------------

// legacyAttentionPath is the Asks page's old address.
const legacyAttentionPath = "/attention"

// legacyAsksTarget is where old address u now lives: the same path under
// attentionPath, its query kept.
func legacyAsksTarget(u *url.URL) string {
	to := attentionPath + strings.TrimPrefix(u.EscapedPath(), legacyAttentionPath)
	if u.RawQuery != "" {
		to += "?" + u.RawQuery
	}
	return to
}

// handleLegacyAttention is GET /attention and every GET under it: 301 to its
// /asks address (legacyAsksTarget), never cached.
func (s *Server) handleLegacyAttention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, legacyAsksTarget(r.URL), http.StatusMovedPermanently)
}

// registerLegacyAttentionRoutes registers the old address: its GETs'
// redirect, and every form route it had, each with the door and the handler
// its /asks route has — spelled one by one, so the route walks
// (provisioner_seam_test.go) resolve each handler. (The chief's slots card's
// Stop is registered beside its own route: its pattern must be literal.)
func (s *Server) registerLegacyAttentionRoutes(mux Mux) {
	mux.HandleFunc("GET "+legacyAttentionPath, s.requireSession(s.handleLegacyAttention))
	mux.HandleFunc("GET "+legacyAttentionPath+"/{rest...}", s.requireSession(s.handleLegacyAttention))
	mux.HandleFunc("POST "+legacyAttentionPath+"/asks/{id}/answer", s.requireOperatorWrite(s.handleAttentionAnswerForm))
	mux.HandleFunc("POST "+legacyAttentionPath+"/asks/{id}/cancel", s.requireOperatorWrite(s.handleAttentionCancelForm))
	mux.HandleFunc("POST "+legacyAttentionPath+"/asks/{id}/stepup/passkey/options", s.requireOperatorWrite(s.handleStepUpCardPasskeyOptions))
	mux.HandleFunc("POST "+legacyAttentionPath+"/asks/{id}/stepup/passkey/verify", s.requireOperatorWrite(s.handleStepUpCardPasskeyVerify))
	mux.HandleFunc("POST "+legacyAttentionPath+"/asks/{id}/redeliver", s.requireOperatorWrite(s.handleAttentionRedeliverForm))
	mux.HandleFunc("POST "+legacyAttentionPath+"/asks/{id}/job", s.requireOperatorWrite(s.handleHostJobNoticeAction))
	mux.HandleFunc("POST "+legacyAttentionPath+"/wakes/{id}/retry", s.requireOperatorWrite(s.handleSessionWakeRetry))
	mux.HandleFunc("POST "+legacyAttentionPath+"/opencode/answer", s.requireOperatorWrite(s.handleAttentionOpenCodeAnswer))
}
