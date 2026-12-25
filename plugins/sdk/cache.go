package sdk

import (
	"bytes"
	"container/list"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// contextProjectGen bumps whenever a live context reload changes project
// membership or settings so derived Cache and FilterValueCache entries clear.
var contextProjectGen atomic.Uint64

func invalidateContextCaches() {
	contextProjectGen.Add(1)
}

const (
	// DefaultCacheTTL is the in-process view cache lifetime shared across plugins.
	DefaultCacheTTL = 30 * time.Second

	// DefaultETagMaxBytes caps total response body bytes kept by ETagStore.
	DefaultETagMaxBytes = 32 << 20
)

type cacheEntry struct {
	value     any
	expiresAt time.Time
	tags      []string
}

// Cache is a small concurrency-safe TTL cache supporting tag-based invalidation.
// Entries tagged with "*" represent cross-target aggregates (such as a contour
// chip or multi-repo list) and are invalidated whenever any single tag is cleared.
type Cache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	now     func() time.Time
	gen     uint64
	entries map[string]cacheEntry
}

// NewCache creates a TTL cache; non-positive ttl falls back to DefaultCacheTTL.
func NewCache(ttl time.Duration) *Cache {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	return &Cache{
		ttl:     ttl,
		now:     time.Now,
		gen:     contextProjectGen.Load(),
		entries: make(map[string]cacheEntry),
	}
}

// Get returns the cached value for key if present and unexpired.
func (c *Cache) Get(key string) (any, bool) {
	if c == nil {
		return nil, false
	}
	gen := contextProjectGen.Load()
	c.mu.RLock()
	stale := c.gen != gen
	entry, ok := c.entries[key]
	now := c.now()
	c.mu.RUnlock()
	if stale || !ok || !now.Before(entry.expiresAt) {
		return nil, false
	}
	return entry.value, true
}

// Set stores value under key with the configured TTL and optional invalidation
// tags, pruning expired entries so long-lived processes do not retain stale items.
func (c *Cache) Set(key string, value any, tags ...string) {
	if c == nil {
		return
	}
	norm := make([]string, 0, len(tags))
	for _, t := range tags {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			norm = append(norm, t)
		}
	}
	gen := contextProjectGen.Load()
	c.mu.Lock()
	if c.gen != gen {
		clear(c.entries)
		c.gen = gen
	}
	now := c.now()
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	c.entries[key] = cacheEntry{
		value:     value,
		expiresAt: now.Add(c.ttl),
		tags:      norm,
	}
	c.mu.Unlock()
}

// InvalidateTag removes entries matching tag (case-insensitive) as well as any
// aggregate entry tagged with "*".
func (c *Cache) InvalidateTag(tag string) {
	if c == nil {
		return
	}
	target := strings.ToLower(strings.TrimSpace(tag))
	c.mu.Lock()
	for key, entry := range c.entries {
		for _, et := range entry.tags {
			if et == "*" || (target != "" && et == target) {
				delete(c.entries, key)
				break
			}
		}
	}
	c.mu.Unlock()
}

// Clear drops all cached entries.
func (c *Cache) Clear() {
	if c == nil {
		return
	}
	gen := contextProjectGen.Load()
	c.mu.Lock()
	clear(c.entries)
	c.gen = gen
	c.mu.Unlock()
}

// ETagEntry holds a previously fetched HTTP response body keyed by ETag.
type ETagEntry struct {
	ETag    string
	Body    []byte
	Headers http.Header
	Tag     string
}

type etagRecord struct {
	entry ETagEntry
	elem  *list.Element
}

// ETagStore caches GET response bodies for conditional If-None-Match requests,
// evicting the oldest entries when total stored body bytes exceed maxBytes.
type ETagStore struct {
	mu         sync.RWMutex
	maxBytes   int
	totalBytes int
	order      *list.List
	entries    map[string]etagRecord
}

// NewETagStore creates an ETag store bounded by DefaultETagMaxBytes.
func NewETagStore() *ETagStore {
	return NewETagStoreWithLimit(DefaultETagMaxBytes)
}

// NewETagStoreWithLimit creates an ETag store bounded by maxBytes.
// Non-positive maxBytes falls back to DefaultETagMaxBytes.
func NewETagStoreWithLimit(maxBytes int) *ETagStore {
	if maxBytes <= 0 {
		maxBytes = DefaultETagMaxBytes
	}
	return &ETagStore{
		maxBytes: maxBytes,
		order:    list.New(),
		entries:  make(map[string]etagRecord),
	}
}

// TotalBytes returns the total body bytes currently retained in the store.
func (s *ETagStore) TotalBytes() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	n := s.totalBytes
	s.mu.RUnlock()
	return n
}

// Get retrieves the stored ETag entry for rawURL.
func (s *ETagStore) Get(rawURL string) (ETagEntry, bool) {
	if s == nil {
		return ETagEntry{}, false
	}
	s.mu.RLock()
	rec, ok := s.entries[rawURL]
	s.mu.RUnlock()
	if !ok {
		return ETagEntry{}, false
	}
	return ETagEntry{
		ETag:    rec.entry.ETag,
		Body:    bytes.Clone(rec.entry.Body),
		Headers: rec.entry.Headers.Clone(),
		Tag:     rec.entry.Tag,
	}, true
}

// Put records a response body and headers under rawURL when etag is non-empty,
// evicting the oldest entries until total body bytes stay within maxBytes.
func (s *ETagStore) Put(rawURL, etag string, body []byte, headers http.Header, tag string) {
	if s == nil || strings.TrimSpace(etag) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, exists := s.entries[rawURL]; exists {
		s.totalBytes -= len(prev.entry.Body)
		s.order.Remove(prev.elem)
		delete(s.entries, rawURL)
	}
	if len(body) > s.maxBytes {
		return
	}
	elem := s.order.PushBack(rawURL)
	s.entries[rawURL] = etagRecord{
		entry: ETagEntry{
			ETag:    strings.TrimSpace(etag),
			Body:    bytes.Clone(body),
			Headers: headers.Clone(),
			Tag:     strings.ToLower(strings.TrimSpace(tag)),
		},
		elem: elem,
	}
	s.totalBytes += len(body)
	for s.totalBytes > s.maxBytes && s.order.Len() > 0 {
		front := s.order.Front()
		oldKey := front.Value.(string)
		s.order.Remove(front)
		if oldRec, ok := s.entries[oldKey]; ok {
			s.totalBytes -= len(oldRec.entry.Body)
			delete(s.entries, oldKey)
		}
	}
}

// InvalidateTag removes stored ETags matching tag (case-insensitive) and global "*".
func (s *ETagStore) InvalidateTag(tag string) {
	if s == nil {
		return
	}
	target := strings.ToLower(strings.TrimSpace(tag))
	s.mu.Lock()
	for key, rec := range s.entries {
		if rec.entry.Tag == "*" || (target != "" && rec.entry.Tag == target) {
			s.totalBytes -= len(rec.entry.Body)
			s.order.Remove(rec.elem)
			delete(s.entries, key)
		}
	}
	s.mu.Unlock()
}
