// In-process LRU cache for fetch responses. Several tool calls in a row tend to
// read the same page (its text, then its links, then a table), and the cache
// answers all but the first without another request. The least recently used
// entries are dropped once the count or the total size passes its cap, and each
// entry expires after a TTL so a long-lived process does not serve old pages.
package main

import (
	"container/list"
	"net/http"
	"sync"
	"time"
)

const (
	cacheDefaultMax = 64
	cacheDefaultTTL = 5 * time.Minute
	// cacheMaxBytes caps what all entries hold together. The entry count alone
	// would allow cacheDefaultMax bodies of maxBodyBytes each, 640 MiB, which a
	// phone cannot spare.
	cacheMaxBytes = 32 << 20
)

// cachedResponse is exactly what a handler needs to skip the network round
// trip on the next call: the bytes, the status code, the response headers,
// and the final URL after redirects.
type cachedResponse struct {
	URL       string
	Status    int
	Header    map[string][]string
	Body      []byte
	FetchedAt time.Time
	FromCache bool
}

// size is what the entry costs against the cache's byte budget: the body plus
// the header names and values. Headers count because a hostile server controls
// both, and a small body with megabytes of headers would otherwise defeat the
// budget (newSafeTransport also caps the header block it will accept).
func (r *cachedResponse) size() int {
	n := len(r.Body)
	for k, vs := range r.Header {
		n += len(k)
		for _, v := range vs {
			n += len(v)
		}
	}
	return n
}

// clone returns a deep copy so a caller can keep or mutate the result without
// touching the entry the cache still holds.
func (r *cachedResponse) clone() *cachedResponse {
	out := *r
	out.Body = append([]byte(nil), r.Body...)
	out.Header = http.Header(r.Header).Clone()
	return &out
}

// lruEntry is one cached response, with its cost against the byte budget and the
// moment it stops being served.
type lruEntry struct {
	key       string
	val       *cachedResponse
	size      int
	expiresAt time.Time
}

// lruCache holds the entries in ll, most recently used first, and finds them by
// key through items. bytes is the sum of their sizes. Tests replace clock to
// check expiry without waiting.
type lruCache struct {
	mu       sync.Mutex
	max      int
	bytes    int
	maxBytes int
	ttl      time.Duration
	ll       *list.List
	items    map[string]*list.Element
	clock    func() time.Time
}

func newLRUCache(max int, ttl time.Duration) *lruCache {
	if max <= 0 {
		max = cacheDefaultMax
	}
	if ttl <= 0 {
		ttl = cacheDefaultTTL
	}
	return &lruCache{
		max:      max,
		maxBytes: cacheMaxBytes,
		ttl:      ttl,
		ll:       list.New(),
		items:    make(map[string]*list.Element),
		clock:    time.Now,
	}
}

// removeElement unlinks el and releases its share of the byte budget. The
// caller holds c.mu.
func (c *lruCache) removeElement(el *list.Element) {
	e := el.Value.(*lruEntry)
	c.ll.Remove(el)
	delete(c.items, e.key)
	c.bytes -= e.size
}

// Get returns the live entry under key and marks it as the most recently used.
// The response is the one the cache holds, so callers clone it before they pass
// it on.
func (c *lruCache) Get(key string) (*cachedResponse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	e := el.Value.(*lruEntry)
	if !c.clock().Before(e.expiresAt) {
		c.removeElement(el)
		return nil, false
	}
	c.ll.MoveToFront(el)
	return e.val, true
}

// Set stores val under key in place of any previous entry, then drops the least
// recently used ones until both caps hold. A response larger than the whole
// byte budget is not stored: it would only push everything else out.
func (c *lruCache) Set(key string, val *cachedResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.removeElement(el)
	}
	size := val.size()
	if size > c.maxBytes {
		return
	}
	e := &lruEntry{key: key, val: val, size: size, expiresAt: c.clock().Add(c.ttl)}
	c.items[key] = c.ll.PushFront(e)
	c.bytes += size
	for c.ll.Len() > c.max || c.bytes > c.maxBytes {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		c.removeElement(oldest)
	}
}
