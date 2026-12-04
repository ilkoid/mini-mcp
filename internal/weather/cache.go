package weather

import (
	"sync"
	"time"
)

// ttlCache is the in-memory response cache (issue #13 §4.3). met.no's ToS
// explicitly asks clients to "cache data locally"; forecast/current values
// are stable enough for a 10-minute TTL, ERA5 archive rows only get revised
// across days (6h TTL), and geocoded coordinates never change (24h TTL).
// Tool calls are serial per stdio process, so a plain mutex suffices.
type ttlCache struct {
	mu      sync.Mutex
	entries map[string]ttlEntry
}

type ttlEntry struct {
	val     any
	expires time.Time
}

func newTTLCache() *ttlCache {
	return &ttlCache{entries: map[string]ttlEntry{}}
}

func (c *ttlCache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Now().After(e.expires) {
		if ok {
			delete(c.entries, key)
		}
		return nil, false
	}
	return e.val, true
}

func (c *ttlCache) set(key string, val any, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = ttlEntry{val: val, expires: time.Now().Add(ttl)}
}

// Typed accessors: the cache stores parsed payloads keyed by source+URL.

func (c *ttlCache) getDaily(key string) (dailyResult, bool) {
	v, ok := c.get(key)
	if !ok {
		return dailyResult{}, false
	}
	d, ok := v.(dailyResult)
	return d, ok
}

func (c *ttlCache) getCurrent(key string) (currentResult, bool) {
	v, ok := c.get(key)
	if !ok {
		return currentResult{}, false
	}
	cur, ok := v.(currentResult)
	return cur, ok
}

func (c *ttlCache) getGeo(key string) (Location, bool) {
	v, ok := c.get(key)
	if !ok {
		return Location{}, false
	}
	loc, ok := v.(Location)
	return loc, ok
}

func (c *ttlCache) setGeo(key string, loc Location, ttl time.Duration) {
	c.set(key, loc, ttl)
}
