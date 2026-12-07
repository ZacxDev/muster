package api

import (
	"context"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
)

// ---------------------------------------------------------------------------
// ATTACHING FILES IN THE CHIEF'S CHAT (docs/uploads.md, "The chief's chat").
//
// The chief's chat form draws the composer's own paperclip (ui attach.go, on
// the form's elements), posting to the SAME route (POST /uploads) into the
// SAME store, and its Send appends the SAME line (uploads.AgentLine: a short
// description and a muster-signed link) to the message — so the chief gets a
// file exactly as an agent sent one from its Terminal view does, and fetches it
// with the same `curl` from wherever it runs. Nothing here stores or serves a
// file, and nothing here checks a sent message: as on an agent's composer, the
// signed link in the line is the capability, and the send doors take a message
// carrying one as they take any other.
//
// 🔴 THE ONE DELIBERATE DIFFERENCE FROM AN AGENT'S COMPOSER: only the chief's
// own owner is drawn the paperclip (ownsChief, chiefAttach). A team's chief is
// a room every member of the team reads, so a file put in front of it is put
// in front of all of them; its chat draws no paperclip for anyone, nor does
// anyone else's view of a person's chief.
//
// A guest account never reaches any of this: POST /uploads and every chief
// route are outside guestRoutes (refuseGuestElsewhere answers them 404).
// ---------------------------------------------------------------------------

// ownsChief reports whether the request's principal is a's own owner: a
// person (not a team, not a guest, not the all-seeing system), whose user id is
// a's owner id. A member of a team on the team's chief is not.
func ownsChief(ctx context.Context, a agents.Agent) bool {
	p, ok := authz.From(ctx)
	return ok && !p.All() && !p.Team && !p.Guest && p.UserID > 0 && a.OwnerID == p.UserID
}

// chiefAttach is the chief chat form's paperclip (ui.AgentDetailView.Upload,
// UploadOff) for a's chat as the request's principal sees it: the composer's
// upload route (uploadPath, the one predicate every composer reads) for the
// chief's owner, and none for anyone else. off: the feature is off on this
// server, so the owner's form draws the muted paperclip.
func (s *Server) chiefAttach(ctx context.Context, a agents.Agent) (path string, off bool) {
	if !ownsChief(ctx, a) {
		return "", false
	}
	path = s.uploadPath()
	return path, path == ""
}
