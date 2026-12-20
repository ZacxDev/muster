package push

// The notification events a user can receive, each with a toggle on /account.
//
// 🔴 EVERY ONE IS ON BY DEFAULT (operator decision): push_preferences stores
// what a user MUTED, so a user who never opened the page gets everything. That
// is also why a per-owner rate cap and muster_push_delivery_total ship with
// it rather than later — "everything on" is the amplification risk.
const (
	EventReview    = "review"    // a task enters ready_for_review
	EventResolved  = "resolved"  // a task leaves review: clears its notification
	EventConnector = "connector" // an agent requests a connector
	EventAgent     = "agent"     // a task's agent is up and working
	EventCreated   = "created"   // a machine (producer) created tasks
	EventComment   = "comment"   // an external (machine) comment on a task
	EventPlugin    = "plugin"    // a plugin reply draft awaits its owner's approval, or the chief routed something to a session
	EventAttention = "attention" // something new in the attention queue: an agent's question, a session waiting
	// EventAgentOutcome: an agent started with a first turn finished, failed or
	// went quiet (internal/agentoutcome) — one push per change of its outcome.
	EventAgentOutcome = "agent_outcome"
	// EventPage: a viewer sent something through a shareable page's link
	// (internal/pages) — at most one push per page a minute.
	EventPage = "page"
	// EventPagePublished: an agent published a new page for its owner.
	EventPagePublished = "page_published"
	// EventPageShared: an agent made one of its owner's pages public without
	// asking (the owner's own opt-in). Its OWN toggle, apart from
	// page_published: muting "a page is ready" must never also hide the one
	// notice that a page went public.
	EventPageShared = "page_shared"
	// EventMorningReport: the morning report — once a day, only on a day
	// something happened (internal/morning) — counts only, tapping opens it.
	// Sent only where the server pushes the report at all
	// (MUSTER_MORNING_REPORT_PUSH=1); off by default.
	EventMorningReport = "morning_report"
	// EventPageUpdated: the owner's own script published a NEW VERSION of one
	// of their pages and asked for a notification (the publish API's notify).
	// An agent's page_update sends none (internal/api page_tools.go). Its OWN
	// toggle, apart from page_published: a script refreshing a page publishes
	// many versions, and muting them must never also hide a new page (the
	// page_shared precedent).
	EventPageUpdated = "page_updated"
	// EventAgentNotify: one of the owner's agents sent them a notification
	// of its own (the notify_owner tool, internal/api/notify_owner.go).
	EventAgentNotify = "agent_notify"
	// EventApp: one of the owner's `app` plugins asked muster to tell them
	// something from the fixed set whose text muster writes (POST
	// /plugin/v1/notify, internal/api/plugin_notify.go): v1's one kind is a
	// knock, someone waiting to join a meeting.
	EventApp = "app"
	// EventChiefReply: the owner's chief finished replying to a message they
	// sent it, or to their answer to its ask, while no open muster page was
	// showing that chat (internal/api/chief_reply_push.go) — the "jump back
	// in" notice for a long turn the owner walked away from.
	EventChiefReply = "chief_reply"
)

// Event is one toggle.
type Event struct {
	Name  string
	Label string
}

// Events is the closed vocabulary, in the order /account shows it.
var Events = []Event{
	{EventReview, "A task is ready for review"},
	{EventResolved, "Clear a task's notification when it leaves review"},
	{EventConnector, "An agent requests a connector"},
	{EventAgent, "A task's agent is up and working"},
	{EventCreated, "A machine created tasks"},
	{EventComment, "A machine commented on a task"},
	{EventPlugin, "A reply draft awaits your approval, or your chief routed something to a session"},
	{EventAttention, "An agent asks you something, or a session is waiting on you"},
	{EventAgentOutcome, "An agent you started finished, failed or went quiet"},
	{EventPage, "Someone sent a response through one of your pages' links"},
	{EventPagePublished, "An agent published a page for you"},
	{EventPageShared, "An agent shared one of your pages without asking (anyone with its link can open it)"},
	{EventMorningReport, "Your morning report: what happened while you were away (only if this muster is set to send it)"},
	{EventPageUpdated, "Your own script published a new version of one of your pages"},
	{EventAgentNotify, "An agent sent you a notification"},
	{EventApp, "An app needs you"},
	{EventChiefReply, "Your chief replied while you were away from its chat"},
}

// KnownEvent reports whether name is in Events.
func KnownEvent(name string) bool {
	for _, e := range Events {
		if e.Name == name {
			return true
		}
	}
	return false
}

// TypeResolved is the payload type the service worker reads as "close the
// notification with this tag and show nothing".
const TypeResolved = "resolved"

// applePushHost is Safari's web push service.
const applePushHost = "web.push.apple.com"
