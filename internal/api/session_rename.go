package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionname"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// RENAMING A SESSION (docs/focus.md#a-sessions-name): ONE WRITER PER KIND.
//
// muster owns session names. A person renames a session from its page (POST
// /sessions/name for a mirrored session, session_names.go; POST
// /agents/{id}/name for an agent, agents.go), and the chief renames one with
// session_rename. 🔴 ALL THREE GO THROUGH renameMirror / renameAgent, the only
// callers of Focus.SetManualName and Agents.SetDisplayName in this package
// (TestTheRenameWritersAreLedgered): the name's validation, the "unchanged
// Save is not a rename" rule and the sidebar's nudge live there once, so the
// page and the chief cannot disagree about what a rename stores.
//
// 🔴 OWNERSHIP IS THE CALLER'S RESOLUTION, NOT A PREDICATE HERE. Each caller
// finds the session through the reads its principal is allowed: the routes
// through mirrorEntry and Agents.Get under the person's request (team agents
// refused by teamAgentGate first), the chief through its owner's own online
// windows (mirrorFocusEntryFor) and Agents.Get under its turn's principal —
// which, for a turn started from the owner's browser chat, carries the
// owner's team memberships, so a team's agent is refused there by
// memberOnTeamAgent (renameTargetFor), as teamAgentGate refuses it on the
// route. A team's chief is not offered the tool (personChiefOnly): no person
// renames a team's agent from a page either. The tool alone also keeps the
// chief's label off every session and never renames the chief
// (chiefRenameRefusal).
// ---------------------------------------------------------------------------

// renameResult is what one rename did: the session's name (the one name
// rule, internal/sessionname) before and after it, and whether anything was
// stored.
type renameResult struct {
	Before, After sessionname.Name
	Stored        bool
}

// errNoConversation refuses a rename of a mirrored window with no
// conversation muster can see (a shell, an older muster-mirror): the name is
// the conversation's, so there is nothing to name.
var errNoConversation = errors.New("this window has no conversation muster can name yet")

// renameKeeps reports whether typed is exactly the AUTOMATIC name n the
// session is called by now — a Save of the prefilled dialog, or the chief
// re-titling a session already called by that title. 🔴 SAVING THE NAME IT
// ALREADY HAS CHANGES NOTHING: storing it would make an automatic name the
// person's, which nothing could then hand back. Compared as typed (trimmed)
// FIRST, before any cleaning: an automatic name may be longer than a typed
// one may be (a task's whole first line), and saving it unchanged is still no
// rename, not a refusal of its length.
func renameKeeps(n sessionname.Name, typed string) bool {
	if n.Source == sessionname.SourceManual || !n.Human() {
		return false
	}
	if typed = strings.TrimSpace(typed); typed == n.Text {
		return true
	}
	clean, err := focus.CleanName(typed)
	return err == nil && clean == n.Text
}

// renameMirror renames mirrored window e's CONVERSATION to name ("" hands it
// back to its automatic name): the one writer of a mirrored session's manual
// name. focus.ErrBadName for a name that is not 1 to 60 characters,
// errNoConversation for a window with none.
func (s *Server) renameMirror(ctx context.Context, e mirror.SessionView, name string) (renameResult, error) {
	key := e.SessionKey()
	if key == "" {
		return renameResult{}, errNoConversation
	}
	before := s.mirrorName(ctx, e)
	res := renameResult{Before: before, After: before}
	if renameKeeps(before, name) {
		return res, nil
	}
	if _, err := s.ext.Focus.SetManualName(ctx, focus.MirrorSubject(key), name); err != nil {
		return res, err
	}
	res.After, res.Stored = s.mirrorName(ctx, e), true
	// Every open sidebar and switcher of the owner's re-reads (the page that
	// posted is also answered in place, name_drift.go).
	s.broadcast(ctx, EventAgentChanged, "")
	return res, nil
}

// renameAgent renames agent a to name ("" hands it back to its slug and its
// automatic name): the one writer of an agent's display name. The name is
// cleaned as a mirrored session's is (focus.CleanName: one line, at most
// focus.MaxNameRunes, the rename dialog's maxlength) — focus.ErrBadName
// otherwise. Answers the agent as it is now.
func (s *Server) renameAgent(ctx context.Context, a agents.Agent, name string) (renameResult, agents.Agent, error) {
	before := s.agentName(ctx, a)
	res := renameResult{Before: before, After: before}
	if renameKeeps(before, name) {
		return res, a, nil
	}
	if name = strings.TrimSpace(name); name != "" {
		var err error
		if name, err = focus.CleanName(name); err != nil {
			return res, a, err
		}
	}
	renamed, err := s.ext.Agents.SetDisplayName(ctx, a.ID, name)
	if err != nil {
		return res, a, err
	}
	res.After, res.Stored = s.agentName(ctx, renamed), true
	s.broadcast(ctx, EventAgentChanged, renamed.Name)
	return res, renamed, nil
}

// ---------------------------------------------------------------------------
// session_rename {session, name?}: the chief renames one of its owner's
// sessions. 🔴 IT APPLIES, NO CARD (operator decision): a name is the owner's
// own label and sends nothing anywhere. The answer carries the previous name;
// renaming back to it sets it as a MANUAL name (there is no undo that gives
// an automatic name back). Chief-only, a PERSON's chief's
// only, on MCP; offered with the focus store, as session_context is.
// ---------------------------------------------------------------------------

const sessionRenameToolName = "session_rename"

// chiefRenameAuditAction is the audit_log action of a rename the chief made.
const chiefRenameAuditAction = "chief.session.rename"

func sessionRenameToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: sessionRenameToolName,
		Description: "Rename one of your owner's sessions — a mirrored session or one of their agents. muster owns session names: " +
			"the name you set is what the sidebar, the switcher and every page call the session, exactly as your owner's own " +
			"Rename… sets it. It is applied at once: no card. session is the session's key as the subject: line of a message " +
			"your owner sent from that session's view names it, or an id from fleet_list or focus_search (mirror:<key>, " +
			"agent:<id>), or agent:<name>. name is the new name, 1 to 60 characters; leave it out to re-title the session from " +
			"its current focus title, when that is fit to be a name. Answers the previous name and the new one: tell your owner " +
			"both. Renaming back to the previous name sets it as a manual name, like any rename. Not for the chief itself, and " +
			"no session may be named \"" + ChiefDisplayName + "\": that label is how muster finds the chief. Never tell your owner to use Claude Code's /rename: muster does " +
			"not read it.",
		Parameters: objSchema(map[string]any{
			"session": strProp("The session's key: the subject: line's value, a fleet_list id (mirror:<key>, agent:<id>), or agent:<name>."),
			"name":    strProp("The new name (1 to 60 characters). Leave it out to re-title the session from its current focus title."),
		}, "session")}
}

// The tool's refusals.
const (
	sessionRenameArgs      = "arguments are {session, name?}"
	sessionRenameNoSession = "session is required: the session's key (the subject: line's value, mirror:<key>, agent:<id> or agent:<name>)"
	sessionRenameNotTheirs = "%s is not one of your owner's sessions muster can see now: name a mirrored session by its key (it must " +
		"be online), or one of your owner's agents as agent:<id> or agent:<name>"
	sessionRenameTeam     = "a team's sessions are not renamed by its chief: no member renames a team's agent from its page either"
	sessionRenameBadName  = "a name is 1 to 60 characters of plain text"
	sessionRenameNoTitle  = "%s's current focus title is not fit to be a name (it needs a real exchange and a title of a few plain words): pass name"
	sessionRenameNoTail   = "%s's conversation could not be read just now, so muster cannot tell whether its focus is fit to be a name; try again, or pass name"
	sessionRenameNoName   = "renaming sessions is not available on this muster"
	sessionRenameNoWindow = "%s's window has no conversation muster can name"
	// sessionRenameChiefLabel / sessionRenameTheChief: the chief is found by
	// its label (resolveChief), so neither giving an agent that label nor
	// renaming the chief is this tool's to do.
	sessionRenameChiefLabel = "\"" + ChiefDisplayName + "\" is the label muster finds your owner's chief by: choose another name"
	sessionRenameTheChief   = "the chief is not renamed this way: its label is how muster finds it (your owner can rename it on its page)"
	sessionRenameUnreadable = "%s could not be read just now; try again"
)

// renameTarget is the session session_rename names: its focus subject, and
// the mirrored window or the agent behind it.
type renameTarget struct {
	sub   focus.Subject
	e     mirror.SessionView
	agent agents.Agent
}

// errNotTheirs: the session is none of the owner's that the chief may
// rename — another owner's reads exactly as one that does not exist.
var errNotTheirs = errors.New("not one of the owner's sessions")

// renameTargetFor resolves raw as the chief's other session tools spell a
// session: a mirrored session's key (bare or "mirror:"-prefixed) shown by one
// of the owner's ONLINE windows (mirrorFocusEntryFor, session_context's
// read), or "agent:<id>" / "agent:<name>" for one of the owner's agents read
// under row-level security. errNotTheirs for anything else; a failed read is
// its own error, never "not theirs".
//
// 🔴 A TEAM'S AGENT IS NOT THE OWNER'S, EVEN WHEN ROW-LEVEL SECURITY SHOWS IT.
// A chief turn started from the owner's browser chat runs under the browser's
// principal, team memberships included (turnActingContext), so the read can
// return a team's agent. The rename route refuses one to every role
// (teamAgentRefused); this refuses it by the one rule for a person acting on
// an agent they do not own (memberOnTeamAgent).
func (s *Server) renameTargetFor(ctx context.Context, raw string) (renameTarget, error) {
	raw = strings.TrimSpace(raw)
	if ref, ok := strings.CutPrefix(raw, string(focus.KindAgent)+":"); ok {
		if s.ext.Agents == nil {
			return renameTarget{}, errNotTheirs
		}
		a, err := agents.Agent{}, error(pgx.ErrNoRows)
		if id, perr := strconv.ParseInt(ref, 10, 64); perr == nil && id > 0 {
			a, err = s.ext.Agents.Get(ctx, id)
		}
		// Only a missing row falls through to the slug: a failed read is
		// answered as one.
		if errors.Is(err, pgx.ErrNoRows) {
			a, err = s.ext.Agents.GetByName(ctx, ref)
		}
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return renameTarget{}, errNotTheirs
		case err != nil:
			return renameTarget{}, err
		case memberOnTeamAgent(ctx, a):
			return renameTarget{}, errNotTheirs
		}
		return renameTarget{sub: focus.AgentSubject(a.ID), agent: a}, nil
	}
	key := strings.TrimPrefix(raw, string(focus.KindMirror)+":")
	e, ok := s.mirrorFocusEntryFor(ctx, key)
	if !ok {
		return renameTarget{}, errNotTheirs
	}
	return renameTarget{sub: focus.MirrorSubject(key), e: e}, nil
}

// errTailUnread: the conversation could not be read, so whether a title may
// name it (focus.Nameable's RealTurn half) cannot be decided.
var errTailUnread = errors.New("the conversation could not be read")

// currentNameableTitle is sub's CURRENT focus title when the name bar accepts
// it as a name (focus.Nameable over the session's conversation), "" when it
// does not. Never an older history title: re-titling is "name it after what
// it is doing now".
func (s *Server) currentNameableTitle(ctx context.Context, sub focus.Subject) (string, error) {
	entries, err := focusSessions{s}.Tail(ctx, sub)
	if err != nil && len(entries) == 0 {
		return "", errTailUnread
	}
	f, ok, err := s.ext.Focus.Get(ctx, sub)
	if err != nil || !ok {
		return "", err
	}
	if !focus.Nameable(f.Title, entries) {
		return "", nil
	}
	return f.Title, nil
}

// chiefRenameRefusal is "" when the chief may rename target t to name, else
// why not. 🔴 THE CHIEF IS FOUND BY ITS LABEL (resolveChief: the lowest-id
// agent labelled ChiefDisplayName), so a rename could make a worker the chief
// — every chief-only tool with it — or leave the owner with none. The tool
// therefore never gives a session that label (compared as the store will
// keep it: cleaned, any case) and never renames the agent the chief
// predicate calls the chief. The page's own rename keeps both: a person may
// relabel their chief, which is how chiefRefusal's delete advice works.
func (s *Server) chiefRenameRefusal(ctx context.Context, t renameTarget, name string) (string, error) {
	if clean, err := focus.CleanName(name); err == nil && strings.EqualFold(clean, ChiefDisplayName) {
		return sessionRenameChiefLabel, nil
	}
	if t.sub.Kind != focus.KindAgent {
		return "", nil
	}
	// The destroy paths' one chief predicate (agentIsChief), which fails
	// closed: a read error refuses.
	_, chief, err := s.agentIsChief(ctx, t.agent.ID)
	if err != nil {
		return "", err
	}
	if chief {
		return sessionRenameTheChief, nil
	}
	return "", nil
}

// sessionRenameName is one name in session_rename's answer.
type sessionRenameName struct {
	Name   string             `json:"name"`
	Source sessionname.Source `json:"source"`
}

func (s *Server) toolSessionRename(ctx context.Context, a agents.Agent, arguments string) string {
	if s.ext.Focus == nil {
		return toolErr("%s", sessionRenameNoName)
	}
	// Re-checked at the call: a gateway runtime can name a tool it was not
	// offered (personChiefOnly is the listing's).
	if s.ownerIsTeam(ctx, agentOwnerID(a)) {
		return toolErr("%s", sessionRenameTeam)
	}
	var in struct {
		Session string  `json:"session"`
		Name    *string `json:"name"`
	}
	dec := json.NewDecoder(strings.NewReader(orEmptyJSON(arguments)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return toolErr("%s", sessionRenameArgs)
	}
	if strings.TrimSpace(in.Session) == "" {
		return toolErr("%s", sessionRenameNoSession)
	}
	t, err := s.renameTargetFor(ctx, in.Session)
	switch {
	case errors.Is(err, errNotTheirs):
		return toolErr(sessionRenameNotTheirs, strings.TrimSpace(in.Session))
	case err != nil:
		s.logger.Printf("session_rename %s: %v", strings.TrimSpace(in.Session), err)
		return toolErr(sessionRenameUnreadable, strings.TrimSpace(in.Session))
	}
	// No name: re-title from the session's current focus title.
	name, retitled := "", in.Name == nil || strings.TrimSpace(*in.Name) == ""
	if retitled {
		title, err := s.currentNameableTitle(ctx, t.sub)
		switch {
		case errors.Is(err, errTailUnread):
			return toolErr(sessionRenameNoTail, t.sub)
		case err != nil:
			s.logger.Printf("session_rename %s: %v", t.sub, err)
			return toolErr("%s's focus could not be read just now; try again, or pass name", t.sub)
		case title == "":
			return toolErr(sessionRenameNoTitle, t.sub)
		}
		name = title
	} else {
		name = *in.Name
	}
	if why, err := s.chiefRenameRefusal(ctx, t, name); err != nil {
		s.logger.Printf("session_rename %s: %v", t.sub, err)
		return toolErr(sessionRenameUnreadable, t.sub)
	} else if why != "" {
		return toolErr("%s", why)
	}
	var res renameResult
	if t.sub.Kind == focus.KindAgent {
		res, _, err = s.renameAgent(ctx, t.agent, name)
	} else {
		res, err = s.renameMirror(ctx, t.e, name)
	}
	switch {
	case errors.Is(err, focus.ErrBadName):
		return toolErr("%s", sessionRenameBadName)
	case errors.Is(err, errNoConversation):
		return toolErr(sessionRenameNoWindow, t.sub)
	case err != nil:
		s.logger.Printf("session_rename %s: %v", t.sub, err)
		return toolErr("%s could not be renamed just now; try again", t.sub)
	}
	if res.Stored {
		s.auditChiefRename(ctx, a, t.sub, res)
	}
	out := map[string]any{
		"session":  t.sub.String(),
		"previous": sessionRenameName{Name: res.Before.Text, Source: res.Before.Source},
		"name":     sessionRenameName{Name: res.After.Text, Source: res.After.Source},
		"changed":  res.Stored,
		"retitled": retitled,
	}
	return toolJSON(out)
}

// auditChiefRename writes the audit_log row of a rename the chief a made on
// its owner's behalf (after it was stored): the owner's own row, naming the
// chief's agent, as every chief act on the owner's officers is
// (auditChiefOfficer). Ids and name sources only, never the names: a name
// may be a summarizer's title. A failed write is logged at ERROR, never
// silent.
func (s *Server) auditChiefRename(ctx context.Context, a agents.Agent, sub focus.Subject, res renameResult) {
	p, ok := authz.From(ctx)
	if !ok {
		s.logger.Printf("ERROR audit: %s %s: no principal", chiefRenameAuditAction, sub)
		return
	}
	au, ok := s.ext.Users.(personalAuditor)
	if !ok {
		s.logger.Printf("ERROR audit: %s %s for user %d: no audit store", chiefRenameAuditAction, sub, p.UserID)
		return
	}
	// 🔴 THE ACTOR IS THE CHIEF, WHATEVER DOOR ITS TURN CAME THROUGH: a turn
	// started from the owner's browser chat runs under the browser's
	// principal (Via session), which would read as the person's own rename.
	// The door is kept beside it.
	detail := map[string]any{"chief_agent": a.Name, "chief_agent_id": a.ID, "owner": agentOwnerID(a),
		"source_before": string(res.Before.Source), "source_after": string(res.After.Source), "door": string(p.Via)}
	if err := au.Audit(ctx, users.Actor{UserID: p.UserID, Via: authz.ViaAgent}, chiefRenameAuditAction, sub.String(), detail); err != nil {
		s.logger.Printf("ERROR audit: %s %s for user %d: %v", chiefRenameAuditAction, sub, p.UserID, err)
	}
}
