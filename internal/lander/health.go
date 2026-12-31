package lander

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
)

// Spell is one stretch of not being able to read something.
type Spell struct {
	Since time.Time `json:"since"`
	Told  bool      `json:"told"`
}

// blindFor is how long something may be unreadable before the owner is told.
const blindFor = time.Hour

// watch reads all three, in every pass, whatever becomes of each, and accounts
// for what it finds. 🔴 IT COMES BEFORE EVERYTHING ELSE A PASS DOES and has no
// early return: one thing that cannot be read never hides another. The error it
// answers is main's, without which nothing else can go on.
func (p *pass) watch(ctx context.Context) error {
	appErr := p.GH.Access(ctx)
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
	}{{seesApp, appErr}, {seesMain, mainErr}, {seesRule, ruleErr}} {
		s, blind := now[x.name]
		if x.err == nil {
			if blind && s.Told {
				errs = append(errs, p.Store.AddEvent(ctx, p.l, Event{Kind: EventHealth, Key: fmt.Sprintf("%s:%s:%d:back", EventHealth, x.name, s.Since.Unix()), Tell: true, At: p.Now(), Count: 1,
					Text: "The Lander can read " + sees(x.name) + " again, after " + howLong(p.Now().Sub(s.Since)) + ". " + p.meanwhile(ruleErr)}))
			}
			delete(now, x.name)
			continue
		}
		p.logf("%v", x.err)
		if !blind {
			s = Spell{Since: p.Now()}
		}
		// Without its App it reads nothing: that is one piece of news, not three.
		if !s.Told && p.Now().Sub(s.Since) >= blindFor && (x.name == seesApp || appErr == nil) && (p.mode != ModeOff || p.st.EverOn()) {
			s.Told = true
			errs = append(errs, p.Store.AddEvent(ctx, p.l, Event{Kind: EventHealth, Key: fmt.Sprintf("%s:%s:%d", EventHealth, x.name, s.Since.Unix()), Tell: true, At: p.Now(), Count: 1,
				Detail: clean(x.err.Error(), 300),
				Text: "The Lander has not been able to read " + sees(x.name) + " for " + howLong(p.Now().Sub(s.Since)) + ". Until it can, it does not see who changes the main version. " +
					"Look on GitHub whether its App is still installed and the rule still on."}))
		}
		now[x.name] = s
	}
	if !maps.Equal(was, now) {
		errs = append(errs, p.Store.SetUnread(ctx, p.l, now))
	}
	return errors.Join(append(errs, mainErr)...)
}

// meanwhile is what changed while something could not be read, as this pass
// found it.
func (p *pass) meanwhile(ruleErr error) string {
	out := "Nothing reached the main version without the Lander meanwhile."
	switch {
	case p.main == "" || p.unsettled:
		out = "What happened to the main version meanwhile is not known yet."
	case p.around == 1:
		out = "One change reached the main version without the Lander meanwhile."
	case p.around > 1:
		out = fmt.Sprintf("%d changes reached the main version without the Lander meanwhile.", p.around)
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
	return map[string]string{seesApp: "the repository on GitHub", seesMain: "the main version on GitHub", seesRule: "the rule that protects the main version"}[name]
}

func howLong(d time.Duration) string {
	if h := int(d.Hours()); h >= 2 {
		return fmt.Sprintf("%d hours", h)
	}
	return "over an hour"
}

// Blind is what has not been readable for long, in plain words, "" for nothing.
func (s State) Blind(now time.Time) string {
	for _, name := range []string{seesApp, seesMain, seesRule} {
		if x, ok := s.Unread[name]; ok && now.Sub(x.Since) >= blindFor {
			return "The Lander has not been able to read " + sees(name) + " for " + howLong(now.Sub(x.Since)) + "."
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
