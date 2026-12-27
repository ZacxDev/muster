package pages

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// What an embed of a page needs of it (embed.go), read under the caller's
// principal like every page: a page the caller cannot see is absent, exactly
// as one that does not exist.

// EmbedTarget is a page as an embed of it is decided and drawn: its CURRENT
// version's title and summary.
type EmbedTarget struct {
	Page
	Summary string
	// Published is when the version shown was made. (The page's own
	// updated_at also moves when someone answers it, which is not the
	// reader's to see.)
	Published time.Time
	// ShareToken is the token of its live reusable link, "" when it has none
	// or it cannot be opened. 🔴 A hash-only link's token is nowhere, so a page
	// shared only through one of those reads as not shared: no embed can open
	// it.
	ShareToken string
}

// EmbedSource is what an embed's image and words are made from.
type EmbedSource struct {
	PageID  int64
	Version int
	Cover   string
	Blocks  []Block
	// Images are the version's image assets.
	Images []Asset
}

// SameCreator reports whether whoever made page a may read page b with the
// page tools: one owner's, and made by the same agent, key or machine. It is
// creatorClause's rule over two rows (TestSameCreatorIsThePageToolsOwnScope).
func SameCreator(a, b Page) bool {
	if a.OwnerID != b.OwnerID || a.OwnerID <= 0 {
		return false
	}
	x, y := a.Creator, b.Creator
	switch {
	case x.AgentID > 0:
		return x.AgentID == y.AgentID
	case x.APITokenID > 0:
		return x.APITokenID == y.APITokenID
	}
	return x.MirrorHost != "" && y.AgentID <= 0 && y.APITokenID <= 0 && x.MirrorHost == y.MirrorHost
}

// EmbedTargets reads pages ids.
func (s *PGStore) EmbedTargets(ctx context.Context, ids []int64) (map[int64]EmbedTarget, error) {
	out := map[int64]EmbedTarget{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+pageCols+`, v.title, v.summary, v.created_at, coalesce(l.token_sha256, ''), l.token_sealed
		FROM pages p
		JOIN page_versions v ON v.page_id = p.id AND v.owner_id = p.owner_id AND v.version = p.current_version
		LEFT JOIN page_links l ON l.page_id = p.id AND l.owner_id = p.owner_id AND l.reusable AND l.state = 'live'
		WHERE p.id = ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, wrap("embed targets", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t EmbedTarget
		var title, hash string
		var sealed []byte
		p, err := scanPage(rows, &title, &t.Summary, &t.Published, &hash, &sealed)
		if err != nil {
			return nil, wrap("embed targets", err)
		}
		t.Page = p
		t.Title = title
		if s.seal != nil && hash != "" {
			if tok, err := s.seal.open(p.OwnerID, p.ID, hash, sealed); err == nil {
				t.ShareToken = tok
			}
		}
		out[p.ID] = t
	}
	return out, wrap("embed targets", rows.Err())
}

// EmbedSources reads pages ids' current versions.
func (s *PGStore) EmbedSources(ctx context.Context, ids []int64) ([]EmbedSource, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT v.page_id, v.version, v.cover, v.blocks,
		coalesce((SELECT jsonb_agg(jsonb_build_object('PublicID', a.public_id, 'ContentType', a.content_type, 'Size', a.size_bytes, 'PageID', a.page_id))
			FROM page_version_assets r JOIN page_assets a ON a.page_id = r.page_id AND a.public_id = r.asset_id AND a.owner_id = r.owner_id
			WHERE r.page_id = v.page_id AND r.version = v.version AND a.content_type LIKE 'image/%'), '[]'::jsonb)
		FROM pages p
		JOIN page_versions v ON v.page_id = p.id AND v.owner_id = p.owner_id AND v.version = p.current_version
		WHERE p.id = ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, wrap("embed sources", err)
	}
	defer rows.Close()
	var out []EmbedSource
	for rows.Next() {
		var x EmbedSource
		var blocks, images []byte
		if err := rows.Scan(&x.PageID, &x.Version, &x.Cover, &blocks, &images); err != nil {
			return nil, wrap("embed sources", err)
		}
		if err := errors.Join(json.Unmarshal(blocks, &x.Blocks), json.Unmarshal(images, &x.Images)); err != nil {
			return nil, wrap("embed sources", err)
		}
		out = append(out, x)
	}
	return out, wrap("embed sources", rows.Err())
}

// LinksByTokens reads the live links tokens name, by their hashes, as
// LinkByToken reads one.
func (s *PGStore) LinksByTokens(ctx context.Context, tokens []string) (map[string]Link, error) {
	out := map[string]Link{}
	byHash := map[string]string{}
	var hashes []string
	for _, t := range tokens {
		if TokenShapeOK(t) {
			h := TokenHash(t)
			byHash[h] = t
			hashes = append(hashes, h)
		}
	}
	if len(hashes) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(sys(ctx), `SELECT `+linkCols+` FROM page_links WHERE token_sha256 = ANY($1) AND state = 'live'`, hashes)
	if err != nil {
		return nil, wrap("links by tokens", err)
	}
	defer rows.Close()
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, wrap("links by tokens", err)
		}
		tok := byHash[l.TokenSHA256]
		if tok == "" || subtle.ConstantTimeCompare([]byte(l.TokenSHA256), []byte(TokenHash(tok))) != 1 {
			continue
		}
		l.Token = tok
		out[tok] = l
	}
	return out, wrap("links by tokens", rows.Err())
}

// checkPageBlocks refuses a version of page whose page blocks name a page its
// writer c may not embed: one c could not read with the page tools (PageFor's
// own scope, and of page's owner), unless the caller vouched for it (reach:
// WithEmbeddable).
//
// 🔴 ONE SENTENCE FOR A PAGE THAT DOES NOT EXIST AND ONE THAT IS NOT YOURS,
// naming nothing of it: the refusal must not tell an agent which ids are
// pages.
func checkPageBlocks(ctx context.Context, tx pgx.Tx, c Creator, page int64, reach map[int64]bool, blocks []Block) error {
	refs := PageRefs(blocks)
	if len(refs) == 0 {
		return nil
	}
	where, args := creatorClause(c, 3)
	rows, err := tx.Query(ctx, `SELECT p.id FROM pages p WHERE p.id = ANY($1::bigint[])
		AND p.owner_id = (SELECT owner_id FROM pages WHERE id = $2)`+where, append([]any{refs, page}, args...)...)
	if err != nil {
		return err
	}
	mine, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	ok := map[int64]bool{}
	for _, id := range mine {
		ok[id] = true
	}
	for i, b := range blocks {
		switch {
		case b.Type != BlockPage:
		case b.Page == page:
			return invalid("block %d (page): a page cannot embed itself", i+1)
		case !ok[b.Page] && !reach[b.Page]:
			return invalid("block %d (page): there is no page %d you can embed: name a page you made", i+1, b.Page)
		}
	}
	return nil
}
