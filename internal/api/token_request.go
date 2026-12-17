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
	"unicode"
	"unicode/utf8"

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
// api_tokens_approved_scope CHECK (0219) is the wall behind both.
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
	// tokenRequestMaxOpen is how many requests one MACHINE (mirror token) may
	// have open at once, and tokenRequestPerHour how many it may file in an
	// hour.
	tokenRequestMaxOpen = 3
	tokenRequestPerHour = 6
	// tokenRequestOwnerMaxOpen and tokenRequestOwnerPerHour are the ceiling
	// across all of an owner's machines.
	tokenRequestOwnerMaxOpen = 6
	tokenRequestOwnerPerHour = 12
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
	TokenRequestScopeOnly  = "only a task-delivery, an owner-asks, an officer-relay or an officer-items-read key can be requested and approved on your phone; mint any other key in the browser at " + accountTokensPath
	TokenRequestTeamHost   = "a team host cannot request a key: a team has no phone to approve it on"
	TokenRequestNoApprover = "no phone with a confirmation key is paired to this account, and this server has no passkeys: pair the muster app first (Account, Devices)"
	TokenRequestTooMany    = "too many key requests: answer or let the open ones expire first (at most 3 open and 6 an hour per machine, 6 open and 12 an hour per account)"
	TokenRequestBadName    = "a key's name is one line of plain text: no line breaks or control or formatting characters"
	// TokenRequestRelayOfficers: an officer-relay request names its two
	// officers, and no other request names any.
	TokenRequestRelayOfficers = "an officer-relay key names read_officer and a different queue_officer (one line of plain text each); " +
		"no other key names officers"
	// TokenRequestRelayNoOfficer: one of them is not one of the owner's
	// built-in officers (or the store is off).
	TokenRequestRelayNoOfficer = "read_officer and queue_officer must each be one of your built-in officers (`muster officer ls`)"
	// TokenRequestItemsReadOfficer: an officer-items-read request names its
	// ONE officer as read_officer, and no queue_officer.
	TokenRequestItemsReadOfficer = "an officer-items-read key names read_officer (one line of plain text) and no queue_officer"
)

// tokenRequest is one machine's request for a key.
type tokenRequest struct {
	id        int64
	owner     int64
	mirrorTok int64 // the mirror token row that filed it: the only one that collects it
	host      string
	session   string // the calling session's label, when the host lists it; else ""
	name      string
	scope     string
	// readOfficer and queueOfficer: an officer-relay key's two officers
	// (both set iff scope is officer-relay).
	readOfficer, queueOfficer string
	secretHash                [sha256.Size]byte
	card                      int64
	filed                     time.Time
	approvedAt                time.Time
	via                       string // how the card was confirmed: apitokens.ApprovedViaPhone or ApprovedViaPasskey
	state                     string
	released                  bool // its card's pending decision was dropped (expired)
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
	mu   sync.Mutex
	now  func() time.Time
	next int64
	byID map[int64]*tokenRequest
	// filed is when each owner (filedBy: each machine, by mirror token id)
	// filed its requests in the last hour.
	filed   map[int64][]time.Time
	filedBy map[int64][]time.Time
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
	for _, m := range []map[int64][]time.Time{q.filed, q.filedBy} {
		for k, ts := range m {
			kept := ts[:0]
			for _, t := range ts {
				if now.Sub(t) < time.Hour {
					kept = append(kept, t)
				}
			}
			if len(kept) == 0 {
				delete(m, k)
			} else {
				m[k] = kept
			}
		}
	}
}

// expiredCards returns the card of every request whose card window has
// passed while it was pending, once each: its pending decision is dropped
// by the caller (Server.releaseTokenRequestCards), so an expired card does
// not keep a decision in hostDecisions.
func (q *tokenRequests) expiredCards() []int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.clock()
	var out []int64
	for _, r := range q.byID {
		if !r.released && r.card != 0 && (r.state == tokenReqPending || r.state == tokenReqClosed) && now.Sub(r.filed) > tokenRequestTTL {
			r.released = true
			out = append(out, r.card)
		}
	}
	return out
}

// reserve adds r (its id assigned here) when owner is under both limits, and
// reports false when not. 🔴 ATOMIC: the count and the add are one critical
// section, so racing requests cannot pass the limit together.
func (q *tokenRequests) reserve(r *tokenRequest) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.clock()
	q.prune(now)
	if len(q.filedBy[r.mirrorTok]) >= tokenRequestPerHour || len(q.filed[r.owner]) >= tokenRequestOwnerPerHour {
		return false
	}
	open, ownerOpen := 0, 0
	for _, o := range q.byID {
		if o.owner == r.owner && o.open(now) {
			ownerOpen++
			if o.mirrorTok == r.mirrorTok {
				open++
			}
		}
	}
	if open >= tokenRequestMaxOpen || ownerOpen >= tokenRequestOwnerMaxOpen {
		return false
	}
	if q.byID == nil {
		q.byID = map[int64]*tokenRequest{}
		q.filed = map[int64][]time.Time{}
		q.filedBy = map[int64][]time.Time{}
	}
	q.next++
	r.id, r.filed, r.state = q.next, now, tokenReqPending
	q.byID[r.id] = r
	q.filed[r.owner] = append(q.filed[r.owner], now)
	q.filedBy[r.mirrorTok] = append(q.filedBy[r.mirrorTok], now)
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
func (q *tokenRequests) decide(id int64, approve bool, via string) (tokenRequest, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	r, ok := q.byID[id]
	now := q.clock()
	if !ok || r.state != tokenReqPending || r.expired(now) {
		return tokenRequest{}, false
	}
	if approve {
		r.state, r.approvedAt, r.via = tokenReqApproved, now, via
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
		Scope        string `json:"scope"`
		Name         string `json:"name"`
		ReadOfficer  string `json:"read_officer"`
		QueueOfficer string `json:"queue_officer"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, tokenRequestBodyLimit)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": `the body is {"scope": "task-delivery" | "owner-asks" | "officer-relay" | "officer-items-read", "name": "…", ` +
			`"read_officer"?, "queue_officer"?}`})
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
	// 🔴 THE NAME IS THE MACHINE'S WORDS ON THE OWNER'S CARD: one line of
	// plain text, or refused. A line break would let it draw lines of its
	// own on the card ("this key can only read …"), and a formatting
	// character could reorder what the card shows.
	if !plainKeyName(in.Name) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": TokenRequestBadName})
		return
	}
	name, err := apitokens.CleanName(in.Name)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if name == "" {
		name = "Task delivery on " + t.Host
		if scope == apitokens.ScopeOfficerRelay {
			name = "Officer relay on " + t.Host
		}
		if scope == apitokens.ScopeOfficerItemsRead {
			name = "Officer items read on " + t.Host
		}
	}
	// 🔴 AN OFFICER-RELAY KEY IS BOUND TO TWO OF THE OWNER'S OWN OFFICERS,
	// named here, before any card: two different ids, each one line of plain
	// text (the card shows them), each one the owner defines in the built-in
	// store NOW (and again when the card is confirmed). No other scope names
	// any.
	if why := s.tokenRequestRelayRefusal(ctx, p.UserID, scope, in.ReadOfficer, in.QueueOfficer); why != "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": why})
		return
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
		readOfficer: in.ReadOfficer, queueOfficer: in.QueueOfficer, secretHash: sha256.Sum256([]byte(secret))}
	s.releaseTokenRequestCards()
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
	card := ask.ID
	s.hostDecisions.put(ask.ID, hostDecision{owner: p.UserID, host: t.Host, tool: tokenRequestCardTool, question: ask.Question,
		noWebUI: true,
		confirm: func(ctx context.Context) string {
			via := apitokens.ApprovedViaPhone
			if dp, ok := authz.From(ctx); ok && stepUpDoor(ctx, dp, card) == stepUpDoorPasskey {
				via = apitokens.ApprovedViaPasskey
			}
			// 🔴 THE TWO OFFICERS STILL EXIST WHEN THE OWNER CONFIRMS: one
			// deleted since the request was filed refuses the request, and
			// nothing is approved.
			if why := s.tokenRequestRelayRefusal(ctx, p.UserID, scope, req.readOfficer, req.queueOfficer); why != "" {
				if got, ok := s.tokenRequests.decide(id, false, ""); ok {
					s.tokenRequestAudit(ctx, "api_token_request.refused", id, map[string]any{"host": got.host, "scope": got.scope, "card": got.card,
						"why": "officer gone"})
				}
				return toolErr("%s: nothing was approved; the machine must ask again", why)
			}
			got, ok := s.tokenRequests.decide(id, true, via)
			if !ok {
				return toolErr("this key request expired or is gone, so nothing was approved; the machine must ask again")
			}
			s.tokenRequestAudit(ctx, "api_token_request.approved", id, map[string]any{"host": got.host, "scope": got.scope, "card": got.card, "via": via})
			return toolJSON(map[string]any{"approved": id})
		},
		refuse: func(ctx context.Context) {
			if got, ok := s.tokenRequests.decide(id, false, ""); ok {
				s.tokenRequestAudit(ctx, "api_token_request.refused", id, map[string]any{"host": got.host, "scope": got.scope, "card": got.card})
			}
		}})
	s.askFiled(ask)
	filed := map[string]any{"host": t.Host, "session": session, "scope": scope, "name": name, "card": ask.ID}
	if scope == apitokens.ScopeOfficerRelay {
		filed["read_officer"], filed["queue_officer"] = req.readOfficer, req.queueOfficer
	}
	if scope == apitokens.ScopeOfficerItemsRead {
		filed["read_officer"] = req.readOfficer
	}
	s.tokenRequestAudit(ctx, "api_token_request.filed", id, filed)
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

// tokenRequestScopeSentence is the first line of every task-delivery key
// request card's preview: what the key can do, in muster's words.
const tokenRequestScopeSentence = "It can add files and comments to your own tasks and set their status, and nothing else."

// tokenRequestOwnerAsksSentence is the same line for an owner-asks key.
const tokenRequestOwnerAsksSentence = "It can ask you questions, read back and withdraw its own questions, and create and update its own pages, and nothing else."

// tokenRequestWords is a key request card's title, its one-line why (after
// "<who> asks for a key that can only ") and its fixed first preview line,
// for request r's scope. 🔴 ONE PLACE: a card never names what another
// scope reaches. An officer-relay card names its two officers, which the
// request route admitted only as plain text (plainKeyName).
func tokenRequestWords(r *tokenRequest) (title, can, sentence string) {
	switch r.scope {
	case apitokens.ScopeOwnerAsks:
		return "Allow a key that asks you?", "ask you questions and keep its own pages", tokenRequestOwnerAsksSentence
	case apitokens.ScopeOfficerRelay:
		return "Allow an officer relay key?",
			"read officer " + r.readOfficer + "'s items, contacts and approved templates, and queue items for officer " + r.queueOfficer,
			"It can read officer " + r.readOfficer + "'s items, contacts and approved templates, and queue relay items (at most " +
				strconv.Itoa(relayQueueCap) + " a day) for officer " + r.queueOfficer + ", and nothing else."
	case apitokens.ScopeOfficerItemsRead:
		return "Allow a key that reads an officer's items?",
			"read officer " + r.readOfficer + "'s items",
			"It can read officer " + r.readOfficer + "'s items, and nothing else: no contacts, no templates, and it cannot add, answer or change anything."
	}
	return "Allow a task delivery key?", "add files, comments and status to your tasks", tokenRequestScopeSentence
}

// tokenRequestRelayRefusal is why a key request of scope naming read and
// queue officers is refused ("" when it is not): an officer-relay request
// names two different officers, an officer-items-read request names one read
// officer and no queue officer, each one line of plain text and one the
// owner defines in the built-in store now; any other scope names none.
func (s *Server) tokenRequestRelayRefusal(ctx context.Context, owner int64, scope, read, queue string) string {
	officers := []string{read, queue}
	switch scope {
	case apitokens.ScopeOfficerRelay:
		if apitokens.RelayOfficersRefusal(read, queue) != nil || !plainKeyName(read) || !plainKeyName(queue) {
			return TokenRequestRelayOfficers
		}
	case apitokens.ScopeOfficerItemsRead:
		if apitokens.ItemsReadOfficerRefusal(read, queue) != nil || !plainKeyName(read) {
			return TokenRequestItemsReadOfficer
		}
		officers = []string{read}
	default:
		if read != "" || queue != "" {
			return TokenRequestRelayOfficers
		}
		return ""
	}
	if s.officerStore == nil {
		return TokenRequestRelayNoOfficer
	}
	for _, o := range officers {
		ok, err := s.officerStore.Defined(s.officerPrincipal(ctx, owner), owner, o)
		if err != nil {
			s.logger.Printf("token-request: user %d: is officer %s defined: %v", owner, o, err)
			return TokenRequestRelayNoOfficer
		}
		if !ok {
			return TokenRequestRelayNoOfficer
		}
	}
	return ""
}

// plainKeyName reports whether a requested key name is one line of plain
// text: no control character (a line break included), no formatting
// character (a bidi override), no line or paragraph separator.
func plainKeyName(name string) bool {
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == utf8.RuneError {
			return false
		}
	}
	return true
}

// releaseTokenRequestCards drops the pending decision of every key request
// card whose window has passed: a Confirm of it could approve nothing.
func (s *Server) releaseTokenRequestCards() {
	for _, card := range s.tokenRequests.expiredCards() {
		s.hostDecisions.take(card)
	}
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
	title, can, sentence := tokenRequestWords(r)
	return &attention.StepUpCard{
		Tool:  tokenRequestCardTool,
		Title: title,
		Why:   who + " asks for a key that can only " + can + ". Allow?",
		Asker: who,
		// 🔴 THE FIXED SENTENCE FIRST: muster's words, whatever the machine
		// named the key; the name after it, labelled as the machine's.
		Preview: sentence + "\nKey name (the machine's words): " + r.name +
			"\nRevoke it any time under Account, Access keys; revoking this machine revokes it too.",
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
	s.releaseTokenRequestCards()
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
			s.hostDecisions.take(req.card)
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
		MirrorToken: got.mirrorTok, Via: got.via, Request: got.id, ApprovedAt: got.approvedAt, ReadOfficer: got.readOfficer, QueueOfficer: got.queueOfficer})
	switch {
	case errors.Is(err, apitokens.ErrUserDisabled), errors.Is(err, apitokens.ErrSessionEnded), errors.Is(err, apitokens.ErrNotPhoneApprovable),
		errors.Is(err, apitokens.ErrMachineRevoked), errors.Is(err, apitokens.ErrRelayOfficers):
		s.tokenRequests.settle(id, tokenReqRefused)
		s.logger.Printf("token-request: request %d of host %s not minted: %v", id, got.host, err)
		s.writeJSON(w, http.StatusGone, map[string]any{"status": tokenReqRefused,
			"error": "the key was not minted: the account was signed out everywhere or disabled, or this machine's token was revoked, after the approval"})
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
