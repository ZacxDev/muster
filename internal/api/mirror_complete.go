package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE COMPOSER MENU'S DATA (ui.MirrorCompletePath): what a mirrored window's
// message bar offers after `/`. Where it comes from is the window's runtime's
// (mirror.RuntimeSpec.Menu): for Claude Code its built-in commands, and the
// commands and skills the window's host reports — user, plugin and the window's
// PROJECT; for opencode the list its host read from opencode; for Codex the skills
// its host found, typed with `$`; for a runtime with no list, nothing.
//
// 🔴 OWNER-SCOPED LIKE EVERY MIRROR ROUTE: the window is resolved through
// mirrorEntry — the request principal's hosts only — so another user's host,
// and a window its own host does not list, are a 404, and the plugin keys its
// lookup on the same principal again. Only the host's owner ever sees what that
// host reports.
//
// 🔴 IT ALWAYS ANSWERS WITH THE RUNTIME'S BUILT-INS. A host that cannot say — an older
// muster-mirror, an offline host, one that timed out — is not an error to the
// page: a runtime's built-in commands are still its menu, and Note says why nothing of
// the host's is in it.
//
// The page draws every string as TEXT. encoding/json escapes `<`, `>` and `&`
// as well, so even a page that mishandled it could not be handed markup.
// ---------------------------------------------------------------------------

// mirrorCatalog is the plugin's catalog request, when the plugin has one.
// *mirror.Service does; a Mirror without it (an older test double) is a
// plugin whose hosts report nothing, and the menu is the built-ins.
type mirrorCatalog interface {
	CatalogWindow(ctx context.Context, host, session, window string) (mirror.Catalog, error)
}

// composerMenu is the route's answer.
type composerMenu struct {
	Commands []mirror.CatalogEntry `json:"commands"`
	// Host: the host's own catalog is in it (not the built-ins alone).
	Host bool `json:"host"`
	// Truncated: the host's catalog was cut to the wire's bounds.
	Truncated bool `json:"truncated,omitempty"`
	// Note says why the host's commands are missing, or else the runtime's own
	// word on its menu (mirror.RuntimeSpec.MenuNote).
	Note string `json:"note,omitempty"`
	// Sigil is what an entry is typed with, when it is not `/`.
	Sigil string `json:"sigil,omitempty"`
}

// The notes the menu shows under a built-ins-only list.
const (
	composerMenuNoteOld     = "Built-in commands only: this host's muster-mirror does not report its skills or commands — upgrade it."
	composerMenuNoteOffline = "Built-in commands only: the host is offline."
	composerMenuNoteFailed  = "Built-in commands only: the host did not send its skills or commands."
)

// composerMenuNote is note for a window of r: one with no built-in commands
// has no list to call one.
func composerMenuNote(r mirror.RuntimeSpec, note string) string {
	if rest, ok := strings.CutPrefix(note, "Built-in commands only: "); ok && len(r.BuiltinMenu) == 0 {
		return "No commands to show: " + rest
	}
	return note
}

func (s *Server) registerMirrorCompleteRoutes(mux Mux) {
	mux.HandleFunc("GET "+ui.MirrorCompletePath, s.requireSession(s.handleMirrorComplete))
}

// handleMirrorComplete is GET ui.MirrorCompletePath?host=…&session=…[&window=…].
func (s *Server) handleMirrorComplete(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	h, e, listed, _, ok := s.mirrorEntry(r, q.Get("host"), q.Get("session"), q.Get("window"))
	if !ok || !listed {
		http.NotFound(w, r)
		return
	}
	var host mirror.Catalog
	out := composerMenu{}
	runtime := e.MenuSpec()
	cat, can := s.ext.Mirror.(mirrorCatalog)
	switch {
	case !runtime.HasMenu():
	case !h.Online:
		out.Note = composerMenuNoteOffline
	case !can:
		out.Note = composerMenuNoteOld
	default:
		c, err := cat.CatalogWindow(r.Context(), h.Host, e.Session, e.Window)
		switch {
		case err == nil:
			host = c
		case errors.Is(err, mirror.ErrCatalogUnsupported):
			out.Note = composerMenuNoteOld
		case errors.Is(err, mirror.ErrHostOffline):
			out.Note = composerMenuNoteOffline
		default:
			s.logger.Printf("mirror: composer menu of %s/%s%s: %v", h.Host, e.Session, e.Window, err)
			out.Note = composerMenuNoteFailed
		}
	}
	menu, fromHost := runtime.Menu(host)
	switch {
	case !runtime.HasMenu():
	case out.Note != "":
	case !fromHost:
		// A catalog of another runtime: a host that predates this one's, or a
		// pane whose agent changed since the window was listed.
		out.Note = composerMenuNoteOld
	default:
		out.Host, out.Note = true, runtime.MenuNote
	}
	out.Sigil = runtime.MenuSigil
	out.Note = composerMenuNote(runtime, out.Note)
	out.Commands, out.Truncated = menu.Commands, menu.Truncated
	if out.Commands == nil {
		out.Commands = []mirror.CatalogEntry{}
	}
	// The owner's own host content: never kept by a shared cache.
	w.Header().Set("Cache-Control", "private, no-store")
	s.writeJSON(w, http.StatusOK, out)
}
