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

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AUTO-APPROVAL POLICIES FOR CONTENT SETS (internal/plugins
// content_policies.go holds the terms; docs/plugins.md "Auto-approval
// policies"): the owner lets one AUTHORING officer's sets for one plugin and
// posting officer be approved with no tap.
//
//   - The owner PROPOSES a policy: POST /api/plugins/{plugin}/content-policies
//     (their own personal token; `muster content-set policy put`). A proposed
//     policy approves nothing.
//   - The owner ENABLES it in their browser, GET /plugins/content-policies
//     then POST /plugins/content-policies/{id}/enable — under the step-up
//     rule, as a content set's approval, naming the policy_sha256 shown.
//     🔴 NO TOKEN ENABLES ONE, and no MCP tool: the personal token is
//     exactly what the agents that build posts hold today.
//   - THE AGENT DOOR: POST /agent/content-sets/{plugin}, with the calling
//     agent's OWN token (requireAgentToken). muster attributes the set to an
//     officer only through a chain it recorded itself (contentAuthorOf):
//     the agent row is bound to a task, that task was handed off by the
//     officer (officer_task_handoffs: officer_task_handoff, only for a task
//     the officer filed), and the agent is neither the chief, a host
//     officer's row, nor one of that officer's own instances. A set with no
//     such chain is refused (403, nothing stored); one with a chain but no
//     policy naming (plugin, posting officer, that officer) is refused too.
//     With a policy, the set is stored and approved in the same transaction
//     when every term holds, or left PENDING for the owner as ever.
//   - POST /agent/content-entries/{id}/media: the authoring agent binds the
//     media of an entry of a set IT filed — only an entry that named its
//     hashes (pinned), so exactly the bytes the set's binding covers.
//   - The owner is pushed a decision-free FYI per auto-approved set
//     (notifyContentAutoApproved), and the review push of each binding
//     (notifyContentReview), with the Veto / Suspend switches one tap away.
//     POST /api/content-policies/{id}/disable and the page's Disable stop new
//     auto-approvals at once.
// ---------------------------------------------------------------------------

const (
	contentPoliciesAPIPath       = "/api/plugins/{plugin}/content-policies"
	contentPoliciesListAPIPath   = "/api/content-policies"
	contentPolicyDisableAPIPath  = "/api/content-policies/{id}/disable"
	contentPoliciesPagePath      = pluginsPath + "/content-policies"
	agentContentSetsPath         = "/agent/content-sets/{plugin}"
	agentContentEntryMediaPath   = "/agent/content-entries/{id}/media"
	maxContentPolicyRequestBytes = 64 << 10
)

// AgentContentNotAttributable is the agent door's refusal of a set muster
// cannot attribute to an officer's hand-off.
const AgentContentNotAttributable = "this agent cannot file a content set: muster files one here only for an agent working a task an officer " +
	"handed off (officer_task_handoff), and this agent's task was not — file it with your owner's own token instead, and your owner approves it"

// ContentPolicyNeedsStepUp is the page's refusal of an enable without a
// recent sign-in.
const ContentPolicyNeedsStepUp = "Enabling an auto-approval policy needs a recent sign-in. Confirm it's you, then enable it again."

// TrustedHostRisk is the sentence the Enable page shows for a policy that
// trusts host: the risk the owner accepts by enabling it.
func TrustedHostRisk(host string) string {
	return "any process on " + host + " running as your user could file a set this policy approves. Sets filed from a session muster " +
		"launched on " + host + " for this officer's hand-off are approved like a pod agent's."
}

// AutoStartWords is how the Enable page says a policy's auto-start.
func AutoStartWords(p plugins.ContentPolicy) string {
	return "this officer's hand-offs to " + *p.TrustedHost + " in " + *p.AutoStartRepo + " start with no tap from you, at most " +
		strconv.Itoa(p.MaxStartsPerWeek) + " in any 7 days. You are told of each one."
}

// ContentPolicyStepUpWhy is the confirm dialog's sentence on the policies
// page, whose Enable forms are data-step-up-form.
func ContentPolicyStepUpWhy() string {
	return "Enabling an auto-approval policy needs a sign-in from the last " + stepup.WindowText() + "."
}

// agentContentNoPolicy is the agent door's refusal when no policy of the
// owner names the set's plugin, posting officer and the chain's officer.
func agentContentNoPolicy(plugin string, n plugins.NewContentSet) string {
	author := ""
	if n.Author != nil {
		author = n.Author.Officer
	}
	return "no auto-approval policy of your owner's names plugin " + plugin + ", posting officer " + n.Officer + " and authoring officer " +
		author + ": file the set with your owner's own token instead, and your owner approves it"
}

// hostAuthorKey carries, on a request admitted by a host dispatch's launch
// token (requireContentAuthor), the dispatch that token names.
type hostAuthorKey struct{}

func hostAuthorFrom(ctx context.Context) (plugins.HostContentAuthor, bool) {
	a, ok := ctx.Value(hostAuthorKey{}).(plugins.HostContentAuthor)
	return a, ok && a.DispatchID > 0
}

// requireContentAuthor admits the agent door of content sets: a POD agent's
// own token (requireAgentToken, unchanged), or a HOST DISPATCH's launch token
// (plugins.ContentTokenPrefix), which muster minted when it launched that
// dispatch for an officer's hand-off to a host the owner's policy trusts and
// delivered into that session alone. The launch token is resolved to its row
// as the system scope (as an agent token is: no principal exists yet), and
// only while the dispatch is live and its task open; the request then acts
// as the row's owner. A token that resolves to nothing is the same 401 as an
// unknown agent token.
func (s *Server) requireContentAuthor(next http.HandlerFunc) http.HandlerFunc {
	agentDoor := s.requireAgentToken(next)
	return func(w http.ResponseWriter, r *http.Request) {
		tok := hookTokenFromRequest(r)
		if !plugins.LooksLikeContentToken(tok) {
			agentDoor(w, r)
			return
		}
		ps, ok := s.contentStore()
		if !ok {
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid agent token"})
			return
		}
		a, err := ps.ContentAuthorByToken(authz.System(r.Context()), tok)
		if err != nil {
			if !errors.Is(err, plugins.ErrContentTokenInvalid) {
				s.logger.Printf("plugins: content-author token lookup: %v", err)
			}
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid agent token"})
			return
		}
		p := s.principalFor(r.Context(), a.Owner, authz.ViaAgent)
		s.admit(w, r.WithContext(context.WithValue(r.Context(), hostAuthorKey{}, a)), next, p)
	}
}

// contentAuthorOf is the hand-off chain of the request's caller — the pod
// agent its token names, or the host dispatch its launch token names — or
// why it has none. The plugin store re-reads the chain in the filing's
// transaction (plugins.contentAuthorChainTx); this read picks the officer and
// refuses the callers that must never author: a team's, the chief, a host
// officer's or host chief's row, and the officer's own instances.
func (s *Server) contentAuthorOf(ctx context.Context, ps *plugins.PGStore) (plugins.ContentAuthor, string) {
	p := authz.MustFrom(ctx)
	if p.Team {
		return plugins.ContentAuthor{}, "a team's agent files no content set: a content policy is a person's"
	}
	if h, ok := hostAuthorFrom(ctx); ok {
		officer, err := ps.HandoffOfficerOfTask(ctx, h.TaskID)
		if err != nil {
			if !errors.Is(err, plugins.ErrNotAttributable) {
				s.logger.Printf("plugins: host dispatch %d content set: read its task's hand-off: %v", h.DispatchID, err)
			}
			return plugins.ContentAuthor{}, AgentContentNotAttributable
		}
		return plugins.ContentAuthor{Officer: officer, DispatchID: h.DispatchID, Host: h.Host, TaskID: h.TaskID}, ""
	}
	a, ok := agentFromContext(ctx)
	switch {
	case !ok:
		return plugins.ContentAuthor{}, AgentContentNotAttributable
	case a.RunsOnHost != "" || s.isChiefAgent(ctx, a):
		return plugins.ContentAuthor{}, AgentContentNotAttributable
	case a.NoteID == nil:
		return plugins.ContentAuthor{}, AgentContentNotAttributable
	}
	officer, err := ps.HandoffOfficerOfTask(ctx, *a.NoteID)
	if err != nil {
		if !errors.Is(err, plugins.ErrNotAttributable) {
			s.logger.Printf("plugins: agent %d content set: read its task's hand-off: %v", a.ID, err)
		}
		return plugins.ContentAuthor{}, AgentContentNotAttributable
	}
	// 🔴 AN OFFICER NEVER AUTHORS THROUGH ITS OWN INSTANCE: the chain is a
	// hand-off to ANOTHER agent, which the owner approved starting.
	if s.isOfficerInstance(a.OwnerID, officer, a.Name) {
		return plugins.ContentAuthor{}, AgentContentNotAttributable
	}
	return plugins.ContentAuthor{Officer: officer, AgentID: a.ID, TaskID: *a.NoteID}, ""
}

// authoredByCaller reports whether set cs was filed by the request's caller:
// the same pod agent, or the same host dispatch.
func authoredByCaller(ctx context.Context, cs plugins.ContentSet) bool {
	if h, ok := hostAuthorFrom(ctx); ok {
		return cs.AuthorDispatchID != nil && *cs.AuthorDispatchID == h.DispatchID
	}
	a, ok := agentFromContext(ctx)
	return ok && cs.AuthorAgentID != nil && *cs.AuthorAgentID == a.ID
}

// handleAgentContentSetCreate is POST /agent/content-sets/{plugin}: a content
// set filed by the caller under its hand-off chain, approved by its owner's
// policy when every term holds, or PENDING for the owner.
func (s *Server) handleAgentContentSetCreate(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.contentStore()
	if !ok {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins are not configured on this server"})
		return
	}
	author, why := s.contentAuthorOf(r.Context(), ps)
	if why != "" {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": why})
		return
	}
	n, ok := s.decodeContentSetIn(w, r)
	if !ok {
		return
	}
	n.Author = &author
	cs, ok := s.createContentSet(w, r, ps, n)
	if !ok {
		return
	}
	approved := cs.Status == plugins.ContentSetApproved
	if approved {
		s.notifyContentAutoApproved(r.Context(), cs)
		s.notifyContentReview(r.Context(), cs.ID)
		s.logger.Printf("plugins: content set %d approved by %s (agent %d, dispatch %d, officer %s)", cs.ID, plugins.ContentPolicyVia(*cs.PolicyID),
			author.AgentID, author.DispatchID, author.Officer)
	}
	out := map[string]any{"set": viewContentSet(cs, time.Now()), "auto_approved": approved}
	if !approved {
		out["pending_because"] = cs.PolicyRefusal
	}
	s.writeJSON(w, http.StatusCreated, out)
}

// handleAgentContentEntryMedia is POST /agent/content-entries/{id}/media: the
// authoring caller binds an entry's media — only an entry of a set IT filed,
// and only one that named its media's hashes, so the bytes are exactly those
// the set's binding covers (BindContentMedia refuses any other). Anything
// else is the same 404.
func (s *Server) handleAgentContentEntryMedia(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.contentStore()
	if !ok {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins are not configured on this server"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such content entry of a set this agent filed"})
		return
	}
	e, cs, err := ps.ContentEntry(r.Context(), id)
	switch {
	case err != nil && !errors.Is(err, plugins.ErrNotFound):
		s.logger.Printf("plugins: content entry %d (agent door): %v", id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the entry could not be read"})
		return
	case err != nil, !authoredByCaller(r.Context(), cs):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such content entry of a set this agent filed"})
		return
	case !e.MediaPinned:
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": "entry " + e.Key + " has media later: only your owner binds its media"})
		return
	}
	s.bindContentMedia(w, r)
}

// notifyContentAutoApproved pushes the owner ONE decision-free FYI for set
// cs, which a policy just approved: what was approved, by which policy, for
// which officer — and where its stop switches are (the officer's Content tab:
// Suspend, and each entry's Veto). No button: there is nothing to decide.
func (s *Server) notifyContentAutoApproved(_ context.Context, cs plugins.ContentSet) {
	if cs.PolicyID == nil {
		return
	}
	n := strconv.Itoa(len(cs.Entries))
	title := textplain.Title(cs.Title)
	author := ""
	if cs.AuthorOfficer != nil {
		author = ui.OfficerPlainName("", *cs.AuthorOfficer)
	}
	sc := officerScope{Owner: cs.OwnerID}
	link := officerHref(sc, cs.Officer, "") + joinQuery(sc, officerTabParam+"="+officerTabContent)
	it := attentionItem{Key: "content-auto-" + strconv.FormatInt(cs.ID, 10), Kind: attentionKindPlugin, Source: cs.Officer,
		Text:   "Approved by your policy: " + title,
		Detail: n + " scheduled posts from " + author + ", approved by " + plugins.ContentPolicyVia(*cs.PolicyID) + ". Each waits out its veto window.",
		Since:  time.Now(), Link: link,
		pushText: title + ": " + n + " posts from " + author + " approved by your content policy. Veto a post or suspend the set before they go out."}
	note := attentionNotification(it, false)
	note.Tag = attentionTag(it.Key)
	note.Data = map[string]string{"url": link}
	// An FYI: never a button.
	note.pushKind, note.inlineAsk = push.KindConfirm, nil
	s.goNotify(cs.OwnerID, push.EventAttention, note, nil)
}

// --- the owner's API -----------------------------------------------------------------

// contentPolicyIn is a policy as the owner's API takes it.
type contentPolicyIn struct {
	PostingOfficer   string    `json:"posting_officer"`
	AuthorOfficer    string    `json:"author_officer"`
	MaxEntriesPerSet int       `json:"max_entries_per_set"`
	MaxSetsPerDay    int       `json:"max_sets_per_day"`
	MaxSetsPerWeek   int       `json:"max_sets_per_week"`
	Venues           []string  `json:"venues"`
	MinVetoHours     int       `json:"min_veto_hours"`
	ExpiresAt        time.Time `json:"expires_at"`
	// TrustedHost: the ONE host whose hand-off sessions muster launched may
	// file sets this policy approves. AutoStart, AutoStartRepo and
	// MaxStartsPerWeek: that officer's hand-offs to it start with no tap.
	TrustedHost      string `json:"trusted_host"`
	AutoStart        bool   `json:"auto_start"`
	AutoStartRepo    string `json:"auto_start_repo"`
	MaxStartsPerWeek int    `json:"max_starts_per_week"`
}

// contentPolicyView is one policy as the API answers it: with where the
// owner enables it.
type contentPolicyView struct {
	plugins.ContentPolicy
	EnableAt string `json:"enable_at"`
}

func viewContentPolicy(p plugins.ContentPolicy) contentPolicyView {
	return contentPolicyView{ContentPolicy: p, EnableAt: contentPoliciesPagePath + "#content-policy-" + strconv.FormatInt(p.ID, 10)}
}

// handleContentPolicyPut is POST /api/plugins/{plugin}/content-policies: the
// owner's PROPOSED policy (new, or new terms, which stop the old ones). Only
// the owner's own personal token; it approves nothing until the owner
// enables it in their browser.
func (s *Server) handleContentPolicyPut(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.contentStore()
	if !ok {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins are not configured on this server"})
		return
	}
	if msg := personalOwnerRefusal(r.Context()); msg != "" {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": msg})
		return
	}
	var in contentPolicyIn
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxContentPolicyRequestBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the body is {posting_officer, author_officer, max_entries_per_set, max_sets_per_day, " +
			"max_sets_per_week, venues: [..], min_veto_hours, expires_at, trusted_host?, auto_start?, auto_start_repo?, max_starts_per_week?}: " + err.Error()})
		return
	}
	p, err := ps.PutContentPolicy(r.Context(), plugins.NewContentPolicy{Plugin: r.PathValue("plugin"), PostingOfficer: in.PostingOfficer,
		AuthorOfficer: in.AuthorOfficer, MaxEntriesPerSet: in.MaxEntriesPerSet, MaxSetsPerDay: in.MaxSetsPerDay, MaxSetsPerWeek: in.MaxSetsPerWeek,
		Venues: in.Venues, MinVetoHours: in.MinVetoHours, ExpiresAt: in.ExpiresAt, TrustedHost: in.TrustedHost, AutoStart: in.AutoStart,
		AutoStartRepo: in.AutoStartRepo, MaxStartsPerWeek: in.MaxStartsPerWeek})
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no live plugin of yours named " + r.PathValue("plugin")})
		return
	case errors.Is(err, plugins.ErrOfficerUnavailable):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "officers " + in.PostingOfficer + " and " + in.AuthorOfficer + " must both be defined for this plugin's owner"})
		return
	case errors.Is(err, plugins.ErrInvalid):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": ")})
		return
	default:
		s.logger.Printf("plugins: content policy put: %v", err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the content policy could not be stored"})
		return
	}
	s.writeJSON(w, http.StatusOK, viewContentPolicy(p))
}

// handleContentPoliciesList is GET /api/content-policies: the owner's
// policies.
func (s *Server) handleContentPoliciesList(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.contentStore()
	if !ok {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "plugins are not configured on this server"})
		return
	}
	list, err := ps.ContentPolicies(r.Context())
	if err != nil {
		s.logger.Printf("plugins: content policies list: %v", err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the content policies could not be read"})
		return
	}
	out := []contentPolicyView{}
	for _, p := range list {
		out = append(out, viewContentPolicy(p))
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"policies": out})
}

// handleContentPolicyDisableAPI is POST /api/content-policies/{id}/disable:
// the owner's stop switch from a token (any of the owner's own; an agent's
// or an officer's is refused, as for every content-set write).
func (s *Server) handleContentPolicyDisableAPI(w http.ResponseWriter, r *http.Request) {
	if msg := personalOwnerRefusal(r.Context()); msg != "" {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": msg})
		return
	}
	p, code, msg := s.disableContentPolicyAs(r.Context(), r.PathValue("id"))
	if msg != "" {
		s.writeJSON(w, code, map[string]any{"error": msg})
		return
	}
	s.writeJSON(w, http.StatusOK, viewContentPolicy(p))
}

// disableContentPolicyAs is the owner's stop switch on policy id, for both
// doors.
func (s *Server) disableContentPolicyAs(ctx context.Context, idText string) (plugins.ContentPolicy, int, string) {
	ps, ok := s.contentStore()
	id, err := strconv.ParseInt(idText, 10, 64)
	switch {
	case !ok:
		return plugins.ContentPolicy{}, http.StatusServiceUnavailable, "plugins are not configured on this server"
	case err != nil || id <= 0:
		return plugins.ContentPolicy{}, http.StatusNotFound, "No such content policy."
	}
	if msg := officerDeciderRefusal(ctx); msg != "" {
		return plugins.ContentPolicy{}, http.StatusForbidden, msg
	}
	p, err := ps.DisableContentPolicy(ctx, id)
	switch {
	case err == nil:
		return p, 0, ""
	case errors.Is(err, plugins.ErrNotFound):
		return p, http.StatusNotFound, "No such content policy."
	default:
		s.logger.Printf("plugins: content policy %d disable: %v", id, err)
		return p, http.StatusInternalServerError, "The change could not be recorded."
	}
}

// --- the owner's browser ---------------------------------------------------------------

// handleContentPoliciesPage is GET /plugins/content-policies: the owner's
// policies, each with its terms, and Enable (a proposed or disabled one) or
// Disable (an enabled one).
func (s *Server) handleContentPoliciesPage(w http.ResponseWriter, r *http.Request) {
	s.renderContentPoliciesPage(w, r, http.StatusOK, "")
}

func (s *Server) renderContentPoliciesPage(w http.ResponseWriter, r *http.Request, code int, notice string) {
	ps, ok := s.contentStore()
	if !ok {
		http.NotFound(w, r)
		return
	}
	list, err := ps.ContentPolicies(r.Context())
	if err != nil {
		s.logger.Printf("plugins: content policies page: %v", err)
		http.Error(w, "the content policies could not be read right now", http.StatusInternalServerError)
		return
	}
	names := map[int64]string{}
	if all, err := ps.List(r.Context()); err == nil {
		for _, p := range all {
			names[p.ID] = p.Name
		}
	}
	// The confirm dialog: a stale Enable confirms in place (stepUpFormsHTML).
	body := contentPoliciesHTML(list, names, notice, time.Now()) + s.stepUpFormsHTML(r, ContentPolicyStepUpWhy())
	s.writeNavDocument(w, r, code, "Auto-approval policies", ui.NavOfficers, false, body)
}

// contentPoliciesHTML is the policies page's body.
func contentPoliciesHTML(list []plugins.ContentPolicy, names map[int64]string, notice string, now time.Time) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<section class="` + adminCard + `"><h1 class="text-base font-semibold text-fg">Auto-approval policies</h1>` +
		`<p class="text-sm text-fg2">A policy approves an officer's content sets with no tap from you, within its terms. ` +
		`Every post still waits out its veto window, and you can suspend a set or veto a post at any time.</p>`)
	if notice != "" {
		b.WriteString(`<p class="text-sm font-semibold text-fg" role="alert" data-content-policy-notice>` + esc(notice) + `</p>`)
	}
	if len(list) == 0 {
		b.WriteString(`<p class="text-sm text-fg2" data-content-policies-empty>No policies yet. Propose one with <code>muster content-set policy put</code>.</p>`)
	}
	for _, p := range list {
		id := strconv.FormatInt(p.ID, 10)
		plugin := names[p.PluginID]
		if plugin == "" {
			plugin = "plugin " + strconv.FormatInt(p.PluginID, 10)
		}
		status := p.Status
		if p.Status == plugins.ContentPolicyEnabled && !now.Before(p.ExpiresAt) {
			status = "expired"
		}
		b.WriteString(`<section id="content-policy-` + id + `" class="flex flex-col gap-2 rounded-xl px-4 py-3 ring-1 ring-line" data-content-policy="` + id +
			`" data-content-policy-status="` + esc(p.Status) + `"><h2 class="text-sm font-semibold text-fg">` +
			esc(ui.OfficerPlainName("", p.AuthorOfficer)) + ` → ` + esc(ui.OfficerPlainName("", p.PostingOfficer)) + ` on ` + esc(plugin) +
			` <span class="` + ui.AsksPillClass + `">` + esc(status) + `</span></h2><ul class="text-sm text-fg2">` +
			`<li>Sets from ` + esc(p.AuthorOfficer) + ` for ` + esc(p.PostingOfficer) + ` to post</li>` +
			`<li>At most ` + strconv.Itoa(p.MaxEntriesPerSet) + ` posts per set; ` + strconv.Itoa(p.MaxSetsPerDay) + ` sets a day, ` +
			strconv.Itoa(p.MaxSetsPerWeek) + ` a week</li>` +
			`<li>Venues: ` + esc(strings.Join(p.Venues, ", ")) + `</li>` +
			`<li>Every post waits at least ` + strconv.Itoa(p.MinVetoHours) + ` hours after its media are bound, for your veto</li>` +
			`<li>Expires ` + esc(p.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC")) + `</li>`)
		if p.TrustedHost != nil {
			// 🔴 THE RISK, IN PLAIN WORDS, BEFORE THE ENABLE (the owner's decision).
			b.WriteString(`<li data-content-policy-trusted-host="` + esc(*p.TrustedHost) + `"><strong>Trusts ` + esc(*p.TrustedHost) + `:</strong> ` +
				esc(TrustedHostRisk(*p.TrustedHost)) + `</li>`)
		}
		if p.AutoStart && p.AutoStartRepo != nil {
			b.WriteString(`<li data-content-policy-auto-start><strong>Starts without asking:</strong> ` + esc(AutoStartWords(p)) + `</li>`)
		}
		b.WriteString(`</ul><div class="flex flex-wrap gap-2">`)
		if p.Status != plugins.ContentPolicyEnabled && now.Before(p.ExpiresAt) {
			b.WriteString(`<form method="POST" action="` + contentPoliciesPagePath + `/` + id + `/enable" data-step-up-form>` +
				`<input type="hidden" name="policy_sha256" value="` + esc(p.PolicySHA256) + `">` +
				`<button type="submit" class="` + adminButton + `" data-content-policy-enable>Enable</button></form>`)
		}
		if p.Status != plugins.ContentPolicyDisabled {
			b.WriteString(`<form method="POST" action="` + contentPoliciesPagePath + `/` + id + `/disable">` +
				`<button type="submit" class="` + adminQuiet + `" data-content-policy-disable>Disable</button></form>`)
		}
		b.WriteString(`</div></section>`)
	}
	b.WriteString(`</section>`)
	return `<div class="flex min-w-0 flex-col gap-4">` + b.String() + `</div>`
}

// handleContentPolicyEnable is POST /plugins/content-policies/{id}/enable
// {policy_sha256}: the owner's confirmation, under the step-up rule (a
// standing approval, as a content set's), of exactly the terms shown.
func (s *Server) handleContentPolicyEnable(w http.ResponseWriter, r *http.Request) {
	if !stepup.Admit(r.Context(), s.stepUpNow()) {
		if isDocumentNavigation(r) {
			w.Header().Set("X-Muster-Step-Up", "required")
			s.renderContentPoliciesPage(w, r, http.StatusForbidden, ContentPolicyNeedsStepUp)
			return
		}
		refuseStale(w)
		return
	}
	_ = r.ParseForm()
	ps, ok := s.contentStore()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if !ok || err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	// 🔴 AN OFFICER NEVER ENABLES ONE, NOR DOES THE CHIEF.
	if msg := officerDeciderRefusal(r.Context()); msg != "" {
		s.renderContentPoliciesPage(w, r, http.StatusForbidden, msg)
		return
	}
	if p := authz.MustFrom(r.Context()); p.Team {
		s.renderContentPoliciesPage(w, r, http.StatusForbidden, DraftTeamSelfDecide)
		return
	}
	_, err = ps.EnableContentPolicy(r.Context(), id, r.PostForm.Get("policy_sha256"), plugins.DraftViaBrowser)
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, plugins.ErrContentPolicyChanged):
		s.renderContentPoliciesPage(w, r, http.StatusConflict, "That policy changed since you looked at it: look at it again and enable it again.")
		return
	case errors.Is(err, plugins.ErrInvalid):
		s.renderContentPoliciesPage(w, r, http.StatusBadRequest, strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
		return
	default:
		s.logger.Printf("plugins: content policy %d enable: %v", id, err)
		s.renderContentPoliciesPage(w, r, http.StatusInternalServerError, "The change could not be recorded.")
		return
	}
	http.Redirect(w, r, contentPoliciesPagePath+"#content-policy-"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// handleContentPolicyDisable is POST /plugins/content-policies/{id}/disable.
// No step-up: it only STOPS approvals, as a set's Suspend.
func (s *Server) handleContentPolicyDisable(w http.ResponseWriter, r *http.Request) {
	if _, code, msg := s.disableContentPolicyAs(r.Context(), r.PathValue("id")); msg != "" {
		if code == http.StatusNotFound {
			http.NotFound(w, r)
			return
		}
		s.renderContentPoliciesPage(w, r, code, msg)
		return
	}
	http.Redirect(w, r, contentPoliciesPagePath+"#content-policy-"+r.PathValue("id"), http.StatusSeeOther)
}

// registerContentPolicyRoutes registers the policies' routes (plugins.go's
// registerPluginRoutes calls it).
func (s *Server) registerContentPolicyRoutes(mux Mux) {
	// the owner's API and CLI: propose, read, stop
	mux.HandleFunc("POST "+contentPoliciesAPIPath, s.requirePluginsOn(s.requireArmedHookToken(s.handleContentPolicyPut)))
	mux.HandleFunc("GET "+contentPoliciesListAPIPath, s.requirePluginsOn(s.requireHookToken(s.handleContentPoliciesList)))
	mux.HandleFunc("POST "+contentPolicyDisableAPIPath, s.requirePluginsOn(s.requireArmedHookToken(s.handleContentPolicyDisableAPI)))
	// the owner's browser: read, enable (step-up, in the handler), disable
	mux.HandleFunc("GET "+contentPoliciesPagePath, s.requirePluginsOn(s.requireSession(s.handleContentPoliciesPage)))
	mux.HandleFunc("POST "+contentPoliciesPagePath+"/{id}/enable", s.requirePluginsOn(s.requireOperatorWrite(s.handleContentPolicyEnable)))
	mux.HandleFunc("POST "+contentPoliciesPagePath+"/{id}/disable", s.requirePluginsOn(s.requireOperatorWrite(s.handleContentPolicyDisable)))
	// the agent door: a set under the calling agent's hand-off chain, and its pinned media
	mux.HandleFunc("POST "+agentContentSetsPath, s.requirePluginsOn(s.requireContentAuthor(s.handleAgentContentSetCreate)))
	mux.HandleFunc("POST "+agentContentEntryMediaPath, s.requirePluginsOn(s.requireContentAuthor(s.handleAgentContentEntryMedia)))
}
