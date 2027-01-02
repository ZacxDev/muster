package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SIDEBAR'S AGENT LIST (internal/ui/nav_agents.go) and HOME, which opens
// the chief's chat.

// handleNavAgents serves GET ui.NavAgentsPath: the sidebar's rows, built the
// way the session switcher builds its entries (agentsListEntries with no
// live instance read — the rows show names, recency and attention, never a
// pod's status, so no request waits on the apiserver). The row of the page the
// request came from is marked: htmx names that page in HX-Current-URL. The
// Officers section's roster (navOfficers, nav_officers.go) is in memory plus at
// most six batched reads, never one per officer, and its rows and the Agents
// tab's count ride on this answer out of band (internal/ui nav_tabs.go).
//
// No agent store: the empty list, not an error — the sidebar is on every
// page, and a deployment without agents has nothing to list. A failed read is
// a 500 the slot keeps its previous rows through (htmx swaps no error).
func (s *Server) handleNavAgents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// It is this user's list, read on every load: no shared or stored copy.
	w.Header().Set("Cache-Control", "private, no-store")
	if s.ext.Agents == nil {
		if err := ui.RenderNavAgents(w, nil, nil, "", s.now()); err != nil {
			s.logger.Printf("nav agents: render: %v", err)
		}
		return
	}
	cards, mirrors, err := s.agentsListEntries(r.Context())
	if err != nil {
		s.logger.Printf("nav agents: list: %v", err)
		http.Error(w, "could not load agents", http.StatusInternalServerError)
		return
	}
	officers, _ := s.navListExtras(r.Context(), cards, mirrors)
	// Built for what the requesting sidebar DREW (ui.NavTabsParam, sent by
	// its list), never for what the server would draw now: the roster
	// may have changed since the page was drawn (ui's
	// RenderNavAgentsWithOfficers says what each direction broke). A request
	// that names nothing takes the server's own set (ui.NavTabKeys).
	drawn, ok := ui.NavDrawnTabs(r.URL.Query().Get(ui.NavTabsParam))
	if !ok {
		drawn = ui.NavDrawn{Tabs: ui.NavTabKeys(s.ext.Attention != nil, s.pagesOn()), Officers: len(officers) > 0}
	}
	if err := ui.RenderNavAgentsWithOfficers(w, cards, mirrors, officers, drawn, r.Header.Get("HX-Current-URL"), s.now()); err != nil {
		s.logger.Printf("nav agents: render: %v", err)
	}
}

// navListExtras is what the sidebar's list adds to the entries
// (agentsListEntries) before it is drawn — the ONE place for it, whether the
// list is the partial (handleNavAgents) or a page's first paint
// (navFeatures): the preview marks gated (gatePreviewMarks, in place on
// mirrors), the Stalled marks (markStalled, in place on cards and mirrors:
// one read of the open episodes, none with session state off), and the
// Officers section's roster (nav_officers.go: in memory, plus at most eight
// batched reads — six store queries, the drafts read and the asks read;
// none when the server keeps no officers).
//
// whole: every read behind the Officers roster answered (navOfficersRead).
func (s *Server) navListExtras(ctx context.Context, cards []ui.AgentCardView, mirrors []ui.MirrorCardView) (officers []ui.NavOfficer, whole bool) {
	s.gatePreviewMarks(ctx, mirrors)
	s.markStalled(ctx, cards, mirrors)
	return s.navOfficersRead(ctx)
}

// gatePreviewMarks puts the Preview button's own gate on the sidebar's
// preview marks (ui's navPreview): unless the owner has a live viewer plugin
// the button would open (liveViewerPlugins), every row's counts are zeroed, so
// no row points at a button the views do not draw. The plugin store is read
// at most ONCE per list, and only when some row has something to preview —
// and not at all with plugins or MUSTER_PLUGIN_ORIGINS off. Only the sidebar's
// list is gated here: nothing else draws the mark.
func (s *Server) gatePreviewMarks(ctx context.Context, mirrors []ui.MirrorCardView) {
	has := false
	for _, m := range mirrors {
		if !m.Previews.IsZero() {
			has = true
			break
		}
	}
	if !has || len(s.liveViewerPlugins(ctx)) > 0 {
		return
	}
	for i := range mirrors {
		mirrors[i].Previews = mirror.WindowPreviews{}
	}
}

// handleNavWaiting serves GET ui.NavWaitingPath: the ☰ button's waiting
// badge, counted over the entries the sidebar's rows are built from
// (agentsListEntries, as handleNavAgents) by the rows' own predicate
// (ui.NavWaitingCount). No agent store: zero, hidden. A failed read is a 500
// the slot keeps its previous badge through (htmx swaps no error).
//
// 🔴 WITH THE ASKS QUEUE SERVED THE BADGE IS THE ONE OPEN COUNT (menuCount,
// asks_count.go): the number the sidebar's More, the Asks page's header and
// the Log's Open pill show. It used to count the sidebar's waiting ROWS, so the
// ☰ said 4 while everything else said 6 (a notice, an officer's ask and a
// task have no row). Without the queue there are no asks to count, and the
// rows' count stands.
func (s *Server) handleNavWaiting(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	if n, ok := s.menuCount(r.Context()); ok {
		_, _ = w.Write([]byte(ui.NavWaitingBadgeHTML(n)))
		return
	}
	if s.ext.Agents == nil {
		if err := ui.RenderNavWaiting(w, nil, nil); err != nil {
			s.logger.Printf("nav waiting: render: %v", err)
		}
		return
	}
	cards, mirrors, err := s.agentsListEntries(r.Context())
	if err != nil {
		s.logger.Printf("nav waiting: list: %v", err)
		http.Error(w, "could not load agents", http.StatusInternalServerError)
		return
	}
	if err := ui.RenderNavWaiting(w, cards, mirrors); err != nil {
		s.logger.Printf("nav waiting: render: %v", err)
	}
}

// handleNavFrame serves GET ui.NavFramePath: the sidebar as a document of its
// own (internal/ui nav_frame.go), which a page's own view opens in a frame over
// itself (internal/pages shell_menu.go), with Pages marked.
//
// 🔴 FRAMED BY MUSTER'S OWN ORIGIN ONLY (allowSameOriginFrame). A page's
// content is sandboxed, so its origin is opaque and not 'self': it can frame
// this neither directly nor around the view. A browser opening it on its own
// (Sec-Fetch-Dest) is sent to the Pages screen: alone it is a menu over nothing.
func (s *Server) handleNavFrame(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Add("Vary", "Sec-Fetch-Dest")
	if d := r.Header.Get("Sec-Fetch-Dest"); d != "" && d != "iframe" {
		http.Redirect(w, r, ui.PagesPath, http.StatusFound)
		return
	}
	allowSameOriginFrame(w, "")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.RenderNavFrame(w, s.shellFeatures(r.Context()), ui.NavPages); err != nil {
		s.logger.Printf("nav frame: render: %v", err)
	}
}

// homeTarget is where home — `/`, and GET /agents — sends the viewer, "" for
// nowhere (the onboarding page, handleAgentsHome):
//
//  1. the chief agent's chat (its page on the chat the viewer was on last,
//     chiefLastViewed, else on its latest session — the link a list draws,
//     agentPageHref), when the viewer has a chief and it is on (chiefOn);
//  2. otherwise the session the viewer opened last that is still listed, else
//     the sidebar's first row (ui.HomeHref, over the entries the sidebar and
//     the switcher are built from);
//  3. "" when there is nothing to open — no agent store, no principal, no
//     entry at all.
//
// except leaves one session out (homeExcept's zero value: none): the page the
// viewer is leaving (`?leave…`, ui.HomeLeavingPath / HomeLeavingMirrorPath),
// or the agent a DELETE just started tearing down, whose row outlives the
// response by a moment — home must not be where the leaving page lands.
//
// The error is a failed read; the caller decides what to draw for it (the
// redirect falls back to /agents, which reports it).
//
// 🔴 THE CHIEF IS primaryChief — THE SIDEBAR'S, NOT chiefAgent's. chiefAgent
// knows only the "chief" label; the sidebar pins a relabelled reserved slug
// too (chiefPredicate). `/` used chiefAgent, so it opened the Agents list while
// the sidebar's first row was that chief. TestHomeAndTheSidebarAgreeOnTheChief.
// As chiefAgent does, a principal-less or scope-all context has no chief.
//
// 🔴 HOME IS A CONVERSATION, NOT A LIST (operator decision: the Agents list
// page is retired, and "the default view open[s] to the chief"). The board
// stays at /tasks, and `/?shell=1` — the service worker's offline copy
// (offlineShellParam) — still serves the shell, which draws the Tasks tab
// there (defaultTab).
func (s *Server) homeTarget(r *http.Request, except homeExcept) (string, error) {
	to, _, err := s.homeResolve(r, except)
	return to, err
}

// homeResolve is homeTarget, and also whether the entries it read list any
// TEAM agent or team session (AgentCardView.TeamOwner, MirrorCardView.Owner)
// — which home never opens, so with nothing of the viewer's own the
// onboarding page (handleAgentsHome) says they are in the menu rather than
// "no agents". team is false when home returns before reading the entries.
func (s *Server) homeResolve(r *http.Request, except homeExcept) (to string, team bool, err error) {
	ctx := r.Context()
	if s.ext.Agents == nil || requestOwner(ctx) <= 0 {
		return "", false, nil
	}
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		return "", false, fmt.Errorf("agent list: %w", err)
	}
	if chief, ok := primaryChief(ownedBy(list, requestOwner(ctx))); ok && chief.ID != except.agent {
		// A chief its owner turned off is not home (chief_toggle.go).
		on, err := s.chiefOn(ctx, requestOwner(ctx), list)
		if err != nil {
			s.logger.Printf("home: read the chief toggle: %v (opening the last session instead)", err)
		}
		// A chief on a host (chief_host_turns.go): its chat is its window's
		// Rendered view, unless that is the page being left. With no window
		// recorded (or the opt-in off) it is not home; its window, when there
		// is one, is one of the mirrored sessions below.
		if on && !chief.Provisioned() {
			if to := s.hostChiefChatHref(ctx, chief); to != "" && !s.hostChiefWindowIs(ctx, chief, except.mirror) {
				return to, false, nil
			}
			on = false
		}
		if on {
			// The chat the owner was on last (chiefLastViewed), not the one
			// touched last: home is how the app is reopened. A read only.
			if last, ok := s.chiefLastViewed(ctx, chief); ok {
				return ui.AgentSessionHref(chief.Name, last.ID), false, nil
			}
			// None, or it is archived: the sidebar row's link (AgentListHref),
			// whose marker has the page re-resolve it through chiefOpenSession
			// (the primary), as the bare page and the panel do. A bare
			// ?session= of the latest would be kept, and can be an archived chat.
			return s.agentListHref(ctx, chief), false, nil
		}
	}
	cards, mirrors, err := s.agentsListEntries(ctx)
	if err != nil {
		return "", false, fmt.Errorf("entries: %w", err)
	}
	for _, c := range cards {
		team = team || c.TeamOwner != 0
	}
	for _, m := range mirrors {
		team = team || m.Owner != 0
	}
	// Home is the viewer's own: a team agent (team sharing 4.4, its chief
	// included — AgentCardView.TeamOwner) and a team host's session (2b.3)
	// are listed in their team's group, and never where `/` lands.
	kept := cards[:0]
	for _, c := range cards {
		// With no Officers rows (navOfficers: no officer store) an officer's
		// instance is an ordinary sidebar row, so home may open it: ui's
		// HomeHref passes over an instance only when its Officer is set.
		if !s.officersOn() {
			c.Officer = ""
		}
		if c.ID != except.agent && c.TeamOwner == 0 {
			kept = append(kept, c)
		}
	}
	cards = kept
	own := mirrors[:0:0]
	for _, m := range mirrors {
		if m.Owner == 0 {
			own = append(own, m)
		}
	}
	mirrors = own
	if except.mirror.Host != "" {
		kept := mirrors[:0]
		for _, m := range mirrors {
			if m.Ref() != except.mirror {
				kept = append(kept, m)
			}
		}
		mirrors = kept
	}
	return ui.HomeHref(cards, mirrors, s.recentRefs(ctx)), team, nil
}

// ownHostConnected is whether one of the viewer's OWN computers is connected
// now (mirror.HostView.Online, from the plugin's hub): the onboarding page
// then leads with starting an agent rather than connecting a computer.
func (s *Server) ownHostConnected(ctx context.Context) bool {
	if s.ext.Mirror == nil {
		return false
	}
	for _, h := range s.ext.Mirror.Hosts(ctx) {
		if h.Online {
			return true
		}
	}
	return false
}

// redirectHome answers a request for `/` with homeTarget — or /agents, which
// draws the onboarding page, when there is nowhere to go or the read failed
// (handleAgentsHome reads again and says which): a 302 to a browser, and — for
// an htmx request (a boosted link to `/`, the header's wordmark) — a 200
// carrying HX-Redirect, because htmx follows a 3xx inside its XHR and would
// swap the target's body under a `/` left in the address bar.
func (s *Server) redirectHome(w http.ResponseWriter, r *http.Request) {
	to, err := s.homeTarget(r, s.leaving(r))
	if err != nil {
		s.logger.Printf("home: %v (opening /agents)", err)
	}
	if to == "" {
		// The onboarding page's URL, carrying the `leave…` query along: it
		// computes home again, and must leave the same session out.
		to = ui.HomeFallbackPath
		if r.URL.RawQuery != "" && s.leaving(r) != (homeExcept{}) {
			to += "?" + r.URL.RawQuery
		}
	}
	s.redirectTo(w, r, to)
}

// homeExcept is the one session home leaves out (homeTarget): an agent by id,
// or a mirrored window by its address. The zero value leaves nothing out.
type homeExcept struct {
	agent  int64
	mirror ui.MirrorRef
}

// leaving is the session `/?leave…` asks home to leave out — the page the
// viewer is leaving: an agent by name (ui.HomeLeavingPath; none when no agent
// of that name is readable, or the read fails) or a mirrored window by its
// address (ui.HomeLeavingMirrorPath).
func (s *Server) leaving(r *http.Request) homeExcept {
	q := r.URL.Query()
	if host := q.Get(ui.HomeLeaveHostParam); host != "" {
		return homeExcept{mirror: ui.MirrorRef{Host: host, Session: q.Get(ui.HomeLeaveSessionParam), Window: q.Get(ui.HomeLeaveWindowParam)}}
	}
	name := q.Get(ui.HomeLeaveParam)
	if name == "" || s.ext.Agents == nil {
		return homeExcept{}
	}
	a, err := s.ext.Agents.GetByName(r.Context(), name)
	if err != nil {
		return homeExcept{}
	}
	return homeExcept{agent: a.ID}
}

// redirectTo is redirectHome's answer for a destination: no copy kept (where
// home goes depends on who the chief is NOW), HX-Redirect for htmx, else 302.
func (s *Server) redirectTo(w http.ResponseWriter, r *http.Request, to string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, to, http.StatusFound)
}

// handleAgentsHome serves GET /agents, the retired Agents list page's URL:
// every link to it — an old bookmark, a PWA shortcut on a phone, a
// notification, a `?filter=` link the list once wrote — lands where home does
// (homeTarget), its query dropped; with nowhere to go it draws the onboarding
// page (ui.RenderAgentsHome) instead of redirecting, so `/` → /agents ends
// here rather than looping. A failed read is a 500 that says so, never the
// "No agents yet" page over agents that exist.
func (s *Server) handleAgentsHome(w http.ResponseWriter, r *http.Request) {
	to, team, err := s.homeResolve(r, s.leaving(r))
	if to != "" {
		s.redirectTo(w, r, to)
		return
	}
	if err != nil {
		s.logger.Printf("agents home: %v", err)
		http.Error(w, "could not load your agents", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	st := ui.AgentsHomeState{TeamEntries: team, HostConnected: s.ownHostConnected(r.Context())}
	if err := ui.RenderAgentsHome(w, s.navFeatures(r), st); err != nil {
		s.logger.Printf("agents home: render: %v", err)
	}
}
