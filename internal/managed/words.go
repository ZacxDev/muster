package managed

import (
	"strconv"
	"time"
)

// Line is where m stands, in one line for its owner: hold and until are
// Judge's; note is why its last check did not run, though one was due (a Note
// constant, "" for none).
func (m Session) Line(hold Hold, until, now time.Time, note string) string {
	switch hold {
	case HoldPaused:
		return "Paused: " + m.pausedWhy()
	case HoldSending:
		return "Sending your prompt"
	case HoldNoStart:
		return "Your prompt was sent. Waiting for the session to start on it"
	case HoldOffline:
		return "Waiting: its computer is offline, or can't say what the session is doing"
	case HoldNoTyping:
		return "Nothing is sent: muster can't type into this session"
	case HoldNeedsYou:
		return "Waiting for you: the session needs an answer"
	case HoldWorking:
		return "Working now. The next check comes after it stops"
	case HoldLimit:
		if until.IsZero() {
			return "Waiting: a usage limit. It carries on when the limit is over"
		}
		return "Waiting: a usage limit until " + m.clock(until, now)
	case HoldChiefOff:
		return "Nothing is sent: your chief is off, or can't make these checks"
	case HoldDaily:
		return "That's all " + strconv.Itoa(m.Daily) + " for today. The next one is tomorrow"
	case HoldWait:
		return "Waiting for results until " + m.clock(until, now)
	case HoldRetry:
		return "The last check didn't work. Trying again at " + m.clock(until, now)
	case HoldTime:
		return "Next check in " + forWords(until.Sub(now))
	}
	if note != "" {
		return note
	}
	return "Checking soon"
}

// Why a check that was due did not run, as the owner reads it.
const (
	NoteBusy      = "Ready for a check. Your chief is busy right now"
	NoteOwnerLast = "Waiting: you wrote to it last, and it hasn't answered"
)

// clock is t in the owner's zone: "18:00" today, "Tue 18:00" on another day.
func (m Session) clock(t, now time.Time) string {
	loc, err := time.LoadLocation(m.Zone)
	if err != nil {
		loc = time.UTC
	}
	t, now = t.In(loc), now.In(loc)
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04")
	}
	return t.Format("Mon 15:04")
}

// forWords is d rounded up to the minute: "45 min", "1 h 20 m", "2 h".
func forWords(d time.Duration) string {
	n := int((d + time.Minute - 1) / time.Minute)
	switch h, m := n/60, n%60; {
	case n <= 1:
		return "1 min"
	case h == 0:
		return strconv.Itoa(m) + " min"
	case m == 0:
		return strconv.Itoa(h) + " h"
	default:
		return strconv.Itoa(h) + " h " + strconv.Itoa(m) + " m"
	}
}

func (m Session) pausedWhy() string {
	switch m.PauseReason {
	case PauseOwner:
		return "you paused it"
	case PauseNoProgress:
		return "no progress in " + strconv.Itoa(MaxNoProgress) + " rounds"
	case PauseStopped:
		if m.PauseLine != "" {
			return m.PauseLine
		}
		return "the session needs you"
	case PauseFailing:
		return strconv.Itoa(MaxFailed) + " tries in a row didn't work"
	case PauseError:
		return "the session stopped on an error"
	case PauseWaited:
		return "it has waited 3 days for the same results"
	case PauseChanged:
		return "its window holds another conversation now"
	case PauseGone:
		return "the session was closed"
	case PauseSignedOut:
		return "you signed out everywhere after turning it on"
	case PauseCancelled:
		return "you cancelled a prompt it was about to get"
	}
	return "it stopped"
}

// PauseNotice is what the owner is told when it pauses by itself, "" for a
// pause of their own. The line at its end is the chief's words, never the
// session's.
func (m Session) PauseNotice() string {
	const stopped = "Your chief stopped keeping this session going: "
	text := ""
	switch m.PauseReason {
	case PauseNoProgress:
		text = stopped + "the last " + strconv.Itoa(MaxNoProgress) +
			" prompts brought nothing new. What should it try next? Change its prompt, or write to it, then press Resume."
	case PauseStopped:
		text = stopped + "it needs you. Look at its last message, then press Resume."
	case PauseFailing:
		text = stopped + strconv.Itoa(MaxFailed) + " tries in a row to check it or write to it didn't work. Look at it, then press Resume."
	case PauseError:
		text = stopped + "its last turn ended in an error. Look at it, then press Resume."
	case PauseWaited:
		text = stopped + "it has waited 3 days for the same results. Look at it, then press Resume."
	case PauseChanged:
		text = stopped + "its window holds another conversation now, and nothing was sent to it. Turn it on again there if you want."
	case PauseGone:
		text = stopped + "it was closed. Open it again and press Resume, or turn it off."
	case PauseSignedOut:
		text = stopped + "you signed out everywhere after turning it on. Press Resume to carry on."
	default:
		return ""
	}
	if m.PauseLine != "" {
		text += "\nWhere it stands: " + m.PauseLine
	}
	return text
}

// HoldNotice is what the owner is told, once, about a question or a usage limit
// that holds it: nothing for them to press here. until is when a limit ends,
// zero when nobody says.
func (m Session) HoldNotice(limit bool, until, now time.Time) string {
	switch {
	case !limit:
		return "Your chief is sending this session nothing for now: it asked you something. Answer it there, and it carries on by itself."
	case until.IsZero():
		return "Your chief is sending this session nothing for now: a usage limit, and nothing says when it ends. It carries on by itself once the limit is over."
	}
	return "Your chief is sending this session nothing until " + m.clock(until, now) + ": a usage limit. It carries on by itself then."
}

// Words is what a round came to, for its owner's history.
func (r Round) Words() string {
	switch r.Outcome {
	case OutQueued:
		return "Sending"
	case OutSent:
		return "Prompt sent"
	case OutNotSent:
		return "Could not send"
	case OutSuperseded:
		return "Not sent: it moved on first"
	case OutCancelled:
		return "You cancelled it"
	case OutWaited:
		return "Waited"
	case OutStopped:
		return "Stopped"
	}
	return "The check didn't work"
}
