package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN APPROVED START IS THE START THE CARD SHOWED, THE TASK'S TEXT INCLUDED.
//
// An approval card (dispatch_approval.go) binds the chief's call, but a started agent
// is also given the TASK's text, read as it starts. The card showed the task's title
// alone, and nothing bound the rest: a task edited after the card was raised started an
// agent on words its owner never saw. Now the card shows the task's text
// (taskTextOnCard), its hold keeps a hash of everything the agent is given from the
// task (shownStart.hash), and a start whose task no longer matches is not made:
//
//   - at the tap (shownStartRefusal): nothing is recorded, the card is withdrawn and a
//     new one shows the task as it is now, WITHOUT A NOTIFICATION;
//   - at the chief's completing call, under the reservation's lock, on the read the
//     agent's first message is built from (shownChanged): the same, for an edit made
//     after the tap.
//
// 🔴 WHAT COUNTS IS WHAT THE AGENT IS GIVEN OR THE CARD SHOWED: the title, the text and
// the repository; for an agent in the cloud also the branch and model it would take from
// the task. A status, a label or a comment changes none of them.
//
// An officer's hand-off card had its own such check already (handoffCard.TaskHash).
// ---------------------------------------------------------------------------

// shownStart is the start an approval card on a task showed: kept on its hold, so that
// muster can show it again when the task changes.
type shownStart struct {
	TaskID int64  `json:"task_id"`
	Hash   string `json:"hash"`
	Target string `json:"target"`
	// Model and Base are the CALL's ("" when the task's are used).
	Model string `json:"model,omitempty"`
	Base  string `json:"base,omitempty"`
	// Repo is the repository shown, TaskRepo the one the task named.
	Repo     string `json:"repo,omitempty"`
	TaskRepo string `json:"task_repo,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
	Clone    string `json:"clone,omitempty"`
}

// taskStartPlace is the branch and model a start on target with the call's base and
// model takes, n's own where the call names none: only a cloud agent takes n's.
func taskStartPlace(target, base, model string, n notes.Note) (string, string) {
	if _, host := parseHostTarget(target); host {
		return base, model
	}
	if target == "pod/gateway" {
		model = firstNonBlank(model, n.Model)
	}
	return firstNonBlank(base, n.RepoBranch), model
}

// hashOf is the hash of what an agent started as v is given from task n.
func (v shownStart) hashOf(n notes.Note) string {
	branch, model := taskStartPlace(v.Target, v.Base, v.Model, n)
	raw, _ := json.Marshal([]string{n.Title, n.Body, strings.ToLower(strings.TrimSpace(n.Repo)), branch, model})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// shownStartOf is request r, a start on a task, as its card shows it.
func shownStartOf(in agentDispatchIn, r approvalRequest) *shownStart {
	v := shownStart{TaskID: r.task.ID, Target: r.target, Model: in.Model, Base: in.Base, Repo: r.repo, TaskRepo: r.task.Repo,
		Prompt: r.prompt, Clone: r.clone}
	v.Hash = v.hashOf(r.task)
	return &v
}

// errTaskNotAsShown: the task is not the one the approved card showed.
var errTaskNotAsShown = errors.New("the task changed since its start was approved")

// shownChanged is errTaskNotAsShown when the owner's approval c was given on a card that
// showed another task n than it is now. Under the reservation's lock.
//
// A card raised before this was kept has nothing to compare: it holds only for a task
// not touched since.
func shownChanged(c heldCompletion, n notes.Note) error {
	d := c.detail
	switch {
	case !c.approvedByTap():
		return nil
	case d.Handoff != nil:
		if handoffTaskHash(n) != d.Handoff.TaskHash {
			return errTaskDispatch(handoffCardStale)
		}
		return nil
	case d.Shown == nil:
		if n.UpdatedAt.After(c.hold.At) {
			return errTaskNotAsShown
		}
		return nil
	case d.Shown.hashOf(n) != d.Shown.Hash:
		return errTaskNotAsShown
	}
	return nil
}

// What the owner and the chief read when a task changed under its card.
const (
	startTaskChanged = "Nothing was started: the task changed since you were asked. A new card shows it as it is now."
	startAskedAgain  = "The task changed since your owner was asked, so nothing was started. muster asked them again, showing the task as it " +
		"is now. Wait for their answer, then call agent_dispatch again with the same request_key and the same arguments."
	startNotAskedAgain = "the task changed since your owner was asked, so nothing was started: call agent_dispatch again with a new " +
		"request_key, so that your owner is shown the task as it is now"
)

// shownStartRefusal is the answer path's check of an approval on card id, before anything
// is recorded: a task that is not as the card showed it refuses it, and the card is
// replaced (askStartAgain). nil for any other answer or card, and when the card cannot be
// replaced here: the chief's completing call then refuses the start (shownChanged).
func (s *Server) shownStartRefusal(ctx context.Context, id int64, answer string, src attention.AnswerSource) error {
	if s.ext.Notes == nil || src.ViaSession() {
		return nil
	}
	d, card, err := s.approvalCardHold(ctx, id)
	// A card with more to choose after this answer is followed by one that shows the
	// task afresh.
	if err != nil || !card || d.Shown == nil || d.Handoff != nil || len(d.Blanks) != 1 {
		return nil
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Status != attention.Open {
		return nil // the store's Answer says what is wrong with the ask itself
	}
	want := sameWords(answer)
	if heldDeclines(d, a.Options, answer) || want == changeRepoLabel || (!slices.Contains(a.Options, want) && d.Blanks[0] != blankRepo) {
		return nil
	}
	octx := s.attentionPrincipal(ctx, a.Owner) // a team member may be the one answering
	n, err := s.ext.Notes.Get(octx, d.Shown.TaskID)
	if err != nil || d.Shown.hashOf(n) == d.Shown.Hash {
		return nil
	}
	if _, ok := s.askStartAgain(octx, d, n); !ok {
		return nil
	}
	return errReleaseRefused(startTaskChanged)
}

// startAgainAnswer is agent_dispatch's answer when its approved start was refused as
// errTaskNotAsShown: the owner asked again, or the chief told to.
func (s *Server) startAgainAnswer(ctx context.Context, c heldCompletion, n notes.Note) string {
	if c.detail.Shown != nil {
		if a, ok := s.askStartAgain(ctx, c.detail, n); ok {
			return toolJSON(map[string]any{"held": true, "task_changed": true, ui.OwnerCardAskIDKey: a.ID, "blanks": c.detail.Blanks,
				"options": a.Options, "next": startAskedAgain})
		}
	}
	return dispatchRefusal(startNotAskedAgain, s.chiefBudgetNow(ctx))
}

// askStartAgain replaces approval card d.AskID, whose task changed, with one showing task
// n as it is now: the same request under the same request_key and held hash, on a new
// hold, so only the new card's answer can start it. It sends NO notification: the first
// card did. ctx acts as the card's owner.
//
// ok is false, with nothing changed, when the request itself would differ: the task now
// names another repository than the one the host's clone, or the chief, was chosen for.
func (s *Server) askStartAgain(ctx context.Context, d heldDetail, n notes.Note) (attention.Ask, bool) {
	s.startAgainMu.Lock()
	defer s.startAgainMu.Unlock()
	fail := func(what string, err error) (attention.Ask, bool) {
		s.logger.Printf("agent_dispatch: card %d: its task changed; ask again: %s: %v", d.AskID, what, err)
		return attention.Ask{}, false
	}
	// Another tap or call may have replaced it already.
	h, err := s.hostDispatches().CardHoldByKey(ctx, d.RequestKey)
	if err != nil {
		return fail("read its hold", err)
	}
	var now heldDetail
	if err := json.Unmarshal(h.Detail, &now); err != nil {
		return fail("read its hold", err)
	}
	if now.AskID != d.AskID {
		a, err := s.ext.Attention.Get(ctx, now.AskID)
		return a, err == nil && a.Status == attention.Open
	}
	old, err := s.ext.Attention.Get(ctx, d.AskID)
	if err != nil {
		return fail("read the card", err)
	}
	chief, err := s.ext.Agents.Get(ctx, old.Asker.AgentID)
	if err != nil || chief.OwnerID != old.Owner || n.OwnerID != old.Owner {
		return fail("read its chief", err)
	}
	was := *d.Shown
	repo := was.Repo
	if !strings.EqualFold(n.Repo, was.TaskRepo) {
		if _, host := parseHostTarget(was.Target); host || d.Blanks[0] == blankRepo || !strings.EqualFold(was.Repo, was.TaskRepo) {
			return fail("its repository changed", nil)
		}
		repo = n.Repo
	}
	r := approvalRequest{target: was.Target, model: was.Model, repo: repo, base: was.Base, task: n, onTask: true, prompt: was.Prompt,
		trigger: d.Trigger, clone: was.Clone, refile: true, again: true}
	if d.CloneDecision != nil {
		r.decision = *d.CloneDecision
	}
	host := ""
	if t, ok := parseHostTarget(was.Target); ok {
		host = t.Host
	}
	c, why := s.approvalCardFor(ctx, chief, d.Blanks[0], host, r)
	if why != "" {
		return fail(why, nil)
	}
	holdID, err := plugins.NewHoldObject()
	if err != nil {
		return fail("mint a hold", err)
	}
	d.Options, d.Refile = c.values, true
	d.Shown = shownStartOf(agentDispatchIn{Model: was.Model, Base: was.Base}, r)
	if d.OfficerTask > 0 {
		d.Summary = officerCardSummary(r, handoffCard{}, false)
	}
	a, err := s.fileHeldCard(ctx, chief, c.question, c.labels, old.AskedSession, holdID, d)
	if err != nil {
		return fail("raise the new card", err)
	}
	if old.Status == attention.Open {
		if _, err := s.cancelAsk(attention.WithCancelActor(ctx, attention.CancelledBySuperseded), old.ID); err != nil && !errors.Is(err, attention.ErrNotOpen) {
			s.logger.Printf("agent_dispatch: card %d: withdraw it: %v", old.ID, err)
		}
	}
	s.noteChiefAsk(a)
	s.attentionChanged(a.Owner, attentionAskKey(a.ID))
	s.logger.Printf("agent_dispatch: task %d changed: card %d replaced by %d", n.ID, old.ID, a.ID)
	return a, true
}

// fileHeldCard is raiseHeldCard for a card that takes another's place: in the chat that
// one was asked in, and sending nothing.
func (s *Server) fileHeldCard(ctx context.Context, chief agents.Agent, question string, options []string, asked, holdID string, d heldDetail) (attention.Ask, error) {
	return s.ext.Attention.Create(ctx, attention.New{Asker: callerOfAgent(chief).asker, Question: question, Options: options,
		OwnerCard: true, AskedSession: asked, Timeout: holdCardWait, With: holdAudit(holdID, d)})
}

// holdAudit is hold holdID's row, of detail d, for the transaction of its card.
func holdAudit(holdID string, d heldDetail) *attention.WithAudit {
	return &attention.WithAudit{Action: plugins.ActionDispatchHeld, Object: holdID, Detail: func(askID int64) map[string]any {
		d.AskID = askID
		var detail map[string]any
		raw, _ := json.Marshal(d)
		_ = json.Unmarshal(raw, &detail)
		return detail
	}}
}

// The card's lines around a task's text.
const (
	taskTextLead = "Task text, which the agent is given too:\n"
	taskTextCut  = "\n(cut here: read the whole task on its page before you approve)"
	taskTextNone = "Task text: too long to show here. Read it on the task's page before you approve; the agent is given all of it.\n"
)

// taskTextOnCard is the card's section showing task body in at most room characters,
// every line marked as the task's so that none can pass for a line of the card's.
func taskTextOnCard(body string, room int) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	var lines []string
	left := min(room, handoffCardBodyRunes) - utf8.RuneCountInString(taskTextLead) - 1
	cut := utf8.RuneCountInString(taskTextCut)
	all := strings.Split(body, "\n")
	for i, l := range all {
		l = "> " + fence.Sanitize(l)
		reserve := cut
		if i == len(all)-1 {
			reserve = 0
		}
		if n := utf8.RuneCountInString(l) + 1; n+reserve <= left {
			lines, left = append(lines, l), left-n
			continue
		}
		if r := left - cut - 1; r > 20 {
			lines = append(lines, string([]rune(l)[:min(r, utf8.RuneCountInString(l))]))
		}
		if len(lines) == 0 {
			return taskTextNone
		}
		return taskTextLead + strings.Join(lines, "\n") + taskTextCut + "\n"
	}
	return taskTextLead + strings.Join(lines, "\n") + "\n"
}
