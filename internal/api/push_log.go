package api

import (
	"context"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/push"
)

// ---------------------------------------------------------------------------
// THE PUSH LOG (docs/push.md "What is recorded"; internal/push ledger.go,
// migration 0255).
//
// 🔴 RECORDED AT THE ONE SEND SITE, SO EVERY KIND IS COVERED BY CONSTRUCTION.
// sendPush is the only caller of PushService.SendTo, and it records the push
// (beginPushLog) before it sends and settles the row after
// (settlePushLog). TestEveryPushSendIsRecorded holds that as a ledger over the
// whole module: a function that calls SendTo must also call beginPushLog
// before it, and settlePushLog after.
//
// 🔴 A TAP IS ATTRIBUTED BY A MARKER, NOT BY THE ROUTE. A push's url (a path
// on muster) gets `via=push&p=<open key>` added (withPushMarker), and admit —
// the one place every door's principal passes — stamps that push's opened_at
// when the owner's own signed-in session GETs a URL carrying it
// (notePushOpen). The tap route /asks/open/{key} is shared with in-app links,
// and every other push opens its item's page directly; the marker is what
// tells a tap from a click.
// ---------------------------------------------------------------------------

// pushLogRetention bounds push_log, on chatRetention's horizon: the
// operational tables' 90 days.
const pushLogRetention = chatRetention

// The events of the two pushes no /account switch mutes (they are sent by
// handlePushTest and notifySecurity, not through goNotify).
const (
	pushLogEventTest     = "test"
	pushLogEventSecurity = "security"
)

// The tap marker's query parameters.
const (
	pushMarkerVia      = "via"
	pushMarkerViaValue = "push"
	pushMarkerKey      = "p"
)

// beginPushLog records p, about to be sent to owner under event, and returns
// the key of its row ("" when nothing was recorded: no push log, or the write
// failed — which is logged and never stops the send). A payload with a url
// gets the tap marker on a COPY of its Data (a team's fan-out shares the
// map between its members).
func (s *Server) beginPushLog(ctx context.Context, owner int64, event string, p *push.Payload) string {
	if s.ext.PushLog == nil {
		return ""
	}
	e := push.LogEntry{Owner: owner, Tag: p.Tag, Event: event, Kind: push.LedgerKind(*p), Op: p.Op()}
	e.ItemType, e.ItemID = pushItemRef(p.Tag)
	key, err := s.ext.PushLog.Begin(ctx, e)
	if err != nil {
		s.logger.Printf("push: log tag=%s owner=%d: %v", p.Tag, owner, err)
		return ""
	}
	if u := p.Data["url"]; u != "" && p.Type != push.TypeResolved {
		data := make(map[string]string, len(p.Data))
		for k, v := range p.Data {
			data[k] = v
		}
		data["url"] = withPushMarker(u, key)
		p.Data = data
	}
	return key
}

// settlePushLog records what the send of key's push did.
func (s *Server) settlePushLog(ctx context.Context, owner int64, key string, rep push.Report) {
	if key == "" || s.ext.PushLog == nil {
		return
	}
	if err := s.ext.PushLog.Settle(context.WithoutCancel(ctx), owner, key, rep.Devices, rep.Delivered); err != nil {
		s.logger.Printf("push: settle log owner=%d: %v", owner, err)
	}
}

// withPushMarker is u with the tap marker added to its query, before any
// fragment, every other byte as it was: "/tasks/4" → "/tasks/4?via=push&p=K",
// "/notify/open?to=x" → "/notify/open?to=x&via=push&p=K", "/connectors#c-1" →
// "/connectors?via=push&p=K#c-1". A path stays a path (the Android app's
// MusterPath and the service worker's sameOriginPath accept it).
func withPushMarker(u, key string) string {
	frag := ""
	if i := strings.IndexByte(u, '#'); i >= 0 {
		u, frag = u[:i], u[i:]
	}
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
		if strings.HasSuffix(u, "?") || strings.HasSuffix(u, "&") {
			sep = ""
		}
	}
	return u + sep + pushMarkerVia + "=" + pushMarkerViaValue + "&" + pushMarkerKey + "=" + key + frag
}

// notePushOpen stamps the first open of the push whose marker r carries, for
// the person r's principal is — only a GET from a signed-in browser session
// (the app's web view is one), only with a well-formed key, and only that
// person's own push (the store filters on the principal's user under
// row-level security). Best-effort and synchronous: one indexed UPDATE, only
// on a request that carries the marker.
func (s *Server) notePushOpen(r *http.Request, p authz.Principal) {
	if s.ext.PushLog == nil || r.Method != http.MethodGet || p.Via != authz.ViaSession || p.Team || p.UserID <= 0 {
		return
	}
	q := r.URL.Query()
	if q.Get(pushMarkerVia) != pushMarkerViaValue {
		return
	}
	key := q.Get(pushMarkerKey)
	if !push.ValidOpenKey(key) {
		return
	}
	if _, err := s.ext.PushLog.Opened(r.Context(), key); err != nil {
		s.logger.Printf("push: record open owner=%d: %v", p.UserID, err)
	}
}

// prunePushLog is the retention pass's push log step.
func (s *Server) prunePushLog(ctx context.Context, now time.Time) {
	if s.ext.PushLog == nil {
		return
	}
	if n, err := s.ext.PushLog.Prune(ctx, now.Add(-pushLogRetention)); err != nil {
		s.logger.Printf("retention: delete old push log rows: %v", err)
	} else if n > 0 {
		s.logger.Printf("retention: deleted %d push log row(s) older than %s", n, pushLogRetention)
	}
}

// --- the item a tag names -----------------------------------------------------

// pushTagItem is what a tag family's pushes record as their item: Item, the
// item type (and pushItemRef reads its id from the tag), or None, why the tag
// names no item id. Exactly one is set.
type pushTagItem struct {
	Item string
	None string
}

// pushTagItems declares, for EVERY tag family pushTagFamilies declares, which
// item its pushes are recorded against. TestEveryPushTagFamilyNamesItsItem
// holds the two maps to the same keys (a family sent and not declared here
// fails) and each declaration to what pushItemRef reads from a real tag of
// the family.
var pushTagItems = map[string]pushTagItem{
	// attention-ask-<id>, attention-episode-<id>, attention-content-review-<id>
	// and attention-draft-<id> name an ask, a session episode, a content set
	// and a reply draft; attention-session-<hash> (a held question's window)
	// names none (see pushItemRules).
	"attention-*":            {Item: "ask|episode|content_set|draft"},
	"plugin-draft-*":         {Item: "draft"},
	"plugin-outreach-*":      {None: "an outreach batch's id is a string, not a row id"},
	"task-*-done":            {Item: "task"},
	"app-*-*":                {Item: "app"},
	"officer-cap-hold-*-*":   {None: "an officer is named by its text id"},
	"officer-restart-held-*": {None: "an officer instance is named by its text name"},
	"connector-*":            {Item: "connector_request"},
	"pair-*":                 {Item: "pair_request"},
	"w.tag":                  {Item: "the withdrawn item's own family"},

	"agent-*-outcome":               {Item: "agent"},
	"chief-reply-*":                 {Item: "chat_session"},
	"dispatch-approved-*":           {None: "an agent is named by its name"},
	"dispatch-approved-host-*":      {Item: "host_dispatch"},
	"host-dispatch-*-outcome":       {Item: "host_dispatch"},
	"morning.PushTag":               {None: "one tag for every day's report (morning_reports.pushed_at is its record)"},
	"muster-security":               {None: "an account notice"},
	"muster-test":                   {None: "the account's test push"},
	"notifyTag()":                   {None: "a sender's hash, not an item"},
	"officer-budget-*-*":            {None: "an officer is named by its text id"},
	"officer-budget-unreadable-*-*": {None: "an officer is named by its text id"},
	"page-*-ready":                  {Item: "page"},
	"page-*-response":               {Item: "page"},
	"page-*-shared":                 {Item: "page"},
	"page-*-updated":                {Item: "page"},
	"proposalEventID()":             {None: "a proposal's kind and id share one string with other families' shapes"},
	"task-*-comment":                {Item: "task"},
	"tasks-comments":                {None: "several tasks' comments, coalesced"},
	"tasks-new":                     {None: "several created tasks, coalesced"},
	"task-*-provisioned":            {Item: "task"},
	"task-*-gate-released":          {Item: "task"},
	"team-dispatch-*":               {None: "an agent is named by its name"},
}

// pushItemRule reads one tag shape's item: the first submatch is its id.
type pushItemRule struct {
	re   *regexp.Regexp
	item string
}

// pushItemRules are the tag shapes whose item is a row id, in the order they
// are tried. Each is anchored: a tag matches whole or not at all.
var pushItemRules = []pushItemRule{
	{regexp.MustCompile(`^attention-ask-([0-9]+)$`), "ask"},
	{regexp.MustCompile(`^attention-episode-([0-9]+)$`), "episode"},
	{regexp.MustCompile(`^attention-content-review-([0-9]+)$`), "content_set"},
	{regexp.MustCompile(`^attention-draft-([0-9]+)$`), "draft"},
	{regexp.MustCompile(`^plugin-draft-([0-9]+)$`), "draft"},
	{regexp.MustCompile(`^task-([0-9]+)-(?:done|comment|provisioned|gate-released)$`), "task"},
	{regexp.MustCompile(`^page-([0-9]+)-(?:ready|updated|shared|response)$`), "page"},
	{regexp.MustCompile(`^connector-([0-9]+)$`), "connector_request"},
	{regexp.MustCompile(`^agent-([0-9]+)-outcome$`), "agent"},
	{regexp.MustCompile(`^host-dispatch-([0-9]+)-outcome$`), "host_dispatch"},
	{regexp.MustCompile(`^dispatch-approved-host-([0-9]+)$`), "host_dispatch"},
	{regexp.MustCompile(`^chief-reply-([0-9]+)$`), "chat_session"},
	{regexp.MustCompile(`^pair-([0-9]+)$`), "pair_request"},
	{regexp.MustCompile(`^app-([0-9]+)-.+$`), "app"},
}

// pushItemRef is the item tag names — its type and row id — or ("", 0) when
// the tag names none (pushTagItems says why per family).
func pushItemRef(tag string) (string, int64) {
	for _, r := range pushItemRules {
		m := r.re.FindStringSubmatch(tag)
		if m == nil {
			continue
		}
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || id <= 0 {
			return "", 0
		}
		return r.item, id
	}
	return "", 0
}

// cancelCaller is the function that called cancelAsk, as an identifier
// cancel_reason accepts: api.(*Server).settleNudge.func1 is
// "settleNudge.func1". "" when it cannot be read.
func cancelCaller() string {
	pc, _, _, ok := runtime.Caller(2)
	if !ok {
		return ""
	}
	fn := runtime.FuncForPC(pc)
	if fn == nil {
		return ""
	}
	name := fn.Name()
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	// "api.(*Server).settleNudge.func1" → "settleNudge.func1"
	if i := strings.Index(name, ")."); i >= 0 {
		name = name[i+2:]
	} else if i := strings.IndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	if len(name) > 80 {
		name = name[:80]
	}
	return name
}
