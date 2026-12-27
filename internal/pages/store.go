package pages

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
)

// Store is the pages tables (migration 0116).
//
// 🔴 EVERY METHOD BUT LinkByToken RUNS UNDER THE CALLER'S PRINCIPAL. The
// tables are under FORCE row-level security, so a request reads and writes
// only its own user's rows — and, since 0165, a member reads the pages of the
// teams on their door and writes them only as its guards allow (answering,
// sharing, deciding a share card; managing is the creator's). A new page's
// owner is the principal's user (owner_id's default), never a parameter; a
// link or response names its PAGE's owner, read under the page row's lock.
// Another owner's page reads exactly as a missing one (ErrNotFound).
//
// 🔴 THE "…For" METHODS ARE ALSO SCOPED TO A CREATOR: a tool acts only on the
// pages its caller made (Creator), and another creator's page — the same
// owner's included — reads as missing.
type Store interface {
	// Create makes a page with version 1. ErrTooMany past MaxPagesPerOwner.
	Create(ctx context.Context, c Creator, title string, blocks []Block, size int, opts ...VersionOption) (Page, Version, error)
	// AddVersion adds the next version of c's page id and makes it current.
	// ErrTooMany past MaxVersionsPerPage. A title of "", and each option not
	// given, keep the ones of the version that was current (as every publish
	// does), read under the page row's lock.
	AddVersion(ctx context.Context, c Creator, id int64, title string, blocks []Block, size int, opts ...VersionOption) (Page, Version, error)
	// AddVersionAsOwner adds the next version of page id, which the CALLER
	// OWNS (owner_id is the principal's user: a team's page, or another
	// person's, is ErrNotFound), and makes it current — a script of the
	// owner's holding their personal token, which is no creator. A title of
	// "" keeps the current version's. Under the page row's lock it checks
	// o.IfVersion (*StaleVersionError); then, ALWAYS, it makes the page
	// rolling for good and drops its oldest unreferenced version at
	// MaxRollingVersions (rollingDrop) — ErrTooMany only when every older
	// version is referenced.
	AddVersionAsOwner(ctx context.Context, id int64, title string, blocks []Block, size int, o OwnerPublish) (Page, Version, error)
	// PublishOfficerPage publishes OFFICER officer's one page as its
	// instance c, run as the officer's owner (officer.go): created on the
	// first call, a new version on every later one, whichever instance
	// calls. Rolling: never ErrTooMany at the version cap unless every older
	// version is referenced.
	PublishOfficerPage(ctx context.Context, c Creator, officer, title string, blocks []Block, size int) (Page, Version, bool, error)
	// OfficerPage is officer's page of owner, as the caller reads it.
	OfficerPage(ctx context.Context, owner int64, officer string) (Page, error)
	// PageFor is c's page id.
	PageFor(ctx context.Context, c Creator, id int64) (Page, error)
	// PagesFor is c's pages, newest activity first.
	PagesFor(ctx context.Context, c Creator) ([]Summary, error)
	// Page is the caller's page id (any creator's).
	Page(ctx context.Context, id int64) (Page, error)
	// Pages is the caller's pages, newest activity first.
	Pages(ctx context.Context) ([]Summary, error)
	// TitleSearch is the caller's pages (those Pages lists) whose title holds
	// text, newest activity first, at most limit.
	TitleSearch(ctx context.Context, text string, limit int) ([]Page, error)
	// Waiting is which of pages ids (those the caller reads; any other id
	// is simply absent) are WAITING on the reader at their CURRENT version
	// (PGStore.Waiting's rule): a component that must be answered has no response at
	// that version, or none of its answerable components has any. A page
	// whose only interactive content is an html block is never in it: its
	// script's sends cannot be matched to a question it asked.
	Waiting(ctx context.Context, ids []int64) (map[int64]bool, error)
	// Summary is the caller's page id as Pages lists it (its counts), found
	// by id whatever Pages' ListLimit cut.
	Summary(ctx context.Context, id int64) (Summary, error)
	// SessionPages is the caller's pages that session s CREATED, newest
	// first (by when each was made). Nothing, and no query, for an s that
	// names no session (SessionRef.Valid).
	SessionPages(ctx context.Context, s SessionRef) ([]Summary, error)
	// Versions is page id's versions, newest first, without their blocks (or
	// the page's Preview):
	// every one (up to MaxRollingVersions) — a caller that draws them cuts
	// the list (VersionListLimit).
	Versions(ctx context.Context, id int64) ([]Version, error)
	// Version is version v of page id; v 0 is the current one.
	Version(ctx context.Context, id int64, v int) (Version, error)
	// SetCurrent makes version v current (a rollback).
	SetCurrent(ctx context.Context, id int64, v int) (Page, error)
	// Files is the public ids of every file the page holds — sent through its
	// links (its upload responses) and its author's assets: what deleting the
	// page must delete first.
	Files(ctx context.Context, id int64) ([]string, error)
	// CloseLinks revokes every pending or live link of page id, under the page
	// row's lock, and returns them (their cards are the caller's to withdraw).
	// From its commit on, no response — no upload — is recorded through any
	// of them (AddResponse re-reads the link's state under its own lock), and
	// the page takes no NEW link (every link maker answers ErrClosing).
	CloseLinks(ctx context.Context, id int64) ([]Link, error)
	// UploadBytes is the size of every file page id holds now (its upload
	// responses' files, not revoked).
	UploadBytes(ctx context.Context, id int64) (int64, error)
	// Delete deletes page id, and with it every version, link and response
	// (the composite keys cascade). It returns the links that were still
	// pending, whose owner cards the caller withdraws.
	Delete(ctx context.Context, id int64) ([]Link, error)

	// CreateLink files a hash-only link to page id in state (LinkPending or
	// LinkLive), asked for by requestedBy (an agent when byAgent). ErrTooMany
	// past MaxOpenLinksPerPage.
	CreateLink(ctx context.Context, id int64, state LinkState, requestedBy string, byAgent bool) (Link, error)
	// LinksReusable reports whether this store keeps reusable links (it holds
	// an encryption key: WithLinkKey).
	LinksReusable() bool
	// ShareLink is page id's REUSABLE live link, its Token set: the one it has,
	// or — when it has none — a new one made by requestedBy (created true).
	// ErrNoLinkKey without a key; ErrLinkUnreadable when the one it has does
	// not open; ErrTooMany past MaxOpenLinksPerPage.
	ShareLink(ctx context.Context, id int64, requestedBy string, byAgent bool) (l Link, created bool, err error)
	// RotateShareLink revokes page id's reusable link (if it has one) and makes
	// a new one, in one transaction. It returns the new link and the revoked.
	RotateShareLink(ctx context.Context, id int64, requestedBy string) (Link, []Link, error)
	// RevokeShareLink revokes page id's reusable link (ErrLinkNotFound when it
	// has none live).
	RevokeShareLink(ctx context.Context, id int64) (Link, error)
	// ShareLinks is the live reusable link of each of the caller's pages that
	// has one, Token set, by page id. A link whose token does not open is left
	// out (its page reads as unshared, and Share says why).
	ShareLinks(ctx context.Context) (map[int64]Link, error)
	// SetLinkAsk records the owner card that decides pending link id.
	SetLinkAsk(ctx context.Context, linkID, askID int64) error
	// Links is page id's links, newest first.
	Links(ctx context.Context, id int64) ([]Link, error)
	// Link is link linkID of page id.
	Link(ctx context.Context, id, linkID int64) (Link, error)
	// LinkByAsk is the link the owner card askID decides.
	LinkByAsk(ctx context.Context, askID int64) (Link, error)
	// DecideLink moves pending link linkID to live or denied (ErrNotPending
	// when it is not pending).
	DecideLink(ctx context.Context, linkID int64, live bool) (Link, error)
	// RevokeLink revokes link linkID of page id (pending or live); revoking
	// twice is not an error.
	RevokeLink(ctx context.Context, id, linkID int64) (Link, error)
	// LinkByToken is the LIVE link token names, found by the token's sha256
	// and read with NO principal (authz.System): it is how a viewer's request
	// learns the owner it acts as. ErrLinkNotFound for anything else.
	LinkByToken(ctx context.Context, token string) (Link, error)

	// AddResponse records one response through link l at version v.
	// ErrTooMany past MaxResponsesPerLink, or MaxUploadsPerLink for an upload.
	AddResponse(ctx context.Context, l Link, v int, component string, kind ResponseKind, data []byte, uploadID string) (Response, error)
	// AddOwnerResponse records one response the caller — page id's OWNER, or
	// on a team's page a member of the team (0165), from their own view —
	// sent at version v (ByOwner, no link), recorded as the caller
	// (ResponderUser). No lifetime cap applies (MaxResponsesPerLink,
	// MaxUploadsPerLink, MaxResponseBytesPerLink are a link's alone); only
	// the API's rate limit bounds it. ErrNotFound for a page the caller
	// cannot see, ErrClosing for one being deleted.
	AddOwnerResponse(ctx context.Context, id int64, v int, component string, kind ResponseKind, data []byte, uploadID string) (Response, error)
	// Responses is page id's responses with an id above after, oldest first,
	// at most limit.
	Responses(ctx context.Context, id, after int64, limit int) ([]Response, error)
	// ResponsesBefore is page id's responses with an id below before (0: no
	// bound), NEWEST first, at most limit (the owner's screen's pages).
	ResponsesBefore(ctx context.Context, id, before int64, limit int) ([]Response, error)

	// The page's capabilities (capabilities.go, store_caps.go, migration 0261).

	// Capabilities is page id's granted set, pending request and log.
	Capabilities(ctx context.Context, id int64) (CapState, error)
	// RequestCapabilities records r as page id's one pending request (what it
	// asks that is not granted), returning the request it replaced; stored
	// false when the page already has everything r asks for.
	RequestCapabilities(ctx context.Context, id int64, r CapRequest) (st CapState, prev *CapRequest, stored bool, err error)
	// SetCapabilityAsk records the owner card that decides page id's request,
	// only while that request is the one fingerprint names and has no card.
	SetCapabilityAsk(ctx context.Context, id, askID int64, fingerprint string) error
	// CapabilityRequestByAsk is the page whose request card askID decides.
	CapabilityRequestByAsk(ctx context.Context, askID int64) (int64, CapRequest, error)
	// DecideCapabilityRequest grants or declines page id's pending request
	// (only card askID's when askID > 0), once: ErrNoCapRequest otherwise.
	DecideCapabilityRequest(ctx context.Context, id, askID int64, fingerprint string, grant bool, by string, byUser int64) (CapState, *CapRequest, error)
	// RecentCapabilityRequests counts the requests made since since: on page
	// id, on its owner's pages, and by requester by.
	RecentCapabilityRequests(ctx context.Context, id int64, by string, since time.Time) (CapRequestCounts, error)
	// SetCapabilities makes x page id's granted set exactly, logged.
	SetCapabilities(ctx context.Context, id int64, x Caps, by string, byUser int64) (CapState, error)

	// The page's live data (live.go, migration 0262).

	// Data is page id's live data, key to compact JSON value.
	Data(ctx context.Context, id int64) (map[string]json.RawMessage, error)
	// PutData sets (or, with a nil value, deletes) key of page id's live
	// data, under its caps; the data after the write.
	PutData(ctx context.Context, id int64, key string, value json.RawMessage) (map[string]json.RawMessage, error)

	// The author's assets (asset.go, migration 0164).

	// AssetRoom is what c's page id may still take, under its caps: the bytes
	// (MaxAssetBytesPerPage less what it holds) — ErrNotFound for a page that
	// is not c's, ErrClosing for one being deleted, ErrTooMany when it holds
	// MaxAssetsPerPage. A hint for the upload's own cap: AddAsset decides.
	AssetRoom(ctx context.Context, c Creator, id int64) (int64, error)
	// AddAsset records a stored asset of c's page id, under the page row's
	// lock: ErrTooMany past MaxAssetsPerPage or MaxAssetBytesPerPage (counted
	// with a), ErrClosing for a page being deleted, ErrAssetType for a type
	// that is not an asset type (AssetTypeAllowed).
	AddAsset(ctx context.Context, c Creator, id int64, a Asset) (Asset, error)
	// AssetFor is asset publicID of c's page id.
	AssetFor(ctx context.Context, c Creator, id int64, publicID string) (Asset, error)
	// Assets is page id's assets (the caller's page, any creator's), oldest first.
	Assets(ctx context.Context, id int64) ([]Asset, error)
	// VersionAsset is asset publicID of page id IF version v (0: the current
	// one) refers to it; ErrNotFound otherwise — another page's asset, an
	// asset this version does not use, a missing one alike.
	VersionAsset(ctx context.Context, id int64, v int, publicID string) (Asset, error)
	// VersionAssets is every asset version v (0: the current one) of page id
	// refers to, its cover and its preview's video included.
	VersionAssets(ctx context.Context, id int64, v int) ([]Asset, error)
	// DeleteAsset deletes asset publicID of c's page id and returns it (its
	// bytes are the caller's to delete): ErrAssetInUse while any version
	// refers to it.
	DeleteAsset(ctx context.Context, c Creator, id int64, publicID string) (Asset, error)

	// PreviewVideo is the video page id's link preview offers NOW: the one its
	// current version's author picked, while that version's preview is not the
	// title card (Version.ShownVideo's rule). ErrNotFound for none.
	PreviewVideo(ctx context.Context, id int64) (Asset, error)

	// What an embed of a page shows (embed.go, store_embeds.go).

	// EmbedTargets is each of pages ids the caller reads, by id, in one
	// query; any other id is absent.
	EmbedTargets(ctx context.Context, ids []int64) (map[int64]EmbedTarget, error)
	// EmbedSources hands each the current version of each of pages ids the
	// caller reads, with its image assets, in one query and one at a time:
	// a version's blocks may be half a megabyte.
	EmbedSources(ctx context.Context, ids []int64, each func(EmbedSource)) error
	// LinksByTokens is LinkByToken for each of tokens, in one query, by
	// token; a token that names no live link is absent.
	LinksByTokens(ctx context.Context, tokens []string) (map[string]Link, error)
}

// PGStore is Store on Postgres.
type PGStore struct {
	pool *pgxpool.Pool
	// seal keeps reusable links' tokens (nil: no key, no reusable links).
	seal *linkSealer
}

// NewPG returns a Store on pool.
func NewPG(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

// WithLinkKey gives the store the master key reusable links are sealed under
// (MUSTER_CONNECTOR_ENCRYPTION_KEY's bytes). Without it the store makes only
// hash-only links.
func (s *PGStore) WithLinkKey(master []byte) (*PGStore, error) {
	ls, err := newLinkSealer(master)
	if err != nil {
		return nil, err
	}
	s.seal = ls
	return s, nil
}

// LinksReusable reports whether the store holds a key.
func (s *PGStore) LinksReusable() bool { return s.seal != nil }

// sys is this package's ONE authz.System call (ledgered in
// internal/authz/ledger_test.go): LinkByToken's read of one live link by the
// sha256 of the presented token, which is how a viewer's request learns the
// owner it then acts as (and LinksByTokens', the same read of the few tokens a
// page's author linked). Only the link row is handed on.
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

const pageCols = `p.id, p.owner_id, p.title, p.current_version, coalesce(p.agent_id, 0), p.mirror_host, coalesce(p.mirror_session, ''), coalesce(p.mirror_tmux_session, ''), coalesce(p.mirror_window, ''), p.creator_label, coalesce(p.created_by_user, 0),
	(p.created_by_user IS NOT NULL AND public.muster_is_team_member(p.owner_id, p.created_by_user)), p.created_at, p.updated_at, coalesce(p.api_token_id, 0), p.preview`

func scanPage(row pgx.Row, extra ...any) (Page, error) {
	var p Page
	dest := append([]any{&p.ID, &p.OwnerID, &p.Title, &p.CurrentVersion, &p.Creator.AgentID, &p.Creator.MirrorHost, &p.Creator.MirrorSession, &p.Creator.MirrorTmuxSession, &p.Creator.MirrorWindow, &p.Creator.Label,
		&p.Creator.ByUser, &p.CreatorInTeam, &p.CreatedAt, &p.UpdatedAt, &p.Creator.APITokenID, &p.Preview}, extra...)
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	return p, err
}

// creatorClause is the WHERE clause (on alias p) scoping to c, from argument
// position n.
func creatorClause(c Creator, n int) (string, []any) {
	if c.AsOwner > 0 && c.AgentID <= 0 && c.APITokenID <= 0 && c.MirrorHost == "" {
		return fmt.Sprintf(" AND p.owner_id = $%d", n), []any{c.AsOwner}
	}
	if c.AgentID > 0 {
		return fmt.Sprintf(" AND p.agent_id = $%d", n), []any{c.AgentID}
	}
	if c.APITokenID > 0 {
		return fmt.Sprintf(" AND p.api_token_id = $%d", n), []any{c.APITokenID}
	}
	// api_token_id IS NULL: a key's page has mirror_host '' too (0226), so an
	// empty host must never select it (audit #1326 round 1).
	return fmt.Sprintf(" AND p.agent_id IS NULL AND p.api_token_id IS NULL AND p.mirror_host = $%d", n), []any{c.MirrorHost}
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

// insertVersion writes version v of page, as c. A title of "", and what x
// leaves nil, are kept from the version that is current now: every caller
// holds the page row's lock (or has just made the page, which has none) and
// moves current_version only after. So the title kept is the one the page's
// readers see, never pages.title, which after a rollback is still the last
// one published; the caller writes the version's there.
func insertVersion(ctx context.Context, tx pgx.Tx, c Creator, page int64, v int, title string, x versionExtras, blocks []Block, size int, by string) (Version, error) {
	out := Version{PageID: page, Version: v, CreatedBy: by}
	var kept []byte
	var keptSize int
	err := tx.QueryRow(ctx, `SELECT v.title, v.summary, v.cover, p.preview, v.preview_video, v.preview_video_width, v.preview_video_height,
			CASE WHEN $2 THEN v.blocks END, v.size_bytes
		FROM page_versions v JOIN pages p ON p.id = v.page_id AND p.owner_id = v.owner_id
		WHERE v.page_id = $1 AND v.version = p.current_version`, page, x.currentBlocks).
		Scan(&out.Title, &out.Summary, &out.Cover, &out.Preview, &out.PreviewVideo.ID, &out.PreviewVideo.Width, &out.PreviewVideo.Height, &kept, &keptSize)
	if err != nil && (x.currentBlocks || !errors.Is(err, pgx.ErrNoRows)) {
		return Version{}, err
	}
	for _, f := range []struct{ to, given *string }{{&out.Summary, x.summary}, {&out.Cover, x.cover}, {&out.Preview, x.preview}} {
		if f.given != nil {
			*f.to = *f.given
		}
	}
	if title != "" {
		out.Title = title
	}
	if x.video != nil {
		out.PreviewVideo = *x.video
	}
	if x.preview != nil {
		if _, err := tx.Exec(ctx, `UPDATE pages SET preview = $2 WHERE id = $1`, page, out.Preview); err != nil {
			return Version{}, err
		}
	}
	enc := kept
	if x.currentBlocks {
		blocks, size = nil, keptSize
		err = json.Unmarshal(kept, &blocks)
	} else if err = checkPageBlocks(ctx, tx, c, page, x.embeds, blocks); err == nil {
		enc, err = json.Marshal(blocks)
	}
	if err != nil {
		return Version{}, err
	}
	out.Blocks, out.SizeBytes = blocks, size
	err = tx.QueryRow(ctx, `INSERT INTO page_versions (page_id, version, title, blocks, size_bytes, created_by, summary, cover,
			preview_video, preview_video_width, preview_video_height)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id, created_at`, page, v, out.Title, enc, size, by, out.Summary, out.Cover,
		out.PreviewVideo.ID, out.PreviewVideo.Width, out.PreviewVideo.Height).Scan(&out.ID, &out.CreatedAt)
	if err != nil {
		return out, err
	}
	return out, insertVersionAssets(ctx, tx, page, v, blocks, out.Cover, out.PreviewVideo.ID)
}

// insertVersionAssets records the assets version v of page refers to
// (AssetRefs), in the version's own transaction.
//
// 🔴 ONLY THE PAGE'S OWN: each is looked up among page's assets first, and one
// that is not there — another page's, another owner's (row-level security:
// unseen), deleted, never attached — refuses the version with a sentence
// naming it. 0164's foreign key holds the same if this check ever went.
//
// A gallery's item must be an IMAGE (the gallery draws it as an <img>): a
// video named there refuses the version too. So must the version's cover, and
// its preview's video must be an MP4 of at most MaxPreviewVideoBytes: both are
// recorded with the rest, so the version keeps them.
func insertVersionAssets(ctx context.Context, tx pgx.Tx, page int64, v int, blocks []Block, cover, video string) error {
	gallery, refs := GalleryAssets(blocks), AssetRefs(blocks)
	for _, id := range []string{cover, video} {
		if id != "" && !contains(refs, id) {
			refs = append(refs, id)
		}
	}
	for _, ref := range refs {
		var ct string
		var size int64
		err := tx.QueryRow(ctx, `SELECT content_type, size_bytes FROM page_assets WHERE page_id = $1 AND public_id = $2`, page, ref).Scan(&ct, &size)
		if errors.Is(err, pgx.ErrNoRows) {
			return NotThisPagesAsset(ref)
		}
		if err != nil {
			return err
		}
		if ref == cover && !IsImage(ct) {
			return fmt.Errorf("%w: the cover %s%s is not an image", ErrInvalid, AssetScheme, ref)
		}
		if ref == video {
			if err := CheckPreviewVideo(Asset{PublicID: ref, ContentType: ct, Size: size}); err != nil {
				return err
			}
		}
		if gallery[ref] && !IsImage(ct) {
			what := "a " + string(AssetKindOf(ct))
			if IsVideo(ct) {
				what = "a video"
			}
			return fmt.Errorf("%w: %s%s is %s; a gallery shows images (put it in a markdown or html block)", ErrInvalid, AssetScheme, ref, what)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO page_version_assets (page_id, version, asset_id) VALUES ($1, $2, $3)`, page, v, ref); err != nil {
			return err
		}
	}
	return nil
}

// Create inserts the page and its version 1 in one transaction.
func (s *PGStore) Create(ctx context.Context, c Creator, title string, blocks []Block, size int, opts ...VersionOption) (Page, Version, error) {
	if !c.Valid() {
		return Page{}, Version{}, fmt.Errorf("pages: create: a page needs one creator")
	}
	var p Page
	var v Version
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// The cap is the owner's: it counts the pages owned by muster.uid —
		// the owner the INSERT below writes (the column's default). Not
		// every page row-level security lets the caller read: since 0165 a
		// member also reads each of their teams' pages, which are not theirs.
		// Concurrent creates may pass it together by one or two: it bounds
		// growth, it is not an accounting.
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pages WHERE owner_id = nullif(current_setting('muster.uid', true), '')::bigint`).Scan(&n); err != nil {
			return err
		}
		if n >= MaxPagesPerOwner {
			return fmt.Errorf("%w: you have %d pages, the most one owner may", ErrTooMany, n)
		}
		var agent any
		if c.AgentID > 0 {
			agent = c.AgentID
		}
		// A mirrored session's page records the session it came from
		// (0152: NULL when there is none to record — an agent's page).
		var sess any
		if c.AgentID <= 0 && c.MirrorSession != "" {
			sess = truncate(c.MirrorSession, 200)
		}
		// A team's page records the person who started its agent (0165); a
		// person's own records none (the database blanks it).
		var byUser any
		if c.ByUser > 0 {
			byUser = c.ByUser
		}
		// And the tmux window it was made in (0162: both, or neither).
		var tmuxSess, win any
		if c.AgentID <= 0 && c.MirrorTmuxSession != "" && c.MirrorWindow != "" {
			tmuxSess, win = truncate(c.MirrorTmuxSession, 200), truncate(c.MirrorWindow, 200)
		}
		var apiToken any
		if c.APITokenID > 0 {
			apiToken = c.APITokenID
		}
		row := tx.QueryRow(ctx, `INSERT INTO pages AS p (title, agent_id, mirror_host, mirror_session, mirror_tmux_session, mirror_window, creator_label, created_by_user, rolling_versions, api_token_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+pageCols, title, agent, c.MirrorHost, sess, tmuxSess, win, truncate(c.Label, 200), byUser, c.RollingVersions, apiToken)
		var err error
		if p, err = scanPage(row); err != nil {
			return err
		}
		v, err = insertVersion(ctx, tx, c, p.ID, 1, title, extrasOf(opts), blocks, size, truncate(c.Label, 200))
		return err
	})
	if err != nil {
		return Page{}, Version{}, wrap("create", err)
	}
	return p, v, nil
}

// AddVersion adds the next version under the page row's lock.
func (s *PGStore) AddVersion(ctx context.Context, c Creator, id int64, title string, blocks []Block, size int, opts ...VersionOption) (Page, Version, error) {
	var p Page
	var v Version
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		where, args := creatorClause(c, 2)
		var err error
		if p, err = scanPage(tx.QueryRow(ctx, `SELECT `+pageCols+` FROM pages p WHERE p.id = $1`+where+` FOR UPDATE`,
			append([]any{id}, args...)...)); err != nil {
			return err
		}
		var last, held int
		var rolling bool
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(v.version), 0), count(v.version), (SELECT rolling_versions FROM pages WHERE id = $1)
			FROM page_versions v WHERE v.page_id = $1`, id).Scan(&last, &held, &rolling); err != nil {
			return err
		}
		if rolling {
			// A rolling page counts the versions it HOLDS (numbers keep
			// rising: a version number is never reused).
			if err := rollingDrop(ctx, tx, id, held); err != nil {
				return err
			}
		} else if last >= MaxVersionsPerPage {
			return fmt.Errorf("%w: page %d has %d versions, the most a page may", ErrTooMany, id, last)
		}
		if v, err = insertVersion(ctx, tx, c, id, last+1, title, extrasOf(opts), blocks, size, truncate(c.Label, 200)); err != nil {
			return err
		}
		p, err = scanPage(tx.QueryRow(ctx, `UPDATE pages p SET current_version = $2, title = $3, updated_at = now() WHERE p.id = $1 RETURNING `+pageCols,
			id, last+1, v.Title))
		return err
	})
	if err != nil {
		return Page{}, Version{}, wrap("add version", err)
	}
	return p, v, nil
}

// AddVersionAsOwner adds the next version of the caller's own page under the
// page row's lock (the interface says what it checks). 🔴 SCOPED BY OWNER,
// NEVER BY CREATOR: creatorClause is a tool's scope and a personal token is
// no creator; owner_id = muster.uid is what refuses a team's page, which
// row-level security shows to a member whose principal carries the team
// scope.
func (s *PGStore) AddVersionAsOwner(ctx context.Context, id int64, title string, blocks []Block, size int, o OwnerPublish) (Page, Version, error) {
	var p Page
	var v Version
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if p, err = scanPage(tx.QueryRow(ctx, `SELECT `+pageCols+` FROM pages p
			WHERE p.id = $1 AND p.owner_id = nullif(current_setting('muster.uid', true), '')::bigint FOR UPDATE`, id)); err != nil {
			return err
		}
		// Read under the lock, so no publish lands between this check and
		// the write below.
		if o.IfVersion != nil && *o.IfVersion != p.CurrentVersion {
			return &StaleVersionError{Current: p.CurrentVersion}
		}
		var last, held int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(v.version), 0), count(v.version) FROM page_versions v WHERE v.page_id = $1`, id).Scan(&last, &held); err != nil {
			return err
		}
		// An owner's script publishes on a schedule: the page rolls, never
		// fills (counted as held: a version number is never reused).
		if err := rollingDrop(ctx, tx, id, held); err != nil {
			return err
		}
		if v, err = insertVersion(ctx, tx, Creator{AsOwner: p.OwnerID}, id, last+1, title, versionExtras{summary: o.Summary, cover: o.Cover, preview: o.Preview, video: o.PreviewVideo, currentBlocks: o.CurrentBlocks}, blocks, size, truncate(o.By, 200)); err != nil {
			return err
		}
		p, err = scanPage(tx.QueryRow(ctx, `UPDATE pages p SET current_version = $2, title = $3, updated_at = now(),
			rolling_versions = true WHERE p.id = $1 RETURNING `+pageCols, id, last+1, v.Title))
		return err
	})
	if err != nil {
		return Page{}, Version{}, wrap("add version as owner", err)
	}
	return p, v, nil
}

// rollingDrop makes room for one more version on ROLLING page id, which holds
// held versions, under the page row's lock (AddVersion): while it holds
// MaxRollingVersions or more, its OLDEST version that nothing references is
// deleted. 🔴 A REFERENCED VERSION IS NEVER DROPPED, so what anyone was
// shown stays what it was:
//   - the CURRENT version (pages.current_version): what the owner's view and
//     every live share link serve — a link serves the current version, never
//     a pinned one;
//   - a version a RESPONSE was sent at (page_responses.version), whoever sent
//     it: its row says what the sender saw.
//
// Every other version is unreferenced, and is dropped oldest first. A page
// whose every version is referenced cannot make room: ErrTooMany, as a
// non-rolling page at the cap. The versions that remain are never rewritten.
// A dropped version's asset uses (page_version_assets) go with it, by 0164's
// cascade; its ASSETS stay the page's, deletable once no kept version uses
// them (TestARollingPageDropsAVersionThatUsesAnAsset).
func rollingDrop(ctx context.Context, tx pgx.Tx, id int64, held int) error {
	excess := held - MaxRollingVersions + 1
	if excess <= 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `DELETE FROM page_versions WHERE id IN (
		SELECT v.id FROM page_versions v JOIN pages p ON p.id = v.page_id
		WHERE v.page_id = $1 AND v.version <> p.current_version
		  AND NOT EXISTS (SELECT 1 FROM page_responses r WHERE r.page_id = v.page_id AND r.version = v.version)
		ORDER BY v.version LIMIT $2)`, id, excess)
	if err != nil {
		return err
	}
	if int(tag.RowsAffected()) < excess {
		return fmt.Errorf("%w: page %d holds %d versions, the most a page may, and every older one is the current version or has a response", ErrTooMany, id, held)
	}
	return nil
}

// PageFor reads c's page.
func (s *PGStore) PageFor(ctx context.Context, c Creator, id int64) (Page, error) {
	where, args := creatorClause(c, 2)
	return scanPage(s.pool.QueryRow(ctx, `SELECT `+pageCols+` FROM pages p WHERE p.id = $1`+where, append([]any{id}, args...)...))
}

// Page reads the caller's page.
func (s *PGStore) Page(ctx context.Context, id int64) (Page, error) {
	return scanPage(s.pool.QueryRow(ctx, `SELECT `+pageCols+` FROM pages p WHERE p.id = $1`, id))
}

const summaryCols = pageCols + `,
	(SELECT count(*) FROM page_versions v WHERE v.page_id = p.id),
	(SELECT count(*) FROM page_links l WHERE l.page_id = p.id AND l.state = 'live'),
	(SELECT count(*) FROM page_links l WHERE l.page_id = p.id AND l.state = 'pending'),
	(SELECT count(*) FROM page_responses r WHERE r.page_id = p.id),
	coalesce((SELECT v.summary FROM page_versions v WHERE v.page_id = p.id AND v.version = p.current_version), '')`

func (s *PGStore) summaries(ctx context.Context, where string, args ...any) ([]Summary, error) {
	return s.summariesOrdered(ctx, where, `p.updated_at DESC, p.id DESC`, args...)
}

// summariesOrdered is summaries in order (a constant ORDER BY list, never a
// caller's words).
func (s *PGStore) summariesOrdered(ctx context.Context, where, order string, args ...any) ([]Summary, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+summaryCols+` FROM pages p WHERE true`+where+` ORDER BY `+order+` LIMIT `+strconv.Itoa(ListLimit), args...)
	if err != nil {
		return nil, wrap("list", err)
	}
	defer rows.Close()
	var out []Summary
	for rows.Next() {
		var x Summary
		p, err := scanPage(rows, &x.Versions, &x.LiveLinks, &x.Pending, &x.Responses, &x.Line)
		if err != nil {
			return nil, wrap("list", err)
		}
		x.Page = p
		out = append(out, x)
	}
	return out, wrap("list", rows.Err())
}

// ListLimit bounds what one list (Pages, PagesFor, SessionPages) returns. A
// var where a test lowers it.
var ListLimit = 500

// Summary reads the caller's page id with its counts.
func (s *PGStore) Summary(ctx context.Context, id int64) (Summary, error) {
	list, err := s.summaries(ctx, ` AND p.id = $1`, id)
	if err != nil {
		return Summary{}, err
	}
	if len(list) == 0 {
		return Summary{}, ErrNotFound
	}
	return list[0], nil
}

// PagesFor lists c's pages.
func (s *PGStore) PagesFor(ctx context.Context, c Creator) ([]Summary, error) {
	where, args := creatorClause(c, 1)
	return s.summaries(ctx, where, args...)
}

// Pages lists the caller's pages.
func (s *PGStore) Pages(ctx context.Context) ([]Summary, error) { return s.summaries(ctx, "") }

// MaxTitleSearchRunes bounds a title search's text (TitleSearch).
const MaxTitleSearchRunes = 200

// TitleSearch is the caller's pages whose title holds text — case-folded, a
// plain substring (% _ and \ are themselves: db.LikeEscape) — newest activity
// first, at most limit (1..500). The same pages Pages lists (row-level
// security: the caller's own and their teams'), no other: a blank text, or one
// longer than MaxTitleSearchRunes, finds nothing without a query.
func (s *PGStore) TitleSearch(ctx context.Context, text string, limit int) ([]Page, error) {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > MaxTitleSearchRunes {
		return nil, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `SELECT `+pageCols+` FROM pages p WHERE p.title ILIKE $1 ESCAPE '\'
		ORDER BY p.updated_at DESC, p.id DESC LIMIT $2`, "%"+db.LikeEscape(text)+"%", limit)
	if err != nil {
		return nil, wrap("title search", err)
	}
	defer rows.Close()
	var out []Page
	for rows.Next() {
		p, err := scanPage(rows)
		if err != nil {
			return nil, wrap("title search", err)
		}
		out = append(out, p)
	}
	return out, wrap("title search", rows.Err())
}

// Waiting is what makes a page WAITING on its reader (operator decision),
// read at its CURRENT version only — an answer sent to an older version
// answered a question the page no longer asks as it was, so it does not count:
//
//	(a) a component that MUST be answered has no response at that version: an
//	    approval; a question, choice or review marked required; a form with a
//	    required field; a gallery whose pick is required. (An upload has no
//	    required mark, so it is never one.) Or
//	(b) the version has an answerable component (answerableTypes, or a
//	    gallery with a pick) and NOTHING on the page — no component, no
//	    script's send — has been answered at that version.
//
// So an all-optional page waits until anyone answers any of it, and a page
// whose required parts are all answered is done, whatever optional parts are
// left. Whoever answered — the owner, a member of its team, anyone through a
// link — counts alike.
//
// It runs over pages ids in ONE query, under row-level
// security (an id the caller cannot read is absent). Only those pages'
// current versions are unpacked.
func (s *PGStore) Waiting(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `WITH cur AS (
		  SELECT p.id, v.version, b.block, b.block->>'type' AS t, b.block->>'id' AS cid
		  FROM pages p
		  JOIN page_versions v ON v.page_id = p.id AND v.owner_id = p.owner_id AND v.version = p.current_version
		  CROSS JOIN LATERAL jsonb_array_elements(v.blocks) AS b(block)
		  WHERE p.id = ANY($1::bigint[])
		), comp AS (
		  SELECT id, version,
		    (t = $2
		     OR (t = ANY($3::text[]) AND block->>'required' = 'true')
		     OR (t = $4 AND EXISTS (SELECT 1 FROM jsonb_array_elements(coalesce(block->'fields', '[]'::jsonb)) AS f(field) WHERE f.field->>'required' = 'true'))
		     OR (t = $5 AND block->'pick'->>'required' = 'true')) AS must,
		    EXISTS (SELECT 1 FROM page_responses r
		      WHERE r.page_id = cur.id AND r.version = cur.version AND r.component = cur.cid AND r.kind IN ($6, $7)) AS answered
		  FROM cur
		  WHERE t = ANY($8::text[]) OR (t = $5 AND jsonb_typeof(block->'pick') = 'object')
		)
		SELECT id FROM comp GROUP BY id, version
		HAVING bool_or(must AND NOT answered)
		    OR NOT EXISTS (SELECT 1 FROM page_responses r WHERE r.page_id = comp.id AND r.version = comp.version AND r.kind IN ($6, $7))`,
		ids, BlockApproval, []string{BlockQuestion, BlockChoice, BlockReview}, BlockForm, BlockGallery, string(KindSubmit), string(KindUpload), answerableTypes)
	if err != nil {
		return nil, wrap("waiting", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, wrap("waiting", err)
		}
		out[id] = true
	}
	return out, wrap("waiting", rows.Err())
}

// SessionPages lists the pages session x made, newest made first. Row-level
// security scopes it to what the caller may read, whatever x names.
//
// 🔴 A MIRRORED WINDOW'S PAGES ARE ITS OWNER'S OWN, NAMED IN THE QUERY: since
// 0165 a member also READS their teams' pages, and a team's page made from a
// host, window and session of the same names (another owner's same strings
// name another machine) would be counted as this window's. An agent is one
// agents row, so its pages are whatever the caller may read of them.
// TestAWindowsPagesAreItsOwnersEvenOnATeamsSameNamedHost.
func (s *PGStore) SessionPages(ctx context.Context, x SessionRef) ([]Summary, error) {
	if !x.Valid() {
		return nil, nil
	}
	var where string
	var args []any
	if x.AgentID > 0 {
		where, args = ` AND p.agent_id = $1`, []any{x.AgentID}
	} else {
		// Made IN the window (its tmux session and window id), or by a
		// session it runs now — always on the same host.
		where, args = ` AND p.agent_id IS NULL AND p.owner_id = nullif(current_setting('muster.uid', true), '')::bigint AND p.mirror_host = $1 AND (
			(p.mirror_tmux_session = $2 AND p.mirror_window = $3) OR p.mirror_session = ANY($4))`,
			[]any{x.MirrorHost, x.MirrorTmuxSession, x.MirrorWindow, x.MirrorSessions}
	}
	return s.summariesOrdered(ctx, where, `p.created_at DESC, p.id DESC`, args...)
}

// Versions lists a page's versions without their blocks.
func (s *PGStore) Versions(ctx context.Context, id int64) ([]Version, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, page_id, version, title, summary, cover, preview_video, preview_video_width, preview_video_height,
			size_bytes, created_by, created_at
		FROM page_versions WHERE page_id = $1 ORDER BY version DESC`, id)
	if err != nil {
		return nil, wrap("versions", err)
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.ID, &v.PageID, &v.Version, &v.Title, &v.Summary, &v.Cover, &v.PreviewVideo.ID, &v.PreviewVideo.Width, &v.PreviewVideo.Height,
			&v.SizeBytes, &v.CreatedBy, &v.CreatedAt); err != nil {
			return nil, wrap("versions", err)
		}
		out = append(out, v)
	}
	return out, wrap("versions", rows.Err())
}

// Version reads one version, blocks included; v 0 is the page's current one.
func (s *PGStore) Version(ctx context.Context, id int64, v int) (Version, error) {
	var out Version
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT v.id, v.page_id, v.version, v.title, v.summary, v.cover, p.preview, v.preview_video, v.preview_video_width, v.preview_video_height,
			v.blocks, v.size_bytes, v.created_by, v.created_at
		FROM page_versions v JOIN pages p ON p.id = v.page_id AND p.owner_id = v.owner_id
		WHERE v.page_id = $1 AND v.version = CASE WHEN $2::int = 0 THEN p.current_version ELSE $2::int END`, id, v).
		Scan(&out.ID, &out.PageID, &out.Version, &out.Title, &out.Summary, &out.Cover, &out.Preview, &out.PreviewVideo.ID, &out.PreviewVideo.Width, &out.PreviewVideo.Height,
			&raw, &out.SizeBytes, &out.CreatedBy, &out.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	if err != nil {
		return Version{}, wrap("version", err)
	}
	if err := json.Unmarshal(raw, &out.Blocks); err != nil {
		return Version{}, wrap("version", err)
	}
	return out, nil
}

// SetCurrent moves the page's current version to v, which must exist.
//
// 🔴 UNDER THE PAGE ROW'S LOCK, the one AddVersion and AddVersionAsOwner take
// (setCurrentLock): a rolling page's publish drops an unreferenced version
// while it holds that lock, so the version's existence is read only after
// taking it — a single UPDATE … WHERE EXISTS would wait on the lock and then
// judge the version by its OLD snapshot, and could make a just-dropped
// version current. A missing version is ErrNotFound and changes nothing.
func (s *PGStore) SetCurrent(ctx context.Context, id int64, v int) (Page, error) {
	var p Page
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := scanPage(tx.QueryRow(ctx, setCurrentLock, id)); err != nil {
			return err
		}
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM page_versions WHERE page_id = $1 AND version = $2)`, id, v).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		var err error
		p, err = scanPage(tx.QueryRow(ctx, `UPDATE pages p SET current_version = $2, updated_at = now() WHERE p.id = $1 RETURNING `+pageCols, id, v))
		return err
	})
	if err != nil {
		return Page{}, wrap("set current", err)
	}
	return p, nil
}

// setCurrentLock is SetCurrent's first statement: the page row, locked.
const setCurrentLock = `SELECT ` + pageCols + ` FROM pages p WHERE p.id = $1 FOR UPDATE`

// Files lists a page's uploaded files.
func (s *PGStore) Files(ctx context.Context, id int64) ([]string, error) {
	// A viewer's files, then the author's assets (0164): both are uploads rows
	// under the page's prefix.
	//
	// 🔴 AND EVERY LIVE UPLOADS ROW UNDER THE PAGE'S PREFIX, whatever names it:
	// an asset deleted while its row's revoke failed (page_asset_delete), or a
	// file whose recording failed, is no longer named by either table above,
	// and would outlive the page live. Each id once (GROUP BY).
	rows, err := s.pool.Query(ctx, `SELECT f FROM (
		SELECT upload_public_id AS f, 0 AS k, id FROM page_responses WHERE page_id = $1 AND kind = 'upload'
		UNION
		SELECT public_id, 1, id FROM page_assets WHERE page_id = $1
		UNION
		SELECT public_id, 2, id FROM uploads WHERE object_key LIKE 'pages/' || $1::bigint || '/%' AND revoked_at IS NULL) x
		GROUP BY f ORDER BY min(k), min(id)`, id)
	if err != nil {
		return nil, wrap("files", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, wrap("files", err)
		}
		out = append(out, f)
	}
	return out, wrap("files", rows.Err())
}

// CloseLinks revokes a page's open links.
func (s *PGStore) CloseLinks(ctx context.Context, id int64) ([]Link, error) {
	var out []Link
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var pid int64
		// The page is marked closing in the same statement that locks it:
		// lockPage refuses every new link from here to the delete.
		if err := tx.QueryRow(ctx, `UPDATE pages SET links_closed_at = coalesce(links_closed_at, now()) WHERE id = $1 RETURNING id`, id).Scan(&pid); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE page_links SET state = 'revoked', decided_at = coalesce(decided_at, now()), token_sealed = NULL
			WHERE page_id = $1 AND state IN ('pending', 'live') RETURNING `+linkCols, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			l, err := scanLink(rows)
			if err != nil {
				return err
			}
			out = append(out, l)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, wrap("close links", err)
	}
	return out, nil
}

// UploadBytes sums a page's live files (uploads is the owner's table too, so
// row-level security scopes both sides of the join).
func (s *PGStore) UploadBytes(ctx context.Context, id int64) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT coalesce(sum(u.size_bytes), 0)::bigint FROM page_responses r
		JOIN uploads u ON u.public_id = r.upload_public_id AND u.owner_id = r.owner_id
		WHERE r.page_id = $1 AND r.kind = 'upload' AND u.revoked_at IS NULL`, id).Scan(&n)
	return n, wrap("upload bytes", err)
}

// Delete deletes a page and returns its links that were pending.
func (s *PGStore) Delete(ctx context.Context, id int64) ([]Link, error) {
	var pending []Link
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var pid int64
		if err := tx.QueryRow(ctx, `SELECT id FROM pages WHERE id = $1 FOR UPDATE`, id).Scan(&pid); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+linkCols+` FROM page_links WHERE page_id = $1 AND state = 'pending'`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			l, err := scanLink(rows)
			if err != nil {
				rows.Close()
				return err
			}
			pending = append(pending, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM pages WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return nil, wrap("delete", err)
	}
	return pending, nil
}

const linkCols = `id, owner_id, page_id, token_sha256, state, coalesce(ask_id, 0), requested_by, reusable, made_by_agent, created_at, decided_at`

func scanLink(row pgx.Row, extra ...any) (Link, error) {
	var l Link
	var state string
	dest := append([]any{&l.ID, &l.OwnerID, &l.PageID, &l.TokenSHA256, &state, &l.AskID, &l.RequestedBy, &l.Reusable, &l.ByAgent,
		&l.CreatedAt, &l.DecidedAt}, extra...)
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, ErrLinkNotFound
	}
	l.State = LinkState(state)
	return l, err
}

// CreateLink files a link under the page row's lock (the open-link cap).
func (s *PGStore) CreateLink(ctx context.Context, id int64, state LinkState, requestedBy string, byAgent bool) (Link, error) {
	if state != LinkPending && state != LinkLive {
		return Link{}, fmt.Errorf("pages: a new link is pending or live, not %q", state)
	}
	tok, err := NewToken()
	if err != nil {
		return Link{}, err
	}
	var l Link
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		owner, err := lockPage(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := openLinkRoom(ctx, tx, id); err != nil {
			return err
		}
		// 🔴 ONLY THE HASH IS WRITTEN; the token goes back to the caller once.
		// The row names the PAGE's owner, never the caller's default: on a
		// team's page a member's Share writes the team's link (0165).
		l, err = scanLink(tx.QueryRow(ctx, `INSERT INTO page_links (owner_id, page_id, token_sha256, state, requested_by, made_by_agent, decided_at)
			VALUES ($6, $1, $2, $3, $4, $5, CASE WHEN $3 = 'pending' THEN NULL ELSE now() END) RETURNING `+linkCols,
			id, TokenHash(tok), string(state), truncate(requestedBy, 200), byAgent, owner))
		return err
	})
	if err != nil {
		return Link{}, wrap("create link", err)
	}
	l.Token = tok
	return l, nil
}

// lockPage takes page id's row lock and returns its owner (ErrNotFound for a
// page the caller cannot see).
//
// 🔴 IT IS EVERY NEW LINK'S GATE, AND IT REFUSES A PAGE BEING DELETED
// (ErrClosing): CloseLinks, a delete's first step, marks the page
// links_closed_at under this same lock, so no link — an opted-in agent's, the
// owner's Share — goes live between the close and the delete, when an upload
// through it could land after the delete swept the page's files.
func lockPage(ctx context.Context, tx pgx.Tx, id int64) (int64, error) {
	var owner int64
	var closing bool
	if err := tx.QueryRow(ctx, `SELECT owner_id, links_closed_at IS NOT NULL FROM pages WHERE id = $1 FOR UPDATE`, id).Scan(&owner, &closing); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	if closing {
		return 0, ErrClosing
	}
	return owner, nil
}

// openLinkRoom refuses a new open link past MaxOpenLinksPerPage (under the
// page row's lock).
func openLinkRoom(ctx context.Context, tx pgx.Tx, id int64) error {
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM page_links WHERE page_id = $1 AND state IN ('pending', 'live')`, id).Scan(&open); err != nil {
		return err
	}
	if open >= MaxOpenLinksPerPage {
		return fmt.Errorf("%w: page %d has %d open links (pending or live), the most a page may; revoke one first", ErrTooMany, id, open)
	}
	return nil
}

// insertReusable makes page id's new reusable live link, its token sealed to
// the row (owner, page, hash), under the page row's lock.
func (s *PGStore) insertReusable(ctx context.Context, tx pgx.Tx, owner, id int64, requestedBy string, byAgent bool) (Link, error) {
	if err := openLinkRoom(ctx, tx, id); err != nil {
		return Link{}, err
	}
	tok, err := NewToken()
	if err != nil {
		return Link{}, err
	}
	sealed, err := s.seal.seal(owner, id, tok)
	if err != nil {
		return Link{}, err
	}
	// 🔴 THE LOOKUP KEY IS STILL THE HASH; the sealed copy is only ever read
	// back to show the owner (or the agent, in auto mode) the same address.
	// The page's owner, named (a team member's Share writes the team's row).
	l, err := scanLink(tx.QueryRow(ctx, `INSERT INTO page_links (owner_id, page_id, token_sha256, state, requested_by, made_by_agent, reusable, token_sealed, decided_at)
		VALUES ($6, $1, $2, 'live', $3, $4, true, $5, now()) RETURNING `+linkCols,
		id, TokenHash(tok), truncate(requestedBy, 200), byAgent, sealed, owner))
	if err != nil {
		return Link{}, err
	}
	l.Token = tok
	return l, nil
}

// ShareLink returns the page's reusable link, making it when it has none.
func (s *PGStore) ShareLink(ctx context.Context, id int64, requestedBy string, byAgent bool) (Link, bool, error) {
	if s.seal == nil {
		return Link{}, false, ErrNoLinkKey
	}
	var l Link
	created := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		owner, err := lockPage(ctx, tx, id)
		if err != nil {
			return err
		}
		var blob []byte
		l, err = scanLink(tx.QueryRow(ctx, `SELECT `+linkCols+`, token_sealed FROM page_links
			WHERE page_id = $1 AND reusable AND state = 'live'`, id), &blob)
		switch {
		case err == nil:
			tok, oerr := s.seal.open(l.OwnerID, l.PageID, l.TokenSHA256, blob)
			if oerr != nil {
				return ErrLinkUnreadable
			}
			l.Token = tok
			return nil
		case !errors.Is(err, ErrLinkNotFound):
			return err
		}
		l, err = s.insertReusable(ctx, tx, owner, id, requestedBy, byAgent)
		created = err == nil
		return err
	})
	if err != nil {
		return Link{}, false, wrap("share link", err)
	}
	return l, created, nil
}

// RotateShareLink revokes the page's reusable link and makes a new one.
func (s *PGStore) RotateShareLink(ctx context.Context, id int64, requestedBy string) (Link, []Link, error) {
	if s.seal == nil {
		return Link{}, nil, ErrNoLinkKey
	}
	var l Link
	var old []Link
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		owner, err := lockPage(ctx, tx, id)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE page_links SET state = 'revoked', decided_at = now(), token_sealed = NULL
			WHERE page_id = $1 AND reusable AND state = 'live' RETURNING `+linkCols, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			o, err := scanLink(rows)
			if err != nil {
				rows.Close()
				return err
			}
			old = append(old, o)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		l, err = s.insertReusable(ctx, tx, owner, id, requestedBy, false)
		return err
	})
	if err != nil {
		return Link{}, nil, wrap("rotate share link", err)
	}
	return l, old, nil
}

// RevokeShareLink revokes the page's live reusable link.
func (s *PGStore) RevokeShareLink(ctx context.Context, id int64) (Link, error) {
	l, err := scanLink(s.pool.QueryRow(ctx, `UPDATE page_links SET state = 'revoked', decided_at = now(), token_sealed = NULL
		WHERE page_id = $1 AND reusable AND state = 'live' RETURNING `+linkCols, id))
	return l, wrap("revoke share link", err)
}

// ShareLinks reads every live reusable link of the caller's, opened.
func (s *PGStore) ShareLinks(ctx context.Context) (map[int64]Link, error) {
	out := map[int64]Link{}
	if s.seal == nil {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+linkCols+`, token_sealed FROM page_links WHERE reusable AND state = 'live'`)
	if err != nil {
		return nil, wrap("share links", err)
	}
	defer rows.Close()
	for rows.Next() {
		var blob []byte
		l, err := scanLink(rows, &blob)
		if err != nil {
			return nil, wrap("share links", err)
		}
		tok, oerr := s.seal.open(l.OwnerID, l.PageID, l.TokenSHA256, blob)
		if oerr != nil {
			continue
		}
		l.Token = tok
		out[l.PageID] = l
	}
	return out, wrap("share links", rows.Err())
}

// SetLinkAsk records the deciding card.
func (s *PGStore) SetLinkAsk(ctx context.Context, linkID, askID int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE page_links SET ask_id = $2 WHERE id = $1 AND state = 'pending'`, linkID, askID)
	if err != nil {
		return wrap("set link ask", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrLinkNotFound
	}
	return nil
}

// Links lists a page's links.
func (s *PGStore) Links(ctx context.Context, id int64) ([]Link, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+linkCols+` FROM page_links WHERE page_id = $1 ORDER BY created_at DESC, id DESC`, id)
	if err != nil {
		return nil, wrap("links", err)
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, wrap("links", err)
		}
		out = append(out, l)
	}
	return out, wrap("links", rows.Err())
}

// Link reads one link of a page.
func (s *PGStore) Link(ctx context.Context, id, linkID int64) (Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkCols+` FROM page_links WHERE page_id = $1 AND id = $2`, id, linkID))
}

// LinkByAsk reads the link a card decides.
func (s *PGStore) LinkByAsk(ctx context.Context, askID int64) (Link, error) {
	if askID <= 0 {
		return Link{}, ErrLinkNotFound
	}
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkCols+` FROM page_links WHERE ask_id = $1`, askID))
}

// LinksByAsks is LinkByAsk for each of askIDs, in one read, by ask id; a
// card with no link is absent.
func (s *PGStore) LinksByAsks(ctx context.Context, askIDs []int64) (map[int64]Link, error) {
	out := map[int64]Link{}
	if len(askIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+linkCols+` FROM page_links WHERE ask_id = ANY($1)`, askIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		out[l.AskID] = l
	}
	return out, rows.Err()
}

// DecideLink moves a pending link, once.
func (s *PGStore) DecideLink(ctx context.Context, linkID int64, live bool) (Link, error) {
	state := LinkDenied
	if live {
		state = LinkLive
	}
	l, err := scanLink(s.pool.QueryRow(ctx, `UPDATE page_links SET state = $2, decided_at = now()
		WHERE id = $1 AND state = 'pending' RETURNING `+linkCols, linkID, string(state)))
	if errors.Is(err, ErrLinkNotFound) {
		if _, gerr := scanLink(s.pool.QueryRow(ctx, `SELECT `+linkCols+` FROM page_links WHERE id = $1`, linkID)); gerr == nil {
			return Link{}, ErrNotPending
		}
	}
	return l, wrap("decide link", err)
}

// RevokeLink revokes a pending or live link; a denied or revoked one is
// returned as it is.
func (s *PGStore) RevokeLink(ctx context.Context, id, linkID int64) (Link, error) {
	l, err := scanLink(s.pool.QueryRow(ctx, `UPDATE page_links SET state = 'revoked', decided_at = coalesce(decided_at, now()), token_sealed = NULL
		WHERE page_id = $1 AND id = $2 AND state IN ('pending', 'live') RETURNING `+linkCols, id, linkID))
	if errors.Is(err, ErrLinkNotFound) {
		return s.Link(ctx, id, linkID)
	}
	return l, wrap("revoke link", err)
}

// RevokeTeamPageUploads revokes every uploads row under TEAM page id's own
// prefix (pages/<id>/), for a caller who may manage the page (migration
// 0165's muster_revoke_team_page_uploads): a delete's step, so no file row of
// the page stays live once its objects are swept. 0127 writes uploads at
// operator, so a viewer-role creator's or manager's per-file revoke would
// revoke none. It reports how many rows it revoked; ErrNotFound when the
// caller may not manage the page (or it is no team's).
func (s *PGStore) RevokeTeamPageUploads(ctx context.Context, id int64) (int, error) {
	var n *int
	if err := s.pool.QueryRow(ctx, `SELECT public.muster_revoke_team_page_uploads($1)`, id).Scan(&n); err != nil {
		return 0, wrap("revoke team page uploads", err)
	}
	if n == nil {
		return 0, ErrNotFound
	}
	return *n, nil
}

// LinkByToken reads one live link by its token's hash, under the system
// principal (sys). The token's shape is checked first, so a malformed one
// never reaches the database.
func (s *PGStore) LinkByToken(ctx context.Context, token string) (Link, error) {
	if !TokenShapeOK(token) {
		return Link{}, ErrLinkNotFound
	}
	want := TokenHash(token)
	l, err := scanLink(s.pool.QueryRow(sys(ctx), `SELECT `+linkCols+` FROM page_links
		WHERE token_sha256 = $1 AND state = 'live'`, want))
	if err != nil {
		return Link{}, err
	}
	// The row's hash is compared again, in constant time: the index found
	// it, and nothing about the comparison's timing depends on how much of
	// the presented token was right.
	if subtle.ConstantTimeCompare([]byte(l.TokenSHA256), []byte(want)) != 1 {
		return Link{}, ErrLinkNotFound
	}
	l.Token = token
	return l, nil
}

const responseCols = `id, page_id, coalesce(link_id, 0), by_owner, coalesce(responder_user, 0), version, component, kind, data, upload_public_id, created_at`

func scanResponse(row pgx.Row) (Response, error) {
	var r Response
	var kind string
	err := row.Scan(&r.ID, &r.PageID, &r.LinkID, &r.ByOwner, &r.ResponderUser, &r.Version, &r.Component, &kind, &r.Data, &r.UploadPublicID, &r.CreatedAt)
	r.Kind = ResponseKind(kind)
	return r, err
}

// AddResponse records one response under the link row's lock (its caps). The
// link must still be live: a link revoked while the request was in flight
// records nothing.
func (s *PGStore) AddResponse(ctx context.Context, l Link, v int, component string, kind ResponseKind, data []byte, uploadID string) (Response, error) {
	var out Response
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// The page row first (page, then link: CloseLinks' order), which the
		// response's own updated_at write takes anyway: so a rolling page's
		// AddVersion (rollingDrop) never drops the version this response is
		// being written at while it is uncommitted.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM pages WHERE id = $1 FOR UPDATE`, l.PageID); err != nil {
			return err
		}
		var state string
		if err := tx.QueryRow(ctx, `SELECT state FROM page_links WHERE id = $1 AND page_id = $2 FOR UPDATE`,
			l.ID, l.PageID).Scan(&state); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrLinkNotFound
			}
			return err
		}
		if LinkState(state) != LinkLive {
			return ErrLinkNotFound
		}
		var err error
		out, err = insertResponse(ctx, tx, l.OwnerID, l.PageID, l.ID, v, component, kind, data, uploadID)
		return err
	})
	if err != nil {
		return Response{}, wrap("add response", err)
	}
	return out, nil
}

// AddOwnerResponse records the owner's own response under the page row's lock
// (lockPage: a page being deleted takes none, as its links take none from
// CloseLinks on).
func (s *PGStore) AddOwnerResponse(ctx context.Context, id int64, v int, component string, kind ResponseKind, data []byte, uploadID string) (Response, error) {
	var out Response
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		owner, err := lockPage(ctx, tx, id)
		if err != nil {
			return err
		}
		out, err = insertResponse(ctx, tx, owner, id, 0, v, component, kind, data, uploadID)
		return err
	})
	if err != nil {
		return Response{}, wrap("add owner response", err)
	}
	return out, nil
}

// insertResponse is THE writer of a response, under its responder's lock
// (the link row's, or for the owner — linkID 0 — the page row's): the caps,
// counted over that responder's rows, then the row, then the page's
// updated_at.
//
// 🔴 ONE RESPONDER PER ROW: linkID > 0 is that link's response; 0 is the
// owner's (by_owner, link_id NULL — 0152's page_responses_one_responder).
//
// 🔴 ONLY A LINK'S RESPONSES ARE CAPPED (linkCapsLocked): the owner's own,
// signed in from their view, count toward no lifetime cap and are stopped by
// none — they are the page's owner writing to their own page, bounded by
// their rate limit (internal/api pages.go) alone. So no count is read for
// them at all.
//
// owner is the PAGE's owner, named on the row: a team member's response on a
// team's page is the team's row (0165), recorded as theirs by responder_user.
func insertResponse(ctx context.Context, tx pgx.Tx, owner, page, linkID int64, v int, component string, kind ResponseKind, data []byte, uploadID string) (Response, error) {
	if len(data) == 0 {
		data = []byte("{}")
	}
	byOwner := linkID == 0
	var link any
	if !byOwner {
		link = linkID
		if err := linkCapsLocked(ctx, tx, linkID, kind, len(data)); err != nil {
			return Response{}, err
		}
	}
	out, err := scanResponse(tx.QueryRow(ctx, `INSERT INTO page_responses (owner_id, page_id, link_id, by_owner, version, component, kind, data, upload_public_id)
		VALUES ($9, $1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+responseCols, page, link, byOwner, v, component, string(kind), data, uploadID, owner))
	// The data's own CHECK (0116: pg_column_size(data) <= 40000) can refuse
	// what CheckSubmit's byte bound let through (it bounds the JSON text,
	// not its stored form): a refusal, never a server error.
	if pe := (*pgconn.PgError)(nil); errors.As(err, &pe) && pe.Code == "23514" && strings.Contains(pe.ConstraintName, "data") {
		return Response{}, fmt.Errorf("%w: the response is too large to keep", ErrResponseTooLarge)
	}
	if err != nil {
		return Response{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE pages SET updated_at = now() WHERE id = $1`, page)
	return out, err
}

// linkCapsLocked refuses a response of kind (dataLen bytes of data) that would
// take link linkID past one of its caps, counted over that link's rows under
// its row lock (AddResponse): MaxResponsesPerLink, MaxUploadsPerLink,
// and MaxResponseBytesPerLink.
//
// A feedback message stored by the former Feedback pill (KindFeedback) is
// not counted against MaxResponsesPerLink, as it never was: the room a page's
// own form has is the form's. The bytes a link's submits hold (their data as
// JSON text) are capped too (MaxResponseBytesPerLink): a review's Save may be
// 1216 KiB.
func linkCapsLocked(ctx context.Context, tx pgx.Tx, linkID int64, kind ResponseKind, dataLen int) error {
	var all, files int
	var stored int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind <> 'feedback'), count(*) FILTER (WHERE kind = 'upload'),
		coalesce(sum(octet_length(data::text)) FILTER (WHERE kind = 'submit'), 0) FROM page_responses WHERE link_id = $1`,
		linkID).Scan(&all, &files, &stored); err != nil {
		return err
	}
	if all >= MaxResponsesPerLink {
		return fmt.Errorf("%w: this link has recorded %d responses, the most one link may", ErrTooMany, all)
	}
	if kind == KindUpload && files >= MaxUploadsPerLink {
		return fmt.Errorf("%w: this link has recorded %d files, the most one link may", ErrTooMany, files)
	}
	if kind == KindSubmit && stored+int64(dataLen) > MaxResponseBytesPerLink {
		return fmt.Errorf("%w: this link has stored %d KiB of responses; this one would pass the %s one link may hold", ErrLinkDataFull, stored>>10, CapWords(MaxResponseBytesPerLink))
	}
	return nil
}

// Responses reads a page's responses after an id.
func (s *PGStore) Responses(ctx context.Context, id, after int64, limit int) ([]Response, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `SELECT `+responseCols+` FROM page_responses WHERE page_id = $1 AND id > $2 ORDER BY id LIMIT $3`, id, after, limit)
	if err != nil {
		return nil, wrap("responses", err)
	}
	defer rows.Close()
	var out []Response
	for rows.Next() {
		r, err := scanResponse(rows)
		if err != nil {
			return nil, wrap("responses", err)
		}
		out = append(out, r)
	}
	return out, wrap("responses", rows.Err())
}

// ResponsesBefore is page id's responses with an id below before, newest
// first, at most limit (1 to 500).
func (s *PGStore) ResponsesBefore(ctx context.Context, id, before int64, limit int) ([]Response, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	if before <= 0 {
		before = math.MaxInt64
	}
	rows, err := s.pool.Query(ctx, `SELECT `+responseCols+` FROM page_responses WHERE page_id = $1 AND id < $2 ORDER BY id DESC LIMIT $3`, id, before, limit)
	if err != nil {
		return nil, wrap("responses", err)
	}
	defer rows.Close()
	var out []Response
	for rows.Next() {
		r, err := scanResponse(rows)
		if err != nil {
			return nil, wrap("responses", err)
		}
		out = append(out, r)
	}
	return out, wrap("responses", rows.Err())
}

// wrap names a store error, leaving this package's own sentinels as they are.
func wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	for _, e := range []error{ErrNotFound, ErrLinkNotFound, ErrInvalid, ErrTooMany, ErrNotPending, ErrNoLinkKey, ErrLinkUnreadable, ErrClosing, ErrResponseTooLarge, ErrLinkDataFull, ErrAssetInUse, ErrAssetType, ErrStaleVersion} {
		if errors.Is(err, e) {
			return err
		}
	}
	return fmt.Errorf("pages: %s: %w", op, err)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
