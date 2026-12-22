package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/notify"
	"aacpanel/internal/plugin"
	"aacpanel/internal/store"
)

const (
	pluginBodyMax          = 256 << 10
	pluginChipTickInterval = 30 * time.Second
	pluginChipConcurrency  = 4
)

type pluginRuntime struct {
	mu       sync.Mutex
	states   map[string]*pluginInstanceRuntime
	inFlight map[string]*pluginChipFlight
}

type pluginInstanceRuntime struct {
	chip          *PluginChipData
	chipAt        time.Time
	pollAt        time.Time
	status        PluginInstanceStatus
	actionSchemas map[string]map[string]any
	mcpTools      []plugin.MCPTool
	mcpToolsHash  string
}

type pluginChipFlight struct {
	done chan struct{}
	chip *PluginChipData
	st   PluginInstanceStatus
	err  error
}

func newPluginRuntime() *pluginRuntime {
	return &pluginRuntime{
		states:   map[string]*pluginInstanceRuntime{},
		inFlight: map[string]*pluginChipFlight{},
	}
}

func (s *Server) pluginRT() *pluginRuntime {
	if s.plugins == nil {
		s.plugins = newPluginRuntime()
	}
	return s.plugins
}

func (p *pluginRuntime) get(instanceID string) pluginInstanceRuntime {
	p.mu.Lock()
	defer p.mu.Unlock()
	if st, ok := p.states[instanceID]; ok {
		return *st
	}
	return pluginInstanceRuntime{
		status: PluginInstanceStatus{
			State:          pluginStateIdle,
			Code:           "",
			Message:        "",
			MissingSecrets: []string{},
			CheckedAt:      "",
		},
	}
}

func (p *pluginRuntime) setStatus(instanceID string, st PluginInstanceStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur, ok := p.states[instanceID]
	if !ok {
		cur = &pluginInstanceRuntime{}
		p.states[instanceID] = cur
	}
	if st.MissingSecrets == nil {
		st.MissingSecrets = []string{}
	}
	cur.status = st
}

func (p *pluginRuntime) setChip(instanceID string, chip *PluginChipData, st PluginInstanceStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur, ok := p.states[instanceID]
	if !ok {
		cur = &pluginInstanceRuntime{}
		p.states[instanceID] = cur
	}
	if st.MissingSecrets == nil {
		st.MissingSecrets = []string{}
	}
	cur.chip = chip
	cur.chipAt = time.Now()
	cur.status = st
}

func (p *pluginRuntime) setActionSchemas(instanceID string, schemas map[string]map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur, ok := p.states[instanceID]
	if !ok {
		cur = &pluginInstanceRuntime{}
		p.states[instanceID] = cur
	}
	cur.actionSchemas = schemas
}

func (p *pluginRuntime) getPollAt(instanceID string) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cur, ok := p.states[instanceID]; ok {
		return cur.pollAt
	}
	return time.Time{}
}

func (p *pluginRuntime) setPollAt(instanceID string, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur, ok := p.states[instanceID]
	if !ok {
		cur = &pluginInstanceRuntime{}
		p.states[instanceID] = cur
	}
	cur.pollAt = at
}

func (p *pluginRuntime) invalidate(instanceID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.states, instanceID)
}

func (p *pluginRuntime) getMCPTools(instanceID, hash string) ([]plugin.MCPTool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur, ok := p.states[instanceID]
	if !ok || cur.mcpToolsHash != hash || cur.mcpTools == nil {
		return nil, false
	}
	return slices.Clone(cur.mcpTools), true
}

func (p *pluginRuntime) setMCPTools(instanceID, hash string, tools []plugin.MCPTool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur, ok := p.states[instanceID]
	if !ok {
		cur = &pluginInstanceRuntime{}
		p.states[instanceID] = cur
	}
	cur.mcpTools = slices.Clone(tools)
	cur.mcpToolsHash = hash
}

func (s *Server) runPluginChipLoop(ctx context.Context) {
	ticker := time.NewTicker(pluginChipTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.refreshDuePluginChips(ctx)
		}
	}
}

func (s *Server) refreshDuePluginChips(ctx context.Context) {
	if s.db == nil || s.exec == nil {
		return
	}
	instances, err := s.db.ListPluginInstances(ctx, 0)
	if err != nil || len(instances) == 0 {
		return
	}
	sem := make(chan struct{}, pluginChipConcurrency)
	var wg sync.WaitGroup
	for _, inst := range instances {
		m, err := parseStoredManifest(inst.Manifest)
		if err != nil || m.Chip == nil || m.Chip.Refresh == nil || m.Chip.Refresh.EveryMin <= 0 {
			continue
		}
		if !plugin.SupportsAPIVersion(inst.APIVersion, plugin.CurrentAPIVersion) {
			continue
		}
		rt := s.pluginRT().get(inst.ID)
		every := time.Duration(m.Chip.Refresh.EveryMin) * time.Minute
		if !rt.chipAt.IsZero() && time.Since(rt.chipAt) < every {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(row store.PluginInstance, manifest *plugin.Manifest) {
			defer wg.Done()
			defer func() { <-sem }()
			callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			_, _, _ = s.fetchPluginChip(callCtx, row, manifest)
		}(inst, m)
	}
	wg.Wait()
}

func (s *Server) pluginReady(w http.ResponseWriter, needExec bool) bool {
	if s.db == nil {
		writePluginError(w, http.StatusServiceUnavailable, pluginErrUnavailable, "plugins are unavailable: the database is not configured", nil, nil, nil)
		return false
	}
	if needExec && s.exec == nil {
		writePluginError(w, http.StatusServiceUnavailable, pluginErrUnavailable, "plugins are unavailable: the executor is not configured", nil, nil, nil)
		return false
	}
	return true
}

func writePluginError(w http.ResponseWriter, status int, code, message string, fields []plugin.FieldError, missing []string, instStatus *PluginInstanceStatus) {
	writeStatusJSON(w, status, PluginErrorResponse{
		Error:          message,
		Code:           code,
		Fields:         fields,
		MissingSecrets: missing,
		Status:         instStatus,
	})
}

func statusCodeForPluginErr(code string) int {
	switch code {
	case pluginErrNotFound:
		return http.StatusNotFound
	case pluginErrConflict, pluginErrHashMismatch:
		return http.StatusConflict
	case pluginErrNeedsSecret, pluginErrNeedsUpdate:
		return http.StatusUnprocessableEntity
	case pluginErrTimeout:
		return http.StatusGatewayTimeout
	case pluginErrUnavailable:
		return http.StatusServiceUnavailable
	case pluginErrInvalidSettings, pluginErrConfirmRequired, pluginErrBadRequest:
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

func writeMappedPluginErr(w http.ResponseWriter, err error, instStatus *PluginInstanceStatus) {
	var pe *action.PluginError
	if errors.As(err, &pe) && pe != nil {
		writePluginError(w, statusCodeForPluginErr(pe.Code), pe.Code, pe.Message, nil, pe.MissingSecrets, instStatus)
		return
	}
	var verr *plugin.ValidationError
	if errors.As(err, &verr) && verr != nil {
		writePluginError(w, http.StatusBadGateway, pluginErrInvalidResponse, verr.Error(), verr.Fields, nil, instStatus)
		return
	}
	switch {
	case errors.Is(err, action.ErrUnavailable):
		writePluginError(w, http.StatusServiceUnavailable, pluginErrUnavailable, err.Error(), nil, nil, instStatus)
	case errors.Is(err, store.ErrNotFound):
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, err.Error(), nil, nil, instStatus)
	case errors.Is(err, store.ErrConflict):
		writePluginError(w, http.StatusConflict, pluginErrConflict, err.Error(), nil, nil, instStatus)
	case errors.Is(err, context.DeadlineExceeded):
		writePluginError(w, http.StatusGatewayTimeout, pluginErrTimeout, "plugin request timed out", nil, nil, instStatus)
	default:
		writePluginError(w, http.StatusBadGateway, pluginErrToolError, err.Error(), nil, nil, instStatus)
	}
}

func decodePluginJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, pluginBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid request body: "+err.Error(), nil, nil, nil)
		return false
	}
	return true
}

func parseStoredManifest(raw json.RawMessage) (*plugin.Manifest, error) {
	var m plugin.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func parseStoredIcons(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func formatTimeRFC3339(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func versionSummary(v store.PluginVersion) PluginVersionSummary {
	out := PluginVersionSummary{
		ID:           v.ID,
		PluginID:     v.PluginID,
		Version:      v.Version,
		APIVersion:   v.APIVersion,
		APISupported: plugin.SupportsAPIVersion(v.APIVersion, plugin.CurrentAPIVersion),
		Hash:         v.Hash,
		SourcePath:   v.SourcePath,
		Status:       v.Status,
		CreatedAt:    formatTimeRFC3339(v.CreatedAt),
		DecidedBy:    v.DecidedBy,
	}
	if v.DecidedAt != nil {
		out.DecidedAt = formatTimeRFC3339(*v.DecidedAt)
	}
	return out
}

func versionDetail(v store.PluginVersion, m *plugin.Manifest) PluginVersionDetail {
	rawIcons := parseStoredIcons(v.Icons)
	iconURL := ""
	if _, ok := rawIcons[""]; ok {
		iconURL = fmt.Sprintf("/api/plugins/icons/%s?version=%d", url.PathEscape(v.PluginID), v.ID)
	}
	icons := map[string]string{}
	for k := range rawIcons {
		if k == "" {
			continue
		}
		icons[k] = fmt.Sprintf("/api/plugins/icons/%s/%s?version=%d", url.PathEscape(v.PluginID), url.PathEscape(k), v.ID)
	}
	return PluginVersionDetail{
		ID:           v.ID,
		PluginID:     v.PluginID,
		Version:      v.Version,
		APIVersion:   v.APIVersion,
		APISupported: plugin.SupportsAPIVersion(v.APIVersion, plugin.CurrentAPIVersion),
		Hash:         v.Hash,
		SourcePath:   v.SourcePath,
		Status:       v.Status,
		CreatedAt:    formatTimeRFC3339(v.CreatedAt),
		DecidedAt:    versionSummary(v).DecidedAt,
		DecidedBy:    v.DecidedBy,
		IconURL:      iconURL,
		Icons:        icons,
		Manifest:     *m,
	}
}

func (s *Server) pluginActor(r *http.Request) string {
	return s.deviceName(r)
}

func (s *Server) apiPlugins(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, false) {
		return
	}
	ctx := r.Context()
	plugins, err := s.db.ListPlugins(ctx)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	versions, err := s.db.PluginVersions(ctx, "")
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	instances, err := s.db.ListPluginInstances(ctx, 0)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	byPlugin := map[string][]PluginVersionSummary{}
	for _, v := range versions {
		byPlugin[v.PluginID] = append(byPlugin[v.PluginID], versionSummary(v))
	}
	instCounts := map[string]int{}
	for _, inst := range instances {
		instCounts[inst.PluginID]++
	}
	out := make([]PluginSummary, 0, len(plugins))
	for _, p := range plugins {
		vlist := byPlugin[p.ID]
		if vlist == nil {
			vlist = []PluginVersionSummary{}
		}
		var approved, pending *PluginVersionSummary
		for i := range vlist {
			vs := vlist[i]
			if p.ApprovedVersionID != nil && vs.ID == *p.ApprovedVersionID {
				cp := vs
				approved = &cp
			}
			if pending == nil && vs.Status == store.PluginVersionPending {
				cp := vs
				pending = &cp
			}
		}
		out = append(out, PluginSummary{
			ID:              p.ID,
			Name:            p.Name,
			SourcePath:      p.SourcePath,
			ApprovedVersion: approved,
			PendingVersion:  pending,
			Versions:        vlist,
			InstanceCount:   instCounts[p.ID],
			CreatedAt:       formatTimeRFC3339(p.CreatedAt),
			UpdatedAt:       formatTimeRFC3339(p.UpdatedAt),
		})
	}
	writeJSON(w, PluginListResponse{Plugins: out})
}

func (s *Server) apiPluginInstall(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	var req PluginInstallRequest
	if !decodePluginJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	srcPath := strings.TrimSpace(req.Path)
	if srcPath == "" && strings.TrimSpace(req.PluginID) != "" {
		existing, err := s.db.PluginByID(ctx, strings.TrimSpace(req.PluginID))
		if err != nil {
			writeMappedPluginErr(w, err, nil)
			return
		}
		srcPath = existing.SourcePath
	}
	if srcPath == "" {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "provide a plugin path or pluginId", nil, nil, nil)
		return
	}
	insp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpInspect,
		SourcePath: srcPath,
	})
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := plugin.ParseManifest(insp.Manifest)
	if err != nil {
		var verr *plugin.ValidationError
		if errors.As(err, &verr) {
			writePluginError(w, http.StatusBadGateway, pluginErrInvalidManifest, verr.Error(), verr.Fields, nil, nil)
			return
		}
		code := pluginErrInvalidManifest
		if errors.Is(err, plugin.ErrUnsupportedAPIVersion) {
			code = pluginErrNeedsUpdate
		}
		writePluginError(w, http.StatusBadGateway, code, err.Error(), nil, nil, nil)
		return
	}
	iconsRaw, _ := json.Marshal(insp.Icons)
	ver, err := s.db.InstallPluginVersion(ctx, store.PluginInstallParams{
		PluginID:   m.ID,
		Name:       m.Name,
		SourcePath: insp.SourcePath,
		Hash:       insp.Hash,
		Version:    m.Version,
		APIVersion: m.APIVersion,
		Manifest:   insp.Manifest,
		Icons:      iconsRaw,
	})
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	var approved *store.PluginVersion
	var approvedM *plugin.Manifest
	if p, err := s.db.PluginByID(ctx, m.ID); err == nil && p.ApprovedVersionID != nil {
		if av, err := s.db.PluginVersionByID(ctx, *p.ApprovedVersionID); err == nil {
			if am, err := parseStoredManifest(av.Manifest); err == nil {
				approved, approvedM = &av, am
			}
		}
	}
	writeStatusJSON(w, http.StatusCreated, PluginReviewResponse{
		Version: versionDetail(ver, m),
		Review:  buildPluginReview(ver, m, approved, approvedM),
	})
}

func (s *Server) apiPluginVersion(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, false) {
		return
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin version id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	ver, err := s.db.PluginVersionByID(ctx, id)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(ver.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	var approved *store.PluginVersion
	var approvedM *plugin.Manifest
	if p, err := s.db.PluginByID(ctx, ver.PluginID); err == nil && p.ApprovedVersionID != nil && *p.ApprovedVersionID != ver.ID {
		if av, err := s.db.PluginVersionByID(ctx, *p.ApprovedVersionID); err == nil {
			if am, err := parseStoredManifest(av.Manifest); err == nil {
				approved, approvedM = &av, am
			}
		}
	}
	writeJSON(w, PluginReviewResponse{
		Version: versionDetail(ver, m),
		Review:  buildPluginReview(ver, m, approved, approvedM),
	})
}

func (s *Server) apiPluginApprove(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin version id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	ver, err := s.db.PluginVersionByID(ctx, id)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	if ver.Status != store.PluginVersionPending {
		writePluginError(w, http.StatusConflict, pluginErrConflict, fmt.Sprintf("plugin version %d is %s, not pending", ver.ID, ver.Status), nil, nil, nil)
		return
	}
	if !plugin.SupportsAPIVersion(ver.APIVersion, plugin.CurrentAPIVersion) {
		writePluginError(w, http.StatusUnprocessableEntity, pluginErrNeedsUpdate,
			fmt.Sprintf("plugin requires apiVersion %d, which this panel does not support", ver.APIVersion), nil, nil, nil)
		return
	}
	// Copy and re-verify the directory hash on the host before flipping the DB state.
	if _, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpApprove,
		PluginID:   ver.PluginID,
		Hash:       ver.Hash,
		SourcePath: ver.SourcePath,
	}); err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	approved, updated, err := s.db.ApprovePluginVersion(ctx, id, s.pluginActor(r))
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	for _, instID := range updated {
		_, _ = s.exec.PluginOp(ctx, action.PluginOpRequest{
			Op:         action.PluginOpInstanceStop,
			InstanceID: instID,
		})
		s.pluginRT().invalidate(instID)
	}
	m, err := parseStoredManifest(approved.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	log.Printf("%s: approved plugin %s %s (%s)", auth.ClientIP(r), approved.PluginID, approved.Version, approved.Hash[:12])
	writeJSON(w, PluginApproveResponse{
		Version:          versionDetail(approved, m),
		UpdatedInstances: updated,
	})
}

func (s *Server) apiPluginReject(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, false) {
		return
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin version id", nil, nil, nil)
		return
	}
	ver, err := s.db.RejectPluginVersion(r.Context(), id, s.pluginActor(r))
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(ver.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	writeJSON(w, PluginRejectResponse{Version: versionDetail(ver, m)})
}

func (s *Server) apiPluginDelete(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	pluginID := r.PathValue("id")
	if !action.PluginIDValid(pluginID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	if err := s.db.DeletePlugin(ctx, pluginID); err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	if _, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:       action.PluginOpUninstall,
		PluginID: pluginID,
	}); err != nil {
		log.Printf("plugin uninstall %s cleanup failed: %v", pluginID, err)
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) servePluginIcon(w http.ResponseWriter, r *http.Request, key string) {
	if !s.pluginReady(w, false) {
		return
	}
	pluginID := r.PathValue("id")
	if !action.PluginIDValid(pluginID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	if r.URL.Query().Get("dev") == "1" {
		if devs := s.activeDevInstances(ctx); len(devs) > 0 {
			for _, dev := range devs {
				if dev.PluginID != pluginID {
					continue
				}
				svg, ok := dev.Icons[key]
				if !ok || svg == "" {
					break
				}
				w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
				w.Header().Set("Content-Security-Policy", "sandbox")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.Header().Set("Cache-Control", "no-store")
				_, _ = w.Write([]byte(svg))
				return
			}
		}
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, "dev plugin icon not found", nil, nil, nil)
		return
	}
	var ver store.PluginVersion
	var err error
	if rawVer := r.URL.Query().Get("version"); rawVer != "" {
		vid, perr := strconv.Atoi(rawVer)
		if perr != nil || vid <= 0 {
			writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid version query parameter", nil, nil, nil)
			return
		}
		ver, err = s.db.PluginVersionByID(ctx, vid)
		if err != nil {
			writeMappedPluginErr(w, err, nil)
			return
		}
		if ver.PluginID != pluginID {
			writePluginError(w, http.StatusNotFound, pluginErrNotFound, "plugin version not found", nil, nil, nil)
			return
		}
	} else {
		p, perr := s.db.PluginByID(ctx, pluginID)
		if perr != nil {
			writeMappedPluginErr(w, perr, nil)
			return
		}
		if p.ApprovedVersionID == nil {
			writePluginError(w, http.StatusNotFound, pluginErrNotFound, "plugin has no approved version", nil, nil, nil)
			return
		}
		ver, err = s.db.PluginVersionByID(ctx, *p.ApprovedVersionID)
		if err != nil {
			writeMappedPluginErr(w, err, nil)
			return
		}
	}
	icons := parseStoredIcons(ver.Icons)
	svg, ok := icons[key]
	if !ok || svg == "" {
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, "plugin icon not found", nil, nil, nil)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write([]byte(svg))
}

func (s *Server) apiPluginIcon(w http.ResponseWriter, r *http.Request) {
	s.servePluginIcon(w, r, "")
}

func (s *Server) apiPluginNamedIcon(w http.ResponseWriter, r *http.Request) {
	s.servePluginIcon(w, r, r.PathValue("key"))
}

func (s *Server) buildPluginInstanceView(ctx context.Context, row store.PluginInstance, pendingMap map[string]*PluginVersionSummary, devicePrefs *notify.Prefs) (PluginInstance, *plugin.Manifest, error) {
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		return PluginInstance{}, nil, err
	}
	var secretMeta []action.PluginSecretMeta
	if s.exec != nil && len(m.Secrets) > 0 {
		if resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
			Op:         action.PluginOpSecretsList,
			InstanceID: row.ID,
		}); err == nil {
			secretMeta = resp.Secrets
		}
	}
	secretStatuses, missing := computeSecretStatuses(m, secretMeta)

	rawIcons := parseStoredIcons(row.Icons)
	_, hasIcon := rawIcons[""]
	iconURL := ""
	if hasIcon {
		iconURL = fmt.Sprintf("/api/plugins/icons/%s?version=%d", url.PathEscape(row.PluginID), row.VersionID)
	}
	icons := map[string]string{}
	for k := range rawIcons {
		if k == "" {
			continue
		}
		icons[k] = fmt.Sprintf("/api/plugins/icons/%s/%s?version=%d", url.PathEscape(row.PluginID), url.PathEscape(k), row.VersionID)
	}

	settings := map[string]any{}
	if len(row.Settings) > 0 {
		_ = json.Unmarshal(row.Settings, &settings)
	}
	savedPolicy := map[string]string{}
	if len(row.ToolPolicy) > 0 {
		_ = json.Unmarshal(row.ToolPolicy, &savedPolicy)
	}
	savedPush := map[string]bool{}
	if len(row.PushPrefs) > 0 {
		_ = json.Unmarshal(row.PushPrefs, &savedPush)
	}

	rt := s.pluginRT().get(row.ID)
	st := effectiveInstanceStatus(row.APIVersion, missing, rt.status)

	views := m.Views
	if views == nil {
		views = []plugin.ViewSpec{}
	}
	pages := m.Pages
	if pages == nil {
		pages = []plugin.PageSpec{}
	}
	actions := m.Actions
	if actions == nil {
		actions = []plugin.ActionSpec{}
	}
	events := m.Events
	if events == nil {
		events = []plugin.EventSpec{}
	}
	settingsSchema := m.Settings
	if settingsSchema == nil {
		settingsSchema = map[string]any{}
	}
	chipRefreshMin := 0
	if m.Chip != nil && m.Chip.Refresh != nil {
		chipRefreshMin = m.Chip.Refresh.EveryMin
	}
	var pendingUpdate *PluginVersionSummary
	if pendingMap != nil {
		pendingUpdate = pendingMap[row.PluginID]
	}

	pushMap := effectivePushPrefs(m, savedPush)
	if devicePrefs != nil {
		for evID, on := range devicePrefs.Plugins[row.ID] {
			if _, ok := pushMap[evID]; ok {
				pushMap[evID] = on
			}
		}
	}

	return PluginInstance{
		ID:                  row.ID,
		PluginID:            row.PluginID,
		PluginName:          row.PluginName,
		Description:         m.Description,
		VersionID:           row.VersionID,
		Version:             row.Version,
		Hash:                row.Hash,
		APIVersion:          row.APIVersion,
		ProfileID:           row.ProfileID,
		ContourName:         row.ContourName,
		HasIcon:             hasIcon,
		IconURL:             iconURL,
		Icons:               icons,
		HasChip:             m.Chip != nil,
		ChipRefreshMin:      chipRefreshMin,
		Views:               views,
		Pages:               pages,
		Actions:             actions,
		Events:              events,
		Secrets:             secretStatuses,
		SettingsSchema:      settingsSchema,
		Settings:            settings,
		NetworkFromSettings: m.NetworkSettingFields(),
		NetworkHosts:        m.NetworkSettingHosts(settings),
		ExposeToAgents:      row.ExposeToAgents,
		ToolPolicy:          effectiveToolPolicy(m, savedPolicy),
		PushPrefs:           pushMap,
		Status:              st,
		Chip:                rt.chip,
		PendingUpdate:       pendingUpdate,
		CreatedAt:           formatTimeRFC3339(row.CreatedAt),
		UpdatedAt:           formatTimeRFC3339(row.UpdatedAt),
	}, m, nil
}

func computeSecretStatuses(m *plugin.Manifest, meta []action.PluginSecretMeta) ([]PluginSecretStatus, []string) {
	byID := map[string]action.PluginSecretMeta{}
	for _, s := range meta {
		byID[s.ID] = s
	}
	statuses := make([]PluginSecretStatus, 0, len(m.Secrets))
	missing := []string{}
	for _, spec := range m.Secrets {
		item, ok := byID[spec.ID]
		isSet := ok && item.Bytes > 0
		if spec.Required && !isSet {
			missing = append(missing, spec.ID)
		}
		statuses = append(statuses, PluginSecretStatus{
			ID:        spec.ID,
			Title:     spec.Title,
			Hint:      spec.Hint,
			Required:  spec.Required,
			Set:       isSet,
			UpdatedAt: item.At,
		})
	}
	slices.Sort(missing)
	return statuses, missing
}

func effectiveInstanceStatus(apiVersion int, missingSecrets []string, cached PluginInstanceStatus) PluginInstanceStatus {
	now := formatTimeRFC3339(time.Now())
	if !plugin.SupportsAPIVersion(apiVersion, plugin.CurrentAPIVersion) {
		return PluginInstanceStatus{
			State:          pluginStateNeedsUpdate,
			Code:           pluginErrNeedsUpdate,
			Message:        fmt.Sprintf("plugin requires apiVersion %d, panel supports %d", apiVersion, plugin.CurrentAPIVersion),
			MissingSecrets: []string{},
			CheckedAt:      now,
		}
	}
	if len(missingSecrets) > 0 {
		return PluginInstanceStatus{
			State:          pluginStateNeedsSecret,
			Code:           pluginErrNeedsSecret,
			Message:        fmt.Sprintf("required secret(s) not set: %s", strings.Join(missingSecrets, ", ")),
			MissingSecrets: missingSecrets,
			CheckedAt:      now,
		}
	}
	if cached.MissingSecrets == nil {
		cached.MissingSecrets = []string{}
	}
	if cached.State == "" || cached.State == pluginStateNeedsSecret || cached.State == pluginStateNeedsUpdate {
		return PluginInstanceStatus{
			State:          pluginStateIdle,
			MissingSecrets: []string{},
		}
	}
	return cached
}

func (s *Server) pendingUpdatesByPlugin(ctx context.Context) map[string]*PluginVersionSummary {
	versions, err := s.db.PluginVersions(ctx, "")
	if err != nil {
		return nil
	}
	out := map[string]*PluginVersionSummary{}
	for _, v := range versions {
		if v.Status == store.PluginVersionPending {
			if _, exists := out[v.PluginID]; !exists {
				sum := versionSummary(v)
				out[v.PluginID] = &sum
			}
		}
	}
	return out
}

func (s *Server) apiPluginInstances(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, false) {
		return
	}
	profileID := 0
	if raw := r.URL.Query().Get("profileId"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid profileId", nil, nil, nil)
			return
		}
		profileID = id
	}
	ctx := r.Context()
	rows, err := s.db.ListPluginInstances(ctx, profileID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	pendingMap := s.pendingUpdatesByPlugin(ctx)
	if r.URL.Query().Get("refresh") == "1" && s.exec != nil {
		sem := make(chan struct{}, pluginChipConcurrency)
		var wg sync.WaitGroup
		for _, row := range rows {
			m, err := parseStoredManifest(row.Manifest)
			if err != nil || m.Chip == nil || !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(inst store.PluginInstance, manifest *plugin.Manifest) {
				defer wg.Done()
				defer func() { <-sem }()
				_, _, _ = s.fetchPluginChip(ctx, inst, manifest)
			}(row, m)
		}
		wg.Wait()
	}
	var devPrefs *notify.Prefs
	if device := s.requestDevice(r); device > 0 {
		p := s.devicePushPrefs(ctx, device)
		devPrefs = &p
	}
	out := make([]PluginInstance, 0, len(rows))
	seenIDs := map[string]bool{}
	for _, row := range rows {
		inst, _, err := s.buildPluginInstanceView(ctx, row, pendingMap, devPrefs)
		if err != nil {
			writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
			return
		}
		seenIDs[inst.ID] = true
		out = append(out, inst)
	}
	if devRows := s.devInstanceRows(ctx, profileID, rows); len(devRows) > 0 {
		for _, dr := range devRows {
			if seenIDs[dr.row.ID] {
				for i := range out {
					if out[i].ID == dr.row.ID {
						inst, _, err := s.buildPluginInstanceView(ctx, dr.row, nil, devPrefs)
						if err == nil {
							attachDevOverlay(&inst, dr.dev)
							out[i] = inst
						}
						break
					}
				}
				continue
			}
			inst, _, err := s.buildPluginInstanceView(ctx, dr.row, nil, devPrefs)
			if err != nil {
				continue
			}
			attachDevOverlay(&inst, dr.dev)
			out = append(out, inst)
		}
	}
	writeJSON(w, PluginInstancesResponse{Instances: out})
}

type devInstanceRow struct {
	row store.PluginInstance
	dev *action.PluginDevInfo
}

func (s *Server) activeDevInstances(ctx context.Context) []action.PluginDevInfo {
	if s.exec == nil {
		return nil
	}
	resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{Op: action.PluginOpDevList})
	if err != nil || resp == nil {
		return nil
	}
	return resp.DevPlugins
}

func matchDevProfile(profiles []store.Profile, contour string) (store.Profile, bool) {
	want := strings.ToLower(strings.TrimSpace(contour))
	if want == "" {
		return store.Profile{}, false
	}
	for _, p := range profiles {
		if strings.ToLower(strings.TrimSpace(p.Name)) == want || strconv.Itoa(p.ID) == want || pluginContourSlug(p.Name, p.ID) == want {
			return p, true
		}
	}
	return store.Profile{}, false
}

func pluginContourSlug(name string, profileID int) string {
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

func synthesizeDevRow(dev action.PluginDevInfo, profileID int, contourName string, base *store.PluginInstance) (store.PluginInstance, bool) {
	m, err := plugin.ParseManifest(dev.Manifest)
	if err != nil {
		return store.PluginInstance{}, false
	}
	iconsRaw, _ := json.Marshal(dev.Icons)
	if len(iconsRaw) == 0 {
		iconsRaw = json.RawMessage(`{}`)
	}
	row := store.PluginInstance{
		ID:             dev.InstanceID,
		PluginID:       dev.PluginID,
		PluginName:     m.Name,
		Version:        m.Version,
		Hash:           dev.Hash,
		APIVersion:     m.APIVersion,
		Manifest:       dev.Manifest,
		Icons:          iconsRaw,
		ProfileID:      profileID,
		ContourName:    contourName,
		Settings:       json.RawMessage(`{}`),
		ExposeToAgents: true,
		ToolPolicy:     json.RawMessage(`{}`),
		PushPrefs:      json.RawMessage(`{}`),
	}
	if base != nil {
		row.Settings = base.Settings
		row.ExposeToAgents = base.ExposeToAgents
		row.ToolPolicy = base.ToolPolicy
		row.PushPrefs = base.PushPrefs
		row.CreatedAt = base.CreatedAt
		row.UpdatedAt = base.UpdatedAt
	}
	return row, true
}

func (s *Server) devInstanceRows(ctx context.Context, profileID int, dbRows []store.PluginInstance) []devInstanceRow {
	devs := s.activeDevInstances(ctx)
	if len(devs) == 0 {
		return nil
	}
	profiles, _ := s.db.Profiles(ctx)
	var out []devInstanceRow
	for i := range devs {
		dev := &devs[i]
		prof, matched := matchDevProfile(profiles, dev.Contour)
		if profileID > 0 && (!matched || prof.ID != profileID) {
			continue
		}
		var base *store.PluginInstance
		if matched {
			for j := range dbRows {
				if dbRows[j].PluginID == dev.PluginID && dbRows[j].ProfileID == prof.ID {
					base = &dbRows[j]
					break
				}
			}
		}
		contourName := dev.Contour
		pid := 0
		if matched {
			contourName = prof.Name
			pid = prof.ID
		}
		row, ok := synthesizeDevRow(*dev, pid, contourName, base)
		if !ok {
			continue
		}
		out = append(out, devInstanceRow{row: row, dev: dev})
	}
	return out
}

func (s *Server) resolvePluginInstance(ctx context.Context, instID string) (store.PluginInstance, *action.PluginDevInfo, error) {
	if devs := s.activeDevInstances(ctx); len(devs) > 0 {
		for i := range devs {
			if devs[i].InstanceID != instID {
				continue
			}
			dev := &devs[i]
			profiles, _ := s.db.Profiles(ctx)
			prof, matched := matchDevProfile(profiles, dev.Contour)
			var base *store.PluginInstance
			if matched {
				if dbRows, err := s.db.ListPluginInstances(ctx, prof.ID); err == nil {
					for j := range dbRows {
						if dbRows[j].PluginID == dev.PluginID {
							base = &dbRows[j]
							break
						}
					}
				}
			}
			contourName := dev.Contour
			pid := 0
			if matched {
				contourName = prof.Name
				pid = prof.ID
			}
			if row, ok := synthesizeDevRow(*dev, pid, contourName, base); ok {
				return row, dev, nil
			}
		}
	}
	row, err := s.db.PluginInstanceByID(ctx, instID)
	return row, nil, err
}

func attachDevOverlay(inst *PluginInstance, dev *action.PluginDevInfo) {
	if dev == nil {
		return
	}
	inst.Dev = true
	inst.ReloadedAt = dev.ReloadedAt
	inst.PendingUpdate = nil
	if inst.HasIcon {
		inst.IconURL = fmt.Sprintf("/api/plugins/icons/%s?dev=1", url.PathEscape(dev.PluginID))
	}
	for k := range inst.Icons {
		inst.Icons[k] = fmt.Sprintf("/api/plugins/icons/%s/%s?dev=1", url.PathEscape(dev.PluginID), url.PathEscape(k))
	}
}

func (s *Server) apiPluginInstanceCreate(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, false) {
		return
	}
	var req PluginCreateInstanceRequest
	if !decodePluginJSON(w, r, &req) {
		return
	}
	if !action.PluginIDValid(req.PluginID) || req.ProfileID <= 0 {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "valid pluginId and profileId are required", nil, nil, nil)
		return
	}
	ctx := r.Context()
	pl, err := s.db.PluginByID(ctx, req.PluginID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	if pl.ApprovedVersionID == nil {
		writePluginError(w, http.StatusConflict, pluginErrConflict, "plugin has no approved version", nil, nil, nil)
		return
	}
	ver, err := s.db.PluginVersionByID(ctx, *pl.ApprovedVersionID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(ver.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	if err := plugin.ValidateSettings(m, req.Settings); err != nil {
		var verr *plugin.ValidationError
		if errors.As(err, &verr) {
			writePluginError(w, http.StatusBadRequest, pluginErrInvalidSettings, verr.Error(), verr.Fields, nil, nil)
			return
		}
		writePluginError(w, http.StatusBadRequest, pluginErrInvalidSettings, err.Error(), nil, nil, nil)
		return
	}
	settingsRaw, _ := json.Marshal(req.Settings)
	expose := true
	if req.ExposeToAgents != nil {
		expose = *req.ExposeToAgents
	}
	row, err := s.db.CreatePluginInstance(ctx, req.PluginID, req.ProfileID, settingsRaw, expose)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	var devPrefs *notify.Prefs
	if device := s.requestDevice(r); device > 0 {
		p := s.devicePushPrefs(ctx, device)
		devPrefs = &p
	}
	inst, _, err := s.buildPluginInstanceView(ctx, row, s.pendingUpdatesByPlugin(ctx), devPrefs)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	writeStatusJSON(w, http.StatusCreated, PluginInstanceResponse{Instance: inst})
}

func (s *Server) apiPluginInstance(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, false) {
		return
	}
	instID := r.PathValue("id")
	if !action.PluginInstanceIDValid(instID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin instance id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	row, dev, err := s.resolvePluginInstance(ctx, instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	var pending map[string]*PluginVersionSummary
	if dev == nil {
		pending = s.pendingUpdatesByPlugin(ctx)
	}
	var devPrefs *notify.Prefs
	if device := s.requestDevice(r); device > 0 {
		p := s.devicePushPrefs(ctx, device)
		devPrefs = &p
	}
	inst, _, err := s.buildPluginInstanceView(ctx, row, pending, devPrefs)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	attachDevOverlay(&inst, dev)
	writeJSON(w, PluginInstanceResponse{Instance: inst})
}

func (s *Server) apiPluginInstanceUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, false) {
		return
	}
	instID := r.PathValue("id")
	if !action.PluginInstanceIDValid(instID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin instance id", nil, nil, nil)
		return
	}
	var req PluginUpdateInstanceRequest
	if !decodePluginJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	existing, err := s.db.PluginInstanceByID(ctx, instID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			if _, dev, derr := s.resolvePluginInstance(ctx, instID); derr == nil && dev != nil {
				writePluginError(w, http.StatusConflict, pluginErrConflict, "dev plugin instances are managed by aacpanel-exec plugin dev on the host", nil, nil, nil)
				return
			}
		}
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(existing.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	var patch store.PluginInstancePatch
	settingsChanged := false
	if req.Settings != nil {
		if err := plugin.ValidateSettings(m, *req.Settings); err != nil {
			var verr *plugin.ValidationError
			if errors.As(err, &verr) {
				writePluginError(w, http.StatusBadRequest, pluginErrInvalidSettings, verr.Error(), verr.Fields, nil, nil)
				return
			}
			writePluginError(w, http.StatusBadRequest, pluginErrInvalidSettings, err.Error(), nil, nil, nil)
			return
		}
		raw, _ := json.Marshal(*req.Settings)
		patch.Settings = raw
		settingsChanged = true
	}
	if req.ExposeToAgents != nil {
		patch.ExposeToAgents = req.ExposeToAgents
	}
	if req.ToolPolicy != nil {
		known := map[string]bool{}
		for _, t := range allManifestTools(m) {
			known[t.Tool] = true
		}
		for tool, pol := range *req.ToolPolicy {
			if !known[tool] {
				writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, fmt.Sprintf("unknown plugin tool %q", tool), nil, nil, nil)
				return
			}
			if !validPluginPolicy(pol) {
				writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, fmt.Sprintf("invalid policy %q for tool %q", pol, tool), nil, nil, nil)
				return
			}
		}
		raw, _ := json.Marshal(*req.ToolPolicy)
		patch.ToolPolicy = raw
	}
	device := s.requestDevice(r)
	var devPrefs *notify.Prefs
	hasInstancePatch := len(patch.Settings) > 0 || patch.ExposeToAgents != nil || len(patch.ToolPolicy) > 0
	if req.PushPrefs != nil {
		for evID := range *req.PushPrefs {
			if !m.HasEvent(evID) {
				writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, fmt.Sprintf("unknown plugin event %q", evID), nil, nil, nil)
				return
			}
		}
		if device > 0 {
			cur := s.devicePushPrefs(ctx, device)
			next := map[string]bool{}
			for evID, on := range cur.Plugins[instID] {
				next[evID] = on
			}
			for evID, on := range *req.PushPrefs {
				next[evID] = on
			}
			if cur.Plugins == nil {
				cur.Plugins = map[string]map[string]bool{}
			}
			cur.Plugins[instID] = next
			saved, err := s.saveDevicePushPrefs(ctx, device, cur)
			if err != nil {
				writeMappedPluginErr(w, err, nil)
				return
			}
			devPrefs = &saved
		} else {
			raw, _ := json.Marshal(*req.PushPrefs)
			patch.PushPrefs = raw
			hasInstancePatch = true
		}
	}
	updated := existing
	if hasInstancePatch {
		var err error
		updated, err = s.db.UpdatePluginInstance(ctx, instID, patch)
		if err != nil {
			writeMappedPluginErr(w, err, nil)
			return
		}
	}
	if settingsChanged && s.exec != nil {
		_, _ = s.exec.PluginOp(ctx, action.PluginOpRequest{
			Op:         action.PluginOpInstanceStop,
			InstanceID: instID,
		})
		s.pluginRT().invalidate(instID)
	}
	if devPrefs == nil && device > 0 {
		p := s.devicePushPrefs(ctx, device)
		devPrefs = &p
	}
	inst, _, err := s.buildPluginInstanceView(ctx, updated, s.pendingUpdatesByPlugin(ctx), devPrefs)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	writeJSON(w, PluginInstanceResponse{Instance: inst})
}

func (s *Server) apiPluginInstanceDelete(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	instID := r.PathValue("id")
	if !action.PluginInstanceIDValid(instID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin instance id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	if _, err := s.db.PluginInstanceByID(ctx, instID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			if _, dev, derr := s.resolvePluginInstance(ctx, instID); derr == nil && dev != nil {
				writePluginError(w, http.StatusConflict, pluginErrConflict, "dev plugin instances are managed by aacpanel-exec plugin dev on the host", nil, nil, nil)
				return
			}
		}
		writeMappedPluginErr(w, err, nil)
		return
	}
	if _, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpInstanceRemove,
		InstanceID: instID,
	}); err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	if err := s.db.DeletePluginInstance(ctx, instID); err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	s.pluginRT().invalidate(instID)
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) apiPluginSecretPut(w http.ResponseWriter, r *http.Request) {
	s.handlePluginSecretChange(w, r, true)
}

func (s *Server) apiPluginSecretDelete(w http.ResponseWriter, r *http.Request) {
	s.handlePluginSecretChange(w, r, false)
}

func (s *Server) handlePluginSecretChange(w http.ResponseWriter, r *http.Request, put bool) {
	if !s.pluginReady(w, true) {
		return
	}
	instID := r.PathValue("id")
	secretID := r.PathValue("secretId")
	if !action.PluginInstanceIDValid(instID) || !action.PluginIDValid(secretID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid instance or secret id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	row, _, err := s.resolvePluginInstance(ctx, instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	declared := false
	for _, spec := range m.Secrets {
		if spec.ID == secretID {
			declared = true
			break
		}
	}
	if !declared {
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, fmt.Sprintf("secret %q is not declared by plugin %q", secretID, m.ID), nil, nil, nil)
		return
	}
	op := action.PluginOpRequest{
		Op:         action.PluginOpSecretDrop,
		InstanceID: instID,
		SecretID:   secretID,
	}
	if put {
		var body PluginSecretPutRequest
		if !decodePluginJSON(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Value) == "" {
			writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "secret value must not be empty", nil, nil, nil)
			return
		}
		if len(body.Value) > action.SecretTextMax {
			writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, fmt.Sprintf("secret value exceeds %d bytes", action.SecretTextMax), nil, nil, nil)
			return
		}
		if strings.IndexByte(body.Value, 0) >= 0 {
			writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "secret value must not contain NUL bytes", nil, nil, nil)
			return
		}
		op.Op = action.PluginOpSecretPut
		op.SecretValue = body.Value
	}
	resp, err := s.exec.PluginOp(ctx, op)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	s.pluginRT().invalidate(instID)
	statuses, missing := computeSecretStatuses(m, resp.Secrets)
	var chosen PluginSecretStatus
	for _, st := range statuses {
		if st.ID == secretID {
			chosen = st
			break
		}
	}
	instStatus := effectiveInstanceStatus(row.APIVersion, missing, PluginInstanceStatus{State: pluginStateIdle, MissingSecrets: []string{}})
	writeJSON(w, PluginSecretResponse{
		Secret: chosen,
		Status: instStatus,
	})
}

func (s *Server) buildPluginContext(ctx context.Context, profileID int, contourName string) *action.PluginContext {
	pctx := &action.PluginContext{
		ContourID:   profileID,
		ContourName: contourName,
		Projects:    []action.PluginProjectInfo{},
		Sessions:    []action.PluginSessionInfo{},
	}
	projectRoots := []string{}
	var configDir string
	if s.db != nil {
		if profiles, err := s.db.Profiles(ctx); err == nil {
			for _, pr := range profiles {
				if pr.ID != profileID {
					continue
				}
				configDir = pr.ConfigDir
				for _, g := range pr.Groups {
					for _, proj := range g.Projects {
						pctx.Projects = append(pctx.Projects, action.PluginProjectInfo{
							ID:   proj.ID,
							Name: proj.Name,
							Path: proj.Path,
						})
						projectRoots = append(projectRoots, strings.TrimRight(proj.Path, "/"))
					}
				}
				break
			}
		}
	}
	if s.host != nil {
		for _, ls := range s.host.AllLiveSessions() {
			match := false
			switch {
			case ls.Profile != "" && ls.Profile == contourName:
				match = true
			case configDir != "" && ls.ConfigDir == configDir:
				match = true
			default:
				cleanCWD := strings.TrimRight(ls.CWD, "/")
				for _, root := range projectRoots {
					if root != "" && (cleanCWD == root || strings.HasPrefix(cleanCWD, root+"/")) {
						match = true
						break
					}
				}
			}
			if !match {
				continue
			}
			pctx.Sessions = append(pctx.Sessions, action.PluginSessionInfo{
				Name:   ls.Name,
				CWD:    ls.CWD,
				Branch: ls.Branch,
				Agent:  ls.Agent,
			})
		}
	}
	return pctx
}

func (s *Server) recordPluginErrorStatus(instanceID string, err error) PluginInstanceStatus {
	now := formatTimeRFC3339(time.Now())
	st := PluginInstanceStatus{
		State:          pluginStateError,
		Code:           pluginErrToolError,
		Message:        err.Error(),
		MissingSecrets: []string{},
		CheckedAt:      now,
	}
	var pe *action.PluginError
	var verr *plugin.ValidationError
	switch {
	case errors.As(err, &pe) && pe != nil:
		st.Code = pe.Code
		st.Message = pe.Message
		if len(pe.MissingSecrets) > 0 {
			st.MissingSecrets = slices.Clone(pe.MissingSecrets)
		}
		if pe.Code == pluginErrNeedsSecret {
			st.State = pluginStateNeedsSecret
		} else if pe.Code == pluginErrNeedsUpdate {
			st.State = pluginStateNeedsUpdate
		}
	case errors.As(err, &verr) && verr != nil:
		st.Code = pluginErrInvalidResponse
		st.Message = verr.Error()
	case errors.Is(err, context.DeadlineExceeded):
		st.Code = pluginErrTimeout
		st.Message = "plugin request timed out"
	case errors.Is(err, action.ErrUnavailable):
		st.Code = pluginErrUnavailable
	}
	s.pluginRT().setStatus(instanceID, st)
	return st
}

func (s *Server) fetchPluginChip(ctx context.Context, row store.PluginInstance, m *plugin.Manifest) (*PluginChipData, PluginInstanceStatus, error) {
	if !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
		st := effectiveInstanceStatus(row.APIVersion, nil, PluginInstanceStatus{})
		s.pluginRT().setStatus(row.ID, st)
		return nil, st, &action.PluginError{Code: pluginErrNeedsUpdate, Message: st.Message}
	}
	rt := s.pluginRT()
	rt.mu.Lock()
	if f, ok := rt.inFlight[row.ID]; ok {
		rt.mu.Unlock()
		select {
		case <-f.done:
			return f.chip, f.st, f.err
		case <-ctx.Done():
			return nil, rt.get(row.ID).status, ctx.Err()
		}
	}
	flight := &pluginChipFlight{done: make(chan struct{})}
	rt.inFlight[row.ID] = flight
	rt.mu.Unlock()

	defer func() {
		rt.mu.Lock()
		delete(rt.inFlight, row.ID)
		close(flight.done)
		rt.mu.Unlock()
	}()

	pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)
	resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpView,
		InstanceID: row.ID,
		PluginID:   row.PluginID,
		Hash:       row.Hash,
		Tool:       m.Chip.Tool,
		Settings:   row.Settings,
		Context:    pctx,
	})
	if err != nil {
		st := s.recordPluginErrorStatus(row.ID, err)
		flight.st, flight.err = st, err
		return nil, st, err
	}
	var tr plugin.ToolCallResult
	if err := json.Unmarshal(resp.ToolResult, &tr); err != nil {
		st := s.recordPluginErrorStatus(row.ID, err)
		flight.st, flight.err = st, err
		return nil, st, err
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindChip, tr.StructuredContent); err != nil {
		st := s.recordPluginErrorStatus(row.ID, err)
		flight.st, flight.err = st, err
		return nil, st, err
	}
	var payload struct {
		Tone     string              `json:"tone"`
		Segments []PluginChipSegment `json:"segments"`
	}
	if err := json.Unmarshal(tr.StructuredContent, &payload); err != nil {
		st := s.recordPluginErrorStatus(row.ID, err)
		flight.st, flight.err = st, err
		return nil, st, err
	}
	if payload.Segments == nil {
		payload.Segments = []PluginChipSegment{}
	}
	now := formatTimeRFC3339(time.Now())
	chip := &PluginChipData{
		Tone:      payload.Tone,
		Segments:  payload.Segments,
		UpdatedAt: now,
	}
	st := PluginInstanceStatus{
		State:          pluginStateOK,
		MissingSecrets: []string{},
		CheckedAt:      now,
	}
	rt.setChip(row.ID, chip, st)
	flight.chip, flight.st = chip, st
	return chip, st, nil
}

func (s *Server) apiPluginChip(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, false) {
		return
	}
	instID := r.PathValue("id")
	if !action.PluginInstanceIDValid(instID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin instance id", nil, nil, nil)
		return
	}
	row, dev, err := s.resolvePluginInstance(r.Context(), instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	inst, _, err := s.buildPluginInstanceView(r.Context(), row, nil, nil)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	attachDevOverlay(&inst, dev)
	writeJSON(w, PluginChipResponse{Chip: inst.Chip, Status: inst.Status})
}

func (s *Server) apiPluginChipRefresh(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	instID := r.PathValue("id")
	if !action.PluginInstanceIDValid(instID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin instance id", nil, nil, nil)
		return
	}
	row, _, err := s.resolvePluginInstance(r.Context(), instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	if m.Chip == nil {
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, "plugin declares no chip tool", nil, nil, nil)
		return
	}
	chip, st, err := s.fetchPluginChip(r.Context(), row, m)
	if err != nil {
		writeMappedPluginErr(w, err, &st)
		return
	}
	writeJSON(w, PluginChipResponse{Chip: chip, Status: st})
}

func (s *Server) apiPluginView(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	instID := r.PathValue("id")
	viewID := r.PathValue("viewId")
	if !action.PluginInstanceIDValid(instID) || !action.PluginIDValid(viewID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid instance or view id", nil, nil, nil)
		return
	}
	args := map[string]any{}
	if r.Method == http.MethodPost {
		var body PluginViewRequest
		if !decodePluginJSON(w, r, &body) {
			return
		}
		if body.Args != nil {
			args = body.Args
		}
	} else {
		for k, vals := range r.URL.Query() {
			if len(vals) > 0 {
				args[k] = vals[0]
			}
		}
	}
	ctx := r.Context()
	row, _, err := s.resolvePluginInstance(ctx, instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	if !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
		st := effectiveInstanceStatus(row.APIVersion, nil, PluginInstanceStatus{})
		s.pluginRT().setStatus(instID, st)
		writePluginError(w, http.StatusUnprocessableEntity, pluginErrNeedsUpdate, st.Message, nil, nil, &st)
		return
	}
	viewSpec, ok := m.ViewByID(viewID)
	if !ok {
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, fmt.Sprintf("view %q not found in plugin %q", viewID, m.ID), nil, nil, nil)
		return
	}
	pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)
	resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpView,
		InstanceID: row.ID,
		PluginID:   row.PluginID,
		Hash:       row.Hash,
		Tool:       viewSpec.Tool,
		Args:       args,
		Settings:   row.Settings,
		Context:    pctx,
	})
	if err != nil {
		st := s.recordPluginErrorStatus(instID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	var tr plugin.ToolCallResult
	if err := json.Unmarshal(resp.ToolResult, &tr); err != nil {
		st := s.recordPluginErrorStatus(instID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	if err := plugin.ValidateViewForManifest(m, viewSpec.Kind, tr.StructuredContent); err != nil {
		st := s.recordPluginErrorStatus(instID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	actionSchemas := map[string]map[string]any{}
	if len(resp.Tools) > 0 {
		var tools []plugin.MCPTool
		if json.Unmarshal(resp.Tools, &tools) == nil {
			for _, t := range tools {
				if m.HasAction(t.Name) {
					sch := t.InputSchema
					if sch == nil {
						sch = map[string]any{"type": "object", "properties": map[string]any{}}
					}
					actionSchemas[t.Name] = sch
				}
			}
			s.pluginRT().setActionSchemas(instID, actionSchemas)
		}
	}
	now := formatTimeRFC3339(time.Now())
	st := PluginInstanceStatus{
		State:          pluginStateOK,
		MissingSecrets: []string{},
		CheckedAt:      now,
	}
	s.pluginRT().setStatus(instID, st)
	writeJSON(w, PluginViewResponse{
		ViewID:        viewSpec.ID,
		Kind:          viewSpec.Kind,
		Data:          tr.StructuredContent,
		ActionSchemas: actionSchemas,
		Status:        st,
		FetchedAt:     now,
	})
}

func (s *Server) apiPluginSettingOptions(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	instID := r.PathValue("id")
	field := r.PathValue("field")
	if !action.PluginInstanceIDValid(instID) || field == "" || len(field) > 128 {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid instance id or setting field name", nil, nil, nil)
		return
	}
	ctx := r.Context()
	row, _, err := s.resolvePluginInstance(ctx, instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	if !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
		st := effectiveInstanceStatus(row.APIVersion, nil, PluginInstanceStatus{})
		s.pluginRT().setStatus(instID, st)
		writePluginError(w, http.StatusUnprocessableEntity, pluginErrNeedsUpdate, st.Message, nil, nil, &st)
		return
	}
	optSpec, ok := m.SettingsOption(field)
	if !ok {
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, fmt.Sprintf("setting %q has no x-options in plugin %q", field, m.ID), nil, nil, nil)
		return
	}
	s.writePluginOptions(ctx, w, row, optSpec.Tool, map[string]any{}, !optSpec.Secrets)
}

// apiPluginFilterValues suggests values for one filter field of a view. It
// calls only the tool the manifest declares on that view as filterValues,
// passing {view, field, query}, and answers in the settings options shape.
func (s *Server) apiPluginFilterValues(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	instID := r.PathValue("id")
	viewID := r.PathValue("viewId")
	if !action.PluginInstanceIDValid(instID) || !action.PluginIDValid(viewID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid instance or view id", nil, nil, nil)
		return
	}
	field := r.URL.Query().Get("field")
	query := r.URL.Query().Get("q")
	if field == "" || len(field) > 128 || len(query) > 200 {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "filter values take a field of up to 128 bytes and a query of up to 200", nil, nil, nil)
		return
	}
	ctx := r.Context()
	row, _, err := s.resolvePluginInstance(ctx, instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	if !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
		st := effectiveInstanceStatus(row.APIVersion, nil, PluginInstanceStatus{})
		s.pluginRT().setStatus(instID, st)
		writePluginError(w, http.StatusUnprocessableEntity, pluginErrNeedsUpdate, st.Message, nil, nil, &st)
		return
	}
	viewSpec, ok := m.ViewByID(viewID)
	if !ok {
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, fmt.Sprintf("view %q not found in plugin %q", viewID, m.ID), nil, nil, nil)
		return
	}
	if viewSpec.FilterValues == "" {
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, fmt.Sprintf("view %q of plugin %q declares no filterValues tool", viewID, m.ID), nil, nil, nil)
		return
	}
	s.writePluginOptions(ctx, w, row, viewSpec.FilterValues, map[string]any{"view": viewID, "field": field, "query": query}, false)
}

// writePluginOptions calls a read-only tool of the instance that answers in
// options.schema.json and writes its {options, note}, recording the instance
// status as a view call does.
func (s *Server) writePluginOptions(ctx context.Context, w http.ResponseWriter, row store.PluginInstance, tool string, args map[string]any, allowMissingSecrets bool) {
	pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)
	resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:                  action.PluginOpView,
		InstanceID:          row.ID,
		PluginID:            row.PluginID,
		Hash:                row.Hash,
		Tool:                tool,
		Args:                args,
		Settings:            row.Settings,
		Context:             pctx,
		AllowMissingSecrets: allowMissingSecrets,
	})
	if err != nil {
		st := s.recordPluginErrorStatus(row.ID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	var tr plugin.ToolCallResult
	if err := json.Unmarshal(resp.ToolResult, &tr); err != nil {
		st := s.recordPluginErrorStatus(row.ID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	if err := plugin.ValidateOptions(tr.StructuredContent); err != nil {
		st := s.recordPluginErrorStatus(row.ID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	var out PluginSettingOptionsResponse
	if err := json.Unmarshal(tr.StructuredContent, &out); err != nil {
		st := s.recordPluginErrorStatus(row.ID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	if out.Options == nil {
		out.Options = []PluginSettingOption{}
	}
	now := formatTimeRFC3339(time.Now())
	st := PluginInstanceStatus{State: pluginStateOK, MissingSecrets: []string{}, CheckedAt: now}
	s.pluginRT().setStatus(row.ID, st)
	writeJSON(w, out)
}

func (s *Server) apiPluginTools(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	instID := r.PathValue("id")
	if !action.PluginInstanceIDValid(instID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid plugin instance id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	row, _, err := s.resolvePluginInstance(ctx, instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	if !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
		st := effectiveInstanceStatus(row.APIVersion, nil, PluginInstanceStatus{})
		s.pluginRT().setStatus(instID, st)
		writePluginError(w, http.StatusUnprocessableEntity, pluginErrNeedsUpdate, st.Message, nil, nil, &st)
		return
	}
	pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)
	resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpTools,
		InstanceID: row.ID,
		PluginID:   row.PluginID,
		Hash:       row.Hash,
		Settings:   row.Settings,
		Context:    pctx,
	})
	if err != nil {
		st := s.recordPluginErrorStatus(instID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	tools := []plugin.MCPTool{}
	if len(resp.Tools) > 0 {
		_ = json.Unmarshal(resp.Tools, &tools)
	}
	now := formatTimeRFC3339(time.Now())
	st := PluginInstanceStatus{State: pluginStateOK, MissingSecrets: []string{}, CheckedAt: now}
	s.pluginRT().setStatus(instID, st)
	writeJSON(w, PluginToolsResponse{Tools: tools, Status: st})
}

func (s *Server) apiPluginPage(w http.ResponseWriter, r *http.Request) {
	if !s.pluginReady(w, true) {
		return
	}
	instID := r.PathValue("id")
	pageID := r.PathValue("pageId")
	if !action.PluginInstanceIDValid(instID) || !action.PluginIDValid(pageID) {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "invalid instance or page id", nil, nil, nil)
		return
	}
	ctx := r.Context()
	row, _, err := s.resolvePluginInstance(ctx, instID)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return
	}
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return
	}
	var pageSpec *plugin.PageSpec
	for i := range m.Pages {
		if m.Pages[i].ID == pageID {
			pageSpec = &m.Pages[i]
			break
		}
	}
	if pageSpec == nil {
		writePluginError(w, http.StatusNotFound, pluginErrNotFound, fmt.Sprintf("page %q not found in plugin %q", pageID, m.ID), nil, nil, nil)
		return
	}
	if !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
		st := effectiveInstanceStatus(row.APIVersion, nil, PluginInstanceStatus{})
		writePluginError(w, http.StatusUnprocessableEntity, pluginErrNeedsUpdate, st.Message, nil, nil, &st)
		return
	}
	pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)
	resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpResource,
		InstanceID: row.ID,
		PluginID:   row.PluginID,
		Hash:       row.Hash,
		URI:        pageSpec.Resource,
		Settings:   row.Settings,
		Context:    pctx,
	})
	if err != nil {
		st := s.recordPluginErrorStatus(instID, err)
		writeMappedPluginErr(w, err, &st)
		return
	}
	var res plugin.ResourceResult
	if err := json.Unmarshal(resp.Resource, &res); err != nil || len(res.Contents) == 0 {
		writePluginError(w, http.StatusBadGateway, pluginErrInvalidResponse, "plugin page returned empty or invalid contents", nil, nil, nil)
		return
	}
	content := res.Contents[0]
	body := []byte(content.Text)
	if len(body) == 0 {
		writePluginError(w, http.StatusBadGateway, pluginErrInvalidResponse, "plugin page returned empty HTML body", nil, nil, nil)
		return
	}
	pageHosts := slices.Clone(m.Network)
	if len(row.Settings) > 0 {
		var settings map[string]any
		if json.Unmarshal(row.Settings, &settings) == nil {
			for _, nh := range m.NetworkSettingHosts(settings) {
				pageHosts = append(pageHosts, nh.Host)
			}
		}
	}
	csp := buildPluginPageCSP(pageHosts, content.Meta)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

func buildPluginPageCSP(network []string, meta map[string]any) string {
	allowedHosts := map[string]bool{}
	for _, h := range network {
		allowedHosts[strings.ToLower(strings.TrimSpace(h))] = true
	}
	extractDomains := func(key string) []string {
		ui, ok := meta["ui"].(map[string]any)
		if !ok {
			return nil
		}
		cspMeta, ok := ui["csp"].(map[string]any)
		if !ok {
			return nil
		}
		rawList, ok := cspMeta[key].([]any)
		if !ok {
			return nil
		}
		var out []string
		seen := map[string]bool{}
		for _, item := range rawList {
			s, ok := item.(string)
			if !ok {
				continue
			}
			u, err := url.Parse(s)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				continue
			}
			host := strings.ToLower(u.Host)
			hostname := strings.ToLower(u.Hostname())
			if !allowedHosts[host] && !allowedHosts[hostname] {
				continue
			}
			origin := u.Scheme + "://" + u.Host
			if !seen[origin] {
				seen[origin] = true
				out = append(out, origin)
			}
		}
		slices.Sort(out)
		return out
	}

	connect := extractDomains("connectDomains")
	resources := extractDomains("resourceDomains")
	connectSrc := "'none'"
	if len(connect) > 0 {
		connectSrc = strings.Join(connect, " ")
	}
	imgSrc := "data:"
	if len(resources) > 0 {
		imgSrc = "data: " + strings.Join(resources, " ")
	}
	return fmt.Sprintf("sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src %s; connect-src %s", imgSrc, connectSrc)
}

func (s *Server) preparePluginAction(w http.ResponseWriter, r *http.Request, req *action.Request, rawParams map[string]any) (map[string]any, bool) {
	if !s.pluginReady(w, true) {
		return nil, false
	}
	ctx := r.Context()
	row, _, err := s.resolvePluginInstance(ctx, req.Target)
	if err != nil {
		writeMappedPluginErr(w, err, nil)
		return nil, false
	}
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		writePluginError(w, http.StatusInternalServerError, pluginErrInvalidManifest, err.Error(), nil, nil, nil)
		return nil, false
	}
	if !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
		st := effectiveInstanceStatus(row.APIVersion, nil, PluginInstanceStatus{})
		s.pluginRT().setStatus(row.ID, st)
		writePluginError(w, http.StatusUnprocessableEntity, pluginErrNeedsUpdate, st.Message, nil, nil, &st)
		return nil, false
	}
	tool, _ := rawParams["tool"].(string)
	var spec *plugin.ActionSpec
	for i := range m.Actions {
		if m.Actions[i].Tool == tool {
			spec = &m.Actions[i]
			break
		}
	}
	if spec == nil {
		writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, fmt.Sprintf("action tool %q is not declared by plugin %q", tool, m.ID), nil, nil, nil)
		return nil, false
	}
	if spec.Danger {
		confirm, _ := rawParams["confirm"].(string)
		if confirm == "" || (confirm != spec.Title && confirm != spec.Tool) {
			writePluginError(w, http.StatusBadRequest, pluginErrConfirmRequired,
				fmt.Sprintf("dangerous action requires confirm matching %q or %q", spec.Title, spec.Tool), nil, nil, nil)
			return nil, false
		}
	}
	args := map[string]any{}
	if rawArgs, ok := rawParams["args"]; ok && rawArgs != nil {
		mArgs, ok := rawArgs.(map[string]any)
		if !ok {
			writePluginError(w, http.StatusBadRequest, pluginErrBadRequest, "plugin action args must be an object", nil, nil, nil)
			return nil, false
		}
		args = mArgs
	}
	argKeys := make([]string, 0, len(args))
	for k := range args {
		argKeys = append(argKeys, k)
	}
	sort.Strings(argKeys)

	pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)
	req.Plugin = &action.PluginActionRequest{
		PluginID: row.PluginID,
		Hash:     row.Hash,
		Tool:     tool,
		Args:     args,
		Settings: row.Settings,
		Context:  pctx,
	}
	journalParams := map[string]any{
		"plugin":  row.PluginID,
		"contour": row.ContourName,
		"tool":    tool,
		"changes": spec.Changes,
		"danger":  spec.Danger,
		"argKeys": argKeys,
	}
	return journalParams, true
}
