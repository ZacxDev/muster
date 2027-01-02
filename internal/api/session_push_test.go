package api

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestEpisodeVerdict pins the push rule (session_push.go) case by case, with
// literal expectations.
func TestEpisodeVerdict(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	live := func(outcome string) chiefnudge.Decision {
		return chiefnudge.Decision{Mode: chiefnudge.ModeLive, Outcome: outcome, DecidedAt: now.Add(-time.Minute)}
	}
	shadow := chiefnudge.Decision{Mode: chiefnudge.ModeShadow, Outcome: chiefnudge.OutcomeLeft, DecidedAt: now.Add(-time.Minute)}
	for _, c := range []struct {
		name string
		f    episodeFacts
		want string
	}{
		{"waiting pushes at once", episodeFacts{Waiting: true, ChiefJudges: true}, verdictPush},
		{"owner spoke last is quiet", episodeFacts{OwnerLast: true}, sessionstate.QuietOwnerLast},
		{"no chief pushes", episodeFacts{}, verdictPush},
		{"undecided holds", episodeFacts{ChiefJudges: true, OpenFor: time.Minute}, verdictHold},
		{"undecided past the bound pushes", episodeFacts{ChiefJudges: true, OpenFor: episodeChiefWait + time.Second}, verdictPush},
		{"a shadow leave on a stop that asked nothing pushes", episodeFacts{ChiefJudges: true, Decided: true, D: shadow}, verdictPush},
		{"sent is quiet", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeSent)}, sessionstate.QuietNudged},
		{"queued holds", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeQueued), Now: now}, verdictHold},
		{"queued past the hold pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeQueued), Now: now.Add(episodeNudgeHold)}, verdictPush},
		{"failed pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeFailed)}, verdictPush},
		{"capped pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.Suppressed(chiefnudge.GuardHourlyCap))}, verdictPush},
		{"moved on pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.Suppressed(chiefnudge.GuardMovedOn))}, verdictPush},
		{"notify pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.Suppressed(chiefnudge.GuardEpisode))}, verdictPush},
		// Step 3a: a notify, and every failure, pushes — never a leave.
		{"a 3a notify pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live("notified")}, verdictPush},
		{"a shadow notify pushes", episodeFacts{ChiefJudges: true, Decided: true,
			D: chiefnudge.Decision{Mode: chiefnudge.ModeShadow, Outcome: "notified"}}, verdictPush},
		{"a dropped nudge pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.Suppressed(chiefnudge.GuardSuperseded))}, verdictPush},
		{"a failed call pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.Suppressed(chiefnudge.GuardChiefError))}, verdictPush},
		{"an unreadable answer pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.Suppressed(chiefnudge.GuardInvalid))}, verdictPush},
		{"lanes full past the bound pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.Suppressed(chiefnudge.GuardLanesFull))}, verdictPush},
		{"chief not ready past the bound pushes", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.Suppressed(chiefnudge.GuardChiefNotReady))}, verdictPush},
		{"a shadow would_send pushes", episodeFacts{ChiefJudges: true, Decided: true,
			D: chiefnudge.Decision{Mode: chiefnudge.ModeShadow, Outcome: chiefnudge.OutcomeWouldSend}}, verdictPush},
		{"leave, asked nothing, is quiet", episodeFacts{ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeLeft)}, sessionstate.QuietLeft},
		{"leave on a stop that asked pushes", episodeFacts{Asked: true, ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeLeft)}, verdictPush},
		// A STALL THE CLASSIFIER JUDGED (asked nothing) IS NOT PUSHED
		// (operator decision): what would push is verdictStalled; its quiet
		// reasons and holds are unchanged.
		{"a judged stall with no chief is not pushed", episodeFacts{Stalled: true}, verdictStalled},
		{"a judged stall in shadow mode is not pushed", episodeFacts{Stalled: true, ChiefJudges: true, Decided: true, D: shadow}, verdictStalled},
		{"a judged stall past the chief's wait is not pushed", episodeFacts{Stalled: true, ChiefJudges: true, OpenFor: episodeChiefWait + time.Second}, verdictStalled},
		{"a judged stall whose nudge failed is not pushed", episodeFacts{Stalled: true, ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeFailed)}, verdictStalled},
		{"a judged stall undecided still holds", episodeFacts{Stalled: true, ChiefJudges: true, OpenFor: time.Minute}, verdictHold},
		{"a judged stall nudged is still quiet", episodeFacts{Stalled: true, ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeSent)}, sessionstate.QuietNudged},
		{"a judged stall left is still quiet", episodeFacts{Stalled: true, ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeLeft)}, sessionstate.QuietLeft},
		// ...but a chief's notify on it pushes, whichever mode the decision
		// was recorded in, wherever the chief judges the owner live
		// (ChiefJudges: a decision is read at all only then; operator
		// decision), and a stall no classifier judged — none configured, a
		// failed call, not classified yet: Asked — pushes as before (a
		// failure never quiets a stop).
		{"a judged stall the chief notified is pushed", episodeFacts{Stalled: true, ChiefJudges: true, Decided: true, D: live(chiefnudge.OutcomeNotified)}, verdictPush},
		{"a judged stall notified in shadow mode is pushed", episodeFacts{Stalled: true, ChiefJudges: true, Decided: true,
			D: chiefnudge.Decision{Mode: chiefnudge.ModeShadow, Outcome: chiefnudge.OutcomeNotified}}, verdictPush},
		{"an unclassified stall with no chief is pushed", episodeFacts{Stalled: true, Asked: true}, verdictPush},
		{"an unclassified stall past the chief's wait is pushed", episodeFacts{Stalled: true, Asked: true, ChiefJudges: true, OpenFor: episodeChiefWait + time.Second}, verdictPush},
		{"an unclassified stall in shadow mode is pushed", episodeFacts{Stalled: true, Asked: true, ChiefJudges: true, Decided: true, D: shadow}, verdictPush},
		{"a waiting stop is pushed whatever its stall flag", episodeFacts{Stalled: true, Waiting: true}, verdictPush},
	} {
		if got := episodeVerdict(c.f); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestEpisodeBody pins the push body: state and idle time, nothing else.
func TestEpisodeBody(t *testing.T) {
	for _, c := range []struct {
		state string
		idle  time.Duration
		want  string
	}{
		{sessionstate.StateNeedsYou, 0, "Needs you · just now"},
		{sessionstate.StateStalled, 12*time.Minute + 30*time.Second, "Stalled · idle " + attentionAge(12*time.Minute+30*time.Second)},
	} {
		if got := episodeBody(c.state, c.idle); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.state, c.idle, got, c.want)
		}
	}
}

// TestEpisodeCover pins the hook's half of the shared rule case by case: only a
// plain waiting window on a host the state pass reads (online AND reporting
// status) whose window the stall facts list is covered — never an older
// host's Hermes window, whose runtime muster no longer knows.
func TestEpisodeCover(t *testing.T) {
	claude := mirror.Window{Session: "main", ID: "@1", Index: 1, Claude: true, ClaudeSession: "0b6e9c7c-9d0d-4a8e-9c62-3f1b2a4d5e6f", Status: mirror.StatusWaiting}
	hermes := mirror.Window{Session: "main", ID: "@1", Index: 1, Runtime: "hermes", AgentSession: "hermes-synthetic-1", Status: mirror.StatusWaiting}
	item := attentionItem{Kind: attentionKindSession, card: attentionCard{ref: ui.MirrorRef{Host: "ws", Session: "main", Window: "@1"}}}
	host := func(w mirror.Window, online, report bool) []mirror.HostView {
		return []mirror.HostView{{Host: "ws", Online: online, StatusReport: report, Windows: []mirror.Window{w}}}
	}
	for _, c := range []struct {
		name string
		hs   []mirror.HostView
		want bool
	}{
		{"a keyed window on a healthy host", host(claude, true, true), true},
		{"an older host's Hermes window naming its conversation", host(hermes, true, true), false},
		{"an offline host", host(claude, false, true), false},
		{"an online host that reports no status", host(claude, true, false), false},
	} {
		if _, _, _, ok := episodeCover(c.hs, item); ok != c.want {
			t.Errorf("%s: covered %v, want %v", c.name, ok, c.want)
		}
	}
}

// TestEpisodeMarkedStalled pins which stored episode the agent list marks
// Stalled: a judged stall (stalled, not waiting, not asked) not yet pushed —
// never one the push rule would push (asked), nor one already pushed.
func TestEpisodeMarkedStalled(t *testing.T) {
	pushed := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		ep   sessionstate.Episode
		want bool
	}{
		{"a judged stall", sessionstate.Episode{State: sessionstate.StateStalled}, true},
		{"an unclassified or failed stall (asked)", sessionstate.Episode{State: sessionstate.StateStalled, Asked: true}, false},
		{"a judged stall already pushed", sessionstate.Episode{State: sessionstate.StateStalled, PushedAt: pushed}, false},
		{"a stall seen waiting", sessionstate.Episode{State: sessionstate.StateStalled, Waiting: true}, false},
		{"needs you", sessionstate.Episode{State: sessionstate.StateNeedsYou}, false},
	} {
		if got := episodeMarkedStalled(c.ep); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestTheMarkReadsAskedAsThePushRuleDoes (regression; audit round 1 🟢-1):
// the stored "asked" is the classified streak's. A stop whose current streak
// was not classified yet counts as asked for the push rule (sessionstate.Asked,
// classified false), so it is not marked — even when the previous streak's
// stored answer is "asks nothing". RED before episodeAsked: marked.
func TestTheMarkReadsAskedAsThePushRuleDoes(t *testing.T) {
	for _, c := range []struct {
		name string
		ep   sessionstate.Episode
		want bool
	}{
		{"a judged stall on its classified streak", sessionstate.Episode{State: sessionstate.StateStalled, StreakKey: "since:2", ClassifiedStreak: "since:2"}, true},
		{"a new streak not classified yet, the old one judged nothing", sessionstate.Episode{State: sessionstate.StateStalled, StreakKey: "since:2", ClassifiedStreak: "since:1"}, false},
		{"a streak never classified", sessionstate.Episode{State: sessionstate.StateStalled, StreakKey: "since:2"}, false},
	} {
		if got := episodeMarkedStalled(c.ep); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestAStallAfterAnEarlierPushIsMarked (regression; audit round 1 🟢-3): a
// push marks out only the state it was sent for. A stop pushed while it
// asked (needs you), whose state then became a judged stall (StateSince
// after the push), is marked; a push at or after the stall began, or one a
// stop back from 'gone' carries for the state it opened in, still unmarks it.
// RED before pushedForState: any push unmarked it.
func TestAStallAfterAnEarlierPushIsMarked(t *testing.T) {
	opened := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return opened.Add(time.Duration(m) * time.Minute) }
	stall := func(pushed, since time.Time) sessionstate.Episode {
		return sessionstate.Episode{State: sessionstate.StateStalled, OpenedAt: opened, StateSince: since, PushedAt: pushed}
	}
	for _, c := range []struct {
		name string
		ep   sessionstate.Episode
		want bool
	}{
		{"pushed when it asked, stalled since", stall(at(2), at(7)), true},
		{"pushed for this stall", stall(at(9), at(7)), false},
		{"pushed the instant the stall began", stall(at(7), at(7)), false},
		{"back from gone carrying the stall's push", stall(at(-5), opened), false},
		{"back from gone carrying an ask's push, stalled since", stall(at(-5), at(3)), true},
	} {
		if got := episodeMarkedStalled(c.ep); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
