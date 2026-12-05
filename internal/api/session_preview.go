package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A SHARED SESSION'S PREVIEWS (migration 0213; docs/previews.md "Previews of a
// shared session"). A session share's holder — the anonymous holder of a
// read-only link, or the guest a full-access link bound to — gets the owner's
// Preview button and panel, for the shared window only, on the OWNER's viewer
// plugin. Its hand-off code carries the share (plugins.HandoffIn.Share): the
// gateway then sets a share cookie bound to that share and window (never an
// owner cookie), and refuses a read share's Open on an offer and its Close.
//
// The gateway pulls (plugins pull; muster never calls out): POST
// /plugin/v1/shares/check answers which of the shares it holds are still
// live, and nothing else — muster records nothing a plugin reports. What the
// owner's audit log gets is muster's own: a row for each preview hand-off it
// mints for a link's holder (sessionshare.ActionGuestPreviewHandoff).
// ---------------------------------------------------------------------------

// sharesCheckPath is the gateway's liveness pull.
const sharesCheckPath = "/plugin/v1/shares/check"

func (s *Server) registerSessionPreviewRoutes(mux Mux) {
	mux.HandleFunc("POST "+sessionshare.Prefix+"{token}/preview-handoff", s.requireSessionLink(s.handleSessionLinkPreviewHandoff))
	mux.HandleFunc("POST "+sharedPath+"/{id}/preview-handoff", s.requireOperatorWrite(s.handleSharedPreviewHandoff))
	mux.HandleFunc("POST "+sharesCheckPath, s.requirePluginOriginsOn(s.requirePluginToken(s.handleSharesCheck, plugins.CapViewer)))
}

// viewerPluginsOf is the owner's live viewer plugins, read under the system
// scope (plugins.PGStore.ViewerPluginsOf) for a share's holder, who is not
// the owner; nil without plugins or MUSTER_PLUGIN_ORIGINS.
func (s *Server) viewerPluginsOf(ctx context.Context, owner int64) []plugins.Plugin {
	vp, ok := s.ext.Plugins.(interface {
		ViewerPluginsOf(context.Context, int64) ([]plugins.Plugin, error)
	})
	if !ok || len(s.ext.PluginOrigins) == 0 {
		return nil
	}
	all, err := vp.ViewerPluginsOf(ctx, owner)
	if err != nil {
		s.logger.Printf("session share: the owner's viewer plugins: %v", err)
		return nil
	}
	var out []plugins.Plugin
	for _, p := range all {
		if p.Origin == nil || p.EntryURL == nil {
			continue
		}
		if _, err := plugins.ValidViewerLink(s.ext.PluginOrigins, *p.Origin, *p.EntryURL); err != nil {
			continue
		}
		out = append(out, p)
	}
	return out
}

// sharePreviewChips is a share's Preview button and panel (the owner's own,
// previews only, minting at mintPath), and the frame-src it needs; nil and ""
// when the owner has no live viewer plugin.
func (s *Server) sharePreviewChips(ctx context.Context, l sessionshare.Share, e mirror.SessionView, mintPath string) (*ui.PluginChips, string) {
	vp := s.viewerPluginsOf(ctx, l.OwnerID)
	if len(vp) == 0 {
		return nil, ""
	}
	c := pluginChips(vp, e, false, 0, false, 0, 0, 0)
	c.MintPath, c.Owner = mintPath, 0
	return c, viewerFrameSrc(vp)
}

// handleSessionLinkPreviewHandoff is POST /w/{token}/preview-handoff
// {plugin}: a read-only link's holder's hand-off.
func (s *Server) handleSessionLinkPreviewHandoff(w http.ResponseWriter, r *http.Request) {
	l, _ := sessionLinkOf(r.Context())
	s.mintSharePreview(w, r, l)
}

// handleSharedPreviewHandoff is POST /shared/{id}/preview-handoff {plugin}: a
// full-access grant's person's hand-off.
func (s *Server) handleSharedPreviewHandoff(w http.ResponseWriter, r *http.Request) {
	g, ok := s.grantOfRequest(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.mintSharePreview(w, r, g)
}

// mintSharePreview mints a SHARE hand-off (purpose share_view, never an
// owner's "view": plugins.PurposeShareView) for share l's window on the
// owner's viewer plugin the body names, carrying the share; the target is the
// share's, whatever the body says.
func (s *Server) mintSharePreview(w http.ResponseWriter, r *http.Request, l sessionshare.Share) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Plugin int64 `json:"plugin"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || in.Plugin <= 0 {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": PluginHandoffMintBody})
		return
	}
	ms, ok := s.ext.Plugins.(interface {
		MintShareHandoff(context.Context, int64, int64, plugins.HandoffIn, time.Time) (string, plugins.Plugin, error)
	})
	if !ok || len(s.ext.PluginOrigins) == 0 {
		http.NotFound(w, r)
		return
	}
	code, p, err := ms.MintShareHandoff(r.Context(), l.OwnerID, in.Plugin, plugins.HandoffIn{
		Target:  plugins.HandoffTarget{Mirror: &plugins.MirrorTarget{Host: l.Host, Session: l.Session, Window: l.Window}},
		Origins: s.ext.PluginOrigins,
		Share:   &plugins.HandoffShare{ID: l.ID, Role: string(l.Kind)},
	}, s.now())
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrHandoffRateLimited):
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many previews opened just now; wait a minute"})
		return
	case errors.Is(err, plugins.ErrNotFound), errors.Is(err, plugins.ErrViewerOriginRetired):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "previews are not set up for this session"})
		return
	default:
		s.logger.Printf("session share: mint a preview hand-off through link %d: %v", l.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the preview could not be opened"})
		return
	}
	u, err := url.Parse(*p.EntryURL)
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the plugin's entry URL does not parse"})
		return
	}
	u.RawQuery = url.Values{"muster_code": {code}, "muster_plugin": {strconv.FormatInt(p.ID, 10)}}.Encode()
	// 🔴 muster's OWN record of the hand-off, as the owner's audit row, before
	// the holder gets it: a code whose row could not be written is never
	// handed out (it expires unspent).
	if err := s.ext.SessionShares.AuditGuest(r.Context(), l.ID, l.RedeemedBy, sessionshare.ActionGuestPreviewHandoff,
		map[string]any{"plugin": p.ID}); err != nil {
		s.logger.Printf("session share: audit a preview hand-off through link %d: %v", l.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the preview could not be opened"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"url": u.String()})
}

// sharesCheckIn is the gateway's ask.
type sharesCheckIn struct {
	Shares []int64 `json:"shares"`
}

// handleSharesCheck is POST /plugin/v1/shares/check: which of the shares the
// gateway names are live and the token's owner's (row-level security: the
// plugin acts as its owner). At most 500 shares. It writes nothing.
func (s *Server) handleSharesCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in sharesCheckIn
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil || len(in.Shares) > 500 {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": `the body is {"shares": [ids]}`})
		return
	}
	if s.ext.SessionShares == nil {
		s.writeJSON(w, http.StatusOK, map[string]any{"live": []int64{}})
		return
	}
	live, err := s.ext.SessionShares.LiveOwnedAmong(r.Context(), in.Shares)
	if err != nil {
		s.logger.Printf("session share: a gateway's check: %v", err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "retry shortly"})
		return
	}
	out := make([]int64, 0, len(live))
	for id := range live {
		out = append(out, id)
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"live": out})
}
