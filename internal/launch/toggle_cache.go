package launch

import (
	"strings"
	"time"
)

const (
	toggleOpTTL = 10 * time.Minute
	toggleOpCap = 256
)

type toggleOpRecord[S any] struct {
	enabled bool
	status  S
	err     error
	expires time.Time
}

// toggleOpCache stores bounded, TTL-expiring idempotency records for boolean
// desktop toggle operations. Domain managers decide replay status sourcing,
// error cacheability, and authorization checks.
type toggleOpCache[S any] struct {
	ttl     time.Duration
	cap     int
	entries map[string]toggleOpRecord[S]
}

func newToggleOpCache[S any](ttl time.Duration, capacity int) toggleOpCache[S] {
	return toggleOpCache[S]{
		ttl:     ttl,
		cap:     capacity,
		entries: map[string]toggleOpRecord[S]{},
	}
}

func (c *toggleOpCache[S]) lookup(id string, desired bool, now time.Time) (rec toggleOpRecord[S], hit bool, conflict bool) {
	if c == nil || c.entries == nil {
		return rec, false, false
	}
	prev, ok := c.entries[id]
	if !ok || !now.Before(prev.expires) {
		return rec, false, false
	}
	if prev.enabled != desired {
		return prev, true, true
	}
	return prev, true, false
}

func (c *toggleOpCache[S]) record(id string, rec toggleOpRecord[S], now time.Time) {
	if c == nil {
		return
	}
	if c.entries == nil {
		c.entries = map[string]toggleOpRecord[S]{}
	}
	ttl := c.ttl
	if ttl <= 0 {
		ttl = toggleOpTTL
	}
	capLimit := c.cap
	if capLimit <= 0 {
		capLimit = toggleOpCap
	}
	if rec.expires.IsZero() {
		rec.expires = now.Add(ttl)
	}
	for k, v := range c.entries {
		if !now.Before(v.expires) {
			delete(c.entries, k)
		}
	}
	if _, exists := c.entries[id]; !exists && len(c.entries) >= capLimit {
		oldestKey := ""
		var oldestTime time.Time
		for k, v := range c.entries {
			if oldestKey == "" || v.expires.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.expires
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[id] = rec
}

func validToggleOperationID(id string) bool {
	if len(id) < 8 || len(id) > 100 || strings.TrimSpace(id) != id {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] <= ' ' || id[i] > '~' {
			return false
		}
	}
	return true
}
