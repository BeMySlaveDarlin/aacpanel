package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/codex/contract"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/install"
	"aacpanel/internal/launcher"
	"aacpanel/internal/stream"
)

var codexSource = struct{ channel, installer string }{
	"https://releases.openai.com/codex/channels/latest",
	"https://chatgpt.com/codex/install.sh",
}

var claudeSource = struct{ releases string }{
	"https://downloads.claude.ai/claude-code-releases",
}

var releaseNumber = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$`)

type programState struct {
	Version        string            `json:"version"`
	At             int64             `json:"at"`
	Latest         string            `json:"latest,omitempty"`
	Channel        string            `json:"channel,omitempty"`
	LatestAt       int64             `json:"latestAt,omitempty"`
	LatestError    string            `json:"latestError,omitempty"`
	NonNative      bool              `json:"nonNative,omitempty"`
	AutoUpdate     bool              `json:"autoUpdate,omitempty"`
	Rejected       string            `json:"rejected,omitempty"`
	CheckedVersion string            `json:"checkedVersion,omitempty"`
	Verdict        string            `json:"verdict,omitempty"`
	Detail         string            `json:"detail,omitempty"`
	UpdateError    string            `json:"updateError,omitempty"`
	RestartPending map[string]string `json:"restartPending,omitempty"`
}

func readProgram(name string) programState {
	var state programState
	raw, err := os.ReadFile(stream.ProgramPath(name))
	if err == nil {
		_ = json.Unmarshal(raw, &state)
	}
	return state
}

func saveProgram(name string, state programState) error {
	path := stream.ProgramPath(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return stream.WriteSnapshot(path, raw)
}

// nativeClaude is claude's own program, the one the installer gives the
// homes of accounts their server with: a wrapper may set CLAUDE_CONFIG_DIR
// over the home it is started on.
func nativeClaude() string {
	home, _ := os.UserHomeDir()
	return install.NativeClaude(home)
}

func standaloneCodex() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex", "packages", "standalone")
}

func programVersion(ctx context.Context, program string) (string, error) {
	return programVersionWithEnv(ctx, program, nil)
}

func programVersionWithEnv(ctx context.Context, program string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "--version")
	if env != nil {
		cmd.Env = env
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w", program, err)
	}
	words := strings.Fields(string(out))
	for _, word := range words {
		clean := strings.TrimPrefix(word, "v")
		if releaseNumber.MatchString(clean) {
			return clean, nil
		}
	}
	return "", fmt.Errorf("%s did not report a version", program)
}

func agyVersionEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if key == "BROWSER" || key == "AGY_CLI_DISABLE_AUTO_UPDATE" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "BROWSER=true", "AGY_CLI_DISABLE_AUTO_UPDATE=true")
}

// KeepPrograms samples installed agent versions and checks Claude's public
// release channel. The collector reads the files, so the service needs neither
// host binaries nor outbound access to the channel.
func (e *Executor) KeepPrograms(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		e.refreshPrograms(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (e *Executor) refreshPrograms(ctx context.Context, now time.Time) {
	var channel string
	var need bool
	if !e.updates.TryLock() {
		return
	}
	for _, name := range []string{"codex", "claude", "agy"} {
		if !registry.Serves(name) {
			continue
		}
		if err := refreshProgram(ctx, name); err != nil {
			log.Printf("agent version: %v", err)
		}
	}
	if registry.Serves("claude") {
		channel, need = needClaudeRelease(now)
	}
	e.updates.Unlock()
	if !need {
		return
	}
	// Check the network outside the update lock so a slow channel never blocks
	// an explicit update request.
	latest, err := fetchClaudeRelease(ctx, channel)
	if ctx.Err() != nil {
		return
	}
	e.updates.Lock()
	if saveErr := recordClaudeRelease(channel, latest, err, time.Now()); saveErr != nil {
		log.Printf("claude release: %v", saveErr)
	}
	e.updates.Unlock()
}

func refreshProgram(ctx context.Context, name string) error {
	if name == "claude" {
		program, native := claudeProgram()
		if program == "" {
			return nil
		}
		version, err := programVersion(ctx, program)
		if err != nil {
			return err
		}
		state := readProgram("claude")
		state.Version, state.At, state.NonNative = version, time.Now().Unix(), !native
		state.AutoUpdate = native && claudeAutoUpdateEnabled()
		if !native {
			state.Latest, state.Channel, state.LatestAt, state.LatestError = "", "", 0, ""
		}
		return saveProgram("claude", state)
	}
	if name == "agy" {
		program, found := launcher.AgyProgram()
		if !found {
			return nil
		}
		version, err := programVersionWithEnv(ctx, program, agyVersionEnv())
		if err != nil {
			return err
		}
		state := readProgram("agy")
		state.Version, state.At = version, time.Now().Unix()
		return saveProgram("agy", state)
	}
	program, err := codexBin()
	if err != nil {
		return nil
	}
	if _, err := os.Stat(program); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	version, err := programVersion(ctx, program)
	if err != nil {
		return err
	}
	state := readProgram(name)
	state.Version, state.At = version, time.Now().Unix()
	return saveProgram(name, state)
}

func (e *Executor) updateAgent(ctx context.Context, req action.Request) (detail string, err error) {
	if req.Kind == action.ClaudeUpdate && req.Scheduled && !claudeAutoUpdateEnabled() {
		return "", nil
	}
	if !e.updates.TryLock() {
		return "", errors.New("an agent update is already running")
	}
	defer e.updates.Unlock()
	name := "codex"
	if req.Kind == action.ClaudeUpdate {
		name = "claude"
	}
	defer func() {
		state := readProgram(name)
		state.UpdateError = ""
		if err != nil {
			state.UpdateError = err.Error()
		} else if req.Kind == action.ClaudeUpdate && state.LatestError != "" {
			state.LatestAt = 0
		}
		state.At = time.Now().Unix()
		if saveErr := saveProgram(name, state); saveErr != nil {
			err = errors.Join(err, saveErr)
		}
		if refreshErr := refreshProgram(ctx, name); refreshErr != nil {
			err = errors.Join(err, refreshErr)
		}
	}()
	if req.Kind == action.ClaudeUpdate {
		return e.updateClaude(ctx, req.Scheduled)
	}
	return e.updateCodex(ctx)
}

func fetchUpdate(ctx context.Context, url string, ceiling int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("package source answered %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, ceiling+1))
	if err == nil && int64(len(data)) > ceiling {
		err = errors.New("package source exceeded its size limit")
	}
	return data, err
}

func (e *Executor) updateCodex(ctx context.Context) (string, error) {
	root := standaloneCodex()
	current := filepath.Join(root, "current")
	program := filepath.Join(current, "bin", "codex")
	selected, err := codexBin()
	if err != nil {
		return "", err
	}
	if filepath.Clean(selected) != program {
		return "", fmt.Errorf("panel updates require AACP_CODEX=%s; the configured program is %s", program, selected)
	}
	// A new session must not start a daemon from the switched link before the
	// contract has accepted it or restored the previous installation.
	e.daemons.Lock()
	defer e.daemons.Unlock()
	// Share the host updater's lock during the handover. Its presence check is
	// not enough when it already started before the panel's timer was installed.
	lock, err := os.OpenFile(filepath.Join(root, ".atlas-update.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return "", errors.New("another codex updater holds the installation lock")
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	old, err := os.Readlink(current)
	if err != nil {
		return "", fmt.Errorf("the standalone current path must be a symlink: %w", err)
	}
	previous, err := selectedRelease(root)
	if err != nil {
		return "", err
	}
	data, err := fetchUpdate(ctx, codexSource.channel, 1<<20)
	if err != nil {
		return "", err
	}
	var channel struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal(data, &channel); err != nil {
		return "", err
	}
	latest := strings.TrimPrefix(channel.Tag, "rust-v")
	if !releaseNumber.MatchString(latest) {
		return "", errors.New("the codex channel did not name a release")
	}
	version, err := programVersion(ctx, program)
	if err != nil {
		return "", err
	}
	state := readProgram("codex")
	if version == latest && state.CheckedVersion == latest && state.Verdict == "passed" && state.UpdateError == "" && len(state.RestartPending) == 0 && daemonPackagesCurrent(ctx, latest) {
		return "Codex " + latest + " is current; its protocol passed the contract.", pruneReleases(root)
	}

	data, err = fetchUpdate(ctx, codexSource.installer, 2<<20)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "codex-update-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(script, data, 0o600); err != nil {
		return "", err
	}
	if version != latest {
		if err := installCodex(ctx, script, latest, ""); err != nil {
			return "", errors.Join(err, restoreCurrent(current, old))
		}
	}
	installed, err := programVersion(ctx, program)
	if err != nil || installed != latest {
		return "", errors.Join(fmt.Errorf("codex installed %q, expected %s: %v", installed, latest, err), restoreCurrent(current, old))
	}
	report, err := contract.Probe(ctx, program)
	state.CheckedVersion, state.Version = latest, latest
	if err != nil {
		state.Verdict, state.Detail = "failed", err.Error()
	} else {
		state.Verdict, state.Detail = "passed", report.Text()
		if report.Red() {
			state.Verdict = "failed"
		}
	}
	if state.Verdict == "failed" {
		if err := saveProgram("codex", state); err != nil {
			return "", errors.Join(err, restoreCurrent(current, old))
		}
		return "", errors.Join(fmt.Errorf("Codex %s failed the protocol contract; the previous link is restored. %s", latest, state.Detail), restoreCurrent(current, old))
	}
	if err := rememberRelease(root, previous); err != nil {
		return "", err
	}
	// A daemon outlives the executor. Restart it through the same transient unit
	// used for its first start, or it would inherit the executor's restrictions.
	// The accounts of a working contour share one directory of packages: it
	// is installed once, by its real path, and the daemon of every account
	// restarts on it.
	var failures []error
	var stopped []string
	state.RestartPending = map[string]string{}
	packages := map[string]error{}
	var roots []string
	kept := map[string]bool{}
	for _, home := range registry.CodexHomes() {
		name := home.Name()
		packageRoot := daemonPackages(home.Dir)
		err, done := packages[packageRoot]
		if !done {
			err = installDaemon(ctx, script, latest, home.Dir, packageRoot)
			packages[packageRoot] = err
			roots = append(roots, packageRoot)
			if err != nil {
				failures = append(failures, fmt.Errorf("codex package of %s: %w", name, err))
			}
		}
		if err != nil {
			continue
		}
		busy, running, err := e.restartCodex(ctx, program, home.Dir)
		if err != nil || busy > 0 {
			detail := fmt.Sprintf("restart pending: %d turns running", busy)
			if err != nil {
				detail = err.Error()
				failures = append(failures, fmt.Errorf("codex daemon %s: %w", name, err))
			}
			state.RestartPending[name] = detail
			kept[packageRoot] = true
			continue
		}
		if !running {
			stopped = append(stopped, name)
		} else if link := e.codex.Home(home.Dir); link != nil {
			wait, cancel := context.WithTimeout(ctx, daemonWait)
			err := link.ReadyVersion(wait, latest)
			cancel()
			if err != nil {
				failures = append(failures, err)
				kept[packageRoot] = true
				continue
			}
		}
		// The home of an account reads the hooks of its contour's shared/
		// through a link, and codex keys their trust by the path it reads
		// them at: each home is asked by its own path, never shared/ once.
		hooks, err := os.ReadFile(filepath.Join(home.Dir, "hooks.json"))
		if err == nil {
			_, err = install.CheckCodexHooks(ctx, program, home.Dir, hooks)
		}
		finding := contract.Finding{Place: "hooks/list " + name, Detail: "the installed panel hooks are present, trusted and enabled"}
		if err != nil {
			finding.Red, finding.Detail = true, err.Error()
			failures = append(failures, fmt.Errorf("codex hooks of %s: %w", name, err))
			kept[packageRoot] = true
		}
		report.Hooks = append(report.Hooks, finding)
	}
	// Old releases go once no daemon of the directory may still need them.
	for _, root := range roots {
		if packages[root] == nil && !kept[root] {
			failures = append(failures, pruneReleases(root))
		}
	}
	state.Detail = report.Text()
	for _, name := range stopped {
		state.Detail += "\n" + name + ": daemon not running; no restart needed"
	}
	if report.Red() {
		state.Verdict = "failed"
	}
	if len(state.RestartPending) == 0 && errors.Join(failures...) == nil {
		failures = append(failures, pruneReleases(root))
	}
	failures = append(failures, saveProgram("codex", state))
	if err := errors.Join(failures...); err != nil {
		return "", err
	}
	detail := "Codex " + latest + " updated; idle daemons restarted.\n" + state.Detail
	for name, pending := range state.RestartPending {
		detail += "\n" + name + ": " + pending
	}
	return detail, nil
}

func (e *Executor) restartCodex(ctx context.Context, program, home string) (busy int, running bool, err error) {
	// A home whose control socket takes no connection has no daemon, as the
	// start of a codex session decides too, and the next start takes the
	// selected package; a link that has not polled a live daemon is still
	// unsafe to restart.
	if !codex.Running(home) {
		return 0, false, nil
	}
	restart := func() error {
		args := daemonArgs(cleanEnv(os.Environ()), program, home, home, e.cores, e.tasks)
		args[len(args)-1] = "restart"
		cmd := exec.CommandContext(ctx, systemdRunPath(), args...)
		cmd.Env = cleanEnv(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("daemon restart: %w: %s", err, shortenLines(string(out)))
		}
		return nil
	}
	if link := e.codex.Home(home); link != nil {
		busy, err := link.RestartIdle(restart)
		return busy, true, err
	}
	return 0, true, errors.New("restart pending: daemon activity is not known")
}

// The native daemon owns a package in each home. Explicit releases clear its
// latest-channel selection, leaving automatic updates to the delivery timer.
func daemonProgram(home string) string {
	return filepath.Join(home, "packages", "app-server-daemon", "current", "bin", "codex")
}

// daemonPackages is the directory of the daemon's packages of a home, where
// it really lies: the home of an account reaches the one of its contour's
// shared/ through a link.
func daemonPackages(home string) string {
	dir := filepath.Join(home, "packages", "app-server-daemon")
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	if real, err := filepath.EvalSymlinks(filepath.Dir(dir)); err == nil {
		return filepath.Join(real, filepath.Base(dir))
	}
	return dir
}

// installDaemon installs the release into the daemon's packages through a
// home of theirs, and keeps the release they had as the previous one.
// Lifecycle commands use the selected package of CODEX_HOME, regardless of the
// invoking CLI: installing only the shared CLI leaves these old.
func installDaemon(ctx context.Context, script, version, home, packageRoot string) error {
	previous, err := selectedRelease(packageRoot)
	if err != nil {
		return err
	}
	if err := installCodex(ctx, script, version, home); err != nil {
		return err
	}
	installed, err := programVersion(ctx, daemonProgram(home))
	if err != nil || installed != version {
		return fmt.Errorf("reports %q, expected %s: %v", installed, version, err)
	}
	return rememberRelease(packageRoot, previous)
}

func daemonPackagesCurrent(ctx context.Context, version string) bool {
	for _, home := range registry.CodexHomes() {
		got, err := programVersion(ctx, daemonProgram(home.Dir))
		if err != nil || got != version {
			return false
		}
	}
	return true
}

func installCodex(ctx context.Context, script, version, home string) error {
	shim := filepath.Join(standaloneCodex(), "bin")
	if home == "" {
		if err := os.MkdirAll(shim, 0o755); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, "sh", script, "--release", version)
	cmd.Env = updateEnvironment(shim, home)
	// A cancelled shell must not leave its downloader switching current after
	// the caller has restored the previous link.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("codex installation: %w: %s", err, shortenLines(string(out)))
	}
	return nil
}

func updateEnvironment(shim, home string) []string {
	var env []string
	for _, item := range cleanEnv(os.Environ()) {
		key, _, _ := strings.Cut(item, "=")
		if key == "CODEX_HOME" || key == "CODEX_RELEASE" || key == "CODEX_NON_INTERACTIVE" || key == "PATH" || strings.HasPrefix(key, "CODEX_INSTALL") {
			continue
		}
		env = append(env, item)
	}
	env = append(env, "CODEX_NON_INTERACTIVE=1", "CODEX_INSTALL_DIR="+shim, "PATH="+os.Getenv("PATH")+string(os.PathListSeparator)+shim)
	if home != "" {
		env = append(env, "CODEX_HOME="+home, "CODEX_INSTALL_DAEMON_ONLY=1")
	}
	return env
}

func restoreCurrent(path, old string) error {
	tmp := path + ".aacpanel"
	if err := os.Symlink(old, tmp); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, path)
}
