package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A PAGE'S CAPABILITIES (internal/pages capabilities.go; docs/pages.md
// "Capabilities"). Every page starts with none. An agent ASKS
// (page_capabilities_request, or a script's publish with a "capabilities"
// field); the page's OWNER grants:
//
//   - 🔴 ONLY A PERSON WHO MAY MANAGE THE PAGE, AT THEIR OWN DOOR. The card a
//     request files is an owner card (attention.IsOwnerDoor: a signed-in
//     browser or the paired phone; a session's attention_answer is refused
//     before anything is decided). The page's screen grants and revokes with
//     its toggles, through requireOperatorWrite (a session and muster's own
//     Origin, so no agent's token and no share link reaches it) and
//     teamPageCreator (on a team's page, only its creator; the database's
//     pages_team_guard holds the same). No agent, no share-link viewer and
//     no other team member grants anything.
//   - 🔴 NEVER WITHOUT ASKING. Unlike sharing (page_share_request and "Let my
//     agents share pages without asking"), no setting makes a capability
//     request grant itself: network to named origins lets a page's script
//     send what it shows to those origins, and eval lets injected text run,
//     so the owner reads each one before it applies.
//   - A team's page files no card (no person is the team): its creator
//     decides on the page's screen.
//
// What the granted set DOES is pages.PolicyFor's, and pagePolicy is the one
// place this package asks for it: the shell routes and the content routes
// call it for the same page and the same view, so the frame's attributes and
// the content's headers always come from one set. A change applies to the
// next load of the page (the shell and content are no-store).
// ---------------------------------------------------------------------------

const (
	pageCapsRequestTool = "page_capabilities_request"

	// The card's two options.
	pageCapsGrantLabel = "Grant"
	pageCapsDenyLabel  = "Not now"

	// The hourly limits on NEW capability requests: per page, per requester
	// (an agent, a session's host, a token), per owner across their pages.
	pageCapsRequestLimit   = 6
	pageCapsRequesterLimit = 12
	pageCapsOwnerLimit     = 20

	pageCapsNotOwnersDoor = "Only you can grant a page more than the sandbox, in muster or on your paired phone — not from a session."
	pageCapsDecided       = "That request was already decided."
	pageCapsNotAnOption   = "Answer with “" + pageCapsGrantLabel + "” or “" + pageCapsDenyLabel + "”."
)

// pageCapsToolDef is page_capabilities_request as both doors offer it.
func pageCapsToolDef(id map[string]any) map[string]any {
	names := make([]string, len(pages.AllCapabilities))
	for i, c := range pages.AllCapabilities {
		names[i] = string(c)
	}
	return objSchema(map[string]any{
		"page_id": id,
		"capabilities": map[string]any{"type": "array", "minItems": 1, "maxItems": len(names),
			"items":       map[string]any{"type": "string", "enum": names},
			"description": "What the page needs beyond the sandbox."},
		"origins": map[string]any{"type": "array", "maxItems": pages.MaxCapOrigins, "items": map[string]any{"type": "string"},
			"description": "For network: each https origin the page loads from or calls (https://host[:port], or https://*.example.com), never muster's own."},
		"reason": strProp("Why, in one sentence your owner reads (e.g. \"to load three.js from its CDN and draw the model in 3D\")."),
	}, "page_id", "capabilities")
}

// pageCapsToolDescription is the tool's description.
const pageCapsToolDescription = "Ask your owner to let one of your pages do more than the sandbox allows. Every page starts with none: no network, " +
	"no eval, no WebAssembly, no workers, no fullscreen, no pointer lock, no downloads. Capabilities: network (with origins: " +
	"load scripts, styles, fonts, images and media from, and fetch, those https origins — e.g. a CDN library and an API), wasm " +
	"(WebAssembly), eval, workers (blob: workers), fullscreen, pointer-lock, downloads, and — in your owner's own view only, " +
	"never a share link's viewer — camera, microphone and trusted-sends (muster.submit from your page's script is sent as " +
	"your owner without the \"Send as you?\" confirm). Your owner is ALWAYS asked (a card, and the page's screen, where they " +
	"can also turn each one off later); nothing changes until they grant it, and it applies the next time the page is opened. " +
	"The result's status is \"pending\" (the ask's id: a dispatched agent is told the answer as a new message, a mirrored " +
	"Claude Code session waits with attention_wait{id: ask_id}) or \"granted\" (the page already has all of it). page_get " +
	"shows what the page has."

// pageSelfHosts is muster's own hosts, which no page may allowlist.
func (s *Server) pageSelfHosts() []string {
	return pages.SelfHosts(s.ext.PublicURL, s.ext.PagesPublicURL)
}

// pagePolicy is THE policy of a view of page id: its granted set through
// pages.PolicyFor — owner true for the owner's own view. A failed read is
// logged and serves the policy of NO capability (the safe direction).
func (s *Server) pagePolicy(ctx context.Context, id int64, owner bool) pages.Policy {
	st, err := s.ext.Pages.Capabilities(ctx, id)
	if err != nil {
		if !errors.Is(err, pages.ErrNotFound) {
			s.logger.Printf("pages: page %d: read its capabilities: %v (served with none)", id, err)
		}
		return pages.NoCaps()
	}
	return pages.PolicyFor(st.Granted, owner)
}

// pageOwnerView reports whether ctx's view of page pg is its OWNER's own, for
// the capabilities the owner's view alone gets (camera, microphone,
// trusted-sends): a person who may manage it (pages.MayManage). A team
// member who may only view a team's page is not: those are the owner's.
func pageOwnerView(ctx context.Context, pg pages.Page) bool { return pageManageable(ctx, pg) }

// pageCapsInput is a request's capabilities, as a tool or the publish API
// carries them, checked (pages.ParseCaps).
type pageCapsInput struct {
	Capabilities []string `json:"capabilities"`
	Origins      []string `json:"origins"`
	Reason       string   `json:"reason"`
}

func (s *Server) toolPageCapsRequest(ctx context.Context, c toolCaller, creator pages.Creator, arguments string) string {
	var in struct {
		PageID int64 `json:"page_id"`
		pageCapsInput
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil || in.PageID <= 0 {
		return toolErr("arguments are {page_id, capabilities, origins?, reason?}")
	}
	p, err := s.ext.Pages.PageFor(ctx, creator, in.PageID)
	if err != nil {
		return pageToolRefusal("read", in.PageID, err)
	}
	by := creator.Label
	if c.unproven {
		by = unprovenAsker
	}
	out, refusal := s.requestPageCaps(ctx, c.asker, c, p, by, in.pageCapsInput)
	if refusal != "" {
		return toolErr("%s", refusal)
	}
	return toolJSON(out)
}

// requestPageCaps files in as page p's pending request, by (an agent's label
// or "a script with your token"), and — on a person's page — the owner card
// that decides it. The answer's fields, or a refusal sentence.
func (s *Server) requestPageCaps(ctx context.Context, asker attention.Asker, c toolCaller, p pages.Page, by string, in pageCapsInput) (map[string]any, string) {
	want, err := pages.ParseCaps(in.Capabilities, in.Origins, s.pageSelfHosts())
	if err != nil {
		return nil, strings.TrimPrefix(err.Error(), pages.ErrCaps.Error()+": ")
	}
	if want.Empty() {
		return nil, "name at least one capability"
	}
	reason := strings.TrimSpace(in.Reason)
	if r := []rune(reason); len(r) > pages.MaxCapReasonRunes {
		reason = string(r[:pages.MaxCapReasonRunes])
	}
	team := s.ownerIsTeam(ctx, p.OwnerID)
	if !team && s.ext.Attention == nil {
		return nil, "your owner cannot be asked on this server (no attention queue), so nothing can be granted"
	}
	// A request for what the page already has, or the same request again
	// (what the page lacks is exactly what already waits), files nothing: no
	// card, no log line, no slot of the hourly limits.
	if cur, err := s.ext.Pages.Capabilities(ctx, p.ID); err == nil {
		if cur.Granted.Missing(want).Empty() {
			return map[string]any{"page_id": p.ID, "granted": capsView(cur.Granted), "status": "granted",
				"note": "The page already has everything you asked for."}, ""
		}
		if missing := cur.Granted.Missing(want); cur.Request != nil && missing.Equal(cur.Request.Caps) {
			out := map[string]any{"page_id": p.ID, "granted": capsView(cur.Granted), "status": "pending", "requested": capsView(cur.Request.Caps),
				"note": "This is already waiting for your owner; nothing new was filed."}
			if cur.Request.AskID > 0 {
				out["ask_id"] = cur.Request.AskID
			}
			return out, ""
		}
	}
	// A new request, within the hourly limits — per page, per owner across
	// all their pages, per requester — counted from the pages' own logs, so
	// a restart forgets nothing and spreading requests over pages does not
	// multiply the cards an owner gets.
	n, err := s.ext.Pages.RecentCapabilityRequests(ctx, p.ID, by, s.now().Add(-time.Hour))
	if err != nil {
		s.logger.Printf("pages: page %d: count recent capability requests: %v", p.ID, err)
		return nil, "the request could not be recorded"
	}
	switch {
	case n.Page >= pageCapsRequestLimit:
		return nil, "this page has asked for capabilities " + strconv.Itoa(pageCapsRequestLimit) + " times in the last hour; wait for your owner's answer"
	case n.By >= pageCapsRequesterLimit:
		return nil, "you have asked for capabilities " + strconv.Itoa(pageCapsRequesterLimit) + " times in the last hour; wait for your owner's answers"
	case n.Owner >= pageCapsOwnerLimit:
		return nil, "your owner has been asked for capabilities " + strconv.Itoa(pageCapsOwnerLimit) + " times in the last hour; wait for their answers"
	}
	st, prev, stored, err := s.ext.Pages.RequestCapabilities(ctx, p.ID, pages.CapRequest{Caps: want, Reason: reason, RequestedBy: by})
	if err != nil {
		s.logger.Printf("pages: page %d: capability request: %v", p.ID, err)
		return nil, "the request could not be recorded"
	}
	out := map[string]any{"page_id": p.ID, "granted": capsView(st.Granted)}
	if !stored {
		out["status"] = "granted"
		out["note"] = "The page already has everything you asked for."
		return out, ""
	}
	if prev != nil && prev.AskID > 0 {
		// One request at a time: the one it replaced decides nothing now.
		if _, err := s.cancelAsk(ctx, prev.AskID); err != nil && !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("pages: page %d: withdraw the replaced capability card %d: %v", p.ID, prev.AskID, err)
		}
	}
	asked := st.Request.Caps
	out["status"], out["requested"] = "pending", capsView(asked)
	if team {
		out["note"] = "This is a team's page: the person who started you decides on the page's screen in muster. Nothing changes until they grant it."
		return out, ""
	}
	askedIn := ""
	if c.agent != nil {
		askedIn = s.chiefAskedSession(ctx, c.agent.ID)
	}
	a, err := s.ext.Attention.Create(ctx, attention.New{Asker: asker, Question: pageCapsQuestion(by, p, asked, reason),
		Options: []string{pageCapsGrantLabel, pageCapsDenyLabel}, Timeout: attention.MaxTimeout, OwnerCard: true, AskedSession: askedIn})
	if err == nil {
		// 🔴 BOUND TO THE REQUEST IT DESCRIBES: if another request replaced
		// this one meanwhile, the card is withdrawn — its words would grant
		// something else.
		err = s.ext.Pages.SetCapabilityAsk(ctx, p.ID, a.ID, st.Request.Fingerprint())
	}
	if err != nil {
		if a.ID > 0 {
			_, _ = s.cancelAsk(ctx, a.ID)
		}
		if errors.Is(err, pages.ErrCapRequestChanged) {
			out["note"] = "A newer request for this page replaced this one before your owner was asked; only the newest is asked."
			return out, ""
		}
		s.logger.Printf("pages: page %d: ask the owner for capabilities: %v", p.ID, err)
		out["note"] = "Your owner could not be sent a card; the request waits on the page's screen in muster, where they can grant it."
		return out, ""
	}
	s.askFiled(a)
	out["ask_id"] = a.ID
	out["next"] = "Your owner decides on the Attention view, their phone or the page's screen. " + askNext(c, a) +
		" Once granted, it applies the next time the page is opened; page_get{page_id: " + strconv.FormatInt(p.ID, 10) + "} shows what the page has."
	return out, ""
}

// capsView is a set as a tool's result shows it.
func capsView(x pages.Caps) map[string]any {
	names := x.Names()
	origins := x.Origins
	if origins == nil {
		origins = []string{}
	}
	return map[string]any{"capabilities": names, "origins": origins}
}

// pageCapsWords is a set in plain words: each capability, network with its
// origins, eval with its warning.
func pageCapsWords(x pages.Caps) string {
	var parts []string
	for _, c := range x.Set {
		switch c {
		case pages.CapNetwork:
			parts = append(parts, "network to "+strings.Join(x.Origins, ", "))
		case pages.CapEval:
			parts = append(parts, "eval (makes injected code easier to run)")
		default:
			if c.OwnerOnly() {
				parts = append(parts, string(c)+" (your own view only)")
			} else {
				parts = append(parts, string(c))
			}
		}
	}
	if len(parts) == 0 && len(x.Origins) > 0 {
		parts = append(parts, "network to "+strings.Join(x.Origins, ", "))
	}
	return strings.Join(parts, "; ")
}

// pageCapsQuestion is the card's question: the page by its title, who asks,
// EVERY capability and origin it would get, the reason. No address and no id
// (the operator rule for a card's top layer).
func pageCapsQuestion(by string, p pages.Page, x pages.Caps, reason string) string {
	q := "Let the page “" + truncate(textplain.Title(p.Title), 120) + "” do more than the sandbox allows? " +
		pageMakerName(by, p.Creator.MirrorHost) + " asks for: " + pageCapsWords(x) + "."
	if reason != "" {
		q += " Its reason: " + truncate(reason, 300)
	}
	if x.Has(pages.CapNetwork) {
		q += " With network, the page's script can send what it shows, and what is typed into it, to those addresses."
	}
	return q + " A share link's viewer never gets the camera, the microphone or trusted sends. It applies the next time the page is opened; " +
		"you can turn each one off on the page's screen."
}

// pageCapsForAnswer is THE TAP on a capability request's card (answerAskFrom,
// BEFORE the answer is recorded): handled false when ask id is no such card.
// The owner's own door only, one of the two options, the request still the
// one the card names.
func (s *Server) pageCapsForAnswer(ctx context.Context, id int64, answer string, src attention.AnswerSource) (bool, error) {
	if s.ext.Pages == nil || s.ext.Attention == nil {
		return false, nil
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Status != attention.Open {
		return false, nil
	}
	pageID, _, err := s.ext.Pages.CapabilityRequestByAsk(ctx, id)
	if err != nil {
		return false, nil
	}
	if src.ViaSession() || !attention.IsOwnerDoor(ctx, a.Owner) {
		return true, errReleaseRefused(pageCapsNotOwnersDoor)
	}
	var grant bool
	switch strings.TrimSpace(answer) {
	case pageCapsGrantLabel:
		grant = true
	case pageCapsDenyLabel:
	default:
		return true, errReleaseRefused(pageCapsNotAnOption)
	}
	uid := int64(0)
	if p, ok := authz.From(ctx); ok {
		uid = p.UserID
	}
	if _, _, err := s.ext.Pages.DecideCapabilityRequest(ctx, pageID, id, "", grant, "owner", uid); err != nil {
		if errors.Is(err, pages.ErrNoCapRequest) {
			return true, errReleaseRefused(pageCapsDecided)
		}
		s.logger.Printf("pages: page %d: decide capability card %d: %v", pageID, id, err)
		return true, errReleaseRefused("The request could not be decided. Try again.")
	}
	s.logger.Printf("pages: page %d: capability request (card %d) %s by its owner", pageID, id, map[bool]string{true: "granted", false: "declined"}[grant])
	return true, nil
}

// --- the page's screen ----------------------------------------------------------

// handlePageCaps is POST /pages/{id}/capabilities: the owner's toggles make
// the granted set exactly what the form says (cap, repeated; origins, one per
// line).
func (s *Server) handlePageCaps(w http.ResponseWriter, r *http.Request) {
	id, p, ok := s.pageCapsTarget(w, r)
	if !ok {
		return
	}
	_ = r.ParseForm()
	x, err := pages.ParseCaps(r.PostForm["cap"], strings.Split(r.PostFormValue("origins"), "\n"), s.pageSelfHosts())
	if err != nil {
		s.renderPageDetail(w, r, id, http.StatusBadRequest, strings.TrimPrefix(err.Error(), pages.ErrCaps.Error()+": ")+".", "", "")
		return
	}
	if _, err := s.ext.Pages.SetCapabilities(r.Context(), p.ID, x, "owner", pageActor(r.Context())); err != nil {
		s.logger.Printf("pages: page %d: set capabilities: %v", id, err)
		s.renderPageDetail(w, r, id, http.StatusInternalServerError, "The capabilities could not be saved.", "", "")
		return
	}
	http.Redirect(w, r, pagePath(id)+"#capabilities", http.StatusSeeOther)
}

// handlePageCapsDecide is POST /pages/{id}/capabilities/request: the owner's
// Grant or Decline of the pending request on the page's screen (decision
// "grant" or "decline"). The request's card, if any, is settled with it.
func (s *Server) handlePageCapsDecide(w http.ResponseWriter, r *http.Request) {
	id, p, ok := s.pageCapsTarget(w, r)
	if !ok {
		return
	}
	var grant bool
	switch r.PostFormValue("decision") {
	case "grant":
		grant = true
	case "decline":
	default:
		s.renderPageDetail(w, r, id, http.StatusBadRequest, "Choose Grant or Decline.", "", "")
		return
	}
	// 🔴 THE REQUEST THE OWNER WAS SHOWN, AND NO OTHER: the form carries its
	// fingerprint, and a request replaced since is refused, nothing decided.
	fp := r.PostFormValue("request")
	if fp == "" {
		s.renderPageDetail(w, r, id, http.StatusBadRequest, "That request changed. Review it again.", "", "")
		return
	}
	_, req, err := s.ext.Pages.DecideCapabilityRequest(r.Context(), p.ID, 0, fp, grant, "owner", pageActor(r.Context()))
	if err != nil {
		if errors.Is(err, pages.ErrCapRequestChanged) {
			s.renderPageDetail(w, r, id, http.StatusConflict, "That request changed. Review it again.", "", "")
			return
		}
		if errors.Is(err, pages.ErrNoCapRequest) {
			s.renderPageDetail(w, r, id, http.StatusConflict, "That request was already decided.", "", "")
			return
		}
		s.logger.Printf("pages: page %d: decide capability request: %v", id, err)
		s.renderPageDetail(w, r, id, http.StatusInternalServerError, "The request could not be decided.", "", "")
		return
	}
	if req != nil && req.AskID > 0 {
		// Decided here: its card would decide nothing now.
		if _, err := s.cancelAsk(r.Context(), req.AskID); err != nil && !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("pages: page %d: withdraw capability card %d: %v", id, req.AskID, err)
		}
	}
	http.Redirect(w, r, pagePath(id)+"#capabilities", http.StatusSeeOther)
}

// pageCapsTarget is the page a capability write names, refused (404, or 403
// for a reader who may not manage it — teamPageCreator answered a team
// member already) when it is not the caller's to change.
func (s *Server) pageCapsTarget(w http.ResponseWriter, r *http.Request) (int64, pages.Page, bool) {
	if !s.pagesOn() {
		s.writeFeatureDisabled(w, r, features.Pages)
		return 0, pages.Page{}, false
	}
	id, ok := pageIDParam(r)
	if !ok {
		s.renderPagesList(w, r, http.StatusNotFound, "No such page.")
		return 0, pages.Page{}, false
	}
	p, err := s.ext.Pages.Page(r.Context(), id)
	if err != nil {
		s.renderPagesList(w, r, http.StatusNotFound, "No such page.")
		return 0, pages.Page{}, false
	}
	if !pageManageable(r.Context(), p) {
		http.Error(w, "only the page's owner can change what it may do", http.StatusForbidden)
		return 0, pages.Page{}, false
	}
	return id, p, true
}

// pageActor is the person acting, for the log.
func pageActor(ctx context.Context) int64 {
	if p, ok := authz.From(ctx); ok {
		return p.UserID
	}
	return 0
}

// pageCapsSectionHTML is the page screen's Capabilities section: what the
// page may do beyond the sandbox, a pending request with Grant and Decline,
// the toggles (for a reader who may manage the page; others read it), and
// the log.
func pageCapsSectionHTML(id int64, st pages.CapState, manage bool, now time.Time) string {
	esc := html.EscapeString
	base := pagePath(id)
	// 🔴 A PAGE WITH NOTHING GRANTED AND NOTHING ASKED SAYS ONE WORD: the
	// screen draws a thing only when there is one (pages-declutter.spec.ts
	// caps its words), so the section is then a closed "Capabilities" the
	// owner opens to grant — and, for a reader who may not, nothing at all.
	quiet := st.Granted.Empty() && st.Request == nil && len(st.Log) == 0
	if quiet && !manage {
		return ""
	}
	var b strings.Builder
	if quiet {
		b.WriteString(`<details id="capabilities" data-page-caps><summary class="press flex min-h-[44px] cursor-pointer list-none items-center text-sm text-fg2 [&::-webkit-details-marker]:hidden" data-page-caps-summary>Capabilities</summary>
<div class="flex flex-col gap-2">
`)
	} else {
		b.WriteString(`<section id="capabilities" class="flex flex-col gap-2" data-page-caps>
`)
	}
	b.WriteString(`<div class="flex items-center gap-1"><h2 class="text-sm font-semibold text-fg">Capabilities</h2>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "page-caps-about", Label: "About capabilities", Heading: "Capabilities",
			Lead: "A page runs in a sandbox: no network, no eval, no WebAssembly, no workers, no fullscreen, no downloads. Its agent can ask for more; " +
				"nothing changes until you grant it, and a change applies the next time the page is opened. A share link's viewer never gets the camera, the microphone or trusted sends."}) + `</div>
`)
	granted := "None: the sandbox."
	if !st.Granted.Empty() {
		granted = pageCapsWords(st.Granted) + "."
	}
	b.WriteString(`<p class="text-sm text-fg" data-page-caps-granted>` + esc(granted) + `</p>
`)
	if st.Request != nil {
		rq := st.Request
		b.WriteString(`<div class="` + flowsCardClass + `" data-page-caps-request>
<span class="text-sm font-semibold text-fg">` + esc(pageMakerName(rq.RequestedBy, "")) + ` asks for: ` + esc(pageCapsWords(rq.Caps)) + `.</span>
`)
		if rq.Reason != "" {
			b.WriteString(`<span class="text-sm text-fg2" data-page-caps-reason>Its reason: ` + esc(rq.Reason) + `</span>
`)
		}
		if manage {
			fp := `<input type="hidden" name="request" value="` + esc(rq.Fingerprint()) + `">`
			b.WriteString(`<div class="flex flex-wrap items-center gap-2"><form method="POST" action="` + base + `/capabilities/request"><input type="hidden" name="decision" value="grant">` + fp +
				`<button type="submit" class="` + pageQuietButton + `" data-page-caps-grant>Grant</button></form>` +
				`<form method="POST" action="` + base + `/capabilities/request"><input type="hidden" name="decision" value="decline">` + fp +
				`<button type="submit" class="` + pageQuietButton + `" data-page-caps-decline>Decline</button></form></div>
`)
		}
		b.WriteString(`</div>
`)
	}
	if manage {
		// The toggles fold away (the page's screen draws a thing only when
		// there is one): "Change" opens them.
		b.WriteString(`<details data-page-caps-change><summary class="press flex min-h-[44px] cursor-pointer list-none items-center text-sm text-fg2 [&::-webkit-details-marker]:hidden" data-page-caps-change-summary>Change what this page may do</summary>
<form method="POST" action="` + base + `/capabilities" class="flex flex-col gap-2" data-page-caps-form>
<fieldset class="flex flex-col gap-1"><legend class="sr-only">What this page may do</legend>
`)
		for _, c := range pages.AllCapabilities {
			checked := ""
			if st.Granted.Has(c) {
				checked = " checked"
			}
			// Each one a toggle chip, the Pages screen's own (ui.PagesWaitingClass:
			// the checkbox invisible over the whole 44px chip), its meaning beside it.
			b.WriteString(`<div class="flex flex-wrap items-center gap-x-2 gap-y-1"><label class="` + ui.PagesWaitingClass + `"><input type="checkbox" name="cap" value="` + string(c) + `"` + checked +
				` class="` + ui.PagesWaitingInputClass + `" data-page-cap="` + string(c) + `">` + string(c) + `</label><span class="text-sm text-fg2">` + esc(c.Describe()) + `</span></div>
`)
		}
		b.WriteString(`</fieldset>
<label class="flex flex-col gap-1 text-sm text-fg">Network origins, one per line (https only)<textarea name="origins" rows="3" class="rounded-lg bg-bg p-2 text-sm text-fg ring-1 ring-inset ring-edge" data-page-caps-origins>` +
			esc(strings.Join(st.Granted.Origins, "\n")) + `</textarea></label>
<div><button type="submit" class="` + pageQuietButton + `" data-page-caps-save>Save</button></div>
</form></details>
`)
	}
	if len(st.Log) > 0 {
		b.WriteString(`<details data-page-caps-log><summary class="press flex min-h-[44px] cursor-pointer list-none items-center text-sm text-fg2 [&::-webkit-details-marker]:hidden">Changes (` +
			strconv.Itoa(len(st.Log)) + `)</summary><ul class="flex flex-col divide-y divide-line">
`)
		for _, e := range st.Log {
			who := e.By
			if who == "owner" {
				who = "Owner"
			} else {
				who = pageMakerName(who, "")
			}
			b.WriteString(`<li class="py-2 text-sm text-fg" data-page-caps-event="` + esc(e.Action) + `">` + esc(who) + ` ` + esc(e.Action) + `: ` + esc(pageCapsWords(e.Caps)) +
				` <span class="text-xs text-fg2">` + ui.PlainWhenTitledHTML("", e.At, now, "") + `</span></li>
`)
		}
		b.WriteString(`</ul></details>
`)
	}
	if quiet {
		b.WriteString(`</div></details>
`)
	} else {
		b.WriteString(`</section>
`)
	}
	return b.String()
}
