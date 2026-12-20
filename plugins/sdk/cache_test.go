package sdk

import (
	"bytes"
	"net/http"
	"testing"
	"time"
)

func TestCacheTTLAndTagInvalidation(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	c := NewCache(30 * time.Second)
	c.now = func() time.Time { return now }

	c.Set("repo1", "v1", "Acme/Repo1")
	c.Set("repo2", "v2", "acme/repo2")
	c.Set("chip", "cv", "*")

	if got, ok := c.Get("repo1"); !ok || got != "v1" {
		t.Fatalf("expected repo1 hit, got (%v, %v)", got, ok)
	}

	c.InvalidateTag("acme/repo1")
	if _, ok := c.Get("repo1"); ok {
		t.Fatal("expected repo1 invalidated")
	}
	if _, ok := c.Get("chip"); ok {
		t.Fatal("expected wildcard entry invalidated when any tag is invalidated")
	}
	if got, ok := c.Get("repo2"); !ok || got != "v2" {
		t.Fatalf("expected repo2 preserved, got (%v, %v)", got, ok)
	}

	now = now.Add(30 * time.Second)
	if _, ok := c.Get("repo2"); ok {
		t.Fatal("expected repo2 expired after TTL")
	}
	c.Set("fresh", "v3", "acme/repo3")
	if len(c.entries) != 1 {
		t.Fatalf("expected expired entries pruned on Set, got %d entries", len(c.entries))
	}
}

func TestETagStoreRoundTripAndInvalidate(t *testing.T) {
	s := NewETagStore()
	hdr := http.Header{}
	hdr.Set("ETag", `"abc"`)
	s.Put("https://api.example.test/r1", `"abc"`, []byte(`{"ok":1}`), hdr, "Acme/R1")
	s.Put("https://api.example.test/r2", `"def"`, []byte(`{"ok":2}`), hdr, "acme/r2")
	s.Put("https://api.example.test/all", `"ghi"`, []byte(`{"ok":3}`), hdr, "*")

	entry, ok := s.Get("https://api.example.test/r1")
	if !ok || entry.ETag != `"abc"` || string(entry.Body) != `{"ok":1}` {
		t.Fatalf("unexpected ETag entry: %+v ok=%v", entry, ok)
	}
	entry.Body[0] = 'X'
	check, _ := s.Get("https://api.example.test/r1")
	if string(check.Body) != `{"ok":1}` {
		t.Fatal("ETagStore.Get must return a cloned body")
	}

	s.InvalidateTag("acme/r1")
	if _, ok := s.Get("https://api.example.test/r1"); ok {
		t.Fatal("expected r1 ETag invalidated")
	}
	if _, ok := s.Get("https://api.example.test/all"); ok {
		t.Fatal("expected wildcard ETag invalidated")
	}
	if _, ok := s.Get("https://api.example.test/r2"); !ok {
		t.Fatal("expected r2 ETag preserved")
	}
	if got := s.TotalBytes(); got != len(`{"ok":2}`) {
		t.Fatalf("TotalBytes = %d, want %d", got, len(`{"ok":2}`))
	}
}

func TestETagStoreEvictsOldestByTotalBytes(t *testing.T) {
	s := NewETagStoreWithLimit(100)
	b := bytes.Repeat([]byte("a"), 40)

	s.Put("u1", `"1"`, b, nil, "r1")
	s.Put("u2", `"2"`, b, nil, "r2")
	s.Put("u3", `"3"`, b, nil, "r3")
	if _, ok := s.Get("u1"); ok {
		t.Fatal("expected oldest entry u1 evicted")
	}
	if _, ok := s.Get("u2"); !ok {
		t.Fatal("expected u2 retained")
	}
	if _, ok := s.Get("u3"); !ok {
		t.Fatal("expected u3 retained")
	}
	if got := s.TotalBytes(); got != 80 {
		t.Fatalf("TotalBytes = %d, want 80", got)
	}

	// Refresh u2 so u3 becomes the oldest entry before inserting u4.
	s.Put("u2", `"2b"`, b, nil, "r2")
	s.Put("u4", `"4"`, b, nil, "r4")
	if _, ok := s.Get("u3"); ok {
		t.Fatal("expected oldest entry u3 evicted after u2 refresh")
	}
	if _, ok := s.Get("u2"); !ok {
		t.Fatal("expected refreshed u2 retained")
	}
	if _, ok := s.Get("u4"); !ok {
		t.Fatal("expected u4 retained")
	}
	if got := s.TotalBytes(); got != 80 {
		t.Fatalf("TotalBytes = %d, want 80", got)
	}

	// Oversized body must not be stored or evict existing entries.
	s.Put("uBig", `"big"`, bytes.Repeat([]byte("z"), 120), nil, "big")
	if _, ok := s.Get("uBig"); ok {
		t.Fatal("expected oversized entry skipped")
	}
	if got := s.TotalBytes(); got != 80 {
		t.Fatalf("TotalBytes = %d, want 80 after oversized Put", got)
	}
}
