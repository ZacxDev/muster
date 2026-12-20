package api

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A RUN, OPENED AS A CHAT (operator: "clicking on these when we're looking at
// past runs I should be able to click in and view the session as a chat … and
// then actually continue with them"; docs/officers-builtin.md "A run as a
// chat").
//
//	GET  /officers/{officer}?tab=chat&run=<item>   the Chat tab on that run
//	GET  /officers/{officer}/chat-log?run=<item>   its log (htmx)
//	GET  /officers/{officer}/chat-questions?run=<item>  its run card (htmx)
//	POST /officers/{officer}/chat {text, run}      a follow-up on it
//
// No route of its own: the Chat tab's doors, with the run named.
//
// WHERE A RUN RAN. A builtin officer's run is one of its items, worked in its
// instance's OWN conversation (the instance's latest session that is no
// chat lane — where the wake loop's prompt goes). The item records which copy
// ran it (officer_items.ran_by, 0257: written by the claim, kept after the
// item finishes) and when (claimed_at, and its finish): the Chat tab draws
// that conversation over that span, read-only, from the turn that started it
// (runConversation).
//
// 🔴 A FOLLOW-UP NEVER WRITES INTO THAT CONVERSATION. It is where the
// officer's next run goes: words written there would be read by its queue
// work, and an old run continued there would hijack the next. A follow-up is
// a chat lane of its own (officers.OperatorRunChatID: one per person and
// run), on the officer's instance beside its queue work, exactly as the
// person's chat is — never the instance's latest session
// (agents.ClassifySessionKey reads it as a lane, and as THAT person's). Its
// first turn tells the officer which run it follows up and what muster
// records of it (officers.OperatorRunChatFirstTurn).
//
// 🔴 WHO: the people who may chat with the officer (officerChatAvailable —
// its owner, or a manager of its team), on every door, before the run is
// read. The run's conversation is the officer's own (any of those people
// opens the same one); the follow-up is the person's own, as their chat is:
// another manager never reads it (otherPersonsOfficerChat, unchanged, reads
// its key as the person's).
//
// NOT A RUN: a follow-up queues no item. It is not in Activity, never counted
// as a schedule's run (How it runs counts items by their schedule_name), and
// never held by the budget; its model spend is booked to the officer's usage
// as every chat turn's is (runOperatorChat).
// ---------------------------------------------------------------------------

// officerRunParam names a run (its item's id) on the Chat tab's doors.
const officerRunParam = "run"

// officerRunGoneWords answers a follow-up on a run that is not (or no longer)
// one the person may open.
const officerRunGoneWords = "That run is not one you can open here. Reload the page."

// officerChat is one of a person's chats with an officer: their own chat
// (run nil), or their follow-up on one of its runs.
type officerChat struct {
	id  string
	run *builtin.Run
	// about is what the follow-up's first turn says of its run (runAbout).
	about string
}

// firstTurn is the chat's first turn as its lane sends and stores it.
func (c officerChat) firstTurn(o officers.Officer, words string) string {
	if c.run == nil {
		return officers.OperatorChatFirstTurn(o, words)
	}
	return officers.OperatorRunChatFirstTurn(o, c.about, words)
}

// personOfficerChat is person uid's own chat with o.
func personOfficerChat(uid int64, o officers.Officer) officerChat {
	return officerChat{id: officers.OperatorChatID(uid, o.Owner, o.ID)}
}

// runOfficerChat is person uid's follow-up on o's run.
func runOfficerChat(uid int64, o officers.Officer, run builtin.Run) officerChat {
	return officerChat{id: officers.OperatorRunChatID(uid, o.Owner, o.ID, run.ID), run: &run, about: runAbout(run)}
}

// runChatHref is THE link that opens officer id's run item as a chat: its
// Chat tab, on that run.
func runChatHref(sc officerScope, id string, item int64) string {
	return officerHref(sc, id, "") + joinQuery(sc, officerTabParam+"="+officerTabChat+"&"+officerRunParam+"="+strconv.FormatInt(item, 10)) + "#" + officerChatSectionID
}

// officerRunFor is officerRunOf for officer id of scope sc (its view read).
func (s *Server) officerRunFor(ctx context.Context, sc officerScope, id, raw string) (builtin.Run, bool) {
	v, found, err := s.officerView(ctx, sc.Owner, id)
	if err != nil {
		s.logger.Printf("officers: read officer %s of %d for a run: %v", id, sc.Owner, err)
		return builtin.Run{}, false
	}
	if !found {
		return builtin.Run{}, false
	}
	return s.officerRunOf(ctx, sc, v, raw)
}

// officerRunOf is officer v's run raw (an item id) for the viewer, ok false
// when it is none they may open.
//
// 🔴 THE GATE IS THE CHAT'S, FIRST: only a person who may chat with v here
// (officerChatAvailable) opens or continues one of its runs — whatever door
// asked — and only then is the run read, as the PERSON (row-level security
// hides every other owner's items; RunOf answers only v's own).
func (s *Server) officerRunOf(ctx context.Context, sc officerScope, v declaredOfficerView, raw string) (builtin.Run, bool) {
	if s.officerStore == nil {
		return builtin.Run{}, false
	}
	return openRun(sc, v, raw, func(id int64) (builtin.Run, error) {
		run, err := s.officerStore.RunOf(ctx, sc.Owner, v.ID, id)
		if err != nil && !errors.Is(err, builtin.ErrNotFound) {
			s.logger.Printf("officers: read run %d of %s: %v", id, v.ID, err)
		}
		return run, err
	})
}

// openRun is THE rule for opening officer v's run raw in scope sc: the
// chat's gate (officerChatAvailable: its owner, or a manager of its team, on
// a builtin officer) BEFORE anything is read, then a run id, then read(id) —
// the store's read as the person, which answers only v's own items.
func openRun(sc officerScope, v declaredOfficerView, raw string, read func(int64) (builtin.Run, error)) (builtin.Run, bool) {
	if !officerChatAvailableTo(sc, v) {
		return builtin.Run{}, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return builtin.Run{}, false
	}
	run, err := read(id)
	if err != nil || run.ID != id {
		return builtin.Run{}, false
	}
	return run, true
}

// runTrigger is run's record as the Activity feed's trigger reads it.
func runTrigger(run builtin.Run) builtin.ItemTrigger {
	return builtin.ItemTrigger{ID: run.ID, Kind: run.Kind, SubjectKey: run.SubjectKey, Origin: run.Origin, Schedule: run.Schedule, Requested: run.Requested, CreatedAt: run.CreatedAt}
}

// runTitle is run's title as its Activity card's: its headline, else what
// its schedule or kind does (itemFallbackTitle).
func runTitle(run builtin.Run) string {
	return itemTitle(builtin.ActivityItem{ID: run.ID, Kind: run.Kind, Schedule: run.Schedule, Headline: run.Headline})
}

// runStateWords is how run stands, in the Activity chips' words.
func runStateWords(run builtin.Run) string {
	switch {
	case run.Status == officers.StatusEscalated || run.Status == officers.StatusWaiting:
		return "Needs you"
	case run.Status == "claimed":
		return "Working…"
	case run.Status == "open":
		return "Not started yet"
	case run.Outcome == "no_action":
		return "Nothing to do"
	}
	return "Did something"
}

// runAboutSummaryRunes bounds the summary a follow-up's first turn carries.
const runAboutSummaryRunes = 3000

// runAbout is what a follow-up's first turn tells the officer of its run:
// muster's record of it, for the officer (it is never drawn: the Chat tab
// cuts the first turn's header, officers.OperatorChatHeaderCut).
func runAbout(run builtin.Run) string {
	var b strings.Builder
	fmt.Fprintf(&b, "item %d, kind %s, subject %s, queued %s (%s).", run.ID, run.Kind, run.SubjectKey, run.CreatedAt.UTC().Format(time.RFC3339), itemTriggerWords(runTrigger(run)))
	if p := builtin.SchedulePrompt(run.Payload); p != "" {
		fmt.Fprintf(&b, " It was sent: %s.", p)
	}
	if run.RanBy != "" && run.ClaimedAt != nil {
		fmt.Fprintf(&b, " Instance %s took it at %s.", run.RanBy, run.ClaimedAt.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(&b, " Status %s", run.Status)
	if run.Outcome != "" {
		fmt.Fprintf(&b, ", outcome %s", run.Outcome)
	}
	b.WriteString(".")
	for _, f := range []struct{ label, text string }{{"Your headline", run.Headline}, {"Checked", run.Checked}, {"Did", run.Did},
		{"Proposes", run.Proposes}, {"Needs them", run.NeedsYou}} {
		if strings.TrimSpace(f.text) != "" {
			fmt.Fprintf(&b, " %s: %s.", f.label, strings.TrimSpace(f.text))
		}
	}
	if sum := strings.TrimSpace(run.Summary); sum != "" {
		if r := []rune(sum); len(r) > runAboutSummaryRunes {
			sum = string(r[:runAboutSummaryRunes]) + "…"
		}
		fmt.Fprintf(&b, " Your summary: %s", sum)
	}
	b.WriteString(fmt.Sprintf(" Read the item again with %s if you need more. You cannot show confirm cards or open attached files in this chat: for an approval, ask them to continue in their own chat with you.", officers.ToolItems))
	return b.String()
}

// How much of a run's conversation the Chat tab draws.
const (
	// runLinesCap bounds the messages drawn.
	runLinesCap = 200
	// runTurnLookback is how far before its claim the turn that took the
	// item is looked for (its prompt: the run's first line).
	runTurnLookback = 30 * time.Minute
	// runEndSkew is how far past its finish a run's last messages may be
	// dated (the reply stored after the item's completion).
	runEndSkew = 10 * time.Second
)

// runConversation is what run did, as the Chat tab draws it: the messages of
// the instance that ran it (ran_by) on its OWN conversation — never a chat
// lane — from the prompt of the turn that took it (the last message muster
// sent it at or before its claim) to its finish, oldest first; or why it has
// none ("" when lines are drawn). Read as o's owner, after the chat's gate.
func (s *Server) runConversation(ctx context.Context, sc officerScope, v declaredOfficerView, o officers.Officer, run builtin.Run) (lines []ui.ChatLine, more bool, why string) {
	switch {
	case run.Status == "open":
		return nil, false, "It has not started this run yet."
	case run.RanBy == "" || run.ClaimedAt == nil:
		return nil, false, "Which of its copies ran this was not recorded, so what it did there cannot be shown. Its report is above."
	}
	rd, ok := s.ext.Agents.(agents.RunMessageStore)
	if !ok {
		return nil, false, "What it did in this run cannot be read here."
	}
	octx := s.officerPrincipal(ctx, o.Owner)
	a, err := s.ext.Agents.GetByName(octx, run.RanBy)
	// 🔴 ONLY ONE OF v's OWN INSTANCES (as Show session's link, and the chat's
	// session: operatorChatSession).
	if err != nil || a.OwnerID != sc.Owner || !s.isOfficerInstance(sc.Owner, v.ID, a.Name) {
		return nil, false, "The copy that ran it is gone, so what it did there cannot be shown. Its report is above."
	}
	end := s.officerNow()
	if run.Finished() {
		end = run.UpdatedAt
	}
	msgs, more, err := rd.RunMessages(octx, a.ID, run.ClaimedAt.Add(-runTurnLookback), end.Add(runEndSkew), runLinesCap*2)
	if err != nil {
		s.logger.Printf("officers: %s: read run %d's conversation: %v", v.ID, run.ID, err)
		return nil, false, "What it did in this run could not be read just now."
	}
	msgs = fromRunTurn(msgs, *run.ClaimedAt)
	if len(msgs) > runLinesCap {
		msgs, more = msgs[:runLinesCap], true
	}
	if len(msgs) == 0 {
		return nil, false, "Its conversation holds nothing from this run any more."
	}
	lines = chatLinesOf(msgs)
	for i := range lines {
		if lines[i].Role == "user" && (lines[i].Kind == "" || lines[i].Kind == "text") {
			// What muster sent it, never the person's own words.
			lines[i].Typer = runSentTyper
		}
	}
	return lines, more, ""
}

// runSentTyper labels what muster sent the officer in a run's conversation.
const runSentTyper = "Sent to it"

// fromRunTurn is msgs (oldest first, read from before a claim at claimed)
// from the turn that took the item: its last user text at or before
// claimed. With none, the messages from claimed on.
func fromRunTurn(msgs []agents.ChatMessage, claimed time.Time) []agents.ChatMessage {
	start := -1
	for i, m := range msgs {
		if m.CreatedAt.After(claimed) {
			break
		}
		if m.Role == "user" && (m.Kind == "" || m.Kind == "text") {
			start = i
		}
	}
	if start >= 0 {
		return msgs[start:]
	}
	for i, m := range msgs {
		if !m.CreatedAt.Before(claimed) {
			return msgs[i:]
		}
	}
	return nil
}

// runVersion is the version of its instructions run ran with — the one in
// force when it took the item (the newest change before then: a builtin
// instance's claim is refused while its charter is newer than its last read,
// officers.CharterGated) — 0 when muster no longer knows (older than the
// type's kept changes, or not taken yet).
func (s *Server) runVersion(ctx context.Context, sc officerScope, officer string, run builtin.Run) int {
	if run.ClaimedAt == nil || s.officerStore == nil {
		return 0
	}
	edits, err := s.officerStore.CharterEditsOf(ctx, sc.Owner, officer, run.ClaimedAt.Add(time.Nanosecond), 1)
	if err != nil {
		s.logger.Printf("officers: read %s's instruction changes for run %d: %v", officer, run.ID, err)
		return 0
	}
	if len(edits) == 0 {
		return 0
	}
	return edits[0].Version
}

// runCardHTML is the Chat tab's head on a run (in its questions slot): what
// woke it and when, how it ended, what it was sent, the instructions it ran
// with, what the conversation below is, and the way back to the person's
// own chat.
func (s *Server) runCardHTML(ctx context.Context, sc officerScope, v declaredOfficerView, run builtin.Run) string {
	esc := html.EscapeString
	now := s.officerNow()
	var b strings.Builder
	b.WriteString(`<section class="flex min-w-0 flex-col gap-2 rounded-xl bg-bg px-3 py-3 ring-1 ring-inset ring-edge" data-run-card="` + strconv.FormatInt(run.ID, 10) + `">`)
	b.WriteString(`<p class="flex flex-wrap items-baseline gap-2 text-xs text-fg2"><span class="font-medium" data-run-card-trigger>` + esc(itemTriggerWords(runTrigger(run))) + `</span>` +
		ui.RelativeWhenHTML("", run.CreatedAt, now) + `</p>`)
	b.WriteString(`<p class="flex flex-wrap items-baseline gap-2 break-words text-sm font-semibold text-fg"><span class="text-xs font-medium text-fg2" data-run-card-state>` + esc(runStateWords(run)) + `</span>` +
		`<span data-run-card-title>` + esc(runTitle(run)) + `</span></p>`)
	b.WriteString(runSentHTML(run.Payload, "It was sent"))
	if n := s.runVersion(ctx, sc, v.ID, run); n > 0 {
		b.WriteString(`<p class="text-xs text-fg2" data-run-card-version="` + strconv.Itoa(n) + `">It ran with version ` + strconv.Itoa(n) + ` of its instructions.</p>`)
	}
	b.WriteString(`<p class="text-xs text-fg2" data-run-card-note>Above the line in the conversation: what it did in this run. Write below to follow up: it answers here, in a conversation of its own, and its next runs are not affected.</p>`)
	b.WriteString(`<a href="` + esc(officerHref(sc, v.ID, "")+joinQuery(sc, officerTabParam+"="+officerTabChat)+"#"+officerChatSectionID) + `" class="` + ui.OfficerFeedRunLinkClass + `" data-run-card-back>Back to your chat with it</a>`)
	b.WriteString(`</section>`)
	return b.String()
}

// runSentHTML says what an item's payload sends its officer (lead: "It was
// sent", "It is sent"): its prompt (builtin.SchedulePrompt), folded to its
// first lines with the rest a tap away, or that it is sent no message of
// its own and works from its instructions. The prompt is drawn as written,
// as text.
func runSentHTML(payload []byte, lead string) string {
	p := builtin.SchedulePrompt(payload)
	if p == "" {
		return `<p class="text-xs text-fg2" data-run-sent="none">` + html.EscapeString(lead) + ` no message of its own: it works from its instructions.</p>`
	}
	return `<div class="flex min-w-0 flex-col gap-1" data-run-sent="prompt"><p class="text-xs font-medium text-fg2">` + html.EscapeString(lead) + `:</p>` + promptFoldHTML(p) + `</div>`
}

// promptFoldHTML is a prompt drawn as written: its first lines
// (charterPreview's cut), and the whole of it behind "Show all" when that
// cut anything.
func promptFoldHTML(p string) string {
	esc := html.EscapeString
	short := charterPreview(p)
	if short == strings.TrimSpace(p) {
		return `<p class="whitespace-pre-wrap break-words text-sm text-fg" data-prompt-text>` + esc(p) + `</p>`
	}
	return `<details class="group min-w-0" data-prompt-fold><summary class="cursor-pointer list-none">` +
		`<p class="whitespace-pre-wrap break-words text-sm text-fg group-open:hidden" data-prompt-preview>` + esc(short) + `</p>` +
		`<span class="text-xs font-medium text-accent group-open:hidden">Show all</span></summary>` +
		`<p class="whitespace-pre-wrap break-words text-sm text-fg" data-prompt-text>` + esc(p) + `</p></details>`
}

// runSplitNode is the line between a run's conversation and the person's
// follow-up on it, in the Chat tab's log: what is above it, or why nothing
// is (why).
func runSplitNode(why string, more bool) g.Node {
	words := "Above: what it did in this run. Below: your follow-up."
	if why != "" {
		words = why + " Below: your follow-up."
	} else if more {
		words = "Above: the start of what it did in this run (it is longer than is shown here). Below: your follow-up."
	}
	return g.Raw(`<p class="my-2 border-t border-line pt-2 text-center text-xs text-fg2" role="separator" data-run-split>` + html.EscapeString(words) + `</p>`)
}

// officerRunChatLogView is the Chat tab's log on run for the viewer: the
// run's conversation (runConversation), the line, then their follow-up on it
// (its lane's messages, the person's chat's rule: operatorChatRows), live as
// the person's chat is.
func (s *Server) officerRunChatLogView(ctx context.Context, sc officerScope, v declaredOfficerView, o officers.Officer, run builtin.Run) ui.AgentDetailView {
	uid := authz.MustFrom(ctx).UserID
	chat := runOfficerChat(uid, o, run)
	runLines, more, why := s.runConversation(ctx, sc, v, o, run)
	lv := s.officerChatLogViewOf(ctx, sc, v, o, chat)
	lv.Messages = append(runLines, lv.Messages...)
	lv.SplitAt, lv.Split = len(runLines), runSplitNode(why, more)
	return lv
}

// officerRunFromRequest is the run r names (officerRunParam, in its query)
// for the viewer; named reports that it names one at all.
func (s *Server) officerRunFromRequest(ctx context.Context, r *http.Request, sc officerScope, v declaredOfficerView) (run builtin.Run, named, ok bool) {
	raw := r.URL.Query().Get(officerRunParam)
	if raw == "" {
		return builtin.Run{}, false, false
	}
	run, ok = s.officerRunOf(ctx, sc, v, raw)
	return run, true, ok
}

// officerRunAttachOffWords is a follow-up's muted paperclip: why.
const officerRunAttachOffWords = "Files can be attached in your own chat with it, not in a follow-up on a run."
