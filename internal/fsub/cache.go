package fsub

import (
	"context"
	"sync"
	"time"

	"github.com/itsafxal/AutoFilter-Go/internal/cache"
)

const maxMembershipCacheEntries = 20000

type fsubKey struct {
	userID    int64
	channelID int64
}

// MembershipCache provides a bounded, short-lived TTL+LRU cache for channel membership status.
// Prevents Telegram GetParticipant flood limits while reacting quickly to status changes and capping memory.
type MembershipCache struct {
	cache       *cache.Cache[fsubKey, bool]
	positiveTTL time.Duration
	negativeTTL time.Duration
}

// NewMembershipCache creates a new MembershipCache with defaults matching legacy bot (60s positive, 8s negative).
func NewMembershipCache(positiveTTL, negativeTTL time.Duration) *MembershipCache {
	if positiveTTL <= 0 {
		positiveTTL = 60 * time.Second
	}
	if negativeTTL <= 0 {
		negativeTTL = 8 * time.Second
	}
	return &MembershipCache{
		cache:       cache.New[fsubKey, bool](maxMembershipCacheEntries, positiveTTL),
		positiveTTL: positiveTTL,
		negativeTTL: negativeTTL,
	}
}

// Get checks if membership status is cached and not expired.
func (c *MembershipCache) Get(userID, channelID int64) (bool, bool) {
	if c == nil || c.cache == nil || userID == 0 || channelID == 0 {
		return false, false
	}
	return c.cache.Get(fsubKey{userID: userID, channelID: channelID})
}

// Set stores membership status with appropriate TTL.
func (c *MembershipCache) Set(userID, channelID int64, isMember bool) {
	if c == nil || c.cache == nil || userID == 0 || channelID == 0 {
		return
	}
	ttl := c.negativeTTL
	if isMember {
		ttl = c.positiveTTL
	}
	c.cache.SetWithTTL(fsubKey{userID: userID, channelID: channelID}, isMember, ttl)
}

// Invalidate clears cache entries for a user.
func (c *MembershipCache) Invalidate(userID int64, channelIDs ...int64) {
	if c == nil || c.cache == nil {
		return
	}

	if len(channelIDs) > 0 {
		for _, cid := range channelIDs {
			c.cache.Delete(fsubKey{userID: userID, channelID: cid})
		}
		return
	}

	c.cache.DeleteFunc(func(k fsubKey, _ bool) bool {
		return k.userID == userID
	})
}

// TaskTracker coordinates active background FSub check loops per user.
// Cancels existing tasks if a user re-triggers /start.
type TaskTracker struct {
	mu    sync.Mutex
	tasks map[int64]context.CancelFunc
}

// NewTaskTracker creates a new TaskTracker instance.
func NewTaskTracker() *TaskTracker {
	return &TaskTracker{
		tasks: make(map[int64]context.CancelFunc),
	}
}

// Acquire cancels any existing loop for this user and returns a new context and cancel func.
func (t *TaskTracker) Acquire(parent context.Context, userID int64) (context.Context, context.CancelFunc) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if cancel, exists := t.tasks[userID]; exists {
		cancel()
	}

	ctx, cancel := context.WithCancel(parent)
	t.tasks[userID] = cancel
	return ctx, cancel
}

// Release removes the user's task entry if it matches.
func (t *TaskTracker) Release(userID int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.tasks, userID)
}
