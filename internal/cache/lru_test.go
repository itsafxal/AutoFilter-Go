package cache

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestCache_LRUEvictionAndPromotion(t *testing.T) {
	c := New[string, int](2, time.Minute)
	c.Set("a", 1)
	c.Set("b", 2)

	// Access "a" so "b" becomes the least-recently-used item.
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("expected 'a'=1, got %v, %v", v, ok)
	}

	// Inserting "c" must evict "b", keeping "a" and "c".
	c.Set("c", 3)

	if _, ok := c.Get("b"); ok {
		t.Errorf("expected 'b' to be evicted")
	}
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Errorf("expected 'a' to remain, got %v, %v", v, ok)
	}
	if v, ok := c.Get("c"); !ok || v != 3 {
		t.Errorf("expected 'c' to remain, got %v, %v", v, ok)
	}
}

func TestCache_TTLExpiration(t *testing.T) {
	c := New[string, string](10, 20*time.Millisecond)
	c.Set("k1", "v1")
	c.SetWithTTL("k2", "v2", time.Minute)

	time.Sleep(35 * time.Millisecond)

	if _, ok := c.Get("k1"); ok {
		t.Errorf("expected k1 to expire after default TTL")
	}
	if v, ok := c.Get("k2"); !ok || v != "v2" {
		t.Errorf("expected k2 to stay valid, got %q, %v", v, ok)
	}
}

func TestCache_DeleteFuncAndConcurrency(t *testing.T) {
	c := New[string, int](50, time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				key := fmt.Sprintf("w%d:%d", worker, j%20)
				c.Set(key, j)
				_, _ = c.Get(key)
			}
		}(i)
	}
	wg.Wait()

	if c.Len() > 50 {
		t.Fatalf("cache exceeded maxEntries: got %d", c.Len())
	}

	c.Clear()
	c.Set("u1:100", 1)
	c.Set("u1:200", 2)
	c.Set("u2:100", 3)

	removed := c.DeleteFunc(func(k string, _ int) bool {
		return len(k) >= 3 && k[:3] == "u1:"
	})
	if removed != 2 {
		t.Errorf("expected 2 entries removed, got %d", removed)
	}
	if _, ok := c.Get("u2:100"); !ok {
		t.Errorf("expected u2:100 to remain")
	}
}
