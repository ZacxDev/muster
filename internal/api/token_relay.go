package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/officership"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// THE OFFICER-RELAY KEY (scope officer-relay, migration 0232; docs/auth.md
// "Token scopes", docs/officers-builtin.md "A relay key").
//
// A scheduled job that triages one officer's inbox deterministically — read
// the officer's items, its contacts and the opener templates its owner
// approved, decide what it can, and hand the residue to a second officer —
// needs exactly that from muster. Before this it had to hold the owner's
// full-access key.
//
//	GET  /api/token-relay/items?status=&limit=           the READ officer's items (GET …/defs/{officer}/items' JSON;
//	                                                     limit clamped to relayListMax)
//	GET  /api/token-relay/contacts?venue=&label=&flag=&handle_prefix=&engaged_since=&engaged_before=&limit=
//	                                                     the READ officer's contacts (GET …/defs/{officer}/contacts' JSON
//	                                                     and filters): an item's payload names a contact_id, this maps it
//	                                                     to the venue and handle the next route reads
//	GET  /api/token-relay/contacts/{venue}/{handle}      the READ officer's contact and its events (the admin route's JSON)
//	GET  /api/token-relay/templates                      the READ officer's approved templates as officer_content_due
//	                                                     lists them, each with used_today
//	POST /api/token-relay/queue   {kind, subject_key, payload?}   201 {id, created: true} | 200 {id, created: false}
//	GET  /api/token-relay/queue?status=&limit=           the items THIS KEY queued for the QUEUE officer (no other of its items)
//
// 🔴 THE KEY IS BOUND TO TWO OFFICERS, AND NO ROUTE NAMES ONE. The read and
// queue officers are stored on the token row when the owner approves the
// request (api_tokens.relay_read_officer / relay_queue_officer, never the
// same one); every handler takes its officer from the AUTHENTICATED key,
// so there is no officer id in a path or body to forge.
//
// 🔴 ONLY THIS SCOPE, EVEN AGAINST A FULL KEY (explicitScopeRoutes), and this
// key reaches nothing else (tokenScopeRoutes). The door
// (requirePersonalTokenOnlySaying) refuses the hook token, sessions, agents,
// mirrors, plugins and devices before that.
//
// 🔴 A QUEUED ITEM IS NEVER ANOTHER KIND'S. Its kind starts relayKindPrefix,
// so a key can never forge a plugin.* or draft.* item, and 0232's
// officer_items_relay_kind CHECK holds the same for any row that records a
// key. It is a judgement-tier, normal-priority item NOT of the owner's origin
// (a spent daily budget holds it back like a plugin's), and the key creates
// at most relayQueueCap of them in any relayQueueWindow (429 past it): the
// cap bounds the model spend a runaway job can cause.
// ---------------------------------------------------------------------------

// The routes.
const (
	tokenRelayItemsPath     = "/api/token-relay/items"
	tokenRelayContactsPath  = "/api/token-relay/contacts"
	tokenRelayContactPath   = "/api/token-relay/contacts/{venue}/{handle}"
	tokenRelayTemplatesPath = "/api/token-relay/templates"
	tokenRelayQueuePath     = "/api/token-relay/queue"
)

// tokenRelayRoutesText is the officer-relay scope's routes, as its words name them.
const tokenRelayRoutesText = "GET " + tokenRelayItemsPath + ", GET " + tokenRelayContactsPath + ", GET " + tokenRelayContactPath + ", GET " + tokenRelayTemplatesPath +
	", POST " + tokenRelayQueuePath + " and GET " + tokenRelayQueuePath

// TokenRelayNeedKey is the door's refusal: 403 for another bearer, 401 for none.
const TokenRelayNeedKey = "these routes take an officer-relay access key (mst_…, requested with " +
	"`muster token request --scope officer-relay --read-officer … --queue-officer …`); " +
	"a full-access key, the shared hook token, a session and agent, officer, mirror and plugin credentials are refused"

// The queue's bounds.
const (
	// relayKindPrefix starts every kind a key queues.
	relayKindPrefix = "relay."
	// relayKindMax and relaySubjectMax bound a kind and a subject key, in
	// characters (0118's columns allow 200 and 500).
	relayKindMax    = 100
	relaySubjectMax = 200
	// relayQueueBodyMax bounds the request: the admin enqueue's own body
	// limit (officerAdminBodyLimit), and relayPayloadMax its payload, with
	// room for the JSON around it. One relay item carries a batch of
	// judgement contexts (recent messages, whole template bodies).
	relayQueueBodyMax = officerAdminBodyLimit
	relayPayloadMax   = 240 << 10
	// relayQueueCap items created by one key in any relayQueueWindow.
	relayQueueCap    = 48
	relayQueueWindow = 24 * time.Hour
	// relayListMax bounds the items and queue reads (a larger limit, or
	// none, is clamped to it): one item's payload may be 240 KiB, so a read
	// is at most about 100 × 240 KiB ≈ 24 MiB of payloads.
	relayListMax = 100
)

// The queue's refusals.
const (
	TokenRelayKindRefusal         = "kind starts with " + relayKindPrefix + " and is at most 100 characters of plain text (a key never queues another kind)"
	TokenRelaySubjectRefusal      = "subject_key is 1 to 200 characters of plain text"
	TokenRelayReservedKindRefusal = "kind must not end in " + officers.PRFixKindSuffix + ": that suffix marks a pull-request fix item, which a relay key never queues"
	TokenRelayPayloadRefusal      = "payload is one JSON object of at most 240 KiB (245760 bytes)"
	TokenRelayNotKeysRefusal      = "a live item of this kind and subject_key exists that this key did not queue: nothing was queued. " +
		"Use another subject_key (a key reads back and dedupes only its own items)"
	TokenRelayCapRefusal = "this key has queued 48 items in the last 24 hours, its cap: nothing was queued. " +
		"The cap bounds what one job can make an officer spend; it frees as its oldest item leaves the 24 hours"
)

func (s *Server) registerTokenRelayRoutes(mux Mux) {
	door := func(h http.HandlerFunc) http.HandlerFunc {
		return s.requirePersonalTokenOnlySaying(TokenRelayNeedKey, h)
	}
	mux.HandleFunc("GET "+tokenRelayItemsPath, door(s.handleTokenRelayItems))
	mux.HandleFunc("GET "+tokenRelayContactsPath, door(s.handleTokenRelayContacts))
	mux.HandleFunc("GET "+tokenRelayContactPath, door(s.handleTokenRelayContact))
	mux.HandleFunc("GET "+tokenRelayTemplatesPath, door(s.handleTokenRelayTemplates))
	mux.HandleFunc("POST "+tokenRelayQueuePath, door(s.handleTokenRelayEnqueue))
	mux.HandleFunc("GET "+tokenRelayQueuePath, door(s.handleTokenRelayQueue))
}

// tokenRelayKey is the calling officer-relay key and its owner, or ok false
// (and the answer written) for anything else: 403 for another credential
// (the scope check in admitAPIToken already ran; this is the handler's own),
// 404 while the built-in officer store is off.
func (s *Server) tokenRelayKey(w http.ResponseWriter, r *http.Request) (apitokens.Token, int64, bool) {
	p, ok := authz.From(r.Context())
	tok, has := apiTokenFromContext(r.Context())
	if !ok || p.Team || p.UserID <= 0 || p.Via != authz.ViaToken || !has || tok.ID <= 0 || tok.Scope != apitokens.ScopeOfficerRelay ||
		tok.UserID != p.UserID || apitokens.RelayOfficersRefusal(tok.RelayReadOfficer, tok.RelayQueueOfficer) != nil {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": TokenRelayNeedKey})
		return apitokens.Token{}, 0, false
	}
	if s.officerStore == nil {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "the built-in officer store is off: it needs a database (DATABASE_URL)"})
		return apitokens.Token{}, 0, false
	}
	return tok, p.UserID, true
}

func (s *Server) handleTokenRelayItems(w http.ResponseWriter, r *http.Request) {
	tok, owner, ok := s.tokenRelayKey(w, r)
	if !ok {
		return
	}
	s.writeOfficerItems(w, r, owner, tok.RelayReadOfficer, 0, relayListMax)
}

func (s *Server) handleTokenRelayQueue(w http.ResponseWriter, r *http.Request) {
	tok, owner, ok := s.tokenRelayKey(w, r)
	if !ok {
		return
	}
	// 🔴 ONLY THE ITEMS THIS KEY QUEUED: the queue officer's other items
	// (a plugin's messages, the owner's own) are not the key's to read.
	s.writeOfficerItems(w, r, owner, tok.RelayQueueOfficer, tok.ID, relayListMax)
}

func (s *Server) handleTokenRelayContacts(w http.ResponseWriter, r *http.Request) {
	tok, owner, ok := s.tokenRelayKey(w, r)
	if !ok {
		return
	}
	s.writeOfficerContacts(w, r, owner, tok.RelayReadOfficer)
}

func (s *Server) handleTokenRelayContact(w http.ResponseWriter, r *http.Request) {
	tok, owner, ok := s.tokenRelayKey(w, r)
	if !ok {
		return
	}
	s.writeOfficerContact(w, r, owner, tok.RelayReadOfficer)
}

// handleTokenRelayTemplates answers {templates}: the read officer's approved
// templates exactly as officer_content_due lists them, each with used_today
// (plugins.RelayTemplate).
func (s *Server) handleTokenRelayTemplates(w http.ResponseWriter, r *http.Request) {
	tok, _, ok := s.tokenRelayKey(w, r)
	if !ok {
		return
	}
	ps, ok := s.contentStore()
	if !ok {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "plugins are not configured on this server"})
		return
	}
	list, err := ps.ApprovedTemplatesWithUse(r.Context(), tok.UserID, tok.RelayReadOfficer, time.Now())
	if err != nil {
		s.logger.Printf("token-relay: key %d: templates: %v", tok.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the approved templates could not be read"})
		return
	}
	if list == nil {
		list = []plugins.RelayTemplate{}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"templates": list})
}

// relayPlainText reports whether v is 1 to max characters of one line of
// plain text (plainKeyName's rule: no control, formatting or separator
// character).
func relayPlainText(v string, max int) bool {
	n := utf8.RuneCountInString(v)
	return n >= 1 && n <= max && plainKeyName(v)
}

// handleTokenRelayEnqueue is POST /api/token-relay/queue: one item for the
// key's queue officer.
func (s *Server) handleTokenRelayEnqueue(w http.ResponseWriter, r *http.Request) {
	tok, owner, ok := s.tokenRelayKey(w, r)
	if !ok {
		return
	}
	var in struct {
		Kind       string          `json:"kind"`
		SubjectKey string          `json:"subject_key"`
		Payload    json.RawMessage `json:"payload"`
	}
	if bad, code := decodeStrict(w, r, relayQueueBodyMax, &in, "{kind, subject_key, payload?}"); bad != "" {
		s.writeJSON(w, code, map[string]any{"error": bad})
		return
	}
	// 🔴 THE KIND PREFIX: a key queues relay.* items and nothing else.
	if !strings.HasPrefix(in.Kind, relayKindPrefix) || len(in.Kind) == len(relayKindPrefix) || !relayPlainText(in.Kind, relayKindMax) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": TokenRelayKindRefusal})
		return
	}
	// 🔴 NOR A KIND OTHER CODE RECOGNISES BY ITS SUFFIX: a ".pr_fix" kind
	// unlocks a draft officer's pull-request fix powers (officership.IsPRFix).
	if officership.IsPRFix(in.Kind) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": TokenRelayReservedKindRefusal})
		return
	}
	if !relayPlainText(in.SubjectKey, relaySubjectMax) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": TokenRelaySubjectRefusal})
		return
	}
	payload := bytes.TrimSpace(in.Payload)
	if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
		payload = []byte("{}")
	}
	if len(payload) > relayPayloadMax || payload[0] != '{' {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": TokenRelayPayloadRefusal})
		return
	}
	id, created, err := s.officerStore.EnqueueRelay(r.Context(), owner, tok.ID, builtin.NewItem{Officer: tok.RelayQueueOfficer, Kind: in.Kind,
		SubjectKey: in.SubjectKey, Payload: payload, Tier: "judgement", Priority: "normal"}, s.officerNow(), relayQueueCap, relayQueueWindow)
	switch {
	case errors.Is(err, builtin.ErrRelayCap):
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": TokenRelayCapRefusal})
		return
	case errors.Is(err, builtin.ErrRelayNotKeys):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": TokenRelayNotKeysRefusal})
		return
	case err != nil:
		s.adminStoreErr(w, "officer", err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
		s.logger.Printf("token-relay: key %d queued item %d (%s %s) for %s of user %d", tok.ID, id, in.Kind, strconv.Quote(in.SubjectKey),
			tok.RelayQueueOfficer, owner)
	}
	s.writeJSON(w, code, map[string]any{"id": id, "created": created})
}
