package previewchat

import (
	"sync"
	"time"
)

// Rate limits (per minute, in this process).
//
// 🟢 PER PROCESS, ON PURPOSE: with N replicas of muster a viewer gets up to N
// times these rates. They smooth bursts; they are not the spend bound. What
// bounds spend holds across processes, in the database: the per-preview daily
// cap and its viewer shares (ledger.go, under an advisory lock), one turn per
// chat at a time (PGStore.LockChat), the key's own limit at OpenRouter, and
// the hourly bound on minting keys (key.go MaxMintsPerHour).
const (
	// TurnsPerPreviewPerMinute bounds every viewer of one preview together.
	TurnsPerPreviewPerMinute = 30
	// TurnsPerViewerPerMinute bounds one viewer key of one preview: the
	// owner, or one session share (every anonymous holder of that share's
	// link is one viewer: they are indistinguishable to muster).
	TurnsPerViewerPerMinute = 12
	// MintsPerPreviewPerMinute bounds the chat tokens minted for one preview.
	MintsPerPreviewPerMinute = 30
)

// Limiter is a sliding one-minute window per key.
type Limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

// NewLimiter builds an empty Limiter.
func NewLimiter() *Limiter { return &Limiter{hits: map[string][]time.Time{}} }

// Allow records a hit for key at now and reports whether it is within limit
// a minute. A refused hit is not recorded.
func (l *Limiter) Allow(key string, limit int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := now.Add(-time.Minute)
	hs := l.hits[key]
	i := 0
	for i < len(hs) && !hs[i].After(cut) {
		i++
	}
	hs = hs[i:]
	if len(hs) >= limit {
		l.hits[key] = hs
		return false
	}
	l.hits[key] = append(hs, now)
	if len(l.hits) > 50000 {
		for k, v := range l.hits {
			if len(v) == 0 || !v[len(v)-1].After(cut) {
				delete(l.hits, k)
			}
		}
	}
	return true
}
