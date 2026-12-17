package fsfs

import (
	"container/list"
	"sync"
)

// Charge immutable entries by estimated retained bytes, including fixed
// overhead so even tiny revisions have a bounded entry count.
type readCache[K comparable, V any] struct {
	mu           sync.Mutex
	order        list.List
	entries      map[K]*list.Element
	used, budget int
}

type cacheEntry[K comparable, V any] struct {
	key   K
	value V
	cost  int
}

func (c *readCache[K, V]) get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil {
		c.order.MoveToFront(e)
		return e.Value.(cacheEntry[K, V]).value, true
	}
	var zero V
	return zero, false
}

func (c *readCache[K, V]) put(key K, value V, cost int) {
	if cost <= 0 || cost > c.budget {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[K]*list.Element)
	}
	if e := c.entries[key]; e != nil {
		c.used -= e.Value.(cacheEntry[K, V]).cost
		c.order.Remove(e)
	}
	c.entries[key] = c.order.PushFront(cacheEntry[K, V]{key, value, cost})
	c.used += cost
	for c.used > c.budget {
		e := c.order.Back()
		old := c.order.Remove(e).(cacheEntry[K, V])
		delete(c.entries, old.key)
		c.used -= old.cost
	}
}
