package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/prroute"
)

// ---------------------------------------------------------------------------
// PULL-REQUEST → SESSION ROUTING (migration 0055):
// docs/plugins.md#a-pull-request-review-mail.
//
//	the host's PostToolUse hook (outside muster)
//	   on a successful `gh pr create` or `git push` ──▶ POST /api/pr-sessions
//	   {repo, pr, head_ref, claude_session, kind} with route reply's credential
//	   ──▶ session_prs, last_seen now (handlePRSessionBind)
//	a review mail (routeByPR) from a listed, VERIFIED sender of a trusted-senders plugin ──▶ its
//	   last ```json block (prroute.ParseMail) ──▶ the owner's most recent
//	   author ──▶ routeByMuster (the chief's own route, made by muster) — or,
//	   with no online window for that session, the chief's ordinary delivery
//	   with the session named in its turn (prAuthorHint)
//
// 🔴 THE REPORT IS STORED WHETHER OR NOT A WINDOW SHOWS THE SESSION, unlike a
// thread bind (409). A thread binding routes ONLY to a live window, so binding
// one nobody can see would be useless; an authorship row is ALSO what names
// the author to the chief when its window is gone (prAuthorHint), which is
// exactly the case a window check would have dropped — a pull request opened
// in a session that is not mirrored, or whose window has closed by the time
// the review lands. The host is recorded when a window shows the session.
// ---------------------------------------------------------------------------

// prSessionsPath is the hook's report route.
const prSessionsPath = "/api/pr-sessions"

// PRMail is pull-request → session routing's configuration.
type PRMail struct {
	// Senders is MUSTER_PR_MAIL_SENDERS: whose verified mail, through a plugin
	// with plugins.CapTrustedSenders, is read as a pull-request review. Empty
	// is the feature off.
	Senders plugins.PRMailSenders
}

// routedByPR: a route by pull request (routeByPR).
const routedByPR = plugins.RoutedByPR

// prRouteOn reports whether pull-request routing is on: a sender list, its
// store, and session routing (the route it makes).
func (s *Server) prRouteOn() bool {
	return s.ext.PRMail != nil && len(s.ext.PRMail.Senders) > 0 && s.ext.PRSessions != nil && messageRoutingOn(s.ext)
}

// prMailRef is the pull request message m of plugin p reviews: only with
// routing on, only from a listed sender the plugin VERIFIED, and only when its
// body's last json block names one (prroute.ParseMail).
func (s *Server) prMailRef(p plugins.Plugin, m plugins.Message) (prroute.Ref, bool) {
	if !s.prRouteOn() || !s.ext.PRMail.Senders.Allows(p, m.Sender, m.SenderVerified) {
		return prroute.Ref{}, false
	}
	return prroute.ParseMail(m.Body)
}

// prName is ref as the route and its log name it: "<owner>/<repo>#<n>".
func prName(ref prroute.Ref) string { return ref.Repo + "#" + strconv.FormatInt(ref.PR, 10) }

// routeByPR routes a NEW message m of plugin p — a review of a pull request
// one of the owner's sessions authored — to that session, as routeByThread
// routes a reply (routeByMuster). It reports whether m is taken care of; false
// leaves m to the ordinary delivery to the chief, whose turn then names the
// author when there is one (prAuthorHint).
func (s *Server) routeByPR(ctx context.Context, p plugins.Plugin, m plugins.Message) bool {
	mr, ok := s.prRoute(ctx, p, m)
	if !ok {
		return false
	}
	if s.routeByMuster(ctx, p, m, mr.origin, mr.target, mr.what) {
		s.logger.Printf("prroute: message %d: %s routed to its author %s", m.ID, mr.origin.PR, mr.origin.Session)
		return true
	}
	s.logger.Printf("prroute: message %d: %s's author %s cannot take it now; to the chief, naming it", m.ID, mr.origin.PR, mr.origin.Session)
	return false
}

// prRoute is the route routeByPR makes for m: to the session that most
// recently authored the pull request it reviews, with the host recorded for
// it. false when m is not such a review or no author is recorded.
func (s *Server) prRoute(ctx context.Context, p plugins.Plugin, m plugins.Message) (musterRoute, bool) {
	if s.pluginDeliverer == nil {
		return musterRoute{}, false
	}
	ref, ok := s.prMailRef(p, m)
	if !ok {
		return musterRoute{}, false
	}
	hit, found, err := s.ext.PRSessions.ResolvePRSession(ctx, ref)
	switch {
	case err != nil:
		s.logger.Printf("prroute: message %d: resolve %s: %v; to the chief", m.ID, prName(ref), err)
		return musterRoute{}, false
	case !found:
		s.logger.Printf("prroute: message %d: no session of the owner authored %s; to the chief", m.ID, prName(ref))
		return musterRoute{}, false
	}
	// The round (ref.HeadSHA) goes on the route row: the supersede keys on it
	// (supersedePRRoutes), and it marks the route as a review's (Route.IsPRReview).
	// A no_reply review is routed too, one-way: it is never answered by mail
	// (Route.ReviewTakesNoMail; plugins.PGStore.CreateRouteFrom).
	return musterRoute{origin: plugins.RouteOrigin{Via: plugins.RouteViaPR, Session: hit.ClaudeSession, PR: prName(ref), HeadSHA: ref.HeadSHA}, host: hit.Host,
		target: "the session that authored pull request " + prName(ref), what: "a review of pull request " + prName(ref)}, true
}

// chiefReviewOrigin is the origin of the CHIEF's route of it, and the session
// recorded as writing the pull request, when it is a review whose reviewer
// takes no mail: the route is then the review route muster would have made, so
// the session is told to act on the review. Without it the paste was the
// general one-way heads-up, which says not to change its work because of the
// message, and the chief went on to ask the owner to resume the session.
func (s *Server) chiefReviewOrigin(ctx context.Context, it routedItem) (plugins.RouteOrigin, focus.Subject, bool) {
	if it.isRequest() || it.isTask() || !it.msg.NoReply || !s.prRouteOn() {
		return plugins.RouteOrigin{}, focus.Subject{}, false
	}
	p, err := s.ext.Plugins.Plugin(ctx, it.msg.PluginID)
	if err != nil {
		return plugins.RouteOrigin{}, focus.Subject{}, false
	}
	mr, ok := s.prRoute(ctx, p, it.msg)
	if !ok {
		return plugins.RouteOrigin{}, focus.Subject{}, false
	}
	mr.origin.ByChief = true
	return mr.origin, focus.MirrorSubject(mr.origin.Session), true
}

// prAuthorHint is the author block for message m, delivered to the chief —
// which happens when routeByPR could not route it: the session that authored
// its pull request, with what muster saw it do and whether a window shows it
// now. nil when m is not a review muster reads, or no author is recorded. ctx
// acts as m's owner.
func (s *Server) prAuthorHint(ctx context.Context, m plugins.Message) *plugins.AuthorHint {
	if !s.prRouteOn() {
		return nil
	}
	p, err := s.ext.Plugins.Plugin(ctx, m.PluginID)
	if err != nil {
		return nil
	}
	ref, ok := s.prMailRef(p, m)
	if !ok {
		return nil
	}
	hit, found, err := s.ext.PRSessions.ResolvePRSession(ctx, ref)
	if err != nil || !found {
		return nil
	}
	a := &plugins.AuthorHint{ID: focus.MirrorSubject(hit.ClaudeSession).String(), Host: hit.Host, Kind: string(hit.Kind),
		Repo: hit.Repo, PR: hit.PR, HeadRef: hit.HeadRef, LastSeen: hit.LastSeen}
	e, online := s.mirrorEntryForSession(ctx, hit.ClaudeSession)
	if online {
		a.Online, a.Host, a.Name, a.Where = true, e.Host, e.CodeTitle(), e.Where()
	}
	if s.ext.Focus != nil {
		if f, has, err := s.ext.Focus.Get(ctx, focus.MirrorSubject(hit.ClaudeSession)); err == nil && has && f.Has() {
			a.Name = f.Title
		}
	}
	// The session's stable name wins when it has a HUMAN one
	// (internal/sessionname), as every surface names it; otherwise its focus
	// title, else its window's title, as before the rule.
	if online {
		if n := s.mirrorName(ctx, e); n.Human() {
			a.Name = n.Text
		}
	}
	return a
}

// --- the hook's report ----------------------------------------------------------

// prSessionBadRequest is the 400 body for every refused report.
const prSessionBadRequest = `the body is {"repo": "<owner>/<repo>", "pr": <positive integer> | null, "head_ref": "<branch>" | null, ` +
	`"claude_session": "<claude session id>", "kind": "gh-pr-create" | "git-push"}: a create names its pr (and may name ` +
	`its head_ref), a push names its head_ref and no pr`

// handlePRSessionBind is POST /api/pr-sessions: a session's PostToolUse hook
// reports that it created a pull request or pushed a branch, with route
// reply's credential, acting as the owner. 201: recorded; 200: the same
// authorship again, now the most recent; 400: not a well-formed report; 404
// with pull-request routing off. No response body on success.
func (s *Server) handlePRSessionBind(w http.ResponseWriter, r *http.Request) {
	if !s.prRouteOn() {
		s.writeFeatureDisabled(w, r, features.PRMailRouting)
		return
	}
	var in struct {
		Repo          string  `json:"repo"`
		PR            *int64  `json:"pr"`
		HeadRef       *string `json:"head_ref"`
		ClaudeSession string  `json:"claude_session"`
		Kind          string  `json:"kind"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": prSessionBadRequest})
		return
	}
	sig := prroute.Signal{Kind: prroute.Kind(in.Kind), Repo: in.Repo}
	if in.PR != nil {
		if *in.PR <= 0 {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": prSessionBadRequest})
			return
		}
		sig.PR = *in.PR
	}
	if in.HeadRef != nil {
		if *in.HeadRef == "" {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": prSessionBadRequest})
			return
		}
		sig.HeadRef = *in.HeadRef
	}
	// A Claude session id, exactly as the thread bind takes one — and never a
	// runtime-qualified key ("opencode:<id>"): only a Claude Code hook reports.
	sub, err := focus.ParseSubject(string(focus.KindMirror) + ":" + in.ClaudeSession)
	if err != nil || strings.Contains(sub.Key, ":") || !sig.Valid() {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": prSessionBadRequest})
		return
	}
	host := ""
	if e, ok := s.mirrorEntryForSession(r.Context(), sub.Key); ok {
		host = e.Host
	}
	created, err := s.ext.PRSessions.RecordPRSession(r.Context(), sub.Key, host, sig)
	if err != nil {
		s.logger.Printf("prroute: record %s for %s: %v", sig.Kind, sub.Key, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the report could not be recorded"})
		return
	}
	what := sig.Repo + "#" + strconv.FormatInt(sig.PR, 10)
	if sig.Kind == prroute.KindPush {
		what = sig.Repo + " branch " + sig.HeadRef
	}
	s.logger.Printf("prroute: session %s %s %s (window host %q, new %v)", sub.Key, sig.Kind, what, host, created)
	if created {
		w.WriteHeader(http.StatusCreated)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// --- the read path ---------------------------------------------------------------

// prSessionsQueryBadRequest is the 400 body for every refused lookup.
const prSessionsQueryBadRequest = `the query is ?repo=<owner>/<repo>&pr=<positive integer>`

// prSessionRow is one row GET /api/pr-sessions answers.
type prSessionRow struct {
	ClaudeSession string `json:"claude_session"`
	// Host is the mirror host whose window showed the session when it was
	// reported; null when none did.
	Host      *string   `json:"host"`
	Kind      string    `json:"kind"`
	Repo      string    `json:"repo"`
	PR        int64     `json:"pr"`
	HeadRef   *string   `json:"head_ref"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// handlePRSessionList is GET /api/pr-sessions?repo=<owner>/<repo>&pr=<n>:
// which of the caller's sessions created that pull request, as the hook
// reported it (session_prs, migration 0055) — newest first by first_seen.
// The caller's own rows only: the table is under row-level security, so a
// personal token reads its owner's and the hook token the machine user's.
// 200 {"repo","pr","sessions":[…]} (an empty list when none is recorded); 400
// on a missing or malformed repo or pr; 404 when the server keeps no
// authorship store.
//
// 🔴 THE SAME DOOR AS THE REPORT (requireArmedHookToken, which is
// requireHookToken: fail-closed). A row names a Claude session id — a `claude
// --resume` handle — and the host it ran on.
//
// ⚠ IT IS SERVED ONLY WHERE PULL-REQUEST ROUTING IS CONFIGURED. The handler
// checks only for the store, but internal/cmd/server wires ext.PRSessions only
// with plugins, MUSTER_SESSION_ROUTING and a non-empty MUSTER_PR_MAIL_SENDERS;
// anywhere else this answers the feature_disabled 404, as the report does.
//
// It answers the sessions that CREATED the pull request (create rows, newest
// first_seen, not limited to PRSessionRetention), which can differ from the
// session a review is routed to: ResolvePRSession takes the newest last_seen
// inside the retention and also matches a pushed head branch.
func (s *Server) handlePRSessionList(w http.ResponseWriter, r *http.Request) {
	if s.ext.PRSessions == nil {
		s.writeFeatureDisabled(w, r, features.PRMailRouting)
		return
	}
	q := r.URL.Query()
	repo := strings.TrimSpace(q.Get("repo"))
	pr, err := strconv.ParseInt(strings.TrimSpace(q.Get("pr")), 10, 64)
	if err != nil || pr <= 0 || len(repo) < 3 || len(repo) > 200 || !prroute.RepoPattern.MatchString(repo) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": prSessionsQueryBadRequest})
		return
	}
	repo = strings.ToLower(repo)
	rows, err := s.ext.PRSessions.ListPRSessions(r.Context(), repo, pr)
	if err != nil {
		s.logger.Printf("prroute: list %s#%d: %v", repo, pr, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the sessions could not be read"})
		return
	}
	out := make([]prSessionRow, 0, len(rows))
	for _, p := range rows {
		row := prSessionRow{ClaudeSession: p.ClaudeSession, Kind: string(p.Kind), Repo: p.Repo, PR: p.PR,
			FirstSeen: p.FirstSeen.UTC(), LastSeen: p.LastSeen.UTC()}
		if p.Host != "" {
			h := p.Host
			row.Host = &h
		}
		if p.HeadRef != "" {
			ref := p.HeadRef
			row.HeadRef = &ref
		}
		out = append(out, row)
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"repo": repo, "pr": pr, "sessions": out})
}
