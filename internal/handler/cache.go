package handler

import (
	"container/list"
	"crypto/sha256"
	"slices"
	"sync"
	"time"

	"github.com/iyifr/fastocr/internal/ocr"
)

// resultCacheVersion is part of every cache key. Bump it whenever a change to
// models, thresholds or decoding could change the text for the same image.
const resultCacheVersion = "general-v1"

const (
	defaultCacheBytes = 64 << 20
	defaultCacheTTL   = 24 * time.Hour
)

type cacheKey [sha256.Size]byte

// keyFor hashes the image bytes together with the caller's scope (the user id),
// so one user can never learn from timing whether another uploaded a file.
func keyFor(scope string, image []byte) cacheKey {
	h := sha256.New()
	h.Write([]byte(resultCacheVersion))
	h.Write([]byte{0})
	h.Write([]byte(scope))
	h.Write([]byte{0})
	h.Write(image)
	var k cacheKey
	h.Sum(k[:0])
	return k
}

type cacheEntry struct {
	key     cacheKey
	result  ocr.LinesResult
	size    int64
	expires time.Time
}

// resultCache is an in-memory LRU of general OCR results, bounded by an
// estimate of the bytes it holds and by a TTL.
type resultCache struct {
	mu       sync.Mutex
	maxBytes int64
	ttl      time.Duration
	now      func() time.Time
	size     int64
	order    *list.List // front = most recently used
	items    map[cacheKey]*list.Element
}

func newResultCache(maxBytes int64, ttl time.Duration) *resultCache {
	return &resultCache{maxBytes: maxBytes, ttl: ttl, now: time.Now, order: list.New(), items: map[cacheKey]*list.Element{}}
}

func (c *resultCache) get(k cacheKey) (ocr.LinesResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[k]
	if !ok {
		return ocr.LinesResult{}, false
	}
	e := el.Value.(*cacheEntry)
	if !c.now().Before(e.expires) {
		c.remove(el)
		return ocr.LinesResult{}, false
	}
	c.order.MoveToFront(el)
	r := e.result
	r.Lines = slices.Clone(r.Lines)
	return r, true
}

func (c *resultCache) put(k cacheKey, r ocr.LinesResult) {
	size := int64(len(k)) + 96
	for _, l := range r.Lines {
		size += int64(len(l)) + 16
	}
	if size > c.maxBytes {
		return
	}
	r.Lines = slices.Clone(r.Lines)
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		c.remove(el)
	}
	c.items[k] = c.order.PushFront(&cacheEntry{key: k, result: r, size: size, expires: c.now().Add(c.ttl)})
	c.size += size
	for c.size > c.maxBytes {
		c.remove(c.order.Back())
	}
}

func (c *resultCache) remove(el *list.Element) {
	e := el.Value.(*cacheEntry)
	c.order.Remove(el)
	delete(c.items, e.key)
	c.size -= e.size
}
