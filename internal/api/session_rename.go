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
// windows (mirrorFocusEntryFor) and Agents.Get under the agent door, which
// carries no team memberships, so row-level security shows only the owner's
// own agents. A team's chief is not offered the tool (personChiefOnly): no
// person renames a team's agent from a page either.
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
// person's, which nothing could then hand back.
func renameKeeps(n sessionname.Name, typed string) bool {
	clean, err := focus.CleanName(typed)
	return err == nil && n.Source != sessionname.SourceManual && n.Human() && clean == n.Text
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
	if name = strings.TrimSpace(name); name != "" {
		var err error
		if name, err = focus.CleanName(name); err != nil {
			return renameResult{}, a, err
		}
	}
	before := s.agentName(ctx, a)
	res := renameResult{Before: before, After: before}
	if renameKeeps(before, name) {
		return res, a, nil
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
// own label, sends nothing anywhere, and is undone by calling it again with
// the previous name, which the answer carries. Chief-only, a PERSON's chief's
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
			"its newest focus title fit to be a name. Answers the previous name and the new one: tell your owner both, and " +
			"call it again with the previous name to undo it. Never tell your owner to use Claude Code's /rename: muster does " +
			"not read it.",
		Parameters: objSchema(map[string]any{
			"session": strProp("The session's key: the subject: line's value, a fleet_list id (mirror:<key>, agent:<id>), or agent:<name>."),
			"name":    strProp("The new name (1 to 60 characters). Leave it out to re-title the session from its current focus."),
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
	sessionRenameNoTitle  = "%s has no focus title fit to be a name yet (it needs a real exchange and a title of a few plain words): pass name"
	sessionRenameNoTail   = "%s's conversation could not be read just now, so muster cannot tell whether its focus is fit to be a name; try again, or pass name"
	sessionRenameNoName   = "renaming sessions is not available on this muster"
	sessionRenameNoWindow = "%s's window has no conversation muster can name"
)

// renameTarget is the session session_rename names: its focus subject, and
// the mirrored window or the agent behind it.
type renameTarget struct {
	sub   focus.Subject
	e     mirror.SessionView
	agent agents.Agent
}

// renameTargetFor resolves raw as the chief's other session tools spell a
// session: a mirrored session's key (bare or "mirror:"-prefixed) shown by one
// of the owner's ONLINE windows (mirrorFocusEntryFor, session_context's
// read), or "agent:<id>" / "agent:<name>" for one of the owner's agents read
// under row-level security. false for anything else — another owner's
// session reads exactly as one that does not exist.
func (s *Server) renameTargetFor(ctx context.Context, raw string) (renameTarget, bool) {
	raw = strings.TrimSpace(raw)
	if ref, ok := strings.CutPrefix(raw, string(focus.KindAgent)+":"); ok {
		if s.ext.Agents == nil {
			return renameTarget{}, false
		}
		a, err := agents.Agent{}, error(pgx.ErrNoRows)
		if id, perr := strconv.ParseInt(ref, 10, 64); perr == nil && id > 0 {
			a, err = s.ext.Agents.Get(ctx, id)
		}
		if err != nil {
			a, err = s.ext.Agents.GetByName(ctx, ref)
		}
		if err != nil {
			return renameTarget{}, false
		}
		return renameTarget{sub: focus.AgentSubject(a.ID), agent: a}, true
	}
	key := strings.TrimPrefix(raw, string(focus.KindMirror)+":")
	e, ok := s.mirrorFocusEntryFor(ctx, key)
	if !ok {
		return renameTarget{}, false
	}
	return renameTarget{sub: focus.MirrorSubject(key), e: e}, true
}

// errTailUnread: the conversation could not be read, so whether a title may
// name it (focus.Nameable's RealTurn half) cannot be decided.
var errTailUnread = errors.New("the conversation could not be read")

// newestNameableTitle is sub's newest focus title the name bar accepts as a
// name (focus.Nameable over the session's conversation): its current focus,
// then its history newest first. "" when none is.
func (s *Server) newestNameableTitle(ctx context.Context, sub focus.Subject) (string, error) {
	entries, err := focusSessions{s}.Tail(ctx, sub)
	if err != nil && len(entries) == 0 {
		return "", errTailUnread
	}
	var titles []string
	if f, ok, err := s.ext.Focus.Get(ctx, sub); err != nil {
		return "", err
	} else if ok {
		titles = append(titles, f.Title)
	}
	page, err := s.ext.Focus.History(ctx, sub, "", focus.MaxHistoryPage)
	if err != nil {
		return "", err
	}
	for _, h := range page.Entries {
		titles = append(titles, h.Title)
	}
	for _, t := range titles {
		if focus.Nameable(t, entries) {
			return t, nil
		}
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
	t, ok := s.renameTargetFor(ctx, in.Session)
	if !ok {
		return toolErr(sessionRenameNotTheirs, strings.TrimSpace(in.Session))
	}
	// No name: re-title from the session's newest nameable focus title.
	name, retitled := "", in.Name == nil || strings.TrimSpace(*in.Name) == ""
	if retitled {
		title, err := s.newestNameableTitle(ctx, t.sub)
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
	var res renameResult
	var err error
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
	// An undo only for a HUMAN previous name: a technical fallback is no
	// name to give back (re-titling or the page's empty Save hands it back).
	if res.Stored && res.Before.Human() {
		out["undo"] = "call " + sessionRenameToolName + " with session \"" + t.sub.String() + "\" and name " + strconv.Quote(res.Before.Text)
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
	detail := map[string]any{"chief_agent": a.Name, "chief_agent_id": a.ID, "owner": agentOwnerID(a),
		"source_before": string(res.Before.Source), "source_after": string(res.After.Source)}
	if err := au.Audit(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, chiefRenameAuditAction, sub.String(), detail); err != nil {
		s.logger.Printf("ERROR audit: %s %s for user %d: %v", chiefRenameAuditAction, sub, p.UserID, err)
	}
}
