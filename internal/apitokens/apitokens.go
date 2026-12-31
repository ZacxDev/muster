// Package apitokens is muster's PERSONAL API TOKEN store (accounts PR 6): the
// `api_tokens` table from migration 0006, under the row-level security 0009
// put on it (a user reads and writes only rows whose user_id is its own).
//
// A personal token is `mst_` + 43 base64url characters (32 random bytes). Only
// its sha256 is stored; the token itself is returned ONCE, by Create, and
// nothing can read it back. It authenticates the machine tier (internal/api's
// requireHookToken family) AS ITS OWNER — that user's id and role — which is
// what lets a person run the CLI, or a script, against muster's machine routes
// — on the LAN machine port AND on the browser (edge) listener, which is
// internet-facing — without the shared hook secret that acts as the machine
// user. Tokens are minted only from a signed-in browser session.
//
// 🔴 THE MANAGEMENT METHODS (Create, List, Revoke) RUN AS THE CALLER'S OWN
// PRINCIPAL, AND THE DATABASE IS WHAT KEEPS THEM TO THE CALLER'S ROWS. Each
// also names the user in its WHERE clause, but that is a second wall, not the
// first: TestRowLevelSecurityKeepsTokensToTheirOwner reads the table with raw
// SQL as another user (and as an admin) and must see nothing.
//
// 🔴 Authenticate IS THE ONE LOOKUP THAT CANNOT RUN AS ITS OWNER, because it is
// how the owner is LEARNED. Its caller hands it a System context
// (internal/api.(*Server).apiTokenUser, a System-ledger entry) for that one
// call; nothing it reads is handed on except the owner's id.
//
// ⚠ NO CACHE, ON PURPOSE. Every authentication reads the row and the owner's
// users.disabled_at, so a revoke or a disable takes effect on the very next
// request. The cost is one indexed lookup per request (token_hash is UNIQUE),
// which is the price of "revocation is immediate".
package apitokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/users"
)

// Prefix starts every personal token. It is how the machine tier tells a
// personal token from the shared hook secret before any database read, and how
// a leaked token is recognisable in a log or a paste.
const Prefix = "mst_"

// encodedLen is the base64url (no padding) length of 32 bytes.
const encodedLen = 43

// The token scopes (api_tokens.scope, migration 0068).
const (
	// ScopeFull acts as the owner on every route a personal token reaches.
	ScopeFull = "full"
	// ScopeSummary reaches GET /api/attention/summary and nothing else: what a
	// status bar polls (internal/api's tokenScopeRoutes).
	ScopeSummary = "summary"
	// ScopeAgentCreate reaches POST /api/agents and nothing else (migration
	// 0095): the owner creating an agent from a machine, which a full token
	// does NOT reach (internal/api's explicitScopeRoutes). It is minted
	// deliberately, at /account/tokens.
	ScopeAgentCreate = "agent-create"
	// ScopeAccountUsage reaches GET /api/cc-accounts/usage and nothing else
	// (migration 0109): the read-only view of the owner's Claude accounts'
	// utilization, for a service that should read that and reach nothing else.
	ScopeAccountUsage = "account-usage"
	// ScopeContentSets reaches the owner's content-set writes and their read
	// back — POST /api/plugins/{plugin}/content-sets, POST
	// /api/content-entries/{id}/media and GET /api/content-sets — and the
	// read of how the sent posts did (GET /api/post-metrics), and nothing
	// else (migration 0199): what a job that builds and binds a set holds.
	// A full token reaches them too.
	ScopeContentSets = "content-sets"
	// ScopeTaskDelivery reaches a task's delivery writes — POST
	// /api/tasks/{id}/attachments, POST /api/tasks/{id}/comments and PATCH
	// /api/tasks/{id}/status, on its owner's own tasks — and nothing else
	// (migration 0217): what a session delivering an officer's task's files
	// holds instead of a full token. A full token reaches them too.
	ScopeTaskDelivery = "task-delivery"
	// ScopeOwnerAsks reaches the owner-asks routes and nothing else
	// (migration 0226, internal/api token_asks.go): raising an ask to its
	// owner, reading back and cancelling the asks IT raised, and creating and
	// updating the pages IT created. What a scheduled job that alerts a person
	// holds instead of a full token. A full token does NOT reach those routes
	// (explicitScopeRoutes): an ask and a page belong to the key that made
	// them.
	ScopeOwnerAsks = "owner-asks"
	// ScopeOfficerRelay reaches the officer-relay routes and nothing else
	// (migration 0232, internal/api token_relay.go): read the items,
	// contacts and approved templates of ONE of the owner's built-in
	// officers (Token.RelayReadOfficer) and queue relay.* items for ONE other
	// (Token.RelayQueueOfficer), both bound when the key is requested. What a
	// scheduled job that triages an officer's inbox holds instead of a full
	// token. A full token does NOT reach those routes (explicitScopeRoutes).
	// 🔴 ONLY A MACHINE'S REQUEST MINTS ONE (CreateApproved): the browser's
	// Create names no officers, so CleanScope refuses this scope.
	ScopeOfficerRelay = "officer-relay"
	// ScopeOfficerItemsRead reaches ONE route and nothing else (migration
	// 0250, internal/api token_officer_items.go): GET the items of ONE of
	// the owner's built-in officers (Token.RelayReadOfficer), bound when the
	// key is requested. It reads only: no contacts, no templates, no queue,
	// no answer, resolve or pause, and no other officer. What a scheduled
	// job that reports an officer's latest work holds instead of a full
	// token. A full token does NOT reach that route (explicitScopeRoutes).
	// 🔴 ONLY A MACHINE'S REQUEST MINTS ONE (CreateApproved), as for
	// officer-relay: the browser's Create names no officer.
	ScopeOfficerItemsRead = "officer-items-read"
	// ScopeErrorReport reaches ONE route and nothing else (migration 0259,
	// internal/api error_reports.go): POST /api/error-reports, an install's
	// error report to this server acting as the error log's intake
	// (docs/errors.md). Minted in the browser by the intake's admin and set
	// as MUSTER_ERROR_REPORT_TOKEN on the reporting installs. A full token
	// does NOT reach that route (explicitScopeRoutes), and this one reaches
	// nothing else.
	ScopeErrorReport = "error-report"
)

// PhoneApprovable reports whether a key of scope may be minted by a machine's
// REQUEST approved on the owner's phone (internal/api token_request.go)
// rather than in the browser. 🔴 THE ONE ALLOWLIST: the request route refuses
// any other scope before it files a card, and CreateApproved refuses it again
// before it inserts, both through this function. Today it is task-delivery,
// owner-asks, officer-relay and officer-items-read; a full-access key is never minted this way, and neither is
// any scope not named here (an allowlist: a scope added later is refused
// until someone writes it in). The database's api_tokens_approved_scope CHECK
// (0219, widened by 0226, 0232 and 0250) is the wall behind it.
func PhoneApprovable(scope string) bool {
	return scope == ScopeTaskDelivery || scope == ScopeOwnerAsks || scope == ScopeOfficerRelay || scope == ScopeOfficerItemsRead
}

// MaxNameLen bounds a token's label, in characters.
const MaxNameLen = 100

// LastUsedGranularity is how stale last_used_at may get before an
// authentication rewrites it. A token used in a tight loop would otherwise
// cost a row write per request; within this window the column is not touched.
const LastUsedGranularity = time.Minute

var (
	// ErrBadToken: the value is not a live token — malformed, unknown, or
	// revoked. ONE error for all three, so nothing about a refusal says which.
	ErrBadToken = errors.New("apitokens: invalid or revoked token")
	// ErrUserDisabled: the token is live but its owner is disabled.
	ErrUserDisabled = errors.New("apitokens: the token's user is disabled")
	// ErrSessionEnded: the browser session asking to mint was issued at or
	// before the user's session cutoff (a password reset or a disable moved
	// it), so it is no longer a session that may mint.
	ErrSessionEnded = errors.New("apitokens: the session that asked to mint has been ended")
	// ErrNoUser: a management call with no user principal on its context (or
	// with the System principal, which is nobody's).
	ErrNoUser = errors.New("apitokens: no user principal on this context")
	// ErrBadScope: the scope is not ScopeFull, ScopeSummary, ScopeAgentCreate,
	// ScopeAccountUsage, ScopeContentSets, ScopeTaskDelivery or
	// ScopeOwnerAsks (ScopeOfficerRelay is minted only on a machine's
	// request, CreateApproved, never by Create).
	ErrBadScope = errors.New("apitokens: unknown token scope")
	// ErrNameTooLong: the label is longer than MaxNameLen characters.
	ErrNameTooLong = fmt.Errorf("apitokens: a token name is at most %d characters", MaxNameLen)
	// ErrNotPhoneApprovable: a phone-approved mint named a scope
	// PhoneApprovable does not allow (a full-access key included).
	ErrNotPhoneApprovable = errors.New("apitokens: that scope cannot be approved on a phone; mint it in the browser")
	// ErrMachineRevoked: the mirror token that requested a phone-approved key
	// is revoked (or not the owner's), so the key is not minted.
	ErrMachineRevoked = errors.New("apitokens: the machine that requested this key has been revoked")
	// ErrRelayOfficers: an officer-relay key must name two different
	// officers, and no other key names any.
	ErrRelayOfficers = errors.New("apitokens: an officer-relay key names a read officer and a different queue officer; no other key names officers")
	// ErrItemsReadOfficer: an officer-items-read key names exactly one
	// officer (its read officer) and no queue officer.
	ErrItemsReadOfficer = errors.New("apitokens: an officer-items-read key names one read officer and no queue officer")
)

// MaxOfficerLen bounds an officer id an officer-relay key names (0232's CHECK).
const MaxOfficerLen = 200

// RelayOfficersRefusal is ErrRelayOfficers when read and queue are not two
// different, non-empty officer ids of at most MaxOfficerLen bytes; nil when
// they are. Whether the owner defines them is the caller's check.
func RelayOfficersRefusal(read, queue string) error {
	if read == "" || queue == "" || read == queue || len(read) > MaxOfficerLen || len(queue) > MaxOfficerLen {
		return ErrRelayOfficers
	}
	return nil
}

// ItemsReadOfficerRefusal is ErrItemsReadOfficer unless read is a non-empty
// officer id of at most MaxOfficerLen bytes and queue is empty; nil when it
// is. Whether the owner defines read is the caller's check.
func ItemsReadOfficerRefusal(read, queue string) error {
	if read == "" || queue != "" || len(read) > MaxOfficerLen {
		return ErrItemsReadOfficer
	}
	return nil
}

// Token is one token's record. It never carries the token or its hash.
type Token struct {
	ID         int64      `json:"id"`
	UserID     int64      `json:"userId"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
	// Scope is what the token may reach (migration 0068): ScopeFull, or a
	// narrower scope. It is chosen when the token is minted and never changes;
	// a token minted before 0068 is ScopeFull. Which routes a scope reaches is
	// decided at the door (internal/api.admitAPIToken), not here.
	Scope string `json:"scope"`
	// ApprovedFor is the machine (mirror host) the key was minted for when that
	// machine requested it and the owner approved it on their phone (migration
	// 0219, CreateApproved); "" for a key minted in the browser.
	ApprovedFor string `json:"approvedFor,omitempty"`
	// ApprovedVia is how the owner approved it: ApprovedViaPhone or
	// ApprovedViaPasskey; "" for a key minted in the browser.
	ApprovedVia string `json:"approvedVia,omitempty"`
	// RevokedWithMachine: the key was revoked because the mirror token that
	// requested it was (migration 0219's trigger).
	RevokedWithMachine bool `json:"revokedWithMachine,omitempty"`
	// RelayReadOfficer and RelayQueueOfficer are the two built-in officers an
	// officer-relay key is bound to (migration 0232): the one whose items,
	// contacts and approved templates it reads, and the one it queues items
	// for. Both set iff Scope is ScopeOfficerRelay, never the same officer
	// (api_tokens_relay_officers). An officer-items-read key (migration
	// 0250) sets RelayReadOfficer only: the one officer whose items it
	// reads. "" for every other key.
	RelayReadOfficer  string `json:"relayReadOfficer,omitempty"`
	RelayQueueOfficer string `json:"relayQueueOfficer,omitempty"`
}

// How an approved key's card was confirmed (api_tokens.approved_via).
const (
	ApprovedViaPhone   = "phone"
	ApprovedViaPasskey = "passkey"
)

// Revoked reports whether the token is revoked.
func (t Token) Revoked() bool { return t.RevokedAt != nil }

// New mints a fresh token: Prefix + 43 base64url characters (256 bits).
func New() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("apitokens: mint a token: %w", err)
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// LooksLike reports whether s carries the personal-token prefix. It decides
// which DOOR a credential is for, not whether it is valid: a value with the
// prefix is a personal token or nothing (see ShapeOK).
func LooksLike(s string) bool { return strings.HasPrefix(s, Prefix) }

// ShapeOK reports whether token is shaped like one New mints. It is a FILTER,
// not authentication: it lets the machine tier refuse junk without a database
// read. The hash lookup is the security property.
func ShapeOK(token string) bool {
	rest, ok := strings.CutPrefix(token, Prefix)
	if !ok || len(rest) != encodedLen {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	return err == nil && len(b) == 32
}

// Hash is the stored form of a token: its sha256 (api_tokens.token_hash is a
// 32-byte BYTEA).
func Hash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// Store is the personal-token store.
type Store interface {
	// Authenticate resolves token to its record. ErrBadToken for a malformed,
	// unknown or revoked token (a malformed one WITHOUT a database read);
	// ErrUserDisabled when the owner is disabled. ctx must be able to read any
	// user's row (authz.System): the owner is what it learns.
	Authenticate(ctx context.Context, token string) (Token, error)
	// Create mints a token named name, of scope (CleanScope), for ctx's user,
	// records it in audit_log, and returns the token ONCE with its record.
	// sessionIssuedAt is the minting browser session's iat (unix seconds): a
	// session issued at or before the user's session cutoff is refused
	// ErrSessionEnded. Zero means the caller is not a GoTrue session (password
	// mode, a fixture) and there is no cutoff to compare.
	Create(ctx context.Context, name string, sessionIssuedAt int64, scope string) (string, Token, error)
	// List returns ctx's user's tokens, newest first, revoked included.
	List(ctx context.Context) ([]Token, error)
	// Revoke revokes ctx's user's token id. found is false when the user has
	// no such token (another user's id included); wasLive is false when it
	// was already revoked. A revoke that changed something is audited.
	Revoke(ctx context.Context, id int64) (found, wasLive bool, err error)
}

// PGStore is Store over Postgres.
type PGStore struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// NewPG returns the store over pool.
func NewPG(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool, now: time.Now} }

var _ Store = (*PGStore)(nil)

const cols = `id, user_id, name, created_at, last_used_at, revoked_at, scope, coalesce(approved_for, ''),
	coalesce(approved_via, ''), revoked_with_machine, coalesce(relay_read_officer, ''), coalesce(relay_queue_officer, '')`

func scan(row pgx.Row) (Token, error) {
	var t Token
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt, &t.Scope, &t.ApprovedFor,
		&t.ApprovedVia, &t.RevokedWithMachine, &t.RelayReadOfficer, &t.RelayQueueOfficer)
	return t, err
}

// Authenticate implements Store.
//
// 🔴 THE SHAPE CHECK COMES FIRST AND COSTS NO I/O: a value that is not
// Prefix + 43 base64url characters is refused before the pool is touched
// (TestAMalformedTokenIsRefusedWithoutADatabaseRead).
//
// 🔴 REVOKED AND DISABLED ARE READ ON EVERY CALL — nothing is cached — so both
// take effect on the next request.
//
// ⚠ last_used_at IS BEST-EFFORT. It is rewritten only when it is older than
// LastUsedGranularity, and a failure to write it does NOT refuse the token: a
// bookkeeping column must never turn a valid credential into a 401.
func (s *PGStore) Authenticate(ctx context.Context, token string) (Token, error) {
	if !ShapeOK(token) {
		return Token{}, ErrBadToken
	}
	var t Token
	var disabled bool
	err := s.pool.QueryRow(ctx, `SELECT t.id, t.user_id, t.name, t.created_at, t.last_used_at, t.revoked_at, t.scope,
			coalesce(t.approved_for, ''), coalesce(t.approved_via, ''), t.revoked_with_machine,
			coalesce(t.relay_read_officer, ''), coalesce(t.relay_queue_officer, ''), u.disabled_at IS NOT NULL
		FROM api_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND u.id IN (`+users.PersonIDs+`)`, Hash(token)).
		Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt, &t.Scope, &t.ApprovedFor, &t.ApprovedVia, &t.RevokedWithMachine,
			&t.RelayReadOfficer, &t.RelayQueueOfficer, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return Token{}, ErrBadToken
	}
	if err != nil {
		return Token{}, err
	}
	if t.Revoked() {
		return Token{}, ErrBadToken
	}
	if disabled {
		return Token{}, ErrUserDisabled
	}
	if now := s.now(); t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) >= LastUsedGranularity {
		// ONE throttle, here, on the value just read. (A second copy in the
		// UPDATE's WHERE was unreachable — this branch already decided — so
		// no test could tell it was there; two concurrent first uses both
		// writing is harmless.)
		var stamped time.Time
		if err := s.pool.QueryRow(ctx, `UPDATE api_tokens SET last_used_at = now() WHERE id = $1
			RETURNING last_used_at`, t.ID).Scan(&stamped); err == nil {
			t.LastUsedAt = &stamped
		}
	}
	return t, nil
}

// user is the acting user of a management call.
func user(ctx context.Context) (authz.Principal, error) {
	p, ok := authz.From(ctx)
	if !ok || p.All() || p.UserID <= 0 {
		return authz.Principal{}, ErrNoUser
	}
	return p, nil
}

// CleanName trims a label and checks its length. Exported so a handler can
// refuse a bad one with a 400 before minting.
func CleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > MaxNameLen {
		return "", ErrNameTooLong
	}
	return name, nil
}

// CleanScope is scope as stored: "" is ScopeFull (a mint that names none is
// what every mint was before 0068); anything not a known scope is ErrBadScope.
// Exported so a handler can refuse a bad one with a 400 before minting.
func CleanScope(scope string) (string, error) {
	switch scope {
	case "", ScopeFull:
		return ScopeFull, nil
	case ScopeSummary:
		return ScopeSummary, nil
	case ScopeAgentCreate:
		return ScopeAgentCreate, nil
	case ScopeAccountUsage:
		return ScopeAccountUsage, nil
	case ScopeContentSets:
		return ScopeContentSets, nil
	case ScopeTaskDelivery:
		return ScopeTaskDelivery, nil
	case ScopeOwnerAsks:
		return ScopeOwnerAsks, nil
	case ScopeErrorReport:
		return ScopeErrorReport, nil
	}
	return "", ErrBadScope
}

// Create implements Store. The token row and its audit row are one
// transaction: a token is never live without its "created" record.
//
// 🔴 IT TAKES THE OWNER'S CREDENTIALS LOCK, THEN RE-READS disabled_at, BEFORE
// INSERTING. Every revoke-them-all path (a disable, a password reset) takes the
// same lock (users.LockCredentialsTx), so a mint racing a disable either
// commits first and is revoked by it, or waits for it and is refused
// ErrUserDisabled — never a token inserted after the revoke ran that comes
// back on re-enable (TestAMintRacingADisableNeverSurvivesIt).
//
// 🔴 AND THE SESSION CUTOFF, UNDER THE SAME LOCK. A password reset revokes the
// tokens but leaves the user enabled, so disabled_at alone let a mint queued
// behind a reset insert a live token. The minting session's iat is compared
// with users.sessions_not_before by the session tier's own rule (at or before
// the cutoff's second is refused): a session the reset ended cannot mint, and
// the session the reset signs in can (TestAMintQueuedBehindAResetIsRefused).
func (s *PGStore) Create(ctx context.Context, name string, sessionIssuedAt int64, scope string) (string, Token, error) {
	p, err := user(ctx)
	if err != nil {
		return "", Token{}, err
	}
	if name, err = CleanName(name); err != nil {
		return "", Token{}, err
	}
	if scope, err = CleanScope(scope); err != nil {
		return "", Token{}, err
	}
	tok, err := New()
	if err != nil {
		return "", Token{}, err
	}
	var t Token
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := users.LockCredentialsTx(ctx, tx, p.UserID); err != nil {
			return err
		}
		var disabled bool
		var cutoff *time.Time
		// The user's own row: 0009's self_read policy shows it to its owner.
		if err := tx.QueryRow(ctx, `SELECT disabled_at IS NOT NULL, sessions_not_before FROM users WHERE id = $1`,
			p.UserID).Scan(&disabled, &cutoff); err != nil {
			return err
		}
		if disabled {
			return ErrUserDisabled
		}
		if sessionIssuedAt > 0 && cutoff != nil && sessionIssuedAt <= cutoff.Unix() {
			return ErrSessionEnded
		}
		var err error
		t, err = scan(tx.QueryRow(ctx, `INSERT INTO api_tokens (user_id, name, token_hash, scope)
			VALUES ($1, $2, $3, $4) RETURNING `+cols, p.UserID, name, Hash(tok), scope))
		if err != nil {
			return err
		}
		return audit(ctx, tx, p, "api_token.create", t.ID, map[string]any{"name": t.Name, "scope": t.Scope})
	})
	if err != nil {
		return "", Token{}, err
	}
	return tok, t, nil
}

// ApprovedMint is one key a machine requested and its owner approved on their
// phone (internal/api token_request.go): what CreateApproved mints.
type ApprovedMint struct {
	// Name is the key's label (CleanName).
	Name string
	// Scope must be PhoneApprovable.
	Scope string
	// For is the machine the key is for: its mirror host name, stored as
	// api_tokens.approved_for and shown on the access keys page.
	For string
	// MirrorToken is the id of the mirror token that requested it: revoking
	// that token revokes the key (migration 0219's trigger). It must be live
	// and the owner's when the key is minted.
	MirrorToken int64
	// Via is how the owner approved it: ApprovedViaPhone or ApprovedViaPasskey.
	Via string
	// Request is the request's id, written on the audit rows.
	Request int64
	// ApprovedAt is when the owner confirmed it: an approval at or before the
	// owner's session cutoff (a Sign out everywhere, a password reset since)
	// is refused ErrSessionEnded.
	ApprovedAt time.Time
	// ReadOfficer and QueueOfficer are an officer-relay key's two officers
	// (both required, and different, for that scope); an officer-items-read
	// key names ReadOfficer only; both empty for any other.
	ReadOfficer, QueueOfficer string
}

// ApprovedMinter is the store's mint of a phone-approved key. It is not part
// of Store: only internal/api's collect route calls it.
type ApprovedMinter interface {
	CreateApproved(ctx context.Context, m ApprovedMint) (string, Token, error)
}

var _ ApprovedMinter = (*PGStore)(nil)

// RequestObject is the audit_log `object` a key request's rows carry.
func RequestObject(id int64) string { return "api_token_request:" + strconv.FormatInt(id, 10) }

// CreateApproved mints the key m describes for ctx's user — the moment its
// requester collects it — and returns it ONCE. Only its sha256 is stored, as
// for every key. The token row, its "created" audit row and the request's
// "collected" row are one transaction.
//
// 🔴 THE SCOPE IS CHECKED AGAIN HERE (PhoneApprovable), whatever the caller
// checked: a full-access key is never minted by this path. Then the same
// lock and the same refusals as Create: a disabled owner (ErrUserDisabled),
// and an approval at or before the owner's session cutoff (ErrSessionEnded) —
// a Sign out everywhere after the Confirm ends what it approved.
func (s *PGStore) CreateApproved(ctx context.Context, m ApprovedMint) (string, Token, error) {
	p, err := user(ctx)
	if err != nil {
		return "", Token{}, err
	}
	if !PhoneApprovable(m.Scope) {
		return "", Token{}, ErrNotPhoneApprovable
	}
	name, err := CleanName(m.Name)
	if err != nil {
		return "", Token{}, err
	}
	host := strings.TrimSpace(m.For)
	if host == "" || m.ApprovedAt.IsZero() || m.MirrorToken <= 0 || (m.Via != ApprovedViaPhone && m.Via != ApprovedViaPasskey) {
		return "", Token{}, errors.New("apitokens: an approved key names its machine, its mirror token, how and when it was approved")
	}
	// 🔴 AN OFFICER-RELAY KEY NAMES ITS TWO OFFICERS, AND NO OTHER KEY NAMES
	// ANY (api_tokens_relay_officers is the wall behind this).
	// An officer-items-read key names its ONE read officer and no queue
	// officer (the same CHECK, widened by 0250).
	var read, queue any
	switch {
	case m.Scope == ScopeOfficerRelay:
		if err := RelayOfficersRefusal(m.ReadOfficer, m.QueueOfficer); err != nil {
			return "", Token{}, err
		}
		read, queue = m.ReadOfficer, m.QueueOfficer
	case m.Scope == ScopeOfficerItemsRead:
		if err := ItemsReadOfficerRefusal(m.ReadOfficer, m.QueueOfficer); err != nil {
			return "", Token{}, err
		}
		read = m.ReadOfficer
	case m.ReadOfficer != "" || m.QueueOfficer != "":
		return "", Token{}, ErrRelayOfficers
	}
	tok, err := New()
	if err != nil {
		return "", Token{}, err
	}
	var t Token
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := users.LockCredentialsTx(ctx, tx, p.UserID); err != nil {
			return err
		}
		var disabled bool
		var cutoff *time.Time
		if err := tx.QueryRow(ctx, `SELECT disabled_at IS NOT NULL, sessions_not_before FROM users WHERE id = $1`,
			p.UserID).Scan(&disabled, &cutoff); err != nil {
			return err
		}
		if disabled {
			return ErrUserDisabled
		}
		if cutoff != nil && m.ApprovedAt.Unix() <= cutoff.Unix() {
			// The session tier's own rule: at or before the cutoff's second.
			return ErrSessionEnded
		}
		// 🔴 THE REQUESTING MIRROR TOKEN, LIVE, AND HELD (FOR SHARE) until this
		// commits: a revoke racing the mint waits for it, and its trigger then
		// revokes this key too; a token revoked first mints nothing.
		var held int64
		err := tx.QueryRow(ctx, `SELECT id FROM mirror_tokens WHERE id = $1 AND owner_id = $2 AND revoked_at IS NULL
			FOR SHARE`, m.MirrorToken, p.UserID).Scan(&held)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMachineRevoked
		}
		if err != nil {
			return err
		}
		t, err = scan(tx.QueryRow(ctx, `INSERT INTO api_tokens (user_id, name, token_hash, scope, approved_for, approved_via, approved_mirror_token_id,
				relay_read_officer, relay_queue_officer)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING `+cols, p.UserID, name, Hash(tok), m.Scope, host, m.Via, m.MirrorToken, read, queue))
		if err != nil {
			return err
		}
		if err := audit(ctx, tx, p, "api_token.create", t.ID, map[string]any{"name": t.Name, "scope": t.Scope,
			"approved_for": host, "request": m.Request}); err != nil {
			return err
		}
		return users.AuditTx(ctx, tx, users.Actor{UserID: p.UserID, Via: p.Via}, "api_token_request.collected",
			RequestObject(m.Request), map[string]any{"token": t.ID, "host": host, "scope": t.Scope})
	})
	if err != nil {
		return "", Token{}, err
	}
	return tok, t, nil
}

// List implements Store.
func (s *PGStore) List(ctx context.Context) ([]Token, error) {
	p, err := user(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM api_tokens WHERE user_id = $1
		ORDER BY created_at DESC, id DESC`, p.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		t, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Revoke implements Store.
func (s *PGStore) Revoke(ctx context.Context, id int64) (found, wasLive bool, err error) {
	p, err := user(ctx)
	if err != nil {
		return false, false, err
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// The credentials lock FIRST (users.LockCredentialsTx's order rule):
		// this transaction locks a token row and then its audit row needs FOR
		// KEY SHARE on the user's row — the reverse of a disable, which holds
		// the user's row and then wants the token rows. Unordered, an admin
		// revoking their own token deadlocked against their own disable
		// (TestCredentialWritersNeverDeadlock).
		if err := users.LockCredentialsTx(ctx, tx, p.UserID); err != nil {
			return err
		}
		var revoked *time.Time
		var name string
		err := tx.QueryRow(ctx, `SELECT revoked_at, name FROM api_tokens WHERE id = $1 AND user_id = $2 FOR UPDATE`,
			id, p.UserID).Scan(&revoked, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if revoked != nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		wasLive = true
		return audit(ctx, tx, p, "api_token.revoke", id, map[string]any{"name": name})
	})
	if err != nil {
		return false, false, err
	}
	return found, wasLive, nil
}

func (s *PGStore) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Object is the audit_log `object` a token's rows carry.
func Object(id int64) string { return "api_token:" + strconv.FormatInt(id, 10) }

// audit appends one audit_log row as p inside tx, through the users package's
// writer (users.AuditTx). 0009's self_append policy: a user appends only rows
// naming itself. The detail never carries the token or its hash — only the
// label.
func audit(ctx context.Context, tx pgx.Tx, p authz.Principal, action string, id int64, detail map[string]any) error {
	return users.AuditTx(ctx, tx, users.Actor{UserID: p.UserID, Via: p.Via}, action, Object(id), detail)
}
