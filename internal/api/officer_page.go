package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S OWN PAGE (migration 0203; docs/pages.md "An officer's page",
// docs/officers.md "Its page").
//
//	officer_page_publish{title, blocks}   publish the officer's ONE page: made
//	                                      on the first call, a new version on
//	                                      every later one
//
// An officer whose charter asks for it publishes its dashboard each run, and
// its screen in muster shows the newest version (officerPageHTML).
//
// 🔴 FOUND BY THE OFFICER, NEVER BY THE INSTANCE. An officer's instances are
// replaced — a new agent row, a restart, a pod officer or a host one — and
// every one of them must reach the same page, so the page is the one row of
// (owner, officer id) (pages.officer_id, unique per owner): not page_update's
// creator scope (pages.agent_id = the caller), which a replacement instance
// would never match. The officer is the one dispatchOfficerTool bound the
// calling agent row to (officerOf), never an argument — naming another
// officer is refused there — so no officer can reach another's page, and a
// caller that is no officer's instance never gets here.
//
// 🔴 RUN AS THE OFFICER'S OWNER (officerPrincipal): the page is the owner's
// (a person's, or a team's for a team officer, which the team's members then
// read: 0165), whichever door the instance called through — a pod instance's
// token or a host instance's mirror host.
//
// ROLLING AND QUIET. The page keeps its newest pages.MaxRollingVersions
// versions and never refuses at the cap; and a publish pushes nothing (an
// officer's page is information: officerPushPagePublished and
// officerPushPageUpdated are classified so in officer_push.go).
// ---------------------------------------------------------------------------

// officerPageToolDef is officer_page_publish's definition.
func officerPageToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: officers.ToolPagePublish,
		Description: "Publish YOUR page: the one page your owner sees on your screen in muster, your dashboard. The first call makes it; every later call " +
			"replaces what it shows with a new version (the older versions stay, newest " + strconv.Itoa(pages.MaxRollingVersions) + " kept, and your owner can open them). " +
			"It is yours whichever of your instances calls, so publish the WHOLE page each time, never a change to it. Publishing notifies nobody: your owner reads it " +
			"when they look. Use it when your charter asks you to keep a page or a dashboard; for anything that needs your owner's answer, ask instead. " +
			"title is the page's heading. blocks are a page's blocks, as page_create documents them (markdown, callout, stats, sections, session, fleet, officers, the built-in components, and html): " +
			"a dashboard leads with a stats block.",
		Parameters: objSchema(map[string]any{
			"title":  strProp("The page's title: one line."),
			"blocks": pageBlocksSchema(),
		}, "title", "blocks")}
}

// officerPagePublish is officer_page_publish for instance a of officer o
// (dispatchOfficerTool has bound a to o).
func (s *Server) officerPagePublish(ctx context.Context, a agents.Agent, o officers.Officer, arguments string) string {
	if !s.pagesOn() {
		return toolErr("%s: pages are not on for this server, so you have no page to publish", officers.ToolPagePublish)
	}
	var in struct {
		Title  *string         `json:"title"`
		Blocks json.RawMessage `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil {
		return toolErr("arguments are {title, blocks}")
	}
	if !hasBlocks(in.Blocks) {
		return toolErr("blocks is required: a list of blocks, as page_create takes")
	}
	title, blocks, size, refusal := pageVersionInput(in.Title, true, in.Blocks, &pageExtrasInput{})
	if refusal != "" {
		return toolErr("%s", refusal)
	}
	c := pages.Creator{AgentID: a.ID, Label: a.Name}
	p, v, created, err := s.ext.Pages.PublishOfficerPage(s.officerPrincipal(ctx, o.Owner), c, o.ID, title, blocks, size)
	if err != nil {
		if !errors.Is(err, pages.ErrTooMany) && !errors.Is(err, pages.ErrInvalid) {
			s.logger.Printf("officers: %s: publish its page: %v", o.ID, err)
		}
		return pageToolRefusal("published", 0, err)
	}
	s.pageLiveWake(p.ID)
	s.phonePagesChanged(p.OwnerID)
	// 🔴 QUIET: both are classified as information for an officer
	// (officerPushes), so neither pushes; called so an officer's page is
	// held to the same table as every other officer push path.
	if created {
		s.pagePublished(p, true)
	} else {
		s.pageUpdated("officer:"+o.Key(), pageUpdatedRef{id: p.ID, owner: p.OwnerID, version: v.Version, title: p.Title, creator: p.Creator, byOfficer: true})
	}
	return toolJSON(withPageNotes(map[string]any{"page_id": p.ID, "version": v.Version, "title": p.Title, "created": created,
		"size": pageSizeLine(size), "preview_url": s.pageViewURL(p.ID),
		"note": "Your owner sees this version on your screen in muster. Nobody was notified. Publish the whole page again on your next run."}, blocks))
}

// officerPageHTML is the Overview's section right after Needs you (above How
// it runs and the rest) once the officer has published its page: the page's own title, when it last published, an Open
// button to the full view (where its versions are), and the newest version
// framed as a session's panel frames a page (ui.SessionPageEmbedPath, the
// owner's own view with ?embed=1, in ui.SessionPageSandbox). "" when the
// officer has published none, when pages are off, or when it cannot be read
// (logged): nothing is drawn rather than a broken frame.
//
// 🔴 READ AS THE VIEWER (ctx is the request's): row-level security decides,
// as for every page — the owner, and on a team officer's page each member of
// the team (0165) — so the screen shows exactly what the frame then serves.
func (s *Server) officerPageHTML(ctx context.Context, sc officerScope, v declaredOfficerView) string {
	if !s.pagesOn() {
		return ""
	}
	p, err := s.ext.Pages.OfficerPage(ctx, sc.Owner, v.ID)
	if err != nil {
		if !errors.Is(err, pages.ErrNotFound) {
			s.logger.Printf("officers: read officer %s of %d's page: %v", v.ID, sc.Owner, err)
		}
		return ""
	}
	esc := html.EscapeString
	id := strconv.FormatInt(p.ID, 10)
	title := textplain.Title(p.Title)
	if strings.TrimSpace(title) == "" {
		title = "Its page"
	}
	return `<section class="` + adminCard + ` ` + ui.OfficerSpanClass + `" id="officer-page" data-officer-page="` + id + `">
<p class="text-xs font-semibold uppercase tracking-wide text-fg2">Its page</p>
<div class="flex flex-wrap items-center gap-2"><h2 class="min-w-0 flex-1 break-words text-base font-semibold text-fg" data-officer-page-title>` + esc(title) + `</h2>` +
		`<a href="` + esc(ui.PageViewPath(p.ID)) + `" class="` + adminButton + ` inline-flex items-center" id="officer-page-open">Open</a></div>
<p class="text-xs text-fg2" data-officer-page-updated>Updated ` + esc(ui.PlainWhen(p.UpdatedAt, s.now())) + `. Earlier versions are on the full page.</p>
<iframe src="` + esc(ui.SessionPageEmbedPath(p.ID)) + `" sandbox="` + ui.SessionPageSandbox + `" title="` + esc(title) + `" loading="lazy" ` +
		`class="` + ui.OfficerPageFrameClass + `" data-officer-page-frame></iframe>
</section>`
}
