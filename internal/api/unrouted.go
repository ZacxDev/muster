package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/plugins"
)

// A PLUGIN MESSAGE THE CHIEF DID NOT ACT ON BECOMES AN ASK, raised by muster
// (a system asker) on the attention sweep: the rules, and why, are in
// docs/plugins.md#a-message-the-chief-does-not-act-on; the SQL is
// internal/plugins unrouted.go.

const pluginMessageSettleToolName = "plugin_message_settle"

// unroutedNoAction is the ask's one offered answer.
const unroutedNoAction = "No action needed"

// unroutedSweepBatch bounds how many asks one sweep raises, and closes.
const unroutedSweepBatch = 50

// unroutedPreviewRunes bounds the message body the ask quotes.
const unroutedPreviewRunes = 600

func pluginMessageSettleToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: pluginMessageSettleToolName,
		Description: "Record that a plugin message delivered to you needs nothing more — a notice, a status update, a " +
			"newsletter, a person's message that asks for nothing, or one dealt with some other way — and why. Saying so in your chat records nothing: " +
			"a message you neither route to a session, nor answer with reply_draft, nor cite in task_create_gated, nor ask your owner about, nor " +
			"settle here is handed back to you once, and then put in front of your owner as an ask; settling it after " +
			"that withdraws the ask. Settling sends nothing to anyone. Your reason is recorded with the message and shown " +
			"to your owner. A message already settled keeps its first reason.",
		Parameters: objSchema(map[string]any{
			"message_id": map[string]any{"type": "integer", "description": "The plugin message (its message_id)."},
			"reason":     strProp("Why it needs nothing more, in a sentence. At most 2000 characters."),
		}, "message_id", "reason")}
}

func (s *Server) toolPluginMessageSettle(ctx context.Context, a agents.Agent, arguments string) string {
	if s.ext.Plugins == nil {
		return toolErr("%s is not available: plugins are not enabled on this deployment", pluginMessageSettleToolName)
	}
	var in struct {
		MessageID int64  `json:"message_id"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil || in.MessageID <= 0 {
		return toolErr("arguments are {message_id, reason}")
	}
	m, fresh, err := s.ext.Plugins.SettleMessage(ctx, a.ID, agentOwnerID(a), in.MessageID, in.Reason)
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		return toolErr("message_id %d is not a plugin message delivered to you", in.MessageID)
	case errors.Is(err, plugins.ErrInvalid):
		return toolErr("%s", strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
	default:
		s.logger.Printf("plugins: agent %d settle message %d: %v", a.ID, in.MessageID, err)
		return toolErr("the message could not be settled")
	}
	out := map[string]any{"message_id": m.ID, "settled": true, "reason": *m.SettleReason,
		"next": "Nothing more to do: no ask will be raised for it, and one already raised is withdrawn."}
	if !fresh {
		out["already_settled"] = true
		out["next"] = "It was already settled; its first reason is kept."
	}
	return toolJSON(out)
}

// unroutedNowTime is the unrouted-message sweep's clock (a test's, else the wall
// clock).
func (s *Server) unroutedNowTime() time.Time {
	if s.unroutedNow != nil {
		return s.unroutedNow()
	}
	return time.Now()
}

// sweepUnroutedMessages is the attention sweep's unrouted-message step: raise
// an ask for every message now due one (plugins.UnroutedDue), then close every
// open one whose message has since been dispositioned. Nothing without the
// plugin store.
func (s *Server) sweepUnroutedMessages(ctx context.Context) {
	if s.ext.Plugins == nil {
		return
	}
	asOf := s.unroutedNowTime()
	ctx = withPRReadBudget(ctx, prReadsPerPass) // settleClosedPRMessage's GitHub reads, this pass
	due, err := s.ext.Plugins.UnroutedDue(ctx, asOf, unroutedSweepBatch)
	if err != nil {
		s.logger.Printf("plugins: unrouted messages: %v", err)
	}
	capped := 0
	for _, m := range due {
		if s.settleClosedPRMessage(s.attentionPrincipal(ctx, m.OwnerID), m, closedPRViaAsk) {
			continue // a review of a pull request already merged or closed: settled, no ask
		}
		if errors.Is(s.raiseUnroutedAsk(ctx, m), attention.ErrTooMany) {
			capped++
		}
	}
	if capped > 0 {
		// The owner's open asks are at MaxOpenPerOwner; each is retried on the
		// next sweep. One line per sweep, not one per message.
		s.logger.Printf("plugins: %d unrouted message(s) wait for an ask: their owner's open asks are at the cap (%d)", capped, attention.MaxOpenPerOwner)
	}
	closing, err := s.ext.Plugins.UnroutedAsksToClose(ctx, unroutedSweepBatch)
	if err != nil {
		s.logger.Printf("plugins: unrouted asks to close: %v", err)
	}
	for _, u := range closing {
		if _, err := s.cancelAsk(s.attentionPrincipal(ctx, u.OwnerID), u.AskID); err != nil && !errors.Is(err, attention.ErrNotOpen) {
			s.logger.Printf("plugins: close ask %d (message %d was acted on): %v", u.AskID, u.MessageID, err)
		}
	}
}

// raiseUnroutedAsk raises the ask for message m, as its owner, and tells the
// owner's devices — or notes a status message (messageNeedsNoAnswer) as a
// closed notice (noteMessage); ErrTooMany when the owner's open asks are at
// the cap. A disposition racing it is caught by the next sweep's close;
// a second sweep racing it, by the unique link (an ask) or the one-notice
// index (a note).
func (s *Server) raiseUnroutedAsk(ctx context.Context, m plugins.Message) error {
	octx := s.attentionPrincipal(ctx, m.OwnerID)
	if messageNeedsNoAnswer(m) {
		if err := s.noteMessage(octx, m, notedSweepWhere()); notedSaid(err) == "" {
			return err
		}
		return nil
	}
	return s.raiseMessageAsk(octx, m, s.unroutedQuestion(octx, m), "")
}

// errNoOpenAsk: a raise met an ask for the message that is no longer open to
// the owner (open in the row, past its expiry, not yet swept): nothing is in
// front of the owner, and the caller must not say otherwise.
var errNoOpenAsk = errors.New("the message's last ask is past its expiry and not yet closed")

// errMessageSettled: the message is settled, so no ask is raised for it.
var errMessageSettled = errors.New("the message is already settled")

// openAskReader reads whether a message has an ask open to its owner now
// (plugins.PGStore.OpenAskForMessage).
type openAskReader interface {
	OpenAskForMessage(ctx context.Context, messageID int64) (bool, error)
}

// raiseMessageAsk raises muster's ask about message m — at most ONE OPEN per
// message (attention_asks_one_open_per_plugin_message, migration 0231: a new
// one once the last is closed) — with question and headline (muster's own
// one-line headline, which the card and the notification lead with; "" for
// none), as octx's principal (m's owner), and tells the owner's devices. nil means an ask about m is OPEN to
// the owner now: this one, or one already open (a raise racing another).
// Its answer settles the message (settleAnsweredMessage); the unrouted-message
// sweep closes it once the message is acted on.
func (s *Server) raiseMessageAsk(octx context.Context, m plugins.Message, question, headline string) error {
	_, err := s.fileMessageAsk(octx, m, question, headline)
	return err
}

// fileMessageAsk is raiseMessageAsk with the ask it filed: the zero Ask when one was
// open already.
func (s *Server) fileMessageAsk(octx context.Context, m plugins.Message, question, headline string) (attention.Ask, error) {
	// A settled message needs nothing more: an ask raised for it would be
	// cancelled by the next unrouted sweep (its message is dispositioned), a
	// stray push to the owner.
	if m.SettleReason != nil {
		return attention.Ask{}, errMessageSettled
	}
	ask, err := s.ext.Attention.Create(octx, attention.New{
		Asker:           attention.Asker{System: true, Label: attention.SystemAskerLabel},
		Question:        question,
		Headline:        headline,
		Options:         []string{unroutedNoAction},
		PluginMessageID: m.ID,
	})
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "attention_asks_one_open_per_plugin_message":
		// One is open in the row: raised first by another sweep or call. It
		// is in front of the owner only while it has not expired.
		if r, ok := s.ext.Plugins.(openAskReader); ok {
			open, rerr := r.OpenAskForMessage(octx, m.ID)
			if rerr != nil {
				return attention.Ask{}, rerr
			}
			if !open {
				return attention.Ask{}, errNoOpenAsk
			}
		}
		return attention.Ask{}, nil
	case errors.Is(err, attention.ErrTooMany):
		return attention.Ask{}, err // the caller logs once per sweep
	case err != nil:
		s.logger.Printf("plugins: raise an ask for message %d: %v", m.ID, err)
		return attention.Ask{}, err
	}
	s.askFiled(ask)
	return ask, nil
}

// messageNeedsNoAnswer is THE rule for whether a message muster would put in
// front of the owner needs nothing from them: its plugin DECLARED it a status
// message (plugins.MessageIn.Class "status": it reports something and asks
// nothing). A plugin field, never a reading of the message's words.
//
// 🔴 NOT no_reply. no_reply says nobody may REPLY to the message, not that
// nobody needs to ACT on it: a release approval or a pull-request review
// arrives no_reply and still needs the owner. A no_reply message without the
// status mark is asked about as any other (raiseMessageAsk).
func messageNeedsNoAnswer(m plugins.Message) bool { return m.IsStatus() }

// noteMessage's outcomes. errMessageNoted: recorded as a closed notice and
// settled. errMessageNotedUnsettled: recorded, but the settle failed, so the
// message is NOT settled (the chief must not be told it is).
// errMessageAlreadyNoted: a notice for the message already exists
// (attention_asks_one_notice_per_plugin_message): another route or sweep
// recorded it first, and nothing was filed again.
var (
	errMessageNoted          = errors.New("the message asks nothing: it was recorded as a notice and settled")
	errMessageNotedUnsettled = errors.New("the message asks nothing: it was recorded as a notice, but could not be settled")
	errMessageAlreadyNoted   = errors.New("the message was already recorded as a notice")
)

// notedSaid is what the chief's refused route says for each of noteMessage's
// outcomes; "" for any other error.
func notedSaid(err error) string {
	const what = "muster recorded it for your owner as a notice, not a question: its plugin marked it a status message, " +
		"which asks nothing of your owner"
	const escalate = " If your owner must act on it, file a task (task_create_gated) or ask them (ask_owner); otherwise nothing more to do."
	switch {
	case errors.Is(err, errMessageNoted):
		return what + ", and it is now settled." + escalate
	case errors.Is(err, errMessageNotedUnsettled):
		return what + ". It could not be marked settled, so it may still show as awaiting you; do not route it again." + escalate
	case errors.Is(err, errMessageAlreadyNoted):
		return "muster already recorded it for your owner as a notice (its plugin marked it a status message); nothing more to do."
	}
	return ""
}

// notedRouteWhere is noteMessage's where for a message the chief could not
// route (why: unresolvedRouteWhy).
func notedRouteWhere(why string) string {
	return "Not routed to a session: " + fence.Sanitize(why) + "."
}

// notedSweepWhere is noteMessage's where for a message the unrouted-message
// sweep found not acted on.
func notedSweepWhere() string {
	return strconv.Itoa(int(plugins.UnroutedAskAfter/time.Minute)) +
		" minutes after it reached your chief, it is not routed to a session, has no reply draft, and was not settled."
}

// noteMessage records message m — a status message (messageNeedsNoAnswer) —
// for the owner as a NOTICE FILED CLOSED (attention.New.Closed): on the Done
// tab, the Notices filter and search, with the whole message, its state "No
// action needed" (attention.Ask.NotedMessage), true by the plugin's own
// declaration. where says how it got here (notedRouteWhere,
// notedSweepWhere). It is never open, so it is not counted, needs no Dismiss
// and pushes nothing. As octx's principal (m's owner).
//
// 🔴 AT MOST ONE NOTICE PER MESSAGE, IN THE DATABASE: the notice is filed
// first, under attention_asks_one_notice_per_plugin_message, so two routes or
// a route and a sweep racing it file one (the loser gets
// errMessageAlreadyNoted). The message is then settled as muster
// (plugins.SettledByMuster); the two stores are two transactions, so a failed
// settle is REPORTED (errMessageNotedUnsettled), never claimed done. A later
// route or sweep files nothing either way: the index refuses a second notice,
// and the sweep skips a message with any ask (internal/plugins unroutedDue).
func (s *Server) noteMessage(octx context.Context, m plugins.Message, where string) error {
	if m.SettleReason != nil {
		return errMessageSettled
	}
	question, headline := s.notedMessageQuestion(octx, m, where)
	a, err := s.ext.Attention.Create(octx, attention.New{
		Asker:           attention.Asker{System: true, Label: attention.SystemAskerLabel},
		Question:        question,
		Headline:        headline,
		Notice:          true,
		Closed:          true,
		PluginMessageID: m.ID,
	})
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "attention_asks_one_notice_per_plugin_message":
		return errMessageAlreadyNoted
	case err != nil:
		s.logger.Printf("plugins: record message %d as a notice: %v", m.ID, err)
		return err
	}
	s.attentionChanged(a.Owner, attentionAskKey(a.ID))
	settler, ok := s.ext.Plugins.(plugins.PRReviewSettler)
	if !ok {
		return errMessageNotedUnsettled
	}
	reason := plugins.SettledByMuster + "a status message that asks nothing of the owner (its plugin declared class status); " +
		"recorded for the owner as notice " + strconv.FormatInt(a.ID, 10)
	if err := settler.SettleAsMuster(octx, m.ID, reason, "noted"); err != nil {
		s.logger.Printf("plugins: settle message %d after recording it as notice %d: %v", m.ID, a.ID, err)
		return errMessageNotedUnsettled
	}
	return errMessageNoted
}

// notedMessageQuestion is the notice noteMessage files for message m, and its
// headline: the message first (messageHeadline, as an ask about a message
// leads), then why nothing is asked and how it got here (where), then the
// message (messageDetails).
func (s *Server) notedMessageQuestion(ctx context.Context, m plugins.Message, where string) (question, headline string) {
	head := messageHeadline(s.pluginLabel(ctx, m), m)
	q := head + "\n\nNo action needed: its plugin marked it a status message, which asks nothing of you, so muster " +
		"recorded it here and asked you nothing. " + where + "\n\n" + messageDetails(m)
	return fence.Cut(q, attention.MaxQuestionRunes), head
}

// pluginLabel is the label of message m's plugin, sanitised, as a sentence
// names it ("a plugin" when it cannot be read).
func (s *Server) pluginLabel(ctx context.Context, m plugins.Message) string {
	if p, err := s.ext.Plugins.Plugin(ctx, m.PluginID); err == nil {
		return fence.Sanitize(p.Label)
	}
	return "a plugin"
}

// unroutedQuestion is the ask for message m: muster's sentence, then who sent
// it (with the UNVERIFIED mark unless the plugin verified the sender), its
// subject, its plugin and id, and a bounded preview of
// its body — every outside field sanitised.
func (s *Server) unroutedQuestion(ctx context.Context, m plugins.Message) string {
	return unroutedQuestionText(s.pluginLabel(ctx, m), m)
}

// unroutedIntro starts every unrouted-message ask's question: the marker
// unroutedPushText recognises it by.
const unroutedIntro = "A message from "

// unroutedQuestionText is the unrouted-message ask's question for message m
// of the plugin labelled label (already sanitised).
func unroutedQuestionText(label string, m plugins.Message) string {
	q := unroutedIntro + label + " has not been acted on: " + strconv.Itoa(int(plugins.UnroutedAskAfter/time.Minute)) +
		" minutes after it reached your chief, it is not routed to a session, has no reply draft, and was not settled.\n\n" +
		messageAskBody(m)
	return fence.Cut(q, attention.MaxQuestionRunes)
}

// messageAskBody is an ask about message m after muster's first sentence: who
// sent it, its subject and id, a bounded preview of its body (every outside
// field sanitised), and what an answer does.
func messageAskBody(m plugins.Message) string {
	return messageDetails(m) + "\n\n" +
		"Your answer settles the message, with your answer as the reason; it sends nothing to the sender. " +
		"To reply, ask your chief to draft one."
}

// messageDetails is message m as every record of it shows it: who sent it
// (its raw sender, with the UNVERIFIED mark unless the plugin verified it: the
// full provenance), its subject and id, and a bounded preview of its body,
// every outside field sanitised.
func messageDetails(m plugins.Message) string {
	subject := fence.Sanitize(m.Subject)
	if strings.TrimSpace(subject) == "" {
		subject = "(none)"
	}
	return "From: " + plugins.SenderText(m) + "\n" +
		"Subject: " + subject + "\n" +
		"Message: " + strconv.FormatInt(m.ID, 10) + "\n\n" +
		fence.Sanitize(fence.Cut(m.Body, unroutedPreviewRunes))
}

// headlineUnverifiedMark follows an unverified sender on an ask's first line
// (messageHeadline): short, so the 80-character headline keeps the subject.
const headlineUnverifiedMark = "(unverified)"

// messageHeadline is message m of the plugin labelled label (already
// sanitised) on one line, as an ask about it leads: "<label>: <sender> —
// <subject>", or "<label>: <sender>" when it has no subject. The sender is
// the plugin's display name for it (sender_name) when it sent one, else the
// raw sender, sanitised either way, with no id: the body's From line carries
// the raw sender and the full UNVERIFIED mark (messageDetails).
//
// 🔴 AN UNVERIFIED SENDER KEEPS A SHORT MARK HERE (headlineUnverifiedMark),
// display name or not: this line leads the push and the Asks list, and a name
// alone there would let anyone who can post through the plugin read as the
// person they name. A verified sender has none.
func messageHeadline(label string, m plugins.Message) string {
	who := fence.Sanitize(m.Sender)
	if m.SenderName != nil {
		if name := strings.TrimSpace(fence.Sanitize(*m.SenderName)); name != "" {
			who = name
		}
	}
	if !m.SenderVerified {
		who += " " + headlineUnverifiedMark
	}
	h := label + ": " + who
	if subject := strings.TrimSpace(fence.Sanitize(m.Subject)); subject != "" {
		h += " — " + subject
	}
	return h
}

// unroutedPushText is the compact form of an unrouted-message ask's question
// for its NOTIFICATION — "From: <sender> · Subject: <subject>" — and whether q
// is one (muster's own unroutedQuestionText format; the page keeps the whole
// question). The intro is ~150 characters of muster's sentence, so the
// 200-character body would otherwise never reach the subject.
//
// ⚠ IT READS MUSTER'S OWN FORMAT BACK: the From and Subject lines are taken at
// their FIRST occurrence after the intro, which muster wrote before any outside
// text, and TestTheUnroutedAskPushIsCompact pins the pair (this function over
// unroutedQuestionText's output), so a change to the question's shape reddens
// there rather than silently falling back. An unverified sender's long mark is
// shortened to the one-line note the Asks page uses.
func unroutedPushText(q string) (string, bool) {
	if !strings.HasPrefix(q, unroutedIntro) {
		return "", false
	}
	field := func(name string) (string, bool) {
		i := strings.Index(q, "\n"+name+": ")
		if i < 0 {
			return "", false
		}
		rest := q[i+len(name)+3:]
		if j := strings.IndexByte(rest, '\n'); j >= 0 {
			rest = rest[:j]
		}
		return rest, true
	}
	from, ok1 := field("From")
	subject, ok2 := field("Subject")
	if !ok1 || !ok2 {
		return "", false
	}
	from = strings.Replace(from, plugins.UnverifiedSenderMark, unverifiedSenderNote, 1)
	return "From: " + from + " · Subject: " + subject, true
}

// settleAnsweredMessage settles the message ask a — just answered by the
// owner — was raised for, if any, with the answer as the reason
// (plugins.SettleByAsk; nothing for any other ask).
func (s *Server) settleAnsweredMessage(ctx context.Context, a attention.Ask) {
	if s.ext.Plugins == nil {
		return
	}
	if _, err := s.ext.Plugins.SettleByAsk(ctx, a.ID, a.Answer); err != nil {
		s.logger.Printf("plugins: settle the message ask %d was raised for: %v", a.ID, err)
	}
}
