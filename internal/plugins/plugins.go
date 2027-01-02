// Package plugins is muster's PLUGIN INTERFACE: out-of-process connectors that
// bring inbound messages from some upstream system to their owner's chief agent.
//
// # The shape
//
// muster NEVER calls a plugin. A plugin is a separate process holding a plugin
// token (`mpl_…`) its owner minted on /plugins; it POSTs each inbound message to
// `POST /plugin/v1/messages` and (a later PR) long-polls muster for replies its
// owner approved. The token reaches /plugin/v1/* and nothing else, and acts as its
// OWNER (authz.ViaPlugin), so row-level security confines a plugin to its owner's
// rows (migration 0015).
//
// # What happens to a message
//
// It is stored once per (plugin, external_id) — a repeat POST answers the stored
// row — and then handed to the owner's CHIEF agent as a fenced turn
// ([RenderMessage], internal/fence), in a chat session dedicated to that plugin
// ([Deliverer]). The delivery is attempted right after the POST; a delivery that
// provably pasted nothing leaves the message `queued` for a later attempt, and one
// that may have been pasted is `unconfirmed` and NEVER resent.
//
// Everything here is OFF unless the deployment sets MUSTER_PLUGINS=1: with it off
// no store is wired, every /plugin/* route answers 404 and /plugins is not drawn.
package plugins

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/fence"
)

// TokenPrefix starts every plugin token, so the plugin door can refuse every
// other credential (the hook token, a personal or runner token) before a
// database read — and every OTHER door can refuse a plugin token by its shape.
const TokenPrefix = "mpl_"

// Caps on one inbound message. A message over a cap is REFUSED (400), never
// truncated: the plugin is the only party that can decide what to drop, and a
// silently cut message would be delivered as if whole.
const (
	MaxBodyBytes     = 16 << 10
	MaxSenderRunes   = 200
	MaxSubjectRunes  = 200
	MaxExternalIDLen = 200
	MaxLabelRunes    = 80
	maxRequestBytes  = 6*MaxBodyBytes + 2*12*MaxSenderRunes + 12*MaxSubjectRunes + 6*MaxExternalIDLen + requestOverhead + MaxMessageRefsBytes
	requestOverhead  = 1024
	MaxPerHour       = 60
	MaxQueued        = 200
	// Task events (task_events.go) have their OWN allowance, counted apart from
	// the chief mail above, so a burst of task notices can never get ordinary
	// chief mail answered 429, nor chief mail crowd out a task event.
	MaxTaskEventsPerHour = 120
	MaxTaskEventsQueued  = 300
	rateWindow           = time.Hour
	nameAndScopeShape    = `^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`
)

// MaxRequestBytes bounds what the message route reads at all; the per-field caps
// are checked after decoding.
//
// 🔴 IT IS THE WORST-CASE ESCAPED SIZE OF A VALID MESSAGE, NOT A MULTIPLE OF THE
// DECODED CAPS. JSON may spell any byte as a 6-byte `\u00XX` escape — and a
// control character MUST be spelled so; encoding/json also spells `<`, `>` and `&`
// that way — so a valid 16 KiB body can arrive as 96 KiB. A 4-byte rune can arrive
// as a 12-byte surrogate pair, which is the worst per RUNE (sender, sender_name and
// subject are capped in runes); per BYTE it is the 6× above (body and external_id are capped
// in bytes). messages is bounded as it arrives (MaxMessageRefsBytes). requestOverhead (1 KiB) covers the keys, an escaped received_at and
// ordinary indentation. A cap below this refuses a message the per-field caps
// accept (audit round 1).
const MaxRequestBytes = maxRequestBytes

// Status is a message's delivery state. The set is closed (the 0015 CHECK).
type Status string

const (
	// StatusQueued: not yet handed to the chief. A delivery that provably pasted
	// nothing ("pending") leaves the message here.
	StatusQueued Status = "queued"
	// StatusDelivering: the chief named by AgentID is on the turn that hands the
	// message over. 🔴 IT IS WRITTEN BEFORE THE TURN RUNS SO THE CHIEF CAN CITE THE
	// MESSAGE ON THAT VERY TURN — the turn it is told about it, and the one it
	// files a gated task or drafts a reply on. It settles to delivered or
	// unconfirmed after the turn, or back to queued (AgentID cleared) only when the
	// turn provably sent nothing. A process that dies mid-turn leaves it here; the
	// next delivery to the same chief settles it unconfirmed, and it is never
	// sent again ([Deliverer.Deliver]).
	StatusDelivering Status = "delivering"
	// StatusDelivered: the chief's turn completed.
	StatusDelivered Status = "delivered"
	// StatusUnconfirmed: the send failed after the text may have been pasted. It is
	// never sent again.
	StatusUnconfirmed Status = "unconfirmed"
	// StatusRefused: the chief on a host's window can never take the turn
	// (the paste refuses its text; migration 0209): nothing was typed, and it
	// is never queued again (Deliverer.Deliver, ErrTurnRefused).
	StatusRefused Status = "refused"
)

// Plugin is one minted plugin's record; the token itself is never stored.
type Plugin struct {
	ID int64 `json:"id"`
	// ownerID is the row's owner_id: a person or a team for a scope 'person'
	// row, 0 (NULL) for a server app. 🔴 UNEXPORTED ON PURPOSE: the only way
	// to read it is PersonalOwner, which answers (0, false) for a server row,
	// so every read site has to say what a server app does there to compile
	// (docs/design/meetings.md, "Who each route acts as"), and
	// internal/api TestThePluginOwnerReadSitesAreALedger pins the set of
	// those sites from the Go AST.
	ownerID int64
	// Scope is the row's scope (migration 0172): ScopePerson, or ScopeServer
	// for an app an admin installed for the whole server.
	Scope          string     `json:"scope"`
	Name           string     `json:"name"`
	Label          string     `json:"label"`
	DataScope      string     `json:"dataScope"`
	CreatedAt      time.Time  `json:"createdAt"`
	LastSeenAt     *time.Time `json:"lastSeenAt,omitempty"`
	RevokedAt      *time.Time `json:"revokedAt,omitempty"`
	ChiefAgentID   *int64     `json:"-"`
	ChiefSessionID *int64     `json:"-"`
	// Capabilities is what the token may open (migration 0102). A route names
	// the one it needs, and requirePluginToken (internal/api) refuses a token
	// without it. Every token minted before 0102 has CapMessages.
	Capabilities []Capability `json:"capabilities"`
	// Origin and EntryURL are a `viewer` token's origin pattern (one of
	// MUSTER_PLUGIN_ORIGINS at mint) and the URL under it a hand-off is sent
	// to (migration 0104); nil on every other token.
	Origin   *string `json:"origin,omitempty"`
	EntryURL *string `json:"entryUrl,omitempty"`
	// AppLabel and AppIcon are an `app` token's tab label and icon key
	// (AppIcons), the owner's choice at mint (migration 0166); nil on every
	// other token.
	AppLabel *string `json:"appLabel,omitempty"`
	AppIcon  *string `json:"appIcon,omitempty"`
	// DeliverTo binds the plugin to a builtin officer (migration 0121):
	// "officer:<id>" — its messages become items in that officer's queue
	// instead of chief turns, and the officer's outbound drafts are its
	// (outbound.go). nil: the plugin is the chief's, as before.
	DeliverTo *string `json:"deliverTo,omitempty"`
	// OwnerLogin is how the owner's account is named to a person: its email,
	// or its display name when it has none (the admin Users page's spelling).
	// Set by Authenticate only, for GET /plugin/v1/self.
	OwnerLogin string `json:"-"`
	// RotateAt is when a team viewer plugin was marked rotate (0134): an
	// operator or a manager of its team left, dropped to viewer or was
	// disabled. nil: not marked (always, for a person's).
	RotateAt *time.Time `json:"rotateAt,omitempty"`
	// OwnerTeam: the owner is a TEAM (team sharing 2b.3b: a team viewer
	// plugin, minted by a manager on /teams/<id>/plugins). Set by
	// Authenticate only; OwnerLogin is then the team's name.
	OwnerTeam bool `json:"-"`
}

// Capability is one thing a plugin token may open (plugins.capabilities).
type Capability string

const (
	// CapMessages opens every /plugin/v1/* route a plugin token opened before
	// capabilities existed: messages, drafts, tasks and task writes.
	CapMessages Capability = "messages"
	// CapViewer opens the viewer seams (docs/design/previews.md): the plugin's
	// chip on session views, and redeeming hand-off codes.
	CapViewer Capability = "viewer"
	// CapDraftChecks is a plugin that CHECKS each pending reply draft before
	// its owner may approve it (migration 0112): it opens GET
	// /plugin/v1/drafts/checks and POST /plugin/v1/drafts/{id}/check, and a
	// draft filed for one of its messages awaits that verdict (drafts.go,
	// Draft.AwaitingCheck). A plugin without it behaves as before 0112.
	CapDraftChecks Capability = "draft_checks"
	// CapChiefExtension is a plugin that may store ONE instruction section
	// for its owner's chief (migration 0141, chief_instructions.go): it opens
	// PUT /plugin/v1/chief/instructions. The section is rendered only
	// once the owner approves that exact text on /plugins, and grants the
	// chief nothing. Chosen at mint, and toggled on the plugin's card, as
	// CapDraftChecks is.
	CapChiefExtension Capability = "chief_extension"
	// CapTasks is a plugin that FILES TASKS and nothing else (migration 0167,
	// docs/design/meetings.md decision 11): it opens POST /plugin/v1/tasks,
	// filing and commenting by key. CapMessages opens that route too, so a
	// messages token is unchanged. A token with CapTasks and not CapMessages
	// may not route a notice to the chief (route_to_chief) nor upsert a task
	// reference, both messages powers (internal/api plugin_tasks.go).
	CapTasks Capability = "tasks"
	// CapApp is a plugin with a tab in its owner's sidebar that opens its page
	// full width (docs/design/meetings.md, migration 0168). It carries an
	// origin and entry URL as CapViewer does (the same columns, the same
	// ValidViewerLink rule), plus the owner's tab label and icon (app.go).
	// Chosen on /plugins only (never paired), fixed at mint.
	CapApp Capability = "app"
	// CapThreads is a plugin whose messages carry CONVERSATION THREADS muster
	// itself acts on (migration 0196, threads.go): a reply on a thread one of
	// its owner's sessions started is routed straight to that session
	// (internal/api thread_routes.go), such a session that has ended may be
	// resumed for it (mail_resume.go), and a repliable message the chief
	// leaves undispositioned becomes an ask (unrouted.go). A plugin without it
	// is never routed by thread and never raises an unrouted ask, whatever it
	// is named. Needs messages. Pairable, and toggled on the plugin's card.
	CapThreads Capability = "threads"
	// CapTrustedSenders is a property of CapThreads (it needs threads): the
	// plugin's VERIFIED senders are identities this deployment can name in its
	// sender lists (MUSTER_PR_MAIL_SENDERS, MUSTER_FLEET_REPORT_SENDERS;
	// SenderList.Allows). A threads plugin whose handles anyone can claim (an
	// open hub) must not have it: a listed "<owner>/<handle>" there proves
	// nothing about who wrote it. 🔴 NEVER PAIRABLE: a plugin asking to be
	// believed is the threat; only its owner turns it on, on /plugins.
	CapTrustedSenders Capability = "trusted_senders"
	// CapPostMetrics is a plugin that READS ENGAGEMENT COUNTERS of the posts it
	// sent (migrations 0247/0248, post_metrics.go): muster schedules reads of
	// each of its sent post drafts at fixed offsets after the send, and it
	// opens POST /plugin/v1/post-metrics/claim and …/{id}/answer. A plugin
	// without it gets no reads scheduled. Needs messages (only a messages
	// plugin sends drafts). Not pairable: its owner turns it on, on the
	// plugin's card.
	CapPostMetrics Capability = "post_metrics"
)

// The scopes a plugin row has (migration 0172, plugins_scope_check).
const (
	// ScopePerson is a person's or a team's own plugin: every row before
	// server apps, and every row minted on /plugins or paired.
	ScopePerson = "person"
	// ScopeServer is an app an ADMIN installed for the whole server
	// (server.go): no owner, its token acts for nobody but the person whose
	// live grant a request names.
	ScopeServer = "server"
)

// PersonalOwner is THE ONE READ of a plugin row's owner: the person or team
// that owns it, and true; (0, false) for a server app, which has no owner.
func (p Plugin) PersonalOwner() (int64, bool) {
	if p.Scope == ScopeServer || p.ownerID <= 0 {
		return 0, false
	}
	return p.ownerID, true
}

// IsServer reports whether p is a server-installed app (ScopeServer).
func (p Plugin) IsServer() bool { return p.Scope == ScopeServer }

// OwnedBy is p as a personal plugin owned by owner: how a value of Plugin is
// built outside this package (a test fake's Authenticate), since the owner
// field is unexported. Every row this package reads is scanned, never built.
func (p Plugin) OwnedBy(owner int64) Plugin {
	p.ownerID, p.Scope = owner, ScopePerson
	return p
}

// Has reports whether p's token carries c.
func (p Plugin) Has(c Capability) bool {
	for _, have := range p.Capabilities {
		if have == c {
			return true
		}
	}
	return false
}

// MessageIn is one inbound message as a plugin POSTs it.
type MessageIn struct {
	ExternalID string `json:"external_id"`
	Sender     string `json:"sender"`
	// SenderName is the plugin's display name for Sender ("#team-chat" for a
	// chat channel, a person's name for a direct message; migration 0241):
	// one line, at most MaxSenderRunes. An ask's one-line surfaces lead with
	// it, else with Sender (internal/api messageHeadline); the ask's From line
	// keeps Sender. Optional; "" when absent.
	SenderName string     `json:"sender_name"`
	Subject    string     `json:"subject"`
	Body       string     `json:"body"`
	ReceivedAt *time.Time `json:"received_at"`
	// NoReply marks a message nobody may answer (a notification, a no-reply
	// sender): no reply draft can be filed for it (migration 0016 refuses one),
	// and the chief's turn says so. Optional; false when absent.
	NoReply bool `json:"no_reply"`
	// SenderVerified is the plugin's assertion that it AUTHENTICATED Sender
	// (DKIM/DMARC-aligned mail, a verified signature, the platform's
	// equivalent). Only with it can a routed answer be auto-approved
	// (RelayAllowlist). Optional; false when absent. Immutable once stored.
	SenderVerified bool `json:"sender_verified"`
	// Thread is the upstream's thread id, when the plugin knows one (migration
	// 0054): a reply on a thread one of the owner's mirrored sessions started is
	// routed straight to that session (threads.go). Optional; "" when absent.
	Thread string `json:"thread"`
	// HumanConversation is the plugin's mark that the sender is a PERSON in a
	// direct conversation (a chat DM), whose answer can take hours: a route of
	// the message waits ConversationRouteTimeout instead of RouteTimeout
	// (internal/api's routeTimeout; migration 0062). Optional; false when absent.
	HumanConversation bool `json:"human_conversation"`
	// Class is the plugin's declaration of what the message is (migration
	// 0241): MessageClassStatus marks a STATUS message, one that reports
	// something and asks nothing of the owner. Such a message the chief does
	// not route or act on is recorded for the owner as a closed notice, never
	// an open ask (internal/api messageNeedsNoAnswer). It changes nothing else.
	// Optional; "" (absent) is today's behaviour. Any other value is refused.
	Class string `json:"class"`
	// Kind and Venue are a plugin bound to an officer's (outbound.go): what
	// the message is (MessageKinds; "" is note) and where it happened.
	// Refused on any other plugin.
	Kind  string `json:"kind"`
	Venue string `json:"venue"`
	// URL is where the message can be read upstream (a post's permalink),
	// when the plugin knows one: an absolute http(s) URL (fence.WebURL), a
	// bound plugin's alone. It rides in the officer item's payload and is
	// shown to the owner AS TEXT on an ask about the item, never as a link.
	// Optional; "" when absent. Not stored on the message row.
	URL string `json:"url"`
	// Person and Event are an ENGAGEMENT message's (kind "engagement",
	// engagement.go): who engaged with the owner's posts, and how. Refused on
	// any other kind.
	Person *EngagementPerson `json:"person,omitempty"`
	Event  *EngagementEvent  `json:"event,omitempty"`
	// Messages is what the plugin knows of each upstream message Body carries, in its
	// order (migration 0277): what replies to what, and which agent wrote it. With it and
	// Thread, muster can tell the channel's conversations apart (conversations.go).
	// Optional: nil is a plugin that does not say, or said it wrongly (MessageRefs).
	Messages MessageRefs `json:"messages,omitempty"`
}

// MessageClassStatus is the one MessageIn.Class: a status message, which
// reports something and asks nothing of the owner (migration 0241's CHECK
// holds the set).
const MessageClassStatus = "status"

// IsStatus reports whether the plugin declared m a status message
// (MessageIn.Class).
func (m Message) IsStatus() bool { return m.Class != nil && *m.Class == MessageClassStatus }

// Message is one row of plugin_messages.
type Message struct {
	ID         int64  `json:"id"`
	OwnerID    int64  `json:"-"`
	PluginID   int64  `json:"pluginId"`
	ExternalID string `json:"externalId"`
	Sender     string `json:"sender"`
	// SenderName is MessageIn.SenderName as stored; nil when the plugin sent
	// none.
	SenderName    *string    `json:"senderName,omitempty"`
	Subject       string     `json:"subject"`
	Body          string     `json:"-"`
	ReceivedAt    *time.Time `json:"receivedAt,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
	Status        Status     `json:"status"`
	Attempts      int        `json:"attempts"`
	LastAttemptAt *time.Time `json:"lastAttemptAt,omitempty"`
	DeliveredAt   *time.Time `json:"deliveredAt,omitempty"`
	AgentID       *int64     `json:"-"`
	NoReply       bool       `json:"noReply"`
	// SenderVerified: the plugin asserted the sender is authenticated.
	SenderVerified bool `json:"senderVerified"`
	// TaskID is set on a TASK EVENT (migration 0027, task_events.go): muster's
	// own message handing that task to the chief. nil on every inbound message.
	TaskID *int64 `json:"taskId,omitempty"`
	// RoutedTo is set on a notice muster routed AROUND the chief (migration
	// 0028, task_events.go ReserveNoticeRoute): "agent" or "attention". Such a
	// row is delivered from birth and is never a chief event.
	RoutedTo *string `json:"routedTo,omitempty"`
	// RoutedDoneAt is when that route's action completed; nil while it is
	// reserved and not yet done (or never finished: NoticeRouteReclaimAfter).
	RoutedDoneAt *time.Time `json:"routedDoneAt,omitempty"`
	// SettleReason is why the message needs nothing more (migration 0051,
	// unrouted.go): the chief's plugin_message_settle reason, the owner's
	// answer to the ask raised for it, or "pre-existing". nil: not settled.
	SettleReason *string `json:"settleReason,omitempty"`
	// Thread is MessageIn.Thread as stored; nil when the plugin sent none.
	Thread *string `json:"thread,omitempty"`
	// HumanConversation is MessageIn.HumanConversation as stored.
	HumanConversation bool `json:"humanConversation"`
	// Class is MessageIn.Class as stored; nil when the plugin sent none.
	Class *string `json:"class,omitempty"`
	// Kind and Venue are MessageIn's as stored (a bound plugin's message);
	// OfficerItemID is the officer item it became (routed_to "officer").
	Kind          *string `json:"kind,omitempty"`
	Venue         *string `json:"venue,omitempty"`
	OfficerItemID *int64  `json:"officerItemId,omitempty"`
}

// Errors the API maps to status codes.
var (
	// ErrInvalid: the input breaks a stated rule; the message says which (400).
	ErrInvalid = errors.New("plugins: invalid")
	// ErrNotFound: no such row FOR THIS PRINCIPAL (another owner's is the same).
	ErrNotFound = errors.New("plugins: not found")
	// ErrBadToken: unknown, revoked, or its owner is disabled.
	ErrBadToken = errors.New("plugins: unknown or revoked plugin token")
	// ErrRateLimited: the plugin stored MaxPerHour messages in the last hour (429).
	ErrRateLimited = errors.New("plugins: too many messages in the last hour")
	// ErrQueueFull: MaxQueued of the plugin's messages are still undelivered (429).
	ErrQueueFull = errors.New("plugins: too many undelivered messages")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// HashToken is the stored form of a plugin token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewToken mints TokenPrefix + 43 base64url characters (256 bits).
func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("plugins: mint a token: %w", err)
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// TokenShapeOK reports whether token is shaped like one NewToken mints. A
// FILTER, not authentication: the hash lookup is the property.
func TokenShapeOK(token string) bool {
	rest, ok := strings.CutPrefix(token, TokenPrefix)
	if !ok || len(rest) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	return err == nil && len(b) == 32
}

// LooksLikeToken reports whether a presented credential is a plugin token by its
// PREFIX alone. It is what every other door refuses on: a malformed `mpl_…` is
// still a plugin credential presented in the wrong place.
func LooksLikeToken(token string) bool { return strings.HasPrefix(token, TokenPrefix) }

var nameRE = regexp.MustCompile(nameAndScopeShape)
var scopeRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)

// NameRule is what a plugin name must be, as its refusal says it.
const NameRule = "Use up to 40 lowercase letters, numbers and dashes, not starting or ending with a dash."

// ValidName checks a plugin's slug: lower-case letters, digits and hyphens,
// 1–40 characters, not starting or ending with a hyphen (the 0015 CHECK).
func ValidName(name string) error {
	if !nameRE.MatchString(name) {
		return invalid(NameRule)
	}
	return nil
}

// ValidScope checks a data scope (the 0015 CHECK).
func ValidScope(scope string) error {
	if !scopeRE.MatchString(scope) {
		return invalid("a data scope is 1-64 lower-case letters, digits, '.', '_' and '-', starting and ending with a letter or digit")
	}
	return nil
}

// ValidLabel checks a display label: 1–80 runes, no control or invisible
// characters (it is drawn on /plugins and names the chief's session).
func ValidLabel(label string) error {
	if label == "" || utf8.RuneCountInString(label) > MaxLabelRunes || !utf8.ValidString(label) {
		return invalid("a label is 1-%d characters", MaxLabelRunes)
	}
	for _, r := range label {
		if fence.Unsafe(r) {
			return invalid("a label may not carry control or invisible characters")
		}
	}
	return nil
}

// Validate checks an inbound message against every stated cap.
//
// 🔴 EXTERNAL_ID IS AN IDEMPOTENCY KEY, SO IT IS REFUSED RATHER THAN NORMALISED.
// Trimming or folding it would make two distinct upstream ids collide, or one id
// sent twice with different whitespace land twice.
func (in MessageIn) Validate() error {
	switch {
	case in.ExternalID == "" || len(in.ExternalID) > MaxExternalIDLen || !utf8.ValidString(in.ExternalID):
		return invalid("external_id is required: 1-%d bytes of UTF-8", MaxExternalIDLen)
	case strings.TrimSpace(in.Body) == "":
		return invalid("body is required")
	case len(in.Body) > MaxBodyBytes:
		return invalid("body is over %d bytes", MaxBodyBytes)
	case utf8.RuneCountInString(in.Sender) > MaxSenderRunes:
		return invalid("sender is over %d characters", MaxSenderRunes)
	case utf8.RuneCountInString(in.SenderName) > MaxSenderRunes:
		return invalid("sender_name is over %d characters", MaxSenderRunes)
	case utf8.RuneCountInString(in.Subject) > MaxSubjectRunes:
		return invalid("subject is over %d characters", MaxSubjectRunes)
	}
	for _, f := range []struct{ name, v string }{{"external_id", in.ExternalID}, {"sender", in.Sender}, {"sender_name", in.SenderName}, {"subject", in.Subject}, {"body", in.Body}} {
		// Postgres refuses invalid UTF-8 and NUL in text; refusing here names the field.
		if !utf8.ValidString(f.v) || strings.ContainsRune(f.v, 0) {
			return invalid("%s must be UTF-8 text without NUL", f.name)
		}
	}
	for _, r := range in.ExternalID {
		if fence.Unsafe(r) || r == ' ' {
			return invalid("external_id may not carry spaces, control or invisible characters")
		}
	}
	for _, r := range in.SenderName {
		// One line (a line break is Unsafe): it leads a headline. The insert
		// trims it and stores a blank one as none.
		if fence.Unsafe(r) {
			return invalid("sender_name is one line, with no control or invisible characters")
		}
	}
	if in.Class != "" && in.Class != MessageClassStatus {
		return invalid("class is %q or absent", MessageClassStatus)
	}
	if in.Thread != "" && !ValidThread(in.Thread) {
		return invalid("thread is 1-%d bytes with no spaces, control or invisible characters", MaxThreadLen)
	}
	if in.URL != "" && fence.WebURL(in.URL) == "" {
		return invalid("url is an absolute http or https URL with a host, at most %d bytes, with no spaces, control or invisible characters", fence.MaxURLBytes)
	}
	return nil
}

// MaxThreadLen bounds a thread id (0054's checks).
const MaxThreadLen = 200

// ValidThread reports whether t is a thread id: external_id's rule — 1 to
// MaxThreadLen bytes of UTF-8 with no NUL, space, control or invisible
// character — because it is matched exactly, never normalised.
func ValidThread(t string) bool {
	if t == "" || len(t) > MaxThreadLen || !utf8.ValidString(t) {
		return false
	}
	for _, r := range t {
		if r == 0 || r == ' ' || fence.Unsafe(r) {
			return false
		}
	}
	return true
}
