package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/ZacxDev/muster/internal/attention"
)

// AN ASK ANSWERED FROM ITS NOTIFICATION'S BUTTON (docs/push.md "Answering
// from the notification").
//
// The browser's service worker (web/static/sw.js answerFromShade) posts a
// pressed option to THE ask's own answer route, POST /asks/asks/{id}/answer
// — the Attention view's, behind the same session, the same origin check and
// the same answerAsk — with pushAnswerHeader set, and reads back one word of
// JSON instead of a page: what to replace the notification with.
//
// 🔴 THE ROUTE RE-CHECKS WHAT THE NOTIFICATION DREW. A button is drawn only for
// an ask askAnswersByTap passes (push_kinds.go); a press is answered only if
// it STILL passes, for the person pressing it, and only with one of the ask's
// own options exactly. So a step-up card, a proposal, a dispatch approval, a
// team's ask or another owner's is never decided from a notification, whatever
// a worker posts.

// pushAnswerHeader marks the service worker's post.
const pushAnswerHeader = "X-Muster-Push-Answer"

// The states a push answer reports (sw.js SHADE_TEXT says each).
const (
	pushAnswerAnswered = "answered"
	pushAnswerAlready  = "already_answered"
	pushAnswerExpired  = "expired"
	pushAnswerClosed   = "closed"
	pushAnswerOpenIt   = "open_it" // it must be answered on its own page
	pushAnswerGone     = "gone"    // no such ask of the presser's
	pushAnswerInvalid  = "invalid" // not one of its options
	pushAnswerFailed   = "failed"
)

func pushAnswerRequest(r *http.Request) bool { return r.Header.Get(pushAnswerHeader) == "1" }

// handlePushAnswer answers ask id from a notification's button (above).
func (s *Server) handlePushAnswer(w http.ResponseWriter, r *http.Request, id int64) {
	ctx := r.Context()
	reply := func(code int, state string) {
		w.Header().Set("Cache-Control", "no-store")
		s.writeJSON(w, code, map[string]any{"state": state, "id": strconv.FormatInt(id, 10)})
	}
	owner := requestOwner(ctx)
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil {
		if errors.Is(err, attention.ErrNotFound) {
			reply(http.StatusNotFound, pushAnswerGone)
			return
		}
		s.logger.Printf("attention: push answer %d: %v", id, err)
		reply(http.StatusInternalServerError, pushAnswerFailed)
		return
	}
	// Another owner's — a team's included — is answered exactly as one that
	// does not exist: nothing about it is told.
	if !askHasPage(a, owner) {
		reply(http.StatusNotFound, pushAnswerGone)
		return
	}
	if a.Status != attention.Open {
		reply(http.StatusConflict, pushAnswerClosedState(a.Status))
		return
	}
	if !askAnswersByTap(a, owner) {
		reply(http.StatusConflict, pushAnswerOpenIt)
		return
	}
	answer, tapped := answerFromForm(r)
	if !tapped || !isOneOf(answer, a.Options) {
		reply(http.StatusBadRequest, pushAnswerInvalid)
		return
	}
	// Its channel (migration 0255): a browser notification's own button.
	if _, err := s.answerAsk(attention.WithAnswerChannel(withOptionTap(ctx), attention.ChannelWebShade), id, answer); err != nil {
		if errors.Is(err, attention.ErrNotOpen) {
			// Settled between the read and the answer: say how.
			if cur, gerr := s.ext.Attention.Get(ctx, id); gerr == nil {
				reply(http.StatusConflict, pushAnswerClosedState(cur.Status))
				return
			}
			reply(http.StatusConflict, pushAnswerClosed)
			return
		}
		if attentionErrCode(err) == http.StatusInternalServerError {
			s.logger.Printf("attention: push answer %d: %v", id, err)
		}
		reply(attentionErrCode(err), pushAnswerFailed)
		return
	}
	reply(http.StatusOK, pushAnswerAnswered)
}

// pushAnswerClosedState is a settled ask's state as a push answer says it.
func pushAnswerClosedState(st attention.Status) string {
	switch st {
	case attention.Answered, attention.AnsweredInSession:
		return pushAnswerAlready
	case attention.Expired:
		return pushAnswerExpired
	}
	return pushAnswerClosed
}

func isOneOf(s string, in []string) bool {
	for _, o := range in {
		if o == s {
			return true
		}
	}
	return false
}
