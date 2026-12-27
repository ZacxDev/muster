// Package pages is shareable pages (migration 0116; docs/pages.md, design
// docs/design/pages.md): a page an agent writes for its owner, its immutable
// versions, the share links that let someone without a muster account open it,
// and what those viewers send back.
//
// 🔴 THIS PACKAGE IMPORTS NOTHING OF internal/api OR internal/ui. It is the
// model (spec, validation, limits), the store and the renderer (the content
// document, the shell, the SDK). The routes, tools and the owner's approval
// live in internal/api as a thin layer over Store, so serving could move to a
// separate host later without touching this package (the design's "core, not
// a plugin").
//
// 🔴 PAGE CONTENT IS UNTRUSTED, WHOEVER RENDERS IT. Blocks are an agent's
// words and script; responses are a stranger's. The content document is
// served with ContentHeaders (an opaque origin by HTTP header, no network),
// and what muster itself draws from either is HTML-escaped.
package pages

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// The limits (docs/design/pages.md#limits-and-quotas). Vars where a test
// lowers them.
const (
	// MaxVersionBytes bounds one version's blocks as JSON (0116's CHECK). A
	// review of MaxReviewItems items at a real page's density fits it with
	// room to spare (TestARealisticReviewFitsAVersion).
	MaxVersionBytes = 512 << 10
	// MaxBlocksInputBytes bounds the blocks as a REQUEST carries them, before
	// they are parsed (Parse): twice MaxVersionBytes, because the caller's
	// encoder is not Go's. The stored size is Go's re-encoding (Validate),
	// which writes non-ASCII as raw UTF-8 but escapes <, > and & as \u003c (6
	// bytes each), so JavaScript's JSON.stringify, which escapes less, is no
	// larger than the stored form for well-formed text. An encoder that writes
	// non-ASCII as \uXXXX (Python's json.dumps default) can be larger: at
	// worst 3x, a 2-byte UTF-8 letter as a 6-byte escape (measured: "é" is 2
	// bytes in Go's encoding and 6 in Python's; an emoji 4 and 12, a surrogate
	// pair; "<" 6 in Go's and 1 in Python's and JSON.stringify's). Base64
	// data: URIs are ASCII and the same size in every encoder, so a page of
	// inline screenshots is ~1x. Past this the blocks are refused unread with
	// the page's own error ("larger than 512 KiB"). Every MCP hop's body
	// bound is derived from it (mirror.MaxMCPRequestBytes).
	MaxBlocksInputBytes = 2 * MaxVersionBytes
	// MaxBlocks bounds a version's block count.
	MaxBlocks = 100
	// MaxHTMLBytes bounds one html block.
	MaxHTMLBytes = 256 << 10
	// MaxMarkdownBytes bounds one markdown block.
	MaxMarkdownBytes = 64 << 10
	// MaxSubmitBytes bounds a submit's data as JSON.
	MaxSubmitBytes = 32 << 10
	// MaxReviewSubmitBytes bounds a REVIEW's submit (review.go) instead,
	// derived from its worst case: MaxReviewItems decisions, each a Change
	// with a 64-character id and a note of MaxReviewNoteRunes runes of THREE
	// bytes (CJK). A four-byte rune (an emoji) is two of the note box's
	// maxlength units, so a note typed in the page is at most 4000 bytes of
	// them too; a hand-made Save of 2000 emoji per note passes the cap and is
	// refused. Plus each decision's JSON framing
	// (reviewDecisionFraming, a rank included), rounded up to the next 64
	// KiB: 1216 KiB. For printable text the largest cases, every item ranked
	// in one group, measure 1,222,907 bytes (CJK) and 822,907 (two-byte
	// letters) (TestTheLargestReviewSubmitFitsItsCap). A control character
	// escapes larger in JSON (six bytes, \u0001), so notes of them can pass
	// the cap: that fails safe, as the Save is refused naming it. Every other component keeps
	// MaxSubmitBytes. 0193 widens the data column's CHECK to match.
	MaxReviewSubmitBytes = (MaxReviewItems*(64+3*MaxReviewNoteRunes+reviewDecisionFraming) + 64<<10 - 1) / (64 << 10) * (64 << 10)
	// reviewDecisionFraming is one decision's JSON beyond its id and note
	// text, rounded up: {"id":"","decision":"change","note":"","rank":200},
	// is 52 bytes (41 without the rank).
	reviewDecisionFraming = 56
	// MaxTitleRunes bounds a page's title (0116's CHECK).
	MaxTitleRunes = 200
	// MaxSummaryRunes bounds a version's summary (0263's CHECK).
	MaxSummaryRunes = 200
)

// DefaultUploadBytesPerPage bounds the files one page may hold in all
// (MUSTER_PAGES_UPLOAD_BYTES overrides it): 500 MiB.
const DefaultUploadBytesPerPage int64 = 500 << 20

var (
	// MaxVersionsPerPage bounds a NORMAL page's versions: 100, and its next
	// is refused (ErrTooMany). At worst 100 × MaxVersionBytes (50 MiB of
	// blocks) a page.
	MaxVersionsPerPage = 100
	// MaxRollingVersions is what a ROLLING page keeps (Creator.RollingVersions,
	// or any page an owner published to over the API: Store
	// .AddVersionAsOwner): its newest 1000, dropping the oldest version
	// nothing references instead of refusing the next (rollingDrop). At worst
	// 1000 × MaxVersionBytes (500 MiB of blocks) a page; MaxPagesPerOwner
	// bounds an owner's pages of either kind. A real version is a few KiB.
	// No screen draws them all at once: VersionListLimit.
	MaxRollingVersions = 1000
	// VersionListLimit is how many of a page's versions a list shows before
	// the rest: the owner's screens draw the newest VersionListLimit and fold
	// the older ones behind a "Show N older" control (every version stays
	// reachable there, Make current included); page_get lists the newest
	// VersionListLimit and the current one, with the page's total. Store
	// .Versions itself returns every version.
	VersionListLimit = 50
	// MaxPagesPerOwner bounds an owner's pages.
	MaxPagesPerOwner = 200
	// MaxOpenLinksPerPage bounds a page's pending and live links together.
	MaxOpenLinksPerPage = 10
	// MaxResponsesPerLink bounds what one link may record, uploads included.
	// The link caps here (this, MaxResponseBytesPerLink, MaxUploadsPerLink)
	// are a share link's only: the owner's own responses from their view
	// count toward none and are stopped by none (insertResponse).
	MaxResponsesPerLink = 1000
	// MaxResponseBytesPerLink bounds the bytes one link's submits may hold in
	// all (their data as JSON text): 64 MiB. A
	// review's Save may be MaxReviewSubmitBytes (1216 KiB), and
	// MaxResponsesPerLink of those would be 1.2 GiB from one stranger's
	// link; 64 MiB is 53 worst-case Saves, or thousands of real ones (a
	// 200-item review's decisions with a few notes are a few KiB), and no
	// other component can reach it (1000 × 32 KiB is 31 MiB).
	MaxResponseBytesPerLink int64 = 64 << 20
	// MaxUploadsPerLink bounds the files one link may record.
	MaxUploadsPerLink = 50
)

// CapWords is a byte bound as a refusal names it: "64 MiB" for whole MiB,
// else whole KiB ("20 KiB").
func CapWords(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return strconv.FormatInt(n>>20, 10) + " MiB"
	}
	return strconv.FormatInt(n>>10, 10) + " KiB"
}

// The errors a caller turns into words. Every "not yours" reads as
// ErrNotFound, exactly as a missing id.
var (
	ErrNotFound = errors.New("pages: no such page")
	// ErrLinkNotFound is a link that is unknown, not live, or expired: one
	// answer for all of them.
	ErrLinkNotFound = errors.New("pages: no such link")
	ErrInvalid      = errors.New("pages: invalid")
	// ErrTooMany is a cap reached (pages, versions, links, responses).
	ErrTooMany = errors.New("pages: too many")
	// ErrNotPending is a decision on a link that is no longer pending.
	ErrNotPending = errors.New("pages: that link is no longer waiting for a decision")
	// ErrLinkUnreadable is a page's reusable link whose sealed token does not
	// open (the server's key changed): it still serves, but its address cannot
	// be shown again — make a new link (RotateShareLink).
	ErrLinkUnreadable = errors.New("pages: this page's link can no longer be shown (the server's encryption key changed); make a new link")
	// ErrClosing is a new link asked of a page whose delete has begun
	// (CloseLinks ran): it gets none — press Delete again to finish it.
	ErrClosing = errors.New("pages: this page is being deleted; it takes no new link")
	// ErrLinkDataFull is a submit that would take its link past
	// MaxResponseBytesPerLink of stored responses.
	ErrLinkDataFull = errors.New("pages: this link holds as much as it may")
	// ErrResponseTooLarge is a response its stored form is too large to keep
	// (the data column's CHECK), whatever its JSON text's size.
	ErrResponseTooLarge = errors.New("pages: response too large")
	// ErrStaleVersion is an owner's publish whose expected current version
	// (OwnerPublish.IfVersion) is not the page's current one, read under the
	// page row's lock: nothing was written. A *StaleVersionError carries the
	// current version.
	ErrStaleVersion = errors.New("pages: the page's current version is not the one expected")
)

// StaleVersionError is ErrStaleVersion with the page's current version.
type StaleVersionError struct{ Current int }

func (e *StaleVersionError) Error() string {
	return ErrStaleVersion.Error() + ": it is version " + strconv.Itoa(e.Current)
}

// Is makes errors.Is(err, ErrStaleVersion) hold.
func (e *StaleVersionError) Is(target error) bool { return target == ErrStaleVersion }

// OwnerPublish is how an OWNER's script publishes a version
// (Store.AddVersionAsOwner).
type OwnerPublish struct {
	// By is the version's created_by: where it came from, as the owner reads
	// it ("API (token nightly-report)").
	By string
	// IfVersion, when set, is the version the caller expects to be current:
	// any other refuses the publish with a *StaleVersionError, checked under
	// the page row's lock.
	IfVersion *int
	// Summary is the version's, as WithSummary: nil keeps the current one.
	Summary *string
	// Cover is the version's, as WithCover: nil keeps the current one.
	Cover *string
	// Preview is the page's, as WithPreview, and PreviewVideo the version's,
	// as WithPreviewVideo: nil keeps the current one.
	Preview      *string
	PreviewVideo *PreviewVideo
	// CurrentBlocks publishes the current version's blocks again, as
	// WithCurrentBlocks.
	CurrentBlocks bool
}

// VersionOption is an optional part of a new version (Store.Create,
// Store.AddVersion).
type VersionOption func(*versionExtras)

type versionExtras struct {
	summary, cover, preview *string
	video                   *PreviewVideo
	currentBlocks           bool
	embeds                  map[int64]bool
}

// WithSummary sets the version's summary (CleanSummary's output); "" is none.
// nil, like no option at all, keeps the page's current version's.
func WithSummary(s *string) VersionOption {
	return func(x *versionExtras) { x.summary = s }
}

// WithCover sets the version's cover: the id of one of the page's own image
// assets, which an embed of the page and its link preview show; "" is none.
// nil, like no option at all, keeps the page's current version's.
func WithCover(id *string) VersionOption {
	return func(x *versionExtras) { x.cover = id }
}

// WithPreview sets, with the version, what the PAGE's link preview is made of
// (CleanPreview's output), for this version and every other. nil, like no
// option at all, leaves it.
func WithPreview(p *string) VersionOption {
	return func(x *versionExtras) { x.preview = p }
}

// WithPreviewVideo sets the version's preview video: one of the page's own MP4
// assets, with the size the caller read from the file; a zero one is none.
// nil, like no option at all, keeps the page's current version's.
func WithPreviewVideo(v *PreviewVideo) VersionOption {
	return func(x *versionExtras) { x.video = v }
}

// WithCurrentBlocks makes the version of the blocks that are current when it
// is written, read under the page row's lock: the blocks and size given beside
// it are ignored. They were checked when they were published, and are not
// again: a page block vouched for then (WithEmbeddable) stays.
func WithCurrentBlocks() VersionOption {
	return func(x *versionExtras) { x.currentBlocks = true }
}

// WithEmbeddable lets the version's page blocks name pages ids beside the
// ones its creator made: what the caller has checked its writer may read
// (internal/api: the chief, by page_get's own rule).
func WithEmbeddable(ids []int64) VersionOption {
	return func(x *versionExtras) {
		x.embeds = map[int64]bool{}
		for _, id := range ids {
			x.embeds[id] = true
		}
	}
}

// extrasOf is what opts give.
func extrasOf(opts []VersionOption) versionExtras {
	var x versionExtras
	for _, o := range opts {
		o(&x)
	}
	return x
}

// CleanCover reads a cover as its author writes one — asset:<id>, the ref
// page_asset_upload returned, or the bare id — and returns the id, "" for
// none. That it is an image of the page's own is the store's check.
func CleanCover(s string) (string, error) { return cleanAssetRef("cover", "images", s) }

// cleanAssetRef is field's asset as its author names it, for a field that
// takes one of the page's own kind.
func cleanAssetRef(field, kind, s string) (string, error) {
	if s = strings.TrimSpace(s); s == "" {
		return "", nil
	}
	id := strings.TrimPrefix(s, AssetScheme)
	if !galleryAssetPattern.MatchString(AssetScheme + id) {
		return "", invalid("%s %q is not an asset reference (asset:<id>, one of the page's own %s)", field, cutRunes(s, 40), kind)
	}
	return id, nil
}

// Creator is who made a page, and so who a tool may act on it as: a
// dispatched agent (AgentID) or a mirrored session's HOST (MirrorHost — what a
// mirror token proves; the session id is the caller's claim). Exactly one is
// set. Label is the name the owner sees.
type Creator struct {
	AgentID    int64
	MirrorHost string
	// MirrorSession is the mirrored session the page was made from — the
	// caller's Claude Code session id (or opencode key), what the mirror
	// MCP request bound to — recorded at create (0152) so the owner can open
	// that session from the page. "" for an agent's page, and for a page
	// made before it was recorded. It identifies; it never scopes: a tool
	// acts on its HOST's pages (creatorClause), as before.
	MirrorSession string
	// MirrorTmuxSession and MirrorWindow are the tmux session name and window
	// id (@N) the mirrored session ran in when it made the page (0162), as its
	// host listed it: what the window's session view lists its pages by, so
	// a new session in the same window (a /clear, a restart, a resume) keeps
	// them. Both "" for an agent's page, a caller with no window, and a page
	// made before they were recorded. Like MirrorSession, they identify and
	// never scope a tool.
	MirrorTmuxSession string
	MirrorWindow      string
	Label             string
	// ByUser is the PERSON who started the team agent that makes a TEAM's
	// page (migration 0165: pages.created_by_user), recorded at create so
	// only they manage it (MayManage). 0 for a person's own page — its owner
	// is its creator, and the database blanks it — and for a team agent
	// whose starter is not recorded. It identifies; it never scopes a tool.
	ByUser int64
	// RollingVersions, at Create, makes the page a ROLLING one
	// (pages.rolling_versions, migration 0166): past MaxRollingVersions, a
	// new version drops the oldest version nothing references (RollingDrop)
	// instead of being refused, so the page never fills and its id and links
	// never change. Set at Create only by the scheduled host job runner
	// (internal/api hostjobs.go) for the page it makes for a job; an owner's
	// publish over the API makes a page rolling later (AddVersionAsOwner).
	// Every other page keeps the cap.
	RollingVersions bool
	// APITokenID is the owner-asks key that made the page (migration 0226:
	// pages.api_token_id), the third kind of creator beside an agent and a
	// mirrored host. As a scope (creatorClause) it reaches only that key's
	// pages. Set ONLY by internal/api token_asks.go, from the authenticated
	// key.
	APITokenID int64
	// AsOwner is the page OWNER acting over their own API (a personal token:
	// internal/api page_asset_api.go, POST /api/pages/{id}/assets) — not a
	// creator. As a scope (creatorClause) it reaches the pages that owner
	// owns, whoever made them, and ONLY when no creator is named: a Creator
	// with any creator field set is scoped to that creator, AsOwner or not.
	// It is never Valid, so no page is ever created by it. Set ONLY from an
	// authenticated personal token's user.
	AsOwner int64
}

// Valid reports whether c names exactly one creator.
func (c Creator) Valid() bool {
	n := 0
	for _, set := range []bool{c.AgentID > 0, c.MirrorHost != "", c.APITokenID > 0} {
		if set {
			n++
		}
	}
	return n == 1
}

// SessionRef names ONE session whose pages are listed (Store.SessionPages): a
// dispatched agent (AgentID), or a mirrored WINDOW on its host — MirrorHost,
// the window (MirrorTmuxSession and MirrorWindow: what Creator recorded at
// create, 0162) and the session keys it runs now (MirrorSessions:
// Creator.MirrorSession, mirror.Window.MCPCallerKeys). A window's pages are
// the ones made IN it, whichever Claude session made them (a /clear, a
// restart, a resume start a new one), and the ones its sessions now made
// wherever they ran.
//
// 🔴 A MIRRORED WINDOW IS MATCHED BY ITS WINDOW OR ITS SESSIONS, NEVER BY ITS
// HOST ALONE: a host's every window would otherwise list every page any of
// them made. So a page made before 0152 recorded the session (mirror_session
// and the window both NULL) is listed for no window (docs/pages.md).
type SessionRef struct {
	AgentID           int64
	MirrorHost        string
	MirrorTmuxSession string
	MirrorWindow      string
	MirrorSessions    []string
}

// window reports whether s names a whole tmux window.
func (s SessionRef) window() bool { return s.MirrorTmuxSession != "" && s.MirrorWindow != "" }

// Valid reports whether s names exactly one session: an agent, or a host with
// a window or at least one session key.
func (s SessionRef) Valid() bool {
	if s.AgentID > 0 {
		return s.MirrorHost == "" && len(s.MirrorSessions) == 0 && !s.window() && s.MirrorWindow == "" && s.MirrorTmuxSession == ""
	}
	if s.MirrorHost == "" {
		return false
	}
	if s.window() {
		return true
	}
	for _, k := range s.MirrorSessions {
		if k != "" {
			return true
		}
	}
	return false
}

// Page is one page.
type Page struct {
	ID             int64
	OwnerID        int64
	Title          string
	CurrentVersion int
	Creator        Creator
	// CreatorInTeam: the page's recorded creator (Creator.ByUser) is a
	// member of its owner team NOW (0165's muster_is_team_member, read with
	// the page). False when there is no creator, and on a person's own page.
	CreatorInTeam bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// Preview is what its share link's preview is made of: "" a picture from
	// the page, PreviewTitle nothing from it. 🔴 THE PAGE'S, NOT A VERSION'S:
	// whoever turned the picture off meant every version, so a rollback to one
	// from before must not show it.
	Preview string
}

// MayManage reports whether p may MANAGE page pg: delete it, change its
// current version, revoke a link or make a new one. The page's owner (a
// person on their own page; a team's agent, the team acting principal, on
// the team's), the system scope, and — on a TEAM's page — the person who
// started the agent that made it (Creator.ByUser) while they are a member of
// the team, or, when the page records no such person OR that person has left
// the team (CreatorInTeam false), any manager of the team (else nobody could
// ever delete it). Every other member views and responds, and shares
// (Share), but manages nothing — except that a manager may always revoke a
// link (MayRevoke).
//
// 🔴 THE SAME RULE AS THE DATABASE'S muster_page_manager (migration 0165),
// which holds every statement to it; this copy decides what the screen draws
// and which routes refuse with words (internal/api teamPageRoutes).
// TestMayManageMatchesTheDatabase pins the two together.
func MayManage(pg Page, p authz.Principal) bool {
	if p.All() || (p.UserID > 0 && pg.OwnerID == p.UserID) {
		return true
	}
	role, member := p.TeamScope().RoleIn(pg.OwnerID)
	if !member {
		return false
	}
	if pg.Creator.ByUser > 0 && pg.CreatorInTeam {
		return pg.Creator.ByUser == p.UserID
	}
	return role.AtLeast(authz.TeamManager)
}

// MayRevoke reports whether p may REVOKE a link of page pg: whoever may
// manage it (MayManage), and ANY manager of its team, even while its creator
// is present (operator decision: a mistaken Share is undone at once). 0165's
// page_links_team_guard is the same rule in the database.
func MayRevoke(pg Page, p authz.Principal) bool {
	if MayManage(pg, p) {
		return true
	}
	role, member := p.TeamScope().RoleIn(pg.OwnerID)
	return member && role.AtLeast(authz.TeamManager)
}

// Summary is a page as a list shows it: the page and its counts.
type Summary struct {
	Page
	Versions  int
	LiveLinks int
	Pending   int
	Responses int
	// Line is the current version's summary, "" for none.
	Line string
}

// Version is one immutable version of a page.
type Version struct {
	ID      int64
	PageID  int64
	Version int
	Title   string
	// Summary is the one line its author wrote for a share link's preview
	// (preview.go), "" for none. 🔴 It is PUBLIC: chat apps copy it.
	Summary string
	// Cover is the id of the page's own image asset that stands for it, in an
	// embed (embed.go) and in a share link's preview (preview.go), "" for
	// none. 🔴 PUBLIC while the page has a live link.
	Cover string
	// Preview is the PAGE's (Page.Preview) as it was when this was read: one
	// read gives both, so a preview is never made of a version and another
	// moment's choice.
	Preview string
	// PreviewVideo is the video its author picked for that preview.
	PreviewVideo PreviewVideo
	Blocks       []Block
	SizeBytes    int
	CreatedBy    string
	CreatedAt    time.Time
}

// LinkState is a share link's state.
type LinkState string

const (
	// LinkPending: an agent asked; the owner has not decided. Serves nothing.
	LinkPending LinkState = "pending"
	// LinkLive: approved (or minted by the owner). Serves the current version.
	LinkLive LinkState = "live"
	// LinkDenied: the owner said no. Serves nothing, ever.
	LinkDenied LinkState = "denied"
	// LinkRevoked: was live, and was revoked. Serves nothing, ever.
	LinkRevoked LinkState = "revoked"
)

// Link is one share link.
//
// 🔴 ITS TOKEN IS NOT STORED IN THE CLEAR. Token is set only on the Link
// CreateLink returns — for a hash-only link the one moment the token exists
// outside a request — on the Link LinkByToken returns (the presented token,
// already matched), and on a REUSABLE link ShareLink, RotateShareLink or
// ShareLinks returns (opened from its sealed copy, seal.go); every other read
// leaves it "". TokenSHA256 is the lookup key.
type Link struct {
	ID          int64
	OwnerID     int64
	PageID      int64
	Token       string
	TokenSHA256 string
	State       LinkState
	AskID       int64
	RequestedBy string
	// Reusable: the page's one link the owner's Share hands out every time
	// (migration 0135). Its token is kept sealed while it is live, so
	// ShareLink can show the address again; a link that is not reusable is
	// hash-only, and its address was shown once.
	Reusable bool
	// ByAgent: an agent made it (its request), not the owner.
	ByAgent   bool
	CreatedAt time.Time
	DecidedAt *time.Time
}

// Label is a link's short, non-secret name for its owner: when it was made
// and the first 8 hex digits of its token's hash ("created 2026-11-11 14:02
// UTC · 3fa9c2e1"). The hash prefix tells two links apart; it is no part of
// the token and opens nothing.
func (l Link) Label() string {
	h := l.TokenSHA256
	if len(h) > 8 {
		h = h[:8]
	}
	return "created " + l.CreatedAt.UTC().Format("2006-01-02 15:04") + " UTC · " + h
}

// ResponseKind is what a response is.
type ResponseKind string

const (
	// KindSubmit is a component's (or custom script's) submit: Data.
	KindSubmit ResponseKind = "submit"
	// KindUpload is a file: UploadPublicID names the uploads row.
	KindUpload ResponseKind = "upload"
	// KindFeedback is a message from the page viewer's former Feedback pill
	// (migration 0191; the pill and its routes are gone): Data is
	// {"text": "<the message>"}, component "__feedback". Nothing records one
	// any more; rows already stored stay readable (DescribeFeedback) and
	// outside the form's response cap (linkCapsLocked).
	KindFeedback ResponseKind = "feedback"
)

// Response is one thing a viewer — or the page's owner — sent.
type Response struct {
	ID     int64
	PageID int64
	// LinkID is the link it came through; 0 for the owner's (ByOwner).
	LinkID int64
	// ByOwner: the page's owner sent it from their own view of the page,
	// signed in (migration 0152), not a viewer through a link.
	ByOwner bool
	// ResponderUser is WHO sent an owner-view response (ByOwner): the
	// signed-in person — the owner on their own page, the member on a team's
	// (migration 0165: page_responses.responder_user, forced to the caller by
	// the database, never what the statement wrote). 0 for a link's response.
	ResponderUser  int64
	Version        int
	Component      string
	Kind           ResponseKind
	Data           []byte // JSON; "{}" for an upload
	UploadPublicID string
	CreatedAt      time.Time
}

// --- the token -------------------------------------------------------------

// tokenBytes is a link token's entropy: 256 bits.
const tokenBytes = 32

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// NewToken is a fresh link token: 32 random bytes, base64url without padding
// (43 characters).
func NewToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// TokenShapeOK reports whether s is shaped like a link token. A request whose
// token is not is refused before any lookup.
func TokenShapeOK(s string) bool { return tokenPattern.MatchString(s) }

// TokenHash is the lookup key of token: its sha256, lower-case hex.
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// LinkPath is the shell's path for token.
func LinkPath(token string) string { return SharePrefix + token }

// SharePrefix begins every share-link path (the shell, its content and its two
// writes). The access log writes it as SharePrefix + "[redacted]".
const SharePrefix = "/s/"
