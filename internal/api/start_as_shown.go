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
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN APPROVED START IS THE START THE CARD SHOWED, THE TASK'S TEXT INCLUDED.
//
// An approval card (dispatch_approval.go) binds the chief's call, but a started agent
// is also given the TASK's text, read as it starts. The card showed the task's title
// alone, and nothing bound the rest: a task edited after the card was raised started an
// agent on words its owner never saw. Now the card shows the task's text
// (taskTextOnCard), its hold keeps what was shown (shownStart), and a start that would
// differ from it is not made:
//
//   - at the tap (shownStartRefusal): nothing is recorded, the card is withdrawn and a
//     new one shows the task as it is now, WITHOUT A NOTIFICATION: they are looking at it
//     (a tap on their phone's notification excepted);
//   - at the chief's completing call, under the reservation's lock, on the read the
//     agent's first message is built from (shownChanged): the same, for an edit made
//     after the tap, but WITH a notification: the owner approved it and believes it runs.
//
// 🔴 ONE FUNCTION SAYS WHERE AN AGENT STARTS (startPlaceOf): the card prints its answer,
// the start runs it, and the two are compared field by field. A card never works the
// repository, branch or model out for itself.
//
// 🔴 WHAT COUNTS IS WHAT THE AGENT IS GIVEN OR THE CARD SHOWED: the title, the text and
// the repository; for an agent in the cloud also the branch and model it would take from
// the task. A status, a label or a comment changes none of them.
//
// An officer's hand-off card had its own such check already (handoffCard.TaskHash).
// ---------------------------------------------------------------------------

// startPlace is where a start runs: its repository, branch and model.
type startPlace struct {
	Repo   string `json:"repo,omitempty"`
	Branch string `json:"branch,omitempty"`
	Model  string `json:"model,omitempty"`
}

// startPlaceOf is where a start on task n runs, for a call naming target, repo, base and
// model ("" for what it does not name): THE one rule. An agent in the cloud takes from the
// task what the call leaves out, its model by the catalogue's name for it; one on a host
// takes the repository alone.
func (s *Server) startPlaceOf(ctx context.Context, target, repo, base, model string, n notes.Note) startPlace {
	p := startPlace{Repo: firstNonBlank(repo, n.Repo), Branch: base, Model: model}
	if _, host := parseHostTarget(target); host {
		return p
	}
	p.Branch = firstNonBlank(base, n.RepoBranch)
	if target == "pod/gateway" && model == "" {
		p.Model = n.Model
		if r, ok := s.taskModelResolution(ctx, agents.KindGateway, "", n.Model); ok && r.Refusal == "" {
			p.Model = r.Model
		}
	}
	return p
}

// shownStart is the start an approval card on a task, or a session's hold, showed: kept on
// its hold, so that the start can be held to it, and shown again when the task changes.
type shownStart struct {
	TaskID int64  `json:"task_id"`
	Target string `json:"target"`
	// TextHash is the task's title and text; Place what was shown of the rest.
	TextHash string     `json:"text_hash"`
	Place    startPlace `json:"place"`
	// Call is what the CALL named itself, "" where it left it to the task.
	Call startPlace `json:"call"`
	// TaskRepo is the repository the task named, and RepoOpen that the card asked its
	// owner for one.
	TaskRepo string `json:"task_repo,omitempty"`
	RepoOpen bool   `json:"repo_open,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
	Clone    string `json:"clone,omitempty"`
}

// textHash is the hash of task n's title and text.
func textHash(n notes.Note) string {
	raw, _ := json.Marshal([]string{n.Title, n.Body})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// placeNow is where v's call would start on task n.
func (s *Server) placeNow(ctx context.Context, v shownStart, n notes.Note) startPlace {
	return s.startPlaceOf(ctx, v.Target, v.Call.Repo, v.Call.Branch, v.Call.Model, n)
}

// disagrees reports whether task n has come to name a repository that is not the one v's
// call, or its owner's choice on the card, names: no card can settle that.
func (v shownStart) disagrees(n notes.Note) bool {
	return n.Repo != "" && !strings.EqualFold(n.Repo, v.TaskRepo) && (v.RepoOpen || (v.Call.Repo != "" && !strings.EqualFold(n.Repo, v.Call.Repo)))
}

// differs reports whether a start on task n, running at run, is not the one v showed.
func (v shownStart) differs(n notes.Note, run startPlace) bool {
	return textHash(n) != v.TextHash || v.disagrees(n) || run.Branch != v.Place.Branch || run.Model != v.Place.Model ||
		(!v.RepoOpen && !strings.EqualFold(run.Repo, v.Place.Repo))
}

// errTaskNotAsShown: the task is not the one the approved card showed.
var errTaskNotAsShown = errors.New("the task changed since its start was approved")

// shownChanged is errTaskNotAsShown when the owner's approval c was given on a card that
// showed another task n than it is now. Under the reservation's lock.
//
// A card raised before this was kept has nothing to compare: it holds only for a task
// not touched since.
//
// run is where the start is about to run (startPlaceOf).
func shownChanged(c heldCompletion, n notes.Note, run startPlace) error {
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
	case d.Shown.differs(n, run):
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
	octx := ctx
	if requestOwner(ctx) != a.Owner {
		octx = s.attentionPrincipal(ctx, a.Owner) // a team's card, answered by a member
	}
	n, err := s.ext.Notes.Get(octx, d.Shown.TaskID)
	if err != nil || !d.Shown.differs(n, s.placeNow(octx, *d.Shown, n)) {
		return nil
	}
	p, _ := authz.From(ctx)
	if _, ok := s.askStartAgain(octx, d, n, p.Via == authz.ViaDevice); !ok {
		return nil
	}
	return errReleaseRefused(startTaskChanged)
}

// startAgainAnswer is agent_dispatch's answer when its approved start was refused as
// errTaskNotAsShown: the owner asked again, or the chief told to.
func (s *Server) startAgainAnswer(ctx context.Context, c heldCompletion, n notes.Note) string {
	if c.detail.Shown != nil {
		if a, ok := s.askStartAgain(ctx, c.detail, n, true); ok {
			return toolJSON(map[string]any{"held": true, "task_changed": true, ui.OwnerCardAskIDKey: a.ID, "blanks": c.detail.Blanks,
				"options": a.Options, "next": startAskedAgain})
		}
	}
	return dispatchRefusal(startNotAskedAgain, s.chiefBudgetNow(ctx))
}

// askStartAgain replaces approval card d.AskID, whose task changed, with one showing task
// n as it is now: the same request under the same request_key and held hash, on a new
// hold, so only the new card's answer can start it. ctx acts as the card's owner.
//
// away says that the owner approved and is not looking at the card: they had approved it
// already, or approve it now from their phone's notification. They are then notified, once,
// that it did not start. An owner tapping the card in muster sees the new one: no
// notification.
//
// 🔴 ok IS FALSE, WITH NOTHING CHANGED, WHEN THE NEW CARD COULD NOT BE COMPLETED
// (startAgainRefusal): the chief is then told to ask again, by its own call.
func (s *Server) askStartAgain(ctx context.Context, d heldDetail, n notes.Note, away bool) (attention.Ask, bool) {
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
	place := s.placeNow(ctx, was, n)
	if why := s.startAgainRefusal(ctx, was, n, place); why != "" {
		return fail(why, nil)
	}
	away = away || old.Status != attention.Open
	r := approvalRequest{target: was.Target, model: place.Model, repo: place.Repo, base: place.Branch, task: n, onTask: true, prompt: was.Prompt,
		trigger: d.Trigger, clone: was.Clone, refile: true, again: startAgainOpen}
	if was.RepoOpen {
		r.repo = ""
	}
	if away {
		r.again = startAgainApproved
	}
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
	was.TextHash, was.Place, was.TaskRepo = textHash(n), place, n.Repo
	d.Shown, d.TaskText = &was, taskTextOnCard(n.Body)
	if d.OfficerTask > 0 {
		d.Summary = officerCardSummary(r, handoffCard{}, false)
		if away {
			d.Summary = push.CutClusters(startAgainPush+"\n"+d.Summary, push.MaxNativeBody)
		}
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
	if away {
		s.dispatchCardFiled(ctx, a, d)
	} else {
		s.noteChiefAsk(a)
		s.attentionChanged(a.Owner, attentionAskKey(a.ID))
	}
	s.logger.Printf("agent_dispatch: task %d changed: card %d replaced by %d", n.ID, old.ID, a.ID)
	return a, true
}

// What a card that replaces another says first: startAgainOpen to an owner who is looking
// at it, startAgainApproved to one who is not (askStartAgain's away); startAgainPush is the
// latter on an officer's card's notification.
const (
	startAgainOpen     = "The task changed since you were first asked: this shows it as it is now."
	startAgainApproved = "Not started: the task changed. Approve it again if you still want it, as it is now."
	startAgainPush     = "Not started: the task changed."
)

// startAgainRefusal is why a new card for start v on task n, which would run at place,
// could not be completed, "" when it could: what agent_dispatch would refuse the approved
// call for.
func (s *Server) startAgainRefusal(ctx context.Context, v shownStart, n notes.Note, place startPlace) string {
	t, host := parseHostTarget(v.Target)
	switch {
	case v.disagrees(n):
		return "the task names another repository than the call"
	case host && !v.RepoOpen && !strings.EqualFold(place.Repo, v.Place.Repo):
		return "the clone on " + t.Host + " was settled for another repository"
	case notes.IsGated(n.Tags):
		return "the task is gated"
	}
	if why, err := s.chiefDispatchTaskRefusal(ctx, n.OwnerID, n, true); err != nil || why != "" {
		return "the task takes no start: " + why
	}
	if v.Target == "pod/gateway" {
		if r, ok := s.taskModelResolution(ctx, agents.KindGateway, v.Call.Model, n.Model); ok && r.Refusal != "" {
			return "the task's model: " + r.Refusal
		}
	}
	if place.Repo != "" && !v.RepoOpen {
		return s.connectedRepo(ctx, place.Repo)
	}
	return ""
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
	// taskTextUnread stands for it where the hold it is kept on could not be read.
	taskTextUnread = "Task text: it could not be read now. Read it on the task's page before you approve; the agent is given it."
)

// taskTextOnCard is the card's section showing task body, at most handoffCardBodyRunes
// characters, every line marked as the task's so that none can pass for a line of the
// card's.
func taskTextOnCard(body string) string {
	body = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n"))
	if body == "" {
		return ""
	}
	var lines []string
	left, cut := handoffCardBodyRunes-utf8.RuneCountInString(taskTextLead), utf8.RuneCountInString(taskTextCut)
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
		return taskTextLead + strings.Join(lines, "\n") + taskTextCut
	}
	return taskTextLead + strings.Join(lines, "\n")
}

// ---------------------------------------------------------------------------
// 🔴 THE TASK'S TEXT IS NEVER IN AN ASK'S QUESTION. A question is given back to agents: to
// the chief that asked (its delivered answer, attention_wait), and to any session that
// lists the queue (attention_list). A connected source may have written the task, and its
// words reach an agent only inside the plugin fence (task_kickoff.go). So the text has a
// field of its own — an approval card's on its hold (heldDetail.TaskText), a confirmation
// card's on the card (attention.StepUpCard.TaskText) — and is put beside the question
// only where a card is drawn for its owner: withTaskText, and the step-up card's own
// drawing. TestTheTasksTextIsReadOnlyForItsOwner holds the readers to that list.
// ---------------------------------------------------------------------------

// taskTextOf is the task's text approval card a shows its owner, "" for none.
func (s *Server) taskTextOf(ctx context.Context, a attention.Ask) string {
	st := s.hostDispatches()
	if st == nil || !a.OwnerCard || !slices.Contains(a.Options, declineLabel) {
		return ""
	}
	h, found, _ := cachedHold(ctx, a.ID)
	if !found {
		if requestOwner(ctx) != a.Owner {
			ctx = s.attentionPrincipal(ctx, a.Owner) // a team's card, which its reader may read
		}
		var err error
		if h, err = st.CardHoldByAsk(ctx, a.ID); errors.Is(err, plugins.ErrHoldNotFound) {
			return ""
		} else if err != nil {
			return taskTextUnread
		}
	}
	var d heldDetail
	if json.Unmarshal(h.Detail, &d) != nil {
		return taskTextUnread
	}
	return d.TaskText
}

// withTaskText is ask a for a page that draws it for its owner: its question, and the
// task's text after it. Never for an agent, and never stored.
func (s *Server) withTaskText(ctx context.Context, a attention.Ask) attention.Ask {
	if text := s.taskTextOf(ctx, a); text != "" {
		a.Question += "\n\n" + text
	}
	return a
}
