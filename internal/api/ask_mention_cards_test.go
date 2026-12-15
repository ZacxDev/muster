package api

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// mentionAsks is an attention store holding asks of several owners whose Get
// answers EVERY owner's row — row-level security rolled back, the worst case —
// so a card for another owner's ask can only be refused by the server's own
// owner check (askHasPage).
type mentionAsks struct {
	attention.Store
	rows map[int64]attention.Ask
}

func (m mentionAsks) Get(_ context.Context, id int64) (attention.Ask, error) {
	if a, ok := m.rows[id]; ok {
		return a, nil
	}
	return attention.Ask{}, attention.ErrNotFound
}

// Open is the principal's open rows, as the store's row-level security reads
// them (the chief chat's pin, chiefPinnedAsks).
func (m mentionAsks) Open(ctx context.Context) ([]attention.Ask, error) {
	return openRowsOf(ctx, m.rows), nil
}

// openRowsOf is rows' open asks owned by ctx's principal, by id.
func openRowsOf(ctx context.Context, rows map[int64]attention.Ask) []attention.Ask {
	var out []attention.Ask
	for _, a := range rows {
		if a.Status == attention.Open && a.Owner == requestOwner(ctx) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// The fixture's asks. Every question is distinct from every other and from
// every id, so a leak of one cannot hide behind another.
const (
	askPlain     = int64(501) // owner 1's agent fix-login (41), open, two options
	askAnswered  = int64(502)
	askExpired   = int64(503)
	askCancelled = int64(504)
	askTheirs    = int64(505) // owner 2's
	askStepUp    = int64(506) // owner 1's step-up card (a content-set approval)
	askTeam      = int64(507) // a team's (900) a member sees
	askToChief   = int64(508)
	askOwnerCard = int64(509)
	askMulti     = int64(510)
	askTask      = int64(511)
	askNoOptions = int64(512)
	askNotice    = int64(513)
)

func mentionAskRows(now time.Time) map[int64]attention.Ask {
	agent := attention.Asker{AgentID: 41, Label: "fix-login"}
	open := func(id, owner int64, q string, opts ...string) attention.Ask {
		return attention.Ask{ID: id, Kind: attention.KindAsk, Owner: owner, Asker: agent, Question: q, Options: opts,
			Status: attention.Open, CreatedAt: now.Add(-10 * time.Minute), ExpiresAt: now.Add(time.Hour)}
	}
	rows := map[int64]attention.Ask{
		askPlain:     open(askPlain, 1, "Ship the retry fix?\nIt touches the billing path.", "Ship it", "Hold"),
		askAnswered:  open(askAnswered, 1, "Which replica region?", "east", "west"),
		askExpired:   open(askExpired, 1, "Rotate the staging key?", "rotate"),
		askCancelled: open(askCancelled, 1, "Retire the old runner?"),
		askTheirs:    open(askTheirs, 2, "Owner two private plan?", "yes"),
		askTeam:      open(askTeam, 900, "Team shared budget?", "raise"),
		askToChief:   open(askToChief, 1, "Chief only question?", "a"),
		askOwnerCard: open(askOwnerCard, 1, "Start the proposed agent?", "Start", "Don't start"),
		askMulti:     open(askMulti, 1, "Which suites to run?", "unit", "e2e"),
		askTask:      open(askTask, 1, "Task needs you?", "Release"),
		askNoOptions: open(askNoOptions, 1, "Free text only?"),
		askNotice:    open(askNotice, 1, "A session went quiet."),
	}
	set := func(id int64, f func(*attention.Ask)) { a := rows[id]; f(&a); rows[id] = a }
	set(askAnswered, func(a *attention.Ask) { a.Status, a.Answer = attention.Answered, "east" })
	set(askExpired, func(a *attention.Ask) { a.Status = attention.Expired })
	set(askCancelled, func(a *attention.Ask) { a.Status = attention.Cancelled })
	set(askStepUp, func(a *attention.Ask) {
		*a = open(askStepUp, 1, "Approve content set #4?", "Confirm", "Refuse")
		a.Asker = attention.Asker{System: true, Label: hostDecisionLabel}
		a.StepUp = &attention.StepUpCard{Tool: pluginContentSetDecideTool, Title: "Approve a content set?", Why: "the launch week"}
	})
	set(askToChief, func(a *attention.Ask) { a.ToChief = true })
	set(askOwnerCard, func(a *attention.Ask) { a.OwnerCard = true })
	set(askMulti, func(a *attention.Ask) { a.Multi = true })
	set(askTask, func(a *attention.Ask) { a.Asker, a.TaskID = attention.Asker{System: true, Label: "task"}, 77 })
	set(askNotice, func(a *attention.Ask) { a.Kind = attention.KindNotice })
	return rows
}

// mentionAgents is cardsAgents with the one-row read an ask's source name
// takes (humanName).
type mentionAgents struct{ cardsAgents }

func (m mentionAgents) Get(ctx context.Context, id int64) (agents.Agent, error) {
	for _, a := range m.rows(ctx) {
		if a.ID == id {
			return a, nil
		}
	}
	return agents.Agent{}, pgx.ErrNoRows
}

// ListSessions: the fixture's chief keeps no chats of record, so none is its
// primary and none is archived (the chief chat's pin, chiefPinnedAsks).
func (m mentionAgents) ListSessions(context.Context, int64) ([]agents.ChatSession, error) { return nil, nil }

// mentionServer is cardsServer (session_cards_test.go) with mentionAsks.
func mentionServer(t *testing.T) (*Server, time.Time) {
	t.Helper()
	s := cardsServer(t)
	now := time.Date(2031, 3, 4, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	ext := s.ext
	ext.Attention = mentionAsks{rows: mentionAskRows(now)}
	ext.Agents = mentionAgents{}
	s.UseExtensions(ext)
	return s, now
}

func askMarker(id int64) string { return ui.AskMentionMarker(id) }

// TestAnAskMarkerResolvesOnlyTheOwnersOwn: in the chief's chat, a marker
// naming one of the OWNER's asks draws its card — open, answered, expired and
// cancelled each in words, the title the question's first line, who asked,
// the link that opens it on the Attention view — and one naming another
// owner's ask, a team's ask the owner can see, a question put to the chief or
// an id that does not exist draws the SAME plain words, and nothing of it.
func TestAnAskMarkerResolvesOnlyTheOwnersOwn(t *testing.T) {
	s, _ := mentionServer(t)
	html := chiefLog(t, s, cardsAs(1), "open "+askMarker(askPlain)+"; answered "+askMarker(askAnswered)+"; expired "+askMarker(askExpired)+
		"; cancelled "+askMarker(askCancelled)+"; theirs "+askMarker(askTheirs)+"; team "+askMarker(askTeam)+
		"; chief "+askMarker(askToChief)+"; ghost "+askMarker(999999)+"; key [[attention:ask-501]].")
	if n := strings.Count(html, `data-ask-card="`); n != 5 {
		t.Fatalf("%d cards, want 5 (four states and the key):\n%s", n, html)
	}
	for _, want := range []string{
		`data-ask-card="open" data-ask-card-id="501"`, `data-ask-card="answered" data-ask-card-id="502"`,
		`data-ask-card="expired" data-ask-card-id="503"`, `data-ask-card="cancelled" data-ask-card-id="504"`,
		`>Ship the retry fix?</a>`, `>It touches the billing path.</span>`, `<span data-ask-card-source="">fix-login</span>`, `>10 min ago</time>`,
		`href="/attention/open/ask-501"`,
		"; theirs an ask; team an ask; chief an ask; ghost an ask; key <span",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the log lacks %s:\n%s", want, html)
		}
	}
	for _, leak := range []string{"Owner two", "Team shared", "Chief only", "505", "507", "508", "999999", "[[ask:"} {
		if strings.Contains(html, leak) {
			t.Errorf("the log draws %q:\n%s", leak, html)
		}
	}
}

// TestAnotherOwnersAskDrawsExactlyWhatAnUnknownIdDraws: byte for byte, so
// nothing on the page tells "exists, not yours" from "does not exist". The
// control: owner 2, whose ask it is, gets its card.
func TestAnotherOwnersAskDrawsExactlyWhatAnUnknownIdDraws(t *testing.T) {
	s, _ := mentionServer(t)
	for _, other := range []int64{askTheirs, askTeam, askToChief} {
		theirs := chiefLog(t, s, cardsAs(1), "see "+askMarker(other)+" now")
		ghost := chiefLog(t, s, cardsAs(1), "see "+askMarker(999999)+" now")
		if theirs != ghost {
			t.Errorf("ask %d draws differently from an unknown id:\n%s\n%s", other, theirs, ghost)
		}
	}
	if html := chiefLog(t, s, cardsAs(2), askMarker(askTheirs)); !strings.Contains(html, `data-ask-card="open" data-ask-card-id="505"`) {
		t.Errorf("owner 2's own ask is not their card:\n%s", html)
	}
}

// TestOnlyAPlainOpenAskAnswersInPlace: of every kind of ask the owner has,
// ONLY an open question of a session's or an agent's — with options, several
// to tick, or none (typed) — or the chief's own question card (an owner card,
// ownerCardAnswersInline) draws controls, and its form posts to EXACTLY the
// action the Attention view's own answer form posts to. A step-up card (a
// content-set approval: "Confirm it's you" instead), a task's ask, a notice
// and every closed one is a card that only opens it.
func TestOnlyAPlainOpenAskAnswersInPlace(t *testing.T) {
	s, now := mentionServer(t)
	rows := mentionAskRows(now)
	for id, a := range rows {
		c, ok := s.askMentionCard(cardsAs(a.Owner), id)
		if a.ToChief {
			if ok {
				t.Errorf("ask %d (to the chief) has a card", id)
			}
			continue
		}
		if !ok {
			t.Errorf("ask %d draws no card for its owner", id)
			continue
		}
		wantInline := id == askPlain || id == askTheirs || id == askTeam || id == askMulti || id == askNoOptions || id == askOwnerCard
		if got := c.AnswerPath != ""; got != wantInline {
			t.Errorf("ask %d answers in place: %v, want %v (%+v)", id, got, wantInline, c)
		}
	}
	c, _ := s.askMentionCard(cardsAs(1), askPlain)
	feed := askAnswerFormHTML(askItem(rows[askPlain]), "501", askFormPlace{})
	action := regexp.MustCompile(`<form method="POST" action="([^"]+)"`).FindStringSubmatch(feed)
	if action == nil || action[1] != c.AnswerPath || c.AnswerPath != "/attention/asks/501/answer" {
		t.Fatalf("the card posts to %q, the Attention view's form to %v", c.AnswerPath, action)
	}
	if c, _ := s.askMentionCard(cardsAs(1), askMulti); !c.Multi || len(c.Options) != 2 {
		t.Errorf("the multi-select card is not drawn with its boxes: %+v", c)
	}
	html := chiefLog(t, s, cardsAs(1), askMarker(askStepUp))
	if strings.Contains(html, "<button") || strings.Contains(html, "<form") || strings.Contains(html, "<textarea") {
		t.Errorf("a step-up card draws an answer control:\n%s", html)
	}
	if !strings.Contains(html, `href="/attention/asks/506" hx-boost="false" data-ask-card-stepup=""`) {
		t.Errorf("the step-up card does not offer its sign-in on its own page:\n%s", html)
	}
	if !strings.Contains(html, `>Approve a content set?</a>`) || !strings.Contains(html, `<span data-ask-card-source="">muster</span>`) {
		t.Errorf("the step-up card is not titled by its own title and source:\n%s", html)
	}
}

// TestAskAnswersInlineSaysNoToEachKind is the rule's table, one field at a
// time from the plain ask, so each refusal is its own field's.
func TestAskAnswersInlineSaysNoToEachKind(t *testing.T) {
	base := mentionAskRows(time.Now())[askPlain]
	if !askAnswersInline(base, 1) {
		t.Fatal("the plain ask is not answerable in place")
	}
	for name, f := range map[string]func(*attention.Ask){
		"not open":       func(a *attention.Ask) { a.Status = attention.Expired },
		"a notice":       func(a *attention.Ask) { a.Kind = attention.KindNotice },
		"step-up":        func(a *attention.Ask) { a.StepUp = &attention.StepUpCard{Title: "x"} },
		"system":         func(a *attention.Ask) { a.Asker = attention.Asker{System: true} },
		"owner card":     func(a *attention.Ask) { a.OwnerCard = true },
		"to the chief":   func(a *attention.Ask) { a.ToChief = true },
		"a task's":       func(a *attention.Ask) { a.TaskID = 9 },
		"another owner":  func(a *attention.Ask) { a.Owner = 2 },
		"no viewer":      func(a *attention.Ask) { a.Owner = 0 },
		"answered in it": func(a *attention.Ask) { a.Status = attention.AnsweredInSession },
	} {
		a := base
		a.Options = append([]string(nil), base.Options...)
		f(&a)
		viewer := int64(1)
		if name == "no viewer" {
			viewer = 0
		}
		if askAnswersInline(a, viewer) {
			t.Errorf("%s: answerable in place", name)
		}
	}
}

// TestTheChiefIsToldTheAskMarker: attention_list — the tool that hands out
// ask ids and keys — ends with the note, word for word.
func TestTheChiefIsToldTheAskMarker(t *testing.T) {
	const want = " To name one of these asks to your owner, write [[ask:<its ask_id>]] (or [[attention:<its key>]] for an ask's key): " +
		"muster draws it as a card with its question, who asked, how long ago and whether it is open, answered or expired, which they can answer there or tap to open."
	if askCardToolNote != want {
		t.Fatalf("the note changed:\n%s", askCardToolNote)
	}
	d := chiefAttentionToolDefs()
	if len(d) != 1 || d[0].Name != attentionListTool || !strings.HasSuffix(d[0].Description, want) {
		t.Fatalf("attention_list does not end with the note: %+v", d)
	}
}

// TestChiefCardsHaveOneWiring is the SEAM between the chief's two chat
// surfaces (the stored log and the streamed reply) and the cards: both turn
// cards on through withChiefCards, and nothing else turns any card on. The
// ledger fails when a caller is added OR removed.
func TestChiefCardsHaveOneWiring(t *testing.T) {
	want := map[string]int{
		"agents.go withChiefCards(":              1,
		"session_cards.go withChiefCards(":       1,
		"ask_mention_cards.go withChiefCards(":   1, // its definition
		"ask_mention_cards.go WithSessionCards(": 1,
		"ask_mention_cards.go WithAskCards(":     1,
	}
	got := map[string]int{}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"withChiefCards(", "WithSessionCards(", "WithAskCards("} {
			if n := strings.Count(string(b), call); n > 0 {
				got[f+" "+call] = n
			}
		}
	}
	keys := func(m map[string]int) []string {
		var out []string
		for k, v := range m {
			out = append(out, k+"="+strings.Repeat("|", v))
		}
		sort.Strings(out)
		return out
	}
	if strings.Join(keys(got), "\n") != strings.Join(keys(want), "\n") {
		t.Errorf("the chief cards' wiring changed:\n got  %v\n want %v", keys(got), keys(want))
	}
}
