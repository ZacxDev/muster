package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/attention"
)

// THE STALE-NOTIFICATION SWEEP (docs/push.md "When a notification is
// withdrawn").
//
// A withdrawal is a push like any other: a browser offline past the push
// service's TTL, a subscription made after it, or a push service that dropped
// it never closes the notification it was for. So when a muster page opens or
// comes back to the front, it asks its service worker to sweep
// (pwa.go, sw.js sweepStale): the worker lists the attention notifications it
// is showing and asks POST /api/push/stale-tags which of them are about
// something that is no longer open; it closes those.
//
// TWO DOORS, ONE HANDLER. The browser's worker asks through the session tier
// (POST /api/push/stale-tags, requireOperatorWrite); a paired phone, whose
// notifications no service worker can see, asks the same question when the
// app opens or comes to the front through the DEVICE tier (POST
// /api/device/push/stale-tags, requireDeviceToken, devices.go). Both run
// handlePushStaleTags under the caller's own principal: the session's user,
// or the device's owner (authz.ViaDevice). The device door is in
// /api/device/*, so the device credential still opens that tier only, and
// the shared hook token, which requireDeviceToken never compares, is
// refused there.
//
// 🔴 OWNER-SCOPED, AND IT CLOSES ONLY WHAT IT KNOWS IS SETTLED. Each tag is
// judged under the caller's own principal (row-level security) by
// attentionKeySettled — the same predicate attentionClear's re-check uses —
// and a tag it cannot judge (a waiting session's, any other family's) is
// never reported stale: a sweep can only ever close too little, never a
// notification about something still waiting.

const (
	pushStaleTagsPath = "/api/push/stale-tags"
	// maxStaleTags bounds one sweep's question.
	maxStaleTags = 64
)

// attentionKeySettled reports whether attention item key — read under ctx's
// principal — is known to be no longer open: settled is meaningful only when
// known. An ask is settled when it is not open or not there (its notification
// is on the owner's own device, so a read that finds nothing is an ask that is
// gone); an episode when it has ended or is not there. Any other key
// (a waiting session's, which can wait again under the same key) is not known.
func (s *Server) attentionKeySettled(ctx context.Context, key string) (settled, known bool) {
	if rest, ok := strings.CutPrefix(key, "ask-"); ok && s.ext.Attention != nil {
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != rest {
			return false, false
		}
		a, err := s.ext.Attention.Get(ctx, id)
		switch {
		case errors.Is(err, attention.ErrNotFound):
			return true, true
		case err != nil:
			return false, false
		}
		return a.Status != attention.Open, true
	}
	if id := episodeKeyID(key); id > 0 && s.ext.Episodes != nil {
		ep, found, err := s.ext.Episodes.Get(ctx, id)
		if err != nil {
			return false, false
		}
		return !found || !ep.EndedAt.IsZero(), true
	}
	return false, false
}

// handlePushStaleTags is POST /api/push/stale-tags {"tags": [...]}: of the
// notification tags the caller's service worker is showing, the ones about an
// attention item that is no longer open ({"stale": [...]}).
func (s *Server) handlePushStaleTags(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": `the body is {"tags": [notification tags]}`})
		return
	}
	stale := []string{}
	seen := map[string]bool{}
	for i, tag := range in.Tags {
		if i >= maxStaleTags {
			break
		}
		key, ok := strings.CutPrefix(tag, "attention-")
		if !ok || seen[tag] {
			continue
		}
		seen[tag] = true
		if settled, known := s.attentionKeySettled(r.Context(), key); known && settled {
			stale = append(stale, tag)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, map[string]any{"stale": stale})
}
