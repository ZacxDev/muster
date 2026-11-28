package api

import (
	"context"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pins"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE "RECENTLY VIEWED" STRIP's server half (internal/recents, migration 0018).
//
// A visit is recorded by the three pages an entry opens — an agent's detail
// page, a mirrored window's rendered view and its terminal page — once the
// request has resolved to the page actually rendered (never on a redirect, and
// never for an entry the viewer cannot see: those answered 404 before here).
// There is no route of its own.
//
// 🔴 BEST-EFFORT, AND IT NEVER FAILS THE PAGE. A visit that cannot be stored is
// logged with the ids only and the page renders anyway.

// recordAgentVisit records that the viewer opened agent a.
//
// 🔴 NOT FOR A TEAM'S AGENT OPENED BY A MEMBER (memberOnTeamAgent). A recents
// row is the viewer's own, and its owner must own the agent it names (0018's
// trigger): a member's visit to the team chief was refused by Postgres on every
// page load (SQLSTATE 23514) and logged as an error each time. The row is not
// written under the team either: a team has no recents strip (it cannot sign
// in, and recents is personal-only — owner_isolation, internal/db's share
// ledger personalOwned — so no member's door reads a team's rows), and
// recording one would only log which member looked
// at what. The team agent stays in the member's
// sidebar under its team; it is simply not in their "recently viewed".
func (s *Server) recordAgentVisit(ctx context.Context, a agents.Agent) {
	if s.ext.Recents == nil || memberOnTeamAgent(ctx, a) {
		return
	}
	if err := s.ext.Recents.VisitAgent(ctx, a.ID); err != nil {
		s.logger.Printf("recents: visit agent %d: %v", a.ID, err)
	}
}

// recordMirrorVisit records that the viewer opened the mirrored entry at
// (host, session, window) — the address its sidebar row links by.
func (s *Server) recordMirrorVisit(ctx context.Context, host, session, window string) {
	if s.ext.Recents == nil {
		return
	}
	if err := s.ext.Recents.VisitMirror(ctx, pins.MirrorKey{Host: host, Session: session, Window: window}); err != nil {
		s.logger.Printf("recents: visit mirror host_len=%d session_len=%d window=%q: %v", len(host), len(session), window, err)
	}
}

// recentRefs is the viewer's recently opened entries, newest first, for the
// session switcher's Recent view; ui.NewSwitcher drops those that are gone and
// keeps its cap. Every stored entry is read so that dropping cannot leave the
// view short while older entries exist. No store, or a failed read (logged),
// is "nothing recent".
func (s *Server) recentRefs(ctx context.Context) []ui.RecentRef {
	if s.ext.Recents == nil {
		return nil
	}
	es, err := s.ext.Recents.List(ctx)
	if err != nil {
		s.logger.Printf("recents: list: %v", err)
		return nil
	}
	out := make([]ui.RecentRef, 0, len(es))
	for _, e := range es {
		if e.IsMirror() {
			out = append(out, ui.RecentRef{Mirror: ui.MirrorRef{Host: e.Mirror.Host, Session: e.Mirror.Session, Window: e.Mirror.Window}})
		} else {
			out = append(out, ui.RecentRef{AgentID: e.AgentID})
		}
	}
	return out
}

// switcher is the viewer's session switcher for the page of cur (ui.Switcher):
// the entries the sidebar lists, with no live instance read (the bar shows
// names, not status) — and the viewer's recently viewed refs, resolved by
// ui.NewSwitcher. nil — no bar — when
// there is no agent store, or the list cannot be read (logged): the page
// renders without it rather than failing.
func (s *Server) switcher(ctx context.Context, cur ui.SwitcherCurrent) *ui.Switcher {
	sw := s.switcherEntries(ctx, cur)
	if sw == nil {
		return nil
	}
	// The ☰ badge's first count is THE ONE OPEN COUNT (asks_count.go) wherever
	// the queue is served — what handleNavWaiting answers it with afterwards.
	if n, ok := s.menuCount(ctx); ok {
		sw.MenuCount = &n
	}
	return sw
}

// switcherEntries is switcher without the ☰ badge's count (Switcher.MenuCount):
// the bar's rows alone. The global bar (navFeatures) takes this — its page's
// hamburger draws no switcher count, so the Asks count read would be wasted.
func (s *Server) switcherEntries(ctx context.Context, cur ui.SwitcherCurrent) *ui.Switcher {
	if s.ext.Agents == nil {
		return nil
	}
	cards, mirrors, err := s.agentsListEntries(ctx)
	if err != nil {
		s.logger.Printf("switcher: list: %v", err)
		return nil
	}
	cur.Now = s.now() // one clock for the focus ages (ui.FocusAgeOf)
	return s.switcherOf(ctx, cards, mirrors, cur)
}

// switcherOf is the bar over entries already built (agentsListEntries) and
// the viewer's recents, with cur.Now as its clock.
func (s *Server) switcherOf(ctx context.Context, cards []ui.AgentCardView, mirrors []ui.MirrorCardView, cur ui.SwitcherCurrent) *ui.Switcher {
	return ui.NewSwitcher(cards, mirrors, s.recentRefs(ctx), cur)
}

// navFeatures is shellFeatures for a SIDEBAR PAGE THAT IS NOT A SESSION PAGE
// (the shell's tabs, every writeNavDocument page, a task's page, an app tab,
// home's onboarding page): the same features, plus the GLOBAL session switcher
// bar (ui.Features.Switcher, internal/ui switcher_global.go) with no page
// session. A SESSION PAGE TAKES shellFeatures: its document draws its own bar
// above the composer and never the global one, so this build would be a
// wasted read there (TestTheGlobalBarIsOnEveryNavPageAndOnceOnSessionPages).
//
// No bar without a signed-in principal (a notice written before a sign-in
// completes): the switcher is the viewer's own sessions.
//
// ⚠ ITS COST, SAID OUT LOUD: the bar is server-rendered (its no-layout-shift
// contract, switcher.go), so these pages' first byte now waits on the
// switcher's build — the reads a session page's already makes (agents, their
// last messages, pins, focus, latest sessions, mirrored windows, attention,
// recents), with no live instance read and no Asks count — plus the sidebar
// list's own (navListExtras: the Officers roster). ONE BUILD SERVES BOTH: the
// sidebar's first rows are drawn from it (ui.Features.NavFirst), so the page
// does not ask GET ui.NavAgentsPath for the same entries again on load.
func (s *Server) navFeatures(ctx context.Context) ui.Features {
	f := s.shellFeatures(ctx)
	if _, ok := authz.From(ctx); !ok || s.ext.Agents == nil {
		return f
	}
	cards, mirrors, err := s.agentsListEntries(ctx)
	if err != nil {
		s.logger.Printf("switcher: list: %v", err)
		return f
	}
	now := s.now() // one clock for the bar's focus ages and the list's
	f.Switcher = s.switcherOf(ctx, cards, mirrors, ui.SwitcherCurrent{Now: now})
	f.NavFirst = &ui.NavFirstPaint{List: cards, Mirrors: mirrors, Officers: s.navListExtras(ctx, mirrors), Now: now}
	return f
}
