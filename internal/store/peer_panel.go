package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// PeerScopeConversations allows reading conversations and issuing session actions on them.
	PeerScopeConversations = "conversations"

	// PeerOpRunning marks an operation accepted and not yet finished.
	PeerOpRunning = "running"
	// PeerOpDone marks an operation whose outcome is stored for replay.
	PeerOpDone = "done"
	// PeerOpUnknown marks an operation interrupted by a service restart; it is never retried blindly.
	PeerOpUnknown = "unknown"

	// PeerOperationsKeep is how long idempotency records are retained.
	PeerOperationsKeep = 7 * 24 * time.Hour

	peerKeyNameMax = 120
)

// ValidPeerScope reports whether scope is a supported connected-panel key scope.
func ValidPeerScope(scope string) bool {
	return scope == PeerScopeConversations
}

// PeerKey represents an issued key allowing a main panel to reach /peer/v1/.
// Hash is populated only for internal constant-time verification and omitted from JSON.
type PeerKey struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Scope     string     `json:"scope"`
	Hash      []byte     `json:"-"`
	CreatedAt time.Time  `json:"createdAt"`
	LastSeen  *time.Time `json:"lastSeen"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

// PeerOperation records one idempotent POST /peer/v1/actions request per (key, operation ID).
type PeerOperation struct {
	KeyID        int64
	OperationID  string
	BodySHA256   []byte
	State        string
	StatusCode   int
	ContentType  string
	ResponseBody []byte
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// PanelID returns this panel's permanent UUID stored in the single-row panel_identity table.
func (s *Store) PanelID(ctx context.Context) (id string, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return "", err
	}
	if err := pool.QueryRow(ctx, `SELECT panel_id::text FROM panel_identity WHERE id = 1`).Scan(&id); err != nil {
		return "", fmt.Errorf("panel identity: %w", err)
	}
	return id, nil
}

// CreatePeerKey inserts a new peer key hash and returns the saved metadata.
func (s *Store) CreatePeerKey(ctx context.Context, name, scope string, hash []byte) (out PeerKey, err error) {
	defer func() { err = Unavailable(err) }()
	name = strings.TrimSpace(name)
	if name == "" {
		return PeerKey{}, badRequest("a key name is required")
	}
	if utf8.RuneCountInString(name) > peerKeyNameMax {
		return PeerKey{}, badRequest("a key name must be at most %d characters", peerKeyNameMax)
	}
	if scope == "" {
		scope = PeerScopeConversations
	}
	if !ValidPeerScope(scope) {
		return PeerKey{}, badRequest("unsupported key scope %q", scope)
	}
	if len(hash) != sha256.Size {
		return PeerKey{}, badRequest("a 32-byte key hash is required")
	}
	pool, err := s.Pool()
	if err != nil {
		return PeerKey{}, err
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO peer_keys (name, scope, key_hash)
		VALUES ($1, $2, $3)
		RETURNING id, name, scope, created_at, last_seen, revoked_at`,
		name, scope, hash).Scan(&out.ID, &out.Name, &out.Scope, &out.CreatedAt, &out.LastSeen, &out.RevokedAt)
	if err != nil {
		return PeerKey{}, fmt.Errorf("creating peer key: %w", err)
	}
	return out, nil
}

// ListPeerKeys returns all peer keys without their hashes.
func (s *Store) ListPeerKeys(ctx context.Context) (list []PeerKey, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT id, name, scope, created_at, last_seen, revoked_at
		FROM peer_keys
		ORDER BY revoked_at IS NOT NULL, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("listing peer keys: %w", err)
	}
	defer rows.Close()

	list = make([]PeerKey, 0)
	for rows.Next() {
		var k PeerKey
		if err := rows.Scan(&k.ID, &k.Name, &k.Scope, &k.CreatedAt, &k.LastSeen, &k.RevokedAt); err != nil {
			return nil, fmt.Errorf("listing peer keys: %w", err)
		}
		list = append(list, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing peer keys: %w", err)
	}
	return list, nil
}

// ActivePeerKeys returns non-revoked keys together with their SHA-256 hashes for verification.
func (s *Store) ActivePeerKeys(ctx context.Context) (list []PeerKey, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT id, name, scope, key_hash, created_at, last_seen
		FROM peer_keys
		WHERE revoked_at IS NULL
		ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("reading active peer keys: %w", err)
	}
	defer rows.Close()

	list = make([]PeerKey, 0)
	for rows.Next() {
		var k PeerKey
		if err := rows.Scan(&k.ID, &k.Name, &k.Scope, &k.Hash, &k.CreatedAt, &k.LastSeen); err != nil {
			return nil, fmt.Errorf("reading active peer keys: %w", err)
		}
		list = append(list, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading active peer keys: %w", err)
	}
	return list, nil
}

// PeerKeyActive reports whether the given key exists and has not been revoked.
func (s *Store) PeerKeyActive(ctx context.Context, id int64) (ok bool, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return false, err
	}
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM peer_keys WHERE id = $1 AND revoked_at IS NULL)`, id).Scan(&ok); err != nil {
		return false, fmt.Errorf("checking peer key %d: %w", id, err)
	}
	return ok, nil
}

// TouchPeerKey records the latest successful use of an active key.
func (s *Store) TouchPeerKey(ctx context.Context, id int64) (err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	if _, err := pool.Exec(ctx,
		`UPDATE peer_keys SET last_seen = now() WHERE id = $1 AND revoked_at IS NULL`, id); err != nil {
		return fmt.Errorf("updating peer key %d last_seen: %w", id, err)
	}
	return nil
}

// RevokePeerKey marks an active key revoked so subsequent requests and live streams stop immediately.
func (s *Store) RevokePeerKey(ctx context.Context, id int64) (err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx,
		`UPDATE peer_keys SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, id)
	if err != nil {
		return fmt.Errorf("revoking peer key %d: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// BeginPeerOperation atomically claims (keyID, opID) in state running before execution.
// When the row already exists it returns that stored record with created=false.
func (s *Store) BeginPeerOperation(ctx context.Context, keyID int64, opID string, bodySHA256 []byte) (op PeerOperation, created bool, err error) {
	defer func() { err = Unavailable(err) }()
	if keyID <= 0 || strings.TrimSpace(opID) == "" {
		return PeerOperation{}, false, badRequest("a key id and operation id are required")
	}
	if len(bodySHA256) != sha256.Size {
		return PeerOperation{}, false, badRequest("a 32-byte body fingerprint is required")
	}
	pool, err := s.Pool()
	if err != nil {
		return PeerOperation{}, false, err
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO peer_operations (key_id, operation_id, body_sha256, state)
		VALUES ($1, $2::uuid, $3, $4)
		ON CONFLICT (key_id, operation_id) DO NOTHING
		RETURNING key_id, operation_id::text, body_sha256, state,
		          coalesce(status_code, 0), content_type, response_body, created_at, updated_at`,
		keyID, opID, bodySHA256, PeerOpRunning).Scan(
		&op.KeyID, &op.OperationID, &op.BodySHA256, &op.State,
		&op.StatusCode, &op.ContentType, &op.ResponseBody, &op.CreatedAt, &op.UpdatedAt)
	if err == nil {
		return op, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return PeerOperation{}, false, fmt.Errorf("recording peer operation: %w", err)
	}
	err = pool.QueryRow(ctx, `
		SELECT key_id, operation_id::text, body_sha256, state,
		       coalesce(status_code, 0), content_type, response_body, created_at, updated_at
		FROM peer_operations
		WHERE key_id = $1 AND operation_id = $2::uuid`,
		keyID, opID).Scan(
		&op.KeyID, &op.OperationID, &op.BodySHA256, &op.State,
		&op.StatusCode, &op.ContentType, &op.ResponseBody, &op.CreatedAt, &op.UpdatedAt)
	if err != nil {
		return PeerOperation{}, false, fmt.Errorf("reading peer operation: %w", err)
	}
	return op, false, nil
}

// FinishPeerOperation saves the completed HTTP response so retries replay it without re-running.
func (s *Store) FinishPeerOperation(ctx context.Context, keyID int64, opID string, status int, contentType string, body []byte) (err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `
		UPDATE peer_operations
		   SET state = $3, status_code = $4, content_type = $5, response_body = $6, updated_at = now()
		 WHERE key_id = $1 AND operation_id = $2::uuid AND state = $7`,
		keyID, opID, PeerOpDone, status, contentType, body, PeerOpRunning)
	if err != nil {
		return fmt.Errorf("finishing peer operation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkUnknownPeerOperations marks every running peer operation as unknown.
func (s *Store) MarkUnknownPeerOperations(ctx context.Context) (n int64, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return 0, err
	}
	return markUnknownPeerOperations(ctx, pool)
}

func markUnknownPeerOperations(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	tag, err := pool.Exec(ctx, `
		UPDATE peer_operations
		   SET state = $1, updated_at = now()
		 WHERE state = $2`,
		PeerOpUnknown, PeerOpRunning)
	if err != nil {
		return 0, fmt.Errorf("marking in-flight peer operations unknown: %w", err)
	}
	return tag.RowsAffected(), nil
}

type peerExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PrunePeerOperations removes idempotency rows older than keep.
func (s *Store) PrunePeerOperations(ctx context.Context, keep time.Duration) (n int64, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return 0, err
	}
	return prunePeerOperations(ctx, pool, keep)
}

func prunePeerOperations(ctx context.Context, exec peerExecer, keep time.Duration) (int64, error) {
	tag, err := exec.Exec(ctx,
		`DELETE FROM peer_operations WHERE created_at < now() - make_interval(secs => $1)`,
		keep.Seconds())
	if err != nil {
		return 0, fmt.Errorf("pruning peer operations: %w", err)
	}
	return tag.RowsAffected(), nil
}
