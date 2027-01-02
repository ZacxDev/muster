package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SIDEBAR'S ASKS TAB (internal/ui nav_tabs.go): a compact list of what
// waits on the reader, one row each — who asks, the question on one line, how
// long ago — a tap opening it where the Asks page links it.
//
// 🔴 IT LISTS THE ONE OPEN SET, NOT A SET OF ITS OWN: the items asksCounted
// and episodesCounted keep of what asksPageRows reads — the same function calls, over
// the same one read (readAsks), that THE ONE OPEN COUNT counts (asks_count.go).
// So the tab's badge (that count) and its list cannot disagree, and the rules
// for what a reader may see — a team's ask they only watch is left out
// (waitingOnReader), a question put to the chief never reaches the list
// (attentionItemsWith), a team's stalled session only for whom its push went
// to (teamEpisodeShown) — are the Asks page's, never restated here
// (TestTheAsksTabListsWhatTheCountCounts). A watched team ask stays on the
// Asks page itself, with why it cannot be answered: the tab lists what waits
// on the reader.
//
// It is read only once the tab is shown (ui.NavAsksPath's trigger), so a
// sidebar whose Asks tab is never opened never pays for it.

// handleNavAsks serves GET ui.NavAsksPath: the Asks tab's rows. No queue: a
// 404, as the Asks badge's route answers (the tab is not drawn then). A read
// that fails draws what could be read under the Asks page's own "could not be
// read" line — never "Nothing is waiting on you" over a failed read.
func (s *Server) handleNavAsks(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil {
		http.NotFound(w, r)
		return
	}
	asks, err := s.navAsks(r.Context())
	if err != nil {
		s.logger.Printf("nav asks: %v", err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// It is this user's queue, read on every load: no shared or stored copy.
	w.Header().Set("Cache-Control", "private, no-store")
	if rerr := ui.RenderNavAsks(w, asks, err != nil); rerr != nil {
		s.logger.Printf("nav asks: render: %v", rerr)
	}
}

// navAsks is the Asks tab's rows for ctx's reader: THE ONE OPEN SET
// (asksCounted's items and episodesCounted's rows), newest first, and the
// reads' error, if any (the rows are then of what could be read).
func (s *Server) navAsks(ctx context.Context) ([]ui.NavAsk, error) {
	rd := s.readAsks(ctx)
	items, err := s.attentionItemsWith(ctx, rd.hosts, rd.waiting)
	// Who asks, as the Asks page names them (withNames: one read, only when
	// an item names a session), and each ask's own page where the reader may
	// open it (withAskPages: the page card's head link).
	s.withNames(ctx, items)
	withAskPages(ctx, items)
	page, eps, eerr := s.asksPageRows(ctx, items, rd)
	eps = episodesCounted(eps)
	now := s.now()
	counted := asksCounted(ctx, page)
	out := make([]ui.NavAsk, 0, len(counted)+len(eps))
	for _, it := range counted {
		out = append(out, navAskOf(it, now))
	}
	for _, ep := range eps {
		out = append(out, navEpisodeAsk(ep, now))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Since.Equal(out[j].Since) {
			return out[i].Since.After(out[j].Since)
		}
		return out[i].Key < out[j].Key
	})
	return out, errors.Join(err, eerr)
}

// navAskOf is item it's row: headed as its Asks card is (attentionTitle; a
// task's by its number, taskCardParts), its question's first line in plain
// words, its age in the Asks page's words, and navAskHref.
func navAskOf(it attentionItem, now time.Time) ui.NavAsk {
	who, _, _ := attentionTitle(it)
	text := it.Text
	if it.Kind == attentionKindTask {
		who, text = taskCardParts(it.Text)
	}
	a := ui.NavAsk{Key: it.Key, Who: who, Text: textplain.Title(firstLine(strings.TrimSpace(text))), Href: navAskHref(it), Since: it.Since}
	if !it.Since.IsZero() {
		a.Age = attentionAge(now.Sub(it.Since))
	}
	return a
}

// navAskHref is where a tap on item it's row goes — where the Asks page links
// it: an ask's or a notice's own page (it.page, the card head's link, set only
// where the reader may open it: askHasPage); a waiting session's or a held
// question's session, a task, a pairing request (it.Link, the card's footer
// link); anything else its card on the Asks page.
func navAskHref(it attentionItem) string {
	switch {
	case it.page != "":
		return it.page
	case it.Link != "" && it.Kind != attentionKindAsk && it.Kind != attentionKindNotice:
		return it.Link
	}
	return attentionItemPath(it.Key)
}

// navEpisodeAsk is a stalled row's row: the session (episodeWho's name), what
// it waits on when its window says (else its state in words, as its card's
// badge), and its card's own link — the tap route, attentionOpenURL.
func navEpisodeAsk(ep episodeRow, now time.Time) ui.NavAsk {
	text := "Stalled"
	if ep.state == sessionstate.StateNeedsYou {
		text = "Needs you"
	}
	if ep.wait != nil {
		if l := textplain.Title(firstLine(strings.TrimSpace(ep.wait.Text))); l != "" {
			text = l
		}
	}
	a := ui.NavAsk{Key: ep.key, Who: ep.who, Text: text, Href: attentionOpenURL(ep.key), Since: ep.opened}
	if !ep.opened.IsZero() {
		a.Age = attentionAge(now.Sub(ep.opened))
	}
	return a
}
