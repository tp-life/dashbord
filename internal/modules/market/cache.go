package market

import (
	"sync"
	"time"
)

// ttlCache memoises fetches by key. Concurrent callers of one key share a single fetch, and a
// failed refresh falls back to the last good value (reported as stale).
type ttlCache struct {
	mu  sync.Mutex
	m   map[string]*cacheEntry
	now func() time.Time
}

type cacheEntry struct {
	val     any
	tag     string
	at      time.Time
	waiting chan struct{} // non-nil while a fetch is in flight
	err     error
}

func newCache() *ttlCache { return &ttlCache{m: map[string]*cacheEntry{}, now: time.Now} }

func (c *ttlCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// elapsedSince measures elapsed time safely across system sleep/suspend (where Go's monotonic
// clock pauses on Linux/macOS) and backward wall-clock adjustments (where monotonic keeps moving).
func elapsedSince(since, now time.Time) time.Duration {
	if since.IsZero() {
		return 1<<63 - 1
	}
	mono := now.Sub(since)
	wall := now.Round(0).Sub(since.Round(0))
	if wall > mono {
		return wall
	}
	return mono
}

// sameDay reports whether a and b fall on the same calendar date in loc.
func sameDay(a, b time.Time, loc *time.Location) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	la, lb := a.In(loc), b.In(loc)
	return la.Year() == lb.Year() && la.YearDay() == lb.YearDay()
}

// get returns the cached value when younger than ttl, otherwise fetches it. stale is true when the
// value is an older copy kept after the latest fetch failed (err then carries that failure).
func (c *ttlCache) get(key string, ttl time.Duration, fetch func() (any, error)) (val any, at time.Time, stale bool, err error) {
	return c.getTag(key, "", ttl, fetch)
}

// getTag behaves like get, additionally invalidating cached entries whose tag differs (e.g.
// across a calendar day rollover or trading session phase transition).
func (c *ttlCache) getTag(key, tag string, ttl time.Duration, fetch func() (any, error)) (val any, at time.Time, stale bool, err error) {
	for {
		c.mu.Lock()
		e := c.m[key]
		if e == nil {
			e = &cacheEntry{}
			c.m[key] = e
		}
		now := c.clock()
		if e.val != nil && ttl > 0 && (tag == "" || e.tag == tag) && elapsedSince(e.at, now) < ttl {
			v, a := e.val, e.at
			c.mu.Unlock()
			return v, a, false, nil
		}
		if e.waiting != nil {
			w := e.waiting
			c.mu.Unlock()
			<-w
			c.mu.Lock()
			v, a, ferr := e.val, e.at, e.err
			c.mu.Unlock()
			if ferr == nil && v != nil {
				return v, a, false, nil
			}
			if v != nil {
				return v, a, true, ferr
			}
			return nil, time.Time{}, false, ferr
		}
		e.waiting = make(chan struct{})
		c.mu.Unlock()

		v, ferr := fetch()

		c.mu.Lock()
		if ferr == nil {
			e.val, e.tag, e.at = v, tag, c.clock()
		}
		e.err = ferr
		close(e.waiting)
		e.waiting = nil
		v2, a2 := e.val, e.at
		c.mu.Unlock()
		if ferr == nil {
			return v, a2, false, nil
		}
		if v2 != nil {
			return v2, a2, true, ferr
		}
		return nil, time.Time{}, false, ferr
	}
}

// peek returns the cached value regardless of age.
func (c *ttlCache) peek(key string) (any, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.m[key]; e != nil && e.val != nil {
		return e.val, e.at
	}
	return nil, time.Time{}
}

// prune drops entries not refreshed within maxAge.
func (c *ttlCache) prune(maxAge time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	for k, e := range c.m {
		if e.waiting == nil && elapsedSince(e.at, now) > maxAge {
			delete(c.m, k)
		}
	}
}

// drop forgets a key (the next get fetches again).
func (c *ttlCache) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.m[key]; e != nil && e.waiting == nil {
		delete(c.m, key)
	}
}

// dropPrefix forgets all idle keys starting with prefix.
func (c *ttlCache) dropPrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.m {
		if e.waiting == nil && len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			delete(c.m, k)
		}
	}
}
