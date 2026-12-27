package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// PeerNodeOnline marks a connected panel whose latest handshake succeeded.
	PeerNodeOnline = "online"
	// PeerNodeOffline marks a connected panel that could not be reached in time.
	PeerNodeOffline = "offline"
	// PeerNodeRevoked marks a connected panel that rejected its peer key.
	PeerNodeRevoked = "revoked"

	peerNodeNameMax = 120
)

// ErrPeerNodeConflict means the node address or panel id is already registered.
var ErrPeerNodeConflict = errors.New("peer node already exists")

// PeerNodeCapabilities holds the routes and actions reported by a node's hello endpoint.
type PeerNodeCapabilities struct {
	Actions []string `json:"actions"`
	Routes  []string `json:"routes"`
}

func (c PeerNodeCapabilities) normalized() PeerNodeCapabilities {
	if c.Actions == nil {
		c.Actions = []string{}
	}
	if c.Routes == nil {
		c.Routes = []string{}
	}
	return c
}

// PeerNode describes one connected panel configured on a main panel.
// Key is never serialized to JSON; callers expose HasKey instead.
type PeerNode struct {
	ID           int64                `json:"id"`
	Name         string               `json:"name"`
	Address      string               `json:"address"`
	Key          string               `json:"-"`
	HasKey       bool                 `json:"hasKey"`
	PanelID      string               `json:"panelId"`
	Protocol     int                  `json:"protocol"`
	Scope        string               `json:"scope"`
	Build        string               `json:"build"`
	Capabilities PeerNodeCapabilities `json:"capabilities"`
	Status       string               `json:"status"`
	LastSeen     *time.Time           `json:"lastSeen"`
	LastError    string               `json:"lastError"`
	CreatedAt    time.Time            `json:"createdAt"`
	UpdatedAt    time.Time            `json:"updatedAt"`
}

const peerNodeColumns = `id, name, address, peer_key, panel_id::text, protocol, scope, build,
	capabilities, status, last_seen, last_error, created_at, updated_at`

func scanPeerNode(row pgx.Row) (PeerNode, error) {
	var n PeerNode
	var capsRaw []byte
	if err := row.Scan(
		&n.ID, &n.Name, &n.Address, &n.Key, &n.PanelID, &n.Protocol, &n.Scope, &n.Build,
		&capsRaw, &n.Status, &n.LastSeen, &n.LastError, &n.CreatedAt, &n.UpdatedAt,
	); err != nil {
		return PeerNode{}, err
	}
	if len(capsRaw) > 0 {
		_ = json.Unmarshal(capsRaw, &n.Capabilities)
	}
	n.Capabilities = n.Capabilities.normalized()
	n.HasKey = n.Key != ""
	return n, nil
}

func peerNodeConflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return fmt.Errorf("%w: %s", ErrPeerNodeConflict, pgErr.ConstraintName)
	}
	return err
}

func validPeerNodeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", badRequest("a node name is required")
	}
	if utf8.RuneCountInString(name) > peerNodeNameMax {
		return "", badRequest("a node name must be at most %d characters", peerNodeNameMax)
	}
	return name, nil
}

// ListPeerNodes returns all configured connected panels ordered by id.
func (s *Store) ListPeerNodes(ctx context.Context) (list []PeerNode, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT `+peerNodeColumns+` FROM peer_nodes ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("listing peer nodes: %w", err)
	}
	defer rows.Close()

	list = make([]PeerNode, 0)
	for rows.Next() {
		n, err := scanPeerNode(rows)
		if err != nil {
			return nil, fmt.Errorf("listing peer nodes: %w", err)
		}
		list = append(list, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing peer nodes: %w", err)
	}
	return list, nil
}

// PeerNode loads a single connected panel by id.
func (s *Store) PeerNode(ctx context.Context, id int64) (node PeerNode, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return PeerNode{}, err
	}
	n, err := scanPeerNode(pool.QueryRow(ctx, `SELECT `+peerNodeColumns+` FROM peer_nodes WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return PeerNode{}, ErrNotFound
	}
	if err != nil {
		return PeerNode{}, fmt.Errorf("loading peer node %d: %w", id, err)
	}
	return n, nil
}

// PeerNodeByPanelID returns the registered node with panelID, if present.
func (s *Store) PeerNodeByPanelID(ctx context.Context, panelID string) (node PeerNode, found bool, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return PeerNode{}, false, err
	}
	n, err := scanPeerNode(pool.QueryRow(ctx, `SELECT `+peerNodeColumns+` FROM peer_nodes WHERE panel_id = $1::uuid`, panelID))
	if errors.Is(err, pgx.ErrNoRows) {
		return PeerNode{}, false, nil
	}
	if err != nil {
		return PeerNode{}, false, fmt.Errorf("looking up peer node by panel id: %w", err)
	}
	return n, true, nil
}

// CreatePeerNode inserts a newly verified connected panel.
func (s *Store) CreatePeerNode(ctx context.Context, in PeerNode) (out PeerNode, err error) {
	defer func() { err = Unavailable(err) }()
	name, err := validPeerNodeName(in.Name)
	if err != nil {
		return PeerNode{}, err
	}
	if strings.TrimSpace(in.Address) == "" || strings.TrimSpace(in.Key) == "" || strings.TrimSpace(in.PanelID) == "" {
		return PeerNode{}, badRequest("node address, key, and panel id are required")
	}
	capsRaw, err := json.Marshal(in.Capabilities.normalized())
	if err != nil {
		return PeerNode{}, err
	}
	pool, err := s.Pool()
	if err != nil {
		return PeerNode{}, err
	}
	n, err := scanPeerNode(pool.QueryRow(ctx, `
		INSERT INTO peer_nodes (name, address, peer_key, panel_id, protocol, scope, build, capabilities, status, last_seen, last_error)
		VALUES ($1, $2, $3, $4::uuid, $5, $6, $7, $8, $9, now(), '')
		RETURNING `+peerNodeColumns,
		name, in.Address, in.Key, in.PanelID, in.Protocol, in.Scope, in.Build, capsRaw, PeerNodeOnline))
	if err != nil {
		return PeerNode{}, peerNodeConflict(err)
	}
	return n, nil
}

// UpdatePeerNode saves edited node fields and latest handshake metadata.
func (s *Store) UpdatePeerNode(ctx context.Context, in PeerNode) (out PeerNode, err error) {
	defer func() { err = Unavailable(err) }()
	name, err := validPeerNodeName(in.Name)
	if err != nil {
		return PeerNode{}, err
	}
	if strings.TrimSpace(in.Address) == "" || strings.TrimSpace(in.Key) == "" {
		return PeerNode{}, badRequest("node address and key are required")
	}
	status := in.Status
	if status != PeerNodeOnline && status != PeerNodeOffline && status != PeerNodeRevoked {
		status = PeerNodeOnline
	}
	capsRaw, err := json.Marshal(in.Capabilities.normalized())
	if err != nil {
		return PeerNode{}, err
	}
	pool, err := s.Pool()
	if err != nil {
		return PeerNode{}, err
	}
	n, err := scanPeerNode(pool.QueryRow(ctx, `
		UPDATE peer_nodes
		   SET name = $2, address = $3, peer_key = $4, protocol = $5, scope = $6,
		       build = $7, capabilities = $8, status = $9, last_seen = $10,
		       last_error = $11, updated_at = now()
		 WHERE id = $1
		RETURNING `+peerNodeColumns,
		in.ID, name, in.Address, in.Key, in.Protocol, in.Scope, in.Build,
		capsRaw, status, in.LastSeen, in.LastError))
	if errors.Is(err, pgx.ErrNoRows) {
		return PeerNode{}, ErrNotFound
	}
	if err != nil {
		return PeerNode{}, peerNodeConflict(err)
	}
	return n, nil
}

// UpdatePeerNodeOnline marks a node online after a successful hello check.
func (s *Store) UpdatePeerNodeOnline(ctx context.Context, id int64, protocol int, scope, build string, caps PeerNodeCapabilities) (out PeerNode, err error) {
	defer func() { err = Unavailable(err) }()
	capsRaw, err := json.Marshal(caps.normalized())
	if err != nil {
		return PeerNode{}, err
	}
	pool, err := s.Pool()
	if err != nil {
		return PeerNode{}, err
	}
	n, err := scanPeerNode(pool.QueryRow(ctx, `
		UPDATE peer_nodes
		   SET protocol = $2, scope = $3, build = $4, capabilities = $5,
		       status = $6, last_seen = now(), last_error = '', updated_at = now()
		 WHERE id = $1
		RETURNING `+peerNodeColumns,
		id, protocol, scope, build, capsRaw, PeerNodeOnline))
	if errors.Is(err, pgx.ErrNoRows) {
		return PeerNode{}, ErrNotFound
	}
	if err != nil {
		return PeerNode{}, fmt.Errorf("marking peer node %d online: %w", id, err)
	}
	return n, nil
}

// SetPeerNodeState records offline or revoked status while preserving last_seen.
func (s *Store) SetPeerNodeState(ctx context.Context, id int64, status, lastError string) (out PeerNode, err error) {
	defer func() { err = Unavailable(err) }()
	if status != PeerNodeOffline && status != PeerNodeRevoked {
		return PeerNode{}, badRequest("invalid peer node failure status %q", status)
	}
	pool, err := s.Pool()
	if err != nil {
		return PeerNode{}, err
	}
	n, err := scanPeerNode(pool.QueryRow(ctx, `
		UPDATE peer_nodes
		   SET status = $2, last_error = $3, updated_at = now()
		 WHERE id = $1
		RETURNING `+peerNodeColumns,
		id, status, lastError))
	if errors.Is(err, pgx.ErrNoRows) {
		return PeerNode{}, ErrNotFound
	}
	if err != nil {
		return PeerNode{}, fmt.Errorf("updating peer node %d state: %w", id, err)
	}
	return n, nil
}

// DeletePeerNode removes a configured connected panel.
func (s *Store) DeletePeerNode(ctx context.Context, id int64) (err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `DELETE FROM peer_nodes WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("deleting peer node %d: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
