package api

import (
	"context"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/uploads"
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
// file; it decides who may put one in front of the chief.
//
// 🔴 THE OWNER, AND THE OWNER'S OWN FILES. A line names an upload by its id and
// carries a link anyone holding it can fetch, so the chief's send doors check
// every line a message carries (chiefAttachRefusal):
//
//   - the sender must be the chief's own owner — a person's own chief, typed
//     by that person. A member of a team typing into the team's chief, or
//     anyone else, is refused: the team's chief is read by every member, and
//     its chat draws no paperclip (chiefAttach);
//   - each upload the message names must be the SENDER's (the uploads table's
//     row-level security answers that: another user's id reads as not found),
//     and not revoked. A line copied from someone else's message is refused,
//     so no-one can hand the chief a file they could not have attached.
//
// A guest account never reaches any of this: POST /uploads and every chief
// route are outside guestRoutes (refuseGuestElsewhere answers them 404).
//
// The check is ONE function, called by every door that takes a line the
// chief's owner typed (the three that pass ownerTypedBy):
// TestEveryOwnerChatDoorChecksAttachments pins the set both ways.
// ---------------------------------------------------------------------------

// The chief's send doors' refusals of an attachment: muster's own sentences,
// shown by the page as they are.
const (
	ChiefAttachNotOwner = "Only the chief's owner can attach files to its chat, so nothing was sent."
	ChiefAttachNotYours = "That attachment is not one of your files, so nothing was sent. Attach it again with the paperclip."
)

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

// chiefAttachRefusal is why a message text to agent a must not be sent, or
// "": the text carries attachment lines (uploads.FindRefs), a is a chief, and
// either the sender is not its owner or a line names an upload that is not
// the sender's own live one. A text with no line, or to any other agent, is
// never refused here.
func (s *Server) chiefAttachRefusal(ctx context.Context, a agents.Agent, text string) string {
	refs := uploads.FindRefs(text)
	if len(refs) == 0 || !s.isChiefAgent(ctx, a) {
		return ""
	}
	if !ownsChief(ctx, a) {
		return ChiefAttachNotOwner
	}
	svc := s.ext.Uploads
	if svc == nil {
		return ChiefAttachNotYours
	}
	for _, r := range refs {
		u, err := svc.Store.Get(ctx, r.PublicID)
		if err != nil || u.Revoked() {
			return ChiefAttachNotYours
		}
	}
	return ""
}
