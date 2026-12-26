package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// A page's capabilities in the store (capabilities.go, migration 0260).
// Every write locks the page's row (FOR UPDATE) and changes the granted set,
// the pending request and the log in one statement, so a log line never
// disagrees with the set it describes. Row-level security confines each to
// the caller's pages (and 0165's pages_team_guard a team's page to its
// managers), as every other page write.

// ErrNoCapRequest is a decision on a page with no pending request (or not
// the one the card names); ErrCapRequestChanged one on a page whose pending
// request is no longer the one the owner was shown (its fingerprint).
var (
	ErrNoCapRequest      = errors.New("pages: that page has no capability request waiting")
	ErrCapRequestChanged = errors.New("pages: that capability request changed")
)

// capState reads a page's capability columns (locked when lock), as the
// caller reads them.
func capState(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id int64, lock bool) (CapState, error) {
	sql := `SELECT capabilities, capability_origins, capability_request, capability_log FROM pages WHERE id = $1`
	if lock {
		sql += ` FOR UPDATE`
	}
	var names, origins []string
	var req, log []byte
	err := q.QueryRow(ctx, sql, id).Scan(&names, &origins, &req, &log)
	if errors.Is(err, pgx.ErrNoRows) {
		return CapState{}, ErrNotFound
	}
	if err != nil {
		return CapState{}, err
	}
	var st CapState
	set := make([]Capability, len(names))
	for i, n := range names {
		set[i] = Capability(n)
	}
	st.Granted = canonicalCaps(set, origins)
	if len(req) > 0 && string(req) != "null" {
		var r CapRequest
		if err := json.Unmarshal(req, &r); err != nil {
			return CapState{}, fmt.Errorf("pages: page %d's capability request: %w", id, err)
		}
		r.Caps = canonicalCaps(r.Caps.Set, r.Caps.Origins)
		st.Request = &r
	}
	if len(log) > 0 {
		if err := json.Unmarshal(log, &st.Log); err != nil {
			return CapState{}, fmt.Errorf("pages: page %d's capability log: %w", id, err)
		}
	}
	return st, nil
}

// writeCaps stores st as page id's capability columns.
func writeCaps(ctx context.Context, tx pgx.Tx, id int64, st CapState) error {
	var req []byte
	if st.Request != nil {
		var err error
		if req, err = json.Marshal(st.Request); err != nil {
			return err
		}
	}
	st.Log = trimLog(st.Log)
	log, err := json.Marshal(st.Log)
	if err != nil {
		return err
	}
	if st.Log == nil {
		log = []byte("[]")
	}
	origins := st.Granted.Origins
	if origins == nil {
		origins = []string{}
	}
	_, err = tx.Exec(ctx, `UPDATE pages SET capabilities = $2, capability_origins = $3, capability_request = $4, capability_log = $5 WHERE id = $1`,
		id, st.Granted.Names(), origins, req, log)
	return err
}

// trimLog bounds a log (newest first): its newest MaxCapRequestLog request
// lines and its newest MaxCapDecisionLog decision lines (granted, revoked,
// declined), each kind bounded apart, so an agent's requests never push out
// a person's decision and decisions never push out the newest request: the
// log always says who asked for what, and when.
func trimLog(log []CapEvent) []CapEvent {
	var out []CapEvent
	req, dec := 0, 0
	for _, e := range log {
		if e.Action == "requested" {
			if req++; req > MaxCapRequestLog {
				continue
			}
		} else if dec++; dec > MaxCapDecisionLog {
			continue
		}
		out = append(out, e)
	}
	return out
}

// logged is st with e first in its log.
func logged(st CapState, e CapEvent) CapState {
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	st.Log = append([]CapEvent{e}, st.Log...)
	return st
}

// Capabilities is page id's capabilities (the caller's page, any creator's).
func (s *PGStore) Capabilities(ctx context.Context, id int64) (CapState, error) {
	st, err := capState(ctx, s.pool, id, false)
	return st, wrap("capabilities", err)
}

// RequestCapabilities records r as page id's pending request for what it
// asks that the page is not granted (Caps.Missing), replacing any earlier
// request — returned as prev, whose card the caller withdraws. Nothing
// missing records nothing (stored false): the page already has all of it.
func (s *PGStore) RequestCapabilities(ctx context.Context, id int64, r CapRequest) (st CapState, prev *CapRequest, stored bool, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := capState(ctx, tx, id, true)
		if err != nil {
			return err
		}
		st = cur
		missing := cur.Granted.Missing(r.Caps)
		if missing.Empty() && len(missing.Origins) == 0 {
			return nil
		}
		prev = cur.Request
		r.Caps, r.AskID = missing, 0
		if r.At.IsZero() {
			r.At = time.Now().UTC()
		}
		cur.Request = &r
		cur = logged(cur, CapEvent{At: r.At, Action: "requested", Caps: missing, By: r.RequestedBy, Reason: r.Reason})
		if err := writeCaps(ctx, tx, id, cur); err != nil {
			return err
		}
		st, stored = cur, true
		return nil
	})
	return st, prev, stored, wrap("request capabilities", err)
}

// SetCapabilityAsk records the owner card askID as the one that decides page
// id's pending request — ONLY if that request is still the one the card
// describes (fingerprint) and has no card yet: ErrCapRequestChanged
// otherwise, whose card the caller withdraws.
func (s *PGStore) SetCapabilityAsk(ctx context.Context, id, askID int64, fingerprint string) error {
	return wrap("set capability ask", s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := capState(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.Request == nil || cur.Request.AskID != 0 || cur.Request.Fingerprint() != fingerprint {
			return ErrCapRequestChanged
		}
		cur.Request.AskID = askID
		return writeCaps(ctx, tx, id, cur)
	}))
}

// CapabilityRequestByAsk is the page whose pending request the owner card
// askID decides, and that request. ErrNotFound for any other card.
func (s *PGStore) CapabilityRequestByAsk(ctx context.Context, askID int64) (int64, CapRequest, error) {
	if askID <= 0 {
		return 0, CapRequest{}, ErrNotFound
	}
	var id int64
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, capability_request FROM pages
		WHERE capability_request IS NOT NULL AND capability_request->>'ask_id' = ($1::bigint)::text`, askID).Scan(&id, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, CapRequest{}, ErrNotFound
	}
	if err != nil {
		return 0, CapRequest{}, wrap("capability request by ask", err)
	}
	var r CapRequest
	if err := json.Unmarshal(raw, &r); err != nil {
		return 0, CapRequest{}, err
	}
	return id, r, nil
}

// DecideCapabilityRequest grants (adds to the granted set) or declines page
// id's pending request, once, logged as by (byUser the person). askID > 0
// decides only the request that card names (ErrNoCapRequest when the page's
// request is another one, or none); 0 decides whatever is pending (the page's
// own screen).
//
// fingerprint, when not "", must be the pending request's (Fingerprint):
// the owner's screen decides only the request it showed them
// (ErrCapRequestChanged otherwise, nothing decided).
func (s *PGStore) DecideCapabilityRequest(ctx context.Context, id, askID int64, fingerprint string, grant bool, by string, byUser int64) (CapState, *CapRequest, error) {
	var out CapState
	var decided *CapRequest
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := capState(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.Request == nil || (askID > 0 && cur.Request.AskID != askID) {
			return ErrNoCapRequest
		}
		if fingerprint != "" && cur.Request.Fingerprint() != fingerprint {
			return ErrCapRequestChanged
		}
		r := *cur.Request
		decided = &r
		cur.Request = nil
		action := "declined"
		if grant {
			action = "granted"
			cur.Granted = cur.Granted.Union(r.Caps)
		}
		cur = logged(cur, CapEvent{Action: action, Caps: r.Caps, By: by, ByUser: byUser, Reason: r.Reason})
		if err := writeCaps(ctx, tx, id, cur); err != nil {
			return err
		}
		out = cur
		return nil
	})
	return out, decided, wrap("decide capability request", err)
}

// SetCapabilities makes x page id's granted set exactly (the owner's toggles),
// logging what it added ("granted") and what it took away ("revoked") as by.
// A pending request is left as it is.
func (s *PGStore) SetCapabilities(ctx context.Context, id int64, x Caps, by string, byUser int64) (CapState, error) {
	x = canonicalCaps(x.Set, x.Origins)
	var out CapState
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := capState(ctx, tx, id, true)
		if err != nil {
			return err
		}
		added, removed := cur.Granted.Missing(x), x.Missing(cur.Granted)
		// An origin taken away while network stays is a revoke of that origin
		// (Missing puts network beside it).
		if removed.Has(CapNetwork) && x.Has(CapNetwork) && len(removed.Origins) > 0 {
			removed.Set = removeCap(removed.Set, CapNetwork)
		}
		if added.Has(CapNetwork) && cur.Granted.Has(CapNetwork) && len(added.Origins) > 0 {
			added.Set = removeCap(added.Set, CapNetwork)
		}
		if len(added.Set) == 0 && len(added.Origins) == 0 && len(removed.Set) == 0 && len(removed.Origins) == 0 {
			out = cur
			return nil
		}
		cur.Granted = x
		if len(removed.Set) > 0 || len(removed.Origins) > 0 {
			cur = logged(cur, CapEvent{Action: "revoked", Caps: removed, By: by, ByUser: byUser})
		}
		if len(added.Set) > 0 || len(added.Origins) > 0 {
			cur = logged(cur, CapEvent{Action: "granted", Caps: added, By: by, ByUser: byUser})
		}
		if err := writeCaps(ctx, tx, id, cur); err != nil {
			return err
		}
		out = cur
		return nil
	})
	return out, wrap("set capabilities", err)
}

func removeCap(set []Capability, c Capability) []Capability {
	var out []Capability
	for _, x := range set {
		if x != c {
			out = append(out, x)
		}
	}
	return out
}

// CapRequestCounts is how many capability requests were made since a time:
// on one page, on every page of that page's owner, and by one requester
// (its label) across them.
type CapRequestCounts struct {
	Page, Owner, By int
}

// RecentCapabilityRequests counts the "requested" lines of the logs since
// since — page id's, its owner's pages', and those whose requester is by —
// as the caller reads them. The logs are the record: a restart forgets
// nothing (each page keeps its newest MaxCapRequestLog requests, more than
// any hourly limit counts on one page).
func (s *PGStore) RecentCapabilityRequests(ctx context.Context, id int64, by string, since time.Time) (CapRequestCounts, error) {
	var c CapRequestCounts
	err := s.pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE p.id = $1),
			count(*),
			count(*) FILTER (WHERE e->>'by' = $2)
		FROM pages p, jsonb_array_elements(p.capability_log) e
		WHERE p.owner_id = (SELECT owner_id FROM pages WHERE id = $1)
			AND e->>'action' = 'requested' AND (e->>'at')::timestamptz > $3`, id, by, since).Scan(&c.Page, &c.Owner, &c.By)
	return c, wrap("recent capability requests", err)
}
