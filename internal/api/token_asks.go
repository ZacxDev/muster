package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
)

// ---------------------------------------------------------------------------
// THE OWNER-ASKS KEY (scope owner-asks, migration 0226; docs/attention.md "A
// key's asks", docs/auth.md "Token scopes").
//
// A scheduled job that alerts a person — a static health check, a backup
// verifier — needs exactly four things from muster: put a question to its
// owner with options, read back the answer on its next run, withdraw a
// question it no longer needs, and keep one page current. Before this it had
// two choices, both wrong: be an agent (an LLM run for every check) or hold
// the owner's full-access key.
//
//	POST /api/token-asks                 {question, options?, headline?, timeout_seconds?}
//	                                     201 {id, status, expires_at}
//	GET  /api/token-asks/{id}            200 {id, status, question, options, answer?, created_at, expires_at, resolved_at?}
//	POST /api/token-asks/{id}/cancel     200 the ask, cancelled; 409 {error, status} once it has left open
//	POST /api/token-pages                {title, blocks}         201 {page_id, version, title, size}
//	POST /api/token-pages/{id}/versions  {title?, blocks}        201 {page_id, version, title, size}
//
// 🔴 THE KEY IS THE SCOPE, IN THE STATEMENT. An ask stores the key that raised
// it (attention_asks.api_token_id) and a page the key that made it
// (pages.api_token_id); every read, cancel and version names the calling key
// in its own WHERE clause (attention.GetByToken / CancelByToken, pages
// creatorClause). So one owner's two keys never reach each other's asks or
// pages, and the 404 of another key's ask is the 404 of no ask at all.
//
// 🔴 ONLY THIS SCOPE, EVEN AGAINST A FULL KEY. These routes are
// explicitScopeRoutes: a full-access key is refused them (an ask belongs to
// the key that made it, and a full key would make asks no key can read
// back), and an owner-asks key is refused every other route
// (tokenScopeRoutes). The door (requirePersonalTokenOnlySaying) refuses the
// hook token, sessions, agents, mirrors, plugins and devices before that.
//
// 🔴 MUSTER'S OWN ASKER, LABELLED WITH THE KEY'S NAME. The ask is a system ask
// (nobody waits on it in a session; its answer is read back) whose label is
// the key's name, so the owner sees which job asks. It is filed with its push
// and its redraw, and WITHOUT generated suggestions or a generated headline:
// the job states its own, and an alert path stays free of model calls.
// ---------------------------------------------------------------------------

// The routes.
const (
	tokenAsksPath        = "/api/token-asks"
	tokenAskPath         = "/api/token-asks/{id}"
	tokenAskCancelPath   = "/api/token-asks/{id}/cancel"
	tokenPagesPath       = "/api/token-pages"
	tokenPageVersionPath = "/api/token-pages/{id}/versions"
)

// tokenAsksRoutesText is the owner-asks scope's routes, as its words name them.
const tokenAsksRoutesText = "POST " + tokenAsksPath + ", GET " + tokenAskPath + ", POST " + tokenAskCancelPath +
	", POST " + tokenPagesPath + " and POST " + tokenPageVersionPath

// TokenAsksNeedKey is the door's refusal: 403 for another bearer, 401 for none.
const TokenAsksNeedKey = "these routes take an owner-asks access key (mst_…, requested with `muster token request --scope owner-asks`); " +
	"a full-access key, the shared hook token, a session and agent, officer, mirror and plugin credentials are refused"

// tokenAskMaxBody bounds an ask's request: the question's and options' own
// bounds, with room for the JSON around them.
const tokenAskMaxBody = 64 << 10

// tokenAskNotFound is the one 404 body for an ask: none, or another key's.
const tokenAskNotFound = "no such ask"

func (s *Server) registerTokenAskRoutes(mux Mux) {
	door := func(h http.HandlerFunc) http.HandlerFunc {
		return s.requirePersonalTokenOnlySaying(TokenAsksNeedKey, h)
	}
	mux.HandleFunc("POST "+tokenAsksPath, door(s.handleTokenAskCreate))
	mux.HandleFunc("GET "+tokenAskPath, door(s.handleTokenAskGet))
	mux.HandleFunc("POST "+tokenAskCancelPath, door(s.handleTokenAskCancel))
	mux.HandleFunc("POST "+tokenPagesPath, door(s.handleTokenPageCreate))
	mux.HandleFunc("POST "+tokenPageVersionPath, door(s.handleTokenPageVersion))
}

// tokenAskKey is the calling owner-asks key, or ok false (and the 403
// written) for anything else. The scope check in admitAPIToken already ran;
// this is the handler's own, so a handler reached another way still refuses.
func (s *Server) tokenAskKey(w http.ResponseWriter, r *http.Request) (apitokens.Token, bool) {
	p, ok := authz.From(r.Context())
	tok, has := apiTokenFromContext(r.Context())
	if !ok || p.Team || p.UserID <= 0 || p.Via != authz.ViaToken || !has || tok.ID <= 0 || tok.Scope != apitokens.ScopeOwnerAsks {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": TokenAsksNeedKey})
		return apitokens.Token{}, false
	}
	return tok, true
}

// tokenAskLabel is the asker the owner sees: "access key <name>", or which
// key. 🔴 ALWAYS UNDER ITS OWN PREFIX: older code recognises muster's own
// asks by label alone (an officer's "officer …", a step-up card's
// "step-up", muster's "muster"), and a key's name is the requesting
// machine's words, so a bare name could pass for any of them (audit #1326
// round 1).
func tokenAskLabel(tok apitokens.Token) string {
	if n := strings.TrimSpace(tok.Name); n != "" {
		return tokenAskLabelPrefix + n
	}
	return tokenAskLabelPrefix + strconv.FormatInt(tok.ID, 10)
}

// tokenAskLabelPrefix starts every key's ask label.
const tokenAskLabelPrefix = "access key "

// decodeStrict reads one JSON object of v's fields under max bytes: 413 past
// it, 400 for anything else that is not exactly that.
func decodeStrict(w http.ResponseWriter, r *http.Request, max int64, v any, shape string) (string, int) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return "the request is larger than " + strconv.FormatInt(max>>10, 10) + " KiB", http.StatusRequestEntityTooLarge
		}
		return "the request could not be read", http.StatusBadRequest
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return "the body is one JSON object " + shape + ": " + err.Error(), http.StatusBadRequest
	}
	if dec.More() {
		return "the body is one JSON object, and something follows it", http.StatusBadRequest
	}
	return "", 0
}

func (s *Server) handleTokenAskCreate(w http.ResponseWriter, r *http.Request) {
	tok, ok := s.tokenAskKey(w, r)
	if !ok {
		return
	}
	if s.ext.Attention == nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "this server has no attention queue"})
		return
	}
	var in struct {
		Question       string   `json:"question"`
		Options        []string `json:"options"`
		Headline       string   `json:"headline"`
		TimeoutSeconds int      `json:"timeout_seconds"`
	}
	if bad, code := decodeStrict(w, r, tokenAskMaxBody, &in, "{question, options?, headline?, timeout_seconds?}"); bad != "" {
		s.writeJSON(w, code, map[string]any{"error": bad})
		return
	}
	a, err := s.ext.Attention.Create(r.Context(), attention.New{
		Asker:      attention.Asker{System: true, Label: tokenAskLabel(tok)},
		Question:   in.Question,
		Options:    in.Options,
		Headline:   in.Headline,
		Timeout:    time.Duration(in.TimeoutSeconds) * time.Second,
		APITokenID: tok.ID,
	})
	switch {
	case errors.Is(err, attention.ErrInvalid):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), attention.ErrInvalid.Error()+": ")})
		return
	case errors.Is(err, attention.ErrTooMany), errors.Is(err, attention.ErrTooManyForKey):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": strings.TrimPrefix(err.Error(), "attention: ")})
		return
	case err != nil:
		s.logger.Printf("token-asks: key %d: create: %v", tok.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the ask could not be filed"})
		return
	}
	s.tokenAskFiled(a)
	s.logger.Printf("token-asks: key %d (%s) asked user %d: ask %d", tok.ID, tokenAskLabel(tok), a.Owner, a.ID)
	s.writeJSON(w, http.StatusCreated, map[string]any{"id": a.ID, "status": a.Status, "expires_at": a.ExpiresAt.UTC()})
}

// tokenAskFiled is askFiled without the generated suggestions and headline:
// the owner's push and the queue's redraw.
func (s *Server) tokenAskFiled(a attention.Ask) {
	s.attentionNotify(a.Owner, s.askPushItem(s.attentionPrincipal(context.Background(), a.Owner), a))
	s.attentionChanged(a.Owner, attentionAskKey(a.ID))
}

// tokenAskView is what the key reads back about its ask.
func tokenAskView(a attention.Ask) map[string]any {
	out := map[string]any{"id": a.ID, "status": a.Status, "question": a.Question, "options": a.Options,
		"created_at": a.CreatedAt.UTC(), "expires_at": a.ExpiresAt.UTC()}
	if a.Options == nil {
		out["options"] = []string{}
	}
	if a.Status == attention.Answered || a.Status == attention.AnsweredInSession {
		out["answer"] = a.Answer
	}
	if !a.ResolvedAt.IsZero() {
		out["resolved_at"] = a.ResolvedAt.UTC()
	}
	return out
}

func tokenAskIDParam(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) handleTokenAskGet(w http.ResponseWriter, r *http.Request) {
	tok, ok := s.tokenAskKey(w, r)
	if !ok {
		return
	}
	id, ok := tokenAskIDParam(r)
	if !ok || s.ext.Attention == nil {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": tokenAskNotFound})
		return
	}
	a, err := s.ext.Attention.GetByToken(r.Context(), id, tok.ID)
	switch {
	case errors.Is(err, attention.ErrNotFound):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": tokenAskNotFound})
		return
	case err != nil:
		s.logger.Printf("token-asks: key %d: read ask %d: %v", tok.ID, id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the ask could not be read"})
		return
	}
	s.writeJSON(w, http.StatusOK, tokenAskView(a))
}

func (s *Server) handleTokenAskCancel(w http.ResponseWriter, r *http.Request) {
	tok, ok := s.tokenAskKey(w, r)
	if !ok {
		return
	}
	id, ok := tokenAskIDParam(r)
	if !ok || s.ext.Attention == nil {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": tokenAskNotFound})
		return
	}
	a, err := s.ext.Attention.CancelByToken(r.Context(), id, tok.ID)
	switch {
	case errors.Is(err, attention.ErrNotFound):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": tokenAskNotFound})
		return
	case errors.Is(err, attention.ErrNotOpen):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "the ask is no longer open (it is " + string(a.Status) + ")", "status": a.Status})
		return
	case err != nil:
		s.logger.Printf("token-asks: key %d: cancel ask %d: %v", tok.ID, id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the ask could not be cancelled"})
		return
	}
	s.askSettled(a)
	s.writeJSON(w, http.StatusOK, tokenAskView(a))
}

// tokenPageBody is a token page's request: its title (required to create)
// and its blocks.
type tokenPageBody struct {
	Title  *string         `json:"title"`
	Blocks json.RawMessage `json:"blocks"`
}

// tokenPageWrite is a token page's create (id 0) or next version: the key is
// its creator (pages.Creator.APITokenID), the page is ROLLING (it never
// fills), and a version is never pushed to the owner.
func (s *Server) tokenPageWrite(w http.ResponseWriter, r *http.Request, id int64) {
	tok, ok := s.tokenAskKey(w, r)
	if !ok {
		return
	}
	if !s.pagesOn() {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "shareable pages are off on this server"})
		return
	}
	var in tokenPageBody
	if bad, code := decodeStrict(w, r, pagePublishMaxBody, &in, "{title, blocks}"); bad != "" {
		s.writeJSON(w, code, map[string]any{"error": bad})
		return
	}
	if !hasBlocks(in.Blocks) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "blocks is required: a list of blocks"})
		return
	}
	title, blocks, size, refusal := pageVersionInput(in.Title, id == 0, in.Blocks)
	if refusal != "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": refusal})
		return
	}
	c := pages.Creator{APITokenID: tok.ID, Label: pagePublishLabel(tok.Name), RollingVersions: true}
	var pg pages.Page
	var v pages.Version
	var err error
	if id == 0 {
		pg, v, err = s.ext.Pages.Create(r.Context(), c, title, blocks, size)
	} else {
		if in.Title == nil {
			// No new title: keep the page's (AddVersion writes the one it is given).
			cur, gerr := s.ext.Pages.PageFor(r.Context(), c, id)
			if gerr != nil {
				err = gerr
			}
			title = cur.Title
		}
		if err == nil {
			pg, v, err = s.ext.Pages.AddVersion(r.Context(), c, id, title, blocks, size)
		}
	}
	switch {
	case errors.Is(err, pages.ErrNotFound):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound})
		return
	case errors.Is(err, pages.ErrTooMany):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": strings.TrimPrefix(err.Error(), pages.ErrTooMany.Error()+": "), "error_code": pagePublishFull})
		return
	case errors.Is(err, pages.ErrInvalid):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), pages.ErrInvalid.Error()+": ")})
		return
	case err != nil:
		s.logger.Printf("token-pages: key %d: page %d: %v", tok.ID, id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the page could not be published"})
		return
	}
	s.writeJSON(w, http.StatusCreated, withPageNotes(map[string]any{"page_id": pg.ID, "version": v.Version, "title": pg.Title,
		"size": pageSizeLine(size)}, blocks))
}

func (s *Server) handleTokenPageCreate(w http.ResponseWriter, r *http.Request) {
	s.tokenPageWrite(w, r, 0)
}

func (s *Server) handleTokenPageVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := pageIDParam(r)
	if !ok {
		if _, ok := s.tokenAskKey(w, r); ok {
			s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound})
		}
		return
	}
	s.tokenPageWrite(w, r, id)
}
