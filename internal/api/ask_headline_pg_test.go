package api

import (
	"context"
	"encoding/json"
	"html"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/suggest"
)

// AN ASK'S HEADLINE (ask_headline.go), on a real Postgres, through the real
// attention_ask door and the real push fan-out, with a fake summary model.

const (
	hlQuestion = "I found two buckets in the nightly export job while checking the backups. Which one should the export write to from now on?"
	// hlFirst is hlQuestion's first sentence: its headline until (or without)
	// a summary.
	hlFirst   = "I found two buckets in the nightly export job while checking the backups."
	hlSummary = "Pick the bucket the nightly export writes to"
)

// gatedHeadline is a fake summary model: it answers text once release is
// closed (nil: at once), and counts its calls.
type gatedHeadline struct {
	text    string
	release chan struct{}
	mu      sync.Mutex
	calls   int
}

func (g *gatedHeadline) Headline(ctx context.Context, _ int64, _ string) (suggest.HeadlineGeneration, error) {
	g.mu.Lock()
	g.calls++
	g.mu.Unlock()
	if g.release != nil {
		select {
		case <-g.release:
		case <-ctx.Done():
			return suggest.HeadlineGeneration{}, ctx.Err()
		}
	}
	return suggest.HeadlineGeneration{Text: g.text}, nil
}

func (g *gatedHeadline) n() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

// hlFixture is an attention fixture whose operator has a browser and a paired
// phone, and whose server makes headline summaries with gen (no suggested
// replies: only the headline's half of the enrichment runs).
type hlFixture struct {
	*attnFixture
	raw         *rawPusher
	web, native string
	gen         *gatedHeadline
	h           *suggest.Headliner
}

func newHLFixture(t *testing.T, gen *gatedHeadline, off bool) *hlFixture {
	t.Helper()
	f := &hlFixture{raw: &rawPusher{}, web: ep("hl-web"), native: ep("hl-native"), gen: gen}
	f.h = &suggest.Headliner{Gen: gen, Off: off, OptedIn: func(context.Context, int64) bool { return true }}
	f.attnFixture = newAttnFixture(t, func(ext *Extensions, _ *pgxpool.Pool) {
		store := &memPush{}
		claim(t, store, 1, f.web)
		store.nextID++
		var sub push.Subscription
		sub.Endpoint, sub.Keys.P256dh, sub.Keys.Auth = f.native, "k", "a"
		store.devs = append(store.devs, push.Device{ID: store.nextID, OwnerID: 1, Sub: sub, Kind: push.KindAndroid})
		ext.Push = push.NewService(store, f.raw, push.VAPIDConfig{PublicKey: "k"}, nil)
		ext.AskHeadlines = f.h
	})
	return f
}

func (f *hlFixture) settle() {
	f.srv.WaitForAskSuggestions()
	f.srv.WaitForPushes()
}

// askWith files an ask through attention_ask with args.
func (f *hlFixture) askWith(t *testing.T, args map[string]any) int64 {
	t.Helper()
	text, isErr, rpc := f.tool(t, f.opTok, attentionAskTool, args)
	if rpc != nil || isErr {
		t.Fatalf("ask: %v %s", rpc, text)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.ID <= 0 {
		t.Fatalf("ask answered %s", text)
	}
	return out.ID
}

// TestTheHeadlineArgumentIsStoredAndLeadsTheCardThePageAndThePush: an
// attention_ask with `headline` stores it, and its Asks card, its page and
// its notification lead with it — the push's first line — with the question
// whole behind it. No summary is asked for (the asker gave a headline).
func TestTheHeadlineArgumentIsStoredAndLeadsTheCardThePageAndThePush(t *testing.T) {
	gen := &gatedHeadline{text: hlSummary}
	f := newHLFixture(t, gen, false)
	id := f.askWith(t, map[string]any{"question": hlQuestion, "headline": "  Which bucket\nfor the export?  ", "options": []string{"Old", "New"}})
	f.settle()
	a, err := f.attn.Get(asUser(1), id)
	if err != nil || a.Headline != "Which bucket for the export?" || a.HeadlineSummary != "" {
		t.Fatalf("stored headline %q summary %q (%v)", a.Headline, a.HeadlineSummary, err)
	}
	if gen.n() != 0 {
		t.Fatalf("a summary was asked for an ask with the asker's headline: %d calls", gen.n())
	}
	phone := sentTo[push.PayloadV2](t, f.raw, f.native)
	if len(phone) != 1 || !strings.HasPrefix(phone[0].Body, "Which bucket for the export?\nOptions: Old · New\nI found two buckets in the nightly export job") ||
		utf8.RuneCountInString(phone[0].Body) > push.MaxNativeBody {
		t.Fatalf("the phone's pushes: %+v", phone)
	}
	feed := f.page(t, attentionPath)
	if !strings.Contains(feed, `data-ask-headline="asker"><span data-ask-headline-text>Which bucket for the export?</span>`) ||
		!strings.Contains(feed, `data-ask-full-question data-attention-text>`) {
		t.Errorf("the Asks card does not lead with the headline and hold the full question")
	}
	page := f.page(t, askPagePath(id))
	if !strings.Contains(page, `data-ask-headline="asker"><span data-ask-headline-text>Which bucket for the export?</span>`) || !strings.Contains(page, "data-ask-read-more") {
		t.Errorf("the ask page does not lead with the headline and a Read more")
	}
}

// TestAMissingHeadlineFallsBackThenTheSummaryArrivesMarked: an attention_ask
// with NO headline is accepted; its first push goes out at once, led by the
// question's first sentence (the model still held); once the model answers,
// the summary is stored apart from the asker's (headline_summary), the ask is
// re-pushed ONCE as an update led by "Summary: …", and the card marks it as a
// summary. One model call.
func TestAMissingHeadlineFallsBackThenTheSummaryArrivesMarked(t *testing.T) {
	gen := &gatedHeadline{text: hlSummary, release: make(chan struct{})}
	f := newHLFixture(t, gen, false)
	id := f.askWith(t, map[string]any{"question": hlQuestion, "options": []string{"Old", "New"}})
	f.srv.WaitForPushes()
	first := sentTo[push.PayloadV2](t, f.raw, f.native)
	if len(first) != 1 || first[0].Update || !strings.HasPrefix(first[0].Body, hlFirst+"\nOptions: Old · New\n") {
		t.Fatalf("the first push (the model still held): %+v", first)
	}
	close(gen.release)
	f.settle()
	if gen.n() != 1 {
		t.Fatalf("%d model calls, want 1", gen.n())
	}
	a, err := f.attn.Get(asUser(1), id)
	if err != nil || a.HeadlineSummary != hlSummary || a.Headline != "" {
		t.Fatalf("stored headline %q summary %q (%v)", a.Headline, a.HeadlineSummary, err)
	}
	all := sentTo[push.PayloadV2](t, f.raw, f.native)
	if len(all) != 2 || !all[1].Update || all[1].Tag != first[0].Tag || !strings.HasPrefix(all[1].Body, "Summary: "+hlSummary+"\nOptions: Old · New\n") {
		t.Fatalf("the phone's pushes, want the first and ONE update: %+v", all)
	}
	feed := f.page(t, attentionPath)
	if !strings.Contains(feed, `data-ask-headline="summary"><span class="`) || !strings.Contains(feed, `data-ask-summary-pill>Summary</span><span class="ml-1.5" data-ask-headline-text>`+hlSummary+`</span>`) {
		t.Errorf("the Asks card does not mark the summary as one")
	}
}

// TestTheKillSwitchMakesNoSummaryCall: MUSTER_ASK_HEADLINES=off (Off) — the
// model is never called, nothing is stored, and the ask is pushed once,
// led by its first sentence.
func TestTheKillSwitchMakesNoSummaryCall(t *testing.T) {
	gen := &gatedHeadline{text: hlSummary}
	f := newHLFixture(t, gen, true)
	id := f.askWith(t, map[string]any{"question": hlQuestion})
	f.settle()
	if gen.n() != 0 {
		t.Fatalf("the kill switch made %d model calls", gen.n())
	}
	a, err := f.attn.Get(asUser(1), id)
	if err != nil || a.HeadlineSummary != "" {
		t.Fatalf("stored summary %q (%v)", a.HeadlineSummary, err)
	}
	if all := sentTo[push.PayloadV2](t, f.raw, f.native); len(all) != 1 || !strings.HasPrefix(all[0].Body, hlFirst+"\n") {
		t.Fatalf("the phone's pushes: %+v", all)
	}
}

// TestTheSenderLineIsThePushTitleEndToEnd: the title the phone was sent, the
// Asks card's sender line and the ask page's heading are one text.
func TestTheSenderLineIsThePushTitleEndToEnd(t *testing.T) {
	f := newHLFixture(t, &gatedHeadline{text: hlSummary}, true)
	id := f.askWith(t, map[string]any{"question": "Ship it tonight?", "headline": "Ship tonight?"})
	f.settle()
	phone := sentTo[push.PayloadV2](t, f.raw, f.native)
	if len(phone) != 1 || phone[0].Title != f.op.Name+" asks" {
		t.Fatalf("the phone's push: %+v", phone)
	}
	card := cardSender(f.page(t, attentionPath))
	m := headingRe.FindStringSubmatch(f.page(t, askPagePath(id)))
	if card != phone[0].Title || m == nil || html.UnescapeString(m[1]) != phone[0].Title {
		t.Fatalf("push %q, card %q, page %v", phone[0].Title, card, m)
	}
}

// TestAnOfficersAskCarriesItsHeadline: a builtin officer's
// officer_ask_person headline (builtin.Asker.Raise) is stored on the
// Attention ask it becomes, and leads its card.
func TestAnOfficersAskCarriesItsHeadline(t *testing.T) {
	f := newHLFixture(t, &gatedHeadline{text: hlSummary}, true)
	id, err := officerAsker{f.srv}.Raise(context.Background(), officers.Officer{ID: "marketing:example", Owner: 1}, builtin.AskAbout{}, hlQuestion, "Which export bucket?", nil, false, time.Hour, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// muster's own ask (no agent): the fixture's cleanup, which deletes its
	// agents' asks, never reaches it, and an open one left behind would be
	// counted on every later test's Asks page.
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE id = $1`, id)
	})
	f.settle()
	a, err := f.attn.Get(asUser(1), id)
	if err != nil || a.Headline != "Which export bucket?" {
		t.Fatalf("stored headline %q (%v)", a.Headline, err)
	}
	if feed := f.page(t, attentionPath); !strings.Contains(feed, `data-ask-headline="asker"><span data-ask-headline-text>Which export bucket?</span>`) {
		t.Errorf("the officer's card does not lead with its headline")
	}
}
