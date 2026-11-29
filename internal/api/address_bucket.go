package api

import (
	"container/list"
	"sync"
	"time"
)

// boundedBucket is a token bucket per key — burst tokens, refilled at burst
// per period — with a HARD size cap and least-recently-touched eviction, every
// operation O(1) under its own mutex (boundedWindow's shape).
//
// 🔴 A BUCKET, NOT A FIXED WINDOW, where the limit must stay under someone
// else's token bucket: a fixed window of N admits 2N across a window boundary,
// which is how a limit set below GoTrue's would still empty GoTrue's. A bucket
// admits at most burst + rate·t in any interval t.
//
// ⚠ EVICTION FORGETS A KEY, which comes back full. Reaching the cap takes
// signinLimiterCap other keys, i.e. that many client addresses: the attack it
// would help is a distributed one, which a per-address limit does not bound
// anyway.
type boundedBucket struct {
	mu    sync.Mutex
	cap   int // 0 = signinLimiterCap
	items map[string]*list.Element
	order *list.List // front = most recently touched
}

type bucketEntry struct {
	key    string
	tokens float64
	at     time.Time
}

// take spends one token of key's bucket at now if it has one.
func (b *boundedBucket) take(key string, now time.Time, burst int, period time.Duration) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.items == nil {
		b.items, b.order = map[string]*list.Element{}, list.New()
	}
	var en *bucketEntry
	if e, ok := b.items[key]; ok {
		b.order.MoveToFront(e)
		en = e.Value.(*bucketEntry)
		if el := now.Sub(en.at); el > 0 {
			en.tokens += float64(burst) * float64(el) / float64(period)
			if en.tokens > float64(burst) {
				en.tokens = float64(burst)
			}
		}
		en.at = now
	} else {
		en = &bucketEntry{key: key, tokens: float64(burst), at: now}
		b.items[key] = b.order.PushFront(en)
		for len(b.items) > capOr(b.cap) {
			oldest := b.order.Back()
			b.order.Remove(oldest)
			delete(b.items, oldest.Value.(*bucketEntry).key)
		}
	}
	if en.tokens < 1 {
		return false
	}
	en.tokens--
	return true
}
