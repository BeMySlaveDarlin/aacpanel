package sdk

import (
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
}
