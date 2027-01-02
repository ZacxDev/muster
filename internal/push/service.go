package push

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/metrics"
)

// Payload is the JSON the service worker's `push` handler reads
// (web/static/sw.js): type "resolved" closes notifications by tag and shows
// nothing; any other type shows Title/Body and opens Data["url"] on a tap.
//
// Ask is the NATIVE device's extra for an attention ask (its id, the asker's
// options and the suggested replies), carried in payload v2 only, so it is
// never in the browser's JSON: a browser's buttons are WebActions (kinds.go),
// at most two option buttons for an ask answerable in place, else Open.
type Payload struct {
	Type  string            `json:"type"`
	ID    string            `json:"id,omitempty"`
	Title string            `json:"title,omitempty"`
	Body  string            `json:"body,omitempty"`
	Tag   string            `json:"tag,omitempty"`
	Data  map[string]string `json:"data,omitempty"`
	Ask   *V2Ask            `json:"-"`
	// Update: this notification replaces one already shown under Tag (an ask's
	// suggested replies arrived). Payload v2 only; the browser worker replaces
	// by tag without renotifying anyway.
	Update bool `json:"-"`
	// AskActions: the server routes the signed ask actions, so payload v2
	// offers them (PayloadV2.Actions). Payload v2 only.
	AskActions bool `json:"-"`
	// AskOptionsOnly: of the ask's signed actions, payload v2 offers ONLY an
	// ask_answer per option — no suggestion, no inline Answer, no Dismiss
	// (askOptionActions). An officer's task's dispatch card (internal/api
	// officer_card.go) is answered with its two buttons and nothing
	// else. Read only with AskActions. Payload v2 only.
	AskOptionsOnly bool `json:"-"`
	// Actions are signed actions that are not an ask's (a connector request's
	// Approve and Deny, ConnectorActions): payload v2 carries them as they
	// are. Payload v2 only; never set together with Ask.
	Actions []V2Action `json:"-"`
	// Draft: the ask is a phone decision card on an officer's draft that a
	// draft_media phone shows in full (V2Draft). Payload v2 only, and only
	// with Ask.
	Draft *V2Draft `json:"-"`
	// Icon is the notification's icon URL: the instance logo's 192 px icon
	// when one is set, muster's own otherwise (internal/api sendPush stamps
	// it; docs/branding.md). The service worker draws it, falling back to
	// muster's icon when it is absent. BROWSER ONLY: payload v2 never carries
	// it — the Android app reads the logo from GET /api/instance itself.
	Icon string `json:"icon,omitempty"`
	// Silent: show this notification WITHOUT sound or vibration — a re-show
	// of one the device already alerted for (a session-state stop back from a
	// blip, internal/api session_push.go), or a replacement in place. The
	// service worker passes it as the Notifications API's `silent` (with
	// `renotify: false`).
	// 🔴 SENT ONLY TO DEVICES THAT HONOUR IT (silentCapable): Safari ignores
	// `silent` and is skipped — a missing update, never a buzz. A native
	// device gets it only when Update is set too: payload v2's `update` is
	// what the Android app reads (setOnlyAlertOnce, and setSilent when
	// nothing is showing under the tag) — Silent alone is no field it knows.
	Silent bool `json:"silent,omitempty"`
	// Kind, Badge and WebActions are what the notification looks like and
	// which buttons it carries in a browser: its kind, its kind's badge and
	// buttons from the one table (kinds.go Kinds, through WebPresentation).
	// BROWSER ONLY: payload v2 carries its own `actions` (Actions, the signed
	// ones), and the Android app draws its own icons.
	Kind       Kind        `json:"kind,omitempty"`
	Badge      string      `json:"badge,omitempty"`
	WebActions []WebAction `json:"actions,omitempty"`
}

// browserBody is p as a browser's service worker receives it. A body that
// would not fit one record (NativeMaxPlaintext: the browser push is padded to
// the same record) drops its answer buttons for Open, which never costs the
// notification itself — the same order as nativeBody's: the text outlives
// every button.
func browserBody(p Payload) ([]byte, error) {
	b, err := json.Marshal(p)
	if err != nil || len(b) <= NativeMaxPlaintext || len(p.WebActions) == 0 {
		return b, err
	}
	p.WebActions = openOnly()
	return json.Marshal(p)
}

// PayloadV2 is what a NATIVE device (KindAndroid) receives in place of
// Payload: the Android app's payload (docs/design/android.md, "Payload v2").
//
// 🔴 THE BROWSER PAYLOAD'S OWN LINES, CUT, PLUS THE ASK'S CHIPS. Title and Body
// are the browser payload's own lines, cut on a character-cluster boundary to
// MaxNativeTitle and MaxNativeBody. For an ask and a held question they carry
// the question and its options (operator decision "Full text always", which
// replaced "Summary only" for them: see docs/attention.md), so the phone is
// sent the same text the browser is. Every OTHER notification — a waiting
// session's included — still says WHO and WHERE only; that is each helper's
// own rule, not this type's. URL is where a tap opens, a path on muster.
//
// Ask (an attention ask only) is what the app draws as chips: the ask's id,
// the asker's options and the suggested replies. A payload that does not fit
// NativeMaxPlaintext drops the suggestions first, then the options (nativeBody):
// the question outlives every chip.
//
// Actions (an attention ask, where the server routes the signed actions) are
// the notification's buttons: each option and suggestion carried as a chip, an
// inline-reply Answer, and Dismiss — each naming a wire id from the app's
// fixed table (docs/design/android.md, "Action ids"), never a route, so the
// server cannot make the app POST anywhere else. They follow the chips: a chip
// the fit drops takes its action with it.
//
// ⚠ NO `conv` OR `state`. `conv` has no reader yet. The phone's summary is
// never in a push: a silent `status` push (StatusPayload) says it changed, and
// the app reads it (GET /api/device/state).
type PayloadV2 struct {
	V     int    `json:"v"`
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	Tag   string `json:"tag,omitempty"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	URL   string `json:"url,omitempty"`
	Ask   *V2Ask `json:"ask,omitempty"`
	// Update: replace the notification shown under Tag without alerting again
	// (NotificationCompat's setOnlyAlertOnce); absent for a new one.
	Update bool `json:"update,omitempty"`
	// Actions are the ask's signed actions (see above), or a connector
	// request's Approve and Deny (ConnectorActions); none otherwise.
	Actions []V2Action `json:"actions,omitempty"`
	// Draft (an ask only): the card is an officer's draft for a phone that
	// advertised CapDraftMedia — fetch it whole, check it against these
	// hashes, draw it, and sign them with the answer (V2Draft). An app that
	// does not know the field ignores it; no such card is filed for one.
	Draft *V2Draft `json:"draft,omitempty"`
}

// V2Draft is what a draft_media phone checks before it offers an officer
// draft's Approve: the sha256 of the draft's text and of each medium, in the
// draft's order — the hashes the card binds (attention.PhoneDecision). The
// text and the image are NOT in the push (they would not fit one record):
// the app reads them from GET /api/device/decisions/{ask id} and
// …/media/{sha256}, and draws them only when every hash matches the bytes it
// got. Its Approve then signs these hashes (the answer's `shown`), so the
// signature covers exactly what the phone drew.
type V2Draft struct {
	BodySHA256 string   `json:"body_sha256"`
	Media      []string `json:"media"`
}

// The action wire ids payload v2 may name: the app's table, exact strings
// (docs/design/android.md, "Action ids"). internal/api routes each
// (deviceActionRoutes) and its ledger test holds the two to the table.
const (
	ActionAskAnswer  = "ask_answer"
	ActionAskDismiss = "ask_dismiss"
	// ActionConnectorApprove and ActionConnectorDeny are a pending connector
	// request's Approve and Deny (the Connectors tab's two buttons).
	ActionConnectorApprove = "connector_approve"
	ActionConnectorDeny    = "connector_deny"
)

// ConnectorActions is pending connector request id's buttons: Approve, then
// Deny, each a signed action whose target is the request's id (the route's
// {id}, and the push's own `id`). They carry no text: the challenge binds the
// action and the request, and the phone's prompt shows the request muster
// hands back with the challenge. A request that cannot be approved
// (approvable false) gets Deny alone.
func ConnectorActions(id int64, approvable bool) []V2Action {
	t := strconv.FormatInt(id, 10)
	deny := V2Action{ID: ActionConnectorDeny, Label: "Deny", Target: t}
	if !approvable {
		return []V2Action{deny}
	}
	return []V2Action{{ID: ActionConnectorApprove, Label: "Approve", Target: t}, deny}
}

// V2Action is one notification button. ID is a wire id; Target the ask's id
// (the route's {id}). An ask_answer button that sends a chip names it BY INDEX
// — Option into ask.options, or Suggestion into ask.suggestions — and its
// label and answer are that chip's text, exactly: each chip's text is in the
// push once, so the buttons cost the chips no room
// (TestButtonsCostTheChipsNothing). Input marks the inline-reply Answer the
// user types. Label is set only for a button with no chip (Answer, Dismiss).
type V2Action struct {
	ID         string `json:"id"`
	Label      string `json:"label,omitempty"`
	Target     string `json:"target"`
	Option     *int   `json:"option,omitempty"`
	Suggestion *int   `json:"suggestion,omitempty"`
	Input      bool   `json:"input,omitempty"`
}

// askActions is a's buttons: an ask_answer per option, then per suggestion
// (each by its index), then the inline Answer, then Dismiss.
func askActions(a *V2Ask) []V2Action {
	t := strconv.FormatInt(a.ID, 10)
	var out []V2Action
	for i := range a.Options {
		i := i
		out = append(out, V2Action{ID: ActionAskAnswer, Target: t, Option: &i})
	}
	for i := range a.Suggestions {
		i := i
		out = append(out, V2Action{ID: ActionAskAnswer, Target: t, Suggestion: &i})
	}
	return append(out, V2Action{ID: ActionAskAnswer, Label: "Answer", Target: t, Input: true},
		V2Action{ID: ActionAskDismiss, Label: "Dismiss", Target: t})
}

// askOptionActions is a's buttons when only its options answer it
// (Payload.AskOptionsOnly): an ask_answer per option, by its index, and
// nothing else.
func askOptionActions(a *V2Ask) []V2Action {
	t := strconv.FormatInt(a.ID, 10)
	var out []V2Action
	for i := range a.Options {
		i := i
		out = append(out, V2Action{ID: ActionAskAnswer, Target: t, Option: &i})
	}
	return out
}

// actionsFor is ask a's buttons as p offers them: none without AskActions,
// its options alone with AskOptionsOnly, else every one (askActions).
func (p Payload) actionsFor(a *V2Ask) []V2Action {
	switch {
	case !p.AskActions:
		return nil
	case p.AskOptionsOnly:
		return askOptionActions(a)
	}
	return askActions(a)
}

// V2Ask is an attention ask's chips in payload v2. Each option and suggestion
// is WHOLE or absent — a chip whose text was cut would answer something the
// asker did not offer — so one longer than MaxNativeChip runes is left out of
// the chips (the body still lists it, cut, and the ask page shows it whole).
type V2Ask struct {
	ID          int64    `json:"id"`
	Options     []string `json:"options,omitempty"`
	Suggestions []string `json:"suggestions,omitempty"`
}

// MaxNativeTitle and MaxNativeBody are the longest title and body payload v2
// carries, in characters (runes); MaxNativeChip the longest option or
// suggestion it carries as a chip, MaxNativeChips how many of each. Even with
// every character of the two lines JSON-escaped to six bytes they total
// (100 + 200) × 6 = 1800 bytes, inside NativeMaxPlaintext with room for the
// envelope — so the fit never has to shorten the question
// (TestTheWorstCaseAskStillFitsWithItsQuestion measures it).
//
// ⚠ MaxNativeBody IS THE ANDROID APP'S OWN CUT (muster-android PayloadV2.MAX_BODY
// = 200): a longer body would be cut again on the phone, so a question's
// options line, kept whole here, would be lost there. Raise both together.
const (
	MaxNativeTitle = 100
	MaxNativeBody  = 200
	MaxNativeChip  = 140
	MaxNativeChips = 3
)

// The size of one native push, by RFC 8188 (aes128gcm) as webpush-go builds
// it: ONE record of nativeRecordSize bytes — the header (salt, record size,
// key-id length, the sender's P-256 public key), then the plaintext, its
// padding delimiter and zero padding up to the record, then the GCM tag.
// webpush-go pads every message to the full record, so EVERY native body is
// exactly nativeRecordSize bytes, and it refuses a plaintext over
// NativeMaxPlaintext itself (webpush.ErrMaxPadExceeded):
// TestTheEncryptedNativeBodyIsAtMost4096Bytes measures both.
//
// ⚠ SO NTFY'S TRUNCATION CANNOT HAPPEN TO A PUSH FROM HERE. ntfy accepts an
// `up*` message over its message-size-limit (4096 bytes by default) with 200
// and silently truncates it (Phase 0, S9), which matters for a sender that
// does not pad to one record; with the record pinned at 4096, muster's bodies
// never exceed it. What the cap below adds is the ANSWER: an over-budget
// payload is refused BEFORE the pusher, named `oversize` in the log and the
// counter, and does not count against the device's fail_count as the
// library's encryption error would.
const (
	// ntfyMaxBody is ntfy's default message-size-limit (Phase 0, S9).
	ntfyMaxBody = 4096
	// nativeRecordSize is the aes128gcm record size the pusher asks for. It is
	// pinned (WebpushPusher.Send passes it) rather than left to the library's
	// default, so a dependency upgrade cannot move it past ntfy's limit.
	nativeRecordSize   = ntfyMaxBody
	aes128gcmHeaderLen = 16 + 4 + 1 + 65 // salt, rs, idlen, keyid
	aes128gcmTagLen    = 16
	paddingDelimiter   = 1
	// NativeMaxPlaintext is the largest payload v2, in bytes, that encrypts
	// into nativeRecordSize: 4096 - 86 - 16 - 1 = 3993.
	NativeMaxPlaintext = nativeRecordSize - aes128gcmHeaderLen - aes128gcmTagLen - paddingDelimiter
)

// ErrNativeTooLarge refuses a payload v2 that would not fit in one 4096-byte
// record.
var ErrNativeTooLarge = fmt.Errorf("push: a native payload is larger than %d bytes, so it does not fit in one %d-byte record", NativeMaxPlaintext, nativeRecordSize)

// nativeBody is p's payload v2 as sent, or ErrNativeTooLarge. An ask's chips
// that would not fit are dropped, suggestions first, then options (see
// PayloadV2).
func nativeBody(p Payload) ([]byte, error) {
	v := p.V2()
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	for len(b) > NativeMaxPlaintext && v.Ask != nil && (len(v.Ask.Suggestions) > 0 || len(v.Ask.Options) > 0) {
		a := *v.Ask
		if len(a.Suggestions) > 0 {
			a.Suggestions = nil
		} else {
			a.Options = nil
		}
		v.Ask = &a
		if v.Actions != nil {
			v.Actions = p.actionsFor(v.Ask)
		}
		if b, err = json.Marshal(v); err != nil {
			return nil, err
		}
	}
	if len(b) > NativeMaxPlaintext {
		return nil, fmt.Errorf("%w (%d bytes)", ErrNativeTooLarge, len(b))
	}
	return b, nil
}

// V2 is p as a native device receives it. A "resolved" carries only its type,
// id and tag: it shows nothing.
func (p Payload) V2() PayloadV2 {
	v := PayloadV2{V: 2, Type: p.Type, ID: p.ID, Tag: p.Tag}
	if p.Type == TypeResolved {
		return v
	}
	v.Title, v.Body, v.URL, v.Update = CutClusters(p.Title, MaxNativeTitle), CutClusters(p.Body, MaxNativeBody), p.Data["url"], p.Update
	if p.Ask != nil {
		v.Ask = &V2Ask{ID: p.Ask.ID, Options: chips(p.Ask.Options), Suggestions: chips(p.Ask.Suggestions)}
		v.Actions = p.actionsFor(v.Ask)
		if p.Draft != nil {
			v.Draft = &V2Draft{BodySHA256: p.Draft.BodySHA256, Media: append([]string{}, p.Draft.Media...)}
		}
	} else if len(p.Actions) > 0 {
		v.Actions = append([]V2Action(nil), p.Actions...)
	}
	return v
}

// chips is at most MaxNativeChips of in, each whole and at most MaxNativeChip
// runes (a longer one is left out, never cut); nil for none.
func chips(in []string) []string {
	var out []string
	for _, c := range in {
		if len(out) == MaxNativeChips {
			break
		}
		if c == "" || utf8.RuneCountInString(c) > MaxNativeChip {
			continue
		}
		out = append(out, c)
	}
	return out
}

// CutClusters cuts s to at most n runes, ending with "…" when it cut, without
// splitting what a reader sees as one character: it backs off over combining
// marks, variation selectors, skin-tone modifiers, emoji tag characters, a
// zero-width joiner on either side of the cut, and half a regional-indicator
// flag. A cheap approximation of Unicode grapheme clusters (no tables), for a
// notification line, not a text engine.
func CutClusters(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := n - 1 // room for the ellipsis
	for cut > 0 && (extends(r[cut]) || r[cut-1] == zwj) {
		cut--
	}
	if cut > 0 && isRegional(r[cut]) && isRegional(r[cut-1]) {
		ri := 0
		for i := cut - 1; i >= 0 && isRegional(r[i]); i-- {
			ri++
		}
		if ri%2 == 1 { // the rune at cut would pair with the one before it
			cut--
		}
	}
	return string(r[:cut]) + "…"
}

const zwj = '\u200d'

// extends reports whether r attaches to the character before it.
func extends(r rune) bool {
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == zwj ||
		(r >= 0xFE00 && r <= 0xFE0F) || (r >= 0x1F3FB && r <= 0x1F3FF) || (r >= 0xE0020 && r <= 0xE007F)
}

func isRegional(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

// Report is what one SendTo did. Devices is how many the owner had.
type Report struct {
	Devices   int
	Delivered int
	Expired   int
	Failed    int
}

// Delivery results, the closed label set of muster_push_delivery_total.
const (
	ResultOK      = "ok"
	ResultExpired = "expired"
	ResultFailed  = "failed"
	// ResultDisallowed is a device whose endpoint is no longer on an allowed
	// push service: nothing is sent, and the row is pruned.
	ResultDisallowed = "disallowed"
	// ResultOversize is a native push refused before sending: its payload v2
	// would not fit in one 4096-byte encrypted body (ErrNativeTooLarge).
	ResultOversize = "oversize"
)

// Service sends one owner's notifications to that owner's devices.
type Service struct {
	store  Store
	pusher Pusher
	vapid  VAPIDConfig
	logger *log.Logger
}

// NewService builds the Service. logger may be nil.
func NewService(store Store, pusher Pusher, vapid VAPIDConfig, logger *log.Logger) *Service {
	if logger == nil {
		logger = log.Default()
	}
	return &Service{store: store, pusher: pusher, vapid: vapid, logger: logger}
}

// PublicKey is the VAPID public key browsers subscribe with.
func (s *Service) PublicKey() string { return s.vapid.PublicKey }

// Store is the subscription store (the HTTP handlers' reads and writes).
func (s *Service) Store() Store { return s.store }

// Allowlist is the store's allowlist: the one source for what may be stored
// and what may be sent to.
func (s *Service) Allowlist() Allowlist { return s.store.Allowlist() }

// allowedNow reports whether d's endpoint is still on an allowed push service
// for its kind, judged NOW rather than when it was stored.
//
// 🔴 THE ALLOWLIST IS RE-CHECKED AT SEND TIME, NOT ONLY AT CLAIM. A host taken
// out of MUSTER_PUSH_EXTRA_HOSTS (or a row stored before a rule tightened)
// would otherwise keep receiving a POST per notification, forever.
func (s *Service) allowedNow(d Device) bool {
	if d.Kind == KindAndroid {
		return s.store.Allowlist().Allows(d.Sub.Endpoint)
	}
	return s.store.Allowlist().AllowsBrowser(d.Sub.Endpoint)
}

// dropDisallowed prunes a device whose endpoint is no longer allowed, sending
// it nothing, and names the result.
func (s *Service) dropDisallowed(ctx context.Context, d Device) string {
	ep := d.Sub.Endpoint
	if _, err := s.store.Prune(ctx, d); err != nil {
		s.logger.Printf("push: prune disallowed %s (owner=%d) failed: %s", Short(ep), d.OwnerID, Redact(err, ep))
	} else {
		s.logger.Printf("push: pruned %s (owner=%d): its push service is no longer allowed; nothing was sent", Short(ep), d.OwnerID)
	}
	return ResultDisallowed
}

// Probe sends payload to sub, a subscription that is NOT stored: the test
// push a paired device's registration must pass before it is kept (as
// UnifiedPush recommends). It settles nothing and touches no row; the caller
// reads the result.
func (s *Service) Probe(ctx context.Context, sub Subscription, payload []byte) SendResult {
	return s.pusher.Send(ctx, sub, payload)
}

// SendTo delivers p to every device OWNER holds — and to nobody else's — in
// parallel, pruning devices the push service reports gone (404/410) and
// stamping last_ok_at / fail_count on the rest. It never returns an error: a
// notification is best-effort at every call site, so every failure is LOGGED
// (redacted) and COUNTED (muster_push_delivery_total) instead, which is what
// keeps a dead pipeline from looking like a quiet one.
func (s *Service) SendTo(ctx context.Context, owner int64, p Payload) Report {
	var rep Report
	devs, err := s.store.ForOwner(ctx, owner)
	if err != nil {
		s.logger.Printf("push: list devices for owner=%d: %v", owner, err)
		return rep
	}
	if p.Type == TypeResolved {
		devs = withoutSilentPenalty(devs)
	}
	if p.Silent {
		devs = silentCapable(devs, p.Update)
	}
	rep.Devices = len(devs)
	if len(devs) == 0 {
		return rep
	}
	body, err := browserBody(p)
	if err != nil {
		s.logger.Printf("push: marshal payload tag=%s: %v", p.Tag, err)
		return rep
	}
	// A native device gets payload v2; a browser the payload its service
	// worker reads. Keyed on the subscription's recorded kind, never guessed
	// from the endpoint.
	native, nativeErr := nativeBody(p)
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for _, d := range devs {
		wg.Add(1)
		go func(d Device) {
			defer wg.Done()
			b := body
			if d.Kind == KindAndroid {
				b = native
			}
			var result string
			if !s.allowedNow(d) {
				result = s.dropDisallowed(ctx, d)
			} else if d.Kind == KindAndroid && nativeErr != nil {
				// Refused, never sent: ntfy would accept it and truncate it into
				// something the phone cannot decrypt.
				s.logger.Printf("push: REFUSED tag=%s to %s (owner=%d): %v", p.Tag, Short(d.Sub.Endpoint), d.OwnerID, nativeErr)
				result = ResultOversize
			} else {
				result = s.settle(ctx, d, s.pusher.Send(ctx, d.Sub, b))
			}
			metrics.PushDelivery.WithLabelValues(result).Inc()
			mu.Lock()
			defer mu.Unlock()
			switch result {
			case ResultOK:
				rep.Delivered++
			case ResultExpired, ResultDisallowed:
				rep.Expired++
			default: // failed, oversize
				rep.Failed++
			}
		}(d)
	}
	wg.Wait()
	s.logger.Printf("push: delivered tag=%s owner=%d to %d/%d device(s) (expired %d, failed %d)",
		p.Tag, owner, rep.Delivered, rep.Devices, rep.Expired, rep.Failed)
	return rep
}

// StatusPayload is the silent signal, whole: its version and its type. It says
// that something in the phone's summary changed and nothing of what; the app
// reads GET /api/device/state for that.
const StatusPayload = `{"v":2,"type":"status"}`

// ResultSkipped is SendStatus's answer for a device the signal is never sent
// to: a browser, or a phone whose app did not advertise CapStatus.
const ResultSkipped = "skipped"

// SendStatus sends the silent signal to ONE paired phone and names the result.
//
// 🔴 ONLY TO A PHONE THAT ASKED FOR IT (CapStatus), judged here and not only by
// the caller: an app that does not know the type may draw something for it, and
// a browser must show a notification for every push it gets. d comes from
// ForOwner, which lists a phone only while it is paired.
//
// It is not a notification: no preference mutes it, it spends no owner's cap
// (internal/api pushAllowed is never asked) and it leaves no row in the
// notification log. When and how often is the caller's (internal/api
// phone_signal.go).
func (s *Service) SendStatus(ctx context.Context, d Device) string {
	if d.Kind != KindAndroid || !d.Caps.Has(CapStatus) {
		return ResultSkipped
	}
	var result string
	if !s.allowedNow(d) {
		result = s.dropDisallowed(ctx, d)
	} else {
		send := s.pusher.Send
		if p, ok := s.pusher.(StatusPusher); ok {
			send = p.SendStatus
		}
		result = s.settle(ctx, d, send(ctx, d.Sub, []byte(StatusPayload)))
	}
	metrics.PushDelivery.WithLabelValues(result).Inc()
	return result
}

// withoutSilentPenalty drops Safari (web.push.apple.com) BROWSER devices from
// a "resolved" send. A native device (KindAndroid) always gets it: the app
// withdraws the notification by tag and shows nothing, and no distributor
// penalises a silent push — which is the clear Safari subscriptions are
// spared. Keyed on the recorded kind, not on the host.
//
// 🔴 A resolved MESSAGE SHOWS NOTHING, AND SAFARI PENALISES A PUSH THAT SHOWS
// NOTHING. WebKit's push contract is "every push displays a notification"; a
// silent one counts against the subscription and repeated ones can get it
// revoked. Dropping the clear on Apple devices costs a stale notification on
// an iPhone; sending it risks losing the device's notifications altogether.
func withoutSilentPenalty(devs []Device) []Device {
	out := devs[:0:0]
	for _, d := range devs {
		if d.Kind == KindAndroid {
			out = append(out, d)
			continue
		}
		if u, err := url.Parse(d.Sub.Endpoint); err == nil && strings.EqualFold(u.Hostname(), applePushHost) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// silentCapable is the devices a Silent payload is sent to: browser devices
// whose push service is not Safari's — WebKit ignores the Notifications API's
// `silent` — and, when update, native devices (KindAndroid): payload v2 then
// carries `update: true`, which the Android app has drawn without alerting
// since muster-android #16 (onlyAlertOnce; posted silent when nothing shows
// under the tag). A Silent payload WITHOUT update (a re-show, which says
// nothing in payload v2) skips them. A device that cannot show it quietly is
// not shown it at all.
func silentCapable(devs []Device, update bool) []Device {
	out := devs[:0:0]
	for _, d := range devs {
		if d.Kind == KindAndroid {
			if update {
				out = append(out, d)
			}
			continue
		}
		if u, err := url.Parse(d.Sub.Endpoint); err == nil && strings.EqualFold(u.Hostname(), applePushHost) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// settle records one attempt's outcome against its device and names the
// result.
func (s *Service) settle(ctx context.Context, d Device, res SendResult) string {
	ep := d.Sub.Endpoint
	switch {
	case res.Err != nil:
		s.logger.Printf("push: send to %s (owner=%d) failed: %s", Short(ep), d.OwnerID, Redact(res.Err, ep))
		if err := s.store.MarkFailed(ctx, d); err != nil {
			s.logger.Printf("push: record failure for %s: %s", Short(ep), Redact(err, ep))
		}
		return ResultFailed
	case res.Expired:
		if _, err := s.store.Prune(ctx, d); err != nil {
			s.logger.Printf("push: prune %s (owner=%d) failed: %s", Short(ep), d.OwnerID, Redact(err, ep))
		} else {
			s.logger.Printf("push: pruned expired subscription %s (owner=%d, status %d)", Short(ep), d.OwnerID, res.StatusCode)
		}
		return ResultExpired
	case res.StatusCode >= 200 && res.StatusCode < 300:
		if err := s.store.MarkDelivered(ctx, d); err != nil {
			s.logger.Printf("push: record delivery for %s: %s", Short(ep), Redact(err, ep))
		}
		return ResultOK
	default:
		s.logger.Printf("push: send to %s (owner=%d) returned status %d", Short(ep), d.OwnerID, res.StatusCode)
		if err := s.store.MarkFailed(ctx, d); err != nil {
			s.logger.Printf("push: record failure for %s: %s", Short(ep), Redact(err, ep))
		}
		return ResultFailed
	}
}
