package mirrorhost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE HOST'S HALF OF THE SEARCH (mirror/cairnsearch.go): the hunks of the
// entries in one mirrored Claude Code session's store that match a query, read
// with THIS HOST's own Cairn client — the arc read's rules (cairnarc.go): the
// client routes by --repo, the session must be the one its window runs now,
// and the exit code decides.
//
// 🔴 ONE FIXED ARGV, THE QUERY ITS LAST ELEMENT AFTER `--`:
//
//	cairn search --json --repo <cwd> -- <query>
//
// exec'd directly (no shell), so the query is never a word a shell or the
// client's own option parser reads. The query is validated again here
// (mirror.ValidCairnSearchQuery) whatever muster checked. Entries only: no
// transcript verb (`cairn log`) is ever run.
//
// 🔴 THE EXIT CODE AND THE DOCUMENT'S STATUS DECIDE TOGETHER (the client's
// legend), never prose:
//
//   - 0 with `search-hit` (hunks) or `search-no-match` (none): served, live or
//     from the client's cache — served_from says which;
//   - 0 with `scope-absent`: the store holds no scope for the repo that this
//     credential can read (absent or not readable: it does not say which);
//   - 3 with NO document: the store is unreachable and there is no cache —
//     nothing was read (cairn-unreachable);
//   - 3 WITH a `search-unreadable` document: the scope was read, but no entry
//     in it parsed (scope-unreadable) — NOT unreachable;
//   - 2 usage (below), 5 the store's archive was refused, 11 the repo is
//     unrouted; anything else, or a status that does not match its exit, is
//     cairn-error.
//
// A document's `malformed` (entries in scope that could not be read) makes a
// served answer PARTIAL, and its count is carried.
//
// 🔴 "TOO OLD" IS EXIT 2 AND THE CLIENT NAMING THE MISSING PIECE. A client
// that predates `search --json` refuses the flag with a usage exit, saying so
// on stderr (`search does not accept "--json"`), and one that predates the
// verb says `unknown subcommand`. So the rule (cairnSearchTooOld): exit 2 AND
// the first cairnSearchStderrMax bytes of stderr contain `--json` or
// `unknown subcommand`. Any other exit 2 is a usage refusal (cairn-error): the
// argv is fixed, so it is not the chief's to fix. stderr is read ONLY for this
// rule and never forwarded (it may name a store).

const (
	// cairnSearchCallTimeout bounds the search's one client call: a live
	// search syncs before it searches, so it gets longer than a read verb,
	// still inside the hub's wait.
	cairnSearchCallTimeout = 12 * time.Second
	// cairnSearchStderrMax caps the stderr kept for the too-old rule.
	cairnSearchStderrMax = 4 << 10
)

// CairnSearchRunner is CairnRunner with the client's stderr as well (capped,
// read only for the too-old rule) and whether stdout passed its cap.
type CairnSearchRunner func(ctx context.Context, bin string, args []string) (stdout, stderr []byte, truncated bool, exit int, err error)

// execCairnSearch is the real CairnSearchRunner: execCairn, keeping stderr.
func execCairnSearch(ctx context.Context, bin string, args []string) ([]byte, []byte, bool, int, error) {
	var errb limitedBuffer
	errb.max = cairnSearchStderrMax
	out, truncated, code, err := runCairnProcess(ctx, bin, args, &errb)
	return out, errb.Bytes(), truncated, code, err
}

// CairnSearchArgs is the search's argv after the client's name: fixed, the
// query its last element after "--".
func CairnSearchArgs(cwd, query string) []string {
	return []string{"search", "--json", "--repo", cwd, "--", query}
}

// cairnSearchTooOld is the too-old rule: a usage exit whose stderr names the
// flag or the verb as unknown.
func cairnSearchTooOld(code int, stderr []byte) bool {
	if code != cairnExitUsage {
		return false
	}
	e := bytes.ToLower(stderr)
	return bytes.Contains(e, []byte("--json")) || bytes.Contains(e, []byte("unknown subcommand"))
}

// searchDoc is `cairn search --json`'s document (schema 1). Unknown fields
// are ignored, so the client may add any.
type searchDoc struct {
	Schema          *int     `json:"schema"`
	Verb            string   `json:"verb"`
	Status          string   `json:"status"`
	Scope           string   `json:"scope"`
	Query           string   `json:"query"`
	Threshold       *float64 `json:"threshold"`
	ServedFrom      string   `json:"served_from"`
	StateDetail     string   `json:"state_detail"`
	EntriesSearched *int     `json:"entries_searched"`
	HunksTotal      *int     `json:"hunks_total"`
	// Malformed is read for its length only: each element's shape is the
	// client's (`cairn recall --json`'s), and none of it is shown.
	Malformed []json.RawMessage `json:"malformed"`
	Hunks     *[]struct {
		Entry               string  `json:"entry"`
		Heading             string  `json:"heading"`
		Path                string  `json:"path"`
		LineStart           int     `json:"line_start"`
		LineEnd             int     `json:"line_end"`
		Score               float64 `json:"score"`
		Kind                string  `json:"kind"`
		Sensitivity         string  `json:"sensitivity"`
		SensitivityDeclared bool    `json:"sensitivity_declared"`
		DeclaredSensitivity string  `json:"declared_sensitivity"`
		Text                string  `json:"text"`
		Session             string  `json:"session"`
	} `json:"hunks"`
}

// The document's own statuses.
const (
	cairnSearchHit        = "search-hit"
	cairnSearchNoMatch    = "search-no-match"
	cairnSearchUnreadable = "search-unreadable"
	cairnSearchNoScope    = "scope-absent"
)

// Search is the search of the store of the session whose working directory
// is cwd, for query. It never fails: every outcome is a status.
func (r *CairnReader) Search(ctx context.Context, cwd, query string) mirror.CairnSearch {
	bin, refused := r.preflight(cwd, "the Cairn search")
	if refused != nil {
		return mirror.CairnSearch{Status: refused.Status, Detail: refused.Detail}
	}
	if why := mirror.ValidCairnSearchQuery(query); why != "" {
		return mirror.CairnSearch{Status: mirror.CairnError, Detail: "the query was refused on this host: " + why}
	}
	run := r.RunSearch
	if run == nil {
		run = execCairnSearch
	}
	var (
		out, stderr []byte
		truncated   bool
		code        int
	)
	err := r.bounded(ctx, r.SearchTimeout, cairnSearchCallTimeout, func(cctx context.Context) error {
		var rerr error
		out, stderr, truncated, code, rerr = run(cctx, bin, CairnSearchArgs(cwd, query))
		return rerr
	})
	if err != nil {
		f := failed(err)
		return mirror.CairnSearch{Status: f.Status, Detail: f.Detail}
	}
	switch {
	case cairnSearchTooOld(code, stderr):
		return mirror.CairnSearch{Status: mirror.CairnTooOld, Detail: "this host's Cairn client predates `cairn search --json`; upgrade it"}
	case truncated:
		return mirror.CairnSearch{Status: mirror.CairnError, Detail: fmt.Sprintf("cairn search answered more than %d bytes; nothing of it was read", cairnStdoutMax)}
	case code == cairnExitUnreachable:
		// With a search-unreadable document, the scope WAS read; without one,
		// nothing was.
		if len(bytes.TrimSpace(out)) > 0 {
			if doc, ok := decodeSearchDoc(out); ok && doc.Status == cairnSearchUnreadable {
				return mirror.CairnSearch{Status: mirror.CairnSearchScopeUnreadable, Malformed: len(doc.Malformed),
					Detail: "cairn search exited 3 with search-unreadable: the scope was read, but none of its entries could be parsed"}
			}
		}
		return mirror.CairnSearch{Status: mirror.CairnUnreachable, Detail: "cairn search exited 3: the store is unreachable and there is no cache; nothing was read"}
	case code != cairnExitOK:
		b := byExit("search", code)
		return mirror.CairnSearch{Status: b.Status, Detail: b.Detail}
	}
	return parseSearchDoc(out)
}

// decodeSearchDoc is out as exactly one JSON object of schema 1 (a missing
// schema is taken as 1), unknown fields ignored.
func decodeSearchDoc(out []byte) (searchDoc, bool) {
	dec := json.NewDecoder(bytes.NewReader(out))
	var doc searchDoc
	if err := dec.Decode(&doc); err != nil {
		return searchDoc{}, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return searchDoc{}, false
	}
	if doc.Schema != nil && *doc.Schema != 1 {
		return searchDoc{}, false
	}
	return doc, true
}

// parseSearchDoc is an exit-0 document as an answer: strict enough that a
// document missing what the answer states is an error, never a guess.
func parseSearchDoc(out []byte) mirror.CairnSearch {
	bad := func(why string) mirror.CairnSearch {
		return mirror.CairnSearch{Status: mirror.CairnError, Detail: "cairn search exited 0 with " + why}
	}
	doc, ok := decodeSearchDoc(out)
	if !ok {
		return bad("an answer that is not one schema-1 JSON object")
	}
	switch doc.Status {
	case cairnSearchNoScope:
		return mirror.CairnSearch{Status: mirror.CairnSearchScopeAbsent,
			Detail: "the store holds no scope for the session's repo that this host's Cairn credential can read (absent, or not readable)"}
	case cairnSearchHit, cairnSearchNoMatch:
	default:
		return bad("an unknown status")
	}
	switch {
	case doc.Hunks == nil:
		return bad("no hunks list")
	case doc.ServedFrom != mirror.CairnServedLive && doc.ServedFrom != mirror.CairnServedCache:
		return bad("an unknown served_from")
	case doc.EntriesSearched == nil || doc.HunksTotal == nil || doc.Threshold == nil:
		return bad("an answer missing its counts")
	case (doc.Status == cairnSearchHit) != (len(*doc.Hunks) > 0):
		return bad("a status its hunks contradict")
	}
	s := mirror.CairnSearch{Status: mirror.CairnNoHits, ServedFrom: doc.ServedFrom, Threshold: *doc.Threshold,
		EntriesSearched: *doc.EntriesSearched, HunksTotal: *doc.HunksTotal, Matched: len(*doc.Hunks),
		Malformed: len(doc.Malformed), StateDetail: doc.StateDetail}
	for _, h := range *doc.Hunks {
		s.Hunks = append(s.Hunks, mirror.CairnHunk{Entry: h.Entry, Heading: h.Heading, Path: h.Path,
			LineStart: h.LineStart, LineEnd: h.LineEnd, Score: h.Score, Kind: h.Kind,
			Sensitivity: h.Sensitivity, SensitivityDeclared: h.SensitivityDeclared, DeclaredSensitivity: h.DeclaredSensitivity,
			Text: h.Text, Session: h.Session})
	}
	if doc.Status == cairnSearchHit {
		s.Status = mirror.CairnHits
	}
	return s
}

// cairnSearch answers a search: the store of the Claude Code session m.Gen,
// which must be the session m's window runs NOW (cairnSessionCwd), for
// m.CairnQuery.
func (h *hostSide) cairnSearch(m mirror.Msg) {
	reply := func(s mirror.CairnSearch) {
		s.ReadAt = h.c.cairn.now().UnixMilli()
		n := mirror.NormalizeCairnSearch(s)
		_ = h.send(mirror.Msg{Type: mirror.TypeCairnSearched, ID: m.ID, CairnSearch: &n})
	}
	if err := h.allowed(m); err != nil {
		h.c.log.Printf("muster-mirror: search in %q%s refused: %v", m.Session, windowSuffix(m.Window), err)
		_ = h.send(mirror.Msg{Type: mirror.TypeCairnSearched, ID: m.ID, Error: err.Error()})
		return
	}
	if !h.c.cairn.On {
		reply(h.c.cairn.Search(h.ctx, "", ""))
		return
	}
	_, cwd, ok := h.cairnSessionCwd(m)
	if !ok {
		reply(mirror.CairnSearch{Status: mirror.CairnNotVisible, Detail: cairnNotHere})
		return
	}
	rctx, cancel := context.WithTimeout(h.ctx, cairnReadTimeout)
	defer cancel()
	reply(h.c.cairn.Search(rctx, cwd, m.CairnQuery))
}
