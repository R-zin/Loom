// Package lru provides a small concurrency-safe cache bounded by total cost.
package lru

import (
	"container/list"
	"sync"
)

// Cache evicts the least recently used entries once their combined cost
// exceeds the limit.
type Cache[K comparable, V any] struct {
	mu    sync.Mutex
	limit int64
	used  int64
	order *list.List // front is most recent
	items map[K]*list.Element
}

type entry[K comparable, V any] struct {
	key  K
	val  V
	cost int64
}

// New returns a cache holding entries worth up to limit.
func New[K comparable, V any](limit int64) *Cache[K, V] {
	return &Cache[K, V]{limit: limit, order: list.New(), items: map[K]*list.Element{}}
}

// Get returns the value stored under k and marks it as recently used.
func (c *Cache[K, V]) Get(k K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[k]
	if !ok {
		var zero V
		return zero, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*entry[K, V]).val, true
}

// Add stores v, replacing any previous value. An entry that costs more than the
// whole cache is not stored.
func (c *Cache[K, V]) Add(k K, v V, cost int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(k)
	if cost > c.limit {
		return
	}
	c.items[k] = c.order.PushFront(&entry[K, V]{k, v, cost})
	c.used += cost
	for c.used > c.limit {
		c.remove(c.order.Back().Value.(*entry[K, V]).key)
	}
}

// Remove drops k if present.
func (c *Cache[K, V]) Remove(k K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(k)
}

func (c *Cache[K, V]) remove(k K) {
	if el, ok := c.items[k]; ok {
		c.used -= el.Value.(*entry[K, V]).cost
		c.order.Remove(el)
		delete(c.items, k)
	}
}

// Len returns the number of entries.
func (c *Cache[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}
