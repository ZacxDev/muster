// Command pagesfix is the Pages screens spec's fixture
// (e2e/tests/pages-declutter.spec.ts): an owner's pages, written through the
// real store (internal/pages: row-level security, versions, links and
// responses as in production), whose counts are pairwise distinct so each
// badge the list draws can only come from one place.
//
//	DATABASE_URL=…_e2e MUSTER_CONNECTOR_ENCRYPTION_KEY=<base64 32 bytes> \
//	  go run ./e2e/pagesfix seed <owner>    prints the pages as JSON
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix clear <owner>
//	DATABASE_URL=…_e2e MUSTER_CONNECTOR_ENCRYPTION_KEY=… \
//	  go run ./e2e/pagesfix phone <owner>    the phone page (pages-phone.spec.ts), {page, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix phone-clear <owner>
//	DATABASE_URL=…_e2e MUSTER_CONNECTOR_ENCRYPTION_KEY=… \
//	  go run ./e2e/pagesfix themed <owner>   the theme page (pages-theme-width.spec.ts), {page, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix themed-clear <owner>
//	  go run ./e2e/pagesfix dictate <owner>    the dictation pages (pages-field-mic.spec.ts), {page, html, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix dictate-clear <owner>
//	  go run ./e2e/pagesfix review <owner>    the review page (pages-review.spec.ts), {page, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix review-clear <owner>
//	  go run ./e2e/pagesfix rank <owner>    the ranking review page (pages-review.spec.ts), {page, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix rank-clear <owner>
//	  go run ./e2e/pagesfix starts <owner>    the page whose Approve starts an agent (pages-review.spec.ts), {page, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix starts-clear <owner>
//	  go run ./e2e/pagesfix chat <owner>    the chat page (pages-chat.spec.ts), {page, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix chat-clear <owner>
//	  go run ./e2e/pagesfix embeds <owner>     pages that embed others (pages-embeds.spec.ts), {page, token, shared, sharedToken, private, large, largeToken, guideToken, turn}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix embeds-clear <owner>
//	  go run ./e2e/pagesfix display <owner>    the display blocks' page (pages-display-blocks.spec.ts), {page, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix display-clear <owner>
//	  go run ./e2e/pagesfix fleet <owner>    the fleet blocks' page (pages-fleet-blocks.spec.ts), {page, token}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix fleet-clear <owner>
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix titled <owner> <title>   one plain page (palette-everything.spec.ts); prints its id
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix titled-clear <owner> <title>
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix search <owner>   the search pages (pages-search.spec.ts), {venue, budget, notes, room, ledger, number}
//	DATABASE_URL=…_e2e go run ./e2e/pagesfix search-clear <owner>
//
// phone and phone-clear touch only the page titled PhoneTitle; themed and
// themed-clear only the page titled ThemedTitle; dictate and
// dictate-clear only the two titled DictateTitle; review and review-clear
// only the one titled ReviewTitle; rank and rank-clear only the one titled
// RankTitle; chat and chat-clear only the one titled ChatTitle; titled and
// titled-clear only the pages titled <title>.
//
// The pages (all synthetic), each made by a mirrored session ("Release
// helper" on host "laptop"), times set back so each reads as a real age:
//
//   - "Quarter plan": 4 versions, no link, no reply;
//   - "Launch notes": 1 version, its live share link, 3 replies;
//   - "Venue survey": 1 version, 2 links waiting for the owner, 1 live
//     one-off link, 2 revoked and 1 declined;
//   - "Budget review": 2 versions, its live share link, 1 reply, 1 waiting;
//   - a page whose long title must wrap whole words, ending in one unbroken
//     string longer than a phone is wide: 1 version, nothing else.
//
// seed first deletes every page of the owner's (this e2e database's only), and
// so do search and search-clear (searchPages).
//
// 🔴 IT REFUSES ANY DATABASE WHOSE NAME DOES NOT END IN "_e2e" (e2edb.Check).
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/e2e/internal/e2edb"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/pages"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "pagesfix:", err)
		os.Exit(1)
	}
}

// LongTitle is the wrapping page's title: whole words, then one unbroken run.
const LongTitle = "Launch thread: approve the announcement text and the media before anything is posted " +
	"Supercalifragilisticexpialidociouslylongunbrokenwordthatisfarwiderthanaphone"

func run(args []string) error {
	dsn := os.Getenv("DATABASE_URL")
	if err := e2edb.Check(dsn); err != nil {
		return err
	}
	titled := len(args) == 3 && (args[0] == "titled" || args[0] == "titled-clear")
	if !titled && (len(args) != 2 || (args[0] != "seed" && args[0] != "clear" && args[0] != "phone" && args[0] != "phone-clear" &&
		args[0] != "themed" && args[0] != "themed-clear" && args[0] != "dictate" && args[0] != "dictate-clear" && args[0] != "search" && args[0] != "search-clear" &&
		args[0] != "review" && args[0] != "review-clear" && args[0] != "rank" && args[0] != "rank-clear" && args[0] != "starts" && args[0] != "starts-clear" && args[0] != "chat" && args[0] != "chat-clear" &&
		args[0] != "embeds" && args[0] != "embeds-clear" && args[0] != "display" && args[0] != "display-clear" && args[0] != "fleet" && args[0] != "fleet-clear" &&
		args[0] != "live" && args[0] != "live-clear" && args[0] != "live-publish" && args[0] != "live-data")) {
		return fmt.Errorf("usage: pagesfix seed <owner> | clear <owner> | phone <owner> | phone-clear <owner> | embeds <owner> | embeds-clear <owner> | display <owner> | display-clear <owner> | fleet <owner> | fleet-clear <owner> | themed <owner> | themed-clear <owner> | dictate <owner> | dictate-clear <owner> | review <owner> | review-clear <owner> | rank <owner> | rank-clear <owner> | starts <owner> | starts-clear <owner> | chat <owner> | chat-clear <owner> | titled <owner> <title> | titled-clear <owner> <title> | search <owner> | search-clear <owner> | live <owner> | live-clear <owner> | live-publish <owner> | live-data <owner>")
	}
	owner, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || owner <= 0 {
		return fmt.Errorf("owner %q is not a user id", args[1])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	role := authz.RoleMember
	if owner == authz.OperatorUserID {
		role = authz.RoleAdmin
	}
	// AS the owner, never the system scope: row-level security confines the
	// seed to that owner's rows.
	as := authz.WithPrincipal(ctx, authz.Principal{UserID: owner, Role: role, Via: authz.ViaSession})
	if args[0] == "live-publish" || args[0] == "live-data" {
		return liveStep(as, pages.NewPG(pool), args[0])
	}
	if strings.HasPrefix(args[0], "search") {
		if _, err := pool.Exec(as, `DELETE FROM pages`); err != nil || args[0] == "search-clear" {
			return err
		}
		return searchPages(as, pages.NewPG(pool))
	}
	if strings.HasPrefix(args[0], "embeds") {
		// Only the embeds' pages: every other page is left alone.
		if _, err := pool.Exec(as, `DELETE FROM pages WHERE title = ANY($1)`, []string{EmbedsTitle, EmbedSharedTitle, EmbedPrivateTitle, LargeTitle, LargeGuideTitle, LargeShortTitle, LargeTurnTitle, LargeTidesTitle}); err != nil {
			return err
		}
	}
	if titled {
		// Only the pages titled args[2]: every other page is left alone.
		if _, err := pool.Exec(as, `DELETE FROM pages WHERE title = $1`, args[2]); err != nil || args[0] == "titled-clear" {
			return err
		}
		return titledPage(as, pages.NewPG(pool), args[2])
	}
	if strings.HasPrefix(args[0], "phone") || strings.HasPrefix(args[0], "themed") || strings.HasPrefix(args[0], "review") ||
		strings.HasPrefix(args[0], "dictate") ||
		strings.HasPrefix(args[0], "rank") || strings.HasPrefix(args[0], "starts") || strings.HasPrefix(args[0], "chat") || strings.HasPrefix(args[0], "display") ||
		strings.HasPrefix(args[0], "fleet") || strings.HasPrefix(args[0], "live") {
		// Only the phone, theme, dictation, review, ranking, chat or live page:
		// every other page of the owner's is left alone.
		title := PhoneTitle
		switch {
		case strings.HasPrefix(args[0], "themed"):
			title = ThemedTitle
		case strings.HasPrefix(args[0], "dictate"):
			title = DictateTitle
		case strings.HasPrefix(args[0], "review"):
			title = ReviewTitle
		case strings.HasPrefix(args[0], "rank"):
			title = RankTitle
		case strings.HasPrefix(args[0], "starts"):
			title = StartsTitle
		case strings.HasPrefix(args[0], "chat"):
			title = ChatTitle
		case strings.HasPrefix(args[0], "display"):
			title = DisplayTitle
		case strings.HasPrefix(args[0], "fleet"):
			title = FleetTitle
		case strings.HasPrefix(args[0], "live"):
			title = LiveTitle
		}
		if _, err := pool.Exec(as, `DELETE FROM pages WHERE title = $1`, title); err != nil || strings.HasSuffix(args[0], "-clear") {
			return err
		}
	} else if strings.HasPrefix(args[0], "embeds") {
		// cleared above
	} else if _, err := pool.Exec(as, `DELETE FROM pages`); err != nil || args[0] == "clear" {
		return err
	}
	if args[0] == "embeds-clear" {
		return nil // cleared above
	}
	// The server's link key, so the share links made here are its own.
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("MUSTER_CONNECTOR_ENCRYPTION_KEY")))
	if err != nil {
		return fmt.Errorf("MUSTER_CONNECTOR_ENCRYPTION_KEY: %w", err)
	}
	st, err := pages.NewPG(pool).WithLinkKey(key)
	if err != nil {
		return err
	}
	if args[0] == "embeds" {
		return embedPages(as, st)
	}
	if args[0] == "phone" {
		return linkedPage(as, st, PhoneTitle, phoneBlocks())
	}
	if args[0] == "themed" {
		return linkedPage(as, st, ThemedTitle, themedBlocks())
	}
	if args[0] == "dictate" {
		return dictatePages(as, st)
	}
	if args[0] == "review" {
		return linkedPage(as, st, ReviewTitle, reviewBlocks())
	}
	if args[0] == "rank" {
		return linkedPage(as, st, RankTitle, rankBlocks())
	}
	if args[0] == "starts" {
		return linkedPage(as, st, StartsTitle, startsBlocks())
	}
	if args[0] == "chat" {
		return linkedPage(as, st, ChatTitle, chatBlocks())
	}
	if args[0] == "display" {
		return linkedPage(as, st, DisplayTitle, displayBlocks())
	}
	if args[0] == "fleet" {
		return linkedPage(as, st, FleetTitle, fleetBlocks(time.Now()))
	}
	if args[0] == "live" {
		return linkedPage(as, st, LiveTitle, liveBlocks(1))
	}
	out, err := seed(as, st)
	if err != nil {
		return err
	}
	// Set the times back, so each reads as a real age: page i's version v was
	// made (5*i + 5 - v) hours ago, and the page updated with its newest.
	for i, p := range out.order {
		if _, err := pool.Exec(as, `UPDATE page_versions SET created_at = now() - make_interval(hours => ($2::int * 5 + 5 - version)::int) WHERE page_id = $1`, p, i); err != nil {
			return err
		}
		if _, err := pool.Exec(as, `UPDATE pages SET updated_at = (SELECT max(created_at) FROM page_versions WHERE page_id = $1) WHERE id = $1`, p); err != nil {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

// seeded is what seed prints: each page's id, and the live links' tokens.
type seeded struct {
	Plan    int64  `json:"plan"`
	Notes   int64  `json:"notes"`
	Survey  int64  `json:"survey"`
	Budget  int64  `json:"budget"`
	Long    int64  `json:"long"`
	Token   string `json:"token"` // Launch notes' live link
	order   []int64
	creator pages.Creator
}

func seed(ctx context.Context, st *pages.PGStore) (seeded, error) {
	out := seeded{creator: pages.Creator{MirrorHost: "laptop", MirrorSession: "pagesfix-session", Label: "Release helper"}}
	blocks := func(text string) []pages.Block {
		return []pages.Block{{Type: "markdown", Text: text}, {Type: "question", ID: "q1", Label: "Which day suits you?"}}
	}
	page := func(title string, versions int) (int64, error) {
		p, _, err := st.Create(ctx, out.creator, title, blocks("# "+title+"\n\nThe first version."), 400)
		if err != nil {
			return 0, err
		}
		for v := 2; v <= versions; v++ {
			if _, _, err := st.AddVersion(ctx, out.creator, p.ID, title, blocks("# "+title+"\n\nVersion "+strconv.Itoa(v)+"."), 400+v); err != nil {
				return 0, err
			}
		}
		out.order = append(out.order, p.ID)
		return p.ID, nil
	}
	live := func(id int64, replies ...string) (pages.Link, error) {
		l, _, err := st.ShareLink(ctx, id, "you", false)
		if err != nil {
			return l, err
		}
		for _, r := range replies {
			p, err := st.Page(ctx, id)
			if err != nil {
				return l, err
			}
			if _, err := st.AddResponse(ctx, l, p.CurrentVersion, "q1", pages.KindSubmit, []byte(`{"answer":"`+r+`"}`), ""); err != nil {
				return l, err
			}
		}
		return l, nil
	}
	pending := func(id int64, n int) error {
		for range n {
			if _, err := st.CreateLink(ctx, id, pages.LinkPending, "Release helper", true); err != nil {
				return err
			}
		}
		return nil
	}
	var err error
	// Created oldest first, so the list (newest first) reads top to bottom
	// as below.
	if out.Long, err = page(LongTitle, 1); err != nil {
		return out, err
	}
	if out.Budget, err = page("Budget review", 2); err != nil {
		return out, err
	}
	if _, err = live(out.Budget, "Thursday"); err != nil {
		return out, err
	}
	if err = pending(out.Budget, 1); err != nil {
		return out, err
	}
	if out.Survey, err = page("Venue survey", 1); err != nil {
		return out, err
	}
	if err = pending(out.Survey, 2); err != nil {
		return out, err
	}
	// Its link history: one live one-off link, two revoked, one declined
	// (muster has no expired state).
	if _, err = st.CreateLink(ctx, out.Survey, pages.LinkLive, "you", false); err != nil {
		return out, err
	}
	for range 2 {
		l, err := st.CreateLink(ctx, out.Survey, pages.LinkLive, "you", false)
		if err != nil {
			return out, err
		}
		if _, err = st.RevokeLink(ctx, out.Survey, l.ID); err != nil {
			return out, err
		}
	}
	asked, err := st.CreateLink(ctx, out.Survey, pages.LinkPending, "Release helper", true)
	if err != nil {
		return out, err
	}
	if _, err = st.DecideLink(ctx, asked.ID, false); err != nil {
		return out, err
	}
	if out.Notes, err = page("Launch notes", 1); err != nil {
		return out, err
	}
	l, err := live(out.Notes, "Monday", "Tuesday", "Friday")
	if err != nil {
		return out, err
	}
	out.Token = l.Token
	if out.Plan, err = page("Quarter plan", 4); err != nil {
		return out, err
	}
	// order: newest page first, so the youngest is the first one listed.
	for i, j := 0, len(out.order)-1; i < j; i, j = i+1, j-1 {
		out.order[i], out.order[j] = out.order[j], out.order[i]
	}
	return out, nil
}

// PhoneTitle is the phone page's title (e2e/tests/pages-phone.spec.ts).
const PhoneTitle = "Phone check"

// PhonePNG is a real 2x2 PNG, base64 (the pages spec's).
const PhonePNG = "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEUlEQVR4nGP4z8AAQv8ZYAwAQ84H+VjtZqAAAAAASUVORK5CYII="

// phoneBlocks is the phone page: the shapes that made a page published on a
// server with uploads off unreadable on a phone — a long paragraph ending in
// one unbroken run wider than the screen, a long inline-code URL, a 9-column
// table and an inline data: image in markdown.
func phoneBlocks() []pages.Block {
	row := func(cells ...string) string { return "| " + strings.Join(cells, " | ") + " |" }
	table := strings.Join([]string{
		row("Service", "Region", "Status", "Owner", "Latency", "Errors", "Version", "Window", "Notes"),
		row("---", "---", "---", "---", "---", "---", "---", "---", "---"),
		row("web", "east", "healthy", "team a", "120ms", "0.1%", "v1.2.3", "Mon", "steady"),
		row("api", "west", "degraded", "team b", "480ms", "2.4%", "v1.2.2", "Tue", "watch it"),
	}, "\n")
	text := "# Phone check\n\n" +
		"This paragraph runs long on purpose, the way a status report does when it explains every step that was taken, " +
		"and it ends in one unbroken run: " + strings.Repeat("unbroken", 16) + ".\n\n" +
		"The dashboard is `https://dashboard.example.com/services/web/regions/east/latency?window=7d&percentile=p99&compare=previous`.\n\n" +
		table + "\n\n" +
		"![status chart](data:image/png;base64," + PhonePNG + ")"
	return []pages.Block{{Type: pages.BlockMarkdown, Text: text}}
}

// titledPage publishes a one-paragraph page titled title (the palette spec's,
// palette-everything.spec.ts) and prints its id.
func titledPage(ctx context.Context, st *pages.PGStore, title string) error {
	cr := pages.Creator{MirrorHost: "laptop", MirrorSession: "pagesfix-session", Label: "Release helper"}
	blocks, size, err := pages.Validate([]pages.Block{{Type: pages.BlockMarkdown, Text: "# " + title}})
	if err != nil {
		return err
	}
	p, _, err := st.Create(ctx, cr, title, blocks, size)
	if err != nil {
		return err
	}
	fmt.Println(p.ID)
	return nil
}

// ThemedTitle is the theme page's title (e2e/tests/pages-theme-width.spec.ts).
const ThemedTitle = "Theme and width"

// themedBlocks is the theme page: a markdown block, then an html block
// styled only with the content's tokens (a card on var(--s1), a table ruled
// with var(--line), a link-coloured button).
func themedBlocks() []pages.Block {
	return []pages.Block{
		{Type: pages.BlockMarkdown, Text: "# Theme and width\n\nA markdown paragraph, drawn in the server's theme."},
		{Type: pages.BlockHTML, HTML: `<style>.card{background:var(--s1);border:1px solid var(--line);border-radius:12px;padding:16px;color:var(--fg)}` +
			`.card table{width:100%;border-collapse:collapse}.card td{border-bottom:1px solid var(--line);padding:6px}` +
			`.card .go{background:var(--accent);color:var(--on-accent)}</style>` +
			`<div class="card" data-testid="card"><p>An html card.</p><table><tr><td>a</td><td>b</td></tr></table>` +
			`<button class="go" type="button" data-testid="go">Go</button></div>`},
	}
}

// linkedPage publishes a page with a live link and prints {page, token}.
func linkedPage(ctx context.Context, st *pages.PGStore, title string, in []pages.Block) error {
	cr := pages.Creator{MirrorHost: "laptop", MirrorSession: "pagesfix-session", Label: "Release helper"}
	blocks, size, err := pages.Validate(in)
	if err != nil {
		return err
	}
	p, _, err := st.Create(ctx, cr, title, blocks, size)
	if err != nil {
		return err
	}
	l, _, err := st.ShareLink(ctx, p.ID, "you", false)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"page": p.ID, "token": l.Token})
}

// ReviewTitle is the review page's title (e2e/tests/pages-review.spec.ts).
const ReviewTitle = "Review check"

// reviewBlocks is the review page: a markdown block with one ## heading, then
// a review of three groups ("Module A" to "Module C") of four items each
// (ids a-1 … c-4, titles "Tip A1" …), every body in two variants whose text
// names its item and its language ("Cuerpo A1" / "Body A1"), and a source
// line. Not required, so a Save of some items is taken.
func reviewBlocks() []pages.Block {
	var items []pages.GalleryItem
	for _, g := range []string{"A", "B", "C"} {
		for n := 1; n <= 4; n++ {
			k := g + strconv.Itoa(n)
			items = append(items, pages.GalleryItem{ID: strings.ToLower(g) + "-" + strconv.Itoa(n), Group: "Module " + g, Title: "Tip " + k,
				Body: &pages.ReviewBody{Variants: map[string]string{"ES": "Cuerpo " + k + "\n\n1. Paso uno", "EN": "Body " + k + "\n\n1. Step one"}},
				Meta: "Source: notes " + k})
		}
	}
	return []pages.Block{
		{Type: pages.BlockMarkdown, Text: "## Overview\n\nDecide each tip below."},
		{Type: pages.BlockReview, ID: "posts", Label: "12 tips to approve", Variants: []string{"ES", "EN"}, Items: items},
	}
}

// RankTitle is the ranking review page's title (e2e/tests/pages-review.spec.ts).
const RankTitle = "Rank check"

// rankBlocks is the ranking review page: a review with rank of two groups,
// "Module A" (a-1 … a-4, "Post A1" …) and "Module B" (b-1 … b-3), one body
// each. Not required, so a Save of some items is taken.
func rankBlocks() []pages.Block {
	var items []pages.GalleryItem
	for _, g := range []struct {
		name string
		n    int
	}{{"A", 4}, {"B", 3}} {
		for n := 1; n <= g.n; n++ {
			k := g.name + strconv.Itoa(n)
			items = append(items, pages.GalleryItem{ID: strings.ToLower(g.name) + "-" + strconv.Itoa(n), Group: "Module " + g.name, Title: "Post " + k,
				Body: &pages.ReviewBody{Text: "Body " + k}})
		}
	}
	return []pages.Block{{Type: pages.BlockReview, ID: "ranked", Label: "7 posts to rank", Rank: true, Items: items}}
}

// StartsTitle is the page whose Approve starts an agent
// (e2e/tests/pages-review.spec.ts).
const StartsTitle = "Start check"

// startsBlocks is a review of two items, the second of which starts an agent.
func startsBlocks() []pages.Block {
	return []pages.Block{{Type: pages.BlockReview, ID: "work", Label: "Work to approve", Items: []pages.GalleryItem{
		{ID: "plain", Title: "Nothing starts", Body: &pages.ReviewBody{Text: "Only an answer."}},
		{ID: "start", Title: "Fix the typo", Body: &pages.ReviewBody{Text: "It is wrong."},
			Start: &pages.ReviewStart{Host: "host-a", Repo: "example/widgets", Brief: "Fix the typo in the README.\n<b>Exactly</b> that."}},
	}}}
}

// ChatTitle is the chat page's title (e2e/tests/pages-chat.spec.ts).
const ChatTitle = "Chat check"

// chatBlocks is the chat page: a markdown block, then two chats with EN and
// ES variants — "ana" (a header, two messages from them with an EN variant,
// one from us, a voice note, and a draft in both languages; its approve and
// feedback relabelled) and "ben" (one message and a draft, approve and
// dont_reply only). Every text names its chat and its language ("Ana EN 1",
// "Ana ES 1").
func chatBlocks() []pages.Block {
	return []pages.Block{
		{Type: pages.BlockMarkdown, Text: "## Replies\n\nDecide each reply below."},
		{Type: pages.BlockChat, ID: "ana", Label: "Ana (WhatsApp)", Header: "**What we know:** runs a bakery; asked about prices.", Variants: []string{"EN", "ES"},
			Messages: []pages.ChatMessage{
				{From: pages.ChatThem, Text: "Ana ES 1", Time: "9:14", Variants: map[string]string{"EN": "Ana EN 1"}},
				{From: pages.ChatThem, Media: "audio", Time: "9:15"},
				{From: pages.ChatUs, Text: "Ana us 1", Time: "9:20"},
				{From: pages.ChatThem, Text: "Ana ES 2\nsegunda línea", Time: "9:31", Variants: map[string]string{"EN": "Ana EN 2\nsecond line"}},
			},
			Draft:          &pages.ChatDraft{Text: "Ana draft ES", Variants: map[string]string{"EN": "Ana draft EN"}},
			DecisionLabels: map[string]string{pages.DecisionApprove: "Approve & send", pages.DecisionFeedback: "Feedback / question"}},
		{Type: pages.BlockChat, ID: "ben", Label: "Ben (WhatsApp)", Variants: []string{"EN", "ES"}, Decisions: []string{pages.DecisionApprove, pages.DecisionDontReply},
			Messages: []pages.ChatMessage{{From: pages.ChatThem, Text: "Ben ES 1", Variants: map[string]string{"EN": "Ben EN 1"}}},
			Draft:    &pages.ChatDraft{Text: "Ben draft ES", Variants: map[string]string{"EN": "Ben draft EN"}}},
	}
}

// The embeds' pages' titles (e2e/tests/pages-embeds.spec.ts): the page that
// links, one it links that is shared — its title too long for a phone's line —
// and one that is not.
const (
	EmbedsTitle       = "Embeds check"
	EmbedSharedTitle  = "Launch week: every announcement, every channel and who has said yes to what so far"
	EmbedPrivateTitle = "Zanzibar budget"
	// The page of large embeds, and the long and the short page it shows.
	LargeTitle      = "Reading list"
	LargeGuideTitle = "Field guide"
	LargeShortTitle = "Short note"
	// And one that shows a page short enough for a wide screen alone.
	LargeTurnTitle  = "Turning list"
	LargeTidesTitle = "Tide notes"
)

// embedPages makes them. Of the first three, the first links the shared one in a sentence and
// on its own line, and the private one in a sentence, on its own line and as a
// block. The shared one has a picture and a right-to-left summary. The page of
// large embeds shows a long page (with a picture, a wide table, parts to answer
// and a script), a short one and the private one, each large.
func embedPages(ctx context.Context, st *pages.PGStore) error {
	cr := pages.Creator{MirrorHost: "laptop", MirrorSession: "pagesfix-session", Label: "Release helper"}
	create := func(title string, in []pages.Block, o ...pages.VersionOption) (int64, error) {
		blocks, size, err := pages.Validate(in)
		if err != nil {
			return 0, err
		}
		p, _, err := st.Create(ctx, cr, title, blocks, size, o...)
		return p.ID, err
	}
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: 40, G: 120, B: 200, A: 255}), image.Point{}, draw.Src)
	var pic bytes.Buffer
	if err := png.Encode(&pic, img); err != nil {
		return err
	}
	summary := "סיכום קצר של שבוע ההשקה"
	shared, err := create(EmbedSharedTitle, []pages.Block{{Type: pages.BlockMarkdown, Text: "![](data:image/png;base64," + base64.StdEncoding.EncodeToString(pic.Bytes()) + ")"}}, pages.WithSummary(&summary))
	if err != nil {
		return err
	}
	private, err := create(EmbedPrivateTitle, []pages.Block{{Type: pages.BlockMarkdown, Text: "Quokka."}})
	if err != nil {
		return err
	}
	link := func(words string, id int64) string {
		return "[" + words + "](/pages/" + strconv.FormatInt(id, 10) + "/view)"
	}
	page, err := create(EmbedsTitle, []pages.Block{
		{Type: pages.BlockMarkdown, Text: "Read " + link("the plan", shared) + " before " + link("the budget", private) + ".\n\n" +
			link("the plan", shared) + "\n\n" + link("the budget", private)},
		{Type: pages.BlockPage, Page: private, Size: pages.EmbedSmall},
	})
	if err != nil {
		return err
	}
	l, _, err := st.ShareLink(ctx, page, "you", false)
	if err != nil {
		return err
	}
	sl, _, err := st.ShareLink(ctx, shared, "you", false)
	if err != nil {
		return err
	}
	photo := image.NewRGBA(image.Rect(0, 0, 1200, 600))
	for i := range 1200 * 600 {
		photo.Set(i%1200, i/1200, color.RGBA{R: uint8(i % 1200 / 5), G: uint8(i / 1200 / 3), B: 160, A: 255})
	}
	pic.Reset()
	if err := png.Encode(&pic, photo); err != nil {
		return err
	}
	guide, err := create(LargeGuideTitle, []pages.Block{
		{Type: pages.BlockMarkdown, Text: "# Before you go\n\nPack light. See " + link("the plan", shared) + " and " + link("the budget", private) + ".\n\n" +
			"![The ridge at noon](data:image/png;base64," + base64.StdEncoding.EncodeToString(pic.Bytes()) + ")\n\n## Distances\n\n" +
			"| Leg | From | To | Kilometres | Climb | Water | Shelter |\n|---|---|---|---|---|---|---|\n| One | Harbour | Mill | 12 | 340 m | Yes | Hut |\n| Two | Mill | Ridge | 9 | 780 m | No | None |"},
		{Type: pages.BlockCallout, Tone: pages.CalloutWarning, Title: "Weather", Text: "The ridge closes in high wind."},
		{Type: pages.BlockStats, Label: "Last season", Items: []pages.GalleryItem{{Value: "214", Label: "Walkers", Change: "+12%", Tone: pages.StatGood}, {Value: "3", Label: "Turned back"}}},
		{Type: pages.BlockSections, Items: []pages.GalleryItem{{Title: "What to bring", Text: "- Water\n- A map\n- A hat"}, {Title: "Who to call", Text: "The hut keeper.", Open: true}}},
		{Type: pages.BlockQuestion, ID: "q1", Label: "Which day suits you?"},
		{Type: pages.BlockChoice, ID: "c1", Label: "Which route?", Options: []string{"Coast", "Ridge"}},
		{Type: pages.BlockHTML, HTML: "<h2>Tide table</h2><p>High water at <b>six</b>.</p><script>window.INNER_RAN = 1</script><button>Refresh</button>"},
		{Type: pages.BlockPage, Page: private},
		{Type: pages.BlockMarkdown, Text: "The end: [more on tides](https://example.com/tides)."},
	})
	if err != nil {
		return err
	}
	short, err := create(LargeShortTitle, []pages.Block{{Type: pages.BlockMarkdown, Text: "One line is all there is."}})
	if err != nil {
		return err
	}
	large, err := create(LargeTitle, []pages.Block{
		{Type: pages.BlockMarkdown, Text: "# Reading list\n\n## This week"},
		{Type: pages.BlockPage, Page: guide, Size: pages.EmbedLarge},
		{Type: pages.BlockPage, Page: short, Size: pages.EmbedLarge},
		{Type: pages.BlockPage, Page: private, Size: pages.EmbedLarge},
		{Type: pages.BlockMarkdown, Text: "That is the list."},
	})
	if err != nil {
		return err
	}
	tides, err := create(LargeTidesTitle, []pages.Block{{Type: pages.BlockSections, Items: []pages.GalleryItem{
		{Title: "In short", Text: strings.Repeat("The water turns at noon. ", 70), Open: true},
		{Title: "Every hour", Text: strings.Repeat("- One more hour\n", 60)},
	}}})
	if err != nil {
		return err
	}
	turn, err := create(LargeTurnTitle, []pages.Block{
		{Type: pages.BlockPage, Page: tides, Size: pages.EmbedLarge},
		{Type: pages.BlockMarkdown, Text: "That is the list."},
	})
	if err != nil {
		return err
	}
	ll, _, err := st.ShareLink(ctx, large, "you", false)
	if err != nil {
		return err
	}
	gl, _, err := st.ShareLink(ctx, guide, "you", false)
	if err != nil {
		return err
	}
	if _, _, err := st.ShareLink(ctx, short, "you", false); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"page": page, "token": l.Token, "shared": shared, "sharedToken": sl.Token, "private": private,
		"large": large, "largeToken": ll.Token, "guideToken": gl.Token, "turn": turn})
}

// DisplayTitle is the display blocks' page's title
// (e2e/tests/pages-display-blocks.spec.ts).
const DisplayTitle = "Display check"

// displayBlocks is the display blocks' page: a warning callout, four stats
// tiles, and two sections ("Open one", open; "Closed one", closed).
func displayBlocks() []pages.Block {
	return []pages.Block{
		{Type: pages.BlockCallout, Tone: pages.CalloutWarning, Title: "Deploy paused", Text: "The nightly job failed twice. **Nothing was lost.**"},
		{Type: pages.BlockStats, Label: "This week", Items: []pages.GalleryItem{
			{Value: "1,284", Label: "Signups", Change: "+12%", Tone: pages.StatGood},
			{Value: "3.1%", Label: "Churn", Change: "+0.4 pt", Tone: pages.StatBad},
			{Value: "42", Label: "Open tickets"},
			{Value: "7", Label: "Deploys", Change: "0", Tone: pages.StatNeutral},
		}},
		{Type: pages.BlockSections, Items: []pages.GalleryItem{
			{Title: "Open one", Text: "Shown at once.", Open: true},
			{Title: "Closed one", Text: "Hidden until opened."},
		}},
	}
}

// FleetTitle is the fleet blocks' page's title
// (e2e/tests/pages-fleet-blocks.spec.ts).
const FleetTitle = "Fleet check"

// FleetMessages is how many messages the fleet page's waiting session has:
// enough that its history scrolls inside its own list on a phone.
const FleetMessages = 30

// fleetBlocks is the fleet blocks' page, its times against now: a fleet of
// two sessions — "Waiting one with a very long name that cannot fit on a
// phone screen at all" (waiting, url /agents/101, FleetMessages messages
// "Message 1" … "Message N", one a minute, the newest "Message N"; every
// fifth but the newest a nudge "Continue" instead) and "Busy one" (busy, url /agents/202, one
// message "Ship it") — and an officers block of one officer over its budget.
func fleetBlocks(now time.Time) []pages.Block {
	msgs := make([]pages.SessionMessage, 0, FleetMessages)
	for i := 1; i <= FleetMessages; i++ {
		at := now.Add(-time.Duration(FleetMessages-i+1) * time.Minute).UTC().Format(time.RFC3339)
		if i%5 == 0 && i != FleetMessages {
			msgs = append(msgs, pages.SessionMessage{Text: "Continue", At: at, Nudge: true})
			continue
		}
		msgs = append(msgs, pages.SessionMessage{Text: "Message " + strconv.Itoa(i), At: at})
	}
	yes := true
	spend, budget := 7.5, 5.0
	return []pages.Block{
		{Type: pages.BlockFleet, Label: "Sessions", Sessions: []pages.SessionCard{
			{Name: "Waiting one with a very long name that cannot fit on a phone screen at all", State: pages.SessionWaiting, Host: "laptop",
				Status: "Waiting for you to answer a question about the migration plan before it goes on", LastActive: now.Add(-time.Minute).UTC().Format(time.RFC3339),
				URL: "/agents/101", Messages: msgs},
			{Name: "Busy one", State: pages.SessionBusy, Host: "build-box", Status: "Running the tests", URL: "/agents/202",
				Messages: []pages.SessionMessage{{Text: "Ship it", At: now.Add(-time.Hour).UTC().Format(time.RFC3339)}}},
		}},
		{Type: pages.BlockOfficers, Officers: []pages.OfficerCard{
			{Name: "Ops officer", Mode: pages.OfficerLive, Running: &yes, SpendToday: &spend, BudgetDaily: &budget, Model: "a-model", URL: "/agents/303"},
		}},
	}
}

// DictateTitle is the dictation pages' title (e2e/tests/pages-field-mic.spec.ts).
const DictateTitle = "Dictation check"

// dictatePages publishes the two dictation pages, both titled DictateTitle:
// "page", with no html block — a chat with a Feedback note (its Send
// labelled "Send feedback", the label Transcribe & send gives back), a form with a
// textarea field, an approval with a comment, every box a field mic dictates
// into — with a live link; and "html", the same approval beside an html
// block (no field mic is drawn there). Prints {page, html, token}.
func dictatePages(ctx context.Context, st *pages.PGStore) error {
	cr := pages.Creator{MirrorHost: "laptop", MirrorSession: "pagesfix-dictate", Label: "Release helper"}
	approval := pages.Block{Type: pages.BlockApproval, ID: "ship", Label: "Ship the reply?", Comment: true}
	create := func(in []pages.Block) (pages.Page, error) {
		blocks, size, err := pages.Validate(in)
		if err != nil {
			return pages.Page{}, err
		}
		p, _, err := st.Create(ctx, cr, DictateTitle, blocks, size)
		return p, err
	}
	p, err := create([]pages.Block{
		{Type: pages.BlockMarkdown, Text: "# Dictation check"},
		{Type: pages.BlockChat, ID: "ana", Label: "Ana (WhatsApp)", Messages: []pages.ChatMessage{{From: pages.ChatThem, Text: "Hola"}},
			Draft: &pages.ChatDraft{Text: "Hola Ana"}, SubmitLabel: "Send feedback"},
		{Type: pages.BlockForm, ID: "notes", Fields: []pages.Field{{Name: "why", Type: pages.FieldTextarea, Label: "Why"}}},
		approval,
	})
	if err != nil {
		return err
	}
	h, err := create([]pages.Block{{Type: pages.BlockHTML, HTML: "<h1>Dictation check</h1>"}, approval})
	if err != nil {
		return err
	}
	l, _, err := st.ShareLink(ctx, p.ID, "you", false)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"page": p.ID, "html": h.ID, "token": l.Token})
}

// searchPages is the Pages list's search fixture (pages-search.spec.ts): four
// pages whose every property the search and the filters read is pairwise
// distinct, by two makers (mirrored sessions "Release helper" and "Design
// helper" on host "laptop"):
//
//   - venue: "Venue survey" by Release helper, its question unanswered
//     (waiting on you);
//   - budget: "Budget review" by Design helper, answered from the owner's
//     view;
//   - notes: "Launch notes" by Release helper, an html block only (never
//     waiting: it cannot be judged);
//   - room: "Room <venue's number> booking" by Design helper — its title holds
//     venue's number, so a search by number that matched titles would list it —
//     answered through a link at version 1 only, then given a version 2
//     (waiting again);
//   - ledger: "Ledger <number>" by Release helper, a markdown block only —
//     number is ten copies of a digit venue's number lacks: no page's id, and
//     a title that cannot hold venue's number.
//
// It prints {venue, budget, notes, room, ledger, number}.
func searchPages(ctx context.Context, st *pages.PGStore) error {
	release := pages.Creator{MirrorHost: "laptop", MirrorSession: "pagesfix-search-a", Label: "Release helper"}
	design := pages.Creator{MirrorHost: "laptop", MirrorSession: "pagesfix-search-b", Label: "Design helper"}
	question := []pages.Block{{Type: pages.BlockMarkdown, Text: "# Plan"}, {Type: pages.BlockQuestion, ID: "q1", Label: "Which day suits you?"}}
	create := func(c pages.Creator, title string, in []pages.Block) (pages.Page, error) {
		blocks, size, err := pages.Validate(in)
		if err != nil {
			return pages.Page{}, err
		}
		p, _, err := st.Create(ctx, c, title, blocks, size)
		return p, err
	}
	venue, err := create(release, "Venue survey", question)
	if err != nil {
		return err
	}
	budget, err := create(design, "Budget review", question)
	if err != nil {
		return err
	}
	if _, err := st.AddOwnerResponse(ctx, budget.ID, 1, "q1", pages.KindSubmit, []byte(`{"answer":"Monday"}`), ""); err != nil {
		return err
	}
	notes, err := create(release, "Launch notes", []pages.Block{{Type: pages.BlockHTML, HTML: "<p>A custom page.</p>"}})
	if err != nil {
		return err
	}
	room, err := create(design, "Room "+strconv.FormatInt(venue.ID, 10)+" booking", question)
	if err != nil {
		return err
	}
	l, err := st.CreateLink(ctx, room.ID, pages.LinkLive, "you", false)
	if err != nil {
		return err
	}
	if _, err := st.AddResponse(ctx, l, 1, "q1", pages.KindSubmit, []byte(`{"answer":"Friday"}`), ""); err != nil {
		return err
	}
	blocks, size, err := pages.Validate(question)
	if err != nil {
		return err
	}
	if _, _, err := st.AddVersion(ctx, design, room.ID, room.Title, blocks, size); err != nil {
		return err
	}
	vs := strconv.FormatInt(venue.ID, 10)
	d := "0123456789"[strings.IndexFunc("0123456789", func(r rune) bool { return !strings.ContainsRune(vs, r) })]
	number := strings.Repeat(string(d), 10)
	ledger, err := create(release, "Ledger "+number, []pages.Block{{Type: pages.BlockMarkdown, Text: "# Ledger"}})
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"venue": venue.ID, "budget": budget.ID, "notes": notes.ID, "room": room.ID, "ledger": ledger.ID, "number": number})
}

// LiveTitle is the live page's title (e2e/tests/pages-live.spec.ts).
const LiveTitle = "Live check"

// liveBlocks is version n of the live page: one html block whose heading
// names the version (data-testid "ver": "v<n>"), a text box (a reader typing
// there is "dirty"), the "count" key of the page's live data as the page's
// script reads it (muster.data.subscribe; "waiting" before any, "gone" once
// deleted), and a tall spacer so the page scrolls.
func liveBlocks(n int) []pages.Block {
	return []pages.Block{{Type: pages.BlockHTML, HTML: `<h1 data-testid="ver">v` + strconv.Itoa(n) + `</h1>` +
		`<label>Note <input data-testid="note" type="text"></label><p>Count: <span data-testid="count">waiting</span></p>` +
		`<div style="height:3000px" aria-hidden="true"></div><p data-testid="end">end</p>` +
		`<script>muster.data.subscribe("count",function(v){document.querySelector('[data-testid="count"]').textContent=v===null?"gone":String(v);});</script>`}}
}

// liveStep is live-publish (the live page's next version, written to the
// store directly: no wake reaches the server, so its streams learn of it by
// their poll) or live-data (its "count" key, set to 7).
func liveStep(ctx context.Context, st *pages.PGStore, step string) error {
	cr := pages.Creator{MirrorHost: "laptop", MirrorSession: "pagesfix-session", Label: "Release helper"}
	ps, err := st.PagesFor(ctx, cr)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.Title != LiveTitle {
			continue
		}
		if step == "live-data" {
			_, err := st.PutData(ctx, p.ID, "count", json.RawMessage("7"))
			return err
		}
		blocks, size, err := pages.Validate(liveBlocks(p.CurrentVersion + 1))
		if err != nil {
			return err
		}
		_, v, err := st.AddVersion(ctx, cr, p.ID, LiveTitle, blocks, size)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"page": p.ID, "version": v.Version})
	}
	return fmt.Errorf("no page titled %q: run live first", LiveTitle)
}
