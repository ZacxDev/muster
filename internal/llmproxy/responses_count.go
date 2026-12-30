package llmproxy

import (
	"errors"
	"sync"
	"time"
)

// Asking OpenAI to count a request (countInput) sends the whole of it and is in no budget,
// so how often one agent may ask is bounded here. A request that is not counted is not
// refused: it holds a token for every byte.
const (
	// countsAtOnce and countsPerMinute are one agent's.
	countsAtOnce    = 4
	countsPerMinute = 60
	// After countFailures in a row the agent's requests are not counted for countPause, so
	// that a count that never comes does not delay each of them. Then one is tried: if it
	// fails too, the pause starts again.
	countFailures = 3
	countPause    = 5 * time.Minute
)

var (
	errCountsAtOnce    = errors.New("too many are being counted for this agent now")
	errCountsPerMinute = errors.New("too many were counted for this agent this minute")
	errCountsPaused    = errors.New("counting failed several times in a row and is paused for this agent")
)

// countGate is every agent's counts, by id. The zero value is ready.
type countGate struct {
	mu     sync.Mutex
	agents map[int64]*agentCounts
}

type agentCounts struct {
	running, inMinute, failed int
	minute, pausedUntil       time.Time
}

// enter takes a place for one count of agent, or says why there is none. done gives it back.
func (g *countGate) enter(agent int64, now time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	a := g.agents[agent]
	if a == nil {
		if g.agents == nil {
			g.agents = map[int64]*agentCounts{}
		}
		a = &agentCounts{}
		g.agents[agent] = a
	}
	if now.Sub(a.minute) >= time.Minute {
		a.minute, a.inMinute = now, 0
	}
	switch {
	case now.Before(a.pausedUntil):
		return errCountsPaused
	case a.running >= countsAtOnce, a.failed >= countFailures && a.running > 0:
		return errCountsAtOnce
	case a.inMinute >= countsPerMinute:
		return errCountsPerMinute
	}
	a.running++
	a.inMinute++
	return nil
}

// countEnd is how a count ended. A caller that went away says nothing about OpenAI.
type countEnd int

const (
	countLeft countEnd = iota
	countGiven
	countFailed
)

func (g *countGate) done(agent int64, now time.Time, end countEnd) {
	g.mu.Lock()
	defer g.mu.Unlock()
	a := g.agents[agent]
	a.running--
	switch end {
	case countGiven:
		a.failed = 0
	case countFailed:
		if a.failed++; a.failed >= countFailures {
			a.pausedUntil = now.Add(countPause)
		}
	}
}
