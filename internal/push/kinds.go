package push

import (
	"strconv"
	"unicode/utf8"
)

// THE NOTIFICATION KIND TABLE (docs/push.md "Notification kinds").
//
// 🔴 ONE TABLE, ONE PLACE. Every notification muster shows in a browser is of
// exactly one Kind, and Kinds is the only place that says what a Kind looks
// like (its type badge) and which buttons it may carry. The payload builder
// (internal/api goNotify, through WebPresentation), the docs table
// (KindsMarkdown, pinned against docs/push.md) and the tests all read it.
//
// TestEveryKindAndEventHasAnEntry holds it COMPLETE against the real
// enumerations: every event in Events has a default Kind here (EventKinds), and
// every Kind constant declared in this package's source has an entry in Kinds.
// A new event or a new Kind with no entry fails it.
//
// 🔴 A BUTTON NEVER ACTS ON SOMETHING THAT NEEDS CONFIRMING. Only ActionsAskOptions
// can draw a button that does anything but open, and only for an ask the
// caller has judged answerable in place (internal/api askAnswersInline, the
// same rule the chief chat's ask cards use) — a step-up confirmation, a content
// set, a proposal, a dispatch approval is KindConfirm, whose policy is
// ActionsOpen whatever ask it carries.

// Kind is what a notification is about, as its badge shows it.
type Kind string

// The kinds. Each MUST have an entry in Kinds (the completeness test reads
// these declarations from the source).
const (
	// KindTask: a task is ready for review, was created or commented on, or
	// its agent came up.
	KindTask Kind = "task"
	// KindAsk: an agent or a session asks its owner a question.
	KindAsk Kind = "ask"
	// KindConfirm: something waits for its owner's confirmation or approval —
	// a step-up confirmation card, a content set, a chief's proposal, an
	// officer's dispatch approval card. Never an acting button.
	KindConfirm Kind = "confirm"
	// KindSession: a mirrored session waits at a prompt or is stalled, or the
	// chief noticed one may be waiting. A stall the classifier judged is not
	// pushed unless the chief said notify (internal/api session_push.go,
	// stallMarkOnly): it is marked in the agent list instead.
	KindSession Kind = "session"
	// KindAttention: anything else in the attention queue (the event's
	// default, for a push that names no finer kind).
	KindAttention Kind = "attention"
	// KindAgent: an agent finished, failed, went quiet or sent its own
	// notification.
	KindAgent Kind = "agent"
	// KindChief: the chief replied while its owner was away from the chat.
	KindChief Kind = "chief"
	// KindConnector: an agent asks for a connector.
	KindConnector Kind = "connector"
	// KindPlugin: plugin traffic that needs the owner — a draft awaiting
	// approval (a reply, an officer's post or reply), an outreach batch, a
	// pairing request. (A chief's route to a session is no longer pushed:
	// internal/api session_routes.go.)
	KindPlugin Kind = "plugin"
	// KindPage: a page was published, updated, shared or answered.
	KindPage Kind = "page"
	// KindReport: the morning report.
	KindReport Kind = "report"
	// KindApp: an app plugin needs its owner (a knock).
	KindApp Kind = "app"
	// KindOfficer: an officer's own notice (its cap hold, a held restart).
	KindOfficer Kind = "officer"
	// KindWithdraw: a withdrawal (`resolved`). It shows nothing.
	KindWithdraw Kind = "resolved"
)

// ActionPolicy is which buttons a Kind's notification may carry.
type ActionPolicy int

const (
	// ActionsNone: no notification is shown at all (a withdrawal).
	ActionsNone ActionPolicy = iota
	// ActionsOpen: one Open button. The body tap opens too.
	ActionsOpen
	// ActionsAskOptions: an ask answerable in place with at most
	// MaxWebAnswerButtons options gets one button per option, which answers
	// it; any other gets Open.
	ActionsAskOptions
)

// String is the policy as the docs table says it.
func (a ActionPolicy) String() string {
	switch a {
	case ActionsNone:
		return "none (shows nothing)"
	case ActionsOpen:
		return "Open"
	case ActionsAskOptions:
		return "its options (at most 2), when answerable in place; else Open"
	}
	return "?"
}

// KindSpec is one Kind's entry.
type KindSpec struct {
	Kind Kind
	// About is what the kind covers, as the docs table says it.
	About string
	// Badge is the notification's small monochrome badge (Android draws it
	// from its alpha only), a path on muster; "" for a kind that shows
	// nothing.
	Badge   string
	Actions ActionPolicy
}

// badgePath is kind k's badge file as served (web/static/badges/,
// rendered from web/badge-src/<kind>.svg by `make icons`).
func badgePath(k Kind) string { return "/static/badges/" + string(k) + "-96.png" }

// Kinds is THE table, in the order docs/push.md lists it.
var Kinds = []KindSpec{
	{KindAsk, "an agent's or a session's question", badgePath(KindAsk), ActionsAskOptions},
	{KindConfirm, "a step-up confirmation, a content set, a proposal, a dispatch approval", badgePath(KindConfirm), ActionsOpen},
	{KindSession, "a session waiting at a prompt, stalled, or noticed by the chief", badgePath(KindSession), ActionsOpen},
	{KindAttention, "anything else in the attention queue", badgePath(KindAttention), ActionsOpen},
	{KindTask, "a task ready for review, created, commented on, or its agent up", badgePath(KindTask), ActionsOpen},
	{KindAgent, "an agent finished, failed, went quiet, or notified you", badgePath(KindAgent), ActionsOpen},
	{KindChief, "your chief replied while you were away", badgePath(KindChief), ActionsOpen},
	{KindConnector, "an agent asks for a connector", badgePath(KindConnector), ActionsOpen},
	{KindPlugin, "a plugin draft, outreach batch or pairing request needs you", badgePath(KindPlugin), ActionsOpen},
	{KindPage, "a page published, updated, shared or answered", badgePath(KindPage), ActionsOpen},
	{KindReport, "the morning report", badgePath(KindReport), ActionsOpen},
	{KindApp, "an app needs you (a knock)", badgePath(KindApp), ActionsOpen},
	{KindOfficer, "an officer's own notice (a cap hold, a held restart)", badgePath(KindOfficer), ActionsOpen},
	{KindWithdraw, "a withdrawal: closes a notification, shows nothing", "", ActionsNone},
}

// EventKinds is each event's (each toggle's: Events) default Kind: what a push
// under it is when it names no finer one (RouterNotification's kind, set by
// the attention sends).
var EventKinds = map[string]Kind{
	EventReview:        KindTask,
	EventResolved:      KindWithdraw,
	EventConnector:     KindConnector,
	EventAgent:         KindTask,
	EventCreated:       KindTask,
	EventComment:       KindTask,
	EventPlugin:        KindPlugin,
	EventAttention:     KindAttention,
	EventAgentOutcome:  KindAgent,
	EventPage:          KindPage,
	EventPagePublished: KindPage,
	EventPageShared:    KindPage,
	EventMorningReport: KindReport,
	EventPageUpdated:   KindPage,
	EventAgentNotify:   KindAgent,
	EventApp:           KindApp,
	EventChiefReply:    KindChief,
}

// SpecOf is kind k's entry; ok false for a kind with none.
func SpecOf(k Kind) (KindSpec, bool) {
	for _, s := range Kinds {
		if s.Kind == k {
			return s, true
		}
	}
	return KindSpec{}, false
}

// KindFor is the kind a push under event is shown as: explicit when it names
// one the table has, else the event's default, else KindAttention (a safe
// Open-only kind — never a button that acts).
func KindFor(event string, explicit Kind) Kind {
	if explicit != "" {
		if _, ok := SpecOf(explicit); ok {
			return explicit
		}
	}
	if k, ok := EventKinds[event]; ok {
		return k
	}
	return KindAttention
}

// The browser notification's action ids (web/static/sw.js reads them).
const (
	// WebActionOpen opens the notification's item, as a body tap does.
	WebActionOpen = "open"
	// WebActionAnswerPrefix + the option's index answers the ask with that
	// option.
	WebActionAnswerPrefix = "answer-"
)

// MaxWebAnswerButtons is the most options an ask may have and still be
// answered from its notification: Chrome on Android draws two buttons
// reliably. An ask with more is shown with Open alone (all-or-nothing: a
// shade that offers two of three choices hides the third).
const MaxWebAnswerButtons = 2

// WebAction is one browser notification button (the Notifications API's
// `actions`, plus what the service worker needs to act on it). Ask and Answer
// are set on an answer button only: it POSTs Answer as the ask's option to
// the ask's own answer route.
type WebAction struct {
	Action string `json:"action"`
	Title  string `json:"title"`
	Ask    int64  `json:"ask,omitempty"`
	Answer string `json:"answer,omitempty"`
}

// InlineAsk is an ask the caller judged answerable in place by its owner
// (internal/api askAnswersInline): its id and its options as the owner sees
// them.
type InlineAsk struct {
	ID      int64
	Options []string
}

// WebPresentation is a push of kind k's badge and buttons. ask is non-nil
// only when the push carries an ask answerable in place by its recipient;
// only a KindSpec whose policy is ActionsAskOptions reads it. An ask with no
// option, more than MaxWebAnswerButtons, or one longer than MaxNativeChip
// runes (a button must answer with its exact, whole text) gets Open.
func WebPresentation(k Kind, ask *InlineAsk) (badge string, actions []WebAction) {
	spec, ok := SpecOf(k)
	if !ok {
		spec, _ = SpecOf(KindAttention)
	}
	switch spec.Actions {
	case ActionsNone:
		return "", nil
	case ActionsAskOptions:
		if a := answerButtons(ask); a != nil {
			return spec.Badge, a
		}
	}
	return spec.Badge, openOnly()
}

func openOnly() []WebAction { return []WebAction{{Action: WebActionOpen, Title: "Open"}} }

// answerButtons is ask's option buttons, nil when it cannot have them.
func answerButtons(ask *InlineAsk) []WebAction {
	if ask == nil || ask.ID <= 0 || len(ask.Options) == 0 || len(ask.Options) > MaxWebAnswerButtons {
		return nil
	}
	out := make([]WebAction, 0, len(ask.Options))
	for i, o := range ask.Options {
		if o == "" || utf8.RuneCountInString(o) > MaxNativeChip {
			return nil
		}
		out = append(out, WebAction{Action: WebActionAnswerPrefix + strconv.Itoa(i), Title: o, Ask: ask.ID, Answer: o})
	}
	return out
}

// KindsMarkdown is the docs table (docs/push.md, between its kind-table
// markers), made from Kinds: TestTheDocsKindTableIsTheGoTable pins the two.
func KindsMarkdown() string {
	s := "| kind | covers | badge | buttons |\n|---|---|---|---|\n"
	for _, k := range Kinds {
		badge := "—"
		if k.Badge != "" {
			badge = "`" + k.Badge + "`"
		}
		s += "| `" + string(k.Kind) + "` | " + k.About + " | " + badge + " | " + k.Actions.String() + " |\n"
	}
	s += "\n| event (toggle) | default kind |\n|---|---|\n"
	for _, e := range Events {
		s += "| `" + e.Name + "` | `" + string(EventKinds[e.Name]) + "` |\n"
	}
	return s
}
