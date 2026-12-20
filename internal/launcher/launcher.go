// Package launcher starts a claude session in tmux and opens a terminal window to it.
package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/schema"
	"aacpanel/internal/stream"
)

// Spec describes what to launch.
type Spec struct {
	Dir     string `json:"dir"`
	Session string `json:"session"`
	Resume  string `json:"resume,omitempty"`
	// RanIn is the directory the resumed conversation ran in, when it goes on
	// in Dir because that one is gone: its transcript is carried under Dir's
	// project first, for claude reads one only under its own.
	RanIn string `json:"ranIn,omitempty"`
	// IntentKey selects the saved session message; empty preserves the supplied
	// launch, as a transport switch or a continuation with its own words needs.
	IntentKey string          `json:"intentKey,omitempty"`
	Launch    json.RawMessage `json:"launch,omitempty"`
	ClaudeBin string          `json:"claudeBin,omitempty"`
	ConfigDir string          `json:"configDir,omitempty"`
	// ConfigOverride pairs a real binary with the account of a background session.
	ConfigOverride bool `json:"configOverride,omitempty"`
	// Parent is the session that had this one opened, by its name. The
	// session carries it in its environment as ParentEnv, where the
	// collector reads it; a session on the stream keeps it in what its
	// holder was started with as well.
	Parent string `json:"parent,omitempty"`
	// Role is the role the session that opened this one gives it. It is kept
	// under the name the session comes up under, a free one after a taken
	// name, before claude starts: the server tells the session its role at
	// the first handshake. Without it the session keeps the role its name has.
	Role *action.OpenRole `json:"role,omitempty"`
	// ReplaceConversation and ReplaceTmux identify a live session being
	// replaced in place so freeName does not treat the outgoing session's name
	// as taken while the replacement opens first.
	ReplaceConversation string `json:"replaceConversation,omitempty"`
	ReplaceTmux         string `json:"replaceTmux,omitempty"`
	// Resumed or replaced stream holders recover undelivered messages and peer
	// letters; on a fresh restart PendingFrom names the previous conversation id.
	PendingFrom string `json:"pendingFrom,omitempty"`
	// Codex starts codex in tmux on a thread instead of claude.
	Codex *CodexSpec `json:"codex,omitempty"`
	// Agy starts an agy ACP session under its holder instead of claude.
	Agy *AgySpec `json:"agy,omitempty"`
}

// Report describes what came out of a launch.
type Report struct {
	Session  string   `json:"session"`
	Dir      string   `json:"dir"`
	Konsole  int      `json:"konsole"`
	Agent    int      `json:"agent"`
	Leaks    []string `json:"leaks,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Intent   string   `json:"intent,omitempty"`
	// How the session is kept: in tmux, or on the stream under a holder.
	Transport string `json:"transport,omitempty"`
	// The conversation id of a session on the stream: its holder is found by it.
	Conversation string `json:"conversation,omitempty"`
}

const (
	tmuxEnv         = "AACP_TMUX"
	terminalEnv     = "AACP_TERMINAL"
	defaultTerminal = "konsole"
	terminalAutoEnv = "AACP_TERMINAL_AUTO"
	claudeEnv       = "AACP_CLAUDE"
	startWait       = 15 * time.Second
)

// startPoll is a variable so package tests can poll fakes quickly.
var startPoll = 200 * time.Millisecond

// Run starts the session and reports what happened.
func Run(ctx context.Context, spec Spec) (Report, error) {
	if spec.Dir == "" || !strings.HasPrefix(spec.Dir, "/") {
		return Report{}, fmt.Errorf("project directory %q is not absolute", spec.Dir)
	}
	if spec.Codex != nil {
		return runCodex(ctx, spec)
	}
	if spec.Agy != nil {
		return runAgy(ctx, spec)
	}

	if err := carryTranscript(spec.RanIn, spec.Dir, spec.Resume); err != nil {
		return Report{}, err
	}
	if err := checkResume(spec.Dir, spec.Resume); err != nil {
		return Report{}, err
	}

	params, warns := parseParams(spec.Launch)
	// A conversation that goes on is claude's whatever the project says now;
	// a new one of a project whose agent is codex or agy is not claude's to start.
	if (params.Agent == schema.AgentCodex || params.Agent == schema.AgentAgy) && spec.Resume == "" {
		return Report{}, fmt.Errorf("the project's agent is %s, and claude is not started in its place", params.Agent)
	}

	choice, err := claudeBin(spec.ClaudeBin)
	if err != nil {
		return Report{}, err
	}
	configBin := spec.ClaudeBin
	if spec.ConfigOverride {
		configBin = ""
	}
	configDir, err := contourConfig(configBin, spec.ConfigDir)
	if err != nil {
		return Report{}, err
	}
	choice = choice.named(spec.ConfigOverride, configDir)
	if choice.Warn != "" {
		warns = append(warns, choice.Warn)
	}
	// An account on its token whose token is not there does not start: on
	// the sign-in of its home it would run as another account.
	token, onToken, err := accounttoken.OfHome(configDir)
	if err != nil {
		return Report{}, err
	}
	if onToken && params.RemoteControl != nil && *params.RemoteControl {
		params.RemoteControl = nil
		warns = append(warns, "Remote Control is off: an account on a token has no bridge to claude.ai")
	}

	modeWarn, err := checkPermissionMode(ctx, spec.Dir, choice.Path, params.PermissionMode)
	if err != nil {
		return Report{}, err
	}
	if modeWarn != "" {
		warns = append(warns, modeWarn)
	}

	params, toolsWarn := withToolsIn(params, configDir, spec.Dir)
	if toolsWarn != "" {
		warns = append(warns, toolsWarn)
	}

	var except []string
	if spec.ReplaceConversation != "" {
		except = []string{spec.ReplaceConversation}
	}
	name, err := freeName(spec.Session, takenNamesExcept(except, spec.ReplaceTmux))
	if err != nil {
		return Report{}, err
	}

	host := hostcfg.Load()
	env, envWarns := childEnv(os.Environ(), withoutAutoCompact(params), host.Display, host.Lang, configDir)
	env = signedWith(withParent(env, spec.Parent), configDir, token, onToken)
	params.Intent, err = sessionMessage(spec, name, env, params.Intent)
	if err != nil {
		warns = append(warns, err.Error())
	}
	if choice.OffRoute && params.Intent != "" {
		params.Intent = ""
		warns = append(warns, "the opening message was not sent: the session started outside its "+
			"profile's route, and the first message would have started work in another account")
	}

	warns = append(warns, envWarns...)
	if warn := keepRole(spec, name, env); warn != "" {
		warns = append(warns, warn)
	}

	drop, dropWarns, err := writeSessionEnv(env)
	if err != nil {
		return Report{}, err
	}
	defer drop.remove()
	warns = append(warns, dropWarns...)

	if params.Transport == TransportStream {
		params.chrome = chromeByDefault(env)
		return runStream(ctx, spec, params, name, choice.Path, drop, warns)
	}

	delivery := params
	delivery.Intent = openingMessage(spec.IntentKey, params.Intent)
	windowPID, startWarns, err := start(spec.Dir, name, choice.Path, claudeArgs(name, spec.Resume, delivery), drop, true)
	if err != nil {
		return Report{}, err
	}
	warns = append(warns, startWarns...)

	agent, err := waitPane(ctx, name)
	if err != nil {
		return Report{}, err
	}

	report := Report{
		Session:   name,
		Dir:       spec.Dir,
		Konsole:   konsoleOf(agent),
		Agent:     agent,
		Leaks:     leaks(agent),
		Warnings:  warns,
		Intent:    params.Intent,
		Transport: TransportTmux,
	}
	if report.Konsole == 0 {
		report.Konsole = windowPID
	}
	return report, nil
}

// runStream starts a session on the stream protocol: claude under a holder
// instead of a terminal in tmux, and no window — there is no screen to open
// one to.
func runStream(ctx context.Context, spec Spec, params Params, name, bin string, env *sessionEnv, warns []string) (Report, error) {
	conversation := spec.Resume
	if conversation == "" {
		conversation = stream.NewSessionID()
	}
	keepLaunch := spec.Launch
	if action.IsPanelMessage(params.Intent) && len(keepLaunch) > 0 {
		var obj map[string]any
		if json.Unmarshal(keepLaunch, &obj) == nil {
			delete(obj, keyIntent)
			if stripped, err := json.Marshal(obj); err == nil {
				keepLaunch = stripped
			}
		}
	}
	launched, err := json.Marshal(Spec{Dir: spec.Dir, Session: name, Launch: keepLaunch,
		ClaudeBin: spec.ClaudeBin, ConfigDir: spec.ConfigDir, Parent: spec.Parent})
	if err != nil {
		return Report{}, err
	}
	held, err := startHolder(stream.Spec{
		Name:      name,
		Dir:       spec.Dir,
		SessionID: conversation,
		Argv:      append([]string{bin}, streamArgs(name, conversation, spec.Resume, params)...),
		Env:       env.vars,
		Intent:    openingMessage(spec.IntentKey, params.Intent),
		// Remote control is on only when the map says so, the same as in a terminal.
		RemoteControl: params.RemoteControl != nil && *params.RemoteControl,
		Resumed:       spec.Resume != "",
		PendingFrom:   spec.PendingFrom,
		Launched:      launched,
	})
	if err != nil {
		return Report{}, err
	}
	agent, err := waitAgent(ctx, name, held)
	if err != nil {
		return Report{}, err
	}
	return Report{
		Session:      name,
		Dir:          spec.Dir,
		Agent:        agent,
		Leaks:        leaks(agent),
		Warnings:     warns,
		Intent:       params.Intent,
		Transport:    TransportStream,
		Conversation: conversation,
	}, nil
}

// chromeByDefault says whether the account a session runs under turned
// Claude in Chrome on by default. The setting lies where claude itself reads
// it: .claude.json in the directory CLAUDE_CONFIG_DIR of the session names, or
// else in its home directory. A file that is not there or not read is off.
func chromeByDefault(env []string) bool {
	dir := envValue(env, "CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = envValue(env, "HOME")
	}
	if dir == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if err != nil {
		return false
	}
	var account struct {
		ChromeByDefault bool `json:"claudeInChromeDefaultEnabled"`
	}
	return json.Unmarshal(raw, &account) == nil && account.ChromeByDefault
}

// holderCommand is how the holder is started: this very binary in its
// holding mode. A test puts a program of its own here.
var holderCommand = func() (string, []string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", nil, fmt.Errorf("the executor does not know its own path: %w", err)
	}
	return self, []string{"-hold"}, nil
}

// startHolder starts the holder of a session and hands it what to hold. It
// is not waited for: it outlives the launcher the way the tmux server does,
// in a session of its own. What comes back is a channel that closes if it
// ends — a holder that dies before claude appears is a launch that failed,
// and waiting the full minute for a name that will not come says nothing.
func startHolder(spec stream.Spec) (<-chan string, error) {
	path, args, err := holderCommand()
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
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("the holder of session %s did not start: %w", spec.Name, err)
	}
	ended := make(chan string, 1)
	go func() {
		_ = cmd.Wait()
		said, _ := os.ReadFile(stream.LogPath(spec.SessionID))
		ended <- strings.TrimSpace(string(said))
		close(ended)
	}()
	return ended, nil
}

func tool(env, fallback string) string {
	if p := os.Getenv(env); p != "" {
		return p
	}
	return fallback
}

// start starts the session in tmux and opens a window to it. hold keeps the
// pane once its process ends, until waitPane lets it go.
func start(dir, name, bin string, args []string, env *sessionEnv, hold bool) (int, []string, error) {
	if err := startSession(dir, name, bin, args, env.path, hold); err != nil {
		return 0, nil, err
	}
	var warns []string
	if w := enableMouse(name); w != "" {
		warns = append(warns, w)
	}
	if !terminalAuto() {
		return 0, warns, nil
	}
	pid, _, err := openWindow(dir, name, "", withoutToken(env.vars))
	if err != nil {
		return 0, append(warns, err.Error()+
			"; the session itself did start — open a window to it with the button in the conversation header"), nil
	}
	return pid, warns, nil
}

func enableMouse(name string) string {
	tmuxBin := tool(tmuxEnv, "tmux")
	out, err := exec.Command(tmuxBin, "set-option", "-t", name, "mouse", "on").CombinedOutput()
	if err == nil {
		return ""
	}
	msg := fmt.Sprintf("mouse support was not enabled for session %s (%s): %v", name, tmuxBin, err)
	if said := strings.TrimSpace(string(out)); said != "" {
		msg += ": " + said
	}
	return msg + " — the terminal in the panel will scroll neither by wheel nor by swipe"
}

// sessionCommand is what the pane of a session runs: the environment of the
// launch read from its file, then claude in place of the shell that read it.
func sessionCommand(envFile, bin string, args []string) []string {
	return append([]string{"env", "-i", "sh", envFile, bin}, args...)
}

// Launched tells the pane of a session the launcher started by the command
// tmux keeps for it, as #{pane_start_command} gives it. tmux keeps the command
// a pane was started with for the pane's whole life, so a session started by
// hand — a shell, with or without claude typed into it — never carries it.
// A runtime directory with a space in its path is quoted by tmux and not
// recognised: such a session passes for one started by hand.
func Launched(startCommand string) bool {
	words := strings.Fields(startCommand)
	if len(words) < 5 || !slices.Equal(words[:3], []string{"env", "-i", "sh"}) {
		return false
	}
	file := words[3]
	return filepath.Base(file) == envFileName && strings.HasPrefix(filepath.Base(filepath.Dir(file)), envDirPrefix)
}

func startSession(dir, name, bin string, args []string, envFile string, hold bool) error {
	tmuxBin := tool(tmuxEnv, "tmux")

	argv := append([]string{"new-session", "-d", "-s", name, "-c", dir, "--"}, sessionCommand(envFile, bin, args)...)
	// tmux processes this command queue before reaping an exited pane, so a
	// process that ends at once is held all the same.
	if hold {
		argv = append(argv, ";", "set-option", "-w", "-t", paneTarget(name), "remain-on-exit", "on")
	}

	cmd := exec.Command(tmuxBin, argv...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		said := strings.TrimSpace(string(out))
		if said == "" {
			return fmt.Errorf("tmux did not start session %s (%s): %w", name, tmuxBin, err)
		}
		return fmt.Errorf("tmux did not start session %s (%s): %w: %s", name, tmuxBin, err, said)
	}
	return nil
}

type claudeChoice struct {
	Path     string
	Warn     string
	OffRoute bool
}

// named is the choice for a session whose config directory is given over any
// route: the directory names the account, and no route is left to miss.
func (c claudeChoice) named(override bool, configDir string) claudeChoice {
	if override && configDir != "" {
		c.Warn, c.OffRoute = "", false
	}
	return c
}

func claudeBin(fromMap string) (claudeChoice, error) {
	if fromMap != "" {
		if err := executable(fromMap); err != nil {
			return claudeChoice{}, fmt.Errorf(
				"this project's profile starts claude through %s, and there is no such file on the host: %w. "+
					"Until the path in the profile map is fixed, the session does not start at all — "+
					"starting it with your personal claude would move the work into another account silently",
				fromMap, err)
		}
		return claudeChoice{Path: fromMap}, nil
	}
	if p := os.Getenv(claudeEnv); p != "" {
		if err := executable(p); err != nil {
			return claudeChoice{}, fmt.Errorf(
				"the machine description starts claude through %s=%s, and there is no such file on the host: %w. "+
					"Until the path is fixed, the session does not start at all — starting it with the claude "+
					"from PATH would move the work into another account silently",
				claudeEnv, p, err)
		}
		return claudeChoice{Path: p}, nil
	}

	path, err := exec.LookPath("claude")
	if err != nil {
		return claudeChoice{}, fmt.Errorf(
			"claude not found: not in this project's profile, not in %s, not in PATH (%s): %w. "+
				"The panel calls claude with the PATH of its own unit, not the one "+
				"from your shell — put the path into %s of the machine description",
			claudeEnv, os.Getenv("PATH"), err, claudeEnv)
	}
	if len(registry.ContourDirs()) < 2 {
		return claudeChoice{Path: path}, nil
	}
	return claudeChoice{
		Path: path,
		Warn: "no profile wrapper found: not in the profile map, not in " + claudeEnv +
			" — the session was started with the first claude from PATH (" + path +
			"), that is, in your personal account",
		OffRoute: true,
	}, nil
}

func contourConfig(claudeBin, configDir string) (string, error) {
	if claudeBin != "" || configDir == "" {
		return "", nil
	}
	info, err := os.Stat(configDir)
	if err != nil {
		return "", fmt.Errorf(
			"this project's profile lives in %s, and there is no such directory on the host: %w. "+
				"Until the path in the profile map is fixed, the session does not start at all — "+
				"starting it with the personal directory would write the history into another account silently",
			configDir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("this project's profile lives in %s, and that is not a directory", configDir)
	}
	return configDir, nil
}

func executable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory, not a program", path)
	}
	if info.Mode()&0o111 == 0 {
		return fmt.Errorf("%s is not executable", path)
	}
	return nil
}

// namedAgent is the claude process started under the name of a session.
func namedAgent(name string) (int, bool) {
	for _, pid := range claudePIDs() {
		args := procArgs(pid)
		if oneShot(pid, args) {
			continue
		}
		if got, ok := argValue(args, "-n", "--name"); ok && got == name {
			return pid, true
		}
	}
	return 0, false
}

func noAgent(name string, waited time.Duration) error {
	return fmt.Errorf(
		"session %s did not start within %s: no claude process with that name appeared. "+
			"The terminal window may have opened and closed right away — look on the host",
		name, waited)
}

func waitAgent(ctx context.Context, name string, holder <-chan string) (int, error) {
	deadline := time.Now().Add(startWait)
	for {
		select {
		case said, ok := <-holder:
			if ok {
				if said == "" {
					said = "it left no word of why"
				}
				return 0, fmt.Errorf("session %s did not start: its holder ended before claude appeared — %s", name, said)
			}
			holder = nil
		default:
		}
		if pid, ok := namedAgent(name); ok {
			return pid, nil
		}
		if !time.Now().Before(deadline) {
			return 0, noAgent(name, startWait)
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("session %s did not start: the action ran out of time", name)
		case <-time.After(startPoll):
		}
	}
}
