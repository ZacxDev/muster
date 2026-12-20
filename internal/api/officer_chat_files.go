package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/uploads"
)

// ---------------------------------------------------------------------------
// A FILE ATTACHED IN A PERSON'S CHAT WITH AN EGRESS-LOCKED OFFICER
// (docs/uploads.md "An officer's chat").
//
//	GET /agent/officer/chat-files/{id}?chat=&exp=&sig=   the instance's fetch
//
// A file is sent as a line on muster's PUBLIC URL (uploads.AgentLine), and an
// officer's pod on Kubernetes reaches muster's connect port and nothing else
// (agentspec.claudeCodeNetworkFor) — its MCP tools and GitHub reads already go
// through it, on the instance's own token (MUSTER_HOOK_TOKEN in the pod). So
// for such an officer each line of a person's chat turn is rewritten, in the
// text the lane's CLI receives only, to a `curl` against that surface
// (officerChatFileLines), carrying a credential that names:
//
//   - THE ONE FILE: the HMAC covers its public id (uploads.Signer.ScopedQuery,
//     a domain of its own, so neither a public link's signature nor another
//     scope's verifies as it);
//   - THE ONE CHAT: the HMAC covers the chat's id, which names the person and
//     the officer (officers.OperatorChatID);
//   - A SHORT LIFE: officerChatFileTTL, or the upload's own expiry if sooner.
//
// The fetch (handleOfficerChatFile) is refused — one 404 for every refusal —
// unless the caller presents an officer instance's own token
// (requireRelayAgent, officerOf), the chat is THAT officer's chat with the
// person the chat id names, the calling instance holds that chat's lane now
// (its session, with a lane secret: a chat moved to another instance takes the
// credential's use with it), the signature verifies for that file and chat,
// it has not expired, and the upload is still that person's, unrevoked.
//
// ⚠ THE POD IS ONE TRUST DOMAIN. These checks hold at the HTTP layer: no
// credential opens another file, another chat's, or from another officer's
// or instance's token. Inside the pod, every chat lane of an instance runs as
// the same user in the same workspace (up to the instance's lane cap of
// people at once), so a file saved there is readable by the instance's other
// chat sessions, as their own working files are. Each file is saved under its
// chat and its id (officerChatFileDir), so two people's files never collide.
//
// 🔴 THE TRANSCRIPT KEEPS THE PUBLIC LINE. Only the gateway's copy of the turn
// is rewritten (officerChatLanes.Turn); the chat message muster records is
// the line as sent, so it draws as the same chip with Revoke as every other
// composer's — and no credential is ever drawn on screen.
//
// 🔴 FAIL CLOSED: only where the officer's instances cannot reach a public
// link AND do reach the connect surface (officerRuntime.chatFilesViaConnect)
// is anything rewritten or served; elsewhere the route answers 404 and the
// chat's paperclip stays as it was (muted for a locked officer with no path).
// Nothing here widens an officer's network.
// ---------------------------------------------------------------------------

// officerChatFilePath is the instance's fetch route, before the upload's id.
// It sits under /agent/officer, a prefix the connect listener already serves
// (ConnectSurfacePrefixes).
const officerChatFilePath = "/agent/officer/chat-files/"

// officerChatFileTTL is the longest a chat file's credential works: the turn
// it arrives in, with room for a slow fetch.
const officerChatFileTTL = time.Hour

// chatFilesReach reports whether a file attached in a person's chat can reach
// the officer's instances at all: by its public link, or through muster's
// connect surface. It is what the Chat tab's paperclip reads
// (officerChatAttach).
func (rt *officerRuntime) chatFilesReach() bool {
	return rt.reachPublic || rt.chatFilesViaConnect()
}

// chatFilesViaConnect reports whether a chat's files go to the officer's
// instances through the connect surface: they cannot reach a public link
// and do reach muster's connect port.
func (rt *officerRuntime) chatFilesViaConnect() bool {
	return !rt.reachPublic && rt.reachConnect
}

// officerChatFileDir is the directory, under the lane CLI's working
// directory, chat chatID's files are saved in. 🔴 PER CHAT, AND EACH FILE
// UNDER ITS OWN ID: a chat lane runs in the instance's shared workspace (ccd
// passes a chat turn no workdir of its own) beside the other people's chat
// lanes on that instance, so a bare `-o shot.png` from two people's chats
// would overwrite one another and could put one person's file in front of
// another's chat.
func officerChatFileDir(chatID string) string { return "files/" + chatID }

// officerChatFileLine is the line a locked instance is given for a file it
// fetches from inside its pod: name, type and size as uploads.AgentLine
// writes them, where it is saved (officerChatFileDir, then "<id>-<name>"),
// then the one command that saves it there — a curl against the connect
// surface, its address and the instance's own token read from the pod's
// environment (agentspec.EnvConnectURL, agentspec.EnvToken), never written
// into the text — with the scoped query q.
//
//	[attached: shot.png (image/png, 312 KB) — fetch it inside your pod into files/<chat>/<id>-shot.png with mkdir -p files/<chat> && curl -sSfo files/<chat>/<id>-shot.png -H "X-Muster-Token: $MUSTER_HOOK_TOKEN" "$MUSTER_CONNECT_URL/agent/officer/chat-files/<id>?chat=<chat>&exp=…&sig=…"]
//
// name must be a SafeName, chatID a valid chat id and publicID a public id:
// none of their alphabets holds a quote, `$`, `/` or space.
func officerChatFileLine(name, contentType string, size int64, chatID, publicID, q string) string {
	dir := officerChatFileDir(chatID)
	dst := dir + "/" + publicID + "-" + name
	return "[attached: " + name + " (" + contentType + ", " + uploads.HumanSize(size) + ") — " + officerChatFileMarker + " into " + dst +
		" with mkdir -p " + dir + " && curl -sSfo " + dst +
		` -H "X-Muster-Token: $` + agentspec.EnvToken + `" "$` + agentspec.EnvConnectURL + officerChatFilePath + publicID + "?chat=" + chatID + "&" + q + `"]`
}

// officerChatFileMarker is the words that open the fetch instruction of
// officerChatFileLine — what neutraliseChatFileLines keeps a person from
// typing.
const officerChatFileMarker = "fetch it inside your pod"

// typedMarker and typedToken are what a person's own typing of the marker and
// of the instance token's variable become (neutraliseChatFileLines).
const (
	typedMarker = "fetch it [typed in the chat, not from muster]"
	typedToken  = "MUSTER-HOOK-TOKEN(typed-in-chat)"
)

var (
	chatFileMarkerPattern = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(officerChatFileMarker))
	chatFileTokenPattern  = regexp.MustCompile(regexp.QuoteMeta(agentspec.EnvToken))
)

// neutraliseChatFileLines is text, a turn of a person's chat as typed, with
// every spelling of officerChatFileMarker (any case) and of the instance
// token's variable name (agentspec.EnvToken, with or without `$` or braces)
// broken, so a person cannot type a line that reads as muster's in-pod
// instruction or that has the officer send its own token: only
// officerChatFileLine, written after this, produces that shape. muster's own
// lines in the turn (uploads.AgentLine; the first-turn header) hold neither.
func neutraliseChatFileLines(text string) string {
	text = chatFileMarkerPattern.ReplaceAllLiteralString(text, typedMarker)
	return chatFileTokenPattern.ReplaceAllLiteralString(text, typedToken)
}

// officerChatFileLines is text, a turn of chat chatID with officer o, as the
// lane's CLI is given it. For a person's chat (not an HQ chat's), the
// person's text is first neutralised (neutraliseChatFileLines); then, where
// the chat's files go through the connect surface (chatFilesViaConnect),
// each attachment line naming a working link to a file of the chat's own
// person becomes officerChatFileLine with a credential for that file and that
// chat. Every other line is left as it is.
func (s *Server) officerChatFileLines(ctx context.Context, o officers.Officer, chatID, text string) string {
	user, ok := officers.OperatorChatUser(chatID)
	if !ok || officers.OperatorChatID(user, o.Owner, o.ID) != chatID {
		return text
	}
	text = neutraliseChatFileLines(text)
	rt, svc := s.officerRT, s.ext.Uploads
	if rt == nil || svc == nil || !rt.chatFilesViaConnect() {
		return text
	}
	refs := uploads.FindRefs(text)
	if len(refs) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	for _, ref := range refs {
		u, q, err := svc.Scope(ctx, ref, chatID, user, officerChatFileTTL)
		if err != nil {
			if !uploads.IsRefusal(err) {
				s.logger.Printf("officers: %s: chat %s: a file's line could not be scoped (left as sent): %v", o.ID, chatID, err)
			}
			continue
		}
		b.WriteString(text[last:ref.Start])
		b.WriteString(officerChatFileLine(uploads.SafeName(u.Filename), u.ContentType, u.Size, chatID, u.PublicID, q))
		last = ref.End
	}
	b.WriteString(text[last:])
	return b.String()
}

// handleOfficerChatFile is GET /agent/officer/chat-files/{id}?chat=&exp=&sig=:
// a locked officer instance fetching a file attached in a person's chat with
// it. Every refusal is one 404 (the reason is logged, never the signature).
func (s *Server) handleOfficerChatFile(w http.ResponseWriter, r *http.Request) {
	svc, rt := s.ext.Uploads, s.officerRT
	id := r.PathValue("id")
	refuse := func(why string) {
		if ok, n := s.uploadLimits.logRefusal(s.now()); ok {
			s.logger.Printf("officers: chat file %s refused: %s (%d more refused since the last line)", loggedID(id), why, n)
		}
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
	}
	if svc == nil || rt == nil || !rt.chatFilesViaConnect() {
		refuse("no chat files through the connect surface on this server")
		return
	}
	a, _ := agentFromContext(r.Context())
	o, _, ok := s.officerOf(a)
	if !ok {
		refuse("the caller is no officer's instance")
		return
	}
	q := r.URL.Query()
	chat := q.Get("chat")
	user, ok := officers.OperatorChatUser(chat)
	if len(q["chat"]) != 1 || !ok || officers.OperatorChatID(user, o.Owner, o.ID) != chat {
		refuse("the credential names no chat of the caller's officer")
		return
	}
	// The calling instance holds the chat's lane now: its session there,
	// with the lane secret muster keeps while it is that chat's home.
	octx := s.officerPrincipal(r.Context(), o.Owner)
	st, ok := s.ext.Agents.(chatLaneSecrets)
	if !ok {
		refuse("no chat lanes on this server")
		return
	}
	if secret, err := st.ChatLaneSecret(octx, a.ID, officers.ChatSessionKey(chat)); err != nil || secret == "" {
		refuse("the caller does not hold that chat's lane")
		return
	}
	f, err := svc.OpenScoped(r.Context(), id, chat, user, q)
	if err != nil {
		if uploads.IsRefusal(err) {
			refuse(err.Error())
			return
		}
		s.logger.Printf("officers: chat file %s could not be served: %v", loggedID(id), err)
		http.Error(w, "the file could not be read right now", http.StatusBadGateway)
		return
	}
	s.logger.Printf("officers: %s: instance %s fetched chat file %s", o.ID, a.Name, loggedID(id))
	serveUpload(w, f)
}
