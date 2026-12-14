package cache

import (
	"container/list"
	"sync"
	"time"
)

type entry[K comparable, V any] struct {
	key       K
	value     V
	expiresAt time.Time
}

// Cache is a bounded, thread-safe LRU+TTL in-memory cache.
// It uses O(1) lookup, update, and eviction so memory growth stays strictly capped.
type Cache[K comparable, V any] struct {
	mu         sync.Mutex
	maxEntries int
	defaultTTL time.Duration
	items      map[K]*list.Element
	order      *list.List
}

// New creates a bounded LRU cache.
// If maxEntries <= 0, capacity defaults to 1024. If defaultTTL <= 0, entries do not expire by TTL.
func New[K comparable, V any](maxEntries int, defaultTTL time.Duration) *Cache[K, V] {
	if maxEntries <= 0 {
		maxEntries = 1024
	}
	return &Cache[K, V]{
		maxEntries: maxEntries,
		defaultTTL: defaultTTL,
		items:      make(map[K]*list.Element, min(maxEntries, 64)),
		order:      list.New(),
	}
}

// Get retrieves an unexpired entry from the cache and promotes it to most-recently-used.
func (c *Cache[K, V]) Get(key K) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return zero, false
	}

	ent := elem.Value.(*entry[K, V])
	if !ent.expiresAt.IsZero() && time.Now().After(ent.expiresAt) {
		c.removeElement(elem)
		return zero, false
	}

	c.order.MoveToFront(elem)
	return ent.value, true
}

// Set inserts or updates an entry using the cache's default TTL.
func (c *Cache[K, V]) Set(key K, value V) {
	if c == nil {
		return
	}
	c.SetWithTTL(key, value, c.defaultTTL)
}

// SetWithTTL inserts or updates an entry with an explicit TTL (<= 0 disables TTL for this entry).
func (c *Cache[K, V]) SetWithTTL(key K, value V, ttl time.Duration) {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = now.Add(ttl)
	}

	if elem, ok := c.items[key]; ok {
		ent := elem.Value.(*entry[K, V])
		ent.value = value
		ent.expiresAt = expiresAt
		c.order.MoveToFront(elem)
		return
	}

	// Opportunistically trim expired tail items before adding new entries.
	c.evictExpiredTailLocked(now, 4)

	ent := &entry[K, V]{
		key:       key,
		value:     value,
		expiresAt: expiresAt,
	}
	elem := c.order.PushFront(ent)
	c.items[key] = elem

	for c.order.Len() > c.maxEntries {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.removeElement(back)
	}
}

// Delete removes a key from the cache if present.
func (c *Cache[K, V]) Delete(key K) {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.items[key]; ok {
		c.removeElement(elem)
	}
}

// DeleteFunc deletes all entries for which fn(key, value) returns true and returns the number removed.
func (c *Cache[K, V]) DeleteFunc(fn func(key K, value V) bool) int {
	if c == nil || fn == nil {
		return 0
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	removed := 0
	for elem := c.order.Back(); elem != nil; {
		prev := elem.Prev()
		ent := elem.Value.(*entry[K, V])
		if fn(ent.key, ent.value) {
			c.removeElement(elem)
			removed++
		}
		elem = prev
	}
	return removed
}

// Len returns the current number of stored items (including any not-yet-swept expired items).
func (c *Cache[K, V]) Len() int {
	if c == nil {
		return 0
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// PurgeExpired removes all expired items from the cache and returns the count removed.
func (c *Cache[K, V]) PurgeExpired() int {
	if c == nil {
		return 0
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	removed := 0
	for elem := c.order.Back(); elem != nil; {
		prev := elem.Prev()
		ent := elem.Value.(*entry[K, V])
		if !ent.expiresAt.IsZero() && now.After(ent.expiresAt) {
			c.removeElement(elem)
			removed++
		}
		elem = prev
	}
	return removed
}

// Clear empties all entries from the cache.
func (c *Cache[K, V]) Clear() {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = make(map[K]*list.Element)
	c.order.Init()
}

func (c *Cache[K, V]) removeElement(elem *list.Element) {
	if elem == nil {
		return
	}
	c.order.Remove(elem)
	if ent, ok := elem.Value.(*entry[K, V]); ok {
		delete(c.items, ent.key)
	}
}

func (c *Cache[K, V]) evictExpiredTailLocked(now time.Time, limit int) {
	checked := 0
	for elem := c.order.Back(); elem != nil && checked < limit; {
		prev := elem.Prev()
		ent := elem.Value.(*entry[K, V])
		if ent.expiresAt.IsZero() || !now.After(ent.expiresAt) {
			break
		}
		c.removeElement(elem)
		elem = prev
		checked++
	}
}
