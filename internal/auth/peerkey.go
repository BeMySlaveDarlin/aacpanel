package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"time"

	"aacpanel/internal/store"
)

const (
	// PeerKeyBytes is the random entropy size of a connected-panel bearer key.
	PeerKeyBytes       = 32
	peerThrottlePrefix = "peer:"
)

var (
	// ErrNoPeerKey means the Authorization bearer key is missing or does not match an active key.
	ErrNoPeerKey = errors.New("peer authentication required")
	// ErrPeerThrottled means too many failed peer authentication attempts came from this address.
	ErrPeerThrottled = errors.New("too many failed peer authentication attempts")
)

// GeneratePeerKey returns a new URL-safe bearer key and its SHA-256 hash.
// Only the hash is persisted; the plaintext key is returned once to the caller.
func GeneratePeerKey() (string, [sha256.Size]byte, error) {
	raw := make([]byte, PeerKeyBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", [sha256.Size]byte{}, err
	}
	key := base64.RawURLEncoding.EncodeToString(raw)
	return key, sha256.Sum256([]byte(key)), nil
}

// PeerKeySource provides active connected-panel keys and records their last use.
type PeerKeySource interface {
	ActivePeerKeys(ctx context.Context) ([]store.PeerKey, error)
	TouchPeerKey(ctx context.Context, id int64) error
}

// PeerAuth validates Authorization bearer keys for connected-panel endpoints.
type PeerAuth struct {
	session *Service
	store   PeerKeySource
}

// NewPeerAuth returns a PeerAuth sharing throttle state with session.
func NewPeerAuth(session *Service, src PeerKeySource) *PeerAuth {
	return &PeerAuth{session: session, store: src}
}

// Authenticate verifies only the Authorization Bearer header against active key hashes.
// Cookies, query tokens, and Origin headers are ignored so owner sessions and peer keys never cross.
func (p *PeerAuth) Authenticate(r *http.Request) (store.PeerKey, time.Duration, error) {
	ip := ClientIP(r)
	throttleKey := peerThrottlePrefix + ip
	if p.session != nil {
		if wait := p.session.Throttle(throttleKey); wait > 0 {
			return store.PeerKey{}, wait, ErrPeerThrottled
		}
	}
	raw := bearerValue(r)
	if raw == "" {
		return store.PeerKey{}, 0, ErrNoPeerKey
	}
	if p.store == nil {
		return store.PeerKey{}, 0, store.ErrUnavailable
	}
	keys, err := p.store.ActivePeerKeys(r.Context())
	if err != nil {
		return store.PeerKey{}, 0, err
	}

	sum := sha256.Sum256([]byte(raw))
	// Walk every active key without breaking early so comparison time does not leak position.
	var matched store.PeerKey
	found := 0
	for _, k := range keys {
		if len(k.Hash) == sha256.Size && subtle.ConstantTimeCompare(k.Hash, sum[:]) == 1 {
			matched = k
			found = 1
		}
	}
	if found == 0 {
		if p.session != nil {
			p.session.Fail(throttleKey)
		}
		log.Printf("%s: peer key rejected", ip)
		return store.PeerKey{}, 0, ErrNoPeerKey
	}
	if p.session != nil {
		p.session.Ok(throttleKey)
	}
	if err := p.store.TouchPeerKey(r.Context(), matched.ID); err != nil {
		log.Printf("peer key %d last_seen: %v", matched.ID, err)
	}
	matched.Hash = nil
	return matched, 0, nil
}
