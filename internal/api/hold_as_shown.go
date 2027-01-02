package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
)

// A SESSION'S START IS THE START ITS OWNER WAS SHOWN (start_as_shown.go, for
// dispatch_request and dispatch_approve). A hold on a task carries the same shownStart
// as an approval card's: dispatch_request hands the session the task's text to show
// (task_shown), a confirmation card shows it too (heldTaskOnCard), and dispatch_approve
// refuses a task that is not as it was held, holding the same request afresh in the same
// answer (holdAgain).
//
// The owner's own buttons are not bound by it: a start card has its hash already
// (dispatchRequestIn.TaskHash), and a task page's Start agent holds and starts in one
// press.

// heldShown is what hold h, on task n, binds: nil for a door that is not a session's.
func heldShown(h heldDispatch, n notes.Note) *shownStart {
	if h.Door != heldDoorMCP || h.TaskID <= 0 {
		return nil
	}
	return shownStartOf(agentDispatchIn{Model: h.Model, Base: h.Base}, approvalRequest{target: h.Target, task: n,
		repo: firstNonBlank(h.Repo, n.Repo)})
}

// heldTaskChanged is the refusal of held start h (its hold row) when task n is not as it
// was held, nil otherwise: the ONE check, read under the reservation's lock (the read
// the agent's first message is built from).
func heldTaskChanged(h heldDispatch, hold plugins.DispatchHold, n notes.Note) error {
	switch {
	case h.TaskHash != "" && handoffTaskHash(n) != h.TaskHash:
		return errTaskDispatch(heldTaskChangedSentence)
	case h.Shown != nil && h.Shown.hashOf(n) != h.Shown.Hash,
		// Held before this was recorded: it holds only for a task not touched since.
		h.Shown == nil && h.Door == heldDoorMCP && n.UpdatedAt.After(hold.At):
		return errTaskNotAsShown
	}
	return nil
}

// heldTaskShownMax bounds the task text dispatch_request hands back.
const heldTaskShownMax = 8 << 10

// heldTaskShown is task n as dispatch_request hands it to the session, to show its owner:
// its text through the one rule (a plugin's fenced).
func heldTaskShown(h heldDispatch, n notes.Note) string {
	head := "Task #" + strconv.FormatInt(n.ID, 10)
	if _, plugin := pluginTaskOrigin(n); !plugin && n.Title != "" {
		head += ": " + fence.Sanitize(fence.Cut(n.Title, 200))
	}
	return taskKickoffTextWithin(n, head+"\n"+heldPlaceLines(h, n)+"\n", heldTaskShownMax, "\n[cut: the task is longer; the agent is given all of it]")
}

// heldPlaceLines is the repository and branch held start h works in, one line each.
func heldPlaceLines(h heldDispatch, n notes.Note) string {
	out := ""
	if repo := firstNonBlank(h.Repo, n.Repo); repo != "" {
		out += "Repository: " + fence.Sanitize(repo) + "\n"
	}
	if branch, _ := taskStartPlace(h.Target, h.Base, h.Model, n); branch != "" {
		out += "Base branch: " + fence.Sanitize(branch) + "\n"
	}
	return out
}

// heldTaskOnCard is task n on a confirmation card for held start h, in at most room
// characters.
func heldTaskOnCard(h heldDispatch, n notes.Note, room int) string {
	title := firstNonBlank(strings.TrimSpace(n.Title), firstLine(strings.TrimSpace(n.Body)))
	head := "\n\nTask #" + strconv.FormatInt(n.ID, 10) + ": " + fence.Sanitize(fence.Cut(title, 120)) + "\n" + heldPlaceLines(h, n)
	return strings.TrimSuffix(head+taskTextOnCard(n.Body, room-utf8.RuneCountInString(head)), "\n")
}

// holdAgain is dispatch_approve's answer when the task of held start h changed: nothing
// started, and the same request held afresh, with the task as it is now. Its "error" is
// muster's own words, so it also reaches a session whose owner confirmed on their phone.
func (s *Server) holdAgain(ctx context.Context, d dispatchDoor, owner int64, h heldDispatch) string {
	in := dispatchRequestIn{Target: h.Target, Prompt: h.Prompt, Model: h.Model, Repo: h.Repo, Base: h.Base, TaskID: h.TaskID,
		WorkerPool: h.WorkerPool, CCAccount: h.CCAccount, Clone: h.Clone}
	if h.ModelFromTask {
		in.Model = ""
	}
	const why = "Nothing was started: the task changed since this start was held. "
	var again map[string]any
	_ = json.Unmarshal([]byte(s.requestHold(ctx, d, owner, in)), &again)
	out := map[string]any{"error": why + "It could not be held again as it was: call dispatch_request again", toolErrOwnTextKey: true}
	if id, held := again["hold_id"].(string); held {
		out["error"] = why + "The same start is held again as " + id + ", with the task as it is now: show your owner the task, and call " +
			"dispatch_approve with that hold_id only if they still want it"
		out[heldAgainKey] = again
	} else if b := s.chiefBudgetNow(ctx); b != nil {
		out["budget"] = b
	}
	return toolJSON(out)
}

// heldAgainKey holds dispatch_request's own answer for the new hold, in a refusal of
// holdAgain's (isToolErr allows it: the answer is a refusal still).
const heldAgainKey = "held_again"

// readSessionHold is the open hold dispatch_approve's args name, its detail, and — for
// one on a task — the task now; ok false when any cannot be read.
func (s *Server) readSessionHold(ctx context.Context, args string) (hold plugins.DispatchHold, h heldDispatch, n notes.Note, ok bool) {
	if s.ext.ChiefDispatch == nil {
		return hold, h, n, false
	}
	var in struct {
		HoldID string `json:"hold_id"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(args)), &in); err != nil || strings.TrimSpace(in.HoldID) == "" {
		return hold, h, n, false
	}
	hold, err := s.ext.ChiefDispatch.DispatchHold(ctx, strings.TrimSpace(in.HoldID))
	if err != nil || json.Unmarshal(hold.Detail, &h) != nil || h.Target == "" {
		return hold, h, n, false
	}
	if h.TaskID > 0 {
		if s.ext.Notes == nil {
			return hold, h, n, false
		}
		// A task that is gone is the tool's to refuse, in its own words.
		if n, err = s.ext.Notes.Get(ctx, h.TaskID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return hold, h, n, false
		}
	}
	return hold, h, n, true
}

// heldTaskMoved is the answer to a dispatch_approve whose task changed, before its owner
// is asked to confirm anything ("" when it did not, or nothing can be said): a
// confirmation card never shows a task other than the one that was held.
func (s *Server) heldTaskMoved(ctx context.Context, c toolCaller, args string) string {
	hold, h, n, ok := s.readSessionHold(ctx, args)
	if !ok || !hold.Open() || h.Door != heldDoorMCP || n.ID <= 0 || heldTaskChanged(h, hold, n) == nil {
		return ""
	}
	owner, bad := s.dispatchHoldCaller(ctx, c, dispatchApproveTool)
	if bad != "" {
		return bad
	}
	return s.holdAgain(ctx, mcpDispatchDoor(c), owner, h)
}

// stepUpHeldLead begins a dispatch_approve card's preview.
const stepUpHeldLead = "The held start: "

// stepUpTaskPromptShown is stepUpPromptShown for a start on a task, whose text the card
// shows too.
const stepUpTaskPromptShown = 1000

// stepUpHoldSummary is what a dispatch_approve card says it starts: the held request
// itself (holdSummary, and the Claude account) and its task, read from the hold args
// names — never only its id. "" and false when they cannot be read, or the task is no
// longer the one held (no card is filed then: the tool would refuse it too).
func (s *Server) stepUpHoldSummary(ctx context.Context, args string) (string, bool) {
	hold, h, n, ok := s.readSessionHold(ctx, args)
	if !ok {
		return "", false
	}
	sum := holdSummary(h)
	if h.CCAccount == "" {
		sum += " (muster chooses the Claude account)"
	}
	if n.ID <= 0 {
		return sum + stepUpPromptBlock(h.Prompt, stepUpPromptShown), true
	}
	if errors.Is(heldTaskChanged(h, hold, n), errTaskNotAsShown) {
		return "", false
	}
	prompt := stepUpPromptBlock(h.Prompt, stepUpTaskPromptShown)
	room := attention.MaxStepUpPreviewRunes - utf8.RuneCountInString(stepUpHeldLead+sum+prompt)
	return sum + heldTaskOnCard(h, n, room) + prompt, true
}
