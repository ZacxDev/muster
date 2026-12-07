package api

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE SLIDING STEP-UP WINDOW: a browser session's step-up ACTION that SUCCEEDED
// — a gate that admits through stepup.Admit; an interactive terminal attach is
// gated but is not one (below) — resets its window to a full stepup.Window from
// that action (never past stepup.MaxAge of its last real sign-in or confirm). internal/stepup holds the
// rule and the record; this file is where a request's session is keyed and
// where "succeeded" is decided.
//
// 🔴 ONE PLACE DECIDES SUCCESS: THE RESPONSE STATUS. Every step-up gate admits
// through stepup.Admit, which only NOTES the action on the request's
// stepup.Session. withStepUpSlide commits that note when the response is
// decided with a status below 400 (the first WriteHeader or Write) or, for a
// handler that wrote nothing, when it returns. A refused request (403 +
// X-Muster-Step-Up) never admitted; an action that failed answers 4xx/5xx and
// is not committed.
//
// 🔴 AN INTERACTIVE ATTACH NEVER SLIDES. The terminal sockets are gated with
// stepup.Fresh, not Admit: the page re-attaches by itself (on load, on a
// reconnect, on a back-forward restore), so an idle open tab would otherwise
// keep its session fresh up to the cap (audit round 1).
//
// ⚠ A 3xx IS SUCCESS, so a successful form post that redirects (the usual
// post-redirect-get) slides. A refusal answered to a navigation with a
// redirect must call stepup.Abandon first: the shared refusal helpers do
// (mirrorRefuse, attentionFormFailed, the send queue's refuse closures); a new
// one must too, or answer with a 4xx page.
//
// 🔴 THE KEY IS THE SESSION, NEVER THE USER: the GoTrue session id, or in
// password mode a hash of the session cookie (stepUpSessionKey). A confirm
// mints a new session, so it starts a new record.
//
// The answer to a committed action carries X-Muster-Fresh-For (milliseconds of
// freshness left, as the confirm routes' fresh_for), so a page's "Confirm it's
// you" dialog learns of the slide without a reload (ui.StepUpFormScript).
// ---------------------------------------------------------------------------

// StepUpFreshForHeader names the response header a committed step-up action
// carries: how many milliseconds the session now stays fresh (one spelling,
// the page script's: ui.StepUpFreshForHeader).
const StepUpFreshForHeader = ui.StepUpFreshForHeader

// stepUpCookieKey keys a password-mode session by its cookie value: hashed, so
// the record never holds a credential.
func stepUpCookieKey(cookie string) string {
	if cookie == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("muster-stepup-slide\x00" + cookie))
	return "pw:" + hex.EncodeToString(sum[:])
}

// stepUpGoTrueKey keys a GoTrue session by its session id ("" when the token
// names none: such a session slides nothing).
func stepUpGoTrueKey(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	return "gt:" + sessionID
}

// withStepUpSlide runs next with the request's stepup.Session on its context
// (keyed key) and commits the step-up action it admitted once the response
// shows success. ctx is the session layer's context (it carries the sign-in
// time); next is called with it.
func (s *Server) withStepUpSlide(w http.ResponseWriter, r *http.Request, key string, next func(http.ResponseWriter, *http.Request)) {
	if key == "" {
		next(w, r)
		return
	}
	sess := stepup.NewSession(&s.stepUpActivity, key)
	ctx := stepup.WithSession(r.Context(), sess)
	sw := &stepUpSlideWriter{ResponseWriter: w, sess: sess, ctx: ctx, now: s.stepUpNow}
	next(sw, r.WithContext(ctx))
	sw.finish()
}

// stepUpSlideWriter decides a request's success at its first status.
type stepUpSlideWriter struct {
	http.ResponseWriter
	sess *stepup.Session
	ctx  context.Context
	now  func() time.Time

	decided, failed bool
}

// decide settles the request at status code: an admitted action is committed
// when it is below 400, and the answer then says how long the session stays
// fresh.
func (w *stepUpSlideWriter) decide(code int) {
	if w.decided {
		return
	}
	w.decided = true
	if code >= http.StatusBadRequest {
		w.failed = true
		return
	}
	if w.sess.Commit() {
		left := stepup.FreshUntil(w.ctx).Sub(w.now()).Milliseconds()
		w.Header().Set(StepUpFreshForHeader, strconv.FormatInt(max(0, left), 10))
	}
}

// finish settles a handler that wrote nothing (an implicit 200), and commits an
// action admitted after a successful status was already written.
func (w *stepUpSlideWriter) finish() {
	if !w.decided {
		w.decide(http.StatusOK)
		return
	}
	if !w.failed {
		w.sess.Commit()
	}
}

func (w *stepUpSlideWriter) WriteHeader(code int) {
	w.decide(code)
	w.ResponseWriter.WriteHeader(code)
}

func (w *stepUpSlideWriter) Write(b []byte) (int, error) {
	w.decide(http.StatusOK)
	return w.ResponseWriter.Write(b)
}

// Flush keeps a streaming handler's bare w.(http.Flusher) assertion working.
func (w *stepUpSlideWriter) Flush() {
	w.decide(http.StatusOK)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack keeps a socket upgrade working (coder/websocket asserts it).
func (w *stepUpSlideWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.decide(http.StatusSwitchingProtocols)
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *stepUpSlideWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
