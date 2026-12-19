package sdk

import (
	"bytes"
	"net/http"
	"strings"
	"sync"
	"time"
)

// DefaultCacheTTL is the in-process view cache lifetime shared across plugins.
const DefaultCacheTTL = 30 * time.Second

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
		entries: make(map[string]cacheEntry),
	}
}

// Get returns the cached value for key if present and unexpired.
func (c *Cache) Get(key string) (any, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.RLock()
	entry, ok := c.entries[key]
	now := c.now()
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return nil, false
	}
	return entry.value, true
}

// Set stores value under key with the configured TTL and optional invalidation tags.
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
	c.mu.Lock()
	c.entries[key] = cacheEntry{
		value:     value,
		expiresAt: c.now().Add(c.ttl),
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
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
}

// ETagEntry holds a previously fetched HTTP response body keyed by ETag.
type ETagEntry struct {
	ETag    string
	Body    []byte
	Headers http.Header
	Tag     string
}

// ETagStore caches GET response bodies for conditional If-None-Match requests.
type ETagStore struct {
	mu      sync.RWMutex
	entries map[string]ETagEntry
}

// NewETagStore creates an empty ETag store.
func NewETagStore() *ETagStore {
	return &ETagStore{entries: make(map[string]ETagEntry)}
}

// Get retrieves the stored ETag entry for rawURL.
func (s *ETagStore) Get(rawURL string) (ETagEntry, bool) {
	if s == nil {
		return ETagEntry{}, false
	}
	s.mu.RLock()
	entry, ok := s.entries[rawURL]
	s.mu.RUnlock()
	if !ok {
		return ETagEntry{}, false
	}
	return ETagEntry{
		ETag:    entry.ETag,
		Body:    bytes.Clone(entry.Body),
		Headers: entry.Headers.Clone(),
		Tag:     entry.Tag,
	}, true
}

// Put records a response body and headers under rawURL when etag is non-empty.
func (s *ETagStore) Put(rawURL, etag string, body []byte, headers http.Header, tag string) {
	if s == nil || strings.TrimSpace(etag) == "" {
		return
	}
	s.mu.Lock()
	s.entries[rawURL] = ETagEntry{
		ETag:    strings.TrimSpace(etag),
		Body:    bytes.Clone(body),
		Headers: headers.Clone(),
		Tag:     strings.ToLower(strings.TrimSpace(tag)),
	}
	s.mu.Unlock()
}

// InvalidateTag removes stored ETags matching tag (case-insensitive) and global "*".
func (s *ETagStore) InvalidateTag(tag string) {
	if s == nil {
		return
	}
	target := strings.ToLower(strings.TrimSpace(tag))
	s.mu.Lock()
	for key, entry := range s.entries {
		if entry.Tag == "*" || (target != "" && entry.Tag == target) {
			delete(s.entries, key)
		}
	}
	s.mu.Unlock()
}
