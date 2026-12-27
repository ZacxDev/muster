package pages

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// AN OFFICER'S PAGE (migration 0203; docs/pages.md "An officer's page").
//
// An officer keeps at most ONE page, found by the officer (pages.officer_id,
// unique per owner) and never by the instance that published it: its
// instances are replaced (a new agent row, a restart, a pod officer or a host
// one) and each must reach the same page. So these two methods take the
// officer's id, not a Creator's scope (creatorClause).
//
// 🔴 THE CALLER'S PRINCIPAL IS THE OFFICER'S OWNER. The page is looked up
// among the pages owned by muster.uid and a new one is owned by it (owner_id's
// default), so the caller runs them as the officer's owner — internal/api
// runs officer_page_publish under the officer principal of the officer it
// bound the calling instance to. Another officer names another page; a
// caller of another owner sees none of these rows.

// MaxOfficerIDBytes bounds pages.officer_id (0203's CHECK: 1 to 200).
const MaxOfficerIDBytes = 200

// PublishOfficerPage publishes officer's page as instance c (an agent:
// c.AgentID > 0): it makes the page, with version 1, when the owner has none
// for officer (created true), and otherwise adds the next version to it and
// makes it current. Either way the page is ROLLING (it keeps its newest
// MaxRollingVersions, dropping the oldest version nothing references: never
// ErrTooMany unless every older one is referenced) and its creator moves to c
// (agent_id and creator_label: the instance that published its newest
// version). A new page counts toward MaxPagesPerOwner (ErrTooMany).
func (s *PGStore) PublishOfficerPage(ctx context.Context, c Creator, officer, title string, blocks []Block, size int) (Page, Version, bool, error) {
	if c.AgentID <= 0 || c.MirrorHost != "" {
		return Page{}, Version{}, false, fmt.Errorf("pages: officer page: published by an officer's instance (an agent) only")
	}
	if officer == "" || len(officer) > MaxOfficerIDBytes {
		return Page{}, Version{}, false, fmt.Errorf("%w: an officer's id is 1 to %d bytes", ErrInvalid, MaxOfficerIDBytes)
	}
	p, v, created, err := s.publishOfficerPage(ctx, c, officer, title, blocks, size)
	if isOfficerPageRace(err) {
		// Two first publishes raced and the other made the page: this one
		// adds its version to it.
		p, v, created, err = s.publishOfficerPage(ctx, c, officer, title, blocks, size)
	}
	if err != nil {
		return Page{}, Version{}, false, wrap("publish officer page", err)
	}
	return p, v, created, nil
}

// isOfficerPageRace reports whether err is the unique index of 0203 refusing
// a second page for one officer.
func isOfficerPageRace(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505" && pe.ConstraintName == "pages_one_per_officer"
}

func (s *PGStore) publishOfficerPage(ctx context.Context, c Creator, officer, title string, blocks []Block, size int) (Page, Version, bool, error) {
	var p Page
	var v Version
	created := false
	label := truncate(c.Label, 200)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		p, err = scanPage(tx.QueryRow(ctx, `SELECT `+pageCols+` FROM pages p
			WHERE p.owner_id = nullif(current_setting('muster.uid', true), '')::bigint AND p.officer_id = $1 FOR UPDATE`, officer))
		if errors.Is(err, ErrNotFound) {
			created = true
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM pages WHERE owner_id = nullif(current_setting('muster.uid', true), '')::bigint`).Scan(&n); err != nil {
				return err
			}
			if n >= MaxPagesPerOwner {
				return fmt.Errorf("%w: your owner has %d pages, the most one owner may", ErrTooMany, n)
			}
			var byUser any
			if c.ByUser > 0 {
				byUser = c.ByUser
			}
			if p, err = scanPage(tx.QueryRow(ctx, `INSERT INTO pages AS p (title, agent_id, creator_label, created_by_user, rolling_versions, officer_id)
				VALUES ($1, $2, $3, $4, true, $5) RETURNING `+pageCols, title, c.AgentID, label, byUser, officer)); err != nil {
				return err
			}
			v, err = insertVersion(ctx, tx, c, p.ID, 1, title, versionExtras{}, blocks, size, label)
			return err
		}
		if err != nil {
			return err
		}
		var last, held int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(v.version), 0), count(v.version) FROM page_versions v WHERE v.page_id = $1`, p.ID).Scan(&last, &held); err != nil {
			return err
		}
		// An officer publishes every run: the page rolls, never fills.
		if err := rollingDrop(ctx, tx, p.ID, held); err != nil {
			return err
		}
		if v, err = insertVersion(ctx, tx, c, p.ID, last+1, title, versionExtras{}, blocks, size, label); err != nil {
			return err
		}
		p, err = scanPage(tx.QueryRow(ctx, `UPDATE pages p SET current_version = $2, title = $3, updated_at = now(), rolling_versions = true,
			agent_id = $4, creator_label = $5 WHERE p.id = $1 RETURNING `+pageCols, p.ID, last+1, title, c.AgentID, label))
		return err
	})
	return p, v, created, err
}

// OfficerPage is officer's page of owner, as the caller reads it (row-level
// security: the owner, or a member of the owner team); ErrNotFound when the
// officer has none, or the caller cannot see it.
func (s *PGStore) OfficerPage(ctx context.Context, owner int64, officer string) (Page, error) {
	return scanPage(s.pool.QueryRow(ctx, `SELECT `+pageCols+` FROM pages p WHERE p.owner_id = $1 AND p.officer_id = $2`, owner, officer))
}
