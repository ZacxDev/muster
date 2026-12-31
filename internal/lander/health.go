package lander

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

// WHETHER THE LANDER CAN SEE. It is the owner's only witness of what goes
// around it, so blindness is news like any other: taking its App away, or the
// answers it needs, must not be a way to change main unseen.

// The things it has to read.
const (
	seesApp  = "app"  // the repository at all, as its own App
	seesMain = "main" // the main version and its history
	seesRule = "rule" // the rule that protects it
	// seesWho is whose comments are the owner's (ErrNobody).
	seesWho = "who"
)

// Spell is trouble reading something: every minute of the last day in which it
// could not be read. 🔴 ONE GOOD ANSWER DOES NOT END IT, or an outage with short
// recoveries in it would never be told.
type Spell struct {
	Since  time.Time `json:"since"`         // its first bad answer
	Last   time.Time `json:"last"`          // the last pass that looked
	Bad    bool      `json:"bad"`           // what that pass saw
	Good   time.Time `json:"good,omitzero"` // readable without a break since
	Away   []Away    `json:"away"`          // how long it was not, by the hour
	Told   bool      `json:"told"`
	Around int       `json:"around"` // changes past the Lander found since
}

// Away is how many seconds of what is unreadable were counted in one hour.
type Away struct {
	Hour int64 `json:"hour"` // hours since 1970
	Secs int64 `json:"secs"`
}

const (
	// blindFor is how much of a day something may be unreadable before the owner
	// is told.
	blindFor = time.Hour
	// steadyFor is how long it must be readable without a break to be well again
	// once they were.
	steadyFor = time.Hour
)

// see takes up one more look. From a bad answer to the next look counts as
// unreadable: nothing is known of that time.
func (s *Spell) see(now time.Time, bad bool) {
	hour := now.Unix() / 3600
	if s.Since.IsZero() {
		s.Since = now
	} else if d := int64(now.Sub(s.Last) / time.Second); s.Bad && d > 0 {
		if n := len(s.Away); n > 0 && s.Away[n-1].Hour == hour {
			s.Away[n-1].Secs += d
		} else {
			s.Away = append(slices.Clone(s.Away), Away{Hour: hour, Secs: d})
		}
	}
	s.Away = slices.DeleteFunc(slices.Clone(s.Away), func(a Away) bool { return a.Hour <= hour-24 })
	switch {
	case bad:
		s.Good = time.Time{}
	case s.Bad || s.Good.IsZero():
		s.Good = now
	}
	s.Last, s.Bad = now, bad
}

// away is how much of the last day it could not be read.
func (s Spell) away() time.Duration {
	var n int64
	for _, a := range s.Away {
		n += a.Secs
	}
	return time.Duration(n) * time.Second
}

// lasted says how long in plain words: in one piece, or in the last day.
func (s Spell) lasted(now time.Time) string {
	if s.Bad && s.Good.IsZero() && s.away() >= min(now.Sub(s.Since), 23*time.Hour)-time.Minute {
		return "for " + howLong(now.Sub(s.Since))
	}
	return "for " + howLong(s.away()) + " of the last day, on and off"
}

// watch reads all three, in every pass, whatever becomes of each, and accounts
// for what it finds. 🔴 IT COMES BEFORE EVERYTHING ELSE A PASS DOES and has no
// early return: one thing that cannot be read never hides another. The error it
// answers is main's, without which nothing else can go on.
func (p *pass) watch(ctx context.Context) error {
	whose, appErr := p.GH.Access(ctx)
	var whoErr error
	if appErr == nil && whose.Organization && len(p.Cfg.OwnerLogins) == 0 {
		p.nobody, whoErr = true, ErrNobody
	}
	main, mainErr := p.GH.BranchSHA(ctx, p.Cfg.Base)
	if mainErr != nil {
		mainErr = fmt.Errorf("read %s: %w", p.Cfg.Base, mainErr)
	} else {
		p.main = main
		mainErr = p.settleMain(ctx)
	}
	ruleErr := p.watchRule(ctx)

	was := p.st.Unread
	now := maps.Clone(was)
	if now == nil {
		now = map[string]Spell{}
	}
	var errs []error
	for _, x := range []struct {
		name string
		err  error
	}{{seesApp, appErr}, {seesMain, mainErr}, {seesRule, ruleErr}, {seesWho, whoErr}} {
		s, known := now[x.name]
		if x.err != nil {
			p.logf("%v", x.err)
		} else if !known {
			continue
		}
		// Without its App it reads nothing: that is one piece of news, not three.
		if x.name != seesApp && appErr != nil {
			continue
		}
		s.see(p.Now(), x.err != nil)
		s.Around += p.around
		switch {
		case x.err == nil && s.Told && p.Now().Sub(s.Good) >= steadyFor:
			errs = append(errs, p.Store.AddEvent(ctx, p.l, Event{Kind: EventHealth, Key: fmt.Sprintf("%s:%s:%d:back", EventHealth, x.name, s.Since.Unix()), Tell: true, At: p.Now(), Count: 1,
				Text: "The Lander can read " + sees(x.name) + " again, after " + howLong(s.Good.Sub(s.Since)) + ". " + p.meanwhile(s.Around, ruleErr)}))
			delete(now, x.name)
			continue
		case x.err == nil && !s.Told && s.away() == 0:
			delete(now, x.name)
			continue
		case !s.Told && s.away() >= blindFor && (p.mode != ModeOff || p.st.EverOn()):
			s.Told = true
			detail := ""
			if x.err != nil {
				detail = clean(x.err.Error(), 300)
			}
			errs = append(errs, p.Store.AddEvent(ctx, p.l, Event{Kind: EventHealth, Key: fmt.Sprintf("%s:%s:%d", EventHealth, x.name, s.Since.Unix()), Tell: true, At: p.Now(), Count: 1,
				Detail: detail, Text: "The Lander has not been able to read " + sees(x.name) + " " + s.lasted(p.Now()) + ". " + needs(x.name)}))
		}
		now[x.name] = s
	}
	if len(was)+len(now) > 0 {
		errs = append(errs, p.Store.SetUnread(ctx, p.l, now))
	}
	return errors.Join(append(errs, mainErr)...)
}

// needs is what the owner can do about something that cannot be read.
func needs(name string) string {
	if name == seesWho {
		return "Nothing lands until its settings name the GitHub accounts that are yours (owner_logins)."
	}
	return "While it cannot, it does not see who changes the main version. Look on GitHub whether its App is still installed and the rule still on."
}

// meanwhile is what changed while something could not be read, around changes
// past the Lander among it.
func (p *pass) meanwhile(around int, ruleErr error) string {
	out := "Nothing reached the main version without the Lander meanwhile."
	switch {
	case p.main == "" || p.unsettled:
		out = "What happened to the main version meanwhile is not known yet."
	case around == 1:
		out = "One change reached the main version without the Lander meanwhile."
	case around > 1:
		out = fmt.Sprintf("%d changes reached the main version without the Lander meanwhile.", around)
	}
	switch {
	case ruleErr != nil:
		return out + " The rule that protects it still cannot be read."
	case p.st.RuleWhy != "":
		return out + " " + p.st.RuleWhy
	}
	return out + " The rule that protects it is as you confirmed it."
}

func sees(name string) string {
	return map[string]string{seesApp: "the repository on GitHub", seesMain: "the main version on GitHub", seesRule: "the rule that protects the main version", seesWho: "whose comments are yours"}[name]
}

func howLong(d time.Duration) string {
	if h := int(d.Hours()); h >= 2 {
		return fmt.Sprintf("%d hours", h)
	}
	return "over an hour"
}

// Blind is what has not been readable for long, in plain words, "" for nothing.
func (s State) Blind(now time.Time) string {
	for _, name := range []string{seesApp, seesMain, seesRule, seesWho} {
		if x, ok := s.Unread[name]; ok && x.away() >= blindFor {
			return "The Lander has not been able to read " + sees(name) + " " + x.lasted(now) + "."
		}
	}
	return ""
}

// waitsLong is how long a change may wait for the same thing before its asker
// and its owner hear of it.
const waitsLong = 24 * time.Hour

// What an asker is told of a change that waits.
const (
	WaitHeld  = "held"
	WaitsLong = "waits"
)

// nag tells of waiting that nobody would hear of otherwise: the asker at once
// when their change is held, and the asker and the owner once when it has
// waited a day for the same thing, whatever that is.
func (p *pass) nag(ctx context.Context) error {
	if p.Tell == nil || p.mode == ModeOff {
		return nil
	}
	cs, err := p.Store.Changes(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range cs {
		what := ""
		switch {
		case c.State != Waiting:
		case p.Now().Sub(c.WaitSince) >= waitsLong && c.WaitTold != WaitsLong:
			what = WaitsLong
			if err := p.Store.AddEvent(ctx, p.l, Event{Kind: EventWait, Key: fmt.Sprintf("%s:%d:%d", EventWait, c.ID, c.WaitSince.Unix()), Tell: true, At: p.Now(), Count: 1,
				Text: "“" + clean(c.Title, 120) + "” has waited a day for the same thing. " + c.WaitingOn}); err != nil {
				errs = append(errs, err)
				continue
			}
		case c.Held && c.WaitTold == "":
			what = WaitHeld
		}
		if what == "" {
			continue
		}
		if err := p.Tell.TellWait(ctx, c, what); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, p.Store.SetWaitTold(ctx, p.l, c.ID, what))
	}
	return errors.Join(errs...)
}
