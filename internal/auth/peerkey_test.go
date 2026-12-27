package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"aacpanel/internal/store"
)

type fakePeerKeySource struct {
	keys    []store.PeerKey
	err     error
	touched []int64
}

func (f *fakePeerKeySource) ActivePeerKeys(context.Context) ([]store.PeerKey, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := make([]store.PeerKey, len(f.keys))
	copy(out, f.keys)
	return out, nil
}

func (f *fakePeerKeySource) TouchPeerKey(_ context.Context, id int64) error {
	f.touched = append(f.touched, id)
	return nil
}

func TestPeerKeyGeneration(t *testing.T) {
	k1, h1, err := GeneratePeerKey()
	if err != nil {
		t.Fatal(err)
	}
	k2, h2, err := GeneratePeerKey()
	if err != nil {
		t.Fatal(err)
	}
	if len(k1) < 43 || k1 == k2 || h1 == h2 {
		t.Fatalf("expected distinct 32-byte keys, got len=%d equal=%v", len(k1), k1 == k2)
	}
	if want := sha256.Sum256([]byte(k1)); h1 != want {
		t.Fatalf("hash mismatch")
	}
}

func TestPeerAuthValidAndTouch(t *testing.T) {
	svc, err := New("test-secret-0123456789abcdef", SessionTTL{Idle: time.Hour, Absolute: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	key, hash, err := GeneratePeerKey()
	if err != nil {
		t.Fatal(err)
	}
	src := &fakePeerKeySource{
		keys: []store.PeerKey{
			{ID: 1, Name: "other", Scope: store.PeerScopeConversations, Hash: make([]byte, sha256.Size)},
			{ID: 7, Name: "main", Scope: store.PeerScopeConversations, Hash: hash[:]},
		},
	}
	pa := NewPeerAuth(svc, src)

	req := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
	req.RemoteAddr = "198.51.100.10:1234"
	req.Header.Set("Authorization", "Bearer "+key)

	got, wait, err := pa.Authenticate(req)
	if err != nil {
		t.Fatalf("Authenticate failed: %v", err)
	}
	if wait != 0 || got.ID != 7 || got.Scope != store.PeerScopeConversations || got.Hash != nil {
		t.Fatalf("unexpected key result: %+v wait=%v", got, wait)
	}
	if len(src.touched) != 1 || src.touched[0] != 7 {
		t.Fatalf("expected touch on key 7, got %v", src.touched)
	}
}

func TestPeerAuthIgnoresCookiesQueryOrigin(t *testing.T) {
	svc, devices := testService(t, SessionTTL{Idle: time.Hour, Absolute: 2 * time.Hour})
	_ = devices
	key, hash, _ := GeneratePeerKey()
	src := &fakePeerKeySource{keys: []store.PeerKey{{ID: 3, Name: "main", Scope: store.PeerScopeConversations, Hash: hash[:]}}}
	pa := NewPeerAuth(svc, src)

	req := sessionRequest(t, svc, time.Now(), time.Now(), 1)
	req.URL.Path = "/peer/v1/hello"
	req.URL.RawQuery = "token=" + key
	req.Header.Set("Origin", "https://main.example")
	req.RemoteAddr = "198.51.100.11:1234"

	if _, _, err := pa.Authenticate(req); !errors.Is(err, ErrNoPeerKey) {
		t.Fatalf("expected ErrNoPeerKey without Authorization Bearer, got %v", err)
	}
	if len(src.touched) != 0 {
		t.Fatalf("unexpected touch: %v", src.touched)
	}
}

func TestPeerAuthThrottlesAndResets(t *testing.T) {
	svc, err := New("test-secret-0123456789abcdef", SessionTTL{Idle: time.Hour, Absolute: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	key, hash, _ := GeneratePeerKey()
	src := &fakePeerKeySource{keys: []store.PeerKey{{ID: 2, Name: "main", Scope: store.PeerScopeConversations, Hash: hash[:]}}}
	pa := NewPeerAuth(svc, src)

	bad := func(ip string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
		r.RemoteAddr = ip + ":9999"
		r.Header.Set("Authorization", "Bearer wrong-key")
		return r
	}
	for i := 0; i < 4; i++ {
		if _, _, err := pa.Authenticate(bad("198.51.100.20")); !errors.Is(err, ErrNoPeerKey) {
			t.Fatalf("miss %d: expected ErrNoPeerKey, got %v", i+1, err)
		}
	}
	// A valid key before the fifth miss resets the counter.
	good := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
	good.RemoteAddr = "198.51.100.20:9999"
	good.Header.Set("Authorization", "Bearer "+key)
	if _, _, err := pa.Authenticate(good); err != nil {
		t.Fatalf("valid key should reset throttle: %v", err)
	}
	for i := 0; i < 5; i++ {
		if _, _, err := pa.Authenticate(bad("198.51.100.20")); !errors.Is(err, ErrNoPeerKey) {
			t.Fatalf("post-reset miss %d: expected ErrNoPeerKey, got %v", i+1, err)
		}
	}
	if _, wait, err := pa.Authenticate(good); !errors.Is(err, ErrPeerThrottled) || wait <= 0 {
		t.Fatalf("expected throttle after 5 misses, got wait=%v err=%v", wait, err)
	}
}

func TestPeerAuthRevokedAndDBError(t *testing.T) {
	svc, err := New("test-secret-0123456789abcdef", SessionTTL{Idle: time.Hour, Absolute: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	key, _, _ := GeneratePeerKey()
	src := &fakePeerKeySource{err: store.ErrUnavailable}
	pa := NewPeerAuth(svc, src)

	req := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
	req.RemoteAddr = "198.51.100.30:1"
	req.Header.Set("Authorization", "Bearer "+key)
	for i := 0; i < 6; i++ {
		if _, _, err := pa.Authenticate(req); !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable, got %v", err)
		}
	}
	if wait := svc.Throttle(peerThrottlePrefix + "198.51.100.30"); wait != 0 {
		t.Fatalf("DB errors must not throttle client, got wait=%v", wait)
	}
	src.err = nil
	src.keys = nil
	if _, _, err := pa.Authenticate(req); !errors.Is(err, ErrNoPeerKey) {
		t.Fatalf("expected ErrNoPeerKey for revoked/missing key, got %v", err)
	}
}

func TestPeerAuthThrottleIsolatedFromOwner(t *testing.T) {
	svc, err := New("test-secret-0123456789abcdef", SessionTTL{Idle: time.Hour, Absolute: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	const ownerToken = "owner-token-0123456789abcdef"
	tokens, err := NewTokenLogin(ownerToken, svc, false)
	if err != nil {
		t.Fatal(err)
	}
	key, hash, _ := GeneratePeerKey()
	src := &fakePeerKeySource{keys: []store.PeerKey{{ID: 4, Name: "main", Scope: store.PeerScopeConversations, Hash: hash[:]}}}
	pa := NewPeerAuth(svc, src)

	const ip = "198.51.100.40"
	for i := 0; i < 5; i++ {
		bad := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
		bad.RemoteAddr = ip + ":1234"
		bad.Header.Set("Authorization", "Bearer wrong")
		pa.Authenticate(bad)
	}
	good := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
	good.RemoteAddr = ip + ":1234"
	good.Header.Set("Authorization", "Bearer "+key)
	if _, wait, err := pa.Authenticate(good); !errors.Is(err, ErrPeerThrottled) || wait <= 0 {
		t.Fatalf("expected peer throttle after 5 misses, got wait=%v err=%v", wait, err)
	}
	if wait := svc.Throttle(ip); wait != 0 {
		t.Fatalf("peer misses throttled owner login from same IP: wait=%v", wait)
	}
	loginReq := httptest.NewRequest(http.MethodPost, "/auth/token", nil)
	loginReq.RemoteAddr = ip + ":1234"
	if !tokens.match(ownerToken) || svc.Throttle(ip) != 0 {
		t.Fatalf("owner token login should remain open")
	}

	const ip2 = "198.51.100.41"
	for i := 0; i < 4; i++ {
		svc.Fail(ip2)
	}
	good2 := httptest.NewRequest(http.MethodGet, "/peer/v1/hello", nil)
	good2.RemoteAddr = ip2 + ":1234"
	good2.Header.Set("Authorization", "Bearer "+key)
	if _, _, err := pa.Authenticate(good2); err != nil {
		t.Fatalf("valid peer key failed: %v", err)
	}
	svc.Fail(ip2)
	if wait := svc.Throttle(ip2); wait <= 0 {
		t.Fatalf("valid peer key reset owner failure counter: wait=%v", wait)
	}
}
