package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/hook"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/hostproc"
	"aacpanel/internal/mcp"
	"aacpanel/internal/schema"
	"aacpanel/internal/stream"
	"aacpanel/internal/toolset"
)

// The keys of the map an agy session starts with.
const (
	keyAgyTransport      = "agyTransport"
	keyAgyModel          = "agyModel"
	keyAgyEffort         = "agyEffort"
	keyAgyPermissionMode = "agyPermissionMode"
	keyAgyRemoteControl  = "agyRemoteControl"
)

// Environment variables carried by panel-launched agy tmux sessions so the
// collector and executor recognize them without writing into the agy home.
const (
	AgySessionEnvName = "AACP_SESSION"
	AgyContourEnvName = "AACP_CONTOUR"
)

// AgyParams is what an agy session of a project starts with: the agy keys of
// the map, whether the panel's MCP tools are attached, and the first message.
type AgyParams struct {
	Agent          string
	Transport      string
	Model          string
	Effort         string
	PermissionMode string
	// RemoteControl starts interactive tmux agy with --remote-control when true.
	RemoteControl *bool
	// PanelTools is off only where the map says so: the panel's default is on.
	PanelTools *bool
	Intent     string
}

// ACPMode resolves the map's unified agyPermissionMode into the ACP mode id
// agy takes (plan, default, accept-edits, auto), or empty when unset.
func (a AgyParams) ACPMode() string {
	if a.PermissionMode == "" {
		return ""
	}
	mode, _ := agy.PermissionToACP(a.PermissionMode)
	return mode
}

// ParseAgy reads the launch of a project for agy. A value the schema does not
// take is dropped with a warning so only checked values reach the holder.
func ParseAgy(raw json.RawMessage) (AgyParams, []string) {
	if len(raw) == 0 {
		return AgyParams{Transport: TransportStream}, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return AgyParams{Transport: TransportStream}, []string{"launch parameters were not parsed: " + err.Error()}
	}
	var warns []string
	word := func(key string) string {
		value, ok := obj[key]
		if !ok {
			return ""
		}
		if problems := schema.Check(schema.LevelProject, map[string]any{key: value}); len(problems) > 0 {
			warns = append(warns, fmt.Sprintf("parameter %s is skipped: %s", key, problems[0].Why))
			return ""
		}
		s, _ := value.(string)
		return s
	}
	var tools *bool
	if value, ok := obj[keyPanelTools]; ok {
		if problems := schema.Check(schema.LevelProject, map[string]any{keyPanelTools: value}); len(problems) > 0 {
			warns = append(warns, fmt.Sprintf("parameter %s is skipped: %s", keyPanelTools, problems[0].Why))
		} else if on, ok := value.(bool); ok {
			tools = &on
		}
	}
	var rc *bool
	if value, ok := obj[keyAgyRemoteControl]; ok {
		if problems := schema.Check(schema.LevelProject, map[string]any{keyAgyRemoteControl: value}); len(problems) > 0 {
			warns = append(warns, fmt.Sprintf("parameter %s is skipped: %s", keyAgyRemoteControl, problems[0].Why))
		} else if on, ok := value.(bool); ok {
			rc = &on
		}
	}
	p := AgyParams{
		Agent: word(keyAgent), Transport: word(keyAgyTransport), Model: word(keyAgyModel),
		Effort: word(keyAgyEffort), PermissionMode: word(keyAgyPermissionMode),
		RemoteControl: rc, PanelTools: tools, Intent: word(keyIntent),
	}
	if p.Transport == "" {
		p.Transport = TransportStream
	}
	return p, warns
}

// agyProgramName is what agy calls its process in /proc/<pid>/comm.
const agyProgramName = "agy"

// agyDirFlags are the flags handing agy its data directory.
var agyDirFlags = []string{"--gemini_dir", "--gemini-dir"}

// agyStartWait bounds waiting for the holder to finish ACP initialize and
// session/new (or session/resume) before reporting back to the launcher.
var agyStartWait = 45 * time.Second

// AgySpec describes an agy session started either under its ACP holder
// (TransportStream, the default) or interactively in tmux (TransportTmux).
type AgySpec struct {
	// Home is the --gemini_dir data directory of the account. Required: never
	// falls back silently to ~/.gemini.
	Home    string `json:"home"`
	Contour string `json:"contour,omitempty"`
	// Transport is "stream" (empty defaults to stream) or "tmux".
	Transport string `json:"transport,omitempty"`
	// Bin overrides AgyProgram when set (primarily for wrappers and tests).
	Bin    string `json:"bin,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Mode   string `json:"mode,omitempty"`
	// RemoteControl starts interactive tmux agy with --remote-control. Ignored on ACP.
	RemoteControl *bool `json:"remoteControl,omitempty"`
	// PanelTools enables the panel's MCP tools and holder auto-approval of
	// toolset.AllowedFor; nil means enabled.
	PanelTools *bool  `json:"panelTools,omitempty"`
	Intent     string `json:"intent,omitempty"`
	// Owner is the opening parent of a helper so the holder can record ownership
	// before starting an opening intent turn.
	Owner *stream.SessionOwner `json:"owner,omitempty"`
	// Load uses session/load instead of session/resume when Spec.Resume is set.
	Load bool `json:"load,omitempty"`
	// Fork uses session/fork instead of session/resume when Spec.Resume is set,
	// starting a new conversation rooted at Spec.Dir with the source history.
	Fork bool `json:"fork,omitempty"`
	// SwitchedFrom records the replaced live conversation id on a move so the
	// feed and census healing link the new conversation back to the previous one.
	SwitchedFrom string `json:"switchedFrom,omitempty"`
	// PendingFrom names the previous conversation id on a fresh restart so the
	// new holder adopts its persisted pending queue and letters before removing
	// the old pending file.
	PendingFrom string `json:"pendingFrom,omitempty"`
}

// AgyArgs are the arguments handed to `agy` to run its ACP stdio server on one
// account home.
func AgyArgs(home string) []string {
	return []string{"acp", "--gemini_dir=" + home}
}

// agyHolderCommand is how the agy holder is started: this binary in its
// -hold-agy mode. Tests replace it with a fake holder.
var agyHolderCommand = func() (string, []string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", nil, fmt.Errorf("the executor does not know its own path: %w", err)
	}
	return self, []string{agy.HoldFlag}, nil
}

// agyFileSignInEnv has agy keep its sign-in in a file of its data directory
// and look for no Secret Service: the way of a host without a desktop.
const agyFileSignInEnv = "AGY_CLI_FORCE_FILE_TOKEN_STORAGE"

// AgyAutoCompactEnv is the fill at which agy summarizes a conversation. Left
// to itself it does so at half of a 1M window, below the panel's context cap,
// and the restart with a handoff never comes. agy has no switch to turn the
// summarizing off, only a threshold up to the window, so it stands just short
// of the window's end.
const AgyAutoCompactEnv = "AGY_CLI_AUTO_COMPACT_OVERRIDE"

// AgySessionEnv prepares the environment for an `agy acp` session:
//   - strips Claude, systemd-unit, hook-held and all graphical variables
//     (DISPLAY, WAYLAND_DISPLAY, KDE_FULL_SESSION, XDG_CURRENT_DESKTOP, ...);
//   - injects ONLY DBUS_SESSION_BUS_ADDRESS from the live desktop session so
//     agy reaches Secret Service for sign-in without ever opening a browser;
//   - sets BROWSER=true and AGY_CLI_DISABLE_AUTO_UPDATE=true;
//   - moves agy's own summarizing to the end of the window, unless the host
//     names a threshold of its own;
//   - sets AACP_PARENT when opened as a helper and AACP_MCP_OFF=1 when
//     panelTools is turned off.
func AgySessionEnv(own []string, display, lang, parent string, panelTools bool) ([]string, []string) {
	var warns []string
	inheritedBus := ""
	env := map[string]string{}
	for _, kv := range own {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if name == "DBUS_SESSION_BUS_ADDRESS" {
			inheritedBus = value
		}
		if strings.HasPrefix(name, "CLAUDE") ||
			slices.Contains(unitVars, name) ||
			slices.Contains(graphicalVars, name) ||
			name == ParentEnv ||
			name == AgySessionEnvName ||
			name == AgyContourEnvName ||
			name == hook.HeldEnv ||
			name == hook.PIDEnv ||
			name == agy.MCPOffEnv ||
			name == "BROWSER" ||
			name == "AGY_CLI_DISABLE_AUTO_UPDATE" {
			continue
		}
		env[name] = value
	}

	bus := ""
	if desk, ok := graphicalEnv(display); ok {
		if addr := desk["DBUS_SESSION_BUS_ADDRESS"]; addr != "" {
			if warn := checkBus(addr); warn == "" {
				bus = addr
			} else {
				warns = append(warns, warn)
			}
		}
	} else if env[agyFileSignInEnv] == "" {
		warns = append(warns, fmt.Sprintf(
			"no graphical session found on DISPLAY=%s — agy may not reach its sign-in in the desktop Secret Service", display))
	}
	if bus == "" && inheritedBus != "" && checkBus(inheritedBus) == "" {
		bus = inheritedBus
	}
	if bus != "" {
		env["DBUS_SESSION_BUS_ADDRESS"] = bus
	}

	if env["LANG"] == "" {
		if lang == "" {
			lang = defaultLang
		}
		env["LANG"] = lang
	}
	env["BROWSER"] = "true"
	// Only "true" disables agy's self-updater.
	env["AGY_CLI_DISABLE_AUTO_UPDATE"] = "true"
	if env[AgyAutoCompactEnv] == "" {
		env[AgyAutoCompactEnv] = "99%"
	}
	if parent != "" {
		env[ParentEnv] = parent
	}
	if !panelTools {
		env[agy.MCPOffEnv] = "1"
	}

	out := make([]string, 0, len(env))
	for name, value := range env {
		out = append(out, name+"="+value)
	}
	slices.Sort(out)
	return out, warns
}

func agyToolsOn(a *AgySpec) bool {
	return a.PanelTools == nil || *a.PanelTools
}

// agyHasPanelMCP reports whether the home's config/mcp_config.json already
// registers the panel's MCP server so session/new does not duplicate it.
func agyHasPanelMCP(home string) bool {
	raw, err := os.ReadFile(filepath.Join(home, "config", "mcp_config.json"))
	if err != nil {
		return false
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return false
	}
	srv, ok := cfg.MCPServers[mcp.ServerName]
	return ok && strings.TrimSpace(srv.Command) != ""
}

// agyPanelTools computes the holder's auto-approval allowlist and forced-ask
// plugin tool list from toolset.AgyToolsFor(home, dir) and, when the home's
// config/mcp_config.json does not already define the panel server, returns a
// fallback ACP MCPServer entry.
func agyPanelTools(home, dir string, on bool) ([]agy.MCPServer, []string, []string, string) {
	if !on {
		return nil, nil, nil, ""
	}
	allowed, ask := toolset.AgyToolsFor(home, dir)
	if agyHasPanelMCP(home) {
		return nil, allowed, ask, ""
	}
	path, err := toolServer()
	if err != nil {
		return nil, nil, nil, "the session starts without the panel's tools: the executor does not know its own path: " + err.Error()
	}
	servers := []agy.MCPServer{{
		Name:    mcp.ServerName,
		Command: path,
		Args:    []string{mcp.Flag},
	}}
	return servers, allowed, ask, ""
}

func agyBin(override string) (string, error) {
	if p := strings.TrimSpace(override); p != "" {
		if err := executable(p); err != nil {
			return "", fmt.Errorf("agy program %s is not executable: %w", p, err)
		}
		return p, nil
	}
	program, found := AgyProgram()
	if !found {
		return "", errors.New("agy not found: neither AACP_AGY, PATH nor ~/.local/bin/agy has one")
	}
	return program, nil
}

func checkAgyHome(home string) error {
	if !filepath.IsAbs(home) {
		return fmt.Errorf("the agy data directory %q is not absolute", home)
	}
	info, err := os.Stat(home)
	if err != nil {
		return fmt.Errorf("the agy account home %s does not exist on the host: %w", home, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("the agy account home %s is not a directory", home)
	}
	return nil
}

func runAgy(ctx context.Context, spec Spec) (Report, error) {
	a := spec.Agy
	if a == nil {
		return Report{}, errors.New("agy launch has no agy specification")
	}
	if err := checkAgyHome(a.Home); err != nil {
		return Report{}, err
	}
	if spec.Resume != "" {
		if err := agy.CheckRoot(ctx, a.Home, spec.Resume); err != nil {
			return Report{}, err
		}
	}
	if a.Model != "" && !agy.IsGeminiModel(a.Model) {
		return Report{}, fmt.Errorf("model %q is not a Gemini model", a.Model)
	}
	if a.Mode != "" {
		mode, ok := agy.PermissionToACP(a.Mode)
		if !ok {
			return Report{}, fmt.Errorf("agy has no mode %q; it has %s", a.Mode, strings.Join(agy.Modes, ", "))
		}
		a.Mode = mode
	}

	bin, err := agyBin(a.Bin)
	if err != nil {
		return Report{}, err
	}

	if a.Transport == TransportTmux {
		if a.Fork {
			return Report{}, errors.New("agy tmux transport cannot fork a session to another directory; use the ACP holder")
		}
		return runAgyTmux(ctx, spec, bin)
	}
	if a.Transport != "" && a.Transport != TransportStream {
		return Report{}, fmt.Errorf("agy transport %q is neither %q nor %q", a.Transport, TransportStream, TransportTmux)
	}

	var except []string
	if spec.ReplaceConversation != "" {
		except = []string{spec.ReplaceConversation}
	}
	taken := takenNamesExcept(except, spec.ReplaceTmux)
	if spec.Parent != "" {
		// Reserve the parent's name so a helper never takes it even when the
		// parent is sleeping without a live process on the host.
		taken[spec.Parent] = true
	}
	name, err := freeName(spec.Session, taken)
	if err != nil {
		return Report{}, err
	}

	toolsOn := agyToolsOn(a)
	host := hostcfg.Load()
	env, warns := AgySessionEnv(os.Environ(), host.Display, host.Lang, spec.Parent, toolsOn)

	specForHome := spec
	if specForHome.ConfigDir == "" {
		specForHome.ConfigDir = a.Home
	}
	intent, err := sessionMessage(specForHome, name, env, a.Intent)
	if err != nil {
		warns = append(warns, err.Error())
	}
	if warn := keepRole(specForHome, name, env); warn != "" {
		warns = append(warns, warn)
	}

	mcpServers, allowedTools, askTools, toolsWarn := agyPanelTools(a.Home, spec.Dir, toolsOn)
	if toolsWarn != "" {
		warns = append(warns, toolsWarn)
	}

	savedAgy := *a
	savedAgy.Owner = nil
	savedAgy.Fork = false
	savedAgy.SwitchedFrom = ""
	savedAgy.PendingFrom = ""
	if action.IsPanelMessage(savedAgy.Intent) {
		savedAgy.Intent = ""
	}
	launched, err := json.Marshal(Spec{
		Dir:       spec.Dir,
		Session:   name,
		Launch:    spec.Launch,
		ConfigDir: a.Home,
		Parent:    spec.Parent,
		Agy:       &savedAgy,
	})
	if err != nil {
		return Report{}, err
	}

	readyDir, err := os.MkdirTemp("", "aacp-agy-ready-*")
	if err != nil {
		return Report{}, fmt.Errorf("ready directory was not made: %w", err)
	}
	defer os.RemoveAll(readyDir)
	readyPath := filepath.Join(readyDir, "ready.json")

	holdSpec := agy.Spec{
		Name:         name,
		Dir:          spec.Dir,
		Home:         a.Home,
		Contour:      a.Contour,
		SessionID:    spec.Resume,
		Resumed:      spec.Resume != "",
		Load:         a.Load,
		Fork:         a.Fork,
		SwitchedFrom: a.SwitchedFrom,
		PendingFrom:  a.PendingFrom,
		Argv:         append([]string{bin}, AgyArgs(a.Home)...),
		Env:          env,
		Model:        a.Model,
		Effort:       a.Effort,
		Mode:         a.Mode,
		Intent:       OpeningMessage(spec.IntentKey, intent),
		Parent:       spec.Parent,
		Owner:        a.Owner,
		PanelTools:   a.PanelTools,
		MCPServers:   mcpServers,
		AllowedTools: allowedTools,
		AskTools:     askTools,
		Launched:     launched,
		ReadyPath:    readyPath,
	}

	ended, err := startAgyHolder(holdSpec)
	if err != nil {
		return Report{}, err
	}
	ready, err := waitAgyHolder(ctx, name, readyPath, ended)
	if err != nil {
		return Report{}, err
	}

	return Report{
		Session:      name,
		Dir:          spec.Dir,
		Agent:        ready.PID,
		Warnings:     warns,
		Intent:       intent,
		Transport:    TransportStream,
		Conversation: ready.SessionID,
	}, nil
}

func startAgyHolder(spec agy.Spec) (<-chan string, error) {
	path, args, err := agyHolderCommand()
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = spec.Dir
	cmd.Stdin = bytes.NewReader(body)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("the agy holder of session %s did not start: %w", spec.Name, err)
	}
	ended := make(chan string, 1)
	go func() {
		err := cmd.Wait()
		said := strings.TrimSpace(stderr.String())
		if said == "" && spec.SessionID != "" {
			if raw, rerr := os.ReadFile(stream.LogPath(spec.SessionID)); rerr == nil {
				said = strings.TrimSpace(string(raw))
			}
		}
		if said == "" && err != nil {
			said = err.Error()
		}
		ended <- said
		close(ended)
	}()
	return ended, nil
}

func waitAgyHolder(ctx context.Context, name, readyPath string, ended <-chan string) (agy.Ready, error) {
	readReady := func() (agy.Ready, bool) {
		raw, err := os.ReadFile(readyPath)
		if err != nil || len(raw) == 0 {
			return agy.Ready{}, false
		}
		var r agy.Ready
		if json.Unmarshal(raw, &r) != nil {
			return agy.Ready{}, false
		}
		return r, true
	}

	deadline := time.Now().Add(agyStartWait)
	for {
		if r, ok := readReady(); ok {
			if r.Error != "" {
				return agy.Ready{}, fmt.Errorf("agy session %s did not start: %s", name, r.Error)
			}
			if r.SessionID != "" {
				return r, nil
			}
		}
		select {
		case said, ok := <-ended:
			if r, rok := readReady(); rok && r.Error != "" {
				return agy.Ready{}, fmt.Errorf("agy session %s did not start: %s", name, r.Error)
			}
			if ok {
				if said == "" {
					said = "it left no word of why"
				}
				return agy.Ready{}, fmt.Errorf("agy session %s did not start: its holder ended before agy was ready — %s", name, said)
			}
			ended = nil
		default:
		}
		if !time.Now().Before(deadline) {
			return agy.Ready{}, fmt.Errorf("agy session %s did not start within %s", name, agyStartWait)
		}
		select {
		case <-ctx.Done():
			return agy.Ready{}, fmt.Errorf("agy session %s did not start: the action ran out of time", name)
		case <-time.After(startPoll):
		}
	}
}

// AgyModelsSpec asks `agy models` for the available Gemini models using an
// isolated cache directory on the host's desktop bus.
type AgyModelsSpec struct {
	Dir string `json:"dir"`
}

// AgyModelsReport is the parsed Gemini-only catalog returned by -agy-models.
type AgyModelsReport struct {
	Models []agy.Model `json:"models"`
	Stderr string      `json:"stderr,omitempty"`
	Exit   int         `json:"exit"`
	Error  string      `json:"error,omitempty"`
}

// AgyModelsArgs are the arguments passed to agy to list available models.
func AgyModelsArgs(dir string) []string {
	return []string{"--gemini_dir=" + dir, "models"}
}

// AgyModels runs `agy models` on the desktop bus and returns only Gemini models.
func AgyModels(ctx context.Context, spec AgyModelsSpec) AgyModelsReport {
	if !filepath.IsAbs(spec.Dir) {
		return AgyModelsReport{Models: []agy.Model{}, Error: "agy's data directory is not an absolute path: " + spec.Dir}
	}
	if err := os.MkdirAll(spec.Dir, 0o700); err != nil {
		return AgyModelsReport{Models: []agy.Model{}, Error: fmt.Sprintf("agy's data directory was not made: %v", err)}
	}
	ctx, cancel := context.WithTimeout(ctx, AgyUsageTimeout)
	defer cancel()
	program, _ := AgyProgram()
	cmd := exec.CommandContext(ctx, program, AgyModelsArgs(spec.Dir)...)
	cmd.Dir, cmd.Env = spec.Dir, agyEnv(os.Environ(), hostcfg.Load().Display)
	out, errs := summaryOutput{max: 64 << 10}, summaryOutput{max: 8 << 10}
	cmd.Stdout, cmd.Stderr = &out, &errs
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	rep := AgyModelsReport{
		Models: agy.ParseModelsOutput(out.String()),
		Stderr: strings.TrimSpace(errs.String()),
	}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		rep.Error = fmt.Sprintf("agy did not list models in %s", AgyUsageTimeout)
	case errors.As(err, &exit):
		rep.Exit = exit.ExitCode()
		if len(rep.Models) == 0 {
			rep.Error = fmt.Sprintf("agy models exited %d", rep.Exit)
		}
	case err != nil:
		rep.Error = fmt.Sprintf("agy did not start: %v", err)
	case out.full:
		rep.Error = "agy's model list exceeds the response limit"
	}
	return rep
}

// IsAgy says whether pid is an agy process.
func IsAgy(pid int) bool { return procComm(pid) == agyProgramName }

// AgyCaller binds an incoming MCP tools/call from an agy process to its
// conversation using agy's _meta fields and the parent's --gemini_dir argument.
func AgyCaller(parent int, meta json.RawMessage) (mcp.Binding, error) {
	var said struct {
		ConversationID string `json:"antigravity.google/conversation_id"`
		ArtifactsDir   string `json:"antigravity.google/artifacts_dir"`
	}
	if len(meta) > 0 && json.Unmarshal(meta, &said) != nil {
		said.ConversationID = ""
		said.ArtifactsDir = ""
	}
	if said.ConversationID == "" {
		return mcp.Binding{}, errors.New("the call names no agy conversation in _meta")
	}
	if !uuidRE.MatchString(said.ConversationID) {
		return mcp.Binding{}, fmt.Errorf("the call names conversation %q, which is not a uuid", said.ConversationID)
	}
	home := agyHomeOf(parent)
	if home == "" {
		return mcp.Binding{}, fmt.Errorf("the data directory of agy process %d is not known", parent)
	}
	if said.ArtifactsDir != "" {
		wantDir := filepath.Join(home, "antigravity-cli", "brain", said.ConversationID)
		if !sameResolvedPath(said.ArtifactsDir, wantDir) {
			return mcp.Binding{}, fmt.Errorf("agy process %d on %s does not match artifacts directory %s",
				parent, home, said.ArtifactsDir)
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return mcp.Binding{}, fmt.Errorf("the directory conversation %s works in is not known: %w", said.ConversationID, err)
	}
	name := ""
	if sum, ok := agy.Held(said.ConversationID, parent); ok {
		name = sum.Name
		if sum.CWD != "" {
			dir = sum.CWD
		}
	} else {
		if envName := hostproc.Getenv(procRoot(), parent, AgySessionEnvName); envName != "" {
			name = envName
		}
		if pCwd := hostproc.Cwd(procRoot(), parent); pCwd != "" {
			dir = pCwd
		}
	}
	return mcp.Binding{
		Place:     mcp.Place{ConfigDir: home, Dir: dir},
		Name:      name,
		SessionID: said.ConversationID,
		PID:       parent,
		Agy:       true,
	}, nil
}

// AgyHomeOfPID returns the --gemini_dir data directory of agy process pid, or
// HOME/.gemini when the flag is omitted.
func AgyHomeOfPID(pid int) string { return agyHomeOf(pid) }

func agyHomeOf(pid int) string {
	args := procArgs(pid)
	if len(args) > 1 {
		if dir, ok := argValue(args[1:], agyDirFlags...); ok && filepath.IsAbs(dir) {
			return filepath.Clean(dir)
		}
	}
	home := hostproc.Getenv(procRoot(), pid, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini")
}

func sameResolvedPath(a, b string) bool {
	ca, err := filepath.EvalSymlinks(a)
	if err != nil {
		ca = filepath.Clean(a)
	}
	cb, err := filepath.EvalSymlinks(b)
	if err != nil {
		cb = filepath.Clean(b)
	}
	return ca == cb
}
