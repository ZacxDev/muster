package api

import (
	"container/list"
	"context"
	"sync"
	"time"
)

// keptCache keeps values made lately, by key, the least recently used dropped
// first past a count or a total size. The zero value is ready. It is for a
// value that never changes under its key.
type keptCache[V any] struct {
	mu    sync.Mutex
	items map[string]*list.Element // of keptItem[V]
	order list.List                // most recently used first
	bytes int
}

type keptItem[V any] struct {
	key  string
	v    V
	size int
}

func (c *keptCache[V]) get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		var none V
		return none, false
	}
	c.order.MoveToFront(e)
	return e.Value.(keptItem[V]).v, true
}

// put keeps v, size bytes, under key unless key has one, and drops the oldest
// until at most count values of maxBytes in all are kept.
func (c *keptCache[V]) put(key string, v V, size, count, maxBytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[key]; ok || size > maxBytes {
		return
	}
	if c.items == nil {
		c.items = map[string]*list.Element{}
	}
	c.items[key] = c.order.PushFront(keptItem[V]{key, v, size})
	c.bytes += size
	for len(c.items) > count || c.bytes > maxBytes {
		old := c.order.Remove(c.order.Back()).(keptItem[V])
		delete(c.items, old.key)
		c.bytes -= old.size
	}
}

// drop forgets key.
func (c *keptCache[V]) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		delete(c.items, key)
		c.bytes -= c.order.Remove(e).(keptItem[V]).size
	}
}

// drawTurns lets n pictures be drawn at once. The zero value is ready.
type drawTurns struct {
	once  sync.Once
	slots chan struct{}
}

// take waits at most wait for a turn; leave gives it back. false when none
// came in time, or ctx ended.
func (t *drawTurns) take(ctx context.Context, n int, wait time.Duration) (leave func(), ok bool) {
	t.once.Do(func() { t.slots = make(chan struct{}, n) })
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case t.slots <- struct{}{}:
		return func() { <-t.slots }, true
	case <-timer.C:
	case <-ctx.Done():
	}
	return nil, false
}
