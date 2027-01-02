package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/focus"
)

// ---------------------------------------------------------------------------
// fleet_view, fleet_search, fleet_focus_history: THE OWNER'S FLEET, READ FROM
// ONE OF THEIR OWN MIRRORED SESSIONS (docs/attention.md, "Mirrored Claude
// Code sessions").
//
// The gap: a session the owner asked to reconcile their sessions with their
// tasks could not see the sessions. fleet_list and focus_search are the
// chief's (chief-only on the agent door), and a session should not have to
// ask each one to declare its task (track_task) before it can be matched:
// muster already knows what each has been working on — its focus title and
// how old it is, its focus history, the pull requests it opened, the tasks
// muster linked to it.
//
//   - fleet_view is fleet_list: the SAME handler (toolFleetList), the same
//     rows, paging and caps, as the caller's owner.
//   - fleet_search is focus_search: the same handler (toolFocusSearch).
//   - fleet_focus_history is one session's past focus titles, newest first:
//     the read the rendered view's "Focus history" tab makes
//     (focus.Store.History), under its visibility rule (focusHistoryVisible).
//
// Different names from the chief's on purpose: the chief's are chief-only in
// the agent registry (toolAxis), which the mirror door's host-chief gate
// (hostChiefMirrorTool) enforces by name on every call, so a session naming
// fleet_list is refused as not the chief. These names are this door's alone.
//
// 🔴 WHO MAY CALL: dispatch_request's caller rule (dispatchHoldCaller): a
// mirrored Claude Code session of the owner's, through a mirror host's token,
// that muster did not start for the chief — a READ of the owner's estate, like
// agents_list, refused to an agent muster started. No opt-in: it decides and
// sends nothing. Every row reads as the caller's owner (row-level security and
// the owner's own mirrored hosts).
// ---------------------------------------------------------------------------

const (
	fleetViewTool         = "fleet_view"
	fleetSearchTool       = "fleet_search"
	fleetFocusHistoryTool = "fleet_focus_history"
)

// fleetFocusHistoryMax bounds one fleet_focus_history page.
const fleetFocusHistoryMax = 50

// fleetViewToolDefs is the three reads, their descriptions the chief's own
// (focusToolDefs) with the door's names.
func fleetViewToolDefs(digest bool) []agents.ToolDef {
	rename := strings.NewReplacer("Use focus_search", "Use "+fleetSearchTool, "focus_search", fleetSearchTool,
		"fleet_list", fleetViewTool)
	var out []agents.ToolDef
	for _, d := range focusToolDefs(digest) {
		switch d.Name {
		case fleetListToolName:
			d.Name = fleetViewTool
		case focusSearchToolName:
			d.Name = fleetSearchTool
		default:
			continue
		}
		d.Description = rename.Replace(d.Description) + " Read-only. Use it to match your owner's tasks to the sessions " +
			"working on them by what each has actually been doing (its focus, its focus history with " + fleetFocusHistoryTool +
			", its pull requests, its linked tasks), not only what it declared."
		out = append(out, d)
	}
	out = append(out, agents.ToolDef{Type: "function", Name: fleetFocusHistoryTool,
		Description: "One of your owner's sessions' focus history: what it was working on over time, newest first — each entry a " +
			"focus title, its description and when it was written (focus history is kept 30 days). Use it to see what a session " +
			"has been on all along, beyond its current focus. Paged: pass next_cursor as cursor for older entries." + focusUntrustedTail,
		Parameters: objSchema(map[string]any{
			"subject": strProp("The session: its id as " + fleetViewTool + " or " + fleetSearchTool + " return it (\"mirror:<claude session id>\" or \"agent:<id>\")."),
			"cursor":  strProp("The next_cursor of the previous answer, for older entries; leave it out for the newest."),
			"limit":   intProp("At most this many entries (default 20).", 1, fleetFocusHistoryMax),
		}, "subject")})
	return out
}

// fleetViewToolsOn reports whether the reads can work here: the focus store
// (the chief's focus tools' own gate) and the agent store.
func (s *Server) fleetViewToolsOn() bool { return s.ext.Focus != nil && s.ext.Agents != nil }

// fleetViewToolCall runs the three reads for mirrored-session caller c,
// reporting whether name was one of them.
func (s *Server) fleetViewToolCall(ctx context.Context, c toolCaller, name, args string) (string, bool) {
	switch name {
	case fleetViewTool, fleetSearchTool, fleetFocusHistoryTool:
	default:
		return "", false
	}
	if _, bad := s.dispatchHoldCaller(ctx, c, name); bad != "" {
		return bad, true
	}
	switch name {
	case fleetViewTool:
		return s.toolFleetList(ctx, args), true
	case fleetSearchTool:
		return s.toolFocusSearch(ctx, args), true
	}
	return s.toolFleetFocusHistory(ctx, args), true
}

// toolFleetFocusHistory is fleet_focus_history: one page of a session's focus
// history, as the owner's "Focus history" tab reads it — a session the caller's
// owner may not read (another owner's, or none) answers as unknown.
func (s *Server) toolFleetFocusHistory(ctx context.Context, arguments string) string {
	var in struct {
		Subject string `json:"subject"`
		Cursor  string `json:"cursor"`
		Limit   int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil || in.Limit < 0 || in.Limit > fleetFocusHistoryMax {
		return toolErr("arguments are {subject, cursor?, limit?: 1-%d}", fleetFocusHistoryMax)
	}
	sub, err := focus.ParseSubject(strings.TrimSpace(in.Subject))
	if err != nil {
		return toolErr("subject: %s", strings.TrimPrefix(err.Error(), "focus: "))
	}
	unknown := toolErr("no session %q of your owner's has a focus history", sub.String())
	ok, err := s.focusHistoryVisible(ctx, sub)
	switch {
	case err != nil:
		s.logger.Printf("fleet_focus_history: %s: %v", sub, err)
		return toolErr("the focus history could not be read; try again later")
	case !ok:
		return unknown
	}
	limit := in.Limit
	if limit == 0 {
		limit = focus.DefaultHistoryPage
	}
	page, err := s.ext.Focus.History(ctx, sub, in.Cursor, limit)
	switch {
	case errors.Is(err, focus.ErrBadCursor):
		return toolErr("cursor: pass next_cursor exactly as the previous answer gave it")
	case err != nil:
		s.logger.Printf("fleet_focus_history: %s: %v", sub, err)
		return toolErr("the focus history could not be read; try again later")
	}
	type entry struct {
		Title       string `json:"title"`
		Description string `json:"description,omitempty"`
		At          string `json:"at"`
	}
	entries := make([]entry, 0, len(page.Entries))
	for _, e := range page.Entries {
		entries = append(entries, entry{Title: e.Title, Description: e.Description, At: e.CreatedAt.UTC().Format(time.RFC3339)})
	}
	out := map[string]any{"subject": sub.String(), "untrusted": focus.UntrustedNote, "entries": entries}
	if page.Next != "" {
		out["next_cursor"] = page.Next
	}
	return toolJSON(out)
}
