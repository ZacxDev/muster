package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/uploads"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S DRAFT, AS A draft_media PHONE DRAWS IT (push.CapDraftMedia;
// phone_decisions.go, phoneView; docs/push.md "Buttons on the phone").
//
//   GET /api/device/decisions/{id}
//     → {id, draft, body, body_sha256, media: [{sha256, content_type, size}]}
//   GET /api/device/decisions/{id}/media/{sha256}
//     → the image's bytes
//
// {id} is a PHONE DECISION CARD's ask id — the push's `ask.id` — never a
// draft's: the card is the thing the phone was shown, and the draft is read
// through it.
//
// 🔴 WHO: the device tier only (requireDeviceToken: a paired phone's mdv_
// credential, nothing else), acting as the phone's owner under row-level
// security — a card or a draft of another owner's is not found — and never a
// team's principal (no card is filed for a team's officer).
//
// 🔴 WHAT: only a draft that has an OPEN phone decision card, and only while
// the draft is still exactly what the card binds: pending, its text's sha256
// the card's body_sha256 and its media's the card's media_sha256, every medium
// uploaded. A decided, expired or withdrawn card, or a draft edited or
// re-uploaded since, is refused (409): the phone then draws the review
// fallback, never an Approve.
//
// 🔴 WHICH BYTES: a medium is named by its sha256, which must be one of the
// card's; it must be an image (the phone draws no video, and a card with one
// is never filed for a phone); and the bytes read from the object store are
// hashed again and served only when they hash to that sha256 — so what the
// phone draws, hashes and signs is what the approval binds.
//
// Inert like every served upload (uploads.SetServeHeaders: nosniff, a
// sandbox CSP, private, no-store). Read-only: nothing is recorded or decided
// here; the Approve is the signed ask action (device_actions.go), carrying
// the hashes the phone drew (ShownDraft).
// ---------------------------------------------------------------------------

const (
	deviceDecisionPath       = deviceAPIPrefix + "/decisions/{id}"
	deviceDecisionRoute      = "GET " + deviceDecisionPath
	deviceDecisionMediaRoute = "GET " + deviceDecisionPath + "/media/{sha256}"
)

// The refusals of the decision routes (the JSON body's `error`).
const (
	PhoneDecisionNotFound = "no such card on this phone"
	PhoneDecisionClosed   = "this card is no longer open"
	PhoneDecisionChanged  = "this draft changed since its notification: open its card to review it"
)

// phoneImageTypes are the media a phone draws: the outbound image types
// (plugins.MediaTypes), never a video.
var phoneImageTypes = []string{"image/jpeg", "image/png", "image/webp"}

var mediaSHA256Path = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Server) registerDeviceDecisionRoutes(mux Mux) {
	mux.HandleFunc(deviceDecisionRoute, s.requireDeviceToken(s.handleDeviceDecision))
	mux.HandleFunc(deviceDecisionMediaRoute, s.requireDeviceToken(s.handleDeviceDecisionMedia))
}

// phoneDecisionDraft is the open phone decision card {id} names and its
// draft, when the draft is still what the card binds; otherwise the status
// and refusal to answer with.
func (s *Server) phoneDecisionDraft(ctx context.Context, r *http.Request) (attention.Ask, plugins.Draft, int, string) {
	id, ok := askIDParam(r)
	p, signed := authz.From(ctx)
	if !ok || !signed || p.Via != authz.ViaDevice || p.Team || s.ext.Attention == nil || s.ext.Plugins == nil {
		return attention.Ask{}, plugins.Draft{}, http.StatusNotFound, PhoneDecisionNotFound
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Owner != p.UserID || a.PhoneDecision == nil || a.PhoneDecision.Kind != phoneDecideDraft {
		return attention.Ask{}, plugins.Draft{}, http.StatusNotFound, PhoneDecisionNotFound
	}
	if a.Status != attention.Open {
		return attention.Ask{}, plugins.Draft{}, http.StatusConflict, PhoneDecisionClosed
	}
	pd := a.PhoneDecision
	draftID, err := strconv.ParseInt(pd.Subject, 10, 64)
	if err != nil || draftID <= 0 {
		return attention.Ask{}, plugins.Draft{}, http.StatusNotFound, PhoneDecisionNotFound
	}
	c, err := s.ext.Plugins.DraftCard(ctx, draftID)
	if err != nil {
		return attention.Ask{}, plugins.Draft{}, http.StatusNotFound, PhoneDecisionNotFound
	}
	d := c.Draft
	if d.Officer == nil || d.Status != plugins.DraftPending || len(d.MissingMedia()) > 0 ||
		sha256Hex(d.Body) != pd.BodySHA256 || !slices.Equal(d.MediaSHA256(), nonNil(pd.MediaSHA256)) {
		return attention.Ask{}, plugins.Draft{}, http.StatusConflict, PhoneDecisionChanged
	}
	return a, d, 0, ""
}

// handleDeviceDecision is GET /api/device/decisions/{id}: the card's draft,
// whole — its text and what each medium is.
func (s *Server) handleDeviceDecision(w http.ResponseWriter, r *http.Request) {
	a, d, code, why := s.phoneDecisionDraft(r.Context(), r)
	if code != 0 {
		s.writeJSON(w, code, map[string]any{"error": why})
		return
	}
	media := make([]map[string]any, 0, len(d.MediaRefs))
	for _, ref := range d.MediaRefs {
		m, _ := d.MediaFor(ref) // every ref has bytes: phoneDecisionDraft checked
		media = append(media, map[string]any{"sha256": m.SHA256, "content_type": m.ContentType, "size": m.Size})
	}
	w.Header().Set("Cache-Control", "private, no-store")
	s.writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "draft": d.ID, "body": d.Body,
		"body_sha256": a.PhoneDecision.BodySHA256, "media": media})
}

// handleDeviceDecisionMedia is GET /api/device/decisions/{id}/media/{sha256}:
// one of the card's images, served only when its bytes hash to {sha256}.
func (s *Server) handleDeviceDecisionMedia(w http.ResponseWriter, r *http.Request) {
	a, d, code, why := s.phoneDecisionDraft(r.Context(), r)
	if code != 0 {
		s.writeJSON(w, code, map[string]any{"error": why})
		return
	}
	sum := r.PathValue("sha256")
	if !mediaSHA256Path.MatchString(sum) || !slices.Contains(a.PhoneDecision.MediaSHA256, sum) {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "that image is not on this card"})
		return
	}
	var m plugins.DraftMedia
	for _, ref := range d.MediaRefs {
		if x, ok := d.MediaFor(ref); ok && x.SHA256 == sum {
			m = x
			break
		}
	}
	if !slices.Contains(phoneImageTypes, m.ContentType) {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "the phone is shown a draft's images only"})
		return
	}
	if s.ext.Uploads == nil || s.ext.Uploads.Objects == nil {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "this server stores no media"})
		return
	}
	body, _, err := s.ext.Uploads.Objects.Get(r.Context(), m.Key)
	if err != nil {
		s.logger.Printf("devices: card %d's image of draft %d: %v", a.ID, d.ID, err)
		s.writeJSON(w, http.StatusBadGateway, map[string]any{"error": "the image could not be read right now"})
		return
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, plugins.MaxImageBytes+1))
	if err != nil {
		s.writeJSON(w, http.StatusBadGateway, map[string]any{"error": "the image could not be read right now"})
		return
	}
	got := sha256.Sum256(data)
	if len(data) > plugins.MaxImageBytes || hex.EncodeToString(got[:]) != sum {
		// 🔴 The stored bytes are not the ones the card binds: never served.
		s.logger.Printf("devices: card %d's image of draft %d does not hash to the card's sha256: not served", a.ID, d.ID)
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": PhoneDecisionChanged})
		return
	}
	uploads.SetServeHeaders(w.Header(), m.ContentType, m.Ref, int64(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
