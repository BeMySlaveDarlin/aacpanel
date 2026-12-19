package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	PluginVersionPending  = "pending"
	PluginVersionApproved = "approved"
	PluginVersionRejected = "rejected"
)

var (
	pluginIDRE   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	pluginHashRE = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// Plugin is one installed plugin definition tracked in the database.
type Plugin struct {
	ID                string
	Name              string
	SourcePath        string
	ApprovedVersionID *int
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// PluginVersion is one inspected build of a plugin keyed by its directory hash.
type PluginVersion struct {
	ID         int
	PluginID   string
	Hash       string
	Version    string
	APIVersion int
	Manifest   json.RawMessage
	Icons      json.RawMessage
	SourcePath string
	Status     string
	CreatedAt  time.Time
	DecidedAt  *time.Time
	DecidedBy  string
}

// PluginInstallParams describes a plugin version inspected on the host.
type PluginInstallParams struct {
	PluginID   string
	Name       string
	SourcePath string
	Hash       string
	Version    string
	APIVersion int
	Manifest   json.RawMessage
	Icons      json.RawMessage
}

// PluginInstance is one plugin attached to a contour profile.
type PluginInstance struct {
	ID             string
	PluginID       string
	PluginName     string
	VersionID      int
	Version        string
	Hash           string
	APIVersion     int
	Manifest       json.RawMessage
	Icons          json.RawMessage
	ProfileID      int
	ContourName    string
	Settings       json.RawMessage
	ExposeToAgents bool
	ToolPolicy     json.RawMessage
	PushPrefs      json.RawMessage
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// PluginInstancePatch carries only the fields being changed on an instance.
type PluginInstancePatch struct {
	Settings       json.RawMessage
	ExposeToAgents *bool
	ToolPolicy     json.RawMessage
	PushPrefs      json.RawMessage
}

// InstallPluginVersion records an inspected plugin directory as a pending version.
// Existing approved versions remain active until the new build is approved.
// Re-installing an identical rejected build moves it back to pending; an already
// approved hash returns ErrConflict.
func (s *Store) InstallPluginVersion(ctx context.Context, p PluginInstallParams) (out PluginVersion, err error) {
	defer func() { err = Unavailable(err) }()

	if !pluginIDRE.MatchString(p.PluginID) {
		return out, badRequest("invalid plugin id %q", p.PluginID)
	}
	if strings.TrimSpace(p.Name) == "" {
		return out, badRequest("plugin name is empty")
	}
	if !strings.HasPrefix(p.SourcePath, "/") {
		return out, badRequest("plugin source path must be absolute")
	}
	if !pluginHashRE.MatchString(p.Hash) {
		return out, badRequest("plugin hash must be a 64-character lowercase hex digest")
	}
	if strings.TrimSpace(p.Version) == "" {
		return out, badRequest("plugin version is empty")
	}
	if p.APIVersion < 1 {
		return out, badRequest("plugin apiVersion must be at least 1")
	}
	manifest, err := normalizeJSONObject(p.Manifest, "manifest")
	if err != nil {
		return out, err
	}
	icons, err := normalizeJSONObject(p.Icons, "icons")
	if err != nil {
		return out, err
	}

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(context.Background())

	// Keep approved_version_id and name/source_path of an approved plugin intact
	// until the new build is explicitly approved.
	if _, err := tx.Exec(ctx, `
		INSERT INTO plugins (id, name, source_path)
		VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE
		   SET updated_at = now()`,
		p.PluginID, strings.TrimSpace(p.Name), p.SourcePath); err != nil {
		return out, fmt.Errorf("upserting plugin %s: %w", p.PluginID, err)
	}

	var existingID int
	var existingStatus string
	err = tx.QueryRow(ctx, `
		SELECT id, status FROM plugin_versions
		 WHERE plugin_id = $1 AND hash = $2
		   FOR UPDATE`, p.PluginID, p.Hash).Scan(&existingID, &existingStatus)
	switch {
	case err == nil && existingStatus == PluginVersionApproved:
		return out, fmt.Errorf("%w: this plugin build is already approved", ErrConflict)
	case err == nil:
		row := tx.QueryRow(ctx, `
			UPDATE plugin_versions
			   SET version = $2,
			       api_version = $3,
			       manifest = $4,
			       icons = $5,
			       source_path = $6,
			       status = $7,
			       decided_at = NULL,
			       decided_by = ''
			 WHERE id = $1
			RETURNING id, plugin_id, hash, version, api_version, manifest, icons, source_path, status, created_at, decided_at, decided_by`,
			existingID, strings.TrimSpace(p.Version), p.APIVersion, manifest, icons, p.SourcePath, PluginVersionPending)
		out, err = scanPluginVersion(row)
		if err != nil {
			return out, fmt.Errorf("refreshing plugin version: %w", err)
		}
	case errors.Is(err, pgx.ErrNoRows):
		row := tx.QueryRow(ctx, `
			INSERT INTO plugin_versions (plugin_id, hash, version, api_version, manifest, icons, source_path, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id, plugin_id, hash, version, api_version, manifest, icons, source_path, status, created_at, decided_at, decided_by`,
			p.PluginID, p.Hash, strings.TrimSpace(p.Version), p.APIVersion, manifest, icons, p.SourcePath, PluginVersionPending)
		out, err = scanPluginVersion(row)
		if err != nil {
			return out, fmt.Errorf("inserting plugin version: %w", err)
		}
	default:
		return out, fmt.Errorf("checking existing plugin version: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// ListPlugins returns all plugins ordered by id.
func (s *Store) ListPlugins(ctx context.Context) (out []Plugin, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT id, name, source_path, approved_version_id, created_at, updated_at
		  FROM plugins
		 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out = []Plugin{}
	for rows.Next() {
		var p Plugin
		if err := rows.Scan(&p.ID, &p.Name, &p.SourcePath, &p.ApprovedVersionID, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PluginByID returns one plugin by id or ErrNotFound.
func (s *Store) PluginByID(ctx context.Context, id string) (out Plugin, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	err = pool.QueryRow(ctx, `
		SELECT id, name, source_path, approved_version_id, created_at, updated_at
		  FROM plugins
		 WHERE id = $1`, id).Scan(&out.ID, &out.Name, &out.SourcePath, &out.ApprovedVersionID, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, fmt.Errorf("%w: plugin %q", ErrNotFound, id)
	}
	return out, err
}

// PluginVersionByID returns one version row by id or ErrNotFound.
func (s *Store) PluginVersionByID(ctx context.Context, id int) (out PluginVersion, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	row := pool.QueryRow(ctx, `
		SELECT id, plugin_id, hash, version, api_version, manifest, icons, source_path, status, created_at, decided_at, decided_by
		  FROM plugin_versions
		 WHERE id = $1`, id)
	out, err = scanPluginVersion(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, fmt.Errorf("%w: plugin version %d", ErrNotFound, id)
	}
	return out, err
}

// PluginVersions returns versions for one plugin (or all plugins when pluginID is empty), newest first.
func (s *Store) PluginVersions(ctx context.Context, pluginID string) (out []PluginVersion, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var rows pgx.Rows
	if pluginID == "" {
		rows, err = pool.Query(ctx, `
			SELECT id, plugin_id, hash, version, api_version, manifest, icons, source_path, status, created_at, decided_at, decided_by
			  FROM plugin_versions
			 ORDER BY plugin_id, id DESC`)
	} else {
		rows, err = pool.Query(ctx, `
			SELECT id, plugin_id, hash, version, api_version, manifest, icons, source_path, status, created_at, decided_at, decided_by
			  FROM plugin_versions
			 WHERE plugin_id = $1
			 ORDER BY id DESC`, pluginID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out = []PluginVersion{}
	for rows.Next() {
		v, err := scanPluginVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ApprovePluginVersion approves a pending version, points the plugin at it, and
// moves existing instances of that plugin onto the approved build. It returns
// the approved version and the ids of updated instances.
func (s *Store) ApprovePluginVersion(ctx context.Context, versionID int, actor string) (out PluginVersion, updated []string, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return out, nil, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, nil, err
	}
	defer tx.Rollback(context.Background())

	row := tx.QueryRow(ctx, `
		SELECT id, plugin_id, hash, version, api_version, manifest, icons, source_path, status, created_at, decided_at, decided_by
		  FROM plugin_versions
		 WHERE id = $1
		   FOR UPDATE`, versionID)
	out, err = scanPluginVersion(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil, fmt.Errorf("%w: plugin version %d", ErrNotFound, versionID)
	}
	if err != nil {
		return out, nil, err
	}
	if out.Status != PluginVersionPending {
		return out, nil, fmt.Errorf("%w: plugin version %d is %s, not pending", ErrConflict, versionID, out.Status)
	}

	var meta struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(out.Manifest, &meta)
	name := strings.TrimSpace(meta.Name)
	if name == "" {
		name = out.PluginID
	}

	row = tx.QueryRow(ctx, `
		UPDATE plugin_versions
		   SET status = $2, decided_at = now(), decided_by = $3
		 WHERE id = $1
		RETURNING id, plugin_id, hash, version, api_version, manifest, icons, source_path, status, created_at, decided_at, decided_by`,
		versionID, PluginVersionApproved, actor)
	out, err = scanPluginVersion(row)
	if err != nil {
		return out, nil, err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE plugins
		   SET approved_version_id = $1,
		       name = $2,
		       source_path = $3,
		       updated_at = now()
		 WHERE id = $4`,
		out.ID, name, out.SourcePath, out.PluginID); err != nil {
		return out, nil, err
	}

	rows, err := tx.Query(ctx, `
		UPDATE plugin_instances
		   SET version_id = $1, updated_at = now()
		 WHERE plugin_id = $2
		RETURNING id`, out.ID, out.PluginID)
	if err != nil {
		return out, nil, err
	}
	updated = []string{}
	for rows.Next() {
		var instID string
		if err := rows.Scan(&instID); err != nil {
			rows.Close()
			return out, nil, err
		}
		updated = append(updated, instID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, nil, err
	}
	rows.Close()

	if err := tx.Commit(ctx); err != nil {
		return out, nil, err
	}
	return out, updated, nil
}

// RejectPluginVersion marks a pending version rejected without touching the
// currently approved version or any running instances.
func (s *Store) RejectPluginVersion(ctx context.Context, versionID int, actor string) (out PluginVersion, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(context.Background())

	var status string
	err = tx.QueryRow(ctx, `
		SELECT status FROM plugin_versions WHERE id = $1 FOR UPDATE`, versionID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, fmt.Errorf("%w: plugin version %d", ErrNotFound, versionID)
	}
	if err != nil {
		return out, err
	}
	if status != PluginVersionPending {
		return out, fmt.Errorf("%w: plugin version %d is %s, not pending", ErrConflict, versionID, status)
	}

	row := tx.QueryRow(ctx, `
		UPDATE plugin_versions
		   SET status = $2, decided_at = now(), decided_by = $3
		 WHERE id = $1
		RETURNING id, plugin_id, hash, version, api_version, manifest, icons, source_path, status, created_at, decided_at, decided_by`,
		versionID, PluginVersionRejected, actor)
	out, err = scanPluginVersion(row)
	if err != nil {
		return out, err
	}
	if err := tx.Commit(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// DeletePlugin deletes a plugin and its versions when no contour instances reference it.
func (s *Store) DeletePlugin(ctx context.Context, pluginID string) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())

	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_instances WHERE plugin_id = $1`, pluginID).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: plugin %q still has %d contour instance(s)", ErrConflict, pluginID, count)
	}

	tag, err := tx.Exec(ctx, `DELETE FROM plugins WHERE id = $1`, pluginID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: plugin %q", ErrNotFound, pluginID)
	}
	return tx.Commit(ctx)
}

// CreatePluginInstance attaches an approved plugin to one contour profile.
func (s *Store) CreatePluginInstance(ctx context.Context, pluginID string, profileID int, settings json.RawMessage, exposeToAgents bool) (out PluginInstance, err error) {
	defer func() { err = Unavailable(err) }()

	cleanSettings, err := normalizeJSONObject(settings, "settings")
	if err != nil {
		return out, err
	}

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(context.Background())

	var approvedID *int
	err = tx.QueryRow(ctx, `
		SELECT approved_version_id FROM plugins WHERE id = $1 FOR SHARE`, pluginID).Scan(&approvedID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, fmt.Errorf("%w: plugin %q", ErrNotFound, pluginID)
	}
	if err != nil {
		return out, err
	}
	if approvedID == nil {
		return out, fmt.Errorf("%w: plugin %q has no approved version", ErrConflict, pluginID)
	}

	var contourName string
	err = tx.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1`, profileID).Scan(&contourName)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, fmt.Errorf("%w: contour %d", ErrNotFound, profileID)
	}
	if err != nil {
		return out, err
	}

	var dup bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM plugin_instances WHERE plugin_id = $1 AND profile_id = $2)`,
		pluginID, profileID).Scan(&dup); err != nil {
		return out, err
	}
	if dup {
		return out, fmt.Errorf("%w: plugin %q is already installed on contour %q", ErrConflict, pluginID, contourName)
	}

	instID := buildPluginInstanceID(pluginID, contourName, profileID)
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_instances WHERE id = $1)`, instID).Scan(&taken); err != nil {
		return out, err
	}
	if taken {
		instID = buildPluginInstanceIDWithSuffix(pluginID, contourName, profileID)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO plugin_instances (id, plugin_id, version_id, profile_id, settings, expose_to_agents)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		instID, pluginID, *approvedID, profileID, cleanSettings, exposeToAgents); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return out, fmt.Errorf("%w: plugin instance conflict for %q on contour %q", ErrConflict, pluginID, contourName)
		}
		return out, err
	}

	row := tx.QueryRow(ctx, pluginInstanceSelect+` WHERE pi.id = $1`, instID)
	out, err = scanPluginInstance(row)
	if err != nil {
		return out, err
	}
	if err := tx.Commit(ctx); err != nil {
		return out, err
	}
	return out, nil
}

const pluginInstanceSelect = `
SELECT pi.id, pi.plugin_id, p.name, pi.version_id, pv.version, pv.hash, pv.api_version,
       pv.manifest, pv.icons, pi.profile_id, pr.name,
       pi.settings, pi.expose_to_agents, pi.tool_policy, pi.push_prefs,
       pi.created_at, pi.updated_at
  FROM plugin_instances pi
  JOIN plugins p ON p.id = pi.plugin_id
  JOIN plugin_versions pv ON pv.id = pi.version_id
  JOIN profiles pr ON pr.id = pi.profile_id`

// ListPluginInstances returns all instances, or only those attached to profileID when > 0.
func (s *Store) ListPluginInstances(ctx context.Context, profileID int) (out []PluginInstance, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var rows pgx.Rows
	if profileID > 0 {
		rows, err = pool.Query(ctx, pluginInstanceSelect+` WHERE pi.profile_id = $1 ORDER BY pi.id`, profileID)
	} else {
		rows, err = pool.Query(ctx, pluginInstanceSelect+` ORDER BY pi.profile_id, pi.id`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out = []PluginInstance{}
	for rows.Next() {
		inst, err := scanPluginInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

// PluginInstanceByID returns one plugin instance by id or ErrNotFound.
func (s *Store) PluginInstanceByID(ctx context.Context, id string) (out PluginInstance, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	row := pool.QueryRow(ctx, pluginInstanceSelect+` WHERE pi.id = $1`, id)
	out, err = scanPluginInstance(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, fmt.Errorf("%w: plugin instance %q", ErrNotFound, id)
	}
	return out, err
}

// UpdatePluginInstance updates only non-nil fields on one plugin instance.
func (s *Store) UpdatePluginInstance(ctx context.Context, id string, patch PluginInstancePatch) (out PluginInstance, err error) {
	defer func() { err = Unavailable(err) }()

	sets := []string{"updated_at = now()"}
	args := []any{id}
	if len(patch.Settings) > 0 {
		clean, err := normalizeJSONObject(patch.Settings, "settings")
		if err != nil {
			return out, err
		}
		args = append(args, clean)
		sets = append(sets, fmt.Sprintf("settings = $%d", len(args)))
	}
	if patch.ExposeToAgents != nil {
		args = append(args, *patch.ExposeToAgents)
		sets = append(sets, fmt.Sprintf("expose_to_agents = $%d", len(args)))
	}
	if len(patch.ToolPolicy) > 0 {
		clean, err := normalizeJSONObject(patch.ToolPolicy, "toolPolicy")
		if err != nil {
			return out, err
		}
		args = append(args, clean)
		sets = append(sets, fmt.Sprintf("tool_policy = $%d", len(args)))
	}
	if len(patch.PushPrefs) > 0 {
		clean, err := normalizeJSONObject(patch.PushPrefs, "pushPrefs")
		if err != nil {
			return out, err
		}
		args = append(args, clean)
		sets = append(sets, fmt.Sprintf("push_prefs = $%d", len(args)))
	}

	pool, err := s.Pool()
	if err != nil {
		return out, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(context.Background())

	tag, err := tx.Exec(ctx, `UPDATE plugin_instances SET `+strings.Join(sets, ", ")+` WHERE id = $1`, args...)
	if err != nil {
		return out, err
	}
	if tag.RowsAffected() == 0 {
		return out, fmt.Errorf("%w: plugin instance %q", ErrNotFound, id)
	}
	row := tx.QueryRow(ctx, pluginInstanceSelect+` WHERE pi.id = $1`, id)
	out, err = scanPluginInstance(row)
	if err != nil {
		return out, err
	}
	if err := tx.Commit(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// DeletePluginInstance removes a contour plugin instance or returns ErrNotFound.
func (s *Store) DeletePluginInstance(ctx context.Context, id string) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `DELETE FROM plugin_instances WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: plugin instance %q", ErrNotFound, id)
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanPluginVersion(row scanner) (PluginVersion, error) {
	var v PluginVersion
	err := row.Scan(
		&v.ID, &v.PluginID, &v.Hash, &v.Version, &v.APIVersion,
		&v.Manifest, &v.Icons, &v.SourcePath, &v.Status,
		&v.CreatedAt, &v.DecidedAt, &v.DecidedBy,
	)
	return v, err
}

func scanPluginInstance(row scanner) (PluginInstance, error) {
	var inst PluginInstance
	err := row.Scan(
		&inst.ID, &inst.PluginID, &inst.PluginName,
		&inst.VersionID, &inst.Version, &inst.Hash, &inst.APIVersion,
		&inst.Manifest, &inst.Icons, &inst.ProfileID, &inst.ContourName,
		&inst.Settings, &inst.ExposeToAgents, &inst.ToolPolicy, &inst.PushPrefs,
		&inst.CreatedAt, &inst.UpdatedAt,
	)
	return inst, err
}

func normalizeJSONObject(raw json.RawMessage, field string) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, badRequest("%s must be a JSON object: %v", field, err)
	}
	if obj == nil {
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(obj)
}

func contourSlug(name string, profileID int) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case !prevDash && b.Len() > 0:
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "c" + strconv.Itoa(profileID)
	}
	return slug
}

func buildPluginInstanceID(pluginID, contourName string, profileID int) string {
	slug := contourSlug(contourName, profileID)
	const maxLen = 96
	prefix := pluginID + "_"
	maxSlug := maxLen - len(prefix)
	if len(slug) > maxSlug {
		slug = strings.TrimRight(slug[:maxSlug], "-")
	}
	if slug == "" {
		slug = "c" + strconv.Itoa(profileID)
	}
	return prefix + slug
}

func buildPluginInstanceIDWithSuffix(pluginID, contourName string, profileID int) string {
	suffix := "_" + strconv.Itoa(profileID)
	const maxLen = 96
	prefix := pluginID + "_"
	slug := contourSlug(contourName, profileID)
	maxSlug := maxLen - len(prefix) - len(suffix)
	if maxSlug < 0 {
		maxSlug = 0
	}
	if len(slug) > maxSlug {
		slug = strings.TrimRight(slug[:maxSlug], "-")
	}
	return prefix + slug + suffix
}
