package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/askq"
	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/redact"
	"github.com/ZacxDev/muster/internal/sessionwake"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE ATTENTION QUEUE: one place showing everything blocked on the owner.
//
// 🔴 THREE SOURCES, ONE READ MODEL, AND ONLY ONE OF THEM IS STORED.
//   - "ask": an agent's explicit question (attention_ask), stored in
//     attention_asks (internal/attention, migration 0025).
//   - "session": a mirrored Claude Code window whose session reports
//     mirror.StatusWaiting (a permission prompt, a question) — read LIVE from
//     the hub's window list, never copied anywhere.
//   - "plugin": a reply draft awaiting its owner's approval — read LIVE from
//     plugin_reply_drafts.
// attentionItems is the one function that merges them; the page, the badge,
// and the chief's attention_list all read it, so they cannot
// disagree about what is waiting.
//
// 🔴 A NOTIFICATION PER NEW ITEM, CLEARED BY TAG WHEN IT RESOLVES. An ask
// pushes when it is filed and sends the "resolved" control message (same tag)
// when it is answered, cancelled or expires. A session pushes when the hub's
// change nudge first shows it waiting (not on a host's first observation, nor
// within attentionRepushAfter of its last push) and clears when it stops. A plugin draft
// keeps its existing `plugin` push (it IS that item's notification; a second
// one would double-buzz), withdrawn when the draft is decided, superseded or
// expires (attention_drafts.go).
// ---------------------------------------------------------------------------

const (
	// attentionPath is the Asks page (it was /attention: asks_legacy.go
	// answers every old address).
	attentionPath = "/asks"
	// attentionSweepInterval is how often lapsed asks are expired.
	attentionSweepInterval = 30 * time.Second
	// attentionMaxWait bounds one attention_wait call (the long poll).
	attentionMaxWait = 10 * time.Minute
	// attentionDefaultWait is attention_wait's wait when it names none. Under
	// five minutes on purpose: Claude Code aborts an HTTP MCP call that has
	// answered nothing for CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT (5 minutes by
	// default), and whether the keep-alive whitespace counts as an answer is not
	// documented.
	attentionDefaultWait = 4 * time.Minute
	// attentionPoll is how often a waiter re-reads its ask even without a
	// wake-up: another muster replica may have answered it.
	attentionPoll = 2 * time.Second
	// attentionPushBodyMax bounds a notification body (attentionPushBody), the
	// SAME bound on the browser and on a paired phone (push.MaxNativeBody, the
	// Android app's own cut), so the phone is sent exactly what it shows.
	attentionPushBodyMax = push.MaxNativeBody
	// attentionPushOptionsMax bounds the options line within it: the question
	// gets the rest (at least 99 characters).
	attentionPushOptionsMax = 100
	// attentionNotificationType is the push payload type for a new item.
	attentionNotificationType = "attention"
)

// Item kinds.
const (
	attentionKindAsk     = "ask"
	attentionKindSession = "session"
	attentionKindPlugin  = "plugin"
	// attentionKindQuestion is a session's held AskUserQuestion: answered on
	// the rendered view's question card.
	attentionKindQuestion = "question"
)

// attentionState is the queue's per-process state.
type attentionState struct {
	mu sync.Mutex
	// wakes wakes each OWNER's attention_wait calls when this process changes
	// one of that owner's asks — per owner, so a change for one owner does not
	// make every other owner's waiters re-read the database.
	wakes map[int64]*draftSignal
	// waits counts the attention_wait calls in flight, per asker and per owner
	// (attentionWaitSlot).
	waitsByAsker map[string]int
	waitsByOwner map[int64]int
	// waitsByAsk counts the attention_wait calls in flight per ask id: while
	// one waits on an ask, its answer is the waiter's and no turn is pushed
	// (attention_delivery.go).
	waitsByAsk map[int64]int
	// deliveries tracks the answer deliveries this process started, so a
	// shutdown (and a test) can wait for each to record its outcome;
	// deliveryBy names this process in a delivery's lease.
	deliveries     sync.WaitGroup
	deliveryByOnce sync.Once
	deliveryBy     string
	// graceOverride, when set (tests, before any delivery starts), replaces
	// attentionDeliveryGrace for this server.
	graceOverride *time.Duration
	// waiting is each owner's waiting sessions as last seen, by item key: what
	// a hub nudge is diffed against to push a new one and clear a gone one.
	waiting map[int64]map[string]attentionItem
	// seenHosts is each owner's hosts this process has already observed: a
	// host's FIRST observation seeds its waiting sessions without pushing, so a
	// restart (or the double rollout, or a host reconnecting) re-notifies none
	// — except a wait still inside its grace there, which is held as a new
	// one (diffHeld) and pushed once the grace has passed, if it still waits.
	seenHosts map[int64]map[string]bool
	// diffHeld is each owner's waiting items (by key) the diff is HOLDING:
	// new, not pushed, inside their grace (insideGrace, timed from the value:
	// the first nudge that saw it wait — or, on its host's first sight, its own
	// Since). Re-diffed on the attention sweep (recheckOfflineHosts) until each
	// is pushed or gone.
	diffHeld map[int64]map[string]time.Time
	// pushedAt is when each session item was last pushed: a session that goes
	// waiting again within attentionRepushAfter is not pushed again.
	pushedAt map[string]time.Time
	// episodeWaiting is each owner's covered waiting windows (by item key) as the
	// last hub nudge saw them, with session state on: only a window that
	// STARTED waiting since is looked up and pushed as an episode
	// (episodeWaitingPushes) — the push itself is claimed in the database, so
	// this only spares the reads. Each holds the window's episode key and place
	// as that nudge saw them: what the hook reads once the window stops waiting
	// (episodeWaitsAnswered) or loses its key (episodeHandedOver), when the
	// window itself can no longer name its episode.
	episodeWaiting map[int64]map[string]coveredWait
	// diffShown is each waiting item (by key) this diff PUSHED and has not
	// cleared: its notification is showing. A window that gains its session
	// key mid-wait is seeded as an episode only when it is (session_push.go).
	diffShown map[string]bool
	// drafts are the reply drafts whose `plugin` notification may be showing,
	// by draft id: what an expiry or a supersede clears (attention_drafts.go).
	drafts       map[int64]draftNote
	draftsSeeded bool
	// diffMu serialises attentionMirrorChanged's read-and-commit, so a
	// recompute that read an older hub state can never commit after a newer one.
	diffMu sync.Mutex
	// suggesting tracks the asks' suggestion generations this process started
	// (attention_suggest.go), so a test — and the shutdown, bounded — can wait.
	suggesting sync.WaitGroup
}

// attentionDiffHook, when set (tests), runs between a recompute's read of the
// hub and its commit.
var attentionDiffHook func()

// wakeFor is owner's wake-up signal.
func (st *attentionState) wakeFor(owner int64) *draftSignal {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.wakes == nil {
		st.wakes = map[int64]*draftSignal{}
	}
	w := st.wakes[owner]
	if w == nil {
		w = &draftSignal{}
		st.wakes[owner] = w
	}
	return w
}

// attentionItem is one entry of the unified read model.
type attentionItem struct {
	// refs are an ask's references (attention.Ask.Refs, migration 0206);
	// refCards what they name NOW, as the reader may read them
	// (Server.askRefCards: set by withAskBoxes and the ask page, nil
	// everywhere else — a push, attention_list). Not serialised.
	refs     []askref.Ref
	refCards []askRefCard
	// ownerCard: a chief's owner card (attention.Ask.OwnerCard), which may be
	// a proposal's card (withAskBoxes looks).
	ownerCard bool
	// saySoAsk: an open ask whose answer would be its owner's say-so
	// (chief_say_so.go saySoAsk), read from the ask as the item is built, so
	// drawing its step-up reads nothing more.
	saySoAsk bool
	// proposal is a chief proposal card's body (proposalKickoffBody: its
	// kickoff, read from the proposal row), drawn under the question; set by
	// withAskBoxes for the owner's pages only, nil everywhere else (a push,
	// attention_list), and not in the item's JSON.
	proposal *proposalBody
	// proposalCard: the ask page's ask is a chief proposal's card
	// (isProposalCard), whose answer is recorded and never delivered.
	proposalCard bool
	// wake is a mirrored session's ask's session wake (session_wake.go):
	// where the owner's answer or dismissal went to the session. Set for the
	// owner's Answered cards and ask page only; nil everywhere else.
	wake *sessionwake.Wake
	// noActions: its notification offers no chips and no signed answer
	// actions (a chief proposal's card, proposalCardFiled). Not serialised.
	noActions bool
	// optionsOnly: its notification's only buttons are its options, each a
	// signed answer — no inline Answer, no Dismiss, no suggestion (an
	// officer's task's dispatch card: officerCardItem). Its title is
	// pushTitle and its body pushText, whole lines, no options line. Not
	// serialised.
	optionsOnly bool
	// pushTitle, when set, is the notification's title (optionsOnly's card;
	// the chief's slots card).
	pushTitle string
	// phoneDraft, when set, is a phone decision card's draft as a
	// draft_media phone checks it (push.V2Draft, phoneDraftOf): payload v2's
	// `draft`. Not serialised.
	phoneDraft *push.V2Draft
	// chiefSlotsCard: the item is THE CHIEF'S SLOTS CARD (chief_slots_card.go,
	// attention.Ask.ChiefSlots); slots its rows, read now for the reader
	// (withAskBoxes, the ask page), nil everywhere else (a push,
	// attention_list). Not serialised.
	chiefSlotsCard bool
	slots          *chiefSlotsView
	// pushURL, when set, is where the notification's tap opens: a phone
	// decision card's (phone_decisions.go) is its subject's own card, never
	// the ask's page. Not serialised.
	pushURL string
	// showSession is an officer's ask's "Show session" button on its
	// officer's page (officer_origin.go), "" everywhere else. Not serialised.
	showSession string
	// upstreamText: Text was written by or for another site (a plugin's
	// inbound message, an outbound draft), drawn with ui.AskTextUpstreamHTML so
	// a /path in it is not linked to muster's. Not serialised.
	upstreamText bool
	// Key is the item's stable id: its DOM id, its notification tag's suffix.
	Key  string `json:"key"`
	Kind string `json:"kind"`
	// Source names who is waiting: the asking agent or session, the window,
	// the plugin.
	Source string `json:"source"`
	// OfficerID is the built-in officer that raised the ask or notice (its
	// "<type>:<area>" id), "" otherwise: Source says it in words ("Product
	// officer (Acme)"), and a machine reader needs the id.
	OfficerID string `json:"officer_id,omitempty"`
	// target is the part of Source that names a mirrored window's tmux target
	// (mirror.WhereTarget), "" for none: every display plains Source with
	// textplain.TitleKeeping(Source, target), so the target reaches the
	// reader verbatim and only the label around it is plained.
	target string
	// at is the window as muster named it before sessions had names
	// (mirror.SessionView.Place, shown "mango:1 @ atlas"), set with target
	// from the same window; the zero Place for none. notifyName adds it after
	// a human name.
	at mirror.Place
	// windowName is the window's plain name as the session lists name it —
	// mirror.SessionView.DisplayTitle over the whole list (windowDisplayName):
	// "fern · window 2" when another window of that session also reads
	// "fern" — set with at; "" for none. attentionTitle heads an unnamed
	// window's card with it.
	windowName string
	// Text is the item's SUBSTANCE in one line or a few: the question; what a
	// waiting session waits on (its pending action, mirror.Pending.Summary —
	// sessionWaitingText when its host says nothing); a held AskUserQuestion's
	// questions; a reply draft's inbound message ("<sender>: <excerpt>").
	Text    string   `json:"text"`
	Options []string `json:"options,omitempty"`
	// multi is the ask's own flag (attention.Ask.Multi, migration 0175): its
	// options are checkboxes and the answer joins the picks with
	// attention.OptionSep. Not serialised (attention_list predates it): the
	// Ask's card reads it to draw the form.
	multi bool
	// Detail is the second line, "" for none: the last thing a waiting
	// session's Claude said (mirror.Pending.Last); a draft's reply excerpt.
	Detail string `json:"detail,omitempty"`
	// Focus is a mirrored session's focus title (internal/focus), "" for none.
	Focus string `json:"focus,omitempty"`
	// Name is the session's stable name (internal/sessionname) when it has a
	// HUMAN one, "" otherwise (set by withFocus): what the Asks list and a
	// push title call the session. Source stays its place — the window's
	// tmux target — which the item's own page and the push body keep. With its
	// owner's "Show tmux sessions" on, a mirrored session's
	// name is followed by its window's codename and host (notifyName).
	Name string `json:"name,omitempty"`
	// human is the session's HUMAN name alone, as Name was before notifyName
	// (withNamesFrom sets both), "" for none: what a codename-first push title
	// puts after the codename (attentionNotification, names.go codenameTitle),
	// so the codename is never said twice.
	human string
	// focusAt is when Focus was written (withFocus), for its age on the Asks
	// list (ui.FocusAgeOf); zero for none or unknown.
	focusAt time.Time
	// focusAgeFields is Focus's age (focus_set_at, focus_age) as attention_list
	// gives it to the chief, a notice's push body says it (attentionPushBody)
	// and the attention summary's why repeats it — set by withFocusAges on the
	// SERVER's clock (s.now), the one the chief's tools age titles by. Unset
	// where nothing ran withFocusAges.
	focusAgeFields
	// Since is when the item started waiting: an ask's or a draft's creation, a
	// session's status time (when it went waiting), a held question's creation.
	// The queue is NEWEST FIRST by it (sortAttentionItems).
	Since time.Time `json:"since"`
	// Link is where the owner acts on it.
	Link string `json:"link"`
	// AskID is the ask's id ("ask" and "notice" items: a notice is an
	// attention_asks row too, dismissed by this id — never answered).
	AskID int64 `json:"ask_id,omitempty"`
	// Target is a notice's mirrored window as tmux takes it,
	// "<session>:<window index>", resolved NOW over the owner's windows
	// (noticeItem); "" for any other item, and for a notice whose session no
	// window holds now. What `muster nudge next` prints.
	Target string `json:"target,omitempty"`
	// Offline: a session item whose host dropped within attentionOfflineGrace,
	// shown as last seen.
	Offline bool `json:"offline,omitempty"`
	// host is a session item's host (its first observation seeds silently);
	// claudeSession its Claude session id (its focus); tool the NAME of the
	// tool it waits on (mirror.Pending.Tool) — all a push may say of it.
	host, claudeSession, tool string
	// subject is the session the item is about (an asking agent or mirrored
	// session, a waiting window's Claude session); zero for a reply draft.
	// sessions_overview reads it.
	subject focus.Subject
	// card is the entry the item is counted on (its sidebar row's attention
	// count, cards_attention.go); zero for none.
	card attentionCard
	// openCode is a waiting OPENCODE window's ask (attention_opencode.go): a
	// permission request or a question, and the answers muster can relay; nil
	// for any other item.
	openCode *openCodeAsk
	// suggestions are an ask's stored suggested replies (attention.Ask's,
	// migration 0057), "" none: what its notification and its page draw as
	// chips. Not in the item's JSON (attention_list), which predates them.
	suggestions []string
	// pushText, when set, replaces Text in the notification body (muster's
	// own unrouted-message ask: unroutedPushText; a reply draft's
	// draftPushBody); the page shows Text.
	pushText string
	// stepUp is a step-up confirmation card's parts (attention.Ask.StepUp,
	// migration 0171), nil for every other ask and for a card filed before
	// 0171: its push title is its Title and its push body its why and the
	// start of its preview (stepUpPushText) — never its Details.
	stepUp *attention.StepUpCard
	// stepUpDraft is the draft a step-up card is about, as the reader may
	// decide it (Server.stepUpDraftFor), nil for none: its card draws the
	// draft's own decision controls (askStepUpDraftHTML). Set by withAskBoxes
	// and the ask page; not serialised.
	stepUpDraft *plugins.DraftCard
	// stepUpWeb is what a step-up card's line offers its reader in the
	// browser (stepUpWebFor): Confirm and Refuse behind a passkey, the phone
	// line with where a passkey is added, or the phone line alone. Set by
	// withAskBoxes and the ask page; not serialised.
	stepUpWeb stepUpWebOffer
	// stepUpDraftRead: withAskBoxes read the card's draft (stepUpDraftsFor);
	// stepUpDraftSrc is who raised it, nil when the reader cannot read it —
	// what the filter chips name the card by (readAskSources), with no second
	// read.
	stepUpDraftRead bool
	// folded is, on a draft's newest open request, its draft's other open
	// requests (foldDraftRequests): drawn with it as one card when its draft
	// is, else each as its own.
	folded         []attentionItem
	stepUpDraftSrc *draftSource
	// Context is what a builtin officer's ask is about (attention.Ask's,
	// migration 0129), nil for none: drawn apart from the question on the
	// card and the ask page (officerContextHTML), and in attention_list.
	Context *attention.ItemContext `json:"context,omitempty"`
	// Why is why an agent's ask is here (attention.Ask's, migration 0145):
	// its own context, or muster's fallback (focus, last); nil for none.
	// Attachments are the files it carries. Both are the asker's: drawn
	// escaped under the question (ask_media.go), and in attention_list.
	Why         *attention.AskWhy      `json:"why,omitempty"`
	Attachments []attention.Attachment `json:"attachments,omitempty"`
	// heldLast is a held AskUserQuestion's session's last words before the
	// question (its window's Pending.Last, as its host read them), "" for
	// none and for every other item: the fallback why its card draws at
	// render time (heldWhy). Not serialised — never in attention_list or the
	// summary API.
	heldLast string
	// choices are a held question's choice labels, listed in its push only
	// (never in attention_list's options).
	choices []string
	// dictate is the microphone path an ask's answer box carries
	// (Server.dictatePath), "" for no mic; sessionLink the ask card's "View in
	// session" target (attentionSessionPath), "" for no link. Both are set by
	// withAskBoxes for the pages that draw them, never by askItem: the item is
	// built where no server is in reach (a push, attention_list).
	dictate, sessionLink string
	// pageOpen is the owner's view of the page a share link's card asks about
	// (Server.pageAskOpen), "" for every other ask: the card's "Open the
	// page" button, so its question needs no address. Set by withAskBoxes and
	// the ask page, for the pages that draw cards; not serialised.
	pageOpen string
	// hostJob is a scheduled host job's notice's card (hostJobCardFor): its
	// summary as it is now, its stderr folded, and its buttons; nil for
	// every other item. Set by withAskBoxes and the ask page; not
	// serialised.
	hostJob *hostJobCard
	// dictateOff: the server has no dictation, so the box draws the muted mic
	// linking to its Features ⓘ sheet (answerMic). Set with dictate.
	dictateOff bool
	// systemAsk: an ask muster raised itself (attention.Asker.System) — a task
	// ask, an unrouted message, a chief nudge. It names no session; a chief
	// nudge's is found through its decision (nudgeSessionPathIn).
	systemAsk bool
	// fromLander: a notice of the Lander's (noticeItem), which has its own
	// title (noticeTitleSuffix). Not serialised.
	fromLander bool
	// report: a notice that only says what was done (landerAboutLet): listed
	// and pushed, never counted as waiting (asksCounted). Not serialised.
	report bool
	// ask is the ask this item was made from (askItem), nil for any other
	// item: its notification asks askAnswersByTap of it (push_kinds.go).
	ask *attention.Ask
	// officerAsk: an ask muster raised for a builtin officer
	// (officerSystemAsk): its push opens officerDecisionCard's card.
	officerAsk bool
	// owner is an ask's owner (attention.Ask.Owner): the reader's own, or —
	// for a member — a TEAM's (team sharing 2b.3). Set by askItem; zero for
	// every other item.
	owner int64
	// toChief: an ask a session put to the chief (attention.Ask.ToChief),
	// which has no page. Set by askItem.
	toChief bool
	// page is the ask's own page (askPagePath) when the reader may open it
	// (askHasPage), "" otherwise and for every other item: what its card's
	// head links to. Set by withAskPages.
	page string
	// watchOnly, when set, is why this ask is drawn UNANSWERABLE for the
	// reader (teamWatcherOf: a viewer of the team that owns it): no options,
	// no answer box, no Dismiss — this sentence in their place. Set by
	// withAskBoxes, for the pages that draw answer forms.
	watchOnly string
	// stepUpWhy, when set, says this ask's answer needs a FRESH sign-in from
	// the reader (teamCardStepUpWhy) and is the confirm dialog's sentence: its
	// answer form is drawn data-step-up-form. Set by withAskBoxes.
	stepUpWhy string
	// taskID is the task an ask is about (attention.Ask.TaskID), 0 for none:
	// its card's source row links to it (askSourceChips). Set by askItem.
	taskID int64
	// officerPage, aboutSession and followsAsk are what an ask's or a
	// notice's source row links to besides its session and task
	// (ask_source.go): the officer's page, the session a chief's proposal is
	// about, and the earlier ask it follows (0 for none). Set by
	// withAskSources; not serialised.
	officerPage, aboutSession string
	followsAsk                int64
	// originSession is where an officer's ask was made (askOriginLink, from
	// the ask's stored origin), "" when none is stored or it cannot be
	// linked; originExact: it is the session the ask was made from (else its
	// instance's current one: a host officer's window, a pod with no session
	// recorded). Set on the ask's own page only (withAskOrigins).
	originSession string
	originExact   bool
	// defaultOff: this contract ask's officer has switched its no-answer
	// defaults OFF since the ask was filed, so expiry will not apply the
	// default its snapshot showed (officers.ApplyAtExpiry) — the card says so
	// (askDefaultApplies). Read by withAskSources, one read per owner.
	defaultOff bool
	// headline and headlineSummary are an ask's asker-given headline and
	// muster's summary of its question (attention.Ask's, migration 0218):
	// askHeadline picks what the card, page and push show. Set by askItem.
	headline, headlineSummary string
	// senderFull: this item's ask title is drawn on a screen (askSenderTitle),
	// so its asker's name is never cut (capSenderWho); a push's is.
	senderFull bool
	// sender is the ask's sender line as its reader's push would title it
	// (askSenderTitle, with the reader's codename-first choice), set by the
	// pages that draw cards (withAskSenders); "" draws askSenderTitle's
	// default (no codename first).
	sender string
	// reply is where a waiting window's card's reply box sends
	// (withSessionReplies: the reader's own window, its host -interactive),
	// nil for no box. Set for the Asks page only; not serialised.
	reply *sessionReply
	// doneKept: a Done of this waiting window can be kept (the Done store is
	// on, asks_inline.go). Set with reply; no Done is drawn without it.
	doneKept bool
	// settledHTML, when set, is this ask closed by a decision just made,
	// drawn settled in its old spot on the Open feed (asks_done.go
	// settledFeedItem) in place of its open card, and not counted.
	settledHTML string
}

// attentionCard is the entry an attention item belongs to: an agent's (an
// asking agent, a reply draft's drafting agent), a mirrored window by its
// address (a waiting window, a held question), or a mirrored Claude session
// on a host (an asking session), which the host's window list resolves to
// its window.
type attentionCard struct {
	agentID int64
	ref     ui.MirrorRef
	// claudeSession, with ref.Host: an asking mirrored session, by its Claude
	// session id.
	claudeSession string
}

// attentionPrincipal is ctx acting as owner, through authz.ViaAttention: how
// the hub's change nudge (which names only an owner) reads that owner's
// windows. internal/authz's withPrincipalLedger lists it.
//
// knownTeam (the session-state pass's team arm, #690 round 1, 🟡4) says the
// caller's own list names owner a TEAM: the team acting principal is built
// from that, with no account read — a failed read would build a member.
func (s *Server) attentionPrincipal(ctx context.Context, owner int64, knownTeam ...bool) context.Context {
	if len(knownTeam) > 0 && knownTeam[0] {
		return authz.WithPrincipal(ctx, teamActingPrincipal(owner, authz.ViaAttention))
	}
	return authz.WithPrincipal(ctx, s.principalFor(ctx, owner, authz.ViaAttention))
}

func attentionAskKey(id int64) string { return "ask-" + strconv.FormatInt(id, 10) }

func draftKey(id int64) string { return "draft-" + strconv.FormatInt(id, 10) }

// sessionKey is a waiting window's key: a hash of its address, so the key is
// DOM- and tag-safe whatever the host's names contain.
func sessionKey(host, session, window string) string {
	sum := sha256.Sum256([]byte(host + "\x00" + session + "\x00" + window))
	return "session-" + hex.EncodeToString(sum[:8])
}

// shownAskLabel is a's stored label as a surface shows it: a built-in
// officer's ask is stored under "officer <id>" (officerAskLabel, the key its
// page matches asks by) and SHOWN by what the officer is for, "Product officer
// (Acme)" (the jargon audit's U-24); any other label as stored.
func shownAskLabel(a attention.Ask) string {
	if id := officerAskID(a); id != "" {
		return ui.OfficerSourceName(id)
	}
	return a.Asker.Label
}

// officerAskID is the built-in officer that raised a, from its stored label
// ("officer <id>"), or "" when an officer did not. An item carries it as
// OfficerID, so a machine reader (the chief's attention_list) keeps the id
// its plain Source no longer spells.
func officerAskID(a attention.Ask) string {
	if id, ok := strings.CutPrefix(a.Asker.Label, officerAskLabel("")); ok && a.Asker.System {
		return id
	}
	return ""
}

// askerLabel is an ask's source by what it stored: its label (for a mirrored
// session, its name and host when it asked — no tmux target), else its ids.
// Every surface shows askSource, which falls back to this.
func askerLabel(a attention.Ask) string {
	if a.Asker.Label != "" {
		return shownAskLabel(a)
	}
	if a.Asker.AgentID > 0 {
		return "agent " + strconv.FormatInt(a.Asker.AgentID, 10)
	}
	return a.Asker.MirrorSession + " @ " + a.Asker.MirrorHost
}

// askNotShown follows an asking mirrored session's stored name when no
// window lists its Claude session now: muster says so rather than name a tmux
// target it cannot vouch for.
const askNotShown = " (not shown in any mirrored window now)"

// whereHostOffline follows a where whose host has dropped: the hub still
// lists its windows for a grace period, so the target is the last one known.
const whereHostOffline = " (host offline)"

// entryWhere is the words an attention surface names a resolved mirrored
// window by: mirror.Where, and whereHostOffline when its host has dropped and
// the hub still lists it.
//
// 🔴 ONE RULE, ONE PLACE for marking an offline-retained host: an ask's source
// (askSourceParts), a notice (noticeItem) and an episode's push title and
// "Stalled / waiting" row (episodeWho, through sessionKeyWhere) all take it
// from here.
func entryWhere(e mirror.SessionView) string {
	if !e.Online {
		return e.Where() + whereHostOffline
	}
	return e.Where()
}

// askSource is what an ask names as its source: for a mirrored session, the
// window running its Claude session NOW, by its exact tmux target
// (mirror.Where, resolved through claudeSessionEntry over hosts) — or its
// stored name and askNotShown when no window does; for every other asker (an
// agent, muster itself) askerLabel.
func askSource(a attention.Ask, hosts []mirror.HostView) string {
	src, _ := askSourceParts(a, hosts)
	return src
}

// askSourceParts is askSource and, when it names a window, that window's
// target (mirror.WhereTarget) — the part a display keeps verbatim
// (textplain.TitleKeeping); "" otherwise.
func askSourceParts(a attention.Ask, hosts []mirror.HostView) (src, target string) {
	src, target, _ = askSourceAt(a, hosts)
	return src, target
}

// askSourceAt is askSourceParts and the window's Place (attentionItem.at),
// the zero Place when it names no window.
func askSourceAt(a attention.Ask, hosts []mirror.HostView) (src, target string, at mirror.Place) {
	if a.Asker.MirrorSession == "" || a.Asker.AgentID > 0 || a.Asker.System {
		return askerLabel(a), "", mirror.Place{}
	}
	if e, ok := claudeSessionEntry(hosts, a.Asker.MirrorHost, a.Asker.MirrorSession); ok {
		return entryWhere(e), e.WhereTarget(), e.Place()
	}
	return askerLabel(a) + askNotShown, "", mirror.Place{}
}

// askNeedsHosts reports whether askItem needs the owner's windows for a
// (askSource): only a mirrored session's ask does.
func askNeedsHosts(a attention.Ask) bool {
	return a.Asker.MirrorSession != "" && a.Asker.AgentID == 0 && !a.Asker.System
}

// askHosts is ctx's principal's windows when a needs them (askNeedsHosts),
// else nil.
func (s *Server) askHosts(ctx context.Context, a attention.Ask) []mirror.HostView {
	if askNeedsHosts(a) && s.ext.Mirror != nil {
		return s.ext.Mirror.Hosts(ctx)
	}
	return nil
}

// askItemNow is askItem over ctx's principal's windows, read only when a
// needs them (askHosts).
func (s *Server) askItemNow(ctx context.Context, a attention.Ask) attentionItem {
	if a.Kind == attention.KindNotice {
		return s.noticeItemNow(ctx, a)
	}
	return askItem(a, s.askHosts(ctx, a)...)
}

// askItem is ask a as an attention item; hosts is its owner's windows, which
// a mirrored session's ask names its source from (askSource) — none given, it
// is named as no window showing it.
func askItem(a attention.Ask, hosts ...mirror.HostView) attentionItem {
	src, target, at := askSourceAt(a, hosts)
	it := attentionItem{Key: attentionAskKey(a.ID), Kind: attentionKindAsk, Source: src, OfficerID: officerAskID(a), target: target, at: at, windowName: windowDisplayName(hosts, at), Text: a.Question,
		Options: a.Options, multi: a.Multi, Since: a.CreatedAt, Link: attentionPath + "#" + attentionAskKey(a.ID), AskID: a.ID, suggestions: a.Suggestions,
		ownerCard: a.OwnerCard, saySoAsk: saySoAsk(a), owner: a.Owner, toChief: a.ToChief, taskID: a.TaskID, Why: a.Why, Attachments: a.Attachments, refs: a.Refs,
		headline: a.Headline, headlineSummary: a.HeadlineSummary}
	if a.Asker.System {
		it.systemAsk = true
		it.officerAsk = officerSystemAsk(a)
		// muster's own unrouted-message ask: a compact push (unroutedPushText).
		if t, ok := unroutedPushText(a.Question); ok {
			it.pushText = t
		}
		// A builtin officer's ask: what it is about (its ⓘ, its folded
		// details). 🔴 Its push says the question alone (decision 4: never a
		// preamble naming the officer or the item).
		if a.Context != nil {
			it.Context = a.Context
		}
		// A step-up card: its title, why and preview (host_stepup_card.go).
		if a.StepUp != nil {
			it.stepUp = a.StepUp
			it.pushText = stepUpPushText(a.StepUp)
		}
	}
	switch {
	case a.Asker.AgentID > 0:
		it.subject = focus.AgentSubject(a.Asker.AgentID)
		it.card.agentID = a.Asker.AgentID
	case a.Asker.MirrorSession != "":
		it.subject = focus.MirrorSubject(a.Asker.MirrorSession)
		it.card.ref.Host, it.card.claudeSession = a.Asker.MirrorHost, a.Asker.MirrorSession
	}
	it.ask = &a
	return it
}

// sessionWaitingText is a waiting session's text when its host says nothing
// of what it waits on (an older muster-mirror, a transcript it could not read):
// muster's own words — the prompt itself is in the session, one tap away.
const sessionWaitingText = "Waiting on you: a permission prompt or a question in the session."

// attentionOfflineGrace is how long a host that dropped keeps its waiting
// sessions in the queue, as last seen: a blip (a muster-mirror restart, a
// network hiccup) neither drops them from the view nor clears their
// notification — and when it comes back they are not pushed again. A host gone
// longer is gone from the queue and its notifications are cleared.
const attentionOfflineGrace = 5 * time.Minute

// attentionHostBelieved is THE ONE RULE for whose waiting windows the queue
// lists, read by the view and by the push diff alike (attentionMirrorChanged
// takes its items from waitingSessions), so the page and the phone cannot
// disagree: an online host that reports status (HostView.StatusReport), or a
// host that dropped less than attentionOfflineGrace ago (the hub keeps an
// offline host's statuses only when it reported them).
func attentionHostBelieved(h mirror.HostView, now time.Time) bool {
	if h.Online {
		return h.StatusReport
	}
	return !h.OfflineSince.IsZero() && now.Sub(h.OfflineSince) < attentionOfflineGrace
}

// waitingSessions is ctx's principal's mirrored windows whose Claude Code
// session reports StatusWaiting, in the hub's host order (Mirror.Hosts), for every host
// attentionHostBelieved believes.
func (s *Server) waitingSessions(ctx context.Context) []attentionItem {
	if s.ext.Mirror == nil {
		return nil
	}
	return s.waitingSessionsIn(ctx, s.ext.Mirror.Hosts(ctx))
}

// waitingSessionsIn is waitingSessions over hs, ctx's principal's hosts as
// one read of the hub: a caller that also shows the hosts (the attention
// summary) passes the SAME snapshot, so a host flapping between two reads
// cannot be online in one and offline in the other.
func (s *Server) waitingSessionsIn(ctx context.Context, hs []mirror.HostView) []attentionItem {
	if s.ext.Mirror == nil {
		return nil
	}
	// The open questions of a session's AskUserQuestion (internal/askq,
	// registered by the muster-mirror ask hook), by host and Claude session:
	// such a window is ONE item — the question, with its text — never a
	// "session waiting" item beside a question item (Claude Code reports the
	// window waiting while its picker shows).
	held := map[string]askq.Entry{}
	if owner := requestOwner(ctx); owner > 0 && s.asks != nil {
		for _, e := range s.asks.Pending(owner) {
			if e.Key.Source == askSourceMirror {
				held[e.Key.Scope+"\x00"+e.Key.Session] = e
			}
		}
	}
	type wait struct {
		since   int64
		q       *askq.Entry
		pending *mirror.Pending
		offline bool
		// openCode: an opencode window; answers: its host answers its asks
		// now.
		openCode, answers bool
	}
	now := s.now()
	waiting := map[string]wait{}
	for _, h := range hs {
		if !attentionHostBelieved(h, now) {
			continue
		}
		for _, w := range h.Windows {
			k := sessionKey(h.Host, w.Session, w.ID)
			if rt, ok := w.Spec(); ok && rt.PendingNamesAsk && !(rt.WaitsUnnamed && (w.Pending == nil || w.Pending.Kind == "")) {
				// A waiting window of a runtime that names its asks
				// (opencode): what its host says it waits on (opencode's asks,
				// attention_opencode.go). Its Pending names the ask; a host
				// that names none (older) still lists it as waiting.
				if w.Status == mirror.StatusWaiting {
					waiting[k] = wait{since: w.StatusSince, pending: w.Pending, offline: !h.Online, openCode: true, answers: h.Online && h.AnswersOn(rt)}
				}
				continue
			}
			if !w.Claude {
				// A window whose host says what it waits on without naming an ask
				// (the prompt in Codex's own terminal): one waiting session,
				// answered there.
				if rt, ok := w.Spec(); ok && rt.Caps.Prompts && w.Status == mirror.StatusWaiting {
					waiting[k] = wait{since: w.StatusSince, pending: w.Pending, offline: !h.Online}
				}
				continue
			}
			if e, ok := held[h.Host+"\x00"+w.ClaudeSession]; ok && w.ClaudeSession != "" {
				// Its Pending (when the host reads one while the picker shows) is
				// kept for the card's why: the last words before the question.
				waiting[k] = wait{since: e.Created.UnixMilli(), q: &e, pending: w.Pending, offline: !h.Online}
			} else if w.Status == mirror.StatusWaiting {
				waiting[k] = wait{since: w.StatusSince, pending: w.Pending, offline: !h.Online}
			}
		}
	}
	var out []attentionItem
	for _, e := range mirror.Ordered(hs) {
		k := sessionKey(e.Host, e.Session, e.Window)
		wt, ok := waiting[k]
		if !ok {
			continue
		}
		ref := ui.MirrorRef{Host: e.Host, Session: e.Session, Window: e.Window}
		it := attentionItem{Key: k, Kind: attentionKindSession, Source: e.Where(), target: e.WhereTarget(), at: e.Place(), windowName: e.DisplayTitle(), Text: sessionWaitingText, host: e.Host,
			claudeSession: e.ClaudeSession, Offline: wt.offline, Link: ref.ViewPath(), card: attentionCard{ref: ref}}
		if e.ClaudeSession != "" {
			it.subject = focus.MirrorSubject(e.ClaudeSession)
		} else if key := e.SessionKey(); key != "" && !wt.openCode {
			// Another runtime's session (Codex), by its key, as openCodeItem's.
			it.claudeSession, it.subject = key, focus.MirrorSubject(key)
		}
		if wt.openCode {
			s.openCodeItem(&it, e, wt.pending, wt.answers)
			if wt.since > 0 {
				it.Since = time.UnixMilli(wt.since)
			}
			out = append(out, it)
			continue
		}
		switch {
		case wt.q != nil:
			it.Kind, it.Text = attentionKindQuestion, heldQuestionText(*wt.q)
			if wt.pending != nil {
				it.heldLast = wt.pending.Last
			}
			// One question's choices are named in its PUSH (choices, not Options:
			// attention_list serialises Options as answers attention_answer takes,
			// and a held question is answered on its question card, not there);
			// several questions' are each their own.
			if len(wt.q.Questions) == 1 {
				for _, o := range wt.q.Questions[0].Options {
					if l := strings.TrimSpace(o.Label); l != "" {
						it.choices = append(it.choices, l)
					}
				}
			}
		case wt.pending != nil:
			// The host's words, already cleaned and capped on both sides
			// (mirror.CleanPending); the generic line when it names no action.
			if wt.pending.Summary != "" {
				it.Text = wt.pending.Summary
			}
			it.Detail, it.tool = wt.pending.Last, wt.pending.Tool
		}
		if wt.since > 0 {
			it.Since = time.UnixMilli(wt.since)
		}
		out = append(out, it)
	}
	// A window its owner marked Done on the Asks page, still waiting the wait
	// it was Done for, is out of the queue — of the page, the count and the
	// diff, whose push it clears (asks_inline.go). One session state covers is
	// an episode's, never left out here.
	if owner := requestOwner(ctx); owner > 0 {
		out = s.withoutWaitsDone(ctx, owner, out, func(it attentionItem) bool {
			if !s.sessionStateOn() {
				return false
			}
			_, _, _, ok := episodeCover(hs, it)
			return ok
		})
	}
	// 🔴 NAMED HERE, NOT ONLY IN withFocus: a held question or a waiting
	// window is PUSHED from this list directly (the queue's diff, an
	// episode's ask), with no withFocus in between — so its push title
	// would name the window's place instead of the session's name.
	s.withNames(ctx, out)
	return out
}

// heldQuestionText is a held AskUserQuestion's text as an item shows it: its
// question, or — when it asks several — each question's first line, numbered,
// one per line (a push quotes the first line alone).
func heldQuestionText(e askq.Entry) string {
	switch len(e.Questions) {
	case 0:
		return sessionWaitingText
	case 1:
		return e.Questions[0].Question
	}
	lines := make([]string, 0, len(e.Questions))
	for i, q := range e.Questions {
		lines = append(lines, strconv.Itoa(i+1)+". "+mirror.OneLine(firstLine(strings.TrimSpace(q.Question)), heldQuestionLineMax))
	}
	return strings.Join(lines, "\n")
}

// heldQuestionLineMax bounds each line of a multi-question item.
const heldQuestionLineMax = 120

// Draft excerpts (pendingDraftItems): the inbound message's first
// draftInboundMax runes, the reply's first draftReplyMax.
const (
	draftInboundMax = 160
	draftReplyMax   = 160
)

// draftInboundText is a draft's inbound message as one line: who sent it and
// the start of what they wrote (its subject when the body is empty). A sender
// the plugin did not verify is followed by unverifiedSenderNote: this line
// reaches the chief too (attention_list), not only the Attention view.
func draftInboundText(m plugins.Message) string {
	body := m.Body
	if strings.TrimSpace(body) == "" {
		body = m.Subject
	}
	who := mirror.OneLine(m.Sender, 80)
	if who == "" {
		who = "unknown sender"
	}
	if !m.SenderVerified {
		who += " " + unverifiedSenderNote
	}
	return who + ": " + mirror.OneLine(body, draftInboundMax)
}

// draftAttentionItem is one pending draft's Attention item. Its Text — the
// inbound message, or an outbound draft's line — is upstream text
// (upstreamText): a /path in it names a page of the venue, not muster's.
func draftAttentionItem(c plugins.DraftCard) attentionItem {
	it := attentionItem{Key: draftKey(c.Draft.ID), Kind: attentionKindPlugin, Source: c.PluginLabel,
		Text: draftInboundText(c.Message), Detail: "Draft reply: " + mirror.OneLine(c.Draft.Body, draftReplyMax),
		Since: c.Draft.CreatedAt, Link: draftLink(c.Draft.ID), pushText: draftPushBody(c.Message, c.PluginLabel), upstreamText: true}
	if c.Draft.IsOutbound() {
		it.Text, it.Detail = outboundAttentionText(c), "Draft: "+mirror.OneLine(c.Draft.Body, draftReplyMax)
	}
	// The agent that drafted it (none once that agent is deleted).
	if c.Draft.AgentID != nil {
		it.card.agentID = *c.Draft.AgentID
	}
	return it
}

// pendingDraftItems is ctx's principal's reply drafts awaiting approval.
func (s *Server) pendingDraftItems(ctx context.Context) ([]attentionItem, error) {
	if s.ext.Plugins == nil {
		return nil, nil
	}
	cards, err := s.ext.Plugins.DraftCards(ctx, pluginDraftsShown)
	if err != nil {
		return nil, err
	}
	s.withDraftOfficerNames(cards)
	var out []attentionItem
	now := time.Now()
	// A follow or a like is on its outreach batch's ONE item (outreach_batch.go),
	// counted from the whole batch, not from this cut.
	out = append(out, batchAttentionItems(s.withBatches(ctx, nil), now)...)
	// One item per pending content set (content_sets_ui.go).
	contentPending, contentReview := s.readContentCards(ctx)
	out = append(out, contentAttentionItems(contentPending)...)
	// One item per approved set with media in their veto window: the owner's
	// chance to veto (content_sets_ui.go).
	out = append(out, contentReviewAttentionItems(contentReview, now)...)
	for _, c := range cards {
		if c.Draft.Status != plugins.DraftPending || !c.Draft.ExpiresAt.After(now) || c.Draft.AwaitingCheck() {
			// An unchecked draft is not the owner's to decide yet.
			continue
		}
		if c.Draft.IsOutbound() && plugins.IsBatchKind(c.Draft.Target().Kind) {
			continue
		}
		out = append(out, draftAttentionItem(c))
	}
	return out, nil
}

// attentionItems is the unified read model for ctx's principal, NEWEST first
// (sortAttentionItems).
// A source that cannot be read is left out and named in the error; the rest
// are still returned.
func (s *Server) attentionItems(ctx context.Context) ([]attentionItem, error) {
	rd := s.readAsks(ctx)
	return s.attentionItemsWith(ctx, rd.hosts, rd.waiting)
}

// asksRead is ONE read of ctx's owner's hub for an Asks render (readAsks):
// the hosts and their waiting sessions (waitingSessionsIn over them). Every
// part of the list — its items (attentionItemsWith), which of them session
// state covers (pageAttentionItems), and the "Stalled / waiting" rows with
// their names and lines (episodeRowsHTML) — is drawn from this one snapshot,
// never a read of its own (TestTheAsksListReadsTheHostsOncePerRender). The
// zero value is a muster that mirrors nothing.
type asksRead struct {
	hosts   []mirror.HostView
	waiting []attentionItem
	// inline: the read is for a render that draws the cards' controls — the
	// Asks page and its live list (asksPageRead). The counts and the badges
	// read the same rows without them: no reply form is built and no send
	// queue is read for a row nobody draws.
	inline bool
	// unnamed: the caller names the stalled rows itself, from a read it makes
	// once (the phone's summary, phone_summary.go), so none is made per row.
	// Which rows there are does not depend on it.
	unnamed bool
}

// asksPageRead is readAsks for the Asks page and its live list: the rows'
// inline controls drawn (asksRead.inline).
func (s *Server) asksPageRead(ctx context.Context) asksRead {
	rd := s.readAsks(ctx)
	rd.inline = true
	return rd
}

// readAsks is the one asksRead of an Asks render.
func (s *Server) readAsks(ctx context.Context) asksRead {
	if s.ext.Mirror == nil {
		return asksRead{}
	}
	hs := s.ext.Mirror.Hosts(ctx)
	return asksRead{hosts: hs, waiting: s.waitingSessionsIn(ctx, hs)}
}

// attentionItemsWith is attentionItems over one read of ctx's principal's
// hub already made (readAsks): hs, and waiting, waitingSessionsIn over hs. A
// caller that also shows the hosts passes the SAME read. waiting is copied
// in, never changed: an Asks render draws its episode rows from the same
// slice.
func (s *Server) attentionItemsWith(ctx context.Context, hs []mirror.HostView, waiting []attentionItem) ([]attentionItem, error) {
	var out []attentionItem
	var errs []error
	if s.ext.Attention != nil {
		asks, err := s.ext.Attention.Open(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("asks: %w", err))
		}
		// The notices' sessions, in one read (attention_notice.go).
		notices, err := s.noticeDecisions(ctx, asks)
		if err != nil {
			errs = append(errs, fmt.Errorf("notices: %w", err))
		}
		for _, a := range asks {
			// A question to the chief is the chief's (chief_ask_tool.go), not
			// the owner's: the chief asks the owner with attention_ask if it must.
			if a.ToChief {
				continue
			}
			// A phone decision card is the PHONE's face of an item the queue
			// already lists (its draft, its batch, its officer's page):
			// listed once, there (phone_decisions.go).
			if a.PhoneDecision != nil {
				continue
			}
			// A mirrored session's ask (and a notice's window) is named from
			// the SAME read of the hub as the waiting sessions below (hs): one
			// read per build.
			if a.Kind == attention.KindNotice {
				out = append(out, noticeItem(a, notices, hs))
				continue
			}
			out = append(out, askItem(a, hs...))
		}
	}
	out = append(out, waiting...)
	drafts, err := s.pendingDraftItems(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("reply drafts: %w", err))
	}
	out = append(out, drafts...)
	// Plugin pairing requests (plugin_pairing.go).
	pairs, err := s.pendingPairItems(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("pairing requests: %w", err))
	}
	out = append(out, pairs...)
	// Task events the chief has not taken (task_routing.go).
	tasks, err := s.unroutedTaskItems(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("tasks to route: %w", err))
	}
	out = append(out, tasks...)
	sortAttentionItems(out)
	return out, errors.Join(errs...)
}

// sortAttentionItems orders items NEWEST FIRST across every source, by each
// item's own Since (an item with none last), ties broken by Key so the order
// never depends on which source was read first.
func sortAttentionItems(items []attentionItem) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if !a.Since.Equal(b.Since) {
			return a.Since.After(b.Since)
		}
		return a.Key < b.Key
	})
}

// withFocus sets each mirrored item's focus title (its Claude session's
// focus, internal/focus): read once, only when an item has a session, and
// only for the surfaces that show it (the page, the list, attention_list).
//
// A chief NOTICE already carries a title — the decision's snapshot of its
// session's focus (noticeItem) — and is given that focus's age when the
// session's stored focus still has that very title. A notice whose session has
// moved on to another title since shows its snapshot with no age: the stored
// time is the newer title's, not the snapshot's.
func (s *Server) withFocus(ctx context.Context, items []attentionItem) {
	need := false
	for _, it := range items {
		// Any item about a session needs the index too: for its stable name —
		// an agent's, and a mirrored session's own ask, which carries no
		// claudeSession of its own (its card does) and so was once titled by
		// its window's place whatever the session was called.
		need = need || it.claudeSession != "" || noticeFocus(it) || it.subject != (focus.Subject{})
	}
	if !need {
		return
	}
	fi := s.focusIndex(ctx)
	s.withNamesFrom(ctx, fi, items)
	for i := range items {
		if noticeFocus(items[i]) {
			if v, ok := fi[items[i].subject]; ok && v.Title == items[i].Focus {
				items[i].focusAt = v.UpdatedAt
			}
			continue
		}
		if v := fi.mirrorFocus(items[i].claudeSession); v != nil {
			items[i].Focus, items[i].focusAt = v.Title, v.UpdatedAt
		}
	}
}

// withNames sets each item's Name — the session's HUMAN stable name
// (humanName), "" when it has none — from ONE read of the stored names, only
// when an item names a session; an item already named is left alone.
func (s *Server) withNames(ctx context.Context, items []attentionItem) {
	for _, it := range items {
		if it.subject != (focus.Subject{}) && it.Name == "" {
			s.withNamesFrom(ctx, s.focusIndex(ctx), items)
			return
		}
	}
}

// withNamesFrom is withNames over an index the caller already read. A mirrored
// item's name carries its window's codename and host when ctx's principal turned
// on "Show tmux sessions" (notifyName; the preference read
// once, and only when an item has a human name to add it to).
func (s *Server) withNamesFrom(ctx context.Context, fi focusIndex, items []attentionItem) {
	tmux, read := false, false
	for i := range items {
		if items[i].subject != (focus.Subject{}) && items[i].Name == "" {
			n := s.humanName(ctx, fi, items[i].subject)
			if n != "" && !read {
				tmux, read = s.notifyTmuxOn(ctx, requestOwner(ctx)), true
			}
			items[i].Name, items[i].human = notifyName(n, items[i].at, tmux), n
		}
	}
}

// withFocusAges is withFocus, then each item's focus age at the server's clock
// (s.now): what attention_list, a notice's push and the attention summary
// carry (focusAgeFields). One focus read for all the items, as withFocus.
func (s *Server) withFocusAges(ctx context.Context, items []attentionItem) {
	s.withFocus(ctx, items)
	now := s.now()
	for i := range items {
		items[i].focusAgeFields = focusAgeFieldsOf(items[i].focusAt, now)
	}
}

// noticeFocus reports whether it is a chief notice that carries its session's
// focus title (noticeItem).
func noticeFocus(it attentionItem) bool {
	return it.Kind == attentionKindNotice && it.Focus != "" && it.subject.Valid() == nil
}

// attentionFocusHTML is an Asks list row's focus line: the title (plained),
// then its age when ui.FocusAgeOf shows one (" · 2d"), and muted when it is
// stale. The age is its own element, so the title's text is the title.
func attentionFocusHTML(title string, age ui.FocusAge) string {
	esc := html.EscapeString
	cls, stale, after := "break-words text-xs font-semibold text-fg2", "", ""
	if age.Stale {
		cls, stale = cls+" "+ui.FocusStaleClass, ` data-focus-stale`
	}
	if age.Text != "" {
		// Labelled: the card's header already ends in how long it has waited,
		// in the same "· 3m" shape; this one is how old the title is.
		after = `<span class="font-normal" data-focus-age title="` + esc(ui.FocusAgeTooltip(age)) + `" aria-label="` +
			esc(ui.FocusAgeTooltip(age)) + `">` + esc(ui.FocusAgeSuffix(age)) + `</span>`
	}
	return `<span class="` + cls + `"` + stale + `><span data-attention-focus>` + esc(title) + `</span>` + after + `</span>
`
}

// withAskBoxes sets what each ask's answer card draws besides its form (in
// place): the microphone (every ask, when dictation is on) and, with links,
// its "View in session" link (attentionSessionPath — the ask page's own rule,
// so the card and the page cannot disagree) — or, for a team's ask read by a
// viewer of the team, watchOnly in place of the answer controls. ctx is the
// reader's principal.
//
// links is false on a session page's asks block (attention_asker.go): those
// asks are that very session's, and a link to the page already open is noise.
func (s *Server) withAskBoxes(ctx context.Context, items []attentionItem, links bool) {
	withAskPages(ctx, items)
	s.withAskSenders(ctx, items)
	defer s.withAskSources(ctx, items, links)
	owner := requestOwner(ctx)
	dict := s.dictatePath()
	// The step-up cards whose draft the reader may decide here: their drafts
	// are read together after the loop (stepUpDraftsFor, one batch, no sweep).
	var stepUps []int
	// Whether the viewer's browser sign-in is stale now, read once (a say-so
	// ask's step-up, below).
	stale, staleRead := false, false
	staleSignIn := func() bool {
		if !staleRead {
			stale, staleRead = s.staleBrowserSignIn(ctx), true
		}
		return stale
	}
	for i := range items {
		if (len(items[i].refs) > 0 || items[i].Context != nil) && (items[i].Kind == attentionKindAsk || items[i].Kind == attentionKindNotice) {
			// Its reference cards and work chips, the item it was raised from
			// first, read NOW as the reader (ask_refs.go).
			items[i].refCards = s.askRefCards(ctx, askReadRefs(items[i].refs, items[i].Context))
		}
		if items[i].Kind == attentionKindNotice && owner > 0 {
			// A notice has no answer box (so no mic): only its session — and,
			// for a scheduled job's, the job's card (hostjobs_notice.go); for
			// the chief's slots card, its rows (chief_slots_card.go).
			if s.hostJobs != nil && strings.HasPrefix(items[i].Source, hostJobNoticeLabelPrefix) {
				items[i].hostJob = s.hostJobCardByID(ctx, items[i].AskID)
			}
			if items[i].chiefSlotsCard {
				items[i].slots = s.chiefSlotsViewByID(ctx, items[i].AskID, chiefSlotsBackFeed)
			}
			if links {
				items[i].sessionLink = s.attentionSessionPath(ctx, owner, items[i])
			}
			continue
		}
		if items[i].Kind != attentionKindAsk {
			continue
		}
		// Its suggested replies are drawn (as the card's chips) only while the
		// switches that make them allow it — the ask page's own rule
		// (askShowsSuggestions).
		if len(items[i].suggestions) > 0 && (s.ext.Suggest == nil || s.ext.Suggest.Enabled(ctx, items[i].owner) != "") {
			items[i].suggestions = nil
		}
		// 🔴 A TEAM'S ASK, READ BY A VIEWER OF THE TEAM (team sharing 2b.3,
		// 2b.4): drawn unanswerable, as the session view draws a team host's
		// question cards for a viewer (handleMirrorAsks) — one predicate,
		// teamWatcherOf. Drawing only: the answer and the dismissal are the
		// operator's write role (row-level security) and a team's end card is
		// refused a viewer again on the tap (teamEndCardRefusal).
		if teamWatcherOf(ctx, items[i].owner) {
			items[i].watchOnly = TeamAskViewerNote
		} else {
			items[i].dictate, items[i].dictateOff = dict, s.dictateOff()
			if items[i].stepUp != nil && items[i].owner == owner {
				stepUps = append(stepUps, i)
			}
		}
		if items[i].ownerCard && items[i].ask != nil {
			items[i].Text = s.withTaskText(ctx, *items[i].ask).Question
		}
		if items[i].ownerCard && owner > 0 {
			items[i].pageOpen = s.pageAskOpen(ctx, items[i].AskID)
			if a, err := s.ext.Attention.Get(ctx, items[i].AskID); err == nil {
				items[i].proposal = s.proposalKickoffBody(ctx, a)
				if items[i].watchOnly == "" {
					items[i].stepUpWhy = s.cardStepUpWhy(ctx, a)
				}
			} else {
				// The card's ask could not be read now: it may be a
				// proposal's, so it offers no accept (no start, no End it).
				items[i].proposal = proposalUnreadBody
			}
			items[i].Options = withoutProposalStarts(items[i].proposal, items[i].Options)
		} else if items[i].saySoAsk && owner > 0 && items[i].owner == owner && items[i].watchOnly == "" && staleSignIn() {
			// A plain question whose answer would be the owner's say-so, on
			// a stale sign-in, confirms first (chief_say_so.go). The stamp
			// came with the item (askItem): no read here, so a list composed
			// without a full store draws as before.
			items[i].stepUpWhy = SaySoAskStepUpWhy()
		}
		if links && owner > 0 {
			items[i].sessionLink = s.attentionSessionPath(ctx, owner, items[i])
		}
	}
	if len(stepUps) > 0 {
		ids := make([]int64, len(stepUps))
		for k, i := range stepUps {
			ids[k] = items[i].stepUp.DraftID
		}
		decide, read := s.stepUpDraftsFor(ctx, ids)
		// What the reader's account allows on a card in the browser: one read
		// for the whole list (stepUpWebAccount).
		account := s.stepUpWebAccount(ctx)
		for _, i := range stepUps {
			id := items[i].stepUp.DraftID
			items[i].stepUpDraft = decide[id]
			items[i].stepUpWeb = s.stepUpWebFor(ctx, account, items[i].AskID)
			items[i].stepUpDraftRead = true
			if d, ok := read[id]; ok {
				src := draftCardSource(d)
				items[i].stepUpDraftSrc = &src
				// A step-up card names no session of its own (muster raised
				// it): its "View in session" is its draft's (asks_done.go
				// draftSessionPath), as its card settled and on Done says.
				if links && items[i].sessionLink == "" {
					items[i].sessionLink = s.draftSessionPath(ctx, owner, d.Draft)
				}
			}
		}
	}
}

// askViewInSession is the label of the link to the session an ask is about,
// for a mirrored session and an agent alike: the first chip of an ask's
// source row (askSourceChips), and a waiting session's footer link.
const askViewInSession = "View in session"

// --- changes: SSE, push, waiters ---------------------------------------------

// attentionChanged tells owner's open views the queue moved and wakes that
// owner's waiters in this process.
func (s *Server) attentionChanged(owner int64, key string) {
	if owner <= 0 {
		return
	}
	s.attention.wakeFor(owner).signal()
	// A TEAM's item reaches its members' open pages through their own event
	// streams, which subscribe to each of their teams (team sharing 2b.3,
	// streamOwners) — one event, no member read here.
	s.broadcastTo(owner, EventAttentionChanged, key)
}

// attentionNotify pushes one new item to owner's devices, under the
// `attention` toggle. goNotify keeps it off the router: the router has no
// attention card, and its notifications are its own. A tap opens
// attentionOpenURL, which resolves the item's session (or its place on the
// queue) when tapped: nothing is read here.
func (s *Server) attentionNotify(owner int64, it attentionItem) {
	s.goNotify(owner, push.EventAttention, attentionNotification(it, false), nil)
}

// attentionNotification is item it's notification: its title (WHO, and that
// it asks or waits: attentionPushTitle), its body (WHAT: attentionPushBody),
// its tag, its tap URL and — for an ask — the chips a paired phone draws
// (payload v2's `ask`: its id, the asker's options, the suggested replies).
// update marks a re-push of a notification already shown under the same tag
// (the suggestions arrived): payload v2 says so, so the app replaces it
// without alerting again.
func attentionNotification(it attentionItem, update bool) RouterNotification {
	keep := it.target
	if it.Name != "" {
		// The name is plain already (internal/sessionname): kept whole, so
		// the push's own title rule does not plain it a second time — as the
		// title names it (an ask's: capSenderWho).
		keep = it.Name
		if it.Kind == attentionKindAsk {
			keep = capSenderWho(it, it.Name)
		}
	}
	url := attentionOpenURL(it.Key)
	if it.officerAsk {
		// An officer's question or escalation: its decision card
		// (officer_push.go). Read here, not at the filing, so a re-push
		// (repushAsk, the suggestions) opens the same card.
		url = officerDecisionCard(officerPushAsk, officerCardRef{ID: it.Key})
	}
	if it.pushURL != "" {
		url = it.pushURL
	}
	n := RouterNotification{Type: attentionNotificationType, ID: it.Key, Title: attentionPushTitle(it), Body: attentionPushBody(it),
		Tag: attentionTag(it.Key), Data: map[string]string{"url": url}, Update: update, TitleKeep: keep}
	n.CodenameTitle, n.CodenameKeep = attentionCodenameTitle(it)
	if it.Kind == attentionKindAsk && it.AskID > 0 && !it.noActions {
		// 🔴 A MULTI-SELECT ASK PUSHES THE SAME WAY, ONE CHIP PER OPTION
		// (it.multi is not read here): a lock-screen chip answers with ONE
		// label (push.MaxNativeChips, capped at 3), so multi-select is offered
		// on the ask's page alone and never drawn as checkboxes in a
		// notification. The owner who needs to pick several opens the page.
		n.Ask = &push.V2Ask{ID: it.AskID, Options: cleanChips(it.Options), Suggestions: cleanChips(it.suggestions)}
		// The signed ask actions are routed wherever the asks are
		// (device_actions.go): this item is one, so they are offered.
		n.AskActions = true
		// An officer's task's dispatch card: its two buttons only.
		n.AskOptionsOnly = it.optionsOnly
		// An officer draft's card for a draft_media phone: what to fetch and
		// check before it draws Approve.
		n.Draft = it.phoneDraft
	}
	// Its kind and, for a plain ask, the ask its buttons may answer.
	n.pushKind, n.inlineAsk = attentionPushKind(it)
	return n
}

// cleanChips is chips without any a secret scan would redact (redact.Secrets,
// the body's own rule): a chip is sent whole or not at all, and a redacted one
// would answer with text the asker never offered. nil for none.
func cleanChips(chips []string) []string {
	var out []string
	for _, c := range chips {
		if redact.Secrets(c) == c {
			out = append(out, c)
		}
	}
	return out
}

// sessionPushTitle is a waiting session's fixed title: its WHO and WHERE are
// in its body (attentionPushBody).
const sessionPushTitle = "A session is waiting on you"

// attentionPushTitle names WHO: "<asker> asks" for an ask (the frame's who:
// ask_frame.go), "<where> is asking" for a held question (the source is a
// title, plained once at the sink, goNotify); a waiting session's fixed
// sessionPushTitle.
func attentionPushTitle(it attentionItem) string {
	if it.pushTitle != "" && (it.Kind == attentionKindAsk || it.chiefSlotsCard) {
		// An officer's task's dispatch card names what it asks to do; the
		// chief's slots card, that its slots are full.
		return it.pushTitle
	}
	if it.stepUp != nil && it.Kind == attentionKindAsk {
		// A step-up card names what it asks to do ("Post to X?").
		return stepUpTitleText(it.stepUp)
	}
	switch it.Kind {
	case attentionKindSession:
		return sessionPushTitle
	case attentionKindNotice:
		// A notice asks nothing: it names the session (its stable name when
		// it has one, else where to look: sessionKeyWhere).
		return itemWho(it) + noticeTitleSuffix(it)
	case attentionKindQuestion:
		return itemWho(it) + heldPushTitleSuffix
	}
	return capSenderWho(it, itemWho(it)) + askPushTitleSuffix
}

// stepUpPushText is step-up card c's push body before its cut: its why, its
// where line, then its preview (a post's text), on one line. Never its
// Details.
func stepUpPushText(c *attention.StepUpCard) string {
	parts := []string{c.Why}
	if c.About != "" {
		parts = append(parts, c.About)
	}
	if c.Preview != "" {
		parts = append(parts, c.Preview)
	}
	if l := c.MediaLine(); l != "" && c.Preview == "" {
		parts = append(parts, l)
	}
	return strings.Join(parts, " · ")
}

// askPushTitleSuffix follows the asker in an ask's notification title
// ("Product officer (Acme) asks"), and heldPushTitleSuffix a held question's
// (a session's own AskUserQuestion: "fern is asking").
const (
	askPushTitleSuffix  = " asks"
	heldPushTitleSuffix = " is asking"
)

// attentionCodenameTitle is item it's push title with its window's codename
// first (names.go codenameTitle), for an owner who turned on "Start
// notification titles with the tmux name": a waiting window's fixed title
// gains the window's codename@host in front ("mango:1@ws · A session is
// waiting on you"); an ask, a held question and a notice put it before the
// session's HUMAN name ("mango:1@ws · Billing migration is asking"), never
// before notifyName's decorated one. "" (the title as it is) for no window, or
// for an ask, question or notice with no human name.
func attentionCodenameTitle(it attentionItem) (title, keep string) {
	if (it.stepUp != nil || it.pushTitle != "") && (it.Kind == attentionKindAsk || it.chiefSlotsCard) {
		// A step-up card is muster's own: no window to name (nor has the
		// chief's slots card).
		return "", ""
	}
	switch it.Kind {
	case attentionKindSession:
		return codenameLed(sessionPushTitle, it.at)
	case attentionKindNotice:
		return codenameTitle(it.human, noticeTitleSuffix(it), it.at)
	case attentionKindQuestion:
		return codenameTitle(it.human, heldPushTitleSuffix, it.at)
	}
	return codenameTitle(capSenderWho(it, it.human), askPushTitleSuffix, it.at)
}

// itemWho is who an item's push title names: the session's stable name when it
// has a human one (Name), else its Source.
func itemWho(it attentionItem) string {
	if it.Name != "" {
		return it.Name
	}
	return it.Source
}

// noticePushTitleSuffix follows a notice's place in its notification title.
const noticePushTitleSuffix = " may be waiting on you"

// landerNoticeTitleSuffix is that of the Lander's notices: most of them report
// and ask nothing, and one that needs its owner says so in its text.
const landerNoticeTitleSuffix = " has news for you"

// noticeTitleSuffix is what follows notice it's name, in its notification's
// title and as its page's heading.
func noticeTitleSuffix(it attentionItem) string {
	if it.fromLander {
		return landerNoticeTitleSuffix
	}
	return noticePushTitleSuffix
}

// attentionPushBody is an item's notification body.
//
// 🔴 FULL TEXT FOR A QUESTION, ON THE LOCK SCREEN TOO (operator decision "Full
// text always", which REPLACED the earlier "Summary only — WHO and WHERE, never
// WHAT" for asks and held questions):
//   - an ask: its question, then "Options: a · b · c" when the asker offered
//     any (the options line at most attentionPushOptionsMax, the question the
//     rest);
//   - a held question: its question (each question's first line, numbered,
//     when it asks several), and one question's choices.
//
// 🔴 A WAITING SESSION STAYS SUMMARY ONLY (operator decision): "Waiting: <tool
// name> · <window> @ <host>", or "Waiting: <window> @ <host>" when its host
// names no tool — never the command, path or URL its pending call carries,
// never what Claude said. Those are on the page. Its source is a TITLE (a
// window's name, often LLM-written), so it reads as the title rule makes it,
// here, before the cut; goNotify plains titles only, never bodies.
//
// Each line is one line (control characters and runs of space folded,
// mirror.OneLine) with anything shaped like a secret redacted
// (redact.Secrets); the whole is cut to attentionPushBodyMax on a character
// boundary with a visible "…" (push.CutClusters). The question is NOT run
// through the title rule: textplain drops a fenced code block whole, and the
// command a question asks about is exactly what must not vanish from it.
//
// 🔴 AN OFFICER'S DRAFT THE PHONE SHOWS WHOLE CARRIES ITS TEXT (owner decision
// "Drafts Approve/Reject with full text shown", so the owner approves only what
// they read): its phone decision card is an ask item whose pushText is the
// draft's exact text (phoneCardItem, fileDraftCard), drawn here like an ask's.
//
// A draft ITEM (attentionKindPlugin: any pending draft as the Asks page and
// the attention summary list it) still says who and where only —
// draftPushBody — and so does its body here, so this is every
// item's lock-screen text (the attention summary reads it,
// attention_summary.go): a draft item carries its draftPushBody in pushText,
// and one without (built elsewhere) says DraftPushBody, never its message.
func attentionPushBody(it attentionItem) string {
	var lines []string
	switch it.Kind {
	case attentionKindPlugin:
		if it.pushText != "" {
			return it.pushText
		}
		return DraftPushBody
	case attentionKindNotice:
		if it.chiefSlotsCard && it.pushText != "" {
			// The chief's slots card: what it asks, under its title.
			return push.CutClusters(pushLine(it.pushText), attentionPushBodyMax)
		}
		// The session's focus title, then the chief's message: no options
		// line, because a notice has none (and no buttons, payload v2's `ask`
		// is not sent for it: attentionNotification).
		var parts []string
		if title := pushLine(textplain.Title(it.Focus)); title != "" {
			parts = append(parts, noticePushFocusLine(title, ui.FocusAge{Text: it.Age}))
		}
		if l := pushLine(it.Text); l != "" {
			parts = append(parts, l)
		}
		return push.CutClusters(strings.Join(parts, "\n"), attentionPushBodyMax)
	case attentionKindSession:
		body := "Waiting: " + textplain.TitleKeeping(it.Source, it.target)
		if tool := mirror.OneLine(it.tool, mirror.MaxPendingTool); tool != "" {
			body = "Waiting: " + tool + " · " + textplain.TitleKeeping(it.Source, it.target)
		}
		return push.CutClusters(mirror.OneLine(body, 1<<20), attentionPushBodyMax)
	}
	if it.stepUp != nil && it.Kind == attentionKindAsk {
		// A step-up card: its why and the start of its preview, no options
		// line (Confirm and Refuse are the notification's own buttons).
		return push.CutClusters(pushLine(it.pushText), attentionPushBodyMax)
	}
	if it.optionsOnly && it.pushText != "" && it.Kind == attentionKindAsk {
		// An officer's task's dispatch card: its lines (task, where, repository,
		// brief), each one line, no options line (Approve and start and Don't
		// start are the notification's own buttons).
		var parts []string
		for _, l := range strings.Split(it.pushText, "\n") {
			if l = pushLine(l); l != "" {
				parts = append(parts, l)
			}
		}
		return push.CutClusters(strings.Join(parts, "\n"), attentionPushBodyMax)
	}
	opts := ""
	listed := it.Options
	if it.Kind == attentionKindQuestion {
		listed = it.choices
	}
	if len(listed) > 0 {
		parts := make([]string, 0, len(listed))
		for _, o := range listed {
			if o = pushLine(o); o != "" {
				parts = append(parts, o)
			}
		}
		if len(parts) > 0 {
			opts = push.CutClusters("Options: "+strings.Join(parts, " · "), attentionPushOptionsMax)
		}
	}
	if it.Kind == attentionKindAsk && it.pushText == "" {
		return askPushBodyOf(it, opts)
	}
	room := attentionPushBodyMax
	if opts != "" {
		room -= utf8.RuneCountInString(opts) + 1 // and its line break
	}
	if it.Kind == attentionKindAsk {
		// An ask's question is ONE line: its paragraphs run on.
		text := it.Text
		if it.pushText != "" {
			text = it.pushText
		}
		lines = append(lines, pushLine(text))
	} else {
		// A held question's several questions keep one line each.
		for _, l := range strings.Split(it.Text, "\n") {
			if l = pushLine(l); l != "" {
				lines = append(lines, l)
			}
		}
	}
	q := push.CutClusters(strings.Join(lines, "\n"), room)
	if opts == "" {
		return q
	}
	if q == "" {
		return opts
	}
	return q + "\n" + opts
}

// askPushBodyOf is an ask's notification body (operator decision: the
// headline and the options, the full question after them): its headline
// (askPushHeadline — "Summary: …" when it is muster's), then its options line
// (opts, already cut), then — when the question says more than its headline
// (askPushHasMore) — the question, one line, cut to what is left of
// attentionPushBodyMax. The phone shows the first line collapsed and the
// whole body expanded (payload v2's body, BigTextStyle: docs/push.md).
func askPushBodyOf(it attentionItem, opts string) string {
	var parts []string
	if h := askPushHeadline(it); h != "" {
		parts = append(parts, h)
	}
	// a contract ask: its recommendation (or what the answer is used for)
	// before the options, the no-answer line after them
	before, after := askContractPushLines(it)
	parts = append(parts, before...)
	if opts != "" {
		parts = append(parts, opts)
	}
	parts = append(parts, after...)
	// Judged on the redacted text, as the headline was made (askPushHeadline).
	red := it
	red.Text, red.headline, red.headlineSummary = redact.Secrets(it.Text), redact.Secrets(it.headline), redact.Secrets(it.headlineSummary)
	if askPushHasMore(red) || len(parts) == 0 {
		used := 0
		for _, p := range parts {
			used += utf8.RuneCountInString(p) + 1 // and its line break
		}
		if room := attentionPushBodyMax - used; room > 1 {
			if q := push.CutClusters(pushLine(it.Text), room); q != "" {
				parts = append(parts, q)
			}
		}
	}
	return push.CutClusters(strings.Join(parts, "\n"), attentionPushBodyMax)
}

// noticePushFocusLine is a notice's push line for its session's focus title
// (one line already, pushLine): the title, then its age (" · 2d",
// ui.FocusAgeSuffix) when ui.FocusAgeOf shows one — the Asks list's rule, so a
// title set within the day, like one the session has moved on from
// (withFocus), carries none and the line is the title alone.
//
// 🔴 THE AGE IS NEVER CUT, as in the dock and the palette: a line carrying an
// age is at most noticePushFocusMax runes, its title cut (with "…") to leave
// the age room. The body's own cut (attentionPushBodyMax) then only ever
// reaches the chief's message after it, which keeps the other half. A title
// with no age is sent as before, the body's cut alone bounding it.
func noticePushFocusLine(title string, age ui.FocusAge) string {
	suffix := ui.FocusAgeSuffix(age)
	if suffix == "" {
		return title
	}
	return push.CutClusters(title, noticePushFocusMax-utf8.RuneCountInString(suffix)) + suffix
}

// noticePushFocusMax bounds a notice push's focus line when it carries an age:
// half the body. (A summarizer's title is at most focus.TitleCapRunes, far
// under it; the bound is for a longer stored one.)
const noticePushFocusMax = attentionPushBodyMax / 2

// pushLine is s as one line of a notification: secrets redacted, control
// characters and runs of space folded (no length cut: the caller cuts on a
// character boundary).
func pushLine(s string) string {
	return mirror.OneLine(redact.Secrets(s), 1<<20)
}

// attentionClear closes an item's notification on owner's devices.
//
// 🔴 THE ONE WITHDRAWAL OF AN ATTENTION ITEM, whatever settled it: every path
// that answers, decides, cancels, expires or withdraws an ask reaches it
// through askSettled, and an ended episode through clearEpisode
// (TestEveryAttentionSettleReachesTheOneWithdrawal holds the callers). It goes
// to every device of the owner's (goNotify's fan-out) and is never muted (a
// withdrawal is not a notification; the `resolved` toggle is a task's own).
// An ask's is sent in order with its tag's other ordered sends and AGAIN after
// one fan-out while the ask is still settled (withdrawSettled,
// attentionKeySettled), so one that overtook its own push, or was lost on the
// way, does not leave the notification up for good. An episode's is sent once:
// clearEpisode already holds it until its push has landed, claims it, and the
// state pass's backstop retries it.
func (s *Server) attentionClear(owner int64, key string) {
	if episodeKeyID(key) > 0 {
		s.goNotify(owner, push.EventResolved, RouterNotification{Type: push.TypeResolved, ID: key, Tag: attentionTag(key), unmuted: true}, nil)
		return
	}
	s.withdrawSettled(context.Background(), owner, key, attentionTag(key), func(rctx context.Context) bool {
		// Read as the owner, at the re-check (no read on the caller's path).
		settled, known := s.attentionKeySettled(s.attentionPrincipal(rctx, owner), key)
		return known && settled
	})
}

// attentionTag is an item's notification tag.
func attentionTag(key string) string { return "attention-" + key }

// askSettled is every path that moved an ask out of open: clear its
// notification, update the views, wake the waiters.
func (s *Server) askSettled(a attention.Ask) {
	s.attentionClear(a.Owner, attentionAskKey(a.ID))
	s.attentionChanged(a.Owner, attentionAskKey(a.ID))
	// A confirmation card that would answer this ask can only be refused now:
	// it is closed with it (host_stepup.go).
	s.closeAnswerStepUps(a)
	// The one notification about several dropped messages goes with the last of them
	// (dropped_messages.go).
	s.clearDroppedPush(a)
}

// attentionRepushAfter: a session that goes waiting again within this long of
// its last push is not pushed again (waiting → busy → waiting is one episode).
const attentionRepushAfter = 2 * time.Minute

// AttentionMirrorChanged is attentionMirrorChanged for the mirror hub's
// waiting-set hook (mirror.Service.SetWaitingNotify; internal/cmd/server).
func (s *Server) AttentionMirrorChanged(owner int64) {
	if s == nil {
		return
	}
	s.attentionMirrorChanged(owner)
}

// attentionMirrorChanged diffs owner's waiting sessions against the last
// nudge's. A session that started waiting is pushed once it has waited out
// its GRACE (insideGrace, Server.waitingGrace: 60 s, the episode's own) — held
// until then (diffHeld), re-diffed on the attention sweep, and never pushed
// if it stopped waiting first — unless its host is observed for the first
// time in this process (seeded silently: a restart or a reconnect re-notifies
// nothing that was due before; a wait still inside its grace there is held
// like a new one) or it was pushed within attentionRepushAfter; one that
// stopped is cleared. Called on the hub's change nudge
// (BroadcastAgentsChangedFor).
func (s *Server) attentionMirrorChanged(owner int64) {
	if s.ext.Mirror == nil || owner <= 0 {
		return
	}
	s.attention.diffMu.Lock()
	defer s.attention.diffMu.Unlock()
	now := map[string]attentionItem{}
	hosts := map[string]bool{} // online now
	octx := s.attentionPrincipal(context.Background(), owner)
	hs := s.ext.Mirror.Hosts(octx)
	for _, h := range hs {
		if h.Online {
			hosts[h.Host] = true
		}
	}
	// The same nudges — a host connected, a window started waiting — are when
	// muster reads a waiting window's transcript for the AskUserQuestion it
	// shows open (mirror_ask_scan.go): a question outlives a restart.
	s.scanOpenAsks(owner, hs)
	waiting := s.waitingSessionsIn(octx, hs)
	// episodePushed: the items the episode path covered at the last nudge
	// (session state on) — handed to an episode then, so the diff does not
	// push them as new now — except one whose episode is still HELD
	// (episodeHandedOver).
	var episodePushed map[string]bool
	// A TEAM host's waiting window is an episode like a person's (team
	// sharing 2b.3): the state pass visits every team holding a mirror token
	// (sessionstate.PG.Owners' team arm), settles the episode and pushes it as
	// the team, and the push fan-out reaches the team's operators and
	// managers once each. (2b.2 kept a team's waits on the diff path until
	// that arm existed.)
	if s.sessionStateOn() {
		// 🔴 SESSION STATE ON: A WAITING WINDOW THAT SESSION STATE KEYS
		// (episodeCover) — WHATEVER IT WAITS ON, AN ANSWERABLE ASK TOO — IS AN
		// EPISODE, opened from here and pushed once per stop, claimed — held
		// for its grace and then pushed by the state pass (session_push.go,
		// EpisodeWaitingGrace) — and left out of this diff, which would push it
		// a second time and clear it the moment it stops waiting. Only a
		// window session state cannot key stays here, held by the same grace.
		kept, fresh, seed := waiting[:0:0], []attentionItem(nil), []attentionItem(nil)
		cur := map[string]coveredWait{}
		listed := map[string]bool{} // every item waiting now, covered or not
		s.attention.mu.Lock()
		if s.attention.episodeWaiting == nil {
			s.attention.episodeWaiting = map[int64]map[string]coveredWait{}
		}
		prev := s.attention.episodeWaiting[owner]
		for _, it := range waiting {
			listed[it.Key] = true
			key, _, w, ok := episodeCover(hs, it)
			if !ok {
				kept = append(kept, it)
				continue
			}
			if s.attention.diffShown[it.Key] {
				// 🔴 A WINDOW THAT GAINED ITS KEY MID-WAIT (its session id
				// arrived while it waited): today's path already PUSHED this
				// stop, and that notification is showing. It stays in today's
				// diff until it stops waiting — which closes that notification
				// as today — and its episode is SEEDED (claimed, nothing sent),
				// so neither path pushes it a second time. (One today's path
				// only SEEDED — a host's first sight, offline — was never
				// shown, so it is the episode's to push.)
				kept, seed = append(kept, it), append(seed, it)
				continue
			}
			cur[it.Key] = coveredWait{key: key, host: it.card.ref.Host, session: w.Session, window: w.ID}
			if _, was := prev[it.Key]; !was {
				fresh = append(fresh, it) // started waiting since the last nudge (or first seen by this process)
			}
		}
		// 🔴 A COVERED WINDOW THAT STOPPED WAITING (its prompt answered) ENDS
		// ITS STOP HERE, at once (episodeWaitsAnswered): left to the next pass, a
		// question asked right after it would join its episode and be timed from
		// ITS opening — pushed early, or at once, though the new question was
		// answered inside its own grace (audit round 1 F1).
		var left []coveredWait
		for k, cw := range prev {
			if _, still := cur[k]; !still && !listed[k] {
				left = append(left, cw)
			}
		}
		s.attention.episodeWaiting[owner] = cur
		s.attention.mu.Unlock()
		s.episodeWaitsAnswered(octx, hs, left)
		s.episodeWaitingPushes(octx, owner, fresh, hs, true)
		s.episodeWaitingPushes(octx, owner, seed, hs, false)
		// prev is never written again (cur replaced it), so it is read
		// unlocked here.
		episodePushed = s.episodeHandedOver(octx, kept, prev)
		waiting = kept
	}
	for _, it := range waiting {
		now[it.Key] = it
	}
	if attentionDiffHook != nil {
		attentionDiffHook()
	}
	at := s.now()
	var push []attentionItem
	var clear []string
	s.attention.mu.Lock()
	if s.attention.waiting == nil {
		s.attention.waiting = map[int64]map[string]attentionItem{}
		s.attention.seenHosts = map[int64]map[string]bool{}
		s.attention.pushedAt = map[string]time.Time{}
	}
	if s.attention.diffShown == nil {
		s.attention.diffShown = map[string]bool{}
	}
	if s.attention.diffHeld == nil {
		s.attention.diffHeld = map[int64]map[string]time.Time{}
	}
	held := s.attention.diffHeld[owner]
	if held == nil {
		held = map[string]time.Time{}
		s.attention.diffHeld[owner] = held
	}
	before := s.attention.waiting[owner]
	seen := s.attention.seenHosts[owner]
	if seen == nil {
		seen = map[string]bool{}
		s.attention.seenHosts[owner] = seen
	}
	// 🔴 A HOST THAT DROPPED (a blip, a restart of its muster-mirror) is not a
	// session that stopped waiting: waitingSessions keeps its items for
	// attentionOfflineGrace (attentionHostBelieved — the SAME rule the view
	// reads, so the page and the notification agree), so they are not cleared
	// here; and it is forgotten as seen, so when it comes back its waiting
	// sessions are seeded silently again. Past the grace they leave both.
	for h := range seen {
		if !hosts[h] {
			delete(seen, h)
		}
	}
	s.attention.waiting[owner] = now
	for k := range held {
		if _, ok := now[k]; !ok {
			delete(held, k) // stopped waiting inside its grace: never pushed
		}
	}
	for k, it := range now {
		from, holding := held[k]
		if _, ok := before[k]; ok && !holding {
			continue
		}
		if !holding {
			// A new wait's grace runs from now — the first nudge that saw it, as
			// an episode's runs from its opening.
			from = at
			if !seen[it.host] || episodePushed[k] {
				// The host's first observation: seed, do not push — and stamp it, so
				// the re-push window covers a seeded session too. Likewise a window
				// whose stop an EPISODE push covered at the last nudge: the stop was
				// pushed once already. 🔴 EXCEPT, on a first observation, a wait
				// on an online host that NO EARLIER PROCESS CAN HAVE PUSHED
				// (diffNeverPushed: its grace, by its own Since, ran out after this
				// process started — a restart, slow or not, or a reconnect, caught
				// it mid-hold, audit round 1 F2): it is held for the rest of its
				// grace, or pushed now if that has passed, once, if it still waits.
				// A wait with no Since (its age unknown), one whose grace ran out
				// before this process started (its push was due, and sent, then),
				// or one on an offline host is seeded, as before: a restart never
				// re-notifies it.
				since := it.Since
				if since.After(at) {
					since = at // a host clock ahead of this one: never a longer hold
				}
				if episodePushed[k] || it.Offline || !s.diffNeverPushed(since) {
					s.attention.pushedAt[k] = at
					continue
				}
				from = since
			}
		}
		// 🔴 THE HOLD (insideGrace — the episode's own rule): a new wait is
		// pushed only once it has waited out its grace, and only if it still
		// waits then; one answered inside it is never pushed. A held item on a
		// host that dropped stays held while it is listed, and pushes once the
		// grace has passed — a delay, never a silence.
		if insideGrace(at.Sub(from), s.waitingGrace) {
			held[k] = from
			continue
		}
		delete(held, k)
		// The re-push window is timed from when this wait STARTED (from), not
		// from its held push: waiting again within attentionRepushAfter of the
		// last push is the same episode, however long its grace held it.
		if last, ok := s.attention.pushedAt[k]; ok && from.Sub(last) < attentionRepushAfter {
			continue // the same episode, back again
		}
		s.attention.pushedAt[k] = at
		s.attention.diffShown[k] = true
		push = append(push, it)
	}
	moved := false // an item still waiting whose substance changed
	for k, old := range before {
		cur, ok := now[k]
		if !ok {
			delete(s.attention.diffShown, k)
			clear = append(clear, k)
		} else if cur.Text != old.Text || cur.Detail != old.Detail || cur.Offline != old.Offline {
			moved = true
		}
	}
	for h := range hosts {
		seen[h] = true
	}
	s.attention.mu.Unlock()
	for _, it := range push {
		s.attentionNotify(owner, it)
	}
	for _, k := range clear {
		s.attentionClear(owner, k)
	}
	if len(push) > 0 || len(clear) > 0 || len(now) != len(before) || moved {
		s.attentionChanged(owner, "")
	}
}

// diffNeverPushed reports whether a waiting item that started at since can
// have been pushed by no process before this one: its grace (insideGrace,
// timed from since) ran out at or after this process started, so the push it
// was held for was never due while an earlier process ran. False for a zero
// since (its age unknown). 🔴 THE DIFF'S PUSHES ARE NOT RECORDED ANYWHERE A
// RESTART CAN READ, so this is what a host's first sight trusts: a wait whose
// push fell due before this process started is taken as pushed then — and so
// is one whose push fell due while muster was DOWN (accepted: a restart never
// re-notifies, and nothing tells the two apart).
func (s *Server) diffNeverPushed(since time.Time) bool {
	return !since.IsZero() && !since.Add(s.waitingGrace).Before(s.startedAt)
}

// coveredWait is a waiting window session state covers (episodeCover) as a hub
// nudge saw it: its episode key and where it is.
type coveredWait struct {
	key, host, session, window string
}

// recheckOfflineHosts re-runs the diff for every owner with an item of a host
// that dropped — nothing nudges for a host that is gone, so without this its
// items would outlive attentionOfflineGrace on the owner's devices — and for
// every owner with an item the diff is HOLDING (diffHeld): nothing nudges for
// a window that just sits waiting, so this is what pushes it once its grace
// has passed. On the attention sweep.
func (s *Server) recheckOfflineHosts() {
	var owners []int64
	s.attention.mu.Lock()
	for owner, items := range s.attention.waiting {
		if len(s.attention.diffHeld[owner]) > 0 {
			owners = append(owners, owner)
			continue
		}
		for _, it := range items {
			if it.Offline {
				owners = append(owners, owner)
				break
			}
		}
	}
	s.attention.mu.Unlock()
	for _, o := range owners {
		s.attentionMirrorChanged(o)
	}
}

// RunAttentionSweep expires lapsed asks until ctx ends (interval <= 0: every
// 30s): each is cleared from its owner's devices and views, and its waiters
// woken. It also delivers every owed answer (deliverDueAnswers: after a
// restart, a busy agent, a retry). It also clears the notification of a reply draft that expired
// (expireDraftNotes) and of a plugin pairing request that expired
// (withdrawExpiredPairs), and puts in front of the owner every plugin message the
// chief has not acted on (sweepUnroutedMessages, unrouted.go). Started by
// internal/cmd/server beside the other background loops; it does nothing without
// a store.
func (s *Server) RunAttentionSweep(ctx context.Context, interval time.Duration) {
	if s.ext.Attention == nil {
		return
	}
	if interval <= 0 {
		interval = attentionSweepInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.expireAsks(ctx)
		// A dispatch card whose hold lapsed is withdrawn with it (hold_lapse.go).
		s.withdrawLapsedHoldCards(ctx)
		s.deliverDueAnswers(ctx)
		// The lines owed to mirrored sessions (session_wake.go).
		s.wakeDraftOutcomesDue(ctx)
		s.deliverDueWakes(ctx)
		s.putDueQuestions(ctx)
		// An officer's task handed to the chief (officer_task_handoff.go).
		s.putDueHandoffs(ctx)
		s.expireDraftNotes(ctx)
		// A plugin pairing request that expired undecided (plugin_pairing.go).
		s.withdrawExpiredPairs(ctx)
		s.lapseDraftChecks(ctx)
		s.recheckOfflineHosts()
		// A message the chief took and did nothing with (dropped_messages.go).
		s.sweepDroppedMessages(ctx)
		s.sweepUnroutedMessages(ctx)
		// A task the chief took and did nothing with (task_turn_ended.go).
		s.sweepUnansweredTasks(ctx)
		// An assigned task's card: closed with its task, never left expired
		// (task_cards.go).
		s.closeDoneTaskCards(ctx)
		s.reopenLapsedTaskCards(ctx)
		// …nor left with only a start card that lapsed (start_card_return.go).
		s.returnLapsedStarts(ctx)
		// The answer-attempt log's retention (ask_attempts.go): hourly.
		s.pruneAskAttempts(ctx)
		// The error log's retention (errors.go): hourly.
		s.pruneErrorLog(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// expireAsks is one sweep.
func (s *Server) expireAsks(ctx context.Context) {
	due, err := s.ext.Attention.ExpireDue(ctx)
	if err != nil {
		s.logger.Printf("attention: expire: %v", err)
		return
	}
	for _, a := range due {
		s.askSettled(a)
	}
}

// --- routes ------------------------------------------------------------------

func (s *Server) registerAttentionRoutes(mux Mux) {
	mux.HandleFunc("GET "+attentionPath, s.requireSession(s.handleAttentionPage))
	mux.HandleFunc("GET "+attentionPath+"/items", s.requireSession(s.handleAttentionItems))
	// The History page (asks_history.go): Done, the decided drafts, Nudges, the Log.
	mux.HandleFunc("GET "+asksHistoryPath, s.requireSession(s.handleAsksHistory))
	mux.HandleFunc("GET "+asksDraftsPath, s.requireSession(s.handleAsksDrafts))
	mux.HandleFunc("GET "+attentionAskerPath, s.requireSession(s.handleAttentionAsker))
	mux.HandleFunc("GET "+attentionOpenPath+"{key}", s.requireSession(s.handleAttentionOpen))
	mux.HandleFunc("GET "+askPagePrefix+"{id}", s.requireSession(s.handleAskPage))
	mux.HandleFunc("GET "+ui.AttentionBadgePath, s.requireSession(s.handleAttentionBadge))
	// What a status bar polls (attention_summary.go): a PERSONAL token only, so
	// it reads as that token's owner. It is the one route a bar-summary token
	// (apitokens.ScopeSummary) reaches (tokenScopeRoutes).
	mux.HandleFunc("GET "+attentionSummaryPath, s.requireAPIToken(s.handleAttentionSummary))
	mux.HandleFunc("POST "+attentionPath+"/asks/{id}/answer", s.requireOperatorWrite(s.handleAttentionAnswerForm))
	mux.HandleFunc("POST "+attentionPath+"/asks/{id}/cancel", s.requireOperatorWrite(s.handleAttentionCancelForm))
	// A row's Stop on the chief's slots card (chief_slots_card.go): the
	// owner's session, the provisioner and same-origin are its wrappers; the
	// handler checks the card is the reader's own and the agent one of its
	// listed slots, and stops through the agent page's own lifecycle.
	// The pattern is spelled literally (provisioner_seam_test derives the
	// provisioner's routes from literal patterns); it equals chiefSlotsStopPath.
	mux.HandleFunc("POST /asks/chief-slots/{ask}/agents/{id}/stop", s.requireSession(s.requireLifecycleProvisioner(s.requireSameOrigin(s.handleChiefSlotsStop))))
	// …and at its old address (asks_legacy.go), spelled literally too.
	mux.HandleFunc("POST /attention/chief-slots/{ask}/agents/{id}/stop", s.requireSession(s.requireLifecycleProvisioner(s.requireSameOrigin(s.handleChiefSlotsStop))))
	// A step-up card's Confirm or Refuse in the browser, each behind a passkey
	// ceremony made for that card (stepup_web_confirm.go).
	mux.HandleFunc("POST "+attentionPath+"/asks/{id}/stepup/passkey/options", s.requireOperatorWrite(s.handleStepUpCardPasskeyOptions))
	mux.HandleFunc("POST "+attentionPath+"/asks/{id}/stepup/passkey/verify", s.requireOperatorWrite(s.handleStepUpCardPasskeyVerify))
	mux.HandleFunc("POST "+attentionPath+"/asks/{id}/redeliver", s.requireOperatorWrite(s.handleAttentionRedeliverForm))
	// A session wake's Retry delivery (session_wake.go): a draft card's.
	mux.HandleFunc("POST "+attentionPath+"/wakes/{id}/retry", s.requireOperatorWrite(s.handleSessionWakeRetry))
	// A waiting window's Done and a stalled row's Dismiss (asks_inline.go).
	mux.HandleFunc("POST "+asksWaitDonePath, s.requireOperatorWrite(s.handleAsksWaitDone))
	mux.HandleFunc("POST "+asksEpisodeDismissPath, s.requireOperatorWrite(s.handleAsksEpisodeDismiss))
	mux.HandleFunc("POST "+attentionOpenCodePath, s.requireOperatorWrite(s.handleAttentionOpenCodeAnswer))
	// THE OLD ADDRESS, /attention (asks_legacy.go): every page under it
	// redirects to its /asks address; its forms' posts are still taken.
	s.registerLegacyAttentionRoutes(mux)
}

// handleAttentionPage is GET /asks, the Asks page: ONE feed of
// everything waiting on the owner (asks_history.go). An old ?tab= naming
// what is no longer waiting (Done, the decided drafts, Nudges, the Log) goes
// to the History page on that tab (asksTabDestination).
func (s *Server) handleAttentionPage(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil && s.ext.Plugins == nil && !s.chiefNudgesOn() {
		http.NotFound(w, r)
		return
	}
	// The same URL answers a navigation and the search box's live request
	// differently (asksSearchLive).
	w.Header().Add("Vary", "HX-Request, HX-Target")
	if asksSearchLive(r) {
		s.writeAsksSearchLive(w, r)
		return
	}
	if to := asksTabDestination(r.URL.Query()); to != "" {
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	s.renderAttentionPage(w, r, http.StatusOK, "")
}

// renderAttentionPage is the Asks page the request names: the feed, or — for
// a ?tab= that names one of its tabs — the History page.
func (s *Server) renderAttentionPage(w http.ResponseWriter, r *http.Request, code int, problem string) {
	s.renderAsksPage(w, r, code, problem, r.URL.Query().Get(asksTabParam), asksFocus(r))
}

// renderAsksPage writes the Asks page for tab — the History page on its tab
// when tab names one of them (asksHistoryTabOf: Done, the decided drafts,
// Nudges, the Log), else the feed. focus (0 for none) is a draft drawn
// whatever the views' cut (readDraftViews).
func (s *Server) renderAsksPage(w http.ResponseWriter, r *http.Request, code int, problem, tab string, focus int64) {
	if h := asksHistoryTabOf(tab); h != "" {
		s.renderAsksHistory(w, r, code, problem, h)
		return
	}
	// THE STREAM'S MARK, read BEFORE any list below: the live script re-reads
	// the list when its stream's hello says an event was published since
	// (ui.AttentionLiveScript). Read after, an ask filed in between would be
	// missing from the page AND match the hello.
	mark := s.streamMark(r.Context())
	// THE SEARCH (asks_search.go): ?q= on the page itself. Submitted (Enter,
	// or a link), an id that finds exactly one thing goes straight to it;
	// anything else lists its results where the feed would be. (The box's
	// live request never reaches here: handleAttentionPage answers it.)
	searchRaw, search, searching := asksSearchRequest(r)
	var found asksSearchResult
	if searching && r.URL.Path == attentionPath {
		found = s.searchAsks(r.Context(), search)
	} else {
		searching = false
	}
	rd := s.asksPageRead(r.Context()) // the render's one hub read (asksRead)
	// THE FILTER (asks_filter.go): ?type= and ?from=, over every list below.
	flt := s.requestAsksFilter(r, func() []mirror.HostView { return rd.hosts })
	if searching {
		// Not when htmx restores a history entry it holds no copy of (Back to
		// an address the typing set): Back draws the list it left, not the ask.
		// A filtered search jumps only to what the filter keeps.
		if to := asksSearchJump(search, s.filteredSearch(r.Context(), found, flt)); to != "" && code == http.StatusOK && problem == "" && r.Header.Get("HX-History-Restore-Request") != "true" {
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
	}
	items, err := s.attentionItemsWith(r.Context(), rd.hosts, rd.waiting)
	s.withFocus(r.Context(), items)
	s.withAskBoxes(r.Context(), items, true)
	s.withSessionReplies(r.Context(), items, rd.hosts)
	if err != nil {
		s.logger.Printf("attention: page: %v", err)
		if problem == "" {
			problem = "Part of the queue could not be read."
		}
	}
	var b strings.Builder
	now := s.now() // the server's clock: a focus title's age is the chief's and the push's (FocusAgeOf)
	// The drafts awaiting a decision: cards of the feed.
	var pending, archived []plugins.DraftCard
	draftsOK := true
	if s.ext.Plugins != nil {
		pending, archived, draftsOK = s.readDraftViews(r.Context(), focus)
	}
	// A DECIDED draft a link names (?draft=, an old ?tab=drafts#draft-4 for
	// a draft decided meanwhile) is no longer in the feed: it is the History
	// page's, where its card is.
	if focus > 0 && code == http.StatusOK && problem == "" && !searching && slices.ContainsFunc(archived, func(c plugins.DraftCard) bool { return c.Draft.ID == focus }) &&
		!slices.ContainsFunc(pending, func(c plugins.DraftCard) bool { return c.Draft.ID == focus }) {
		http.Redirect(w, r, draftDecidedLink(focus), http.StatusFound)
		return
	}
	var searchItems []attentionItem
	for _, a := range found.asks {
		searchItems = append(searchItems, searchItem(a))
	}
	seen := make([]plugins.DraftCard, 0, len(pending)+len(found.drafts))
	seen = append(append(seen, pending...), found.drafts...)
	x := s.readAskSources(r.Context(), seen, items, searchItems)
	var feed string
	var open int
	// The feed's items (askFeedNow's): read once, for the feed and the count.
	page, rows, rowsN, waits := s.asksPage(r.Context(), items, rd, now)
	// A card a decision just closed (?settled=, asks_done.go): drawn settled
	// in its old spot, never counted, whatever the filter.
	settled, isSettled := s.settledFeedItem(r, func() []mirror.HostView { return rd.hosts })
	if flt.on() {
		// The count is THE ONE OPEN COUNT's rule over the filtered list
		// (asksPendingOf: what waits on the reader — a team's ask a viewer
		// watches is listed, not counted); no stalled rows here.
		mine := flt.items(x, page)
		open = asksPendingOf(r.Context(), mine, 0)
		if isSettled {
			mine = withSettled(mine, settled)
		}
		feed, _ = askFeedHTML(mine, "", 0, now)
		if len(mine) == 0 {
			feed = asksFilterEmptyHTML("") + ui.AsksDraftsMarkerHTML(0)
		}
	} else {
		// askFeedNow over the page read above.
		open = asksPendingOf(r.Context(), page, waits)
		if isSettled {
			page = withSettled(page, settled)
		}
		feed, _ = askFeedHTML(page, rows, rowsN, now)
	}
	// THE HEADING: the name, the open count, the way to History and the
	// search box (asks_search.go) — on one row, so the feed starts right
	// under it. A filter rides along on the search's submit and its live
	// search.
	b.WriteString(`<section class="flex flex-col gap-3" data-testid="attention-page">
<div class="flex items-center gap-2 px-1"><h1 class="text-balance text-base font-semibold text-fg">Asks</h1>` + ui.AsksOpenCountHTML(open) +
		asksHistoryLinkHTML() + ui.AsksSearchFormHTML(attentionPath, searchRaw, asksSearchKeep(flt)...) + `</div>
`)
	b.WriteString(problemNode(problem))
	// THE RESULTS REGION, then THE FEED (and what goes over it), both always
	// drawn: while the region holds results the stylesheet hides the feed, so
	// the search as you type can empty it and the feed is back, live, with no
	// reload (ui/asks_search.go).
	results := ""
	if searching {
		results = asksSearchHTML(searchRaw, searchFiltered(found, flt, x), now)
	}
	b.WriteString(ui.AsksSearchRegionHTML(results))
	b.WriteString(`<div class="` + ui.AsksMainClass + `" data-asks-main>`)
	if flt.on() {
		// The address's filter (a session page's badge links with ?from=)
		// says whose asks these are, and how to see all of them.
		b.WriteString(ui.AsksFilterHTML(flt.label, asksFilterHref(attentionPath, r.URL.Query(), "", "")))
	}
	b.WriteString(attentionNotice(r))
	// The feed's notice: a card post refused after the card left the page.
	b.WriteString(ui.AsksFeedNoticeHTML)
	if !draftsOK && problem == "" {
		b.WriteString(problemNode("The reply drafts could not be read."))
	}
	b.WriteString(draftsFeedChangedHTML)
	pending = feedDrafts(flt.draftCards(x, pending), flt)
	contentPending, contentReview := s.readContentCards(r.Context())
	// THE ONE FEED (asks_history.go): one auto-fill grid (ui.AsksFeedGridClass)
	// whose cards are three lists' — the content sets, the queue's
	// (#attention-items, kept live by the queue's event) and the reply
	// drafts awaiting a decision (#asks-drafts-pending, re-drawn only when
	// their set is unchanged: APPROVE WHAT YOU SAW, asks_drafts.go) — each a
	// part of the grid (display: contents), so they read as one list.
	b.WriteString(`<div class="` + ui.AsksFeedGridClass + `" data-asks-feed-grid>`)
	b.WriteString(contentCardsListHTML(contentPending, contentReview, time.Now(), cardPlace{}, ui.AsksFeedPartClass))
	b.WriteString(`<ul id="attention-items" class="` + ui.AsksFeedPartClass + `" data-testid="attention-items" data-asks-feed aria-live="polite">` + feed + `</ul>`)
	b.WriteString(`<ul id="asks-drafts-pending" class="` + ui.AsksFeedPartClass + `" data-testid="drafts-pending" data-draft-ids="` + draftIDs(pending) + `">` +
		draftsFeedHTML(pending, s.withDictation(cardPlace{})) + `</ul>`)
	b.WriteString(`</div>`)
	empty := ui.AsksAllClearHTML
	if flt.on() {
		empty = asksFilterEmptyHTML("")
	}
	b.WriteString(`</div>
</section>
<template id="asks-empty-tpl">` + empty + `</template>
`)
	if flt.on() {
		// The live lists keep the filter.
		b.WriteString(ui.AttentionLiveScript("attention-items", attentionPath+"/items?"+flt.query(), EventAttentionChanged, mark))
	} else {
		b.WriteString(attentionPageScript(mark))
	}
	// The answer boxes' mic (once, after the list it reveals; the live
	// refresh's new boxes are shown by ui.DictateRevealEvent).
	b.WriteString(ui.DictateScriptHTML(s.dictatePath()))
	b.WriteString(asksPageScript)
	b.WriteString(ui.AsksFeedScriptHTML())
	// The cards' id chips (ui/ask_id.go): plain text until this runs.
	b.WriteString(ui.IDCopyScriptHTML())
	// The search box's script (ui/asks_search.go).
	b.WriteString(ui.AsksSearchScriptHTML())
	// The confirm dialog, ALWAYS: a gated form can arrive with the list's live
	// refresh (a team's card, a reply box), not only with the drafts. Its
	// default sentence is the drafts'; a gated form carries its own.
	b.WriteString(s.draftStepUpHTML(r))
	// A step-up card's Confirm and Refuse behind a passkey, ALWAYS: a card can
	// arrive with the live refresh (stepup_web_confirm.go).
	b.WriteString(stepUpCardScript)
	title := "Asks"
	if searching {
		title = "Search asks"
	}
	// The Asks page is a page of cards in an auto-fill grid
	// (ui.AsksFeedGridClass): it fills the width, no column cap (navFull).
	s.writeNavDocument(w, r, code, title, ui.NavAttention, false, b.String(), navFull)
}

// attentionPageScript keeps the queue's list live (ui.AttentionLiveScript),
// drawn at the stream's mark.
func attentionPageScript(mark string) string {
	return ui.AttentionLiveScript("attention-items", attentionPath+"/items", EventAttentionChanged, mark)
}

func (s *Server) handleAttentionItems(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil && s.ext.Plugins == nil {
		http.NotFound(w, r)
		return
	}
	// ?part=done, and ?part=answered (its old name, still answered for a page
	// already open): the Done tab's feed.
	if p := r.URL.Query().Get("part"); p == asksTabDone || p == asksTabAnswered {
		s.handleAttentionDone(w, r)
		return
	}
	rd := s.asksPageRead(r.Context()) // the refresh's one hub read (asksRead)
	items, err := s.attentionItemsWith(r.Context(), rd.hosts, rd.waiting)
	if err != nil {
		s.logger.Printf("attention: items: %v", err)
	}
	s.withFocus(r.Context(), items)
	s.withAskBoxes(r.Context(), items, true)
	s.withSessionReplies(r.Context(), items, rd.hosts)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	now := s.now() // as renderAsksPage
	// The filtered page's live list (?type=, ?from=, renderAsksPage): the
	// same filter.
	if flt := s.requestAsksFilter(r, func() []mirror.HostView { return rd.hosts }); flt.on() {
		page, _, _, _ := s.asksPage(r.Context(), items, rd, now)
		x := s.readAskSources(r.Context(), nil, page)
		mine := flt.items(x, page)
		feed, _ := askFeedHTML(mine, "", 0, now)
		if len(mine) == 0 {
			feed = asksFilterEmptyHTML("") + ui.AsksDraftsMarkerHTML(0)
		}
		_, _ = w.Write([]byte(feed))
		return
	}
	_, _ = w.Write([]byte(s.askListHTML(r.Context(), items, rd, now)))
}

// handleAttentionDone is GET /asks/items?part=done[&before=…]: the Done
// tab's feed, its filter and page kept, for the page's live refresh
// (asksPageScript).
func (s *Server) handleAttentionDone(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	flt := s.requestAsksFilter(r, nil)
	p := s.readDone(r.Context(), parseDoneCursor(r.URL.Query().Get(asksBeforeParam)), flt, s.liveHosts(r.Context()))
	_, _ = w.Write([]byte(doneFeedHTML(p, flt, r.URL.Query(), s.now())))
}

func (s *Server) handleAttentionBadge(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil {
		http.NotFound(w, r)
		return
	}
	// THE ONE OPEN COUNT (asks_count.go): the page's "N open", the ☰ badge
	// and the Log's Open pill show the same number.
	n, err := s.asksPendingCount(r.Context())
	if err != nil {
		s.logger.Printf("attention: badge: %v", err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(ui.AttentionBadgeHTML(n)))
}

// waitingOnReader is items without the asks ctx's person only WATCHES — a
// team's ask read by a viewer of the team (teamWatcherOf, the rule that draws
// it unanswerable): what the Asks badge and the sidebar's counts count. Such
// an ask is still LISTED (with why it cannot be answered); it is not waiting
// on this reader, so it is not counted as waiting on them.
func waitingOnReader(ctx context.Context, items []attentionItem) []attentionItem {
	out := items[:0:0]
	for _, it := range items {
		if it.Kind == attentionKindAsk && teamWatcherOf(ctx, it.owner) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// attentionItemsHTML is the list's <li>s.
func attentionItemsHTML(items []attentionItem, now time.Time) string {
	return attentionItemsHTMLTo(items, now, "")
}

// attentionItemsHTMLTo is attentionItemsHTML whose ask forms send the browser
// back to returnTo once answered or dismissed ("" = the queue): THE item and
// answer partial, shared by /asks and the session pages
// (attention_asker.go). A form on a session page opts out of htmx's boost, so
// it is a plain POST whose redirect reloads that page.
func attentionItemsHTMLTo(items []attentionItem, now time.Time, returnTo string) string {
	if len(items) == 0 {
		return attentionEmptyHTML
	}
	var b strings.Builder
	for _, it := range items {
		b.WriteString(attentionItemHTML(it, now, returnTo))
	}
	return b.String()
}

// attentionItemHTML is ONE item's <li> (attentionItemsHTMLTo's).
//
// THE CARD (operator decision 2026-11-12, the Asks page's design pass): its
// head names the session — attentionHeadHTML: the name as the title, the age
// and the tmux target muted under it — and IS the link to the session when
// there is one to open, with a chevron (a real <a>, never a div with a click
// handler). An item with nothing to answer here (a waiting window, a held
// question answered in the session, a task) is ONE link as a
// whole (ui.AsksRowClass). An item with controls (an ask's answer form, a
// notice's Dismiss, an opencode window's relayed answers) is a card whose head
// is the link and whose controls sit under it, Dismiss a small icon button in
// the card's footer, never in the head. No "View in session" / "Open the session" words: the card is
// the way in. The one exception is a held question's muted "Answer in session"
// (attentionHeldCueHTML, an operator decision): it says WHERE the
// answer goes, not how to get there.
func attentionItemHTML(it attentionItem, now time.Time, returnTo string) string {
	if returnTo == "" {
		// The Asks page: the card feed's card (asks_feed.go).
		return askFeedCardHTML(it, now)
	}
	esc := html.EscapeString
	open := `<li id="` + esc(it.Key) + `" class="`
	attrs := `" data-attention-item data-kind="` + esc(it.Kind) + `">
`
	// Source (an agent's or window's name) and Focus (an LLM summary) are
	// titles, so they read as their plain text (textplain).
	focus := ""
	if f := textplain.Title(it.Focus); f != "" {
		focus = attentionFocusHTML(f, ui.FocusAgeOf(it.focusAt, now))
	}
	text, detail := esc(it.Text), esc(it.Detail)
	if it.openCode != nil {
		// An opencode ask quotes a command: drawn left to right and isolated
		// (<bdi>), so right-to-left text in it cannot reorder what the
		// person reads around it.
		text, detail = `<bdi dir="ltr">`+text+`</bdi>`, `<bdi dir="ltr">`+detail+`</bdi>`
	}
	detailHTML := ""
	if it.Detail != "" {
		detailHTML = `<span class="` + ui.AsksMutedTextClass + `" data-attention-detail>` + detail + `</span>`
	}

	// A ROW: the whole card is the link (it.Link: the rendered view, the
	// session's question card, the draft, the task). Its one line is what it
	// waits on — a waiting window's pending call ("Bash: npm test"), a held
	// question's first line — exactly the server's own text (it.Text: the
	// host's words, cleaned and capped by mirror.CleanPending), escaped.
	row := func(line string) string {
		return open + `min-w-0` + attrs + `<a href="` + esc(it.Link) + `" class="` + ui.AsksRowClass + `" data-attention-open>
<span class="` + ui.AsksHeadTextClass + ` gap-0.5">` + attentionHeadLines(it, now) + focus + line + detailHTML + `</span>` + ui.AsksChevron + `</a>
</li>
`
	}
	switch {
	case it.Kind == attentionKindSession && it.openCode == nil:
		return row(attentionWaitLineHTML(it))
	case it.Kind == attentionKindQuestion && it.openCode == nil:
		// A HELD QUESTION is answered in its session, never here: the row
		// says so in one muted line under the question (an operator
		// decision), inside the row link, so the card stays one link.
		return row(attentionWaitLineHTML(it) + attentionHeldCueHTML)
	case it.Kind == attentionKindTask:
		return row(`<span class="` + ui.AsksMutedTextClass + `" data-attention-text>` + text + `</span>`)
	}

	// A CARD: a head, the text, the controls.
	var b strings.Builder
	b.WriteString(open + ui.AsksCardClass + attrs)
	back, formAttrs := "", ""
	if returnTo != "" {
		back = `<input type="hidden" name="return" value="` + esc(returnTo) + `">`
		// A form on a session page opts out of htmx's boost, so it is a plain
		// POST whose redirect reloads that page.
		formAttrs = ` hx-boost="false"`
	}
	id := strconv.FormatInt(it.AskID, 10)
	dismissForm := "ask-" + id + "-dismiss"
	// 🔴 DISMISS IS ITS OWN FORM, posting to /cancel — the icon button only
	// SITS in the card's FOOTER (the answer form's last row, or a notice's own
	// row), joined to that form by the form= attribute. 🔴 NEVER IN THE HEAD:
	// beside the head link's chevron a thumb aimed at "open the session" could
	// cancel the ask, with no confirmation (Round 0 of #620). A
	// formaction on the answer form would also send the typed answer and run
	// through whatever binds the answer form's submit; this way the two posts
	// are exactly what they were.
	dismiss := ""
	switch it.Kind {
	case attentionKindAsk:
		dismiss = askDismissButton(dismissForm, "Dismiss without answering")
	case attentionKindNotice:
		dismiss = askDismissButton(dismissForm, "Dismiss")
	}
	href := ""
	switch it.Kind {
	case attentionKindAsk, attentionKindNotice:
		href = it.sessionLink
	default:
		href = it.Link
	}
	// THE ASK FRAME (ask_frame.go): who (the head), headline, why, refs, the
	// answer, then the escalation line, the officer's account and Details.
	b.WriteString(attentionHeadHTML(it, now, href) + "\n")
	if it.Kind == attentionKindAsk || it.Kind == attentionKindNotice {
		// THE SOURCE ROW (ask_source.go): where it came from — less "View in
		// session", which this card's head already is (href).
		b.WriteString(askSourceRowHTML(askSourceChips(it, "", askCardSourceAttrs), ""))
	}
	b.WriteString(focus)
	if it.hostJob != nil {
		// A scheduled job's notice: its card IN PLACE of its stored text
		// (headline, summary and raw stderr as one block), as the Asks feed
		// and the item's page draw it — the raw stderr only under its
		// folded Details.
		b.WriteString(hostJobCardHTML(it.hostJob))
	} else if it.slots != nil {
		// The chief's slots card: its rows, read now (chief_slots_card.go).
		b.WriteString(chiefSlotsCardHTML(it.slots))
	} else {
		b.WriteString(`<p class="` + ui.AsksTextClass + `" data-attention-text>` + text + `</p>
`)
	}
	if it.Detail != "" && !it.saysAll() {
		b.WriteString(`<p class="break-words text-sm text-fg2" data-attention-detail>` + detail + `</p>
`)
	}
	if h := askWhyNowHTML(it); h != "" {
		// a contract ask's "Why now:", as the feed's card and its page draw it
		b.WriteString(asksCardContextRow(h, ""))
	} else if w := askCardWhy(it); w != (ui.AskWhy{}) {
		b.WriteString(asksCardContextRow(ui.AskContextInline(w), ""))
	}
	b.WriteString(askRefsHTML(it.Key, it.refCards))
	b.WriteString(proposalBodyHTML(it.proposal))
	b.WriteString(it.showSession)
	b.WriteString(pageAskOpenHTML(it.pageOpen))
	switch {
	case it.Kind == attentionKindNotice:
		// 🔴 NO ANSWER BOX: a notice points at a session; it is looked at or
		// dismissed, never answered (attention.ErrNotice). Its tmux target is
		// in the head (the place it names, data-attention-source); Dismiss is
		// its footer, at the card's end.
		b.WriteString(`<div class="flex justify-end">` + dismiss + `</div>
<form id="` + dismissForm + `" method="POST" action="` + attentionPath + `/asks/` + id + `/cancel" hidden` + formAttrs + `>` + back + `</form>
`)
	case it.Kind == attentionKindAsk && it.watchOnly != "":
		// A VIEWER of the team that owns it (withAskBoxes): no option, no
		// answer box and no Dismiss — nothing the reader could tap that the
		// server would refuse. Why, in their place.
		b.WriteString(`<p class="` + ui.AsksMutedTextClass + `" data-attention-watch-only>` + esc(it.watchOnly) + `</p>
`)
	case it.Kind == attentionKindAsk:
		// THE answer form, the Asks card's own (askAnswerFormHTML): Dismiss
		// ends its answer row (a session block has no footer).
		gate := ""
		if it.stepUpWhy != "" {
			// A team card answered with a fresh sign-in (teamCardStepUpWhy): it
			// confirms in place, on the page's dialog (stepUpFormsHTML).
			gate = ` data-step-up-form data-step-up-why="` + esc(it.stepUpWhy) + `"`
		}
		b.WriteString(askAnswerFormHTML(it, id, askFormPlace{back: back, attrs: gate + formAttrs, dismiss: dismiss}))
		b.WriteString(`<form id="` + dismissForm + `" method="POST" action="` + attentionPath + `/asks/` + id + `/cancel" hidden` + formAttrs + `>` + back + `</form>
`)
	default:
		// An opencode window's ask: its relayed answers, or why it can't be
		// answered here.
		b.WriteString(openCodeAskHTML(it))
	}
	b.WriteString(askTailHTML(it))
	b.WriteString("</li>\n")
	return b.String()
}

// attentionHeadHTML is an item card's head: its lines (attentionHeadLines)
// and, with href, the head is the link to it, ended by a chevron.
//
// A head that names a window is followed by its ⓘ (attentionPlaceSheetHTML) —
// beside the link, never inside it — in one row.
func attentionHeadHTML(it attentionItem, now time.Time, href string) string {
	lines := `<span class="` + ui.AsksHeadTextClass + `">` + attentionHeadLines(it, now) + `</span>`
	head := `<div class="` + ui.AsksHeadClass + ` flex-1">` + lines + `</div>`
	if href != "" {
		head = `<a href="` + html.EscapeString(href) + `" class="` + ui.AsksHeadLinkClass + ` flex-1" data-attention-session>` + lines + ui.AsksChevron + `</a>`
	}
	if info := attentionPlaceSheetHTML(it, it.Key); info != "" {
		return `<div class="flex min-w-0 items-center gap-1">` + head + info + `</div>`
	}
	return head
}

// attentionHeadLines is a card head's two lines: the title (attentionTitle) and,
// muted under it, how long it has waited, where it runs in words ("on atlas":
// data-attention-source; the tmux target is the card's ⓘ) and whether its
// host is offline.
func attentionHeadLines(it attentionItem, now time.Time) string {
	esc := html.EscapeString
	title, src, srcIsTitle := attentionTitle(it)
	if src == title {
		// A name that IS its place (an agent named by its label): one line.
		srcIsTitle = true
	}
	attrs := ` data-attention-title`
	if it.Name != "" {
		attrs += ` data-attention-name`
	}
	if srcIsTitle {
		attrs += ` data-attention-source`
	}
	var sub []string
	if !it.Since.IsZero() {
		sub = append(sub, `<time datetime="`+it.Since.UTC().Format(time.RFC3339)+`">`+esc(attentionAge(now.Sub(it.Since)))+`</time>`)
	}
	if !srcIsTitle && src != "" {
		sub = append(sub, `<span class="`+ui.AsksTargetClass+`" data-attention-source>`+esc(src)+`</span>`)
	}
	if it.Offline {
		sub = append(sub, `<span data-attention-offline>host offline</span>`)
	}
	out := `<span class="` + ui.AsksTitleClass + `"` + attrs + `>` + esc(title) + `</span>`
	if len(sub) > 0 {
		out += `<span class="` + ui.AsksSubClass + `">` + strings.Join(sub, ` · `) + `</span>`
	}
	return out
}

// attentionTitle is what an item's head calls it, and the place it shows
// under that (src, "" for none): the session's HUMAN name when it has one,
// its place under it; else a mirrored window's own name — its codename (its
// label, or its tmux session: mirror.Place's Code) with tmux's window index
// dropped (mirror.PlainCode: "fern", never "fern:1") — with its place under
// it; else its Source itself (an agent, muster, a plugin), and srcIsTitle says
// the title IS the source.
//
// 🔴 A WINDOW'S PLACE IS WORDS, NOT ITS ADDRESS (operator rule:
// muster's top layer shows no ids). It is "on <host>" (mirror.PlaceWords), and
// " (host offline)" after it when its host has dropped and only the Source
// says so; the exact tmux target (it.target) is the card's ⓘ details'
// (attentionPlaceSheetHTML), never this line's.
//
// The title keeps the tmux session's part of a codename VERBATIM
// (textplain.TitleKeeping): a session named "_scratch_" is typed as
// "_scratch_", never as the "scratch" a markdown stripper reads.
func attentionTitle(it attentionItem) (title, src string, srcIsTitle bool) {
	if it.stepUp != nil {
		// A step-up card is muster's own question: never its internal asker
		// label ("step-up").
		return stepUpCardSource, "", true
	}
	if host := attentionPlaceHost(it); host != "" {
		src = mirror.PlaceWords(host)
		if !it.Offline && strings.HasSuffix(it.Source, whereHostOffline) {
			src += whereHostOffline
		}
	} else {
		src = textplain.TitleKeeping(it.Source, it.target)
	}
	switch {
	case it.Name != "":
		return it.Name, src, false
	case it.target != "" && it.at.Code != "":
		// The list's name for it (windowName: qualified, "fern · window 2"),
		// else its codename without tmux's window index.
		name := it.windowName
		if name == "" {
			name = mirror.PlainCode(it.at.Code)
		}
		addr := strings.TrimSuffix(strings.TrimPrefix(it.target, "tmux "), " @ "+it.at.Host)
		return textplain.TitleKeeping(name, mirror.PlainCode(addr)), src, false
	}
	return textplain.TitleKeeping(it.Source, it.target), "", true
}

// stepUpCardSource is what a step-up card's head calls who asks.
const stepUpCardSource = "muster"

// attentionPlaceHost is the computer the window an item names runs on: its
// Place's host (every producer sets at with target); "" for an item that
// names no window.
func attentionPlaceHost(it attentionItem) string {
	if it.target == "" {
		return ""
	}
	return it.at.Host
}

// attentionPlace is the place of the window an item names (its host, and the
// codename its ⓘ leads with: ui.SessionPlaceSheet), the zero value for an
// item that names none.
func attentionPlace(it attentionItem) mirror.Place {
	if it.target == "" {
		return mirror.Place{}
	}
	return it.at
}

// windowDisplayName is the plain name the session lists give the window at
// (mirror.Ordered's DisplayTitle, qualified over the whole list), found by
// its host and tmux address; "" when hosts does not list it.
func windowDisplayName(hosts []mirror.HostView, at mirror.Place) string {
	if at.Addr == "" {
		return ""
	}
	for _, e := range mirror.Ordered(hosts) {
		if e.Host == at.Host && e.Address() == at.Addr {
			return e.DisplayTitle()
		}
	}
	return ""
}

// attentionPlaceSheetHTML is an item's ⓘ: the exact tmux address of the window
// it names (ui.SessionPlaceSheet), "" for an item that names none. key makes
// its id unique in the page (an item's Key; the ask page passes its own).
func attentionPlaceSheetHTML(it attentionItem, key string) string {
	if it.target == "" {
		return ""
	}
	name, _, _ := attentionTitle(it)
	return ui.InfoSheetHTML(ui.SessionPlaceSheet(attentionPlaceSheetID(key), name, attentionPlace(it), it.target))
}

// attentionPlaceSheetID is the ⓘ sheet's element id for an item keyed key: an
// id token whatever the key holds.
func attentionPlaceSheetID(key string) string {
	var b strings.Builder
	b.WriteString("place-")
	for _, c := range key {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// attentionWaitLineHTML is a waiting row's one line: what it waits on, as the
// server already has it (it.Text — a pending call's summary, "Bash: npm test";
// a held question, cut to its first line; sessionWaitingText when the host
// named nothing). Escaped, never rendered as markup.
func attentionWaitLineHTML(it attentionItem) string {
	line := firstLine(strings.TrimSpace(it.Text))
	cls := ui.AsksWaitLineClass
	if it.Text == sessionWaitingText {
		cls = ui.AsksMutedTextClass
	}
	return `<span class="` + cls + `" data-attention-text>` + html.EscapeString(line) + `</span>`
}

// attentionHeldCueHTML is a held question's row cue: where it is answered.
const attentionHeldCueHTML = `<span class="` + ui.AsksMutedTextClass + `" data-attention-held-cue>Answer in session</span>`

// attentionEmptyHTML is the list's line when nothing is in it.
const attentionEmptyHTML = `<li class="text-sm text-fg2" data-testid="attention-empty">Nothing is waiting on you.</li>`

// attentionAge is a short age.
func attentionAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m ago"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h ago"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d ago"
}

// askIDParam is the {id} path value.
func askIDParam(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// answerAsk records the operator's answer given on the Attention view.
func (s *Server) answerAsk(ctx context.Context, id int64, answer string) (attention.Ask, error) {
	return s.answerAskFrom(ctx, id, answer, attention.AnswerSource{})
}

// answerAskFrom records the operator's answer — given on the Attention view
// (src zero) or through their mirrored session's attention_answer (src names
// it) — and settles it: its notification cleared, its waiters woken, and, for an
// agent's ask, its delivery into the agent's session started once the grace
// has passed (attention_delivery.go; the sweep delivers it if this process stops
// first). The ONE answer path both doors take.
func (s *Server) answerAskFrom(ctx context.Context, id int64, answer string, src attention.AnswerSource) (attention.Ask, error) {
	var a attention.Ask
	// A host officer machine's confirmation card (host_stepup.go): answered
	// only from the owner's paired phone or with a passkey ceremony made for
	// it (stepup_web_confirm.go), and on "Confirm" the owner-authority
	// call it holds runs once — after the hook has recorded the answer (its
	// claim on the open card), so nothing is recorded here; any other door
	// is refused and the card stays open.
	if handled, rec, err := s.hostDecisionForAnswer(ctx, id, answer); handled {
		if err != nil {
			if errors.Is(err, attention.ErrNotOpen) {
				// A card closed meanwhile: its state, for the refusal's words.
				a, _ = s.ext.Attention.Get(ctx, id)
			}
			return a, err
		}
		s.answerRecorded(ctx, rec)
		return rec, nil
	}
	// A phone decision card (phone_decisions.go): answered only by the
	// owner's signed phone action, and on its button its decision is made
	// once — after the answer is recorded (the claim on the open card).
	if handled, rec, err := s.phoneDecisionAnswer(ctx, id, answer, src); handled {
		return rec, err
	}
	// A dispatch card whose hold lapsed (hold_lapse.go): nothing is recorded;
	// the card is withdrawn, the chief told, and the owner reads why.
	if err := s.lapsedCardRefusal(ctx, id); err != nil {
		return a, err
	}
	// A chief's dispatch APPROVAL card (dispatch_approval.go): never answered
	// from the phone's notification action, which cannot show the brief —
	// refused before anything is recorded or done; the card stays open.
	if err := s.approvalSurfaceRefusal(ctx, id, answer); err != nil {
		return a, err
	}
	// An ask whose answer would be the owner's say-so (chief_say_so.go): a
	// stale browser sign-in confirms first, as an approval card's does.
	if err := s.saySoSurfaceRefusal(ctx, id); err != nil {
		return a, err
	}
	// An officer's hand-off card whose task changed since it was filed
	// (officer_card.go): its approval is refused on every door, the
	// card left open, because the brief it shows is no longer what would start.
	if err := s.handoffCardRefusal(ctx, id, answer); err != nil {
		return a, err
	}
	// Any other approval card whose task is not as it showed (start_as_shown.go):
	// refused, and a new card shows the task as it is now.
	if err := s.shownStartRefusal(ctx, id, answer, src); err != nil {
		return a, err
	}
	// The approving answer to a card that proposed a route
	// (ask_answer_authority.go): only from the card itself, by the owner —
	// refused before anything is recorded; the card stays open.
	if err := s.proposalAnswerRefusal(ctx, id, answer, src); err != nil {
		return a, err
	}
	// A Release option of a routed task's ask (answer_release.go): checked
	// before the answer is recorded, applied before anyone is woken by it.
	rel, err := s.releaseForAnswer(ctx, id, answer, src)
	if err != nil {
		return a, err
	}
	// A button of a task's card that stays (task_cards.go), tapped when what it
	// offered is gone: refused, and the card stays open.
	if err := s.taskCardChoiceRefusal(ctx, id, answer); err != nil {
		return a, err
	}
	// An auto-start's Stop ask (plugin_autostart.go): the agent is stopped
	// before the answer is recorded; a stop that failed leaves the ask open.
	if err := s.autostartStopForAnswer(ctx, id, answer); err != nil {
		return a, err
	}
	// An owner start card's Start agent (owner_start_card.go): the agent is
	// started before the answer is recorded; a start that did not happen
	// leaves the card open.
	if err := s.ownerStartForAnswer(ctx, id, answer, src); err != nil {
		return a, err
	}
	// A chief proposal's card (chief_proposal.go): the owner's tap DOES what
	// was proposed here, before the answer is recorded; an accept refused
	// before it did anything leaves the card open, with its sentence.
	note, err := s.proposalForAnswer(ctx, id, answer, src)
	if err != nil {
		return a, err
	}
	// A routing rule's card (routing_rules.go): the same tap, the same rules —
	// the owner's door, a tapped button, once — approving or declining it.
	if note == nil {
		if note, err = s.ruleForAnswer(ctx, id, answer, src); err != nil {
			return a, err
		}
	}
	// A page link's card (page_share.go): the owner's own door, one of its two
	// options, the link still pending — then the link goes live or is denied.
	teamCard := false
	if note == nil {
		if teamCard, err = s.pageShareForAnswer(ctx, id, answer, src); err != nil {
			return a, err
		}
	}
	// A page's capability request card (page_caps.go): the owner's own door,
	// one of its two options, the request still waiting — then it is granted
	// or declined.
	if note == nil && !teamCard {
		if _, err := s.pageCapsForAnswer(ctx, id, answer, src); err != nil {
			return a, err
		}
	}
	if teamCard {
		// A team member's answer to a team agent's page share card: its own
		// recording door (page_share.go recordTeamPageCardAnswer).
		a, err = s.recordTeamPageCardAnswer(ctx, id, answer)
	} else if src.ViaSession() && (declineOnly(ctx) || s.startCardDecline(ctx, id, answer)) {
		// Under declineOnly (the step-up gate's carve-out) ONLY this transition
		// may record: the store moves nothing but an open owner card's own option.
		// The refusal of a chief's "start this agent?" card: the one answer
		// attention_answer records on an owner card (startCardDecline says why).
		a, err = s.ext.Attention.DeclineCardFromSession(ctx, id, answer, src.Host, src.Session)
	} else if src.ViaSession() {
		a, err = s.ext.Attention.AnswerFromSession(ctx, id, answer, src.Host, src.Session)
	} else {
		a, err = s.ext.Attention.Answer(ctx, id, answer)
	}
	if err == nil && rel != nil {
		s.applyAnswerRelease(ctx, a, rel)
	}
	if err == nil && note != nil {
		// 🔴 A CHIEF PROPOSAL'S CARD IS NEVER DELIVERED BACK AS AN ANSWER: a
		// tap is not a request for a turn. Its delivery is closed (MarkWaited:
		// nothing is pushed into the chief's session, now or by the sweep),
		// and the chief is told in muster's own sentence instead. Should
		// MarkWaited fail, the sweep delivers the card's question and the
		// tapped label — muster's own words: the question never holds the
		// kickoff (successionCardQuestion).
		if _, werr := s.ext.Attention.MarkWaited(ctx, a.ID); werr != nil {
			s.logger.Printf("proposal: close the delivery of card %d: %v", a.ID, werr)
		}
		a.Delivery = attention.DeliveryWaited
		s.noteProposalToChief(ctx, *note)
	}
	if err == nil {
		// The route that card proposed, made once, now — before the answer's
		// delivery can start, which tells the chief what was done.
		s.routeApprovedProposal(ctx, &a)
		// Given on a fresh sign-in: the answer may count as the owner's
		// say-so (chief_say_so.go), noted before its delivery can start.
		s.noteFreshAnswer(ctx, a)
		s.answerRecorded(ctx, a)
	}
	return a, err
}

// answerRecorded settles answer a, just recorded: answerAskFrom's last step on
// every path that records one (a confirmation card's included).
func (s *Server) answerRecorded(ctx context.Context, a attention.Ask) {
	s.askSettled(a)
	if a.Delivery == attention.DeliveryQueued {
		s.startAnswerDelivery(a.Owner, a.ID, s.deliveryGrace()+500*time.Millisecond)
	}
	// A MIRRORED session's ask: its answer is queued for the session's window
	// too (session_wake.go), unless the session reads it in attention_wait
	// first.
	s.wakeAnswered(ctx, a)
	// An ask raised for a plugin message the chief did not act on
	// (unrouted.go): the answer settles that message.
	s.settleAnsweredMessage(ctx, a)
	// A chief nudge raises a notice, which has no answer (attention_notice.go):
	// nothing of a nudge's is relayed from here.
}

// cancelAsk withdraws an ask and settles it. Its record names who withdrew
// it (attention.Cancel: the actor ctx is marked with, else the owner's own
// door, else the system).
func (s *Server) cancelAsk(ctx context.Context, id int64) (attention.Ask, error) {
	a, err := s.ext.Attention.Cancel(ctx, id)
	if err == nil {
		s.askSettled(a)
	}
	return a, err
}

// attentionErrText is a store error as the owner reads it.
func attentionErrText(err error, cur attention.Ask) string {
	switch {
	case errors.Is(err, attention.ErrNotFound):
		return "No such question."
	case errors.Is(err, attention.ErrNotice):
		return "That is a notice, not a question: it has no answer. Open its session, or dismiss it."
	case errors.Is(err, attention.ErrNotOpen):
		return "That question is no longer open (it is " + string(cur.Status) + ")."
	case errors.Is(err, attention.ErrInvalid):
		return strings.TrimPrefix(err.Error(), attention.ErrInvalid.Error()+": ")
	}
	return "That could not be recorded."
}

func attentionErrCode(err error) int {
	switch {
	case errors.Is(err, attention.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, attention.ErrNotOpen), errors.Is(err, attention.ErrNotice):
		return http.StatusConflict
	case isStepUpRefusal(err): // before ErrInvalid, which it wraps
		return http.StatusForbidden
	case errors.Is(err, attention.ErrInvalid):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// answerFromForm is the answer an ask's form posted, and whether it was a
// TAP (a box ticked or a single-select button pressed) rather than typed text.
// THE one reading of the answer form's three fields, shared by the form's
// handler so the two cannot disagree:
//
//   - `option` — one value for a single-select ask (the button pressed), or
//     SEVERAL for a MULTI-SELECT ask (migration 0175, every box ticked). Each
//     is trimmed and blanks dropped. Several are joined with
//     attention.OptionSep ("a; b").
//   - `answer` — the free-text box, the fallback when no option was picked.
//   - `note` — the MULTI-SELECT ask's optional note: appended to the picked
//     labels as " — note: …" (attention.NotePrefix); alone (no pick, no free
//     text) it is the answer by itself.
//
// A lone free-text answer is unchanged from before multi-select existed.
func answerFromForm(r *http.Request) (answer string, tapped bool) {
	_ = r.ParseForm()
	var picks []string
	for _, o := range r.PostForm["option"] {
		if o = strings.TrimSpace(o); o != "" {
			picks = append(picks, o)
		}
	}
	if len(picks) > 0 {
		answer = strings.Join(picks, attention.OptionSep)
	} else {
		answer = r.PostFormValue("answer")
	}
	if note := strings.TrimSpace(r.PostFormValue("note")); note != "" {
		if strings.TrimSpace(answer) == "" {
			answer = note
		} else {
			answer += attention.NotePrefix + note
		}
	}
	return answer, len(picks) > 0
}

func (s *Server) handleAttentionAnswerForm(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := askIDParam(r)
	if !ok {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such question.")
		return
	}
	if pushAnswerRequest(r) {
		// A notification's button (push_answer.go): its own checks, then
		// the same answerAsk.
		s.handlePushAnswer(w, r, id)
		return
	}
	// 🔴 AN OPTION WINS OVER THE FREE TEXT: a tapped button — or, on a
	// MULTI-SELECT ask (migration 0175), every box ticked — is what was
	// chosen, and the free-text box is a fallback. answerFromForm is THE one
	// reading of those fields.
	answer, tapped := answerFromForm(r)
	ctx := r.Context()
	if tapped {
		// A button TAPPED, not text typed (a chief proposal accepts only
		// that: chief_proposal.go optionTapped).
		ctx = withOptionTap(ctx)
	}
	a, err := s.answerAsk(ctx, id, answer)
	if err != nil {
		if attentionErrCode(err) == http.StatusInternalServerError {
			s.logger.Printf("attention: answer %d: %v", id, err)
		}
		s.attentionFormFailed(w, r, err, a)
		return
	}
	if asksCardRequest(r) {
		// The Asks page's card (asks_feed.go): the card, settled, for its
		// script to put in its place (asks_done.go).
		s.writeSettledCard(w, r.Context(), a)
		return
	}
	http.Redirect(w, r, settledReturn(r, a), http.StatusSeeOther)
}

// settledReturn is where an answer or a dismissal posted as a plain form
// lands: the page it named (attentionReturnPage), or — the Asks page itself —
// the page with the ask drawn settled in its old spot (settledLink).
func settledReturn(r *http.Request, a attention.Ask) string {
	if v, ok := attentionReturnPage(r); ok {
		return v
	}
	return settledLink(a.ID)
}

func (s *Server) handleAttentionCancelForm(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := askIDParam(r)
	if !ok {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such question.")
		return
	}
	a, err := s.cancelAsk(attention.WithCancelActor(r.Context(), attention.CancelledByOwner), id)
	if err != nil {
		s.attentionFormFailed(w, r, err, a)
		return
	}
	// The owner's Dismiss: a mirrored session that asked is told no answer is
	// coming (session_wake.go).
	s.wakeDismissed(r.Context(), a)
	// A request drawn as its draft's card stood for every open request for
	// that draft: they are dismissed together (asks_drafts.go).
	s.dismissDraftRequestsWith(r.Context(), a)
	if asksCardRequest(r) {
		s.writeSettledCard(w, r.Context(), a)
		return
	}
	http.Redirect(w, r, settledReturn(r, a), http.StatusSeeOther)
}

// handleAttentionRedeliverForm is an unconfirmed delivery's Retry: back to
// queued (the caller's own ask only — row-level security), then delivered now.
func (s *Server) handleAttentionRedeliverForm(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := askIDParam(r)
	if !ok {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such question.")
		return
	}
	// A MIRRORED session's answer: its delivery is its wake's
	// (session_wake.go), retried through the same Retry delivery.
	if s.ext.SessionWakes != nil {
		if ws, err := s.ext.SessionWakes.ForAsks(r.Context(), []int64{id}); err == nil {
			if wk, ok := ws[id]; ok && wk.State == sessionwake.Unconfirmed {
				if s.wakeRetryStale(w, r, wk) {
					return
				}
				if _, err := s.retryWake(r.Context(), wk); err != nil && !errors.Is(err, sessionwake.ErrNotRetryable) {
					s.logger.Printf("attention: retry the session wake of %d: %v", id, err)
				}
				http.Redirect(w, r, attentionDonePath, http.StatusSeeOther)
				return
			}
		}
	}
	a, err := s.ext.Attention.RetryDelivery(r.Context(), id)
	switch {
	case err == nil:
	case errors.Is(err, attention.ErrNotRetryable):
		s.renderAsksPage(w, r, http.StatusConflict, "That answer's delivery has not failed, so there is nothing to retry.", asksTabDone, 0)
		return
	default:
		if attentionErrCode(err) == http.StatusInternalServerError {
			s.logger.Printf("attention: retry the delivery of %d: %v", id, err)
		}
		s.renderAsksPage(w, r, attentionErrCode(err), attentionErrText(err, a), asksTabDone, 0)
		return
	}
	s.attentionChanged(a.Owner, attentionAskKey(a.ID))
	s.startAnswerDelivery(a.Owner, a.ID, 0)
	// Back to the Done tab, where the Retry was (and its card's new state).
	http.Redirect(w, r, attentionDonePath, http.StatusSeeOther)
}

// answerDeliveryText is where an answer went, as the owner reads it, and
// whether it offers Retry. who is the asker as askSource names it — for a
// mirrored session the exact tmux target of the window running it now, or
// "not shown" — since a waiting, queued or failed delivery sends the owner to
// that session. proposal: a is a chief proposal's card, whose answer is
// recorded and never delivered once answerAskFrom closed its delivery
// (waited); one whose close failed says where it went, as any other.
func answerDeliveryText(a attention.Ask, who string, proposal bool) (string, bool) {
	if proposal && a.Delivery == attention.DeliveryWaited {
		return proposalAnsweredText, false
	}
	switch a.Delivery {
	case attention.DeliveryQueued:
		if a.DeliveryDetail != "" {
			// A reason that never clears on its own (the agent stopped, no
			// agent gateway) is the owner's to act on, so it is said, with
			// what to do; a transient one (busy, mid-turn, being replaced,
			// the runtime took nothing) is muster's to retry.
			if t := deliveryWaitStuckText(a.DeliveryDetail, who); t != "" {
				return t, false
			}
			return "Will reach " + who + " when it's back.", false
		}
		return "Queued for " + who + ": delivering it as a new message in its session.", false
	case attention.DeliveryDelivering:
		return "Delivering to " + who + " now.", false
	case attention.DeliveryDelivered:
		return "Delivered to " + who + " as a new message in its session.", false
	case attention.DeliveryWaited:
		return who + " read it while waiting for it.", false
	case attention.DeliveryUnconfirmed:
		return "Delivery failed: " + firstNonBlank(a.DeliveryDetail, "unknown") + ".", true
	case attention.DeliveryPull:
		if rt, _, named := mirror.AgentMCPCaller(a.Asker.MirrorSession); named {
			// With a wake the card has the wake's line instead (session_wake.go).
			return "Not sent to " + who + ": sending messages to " + rt.Kind + " from muster is not turned on for its computer. " +
				"It gets your answer when it next checks for it.", false
		}
		return "Waiting for " + who + " to read it: a mirrored session reads its answer itself (attention_wait); muster does not type into it.", false
	}
	if a.Asker.System {
		return "Recorded. muster raised this question itself, so there is nobody to deliver it to.", false
	}
	return "Not delivered.", false
}

// answerLabel names who gave an answer on the Done tab: the owner, or —
// for a session's question to the chief (chief_ask_tool.go) — the chief.
func answerLabel(a attention.Ask) string {
	if a.AnsweredBy == attention.ByChief {
		return "Your chief's answer: "
	}
	return "Your answer: "
}

// answeredViaHTML is an Answered item's provenance line: "" for an answer given
// on this view; for attention_answer, the mirrored session it came from.
func answeredViaHTML(a attention.Ask) string {
	if !a.AnsweredVia.ViaSession() {
		return ""
	}
	return `<p class="break-words text-xs text-fg2" data-attention-answered-via>Given via MCP from your mirrored session ` +
		html.EscapeString(a.AnsweredVia.String()) + `</p>
`
}

func nonNilItems(items []attentionItem) []attentionItem {
	if items == nil {
		return []attentionItem{}
	}
	return items
}

// --- answered in the session -------------------------------------------------

// askerAddressedCard is the operator writing to an asker DIRECTLY — a message
// pasted into a mirrored session's window (mirrorDeliver), queued for it
// (sendQueueAdd), or sent to a dispatched agent's chat (handleAgentSend,
// handleAgentWS): every ask that asker raised before the message that is still
// open leaves the queue as answered_in_session, the message (capped) its
// answer — its notification cleared, its waiters woken (askSettled), so the
// asker's attention_wait returns {status: "answered_in_session", answer}.
//
// 🔴 NEVER THE CHIEF'S (operator decision "Chief: never close", replacing PR
// #537 round 1's "the chief's asks are settled only from its own chat"). The
// owner talks to the chief all day, about everything, so a line typed to it is
// not an answer to whatever it asked: one such line closed every open chief
// ask at once — task-release gates among them — and they vanished from the
// queue unanswered. A chief's ask closes only when it is answered on its card
// or in the queue, dismissed, or expires. The one exception is the chief's own
// ask_owner card, whose option or Other answer is SENT as the owner's next
// chat message by the card itself: that message names the card (card, its
// ask id) and settles that card alone. Keyed on the asker
// being the chief (agentIsChief), never on the message's text; a chief that
// cannot be read is treated as the chief (nothing is closed).
//
// 🔴 ONLY THE OPERATOR'S OWN MESSAGES CALL THIS. A routed message (session
// routing's send-queue rows), the chief's hand-back turn, a machine-token
// message and anything an agent sends are not the operator answering, and
// none of those paths call it. A line typed to the chief from a session's
// view (handleViewChief) never did. ctx is the operator's principal
// (row-level security keeps it to their own asks).
//
// card is the ask_owner card the message answers when the card itself sent it
// (its ask id), 0 for a message the owner typed.
func (s *Server) askerAddressedCard(ctx context.Context, asker attention.Asker, message string, card int64) {
	s.askerAddressedBy(ctx, asker, message, 0, card)
}

// askerAddressedBy is askerAddressedCard, recording the send-queue row (queueID,
// 0 = none) the message is, so that row can say it answered a question; card
// is the ask_owner card the message answers (askerAddressedCard), 0 for none.
func (s *Server) askerAddressedBy(ctx context.Context, asker attention.Asker, message string, queueID, card int64) {
	if s.ext.Attention == nil || asker.Valid() != nil {
		return
	}
	bg := context.WithoutCancel(ctx)
	// A chief's asks (chiefAsker; failing closed on an unreadable list).
	if asker.AgentID > 0 && s.askerIsChief(bg, asker.AgentID) {
		// Chief: never close (above) — but for the ask_owner card the message
		// names, whichever of the chief's open cards it is.
		if card > 0 {
			s.chiefCardAnswered(bg, asker, card, message)
		}
		return
	}
	// 🔴 A TYPED LINE NEVER SETTLES A TEAM'S DISPATCH CARD (PR #682 round 1):
	// it is approved only on the card, by an operator with a fresh sign-in
	// (teamCardRefusal), and a line typed into the team's room — by a stale
	// or any other member — would close it as answered in the chat, leaving
	// nothing to approve. It stays open (teamDispatchCardKept).
	keep := func(a attention.Ask) bool { return s.teamDispatchCardKept(bg, a) }
	asks, err := s.ext.Attention.AnswerInSession(bg, asker, message, queueID, keep)
	if err != nil {
		s.logger.Printf("attention: answered in session by a message to %s: %v", askerName(asker), err)
		return
	}
	for _, a := range asks {
		s.logger.Printf("attention: ask %d answered in session (a message to %s)", a.ID, askerName(asker))
		s.askSettled(a)
	}
}

// chiefCardAnswered settles the chief's ask_owner card id with message, the
// answer that card itself sent — never a team's dispatch card (approved only on
// the card, teamDispatchCardKept), and nothing when it is not an open owner
// card of this chief's.
func (s *Server) chiefCardAnswered(ctx context.Context, asker attention.Asker, id int64, message string) {
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || !a.OwnerCard || a.Asker.AgentID != asker.AgentID || s.teamDispatchCardKept(ctx, a) {
		return
	}
	// 🔴 A CARD WHOSE ANSWER STARTS SOMETHING (a held start, a proposal, a
	// rule, a page share, a proposed route) is answered only through the
	// answer route, with its step-up: a chat line naming it settles nothing.
	if a.Proposes != nil || s.startsSomething(ctx, a) {
		return
	}
	a, err = s.ext.Attention.AnswerCardInSession(ctx, asker, id, message)
	if err != nil {
		if !errors.Is(err, attention.ErrNotOpen) {
			s.logger.Printf("attention: the chief's card %d answered in its chat: %v", id, err)
		}
		return
	}
	s.logger.Printf("attention: ask %d answered in session (its card's answer, to %s)", a.ID, askerName(asker))
	s.askSettled(a)
}

// mirrorAddressed is askerAddressedCard for a mirrored window's session, of any
// runtime — ONLY for a message sent to that session (mirror.PasteClaude: the
// rendered view's Send, a queued message). A Terminal send goes to the window's
// ACTIVE pane, which may be a shell beside the agent, so it answers nothing. queueID is
// the send-queue row the message is, 0 for a direct Send. Nothing for a window that
// names no session.
func (s *Server) mirrorAddressed(ctx context.Context, host string, e mirror.SessionView, target mirror.PasteTarget, message string, queueID int64) {
	if target != mirror.PasteClaude || e.SessionKey() == "" {
		return
	}
	s.askerAddressedBy(ctx, attention.Asker{MirrorHost: host, MirrorSession: e.SessionKey()}, message, queueID, 0)
}

// askerName names an asker in the log: its ids, never its label.
func askerName(a attention.Asker) string {
	if a.AgentID > 0 {
		return "agent " + strconv.FormatInt(a.AgentID, 10)
	}
	return "session " + a.MirrorSession + " @ " + a.MirrorHost
}
