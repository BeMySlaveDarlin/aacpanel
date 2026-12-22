package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/plugin"
)

var (
	pluginIdleTimeout  = 5 * time.Minute
	pluginStartTimeout = 15 * time.Second
	pluginCallTimeout  = 15 * time.Second
)

type pluginManager struct {
	cores string

	mu        sync.Mutex
	instances map[string]*pluginInstanceProc
}

type pluginInstanceProc struct {
	mu sync.Mutex

	client    *plugin.Client
	manifest  *plugin.Manifest
	tools     []plugin.MCPTool
	toolByID  map[string]plugin.MCPTool
	configKey string
	unitName  string

	inFlight int
	idle     *time.Timer
	gen      uint64
}

func newPluginManager(cores string) *pluginManager {
	return &pluginManager{
		cores:     cores,
		instances: map[string]*pluginInstanceProc{},
	}
}

func (e *Executor) plugins() *pluginManager {
	e.pluginsOnce.Do(func() {
		e.pluginMgr = newPluginManager(e.cores)
	})
	return e.pluginMgr
}

// ClosePlugins stops every running plugin process cleanly on executor shutdown.
func (e *Executor) ClosePlugins() {
	if e.pluginMgr == nil {
		return
	}
	e.pluginMgr.closeAll()
}

func (m *pluginManager) proc(instanceID string) *pluginInstanceProc {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.instances[instanceID]
	if !ok {
		p = &pluginInstanceProc{}
		m.instances[instanceID] = p
	}
	return p
}

func (m *pluginManager) closeAll() {
	m.mu.Lock()
	list := make([]*pluginInstanceProc, 0, len(m.instances))
	for _, p := range m.instances {
		list = append(list, p)
	}
	m.instances = map[string]*pluginInstanceProc{}
	m.mu.Unlock()
	for _, p := range list {
		p.mu.Lock()
		p.stopLocked()
		p.mu.Unlock()
	}
}

func (p *pluginInstanceProc) stopLocked() {
	p.gen++
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	if p.client != nil {
		_ = p.client.Close()
		p.client = nil
	}
	p.manifest = nil
	p.tools = nil
	p.toolByID = nil
	p.configKey = ""
	p.unitName = ""
}

func (p *pluginInstanceProc) aliveLocked() bool {
	if p.client == nil {
		return false
	}
	select {
	case <-p.client.Done():
		return false
	default:
		return true
	}
}

func (p *pluginInstanceProc) scheduleIdleLocked(instanceID string, mgr *pluginManager) {
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	if p.client == nil || p.inFlight > 0 || pluginIdleTimeout <= 0 {
		return
	}
	gen := p.gen
	p.idle = time.AfterFunc(pluginIdleTimeout, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.gen != gen || p.inFlight > 0 {
			return
		}
		p.stopLocked()
		mgr.mu.Lock()
		if cur := mgr.instances[instanceID]; cur == p {
			delete(mgr.instances, instanceID)
		}
		mgr.mu.Unlock()
	})
}

func (m *pluginManager) stopInstance(instanceID string) {
	m.mu.Lock()
	p, ok := m.instances[instanceID]
	delete(m.instances, instanceID)
	m.mu.Unlock()
	if !ok {
		return
	}
	p.mu.Lock()
	p.stopLocked()
	p.mu.Unlock()
}

type pluginStartSpec struct {
	instanceID          string
	pluginID            string
	hash                string
	tool                string
	settings            json.RawMessage
	pctx                *action.PluginContext
	allowMissingSecrets bool
}

func (m *pluginManager) ensureStarted(ctx context.Context, spec pluginStartSpec) (*pluginInstanceProc, []string, error) {
	p := m.proc(spec.instanceID)
	p.mu.Lock()
	defer p.mu.Unlock()

	copyDir := pluginCopyDir(spec.pluginID, spec.hash)
	hashKey := spec.hash
	if devRec, ok := lookupActiveDevPlugin(spec.instanceID); ok && devRec.PluginID == spec.pluginID {
		copyDir = devRec.SourcePath
		liveHash, err := plugin.HashDir(copyDir)
		if err != nil {
			return nil, nil, &action.PluginError{
				Code:    action.PluginCodeStartFailed,
				Message: fmt.Sprintf("dev plugin %s: %v", spec.pluginID, err),
			}
		}
		hashKey = "dev:" + liveHash
	}
	manifest, err := plugin.LoadManifest(copyDir)
	if err != nil {
		code := action.PluginCodeStartFailed
		if errors.Is(err, plugin.ErrUnsupportedAPIVersion) {
			code = action.PluginCodeNeedsUpdate
		}
		label := spec.hash
		if len(label) > 12 {
			label = label[:12]
		}
		return nil, nil, &action.PluginError{
			Code:    code,
			Message: fmt.Sprintf("plugin copy %s/%s: %v", spec.pluginID, label, err),
		}
	}
	if manifest.ID != spec.pluginID {
		return nil, nil, &action.PluginError{
			Code:    action.PluginCodeHashMismatch,
			Message: fmt.Sprintf("approved plugin manifest id %q does not match %q", manifest.ID, spec.pluginID),
		}
	}

	stateDir, secretsDir, contextDir, err := ensurePluginInstanceDirs(spec.instanceID)
	if err != nil {
		return nil, nil, &action.PluginError{Code: action.PluginCodeStartFailed, Message: err.Error()}
	}

	allowMissing := spec.allowMissingSecrets && manifest.ToolAllowsMissingSecrets(spec.tool)
	if !allowMissing {
		if missing := missingRequiredSecrets(manifest, secretsDir); len(missing) > 0 {
			p.stopLocked()
			return nil, nil, &action.PluginError{
				Code:           action.PluginCodeNeedsSecret,
				Message:        fmt.Sprintf("required secret(s) not set: %s", strings.Join(missing, ", ")),
				MissingSecrets: missing,
			}
		}
	}

	secretVals := pluginSecretValues(spec.instanceID)
	if err := writePluginContextFile(contextDir, spec.pctx, spec.settings); err != nil {
		return nil, secretVals, &action.PluginError{Code: action.PluginCodeStartFailed, Message: err.Error()}
	}

	cfgKey := computePluginConfigKey(spec.pluginID, hashKey, spec.settings, spec.instanceID)
	if p.aliveLocked() && p.configKey == cfgKey {
		if p.idle != nil {
			p.idle.Stop()
			p.idle = nil
		}
		p.inFlight++
		return p, secretVals, nil
	}

	p.stopLocked()

	contourName := ""
	if spec.pctx != nil {
		contourName = spec.pctx.ContourName
	}
	unitName := newPluginUnitName(spec.instanceID)
	extraEnv := []string{
		"HOME=" + stateDir,
		"TMPDIR=" + filepath.Join(stateDir, "tmp"),
		"AACP_PLUGIN_ID=" + spec.pluginID,
		"AACP_PLUGIN_INSTANCE=" + spec.instanceID,
		"AACP_PLUGIN_CONTOUR=" + contourName,
		"AACP_PLUGIN_STATE_DIR=" + stateDir,
		"AACP_PLUGIN_SECRETS_DIR=" + secretsDir,
		"AACP_PLUGIN_CONTEXT_FILE=" + filepath.Join(contextDir, "context.json"),
	}

	startCtx, cancel := context.WithTimeout(ctx, pluginStartTimeout)
	defer cancel()

	// plugin.Start binds the child process lifetime to its ctx; cancelling startCtx
	// on return would race Close against the caller's first request.
	client, err := plugin.Start(context.Background(), plugin.ClientOptions{
		Dir:            copyDir,
		Command:        manifest.Server.Command,
		ExtraEnv:       extraEnv,
		RequestTimeout: pluginCallTimeout,
		ClientName:     "aacpanel",
		ClientVersion:  "1",
		CommandWrapper: func(_, binPath string, args, env []string) (*exec.Cmd, func()) {
			// Replace TMPDIR from plugin.Start's minimalEnv so the confined unit
			// points TMPDIR at its writable state dir rather than the host temp dir.
			cleaned := make([]string, 0, len(env))
			for _, kv := range env {
				if strings.HasPrefix(kv, "TMPDIR=") {
					continue
				}
				cleaned = append(cleaned, kv)
			}
			unitArgs := pluginUnitArgs(unitName, spec.instanceID, copyDir, stateDir, secretsDir, contextDir, binPath, args, cleaned, m.cores)
			cmd := pluginSystemdRunCmd(unitArgs)
			var once sync.Once
			onClose := func() {
				once.Do(func() {
					stopPluginUnit(unitName)
				})
			}
			return cmd, onClose
		},
	})
	if err != nil {
		return nil, secretVals, &action.PluginError{
			Code:    action.PluginCodeStartFailed,
			Message: scrubSecrets(err.Error(), secretVals),
		}
	}

	if _, err := client.Initialize(startCtx); err != nil {
		_ = client.Close()
		return nil, secretVals, classifyPluginCallErr(err, client.Stderr(), secretVals, action.PluginCodeStartFailed)
	}
	tools, err := client.ListTools(startCtx)
	if err != nil {
		_ = client.Close()
		return nil, secretVals, classifyPluginCallErr(err, client.Stderr(), secretVals, action.PluginCodeStartFailed)
	}
	if err := plugin.ReconcileTools(manifest, tools); err != nil {
		_ = client.Close()
		return nil, secretVals, &action.PluginError{
			Code:    action.PluginCodeReconcileFailed,
			Message: scrubSecrets(err.Error(), secretVals),
		}
	}

	toolByID := make(map[string]plugin.MCPTool, len(tools))
	for _, t := range tools {
		toolByID[t.Name] = t
	}
	p.client = client
	p.manifest = manifest
	p.tools = tools
	p.toolByID = toolByID
	p.configKey = cfgKey
	p.unitName = unitName
	p.inFlight = 1
	p.gen++
	return p, secretVals, nil
}

func (m *pluginManager) finishCall(instanceID string, p *pluginInstanceProc, evict bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight > 0 {
		p.inFlight--
	}
	if evict || !p.aliveLocked() {
		p.stopLocked()
		return
	}
	p.scheduleIdleLocked(instanceID, m)
}

func missingRequiredSecrets(m *plugin.Manifest, secretsDir string) []string {
	var missing []string
	for _, s := range m.Secrets {
		if !s.Required {
			continue
		}
		info, err := os.Lstat(filepath.Join(secretsDir, s.ID))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			missing = append(missing, s.ID)
		}
	}
	slices.Sort(missing)
	return missing
}

func writePluginContextFile(contextDir string, pctx *action.PluginContext, settings json.RawMessage) error {
	enriched := action.PluginContext{
		Projects: []action.PluginProjectInfo{},
		Sessions: []action.PluginSessionInfo{},
	}
	if pctx != nil {
		enriched.ContourID = pctx.ContourID
		enriched.ContourName = pctx.ContourName
		if len(pctx.Projects) > 0 {
			enriched.Projects = make([]action.PluginProjectInfo, len(pctx.Projects))
			for i, pr := range pctx.Projects {
				cp := pr
				if len(cp.Remotes) == 0 {
					cp.Remotes = readGitRemotes(cp.Path)
				}
				cp.Remotes = stripRemotesCredentials(cp.Remotes)
				enriched.Projects[i] = cp
			}
		}
		if len(pctx.Sessions) > 0 {
			enriched.Sessions = slices.Clone(pctx.Sessions)
		}
	}
	var settingsObj map[string]any
	if len(settings) > 0 {
		_ = json.Unmarshal(settings, &settingsObj)
	}
	if settingsObj == nil {
		settingsObj = map[string]any{}
	}
	payload := struct {
		action.PluginContext
		Settings map[string]any `json:"settings"`
	}{
		PluginContext: enriched,
		Settings:      settingsObj,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = writeSecretIn(contextDir, "context.json", string(raw))
	return err
}

func computePluginConfigKey(pluginID, hash string, settings json.RawMessage, instanceID string) string {
	h := sha256.New()
	h.Write([]byte(pluginID))
	h.Write([]byte{0})
	h.Write([]byte(hash))
	h.Write([]byte{0})
	h.Write(settings)
	h.Write([]byte{0})
	h.Write([]byte(pluginSecretsFingerprint(instanceID)))
	return hex.EncodeToString(h.Sum(nil))
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

func classifyPluginCallErr(err error, stderr string, secrets []string, fallbackCode string) *action.PluginError {
	code := fallbackCode
	if errors.Is(err, context.DeadlineExceeded) {
		code = action.PluginCodeTimeout
	} else if strings.Contains(err.Error(), "closed stdout") || strings.Contains(err.Error(), "broken pipe") || strings.Contains(err.Error(), "EOF") {
		code = action.PluginCodeCrashed
	}
	msg := scrubSecrets(err.Error(), secrets)
	if stderr != "" {
		se := scrubSecrets(strings.TrimSpace(stderr), secrets)
		if se != "" && !strings.Contains(msg, se) {
			se = truncateRunes(se, 300)
			msg += " (stderr: " + se + ")"
		}
	}
	return &action.PluginError{Code: code, Message: msg}
}

// PluginOp executes non-journaled plugin host management and read-only MCP calls.
func (e *Executor) PluginOp(ctx context.Context, req action.PluginOpRequest) (*action.PluginOpResponse, error) {
	switch req.Op {
	case action.PluginOpInspect:
		return inspectPluginDir(req.SourcePath)
	case action.PluginOpApprove:
		if _, err := approvePluginCopy(req.PluginID, req.SourcePath, req.Hash); err != nil {
			return nil, err
		}
		return &action.PluginOpResponse{Hash: req.Hash}, nil
	case action.PluginOpUninstall:
		if err := removePluginCopies(req.PluginID); err != nil {
			return nil, err
		}
		return &action.PluginOpResponse{}, nil
	case action.PluginOpSecretsList:
		list, err := pluginSecretsList(req.InstanceID)
		if err != nil {
			return nil, err
		}
		return &action.PluginOpResponse{Secrets: list}, nil
	case action.PluginOpSecretPut:
		list, err := pluginSecretPut(req.InstanceID, req.SecretID, req.SecretValue)
		if err != nil {
			return nil, err
		}
		e.plugins().stopInstance(req.InstanceID)
		return &action.PluginOpResponse{Secrets: list}, nil
	case action.PluginOpSecretDrop:
		list, err := pluginSecretDrop(req.InstanceID, req.SecretID)
		if err != nil {
			return nil, err
		}
		e.plugins().stopInstance(req.InstanceID)
		return &action.PluginOpResponse{Secrets: list}, nil
	case action.PluginOpInstanceStop:
		e.plugins().stopInstance(req.InstanceID)
		return &action.PluginOpResponse{}, nil
	case action.PluginOpInstanceRemove:
		e.plugins().stopInstance(req.InstanceID)
		if err := pluginInstanceCleanup(req.InstanceID); err != nil {
			return nil, err
		}
		return &action.PluginOpResponse{}, nil
	case action.PluginOpTools:
		return e.pluginListTools(ctx, req)
	case action.PluginOpView:
		return e.pluginCallView(ctx, req)
	case action.PluginOpResource:
		return e.pluginReadResource(ctx, req)
	case action.PluginOpDevList:
		list, err := listActiveDevPlugins()
		if err != nil {
			return nil, err
		}
		return &action.PluginOpResponse{DevPlugins: list}, nil
	default:
		return nil, fmt.Errorf("unsupported plugin operation %q", req.Op)
	}
}

func (e *Executor) pluginListTools(ctx context.Context, req action.PluginOpRequest) (*action.PluginOpResponse, error) {
	mgr := e.plugins()
	p, _, err := mgr.ensureStarted(ctx, pluginStartSpec{
		instanceID: req.InstanceID,
		pluginID:   req.PluginID,
		hash:       req.Hash,
		settings:   req.Settings,
		pctx:       req.Context,
	})
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	tools := slices.Clone(p.tools)
	p.mu.Unlock()
	mgr.finishCall(req.InstanceID, p, false)

	raw, err := json.Marshal(tools)
	if err != nil {
		return nil, err
	}
	return &action.PluginOpResponse{Tools: raw}, nil
}

func (e *Executor) pluginCallView(ctx context.Context, req action.PluginOpRequest) (*action.PluginOpResponse, error) {
	mgr := e.plugins()
	p, secretVals, err := mgr.ensureStarted(ctx, pluginStartSpec{
		instanceID:          req.InstanceID,
		pluginID:            req.PluginID,
		hash:                req.Hash,
		tool:                req.Tool,
		settings:            req.Settings,
		pctx:                req.Context,
		allowMissingSecrets: req.AllowMissingSecrets,
	})
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	m := p.manifest
	client := p.client
	tools := slices.Clone(p.tools)
	_, toolExists := p.toolByID[req.Tool]
	p.mu.Unlock()

	if !isReadOnlyManifestTool(m, req.Tool) {
		mgr.finishCall(req.InstanceID, p, false)
		return nil, &action.PluginError{
			Code:    action.PluginCodeToolError,
			Message: fmt.Sprintf("tool %q is not a declared read-only view, filter values, chip, poll or settings option tool", req.Tool),
		}
	}
	if !toolExists {
		mgr.finishCall(req.InstanceID, p, false)
		return nil, &action.PluginError{
			Code:    action.PluginCodeToolError,
			Message: fmt.Sprintf("plugin server does not advertise tool %q", req.Tool),
		}
	}

	callCtx, cancel := context.WithTimeout(ctx, pluginCallTimeout)
	defer cancel()
	res, err := client.CallTool(callCtx, req.Tool, req.Args)
	if err != nil {
		pe := classifyPluginCallErr(err, client.Stderr(), secretVals, action.PluginCodeCrashed)
		mgr.finishCall(req.InstanceID, p, true)
		return nil, pe
	}
	mgr.finishCall(req.InstanceID, p, false)

	if res.IsError {
		msg := firstToolText(res)
		if msg == "" {
			msg = fmt.Sprintf("tool %q reported an error", req.Tool)
		}
		return nil, &action.PluginError{
			Code:    action.PluginCodeToolError,
			Message: scrubSecrets(msg, secretVals),
		}
	}
	toolRaw, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	toolsRaw, err := json.Marshal(tools)
	if err != nil {
		return nil, err
	}
	return &action.PluginOpResponse{ToolResult: toolRaw, Tools: toolsRaw}, nil
}

func (e *Executor) pluginReadResource(ctx context.Context, req action.PluginOpRequest) (*action.PluginOpResponse, error) {
	mgr := e.plugins()
	p, secretVals, err := mgr.ensureStarted(ctx, pluginStartSpec{
		instanceID:          req.InstanceID,
		pluginID:            req.PluginID,
		hash:                req.Hash,
		tool:                req.Tool,
		settings:            req.Settings,
		pctx:                req.Context,
		allowMissingSecrets: req.AllowMissingSecrets,
	})
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	m := p.manifest
	client := p.client
	p.mu.Unlock()

	allowed := false
	for _, pg := range m.Pages {
		if pg.Resource == req.URI {
			allowed = true
			break
		}
	}
	if !allowed {
		mgr.finishCall(req.InstanceID, p, false)
		return nil, &action.PluginError{
			Code:    action.PluginCodeToolError,
			Message: fmt.Sprintf("resource %q is not declared in plugin pages", req.URI),
		}
	}

	callCtx, cancel := context.WithTimeout(ctx, pluginCallTimeout)
	defer cancel()
	res, err := client.ReadResource(callCtx, req.URI)
	if err != nil {
		pe := classifyPluginCallErr(err, client.Stderr(), secretVals, action.PluginCodeCrashed)
		mgr.finishCall(req.InstanceID, p, true)
		return nil, pe
	}
	mgr.finishCall(req.InstanceID, p, false)

	raw, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	return &action.PluginOpResponse{Resource: raw}, nil
}

// RunPluginAction invokes one declared action tool through the action gate.
func (e *Executor) RunPluginAction(ctx context.Context, req action.Request) (string, *action.PluginActionResult, error) {
	if req.Plugin == nil {
		return "", nil, errors.New("plugin.action without plugin parameters")
	}
	mgr := e.plugins()
	p, secretVals, err := mgr.ensureStarted(ctx, pluginStartSpec{
		instanceID: req.Target,
		pluginID:   req.Plugin.PluginID,
		hash:       req.Plugin.Hash,
		settings:   req.Plugin.Settings,
		pctx:       req.Plugin.Context,
	})
	if err != nil {
		return "", nil, err
	}
	p.mu.Lock()
	m := p.manifest
	client := p.client
	p.mu.Unlock()

	if !m.HasAction(req.Plugin.Tool) {
		mgr.finishCall(req.Target, p, false)
		return "", nil, &action.PluginError{
			Code:    action.PluginCodeToolError,
			Message: fmt.Sprintf("tool %q is not declared in plugin actions", req.Plugin.Tool),
		}
	}

	callCtx, cancel := context.WithTimeout(ctx, pluginCallTimeout)
	defer cancel()
	res, err := client.CallTool(callCtx, req.Plugin.Tool, req.Plugin.Args)
	if err != nil {
		pe := classifyPluginCallErr(err, client.Stderr(), secretVals, action.PluginCodeCrashed)
		mgr.finishCall(req.Target, p, true)
		return "", nil, pe
	}
	mgr.finishCall(req.Target, p, false)

	content := res.Content
	if content == nil {
		content = []plugin.ToolContentBlock{}
	}
	contentRaw, err := json.Marshal(content)
	if err != nil {
		return "", nil, err
	}
	out := &action.PluginActionResult{
		Content:           contentRaw,
		StructuredContent: res.StructuredContent,
		IsError:           res.IsError,
	}
	if res.IsError {
		msg := firstToolText(res)
		if msg == "" {
			msg = fmt.Sprintf("plugin action %s failed", req.Plugin.Tool)
		}
		return "", out, &action.PluginError{
			Code:    action.PluginCodeToolError,
			Message: scrubSecrets(msg, secretVals),
		}
	}
	detail := fmt.Sprintf("%s %s completed", req.Target, req.Plugin.Tool)
	if text := scrubSecrets(strings.TrimSpace(firstToolText(res)), secretVals); text != "" {
		detail = truncateRunes(text, 160)
	}
	return detail, out, nil
}

func isReadOnlyManifestTool(m *plugin.Manifest, tool string) bool {
	if m == nil {
		return false
	}
	if m.Chip != nil && m.Chip.Tool == tool {
		return true
	}
	if m.Poll != nil && m.PollTool() == tool {
		return true
	}
	for _, v := range m.Views {
		if v.Tool == tool || v.FilterValues == tool {
			return true
		}
	}
	return m.HasSettingsOptionTool(tool)
}

func firstToolText(res *plugin.ToolCallResult) string {
	if res == nil {
		return ""
	}
	for _, b := range res.Content {
		if b.Text != "" {
			return b.Text
		}
	}
	return ""
}
