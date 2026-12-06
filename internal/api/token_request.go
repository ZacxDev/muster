package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// A NARROW KEY, REQUESTED BY A MACHINE AND APPROVED ON THE OWNER'S PHONE
// (docs/auth.md "A narrow key approved on your phone"; `muster token request`).
//
// A personal API token is otherwise minted only in a signed-in browser
// (/account/tokens). A session on one of the owner's machines that needs to
// deliver a task's files (the task-delivery scope) would then need the owner
// to open a browser. Instead the machine REQUESTS one:
//
//	POST /mirror/token-requests                 file a request (the host's mirror token)
//	POST /mirror/token-requests/{id}/collect    poll it; once approved, collect the key ONCE
//
// 🔴 A REQUEST IS NOT A GRANT. Filing one mints nothing: it files a step-up
// CONFIRMATION CARD (host_stepup.go's mechanism, its in-memory pending
// decision and its two doors — the paired phone's signed action, or a passkey
// ceremony made for that card in muster), and a key exists only after the
// owner answers Confirm there. An ordinary browser answer, an MCP answer and
// any machine credential decide nothing.
//
// 🔴 WHO MAY REQUEST: A MIRROR HOST TOKEN (mmt_) OF A PERSON, AND NOTHING ELSE.
// It names an owner (the key is theirs) and a machine (the card says which),
// and it is per machine and revocable. Refused:
//   - the shared hook secret and the service secret: they act as the machine
//     user for every holder and name no person or machine (the token API
//     refuses them for the same reason: minting a credential is a person's
//     act);
//   - a personal token (mst_), of any scope: a token cannot mint a token
//     (api_tokens.go), and a narrow key must not be able to ask for another;
//   - a team host's token: a team has no phone to confirm on;
//   - every other credential (an agent's, a plugin's, a runner's, a device's):
//     the route's door (requireMirrorHostToken) opens for none of them.
//
// 🔴 ONLY A NARROW SCOPE: apitokens.PhoneApprovable is the one allowlist
// (today task-delivery alone), checked when the request is filed and again by
// the mint; a full-access key is never minted this way, and the database's
// api_tokens_approved_scope CHECK (0218) is the wall behind both.
//
// 🔴 THE KEY IS MINTED WHEN IT IS COLLECTED, AND ONLY ONCE. A Confirm marks the
// request approved; the token is generated, stored (its sha256 only) and
// handed back in ONE collect by the requester, which must present the SAME
// mirror token that filed the request AND the requester secret returned when
// it was filed (only its sha256 is kept). A collect claims the request under
// the lock before it mints, so two racing collects mint one key; every later
// collect answers "collected" and holds nothing. So the plaintext key is never
// stored anywhere, not even in memory between the Confirm and the collect.
// A collect must come within tokenCollectTTL of the Confirm, and the card
// within tokenRequestTTL of the request; after either, the request is gone.
//
// ⚠ IN MEMORY, as hostDecisions is: muster runs one replica, and a restart
// LOSES every open request (its card is then refused as lost and withdrawn;
// the requester's collect answers 404 and it asks again). A restart can never
// mint one.
//
// Rate limits, per owner: at most tokenRequestMaxOpen requests open (pending,
// or approved and not yet collected) and tokenRequestPerHour filed in any
// hour — a machine cannot flood the owner's phone with cards.
//
// Audit rows (audit_log, as the owner): api_token_request.filed;
// stepup.decided (the card's answer and its door) with
// api_token_request.approved or api_token_request.refused; and, in the mint's
// own transaction, api_token.create (approved_for, request) and
// api_token_request.collected.
// ---------------------------------------------------------------------------

// tokenRequestsPath is the request route's prefix (a mirror host's own door).
const tokenRequestsPath = "/mirror/token-requests"

// TokenRequestsPath and TokenRequestSessionHeader are the request route and
// the header that names the calling session, as `muster token request` sends
// them (cmd/muster's server pins hold the CLI's copies to these).
const (
	TokenRequestsPath         = tokenRequestsPath
	TokenRequestSessionHeader = mirrorSessionHeader
)

const (
	// tokenRequestTTL is how long a request's card waits for the owner.
	tokenRequestTTL = 10 * time.Minute
	// tokenCollectTTL is how long an approved request waits to be collected.
	tokenCollectTTL = 10 * time.Minute
	// tokenRequestMaxOpen is how many requests an owner may have open at once.
	tokenRequestMaxOpen = 3
	// tokenRequestPerHour is how many requests an owner may file in an hour.
	tokenRequestPerHour = 6
	// tokenRequestCardTool is the card's tool name: muster's own decision,
	// never a mirror door tool (hostStepUpTools does not list it, so a
	// decision wakes no session).
	tokenRequestCardTool = "api_token_request"
	// tokenRequestBodyLimit bounds a request's JSON body.
	tokenRequestBodyLimit = 4 << 10
)

// The request's states, as the collect route answers them.
const (
	tokenReqPending    = "pending"
	tokenReqApproved   = "approved"
	tokenReqCollecting = "collecting"
	tokenReqCollected  = "collected"
	tokenReqRefused    = "refused"
	tokenReqExpired    = "expired"
	tokenReqClosed     = "closed"
)

// The route's refusals.
const (
	TokenRequestNotFound   = "no such key request for this machine (it expired, muster restarted, or the secret is wrong)"
	TokenRequestScopeOnly  = "only a task-delivery key can be requested and approved on your phone; mint any other key in the browser at " + accountTokensPath
	TokenRequestTeamHost   = "a team host cannot request a key: a team has no phone to approve it on"
	TokenRequestNoApprover = "no phone with a confirmation key is paired to this account, and this server has no passkeys: pair the muster app first (Account, Devices)"
	TokenRequestTooMany    = "too many key requests: answer or let the open ones expire first (at most 3 open, 6 an hour)"
)

// tokenRequest is one machine's request for a key.
type tokenRequest struct {
	id         int64
	owner      int64
	mirrorTok  int64 // the mirror token row that filed it: the only one that collects it
	host       string
	session    string // the calling session's label, when the host lists it; else ""
	name       string
	scope      string
	secretHash [sha256.Size]byte
	card       int64
	filed      time.Time
	approvedAt time.Time
	state      string
}

// expired reports whether r is past its window at now: a pending card's, or
// an approved key's collect window.
func (r *tokenRequest) expired(now time.Time) bool {
	switch r.state {
	case tokenReqPending:
		return now.Sub(r.filed) > tokenRequestTTL
	case tokenReqApproved:
		return now.Sub(r.approvedAt) > tokenCollectTTL
	}
	return false
}

// open reports whether r counts toward its owner's open limit.
func (r *tokenRequest) open(now time.Time) bool {
	return (r.state == tokenReqPending || r.state == tokenReqApproved || r.state == tokenReqCollecting) && !r.expired(now)
}

// tokenRequests is every open request, by id, and when each owner filed theirs.
type tokenRequests struct {
	mu    sync.Mutex
	now   func() time.Time
	next  int64
	byID  map[int64]*tokenRequest
	filed map[int64][]time.Time
}

func (q *tokenRequests) clock() time.Time {
	if q.now != nil {
		return q.now()
	}
	return time.Now()
}

// prune drops every request past any use, and filing times past the hour.
// Called with q.mu held.
func (q *tokenRequests) prune(now time.Time) {
	for id, r := range q.byID {
		if now.Sub(r.filed) > tokenRequestTTL+tokenCollectTTL+time.Minute {
			delete(q.byID, id)
		}
	}
	for owner, ts := range q.filed {
		kept := ts[:0]
		for _, t := range ts {
			if now.Sub(t) < time.Hour {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(q.filed, owner)
		} else {
			q.filed[owner] = kept
		}
	}
}

// reserve adds r (its id assigned here) when owner is under both limits, and
// reports false when not. 🔴 ATOMIC: the count and the add are one critical
// section, so racing requests cannot pass the limit together.
func (q *tokenRequests) reserve(r *tokenRequest) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.clock()
	q.prune(now)
	if len(q.filed[r.owner]) >= tokenRequestPerHour {
		return false
	}
	open := 0
	for _, o := range q.byID {
		if o.owner == r.owner && o.open(now) {
			open++
		}
	}
	if open >= tokenRequestMaxOpen {
		return false
	}
	if q.byID == nil {
		q.byID = map[int64]*tokenRequest{}
		q.filed = map[int64][]time.Time{}
	}
	q.next++
	r.id, r.filed, r.state = q.next, now, tokenReqPending
	q.byID[r.id] = r
	q.filed[r.owner] = append(q.filed[r.owner], now)
	return true
}

// drop removes request id (a card that could not be filed); its filing still
// counts toward the hour.
func (q *tokenRequests) drop(id int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.byID, id)
}

func (q *tokenRequests) setCard(id, card int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r, ok := q.byID[id]; ok {
		r.card = card
	}
}

// decide moves request id from pending to approved or refused, and reports
// whether it did: a request that is gone, expired or already decided is not
// moved.
func (q *tokenRequests) decide(id int64, approve bool) (tokenRequest, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	r, ok := q.byID[id]
	now := q.clock()
	if !ok || r.state != tokenReqPending || r.expired(now) {
		return tokenRequest{}, false
	}
	if approve {
		r.state, r.approvedAt = tokenReqApproved, now
	} else {
		r.state = tokenReqRefused
	}
	return *r, true
}

// lookup finds request id for the mirror token mirrorTok presenting secret:
// a copy, and false for a request that does not exist, another token's, or a
// wrong secret — ONE answer for all three.
func (q *tokenRequests) lookup(id, mirrorTok int64, secret string) (tokenRequest, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	r, ok := q.byID[id]
	if !ok || r.mirrorTok != mirrorTok {
		return tokenRequest{}, false
	}
	sum := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(sum[:], r.secretHash[:]) != 1 {
		return tokenRequest{}, false
	}
	return *r, true
}

// claim moves request id from approved to collecting — 🔴 THE ONE-TIME
// COLLECT: only one caller gets true — or answers the state it is in.
func (q *tokenRequests) claim(id int64) (tokenRequest, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	r, ok := q.byID[id]
	if !ok {
		return tokenRequest{}, tokenReqExpired
	}
	if r.expired(q.clock()) {
		return *r, tokenReqExpired
	}
	if r.state != tokenReqApproved {
		return *r, r.state
	}
	r.state = tokenReqCollecting
	return *r, tokenReqCollecting
}

// settle ends a claim: collected (the key went out), or back to approved (the
// mint failed and nothing went out), or refused (the mint was refused for
// good: the owner is disabled or signed out everywhere since).
func (q *tokenRequests) settle(id int64, state string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r, ok := q.byID[id]; ok && r.state == tokenReqCollecting {
		r.state = state
	}
}

// close marks a pending request whose card is no longer open (dismissed,
// withdrawn, lost to a restart): nothing can approve it now.
func (q *tokenRequests) close(id int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r, ok := q.byID[id]; ok && r.state == tokenReqPending {
		r.state = tokenReqClosed
		return true
	}
	return false
}

func (s *Server) registerTokenRequestRoutes(mux Mux) {
	mux.HandleFunc("POST "+tokenRequestsPath, s.requireMirrorHostToken(s.handleTokenRequestCreate))
	mux.HandleFunc("POST "+tokenRequestsPath+"/{id}/collect", s.requireMirrorHostToken(s.handleTokenRequestCollect))
}

// tokenRequestAudit writes one audit row about request id as ctx's principal.
func (s *Server) tokenRequestAudit(ctx context.Context, action string, id int64, detail map[string]any) {
	a, ok := s.ext.Users.(stepUpAuditStore)
	if !ok {
		return
	}
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return
	}
	if err := a.Audit(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, action, apitokens.RequestObject(id), detail); err != nil {
		s.logger.Printf("token-request: audit %s for request %d: %v", action, id, err)
	}
}

// newRequestSecret is the requester's secret: 32 random bytes, base64url.
func newRequestSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// handleTokenRequestCreate is POST /mirror/token-requests {scope, name}: a
// machine asks for a key. It answers 201 {id, secret, status, expires_at,
// card} and the owner's card is on its way; nothing is minted.
func (s *Server) handleTokenRequestCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, _ := ctx.Value(mirrorHostCtxKey{}).(mirror.Token)
	p := authz.MustFrom(ctx)
	if t.Team || p.Team {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": TokenRequestTeamHost})
		return
	}
	if _, ok := s.ext.APITokens.(apitokens.ApprovedMinter); !ok || s.ext.Attention == nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "this server cannot mint keys on request (no database or no attention store)"})
		return
	}
	var in struct {
		Scope string `json:"scope"`
		Name  string `json:"name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, tokenRequestBodyLimit)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": `the body is {"scope": "task-delivery", "name": "…"}`})
		return
	}
	// 🔴 THE SCOPE ALLOWLIST, BEFORE ANY CARD: a full-access key (or any
	// scope PhoneApprovable does not name) is refused here, and asks nothing
	// of the owner.
	if !apitokens.PhoneApprovable(strings.TrimSpace(in.Scope)) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": TokenRequestScopeOnly})
		return
	}
	scope := strings.TrimSpace(in.Scope)
	name, err := apitokens.CleanName(in.Name)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if name == "" {
		name = "Task delivery on " + t.Host
	}
	// Someone must be able to answer the card: a phone with a step-up key, or
	// a passkey in muster.
	phone, err := s.stepUpPhonePaired(ctx)
	if err != nil {
		s.logger.Printf("token-request: read user %d's devices: %v", p.UserID, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not check how you would approve this; try again"})
		return
	}
	if !phone && !s.passkeysServed(ctx) {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": TokenRequestNoApprover})
		return
	}
	// The calling session, when it names one this host lists running now: a
	// label for the card. The session is the machine's claim, so it is shown
	// as such and never trusted for anything.
	session := ""
	if sid := strings.TrimSpace(r.Header.Get(mirrorSessionHeader)); mirror.ValidClaudeSession(sid) {
		if e, ok := s.mirrorSessionOf(ctx, t.Host, sid); ok {
			session = s.tokenRequestSessionName(ctx, p.UserID, e)
		}
	}
	secret, err := newRequestSecret()
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not make the request"})
		return
	}
	req := &tokenRequest{owner: p.UserID, mirrorTok: t.ID, host: t.Host, session: session, name: name, scope: scope,
		secretHash: sha256.Sum256([]byte(secret))}
	if !s.tokenRequests.reserve(req) {
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": TokenRequestTooMany})
		return
	}
	ask, err := s.ext.Attention.Create(s.attentionPrincipal(ctx, p.UserID), attention.New{
		Asker:   attention.Asker{System: true, Label: hostDecisionLabel},
		StepUp:  tokenRequestCard(req, clientIP(r)),
		Options: []string{hostDecisionConfirm, hostDecisionRefuse},
		Timeout: tokenRequestTTL,
	})
	if err != nil {
		s.tokenRequests.drop(req.id)
		s.logger.Printf("token-request: file user %d's card for host %s: %v", p.UserID, t.Host, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the confirmation could not be sent to your phone; try again"})
		return
	}
	s.tokenRequests.setCard(req.id, ask.ID)
	id := req.id
	s.hostDecisions.put(ask.ID, hostDecision{owner: p.UserID, host: t.Host, tool: tokenRequestCardTool, question: ask.Question,
		confirm: func(ctx context.Context) string {
			got, ok := s.tokenRequests.decide(id, true)
			if !ok {
				return toolErr("this key request expired or is gone, so nothing was approved; the machine must ask again")
			}
			s.tokenRequestAudit(ctx, "api_token_request.approved", id, map[string]any{"host": got.host, "scope": got.scope, "card": got.card})
			return toolJSON(map[string]any{"approved": id})
		},
		refuse: func(ctx context.Context) {
			if got, ok := s.tokenRequests.decide(id, false); ok {
				s.tokenRequestAudit(ctx, "api_token_request.refused", id, map[string]any{"host": got.host, "scope": got.scope, "card": got.card})
			}
		}})
	s.askFiled(ask)
	s.tokenRequestAudit(ctx, "api_token_request.filed", id, map[string]any{"host": t.Host, "session": session, "scope": scope,
		"name": name, "card": ask.ID})
	s.logger.Printf("token-request: host %s asked user %d for a %s key; card %d waits for the owner", t.Host, p.UserID, scope, ask.ID)
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, map[string]any{"id": id, "secret": secret, "status": tokenReqPending,
		"card": ask.ID, "expires_at": req.filed.Add(tokenRequestTTL).UTC()})
}

// tokenRequestSessionName is how a key request's card — a notification —
// names the calling session e: its HUMAN name through notifyName, the one
// place the owner's "Show tmux sessions" adds the window's address; a session
// with no human name is called by its code title (the card names the
// machine already).
func (s *Server) tokenRequestSessionName(ctx context.Context, owner int64, e mirror.SessionView) string {
	if n := s.mirrorName(ctx, e); n.Human() {
		return notifyName(n.Text, e.Place(), s.notifyTmuxOn(ctx, owner))
	}
	return e.CodeTitle()
}

// tokenRequestCard is request r's confirmation card.
func tokenRequestCard(r *tokenRequest, ip string) *attention.StepUpCard {
	who := r.host
	if r.session != "" {
		who = r.host + " (" + r.session + ")"
	}
	details := "Requested with the muster token of machine " + r.host + " from " + firstNonBlank(ip, "an unknown address") + "."
	if r.session != "" {
		details += " The machine says the session " + r.session + " asked; that is its claim."
	}
	details += " Confirming lets that machine collect one key, once, within " + strconv.Itoa(int(tokenCollectTTL/time.Minute)) +
		" minutes; refusing mints nothing. Only this key's SHA-256 is kept."
	return &attention.StepUpCard{
		Tool:  tokenRequestCardTool,
		Title: "Allow a task delivery key?",
		Why:   who + " asks for a key that can only add files, comments and status to your tasks. Allow?",
		Asker: who,
		Preview: "Key name: " + r.name + "\nIt can add files and comments to your own tasks and set their status, and nothing else. " +
			"Revoke it any time under Account, Access keys.",
		Details: details,
	}
}

// handleTokenRequestCollect is POST /mirror/token-requests/{id}/collect
// {secret}: the requester polls its request, and once it is approved,
// collects the key — minted now, returned in this answer and never again.
//
//	200 {status: "collected", token, token_id, scope, name}   the key, once
//	202 {status: "pending", expires_at}                       not yet answered
//	410 {status: "refused" | "expired" | "closed" | "collected"}  nothing to collect
//	404                                                       no such request for this token and secret
func (s *Server) handleTokenRequestCollect(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, _ := ctx.Value(mirrorHostCtxKey{}).(mirror.Token)
	w.Header().Set("Cache-Control", "no-store")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Secret string `json:"secret"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, tokenRequestBodyLimit)
	if err != nil || id <= 0 || json.NewDecoder(r.Body).Decode(&in) != nil || in.Secret == "" {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": TokenRequestNotFound})
		return
	}
	req, ok := s.tokenRequests.lookup(id, t.ID, in.Secret)
	if !ok {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": TokenRequestNotFound})
		return
	}
	now := s.tokenRequests.clock()
	if req.state == tokenReqPending && !req.expired(now) {
		// A card dismissed, withdrawn or lost to a restart can approve
		// nothing: say so rather than make the requester wait out the window.
		closed := s.tokenRequestCardClosed(ctx, req)
		if closed && s.tokenRequests.close(id) {
			s.writeJSON(w, http.StatusGone, map[string]any{"status": tokenReqClosed, "error": tokenRequestGoneWhy(tokenReqClosed)})
			return
		}
		if !closed {
			s.writeJSON(w, http.StatusAccepted, map[string]any{"status": tokenReqPending, "expires_at": req.filed.Add(tokenRequestTTL).UTC()})
			return
		}
		// Decided between the read and the close: answer what it is now.
	}
	got, state := s.tokenRequests.claim(id)
	if state != tokenReqCollecting {
		if state == tokenReqPending {
			// Expired while pending (claim reports it as expired; this is the
			// pending-and-not-expired race with the check above).
			state = tokenReqExpired
		}
		s.writeJSON(w, http.StatusGone, map[string]any{"status": state, "error": tokenRequestGoneWhy(state)})
		return
	}
	minter := s.ext.APITokens.(apitokens.ApprovedMinter)
	tok, rec, err := minter.CreateApproved(ctx, apitokens.ApprovedMint{Name: got.name, Scope: got.scope, For: got.host,
		Request: got.id, ApprovedAt: got.approvedAt})
	switch {
	case errors.Is(err, apitokens.ErrUserDisabled), errors.Is(err, apitokens.ErrSessionEnded), errors.Is(err, apitokens.ErrNotPhoneApprovable):
		s.tokenRequests.settle(id, tokenReqRefused)
		s.logger.Printf("token-request: request %d of host %s not minted: %v", id, got.host, err)
		s.writeJSON(w, http.StatusGone, map[string]any{"status": tokenReqRefused,
			"error": "the key was not minted: the account was signed out everywhere or disabled after the approval"})
		return
	case err != nil:
		// Nothing went out: the request is approved again, for the next collect.
		s.tokenRequests.settle(id, tokenReqApproved)
		s.logger.Printf("token-request: mint request %d of host %s: %v", id, got.host, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the key could not be minted; collect again"})
		return
	}
	s.tokenRequests.settle(id, tokenReqCollected)
	s.logger.Printf("token-request: host %s collected key %d (request %d, %s)", got.host, rec.ID, id, rec.Scope)
	s.writeJSON(w, http.StatusOK, map[string]any{"status": tokenReqCollected, "token": tok, "token_id": rec.ID,
		"scope": rec.Scope, "name": rec.Name})
}

// tokenRequestGoneWhy is the sentence for a request with nothing to collect.
func tokenRequestGoneWhy(state string) string {
	switch state {
	case tokenReqRefused:
		return "the request was refused, so no key was minted"
	case tokenReqCollected:
		return "this key was already collected; it is handed out once"
	case tokenReqClosed:
		return "the card was dismissed or withdrawn, so nothing was approved"
	case tokenReqCollecting:
		return "this key is being collected by another call; it is handed out once"
	}
	return "the request expired; ask again"
}

// tokenRequestCardClosed reports whether r's card is no longer open, or its
// pending decision is gone (a restart): nothing can approve r then. A read
// that fails says nothing, and answers false.
func (s *Server) tokenRequestCardClosed(ctx context.Context, r tokenRequest) bool {
	if r.card == 0 || s.ext.Attention == nil {
		return false
	}
	a, err := s.ext.Attention.Get(s.attentionPrincipal(ctx, r.owner), r.card)
	if errors.Is(err, attention.ErrNotFound) {
		return true
	}
	if err != nil {
		return false
	}
	if a.Status != attention.Open {
		// A card ANSWERED Confirm or Refuse is being (or was) decided: its
		// decision moves the request. Only a card closed some other way
		// (dismissed, withdrawn, expired) closes it.
		return !stepUpCardDecided(a)
	}
	_, pending := s.hostDecisions.peek(r.card)
	return !pending && !s.hostDecisions.isDeciding(r.card)
}
