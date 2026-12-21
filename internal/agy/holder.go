package agy

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/stream"
)

var (
	// How long agy acp may take to answer initialize and session/new.
	initWait = 90 * time.Second
	// How long a control request (set_config_option, set_mode) may wait.
	controlWait = 30 * time.Second
	// How long a closing session gets to finish session/close before SIGTERM.
	closeWait = 20 * time.Second
	// Largest request read on the Unix socket: a full batch of pictures from
	// the phone travels inline in base64, with room for its caption.
	maxRequest = int64(base64.StdEncoding.EncodedLen(action.FilesBytesMax)) + 1<<20
	stderrKeep = 4 << 10
	startGrace = time.Minute
	// How long send waits after writing a mid-turn steer session/prompt for
	// agy acp to yield the earlier prompt or return an immediate RPC refusal.
	steerAckWait = 250 * time.Millisecond
)

const (
	maxDelivered = 64
	// maxModelErrorRetries caps automatic continuation turns after a mid-stream
	// model error (PLANNER_RESPONSE status ERROR) per turn chain.
	maxModelErrorRetries = 1
)

// Holder keeps one `agy acp` child process alive, manages its Unix socket and
// state file, auto-approves allowed panel MCP tools, and serializes turns.
type Holder struct {
	spec         Spec
	cmd          *exec.Cmd
	client       *Client
	allowedTools map[string]bool
	askTools     map[string]bool

	runCtx    context.Context
	runCancel context.CancelFunc
	resetMu   sync.Mutex
	// sendMu serializes mid-turn steer handshakes without holding h.mu.
	// Lock order is always sendMu -> h.mu.
	sendMu sync.Mutex

	mu                 sync.Mutex
	state              State
	runningPrompt      bool
	turnID             string
	turnAnswerAskID    string
	turnLastErr        error
	turnLastStop       string
	turnLastStep       string
	turnCanceled       bool
	modelRetries       int
	modelRetryLastStep string
	turnSent           chan struct{}
	turnDone           chan struct{}
	nextPromptSeq      uint64
	activePrompts      map[uint64]*activePrompt
	latestPrompt       *activePrompt
	updateSeq          uint64
	delivered          []string
	draining           bool
	drainAgain         bool
	answeredPerms      map[string]bool
	beforeTurnSentWait func() // test hook invoked before waiting on turnSent
	// turnMsg accumulates text chunks for the active turn in memory only so
	// conversation text never enters the holder's Summary state file.
	turnMsg        strings.Builder
	letters        []string
	panel          []string
	closing        bool
	closeAfterTurn bool
	resetting      bool
	askArgs        map[string]json.RawMessage
	// Active socket listener and paths follow in-process session/new resets.
	ln         net.Listener
	socketPath string
	logPath    string

	// One writer of the state file at a time so two concurrent updates never
	// race on the same temp file rename.
	saveMu    sync.Mutex
	statePath string
	finished  bool
	// outbox is the queue file last written and its body, so an update that
	// leaves the queue as it was writes nothing.
	outbox, outboxBody string

	// pendingMu serializes reads and writes of the private pending-input file
	// (agy-pending/<sid>.json). Lock order is sendMu/resetMu -> pendingMu -> mu;
	// saveMu and pendingMu are never nested.
	pendingMu         sync.Mutex
	pendingFile       string
	pendingBody       string
	dropPendingOnExit bool

	stderr *tail
	log    *os.File
	clean  bool

	bgSeq        uint64
	bgCheckedSeq uint64
	bgCheckCh    chan struct{}
	mcpMatch     *mcpMatcher
	selfExe      string
	selfReal     string
}

type promptSource uint8

const (
	sourceDirect promptSource = iota
	sourceQueue
	sourceLetter
	sourcePanel
	sourceModelRetry
)

type turnInput struct {
	text            string
	images          []Image
	answerToolUseID string
}

type activePrompt struct {
	seq              uint64
	steer            bool
	source           promptSource
	uuid             string
	since            time.Time
	input            turnInput
	soleOwnerUpdates uint64
	done             chan struct{}
	outcome          chan bool
}

// Run starts `agy acp` under a holder, completes the ACP handshake and initial
// configuration, serves its Unix control socket, and returns when the child
// exits.
func Run(ctx context.Context, spec Spec) error {
	if err := checkSpec(spec); err != nil {
		writeReady(spec.ReadyPath, Ready{Error: err.Error()})
		return err
	}
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		err = fmt.Errorf("the directory of the held sessions was not made: %w", err)
		writeReady(spec.ReadyPath, Ready{Error: err.Error()})
		return err
	}

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	selfExe, _ := os.Executable()
	selfReal := ""
	if selfExe != "" {
		if resolved, err := filepath.EvalSymlinks(selfExe); err == nil {
			selfReal = resolved
		}
	}

	h := &Holder{
		spec:          spec,
		allowedTools:  panelToolAllowlist(spec.AllowedTools),
		askTools:      panelToolAllowlist(spec.AskTools),
		runCtx:        runCtx,
		runCancel:     runCancel,
		askArgs:       map[string]json.RawMessage{},
		activePrompts: map[uint64]*activePrompt{},
		answeredPerms: map[string]bool{},
		stderr:        &tail{limit: stderrKeep},
		bgCheckCh:     make(chan struct{}, 1),
		mcpMatch:      newMCPMatcher(spec.Home, spec.MCPServers),
		selfExe:       selfExe,
		selfReal:      selfReal,
		state: State{
			Summary: Summary{
				Summary: stream.Summary{
					Protocol:    Protocol,
					Name:        spec.Name,
					SessionID:   spec.SessionID,
					Holder:      os.Getpid(),
					Started:     time.Now(),
					Waiting:     []string{},
					WaitingUses: []string{},
					Queued:      []stream.QueueRef{},
				},
				Agent:   Agent,
				CWD:     spec.Dir,
				Contour: spec.Contour,
				AgyHome: spec.Home,
				Parent:  spec.Parent,
			},
			Pending:       []Pending{},
			Queue:         []Queued{},
			Models:        []Model{},
			Modes:         []ModeOption{},
			ConfigOptions: []ConfigOption{},
			Commands:      []Command{},
			Launched:      spec.Launched,
			Said:          spec.Resumed,
		},
	}

	if err := h.startChild(); err != nil {
		writeReady(spec.ReadyPath, Ready{Error: err.Error()})
		return err
	}

	exit := make(chan error, 1)
	go func() { exit <- h.cmd.Wait() }()

	if err := h.handshake(runCtx); err != nil {
		if said := strings.TrimSpace(h.stderr.String()); said != "" {
			err = fmt.Errorf("%w (stderr: %.300s)", err, said)
		}
		writeReady(spec.ReadyPath, Ready{Error: err.Error()})
		h.stopChild(exit)
		return err
	}

	sid := h.sessionID()
	ln, err := listen(sid)
	if err != nil {
		writeReady(spec.ReadyPath, Ready{Error: err.Error()})
		h.stopChild(exit)
		return err
	}
	logPath := stream.LogPath(sid)
	h.mu.Lock()
	h.ln = ln
	h.socketPath = stream.SocketPath(sid)
	h.logPath = logPath
	h.mu.Unlock()
	h.statePath = stream.StatePath(sid)
	h.log, _ = os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	defer h.cleanup()

	h.logf("agy acp started, pid %d, session %s", h.cmd.Process.Pid, sid)
	pendingFrom := ""
	switch {
	case spec.Resumed && !spec.Fork:
		pendingFrom = sid
	case spec.PendingFrom != "" && !spec.Fork:
		pendingFrom = spec.PendingFrom
	}
	if pendingFrom != "" {
		h.loadPending(pendingFrom)
		if pendingFrom != sid {
			// Persist adopted items under the new conversation id before
			// removing the old pending file, and before starting any turn or
			// signalling readiness. If writing fails, syncPending keeps the old
			// file intact.
			h.syncPending()
		}
	}

	// Record helper ownership before signalling readiness or starting any
	// opening or restored turn so a fast or failed first turn never misses its
	// report.
	if h.spec.Owner != nil && h.spec.Owner.Conversation != "" {
		if err := stream.KeepOpened(sid, stream.OpenedSession{
			SessionOwner: *h.spec.Owner,
			Session:      h.spec.Name,
			SessionID:    sid,
			Agent:        Agent,
			Profile:      h.spec.Contour,
		}); err != nil {
			h.logf("opening record was not saved before first turn: %v", err)
		}
	}

	h.pollBgProcs(false)
	h.mu.Lock()
	if strings.TrimSpace(spec.Intent) != "" {
		h.startTurnLocked(turnInput{text: spec.Intent}, newUUID(), sourceDirect)
	} else {
		h.pumpLocked(false)
	}
	h.triggerSteerDrainLocked()
	h.mu.Unlock()
	h.saveSummary()

	watchCtx, watchCancel := context.WithCancel(runCtx)
	watchDone := make(chan struct{})
	defer func() {
		watchCancel()
		<-watchDone
	}()
	go h.watchBgProcs(watchCtx, watchDone)

	go h.serve(ln)

	writeReady(spec.ReadyPath, Ready{
		SessionID: sid,
		PID:       h.cmd.Process.Pid,
		Holder:    os.Getpid(),
	})

	select {
	case err := <-exit:
		h.exited(err)
		h.waitTurnDone()
		return nil
	case <-runCtx.Done():
		h.shutdown(exit)
		return nil
	}
}

func (h *Holder) waitTurnDone() {
	h.mu.Lock()
	turnDone := h.turnDone
	h.mu.Unlock()
	if turnDone == nil {
		return
	}
	select {
	case <-turnDone:
	case <-time.After(2 * time.Second):
	}
}

func checkSpec(spec Spec) error {
	switch {
	case strings.TrimSpace(spec.Name) == "":
		return errors.New("the session has no name")
	case !filepath.IsAbs(spec.Dir):
		return fmt.Errorf("the project directory %q is not absolute", spec.Dir)
	case !filepath.IsAbs(spec.Home):
		return fmt.Errorf("the agy data directory %q is not absolute", spec.Home)
	case len(spec.Argv) == 0:
		return errors.New("there is no command to start")
	case spec.Resumed && !uuidLike(spec.SessionID):
		return fmt.Errorf("the resumed session id %q is not a uuid", spec.SessionID)
	case spec.Fork && !spec.Resumed:
		return errors.New("forking a session requires a resumed conversation id")
	case spec.Fork && spec.Load:
		return errors.New("a session cannot use both fork and load")
	case spec.SwitchedFrom != "" && !uuidLike(spec.SwitchedFrom):
		return fmt.Errorf("the previous session id %q is not a uuid", spec.SwitchedFrom)
	case spec.PendingFrom != "" && !uuidLike(spec.PendingFrom):
		return fmt.Errorf("the previous pending session id %q is not a uuid", spec.PendingFrom)
	case spec.Model != "" && !IsGeminiModel(spec.Model):
		return fmt.Errorf("model %q is not a Gemini model", spec.Model)
	case spec.Mode != "" && !slices.Contains(Modes, spec.Mode):
		return fmt.Errorf("agy has no mode %q; it has %s", spec.Mode, strings.Join(Modes, ", "))
	}
	return nil
}

func listen(sessionID string) (net.Listener, error) {
	path := stream.SocketPath(sessionID)
	if conn, err := net.DialTimeout("unix", path, time.Second); err == nil {
		_ = conn.Close()
		return nil, fmt.Errorf("the conversation %s is already held by a live session", sessionID)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("the socket of the session was not opened: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("the socket of the session was not closed to others: %w", err)
	}
	return ln, nil
}

func (h *Holder) startChild() error {
	cmd := exec.Command(h.spec.Argv[0], h.spec.Argv[1:]...)
	cmd.Dir = h.spec.Dir
	if len(h.spec.Env) > 0 {
		cmd.Env = h.spec.Env
	}
	cmd.Stderr = h.stderr
	// Its own process group so signals meant for the holder never terminate
	// agy abruptly before session/close runs.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("agy acp did not start: %w", err)
	}
	h.cmd = cmd
	h.mu.Lock()
	h.state.PID = cmd.Process.Pid
	h.mu.Unlock()
	h.client = NewClient(stdin, stdout, h.onNotifySafely, h.onRequestSafely)
	return nil
}

// handshake runs initialize, opens or resumes the ACP session, caches the
// filtered Gemini catalog, and reapplies requested model/effort/mode (required
// after session/resume too, because agy resets them to defaults on resume).
func (h *Holder) handshake(ctx context.Context) error {
	initCtx, cancel := context.WithTimeout(ctx, initWait)
	defer cancel()

	initRes, err := h.client.Initialize(initCtx)
	if err != nil {
		return fmt.Errorf("agy acp initialize failed: %w", err)
	}
	recordRelease(h.spec.Contour, h.spec.Home, initRes.AgentInfo.Version)

	var sessRes SessionResult
	switch {
	case h.spec.Resumed && h.spec.Fork:
		sessRes, err = h.client.ForkSession(initCtx, h.spec.SessionID, h.spec.Dir, h.spec.MCPServers)
	case h.spec.Resumed && h.spec.Load:
		sessRes, err = h.client.LoadSession(initCtx, h.spec.SessionID, h.spec.Dir, h.spec.MCPServers)
	case h.spec.Resumed:
		sessRes, err = h.client.ResumeSession(initCtx, h.spec.SessionID, h.spec.Dir, h.spec.MCPServers)
	default:
		sessRes, err = h.client.NewSession(initCtx, h.spec.Dir, h.spec.MCPServers)
	}
	if err != nil {
		return fmt.Errorf("agy acp session open failed: %w", err)
	}

	sid := sessRes.SessionID
	if sid == "" && h.spec.Resumed && !h.spec.Fork {
		sid = h.spec.SessionID
	}
	if !uuidLike(sid) {
		return fmt.Errorf("agy acp returned invalid session id %q", sid)
	}
	if h.spec.Fork && sid == h.spec.SessionID {
		return fmt.Errorf("agy acp session/fork returned the source conversation id %q", sid)
	}

	filteredOpts := FilterConfigOptions(sessRes.ConfigOptions)
	var avail []AvailableModel
	if sessRes.Models != nil {
		avail = sessRes.Models.AvailableModels
	}
	models := ModelsFromSession(avail, filteredOpts)
	modes := []ModeOption{}
	if sessRes.Modes != nil && len(sessRes.Modes.AvailableModes) > 0 {
		modes = slices.Clone(sessRes.Modes.AvailableModes)
	}

	h.mu.Lock()
	h.state.SessionID = sid
	h.state.Transcript = TranscriptPath(h.spec.Home, sid)
	if h.spec.SwitchedFrom != "" && h.spec.SwitchedFrom != sid {
		now := time.Now()
		h.state.SwitchedFrom = h.spec.SwitchedFrom
		h.state.SwitchedAt = &now
	}
	h.state.AgentVersion = initRes.AgentInfo.Version
	h.state.Models = models
	h.state.Modes = modes
	h.applyConfigOptionsLocked(filteredOpts)
	if h.state.Mode == "" && sessRes.Modes != nil {
		h.state.Mode = sessRes.Modes.CurrentModeID
	}
	if h.state.Model == "" && sessRes.Models != nil && IsGeminiModel(sessRes.Models.CurrentModelID) {
		base, eff := SplitModelID(sessRes.Models.CurrentModelID)
		h.state.Model = base
		if h.state.Effort == "" {
			h.state.Effort = eff
		}
	}
	h.mu.Unlock()

	_ = KeepModels(models, time.Now())

	// Apply requested initial model, effort and mode.
	wantModel := strings.TrimSpace(h.spec.Model)
	wantEffort := strings.TrimSpace(h.spec.Effort)
	if wantModel != "" {
		base, sufEffort := SplitModelID(wantModel)
		if wantEffort == "" && sufEffort != "" {
			wantEffort = sufEffort
		}
		if base != h.currentModel() {
			opts, err := h.client.SetConfigOption(initCtx, sid, "model", base)
			if err != nil {
				return fmt.Errorf("agy acp could not set model %q: %w", base, err)
			}
			h.applyConfigOptions(opts)
		}
	}
	if wantEffort != "" && h.hasConfigOption("thought_level") && wantEffort != h.currentEffort() {
		opts, err := h.client.SetConfigOption(initCtx, sid, "thought_level", wantEffort)
		if err != nil {
			return fmt.Errorf("agy acp could not set thought_level %q: %w", wantEffort, err)
		}
		h.applyConfigOptions(opts)
	}
	if wantMode := strings.TrimSpace(h.spec.Mode); wantMode != "" && wantMode != h.currentMode() {
		opts, err := h.client.SetConfigOption(initCtx, sid, "mode", wantMode)
		if err != nil {
			return fmt.Errorf("agy acp could not set mode %q: %w", wantMode, err)
		}
		h.applyConfigOptions(opts)
	}
	return nil
}

func (h *Holder) sessionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.SessionID
}

func (h *Holder) currentModel() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.Model
}

func (h *Holder) currentEffort() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.Effort
}

func (h *Holder) currentMode() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.Mode
}

func (h *Holder) hasConfigOption(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, opt := range h.state.ConfigOptions {
		if opt.ID == id {
			return true
		}
	}
	return false
}

func (h *Holder) applyConfigOptions(opts []ConfigOption) {
	if len(opts) == 0 {
		return
	}
	filtered := FilterConfigOptions(opts)
	h.mu.Lock()
	h.applyConfigOptionsLocked(filtered)
	h.mu.Unlock()
	h.saveSummary()
}

// applyConfigOptionsLocked updates Model, Effort, Mode and ConfigOptions from
// a filtered ACP configOptions slice. Called under h.mu.
func (h *Holder) applyConfigOptionsLocked(opts []ConfigOption) {
	if len(opts) == 0 {
		return
	}
	h.state.ConfigOptions = opts
	hasThought := false
	for _, opt := range opts {
		switch opt.ID {
		case "model":
			if opt.CurrentValue != "" {
				base, eff := SplitModelID(opt.CurrentValue)
				h.state.Model = base
				if eff != "" {
					h.state.Effort = eff
				}
			}
		case "thought_level":
			hasThought = true
			h.state.Effort = opt.CurrentValue
		case "mode":
			if opt.CurrentValue != "" {
				h.state.Mode = opt.CurrentValue
			}
		}
	}
	// Models like Orchestrator drop thought_level from configOptions entirely.
	if !hasThought {
		h.state.Effort = ""
	}
}

// ------------------------------------------------------------ reading agy acp

var (
	faultInNotify  = func(string, json.RawMessage) {}
	faultInRequest = func(Request) {}
)

func (h *Holder) onNotifySafely(method string, params json.RawMessage) {
	defer func() {
		if p := recover(); p != nil {
			h.logf("handling %s notification failed, skipped: %v\n%s", method, p, debug.Stack())
		}
	}()
	faultInNotify(method, params)
	h.onNotify(method, params)
}

func (h *Holder) onRequestSafely(req ServerRequest) {
	defer func() {
		if p := recover(); p != nil {
			h.logf("handling %s server request failed: %v\n%s", req.Method, p, debug.Stack())
		}
	}()
	h.onServerRequest(req)
}

func (h *Holder) onNotify(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var up UpdateParams
	if json.Unmarshal(params, &up) != nil {
		return
	}
	// Ignore updates belonging to another conversation, if any.
	sid := h.sessionID()
	if sid != "" && up.SessionID != "" && up.SessionID != sid {
		return
	}
	d := up.Update
	changed := false

	switch d.SessionUpdate {
	case "config_option_update":
		if len(d.ConfigOptions) > 0 {
			h.mu.Lock()
			h.applyConfigOptionsLocked(FilterConfigOptions(d.ConfigOptions))
			h.mu.Unlock()
			changed = true
		}
	case "current_mode_update":
		if d.CurrentModeID != "" {
			h.mu.Lock()
			h.state.Mode = d.CurrentModeID
			h.mu.Unlock()
			changed = true
		}
	case "available_commands_update":
		cmds := d.AvailableCommands
		if cmds == nil {
			cmds = []Command{}
		}
		h.mu.Lock()
		h.state.Commands = cmds
		h.mu.Unlock()
		changed = true
	case "session_info_update":
		if d.Title != "" {
			h.mu.Lock()
			h.state.Title = d.Title
			h.mu.Unlock()
			changed = true
		}
	case "usage_update":
		h.mu.Lock()
		h.updateSeq++
		if d.Size > 0 || d.Used > 0 {
			h.state.Context = &Context{Tokens: d.Used, Window: d.Size, At: time.Now()}
			changed = true
		}
		h.mu.Unlock()
	case "agent_message_chunk":
		var block ContentBlock
		ok := len(d.Content) > 0 && json.Unmarshal(d.Content, &block) == nil && block.Type == "text" && block.Text != ""
		h.mu.Lock()
		h.updateSeq++
		if ok {
			h.turnMsg.WriteString(block.Text)
		}
		h.mu.Unlock()
	case "tool_call":
		// Reset accumulated assistant prose when a tool runs so a helper turn
		// report carries only the final message rather than earlier progress.
		h.mu.Lock()
		h.updateSeq++
		h.turnMsg.Reset()
		h.mu.Unlock()
		changed = h.onToolUpdate(d)
	case "tool_call_update":
		h.mu.Lock()
		h.updateSeq++
		h.mu.Unlock()
		changed = h.onToolUpdate(d)
	}

	if changed {
		h.saveSummary()
	}
}

func (h *Holder) onToolUpdate(d UpdateDetail) bool {
	if d.Name == "ask_question" {
		raw := d.Args
		if len(raw) == 0 {
			raw = d.RawInput
		}
		switch d.Status {
		case "in_progress":
			if d.ToolCallID != "" && len(raw) > 0 {
				h.mu.Lock()
				h.askArgs[d.ToolCallID] = slices.Clone(raw)
				h.mu.Unlock()
			}
		case "pending":
			if len(raw) == 0 && d.ToolCallID != "" {
				h.mu.Lock()
				raw = h.askArgs[d.ToolCallID]
				h.mu.Unlock()
			}
			ask := parseAsk(h.sessionID(), d.ToolCallID, h.spec.Dir, raw, time.Now())
			if ask != nil {
				h.mu.Lock()
				h.state.Ask = ask
				h.mu.Unlock()
				return true
			}
		case "completed", "failed":
			h.mu.Lock()
			delete(h.askArgs, d.ToolCallID)
			if h.state.Ask != nil && (d.ToolCallID == "" || h.state.Ask.ToolUseID == d.ToolCallID) {
				h.state.Ask = nil
				h.triggerSteerDrainLocked()
				h.mu.Unlock()
				return true
			}
			h.mu.Unlock()
		}
		return false
	}
	completedStep := ""
	if d.Status == "completed" {
		completedStep = formatACPToolStep(d)
	}
	isBgCandidate := (d.Name == "run_command" || d.Kind == "execute" || d.Name == "") &&
		(d.Status == "completed" || d.Status == "failed")
	if d.ToolCallID != "" && (d.Status == "in_progress" || d.Status == "completed" || d.Status == "failed") {
		h.mu.Lock()
		if completedStep != "" {
			h.turnLastStep = completedStep
		}
		if isBgCandidate {
			h.bgSeq++
		}
		before := len(h.state.Pending)
		h.state.Pending = slices.DeleteFunc(h.state.Pending, func(p Pending) bool {
			return p.ToolUseID == d.ToolCallID
		})
		after := len(h.state.Pending)
		wasAnswered := h.answeredPerms[d.ToolCallID]
		if wasAnswered {
			delete(h.answeredPerms, d.ToolCallID)
		}
		if (before > 0 && after == 0) || (wasAnswered && after == 0) {
			h.triggerSteerDrainLocked()
		}
		h.mu.Unlock()
		if isBgCandidate {
			h.triggerBgCheck()
		}
		return after != before
	}
	if completedStep != "" || isBgCandidate {
		h.mu.Lock()
		if completedStep != "" {
			h.turnLastStep = completedStep
		}
		if isBgCandidate {
			h.bgSeq++
		}
		h.mu.Unlock()
		if isBgCandidate {
			h.triggerBgCheck()
		}
	}
	return false
}

func (h *Holder) onServerRequest(req ServerRequest) {
	if req.Method != "session/request_permission" {
		// Refuse unknown server requests immediately rather than hanging agy.
		go func() {
			_ = h.client.ReplyError(req.ID, -32601, fmt.Sprintf("the panel does not answer %s requests", req.Method))
		}()
		return
	}
	var params PermissionParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		go func() {
			_ = h.client.ReplyError(req.ID, -32602, "invalid permission request parameters")
		}()
		return
	}
	if sid := h.sessionID(); sid != "" && params.SessionID != "" && params.SessionID != sid {
		go func() {
			_ = h.client.ReplyError(req.ID, -32000, "the permission request belongs to a previous conversation")
		}()
		return
	}

	// Auto-approve panel MCP tools on the allowlist without writing a human
	// permit card or waiting for the person. In auto the person has let the
	// session act on its own, so every MCP tool goes through, the panel's and
	// other servers' alike, as in Claude's auto and a codex home that approves
	// its MCP tools.
	_, allowed := autoAllowedTool(params.ToolCall, h.allowedTools)
	mustAsk := mustAskPluginTool(params.ToolCall, h.allowedTools, h.askTools)
	if allowed || (!mustAsk && h.currentMode() == ModeAuto && mcpCall(params.ToolCall)) {
		if optID, found := pickAllowOption(params.Options); found {
			go func() {
				if err := h.client.ReplyPermission(req.ID, optID); err != nil {
					h.logf("auto-approving panel tool %s failed: %v", params.ToolCall.Name, err)
				}
			}()
			return
		}
	}

	input := params.ToolCall.Args
	if len(input) == 0 {
		input = params.ToolCall.RawInput
	}
	opts := params.Options
	if opts == nil {
		opts = []PermissionOption{}
	}
	p := Pending{
		RequestID: idKey(req.ID),
		Tool:      params.ToolCall.Name,
		ToolUseID: params.ToolCall.ToolCallID,
		Kind:      params.ToolCall.Kind,
		Title:     params.ToolCall.Title,
		Input:     input,
		Content:   params.ToolCall.Content,
		Locations: params.ToolCall.Locations,
		Options:   opts,
		Since:     time.Now(),
		rawID:     slices.Clone(req.ID),
	}
	h.mu.Lock()
	h.state.Pending = append(h.state.Pending, p)
	h.mu.Unlock()
	h.saveSummary()
}

// ------------------------------------------------------------ turns and queue

func promptBlocks(in turnInput) []ContentBlock {
	blocks := make([]ContentBlock, 0, 1+len(in.images))
	if in.text != "" {
		blocks = append(blocks, ContentBlock{Type: "text", Text: in.text})
	}
	for _, img := range in.images {
		if img.Data != "" {
			blocks = append(blocks, ContentBlock{Type: "image", MIMEType: img.MIMEType, Data: img.Data})
		}
	}
	return blocks
}

func isSteerRefusal(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || isQuotaError(err) {
		return false
	}
	var rpcErr *RPCError
	return errors.As(err, &rpcErr)
}

// canSteerTurnLocked reports whether the running turn itself can accept a
// mid-turn steer prompt, ignoring whether earlier messages wait in Queue.
func (h *Holder) canSteerTurnLocked() bool {
	return h.runningPrompt && len(h.activePrompts) > 0 &&
		!h.resetting && len(h.state.Pending) == 0 &&
		h.state.Ask == nil && h.state.Compacting == nil
}

func (h *Holder) canSteerLocked() bool {
	return h.canSteerTurnLocked() && len(h.panel) == 0 && len(h.state.Queue) == 0
}

func channelClosed(ch <-chan struct{}) bool {
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (h *Holder) addPromptLocked(steer bool, src promptSource, uuid string, since time.Time, in turnInput) *activePrompt {
	h.nextPromptSeq++
	p := &activePrompt{
		seq:              h.nextPromptSeq,
		steer:            steer,
		source:           src,
		uuid:             uuid,
		since:            since,
		input:            in,
		soleOwnerUpdates: h.updateSeq,
		done:             make(chan struct{}),
		outcome:          make(chan bool, 1),
	}
	h.activePrompts[p.seq] = p
	h.latestPrompt = p
	return p
}

func (h *Holder) highestActivePromptLocked() *activePrompt {
	var top *activePrompt
	for _, p := range h.activePrompts {
		if top == nil || p.seq > top.seq {
			top = p
		}
	}
	return top
}

func (h *Holder) recordDeliveredLocked(id string) {
	if id == "" || slices.Contains(h.delivered, id) {
		return
	}
	h.delivered = append(h.delivered, id)
	if len(h.delivered) > maxDelivered {
		h.delivered = h.delivered[len(h.delivered)-maxDelivered:]
	}
}

func (h *Holder) removeDeliveredLocked(id string) {
	if id == "" {
		return
	}
	h.delivered = slices.DeleteFunc(h.delivered, func(v string) bool { return v == id })
}

func (h *Holder) enqueueLocked(id, text string, images []Image, since time.Time) {
	h.state.Queue = append(h.state.Queue, Queued{
		UUID:   id,
		Text:   text,
		Images: slices.Clone(images),
		Since:  since,
	})
}

func (h *Holder) prependQueueLocked(id, text string, images []Image, since time.Time) {
	h.state.Queue = append([]Queued{{
		UUID:   id,
		Text:   text,
		Images: slices.Clone(images),
		Since:  since,
	}}, h.state.Queue...)
}

func (h *Holder) tryStartOrQueueLocked(text string, images []Image, id string) (handled, queued bool) {
	if !h.runningPrompt && !h.resetting && len(h.state.Pending) == 0 {
		askID := ""
		if h.state.Ask != nil {
			askID = h.state.Ask.ToolUseID
		}
		h.startTurnLocked(turnInput{text: text, images: slices.Clone(images), answerToolUseID: askID}, id, sourceDirect)
		return true, false
	}
	if !h.canSteerLocked() {
		h.enqueueLocked(id, text, images, time.Now())
		return true, true
	}
	return false, false
}

func (h *Holder) send(text string, images []Image, id string) (string, bool, bool, error) {
	if strings.TrimSpace(text) == "" && len(images) == 0 {
		return "", false, false, errors.New("the message is empty")
	}
	if id == "" {
		id = newUUID()
	} else if !uuidLike(id) {
		return "", false, false, fmt.Errorf("the message id %q is not a uuid", id)
	}
	isPanel := len(images) == 0 && action.IsPanelMessage(text)

	h.sendMu.Lock()
	defer h.sendMu.Unlock()

	for {
		h.mu.Lock()
		if h.closing || h.closeAfterTurn {
			h.mu.Unlock()
			return "", false, false, errors.New("the session is closing and takes no more input")
		}
		if isPanel {
			if !h.runningPrompt && !h.resetting && len(h.state.Pending) == 0 {
				h.startTurnLocked(turnInput{text: text}, "", sourcePanel)
				h.mu.Unlock()
				h.saveSummary()
				return id, false, false, nil
			}
			if !h.canSteerTurnLocked() || len(h.panel) > 0 {
				h.panel = append(h.panel, text)
				h.mu.Unlock()
				h.syncPending()
				h.saveSummary()
				return id, true, false, nil
			}
			if prevSent := h.turnSent; !channelClosed(prevSent) {
				hook := h.beforeTurnSentWait
				h.mu.Unlock()
				if hook != nil {
					hook()
				}
				select {
				case <-prevSent:
					continue
				case <-h.runCtx.Done():
					return "", false, false, errors.New("the session is closing and takes no more input")
				}
			}

			prev := h.latestPrompt
			sid := h.state.SessionID
			p := h.addPromptLocked(true, sourcePanel, "", time.Now(), turnInput{text: text})
			sent := make(chan struct{})
			h.turnSent = sent
			h.mu.Unlock()

			queued, err := h.sendSteerRPC(p, prev, sid, sent)
			if err != nil {
				return "", false, false, err
			}
			return id, queued, !queued, nil
		}
		if handled, queued := h.tryStartOrQueueLocked(text, images, id); handled {
			h.mu.Unlock()
			if queued {
				h.syncPending()
			}
			h.saveSummary()
			return id, queued, false, nil
		}
		if prevSent := h.turnSent; !channelClosed(prevSent) {
			hook := h.beforeTurnSentWait
			h.mu.Unlock()
			if hook != nil {
				hook()
			}
			// Wait for the active turn's prompt line to reach stdin before writing a
			// steer so the follow-up never overtakes the turn it steers, even if the
			// prior turn finished and pumpLocked started a new one while we waited.
			select {
			case <-prevSent:
				continue
			case <-h.runCtx.Done():
				return "", false, false, errors.New("the session is closing and takes no more input")
			}
		}

		prev := h.latestPrompt
		sid := h.state.SessionID
		p := h.addPromptLocked(true, sourceDirect, id, time.Now(), turnInput{text: text, images: slices.Clone(images)})
		h.recordDeliveredLocked(id)
		sent := make(chan struct{})
		h.turnSent = sent
		h.mu.Unlock()

		queued, err := h.sendSteerRPC(p, prev, sid, sent)
		if err != nil {
			return "", false, false, err
		}
		if queued {
			return id, true, false, nil
		}
		return id, false, true, nil
	}
}

func (h *Holder) sendSteerRPC(p, prev *activePrompt, sid string, sent chan struct{}) (queued bool, err error) {
	wait, err := h.client.StartCall("session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    promptBlocks(p.input),
	})
	close(sent)
	if err != nil {
		h.finishPrompt(p, PromptResult{}, err, true)
		return false, err
	}

	go func() {
		var res PromptResult
		waitErr := wait(h.runCtx, &res)
		h.finishPrompt(p, res, waitErr, false)
	}()

	var prevDone <-chan struct{}
	if prev != nil {
		prevDone = prev.done
	}
	timer := time.NewTimer(steerAckWait)
	defer timer.Stop()
	select {
	case q := <-p.outcome:
		return q, nil
	case <-prevDone:
		select {
		case q := <-p.outcome:
			if q {
				return true, nil
			}
		default:
		}
		return false, nil
	case <-timer.C:
		return false, nil
	case <-h.runCtx.Done():
		return false, errors.New("the session is closing and takes no more input")
	}
}

// triggerSteerDrainLocked schedules draining Queue into the active turn when a
// blocking permission or ask has cleared. Called under h.mu; never takes sendMu.
func (h *Holder) triggerSteerDrainLocked() {
	if h.closing || h.closeAfterTurn || !h.canSteerTurnLocked() {
		return
	}
	if len(h.panel) == 0 && len(h.state.Queue) == 0 && len(h.letters) == 0 && !h.draining {
		return
	}
	if h.draining {
		h.drainAgain = true
		return
	}
	h.draining = true
	h.drainAgain = false
	go h.drainQueueToTurn()
}

func (h *Holder) drainQueueToTurn() {
	h.sendMu.Lock()
	defer h.sendMu.Unlock()

	cleared := false
	defer func() {
		if !cleared {
			h.mu.Lock()
			h.draining = false
			h.drainAgain = false
			h.mu.Unlock()
		}
	}()

	for {
		h.mu.Lock()
		if h.closing || h.closeAfterTurn || !h.canSteerTurnLocked() || (len(h.panel) == 0 && len(h.state.Queue) == 0 && len(h.letters) == 0) {
			h.draining = false
			h.drainAgain = false
			cleared = true
			h.mu.Unlock()
			return
		}
		if prevSent := h.turnSent; !channelClosed(prevSent) {
			hook := h.beforeTurnSentWait
			h.mu.Unlock()
			if hook != nil {
				hook()
			}
			select {
			case <-prevSent:
				continue
			case <-h.runCtx.Done():
				return
			}
		}

		h.drainAgain = false
		prev := h.latestPrompt
		sid := h.state.SessionID
		var p *activePrompt
		switch {
		case len(h.panel) > 0:
			next := h.panel[0]
			h.panel = h.panel[1:]
			p = h.addPromptLocked(true, sourcePanel, "", time.Now(), turnInput{text: next})
		case len(h.state.Queue) > 0:
			q := h.state.Queue[0]
			h.state.Queue = h.state.Queue[1:]
			p = h.addPromptLocked(true, sourceQueue, q.UUID, q.Since, turnInput{text: q.Text, images: slices.Clone(q.Images)})
			h.recordDeliveredLocked(q.UUID)
		default:
			next := h.letters[0]
			h.letters = h.letters[1:]
			p = h.addPromptLocked(true, sourceLetter, "", time.Now(), turnInput{text: next})
		}
		sent := make(chan struct{})
		h.turnSent = sent
		h.mu.Unlock()

		// Persist removal of q before writing the steer RPC so a replacement
		// holder never replays a message already sent to agy.
		h.syncPending()
		queued, err := h.sendSteerRPC(p, prev, sid, sent)
		if err != nil {
			return
		}
		if queued {
			// Refused by agy acp and restored to the head of Queue. Retry once
			// only if a permission-clear update arrived while this steer was in flight.
			h.mu.Lock()
			if !h.drainAgain {
				h.draining = false
				cleared = true
				h.mu.Unlock()
				return
			}
			h.drainAgain = false
			h.mu.Unlock()
			continue
		}
		h.saveSummary()
	}
}

func (h *Holder) letter(text string) (queued, steered bool, err error) {
	if strings.TrimSpace(text) == "" {
		return false, false, errors.New("the letter is empty")
	}

	h.sendMu.Lock()
	defer h.sendMu.Unlock()

	for {
		h.mu.Lock()
		if h.closing || h.closeAfterTurn {
			h.mu.Unlock()
			return false, false, errors.New("the session is closing and takes no more input")
		}
		if !h.runningPrompt && !h.resetting && len(h.state.Pending) == 0 && h.state.Ask == nil &&
			len(h.panel) == 0 && len(h.state.Queue) == 0 && len(h.letters) == 0 {
			h.startTurnLocked(turnInput{text: text}, "", sourceLetter)
			h.mu.Unlock()
			h.saveSummary()
			return false, false, nil
		}
		if !h.canSteerLocked() || len(h.letters) > 0 {
			h.letters = append(h.letters, text)
			h.mu.Unlock()
			h.syncPending()
			return true, false, nil
		}
		if prevSent := h.turnSent; !channelClosed(prevSent) {
			hook := h.beforeTurnSentWait
			h.mu.Unlock()
			if hook != nil {
				hook()
			}
			select {
			case <-prevSent:
				continue
			case <-h.runCtx.Done():
				return false, false, errors.New("the session is closing and takes no more input")
			}
		}

		prev := h.latestPrompt
		sid := h.state.SessionID
		p := h.addPromptLocked(true, sourceLetter, "", time.Now(), turnInput{text: text})
		sent := make(chan struct{})
		h.turnSent = sent
		h.mu.Unlock()

		queued, err := h.sendSteerRPC(p, prev, sid, sent)
		if err != nil {
			return false, false, err
		}
		return queued, !queued, nil
	}
}

func (h *Holder) unqueue(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("the message id is empty")
	}
	h.mu.Lock()
	idx := slices.IndexFunc(h.state.Queue, func(q Queued) bool { return q.UUID == id })
	if idx < 0 {
		delivered := slices.Contains(h.delivered, id)
		h.mu.Unlock()
		if delivered {
			return fmt.Errorf("message %s was already delivered and cannot be taken back", id)
		}
		return fmt.Errorf("message %s is not waiting in the queue", id)
	}
	h.state.Queue = append(h.state.Queue[:idx], h.state.Queue[idx+1:]...)
	h.mu.Unlock()
	h.syncPending()
	h.saveSummary()
	return nil
}

func (h *Holder) answerAsk(toolUseID string, answers map[string][]string, text string, dismiss bool) error {
	h.mu.Lock()
	if h.closing || h.closeAfterTurn {
		h.mu.Unlock()
		return errors.New("the session is closing and takes no more input")
	}
	if h.state.Ask == nil {
		h.mu.Unlock()
		return errors.New("the session is not asking a question")
	}
	if toolUseID != "" && h.state.Ask.ToolUseID != toolUseID {
		h.mu.Unlock()
		return fmt.Errorf("the session is asking %q, not %q", h.state.Ask.ToolUseID, toolUseID)
	}
	if h.runningPrompt {
		h.mu.Unlock()
		return errors.New("the session is still finishing the turn that asked the question")
	}
	var promptText string
	var err error
	switch {
	case dismiss:
		promptText = Dismissed
	case len(answers) > 0:
		promptText, err = FormatAnswers(h.state.Ask, answers)
	default:
		promptText = strings.TrimSpace(text)
		if promptText == "" {
			err = errors.New("the answer is empty")
		}
	}
	if err != nil {
		h.mu.Unlock()
		return err
	}
	askID := h.state.Ask.ToolUseID
	h.startTurnLocked(turnInput{text: promptText, answerToolUseID: askID}, "", sourceDirect)
	h.mu.Unlock()
	h.saveSummary()
	return nil
}

func (h *Holder) restorePendingLocked(p *activePrompt) bool {
	if p.uuid != "" {
		h.removeDeliveredLocked(p.uuid)
	}
	switch p.source {
	case sourceQueue:
		h.prependQueueLocked(p.uuid, p.input.text, p.input.images, p.since)
		return true
	case sourceLetter:
		h.letters = append([]string{p.input.text}, h.letters...)
		return true
	case sourcePanel:
		h.panel = append([]string{p.input.text}, h.panel...)
		return true
	default:
		return false
	}
}

// startTurnLocked marks a turn active and launches its RPC goroutine. Called
// under h.mu.
func (h *Holder) startTurnLocked(in turnInput, id string, src promptSource) {
	h.runningPrompt = true
	// Each turn gets a fresh UUID so resumed or woken holder processes for the
	// same SessionID never collide on turn IDs or >32 KiB report filenames.
	h.turnID = newUUID()
	h.turnAnswerAskID = in.answerToolUseID
	h.turnLastErr = nil
	h.turnLastStop = ""
	h.turnLastStep = ""
	h.turnCanceled = false
	if src != sourceModelRetry {
		h.modelRetries = 0
		h.modelRetryLastStep = ""
	}
	h.turnMsg.Reset()
	sent := make(chan struct{})
	done := make(chan struct{})
	h.turnSent = sent
	h.turnDone = done
	h.state.Busy = true
	h.state.Said = true
	if fields := strings.Fields(in.text); len(fields) > 0 && fields[0] == "/compact" {
		now := time.Now()
		h.state.Compacting = &now
	}
	p := h.addPromptLocked(false, src, id, time.Now(), in)
	if id != "" {
		h.recordDeliveredLocked(id)
	}
	go h.runInitialPrompt(p, sent)
}

func (h *Holder) runInitialPrompt(p *activePrompt, sent chan struct{}) {
	h.mu.Lock()
	closing := h.closing
	h.mu.Unlock()
	if closing {
		close(sent)
		h.finishPrompt(p, PromptResult{}, context.Canceled, true)
		return
	}
	// Remove the popped item from the durable pending file before writing
	// session/prompt to agy so a restart or crash never delivers it twice.
	h.syncPending()
	wait, err := h.client.StartCall("session/prompt", map[string]any{
		"sessionId": h.sessionID(),
		"prompt":    promptBlocks(p.input),
	})
	close(sent)
	if err != nil {
		h.finishPrompt(p, PromptResult{}, err, true)
		return
	}
	var res PromptResult
	err = wait(h.runCtx, &res)
	h.finishPrompt(p, res, err, false)
}

func (h *Holder) finishPrompt(p *activePrompt, res PromptResult, err error, startFailed bool) {
	h.mu.Lock()
	delete(h.activePrompts, p.seq)
	if h.latestPrompt == p {
		h.latestPrompt = h.highestActivePromptLocked()
	}

	if len(h.activePrompts) > 0 {
		if len(h.activePrompts) == 1 {
			for _, rem := range h.activePrompts {
				rem.soleOwnerUpdates = h.updateSeq
			}
		}
		queued := false
		restored := false
		if !startFailed && p.steer && isSteerRefusal(err) && !h.closing && !h.closeAfterTurn {
			switch p.source {
			case sourcePanel:
				h.panel = append([]string{p.input.text}, h.panel...)
			case sourceLetter:
				h.letters = append([]string{p.input.text}, h.letters...)
			default:
				h.removeDeliveredLocked(p.uuid)
				h.prependQueueLocked(p.uuid, p.input.text, p.input.images, p.since)
			}
			queued = true
		} else {
			if startFailed && (h.closing || h.closeAfterTurn) && !h.dropPendingOnExit {
				restored = h.restorePendingLocked(p)
			} else if startFailed && p.uuid != "" {
				h.removeDeliveredLocked(p.uuid)
			}
			if !startFailed {
				h.turnLastErr = err
				h.turnLastStop = res.StopReason
			}
		}
		wasClosing := h.closing
		h.mu.Unlock()
		if queued || restored {
			h.syncPending()
			h.saveSummary()
		}
		if queued {
			h.logf("mid-turn steer refused by agy acp, queued for turn end: %v", err)
		} else if err != nil && !startFailed && !wasClosing {
			h.logf("session/prompt ended with error while newer prompt active: %v", err)
		}
		p.outcome <- queued
		close(p.done)
		return
	}

	// Capture the finished turn's payload while keeping Busy/runningPrompt set
	// so the report file is safely on disk in ReportsDir before any observer
	// (OpState, state file, or a pumped next turn) can see the turn as ended.
	retrySteer := !startFailed && p.steer && isSteerRefusal(err) && h.updateSeq == p.soleOwnerUpdates && !h.closing && !h.closeAfterTurn
	restored := false
	effErr := err
	effStop := res.StopReason
	if retrySteer {
		effErr = h.turnLastErr
		effStop = h.turnLastStop
	} else if startFailed && (h.closing || h.closeAfterTurn) && !h.dropPendingOnExit {
		restored = h.restorePendingLocked(p)
	} else if startFailed && p.uuid != "" {
		h.removeDeliveredLocked(p.uuid)
	}
	h.turnLastErr = nil
	h.turnLastStop = ""

	sid := h.state.SessionID
	name := h.state.Name
	transcript := h.state.Transcript
	turnID := h.turnID
	answerAskID := h.turnAnswerAskID
	lastStep := h.turnLastStep
	h.turnLastStep = ""
	replyText := strings.TrimSpace(h.turnMsg.String())
	h.turnMsg.Reset()
	clearAsk := (answerAskID != "" && h.state.Ask != nil && h.state.Ask.ToolUseID == answerAskID) ||
		(effErr == nil && effStop == "cancelled")
	hasAsk := h.state.Ask != nil && !clearAsk
	wasClosing := h.closing || h.closeAfterTurn
	wasResetting := h.resetting
	wasDraining := h.draining
	turnCanceled := h.turnCanceled
	prevRetryStep := h.modelRetryLastStep
	h.mu.Unlock()

	status, errText := turnOutcome(effStop, effErr, wasClosing)
	status, errText, lastStep, replyText, modelErrFailed := resolveTurnTranscript(status, errText, lastStep, prevRetryStep, replyText, transcript)
	quotaHit := isQuotaError(effErr) || (modelErrFailed && isQuotaMessage(errText))

	h.mu.Lock()
	willRetry := modelErrFailed &&
		!restored &&
		!quotaHit &&
		!hasAsk &&
		!turnCanceled &&
		!h.turnCanceled &&
		!wasClosing && !h.closing && !h.closeAfterTurn &&
		!wasResetting && !h.resetting &&
		h.modelRetries < maxModelErrorRetries
	retried := h.modelRetries > 0
	spooled := false
	if !willRetry {
		// Release h.mu while keeping runningPrompt/Busy true so the spool file
		// lands in ReportsDir before any observer sees the turn as ended.
		h.mu.Unlock()
		spooled = !restored && h.spoolTurnReport(sid, name, turnID, status, errText, lastStep, replyText, hasAsk, retried)
		h.mu.Lock()
	}

	h.runningPrompt = false
	h.turnSent = nil
	turnDone := h.turnDone
	h.turnDone = nil
	h.turnID = ""
	h.turnAnswerAskID = ""
	h.turnCanceled = false
	h.latestPrompt = nil
	h.state.Busy = false
	h.bgSeq++
	h.state.Compacting = nil
	h.state.Pending = []Pending{}
	clear(h.answeredPerms)
	if clearAsk {
		h.state.Ask = nil
	}
	if quotaHit {
		now := time.Now()
		h.state.LimitHit = &now
	} else if effErr == nil && !modelErrFailed {
		h.state.LimitHit = nil
	}
	if retrySteer {
		switch p.source {
		case sourcePanel:
			h.panel = append([]string{p.input.text}, h.panel...)
		case sourceLetter:
			h.letters = append([]string{p.input.text}, h.letters...)
		default:
			h.removeDeliveredLocked(p.uuid)
			h.prependQueueLocked(p.uuid, p.input.text, p.input.images, p.since)
		}
		h.logf("mid-turn steer refused at turn boundary, queued for next turn: %v", err)
	} else if effErr != nil && !h.closing {
		h.logf("session/prompt ended with error: %v", effErr)
	}

	closeNow := h.closeAfterTurn
	if closeNow {
		h.closing = true
	}

	// Continue automatically once on a mid-stream model error, or pump the next
	// urgent panel message, queued human message, or letter.
	panelBefore := len(h.panel)
	lettersBefore := len(h.letters)
	if willRetry && !h.closing && !h.resetting && h.state.Ask == nil {
		h.modelRetries++
		h.modelRetryLastStep = lastStep
		h.logf("turn %s interrupted by model error (%s); retrying once automatically", turnID, clipOneLine(errText, 200))
		h.startTurnLocked(turnInput{text: modelErrorRetryMessage(errText, lastStep)}, "", sourceModelRetry)
	} else {
		h.modelRetries = 0
		h.modelRetryLastStep = ""
		h.pumpLocked(quotaHit)
	}
	if wasDraining && !retrySteer && h.runningPrompt {
		h.triggerSteerDrainLocked()
	}
	stillQueued := false
	if retrySteer {
		switch p.source {
		case sourcePanel:
			stillQueued = len(h.panel) >= panelBefore
		case sourceLetter:
			stillQueued = len(h.letters) >= lettersBefore
		default:
			stillQueued = slices.ContainsFunc(h.state.Queue, func(q Queued) bool { return q.UUID == p.uuid })
		}
	}
	h.mu.Unlock()

	if retrySteer || restored || closeNow {
		h.syncPending()
	}
	h.saveSummary()
	h.triggerBgCheck()
	if turnDone != nil {
		close(turnDone)
	}
	p.outcome <- stillQueued
	close(p.done)
	if spooled {
		WakeReportWorker()
	}
	if closeNow {
		h.runCancel()
	}
}

// pumpLocked starts the next queued user message or panel letter when the
// holder is idle, not resetting, not closing, and waiting on no ask/permission.
// Called under h.mu.
func (h *Holder) pumpLocked(quotaHit bool) {
	if h.closing || h.resetting || h.runningPrompt || quotaHit || h.state.Ask != nil || len(h.state.Pending) > 0 {
		return
	}
	switch {
	case len(h.panel) > 0:
		next := h.panel[0]
		h.panel = h.panel[1:]
		h.startTurnLocked(turnInput{text: next}, "", sourcePanel)
	case len(h.state.Queue) > 0:
		next := h.state.Queue[0]
		h.state.Queue = h.state.Queue[1:]
		h.startTurnLocked(turnInput{text: next.Text, images: next.Images}, next.UUID, sourceQueue)
	case len(h.letters) > 0:
		next := h.letters[0]
		h.letters = h.letters[1:]
		h.startTurnLocked(turnInput{text: next}, "", sourceLetter)
	}
}

func turnOutcome(stopReason string, err error, closing bool) (status, errText string) {
	if err != nil {
		if errors.Is(err, context.Canceled) || closing {
			return "interrupted", ""
		}
		return "failed", err.Error()
	}
	if stopReason == "cancelled" || closing {
		return "interrupted", ""
	}
	return "completed", ""
}

// spoolTurnReport writes a helper turn report into ReportsDir when this
// session has an opening owner. A completed turn that stopped on a blocking
// ask_question is omitted: the panel routes the question to the parent so it
// can reply through session_answer instead of treating the turn as finished.
func (h *Holder) spoolTurnReport(sid, name, turnID, status, errText, lastStep, text string, hasAsk, retried bool) bool {
	if sid == "" || (status == "completed" && hasAsk) {
		return false
	}
	owner := stream.OwnerOf(sid)
	if owner.Conversation == "" {
		return false
	}
	if status != "failed" {
		lastStep = ""
	}
	wrote, err := SpoolReport(TurnReport{
		Session:  sid,
		Name:     name,
		Owner:    owner,
		Turn:     turnID,
		Status:   status,
		Error:    errText,
		LastStep: lastStep,
		Retried:  retried,
		Text:     text,
	})
	if err != nil {
		h.logf("helper turn report %s was not spooled: %v", turnID, err)
		return false
	}
	return wrote
}

// ------------------------------------------------------------ permissions

func (h *Holder) respond(requestID, optionID string) error {
	h.mu.Lock()
	var asked *Pending
	for i := range h.state.Pending {
		if h.state.Pending[i].RequestID == requestID {
			cp := h.state.Pending[i]
			asked = &cp
			break
		}
	}
	h.mu.Unlock()
	if asked == nil {
		return fmt.Errorf("the session is not asking %q — it was answered or withdrawn", requestID)
	}

	resolvedOpt, decision, ok := resolvePermissionOption(asked.Options, optionID)
	if !ok {
		return fmt.Errorf("permission %q offers no option %q", requestID, optionID)
	}

	// Keep the person's answer on disk before replying to agy so the collector
	// never reads the tool result before the permit card exists.
	kept := false
	if asked.ToolUseID != "" && (decision == "allow" || decision == "deny") {
		permit := stream.Permit{Use: asked.ToolUseID, Tool: asked.Tool, Decision: decision}
		if err := h.keepPermit(permit); err != nil {
			h.logf("an answer to a permission was not kept for the feed: %v", err)
		} else {
			kept = true
		}
	}

	if err := h.client.ReplyPermission(asked.rawID, resolvedOpt); err != nil {
		if kept {
			h.dropPermit(asked.ToolUseID)
		}
		return err
	}

	h.mu.Lock()
	h.state.Pending = slices.DeleteFunc(h.state.Pending, func(p Pending) bool {
		return p.RequestID == requestID
	})
	if len(h.state.Pending) == 0 && (len(h.panel) > 0 || len(h.state.Queue) > 0 || len(h.letters) > 0) && h.canSteerTurnLocked() {
		if asked.ToolUseID != "" {
			h.answeredPerms[asked.ToolUseID] = true
		}
		h.triggerSteerDrainLocked()
	}
	h.mu.Unlock()
	h.saveSummary()
	return nil
}

var keptMu sync.Mutex

func (h *Holder) keepPermit(p stream.Permit) error {
	return rewritePermits(stream.PermitsPath(h.sessionID()), func(list []stream.Permit) []stream.Permit {
		return append(list, p)
	})
}

func (h *Holder) dropPermit(use string) {
	err := rewritePermits(stream.PermitsPath(h.sessionID()), func(list []stream.Permit) []stream.Permit {
		return slices.DeleteFunc(list, func(p stream.Permit) bool { return p.Use == use })
	})
	if err != nil {
		h.logf("a failed permission answer stayed on disk: %v", err)
	}
}

func rewritePermits(path string, change func([]stream.Permit) []stream.Permit) error {
	keptMu.Lock()
	defer keptMu.Unlock()
	var list []stream.Permit
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	body, err := json.Marshal(change(list))
	if err != nil {
		return err
	}
	return stream.Keep(path, body)
}

// ------------------------------------------------------------ controls

func (h *Holder) control(subtype string, fields map[string]any) error {
	if !Controls[subtype] {
		return fmt.Errorf("%q %s", subtype, stream.NoSuchControl)
	}
	sid := h.sessionID()
	ctx, cancel := context.WithTimeout(h.runCtx, controlWait)
	defer cancel()

	strField := func(key string) string {
		v, _ := fields[key].(string)
		return strings.TrimSpace(v)
	}

	switch subtype {
	case "cancel":
		// Ensure an in-flight session/prompt has been written to stdin before
		// session/cancel so the cancellation never overtakes the prompt.
		h.mu.Lock()
		if h.runningPrompt {
			h.turnCanceled = true
		}
		sent := h.turnSent
		h.mu.Unlock()
		if sent != nil {
			select {
			case <-sent:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return h.client.Cancel(sid)
	case "set_model":
		model := strField("model")
		if model == "" {
			return errors.New("model is empty")
		}
		if !IsGeminiModel(model) {
			return fmt.Errorf("model %q is not a Gemini model", model)
		}
		opts, err := h.client.SetConfigOption(ctx, sid, "model", model)
		if err != nil {
			return err
		}
		h.applyConfigOptions(opts)
		return nil
	case "set_effort":
		effort := strField("effort")
		if effort == "" {
			return errors.New("effort is empty")
		}
		if !h.hasConfigOption("thought_level") {
			return fmt.Errorf("model %s does not support a thinking level", h.currentModel())
		}
		opts, err := h.client.SetConfigOption(ctx, sid, "thought_level", effort)
		if err != nil {
			return err
		}
		h.applyConfigOptions(opts)
		return nil
	case "set_mode":
		mode := strField("mode")
		if !slices.Contains(Modes, mode) {
			return fmt.Errorf("agy has no mode %q; it has %s", mode, strings.Join(Modes, ", "))
		}
		opts, err := h.client.SetConfigOption(ctx, sid, "mode", mode)
		if err != nil {
			return err
		}
		if len(opts) > 0 {
			h.applyConfigOptions(opts)
		} else {
			h.mu.Lock()
			h.state.Mode = mode
			h.mu.Unlock()
			h.saveSummary()
		}
		return nil
	case "set_config_option":
		configID := strField("configId")
		value := strField("value")
		if configID == "" || value == "" {
			return errors.New("configId and value are required")
		}
		switch configID {
		case "model":
			return h.control("set_model", map[string]any{"model": value})
		case "thought_level":
			return h.control("set_effort", map[string]any{"effort": value})
		case "mode":
			return h.control("set_mode", map[string]any{"mode": value})
		default:
			return fmt.Errorf("config option %q is not one the panel changes", configID)
		}
	}
	return fmt.Errorf("%q %s", subtype, stream.NoSuchControl)
}

// ------------------------------------------------------------ Unix socket

func (h *Holder) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go h.answer(conn)
	}
}

func agyRequestWait(req Request) time.Duration {
	if req.Op == OpReset {
		// Forced reset may wait up to 10s for turn cancel, controlWait for
		// session/new + SetConfigOption, and 3s to close the old ACP session.
		return controlWait + 25*time.Second
	}
	return controlWait
}

func (h *Holder) answer(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	var req Request
	if err := json.NewDecoder(io.LimitReader(conn, maxRequest)).Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(Reply{Error: "the request was not parsed: " + err.Error()})
		return
	}
	_ = conn.SetDeadline(time.Now().Add(agyRequestWait(req) + 5*time.Second))
	_ = json.NewEncoder(conn).Encode(h.doSafely(req))
}

func (h *Holder) doSafely(req Request) (reply Reply) {
	defer func() {
		if p := recover(); p != nil {
			h.logf("the %s request failed inside the holder: %v\n%s", req.Op, p, debug.Stack())
			reply = Reply{Error: fmt.Sprintf("the holder failed on the %s request; the session goes on", req.Op)}
		}
	}()
	faultInRequest(req)
	return h.do(req)
}

func (h *Holder) do(req Request) Reply {
	switch req.Op {
	case OpState:
		s := h.snapshot()
		return Reply{OK: true, State: &s}
	case OpSend:
		id, queued, steered, err := h.send(req.Text, req.Images, req.UUID)
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true, UUID: id, Queued: queued, Steered: steered}
	case OpLetter:
		queued, steered, err := h.letter(req.Text)
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true, Queued: queued, Steered: steered}
	case OpUnqueue:
		if err := h.unqueue(req.UUID); err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	case OpRespond:
		if err := h.respond(req.RequestID, req.OptionID); err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	case OpAnswer:
		if err := h.answerAsk(req.ToolUseID, req.Answers, req.Text, false); err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	case OpDismiss:
		if err := h.answerAsk(req.ToolUseID, nil, "", true); err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	case OpControl:
		if err := h.control(req.Subtype, req.Fields); err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	case OpRename:
		name := strings.TrimSpace(req.Name)
		if name == "" {
			return Reply{Error: "the new session name is empty"}
		}
		h.mu.Lock()
		h.state.Name = name
		h.mu.Unlock()
		h.saveSummary()
		return Reply{OK: true}
	case OpParent:
		h.mu.Lock()
		h.state.Parent = strings.TrimSpace(req.Parent)
		h.mu.Unlock()
		h.saveSummary()
		return Reply{OK: true}
	case OpReset:
		newID, warn, err := h.reset(req.Text, req.Force)
		if err != nil {
			return Reply{Error: err.Error(), SessionID: newID}
		}
		return Reply{OK: true, SessionID: newID, Warning: warn}
	case OpClose:
		h.mu.Lock()
		if req.DropPending {
			h.dropPendingOnExit = true
		}
		if req.AfterTurn && h.runningPrompt && !h.closing {
			h.closeAfterTurn = true
			h.mu.Unlock()
			return Reply{OK: true}
		}
		busy := h.runningPrompt && h.state.Ask == nil && len(h.state.Pending) == 0
		h.closing = true
		h.mu.Unlock()
		h.runCancel()
		return Reply{OK: true, WasBusy: &busy}
	}
	return Reply{Error: fmt.Sprintf("%s: %q", stream.NoSuchOp, req.Op)}
}

func (h *Holder) snapshot() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.state
	s.Pending = slices.Clone(h.state.Pending)
	s.Queue = slices.Clone(h.state.Queue)
	s.Models = slices.Clone(h.state.Models)
	s.Modes = slices.Clone(h.state.Modes)
	s.ConfigOptions = slices.Clone(h.state.ConfigOptions)
	s.Commands = slices.Clone(h.state.Commands)
	if h.state.Context != nil {
		c := *h.state.Context
		s.Context = &c
	}
	if h.state.Ask != nil {
		a := *h.state.Ask
		a.Questions = slices.Clone(h.state.Ask.Questions)
		s.Ask = &a
	}
	if h.state.LimitHit != nil {
		t := *h.state.LimitHit
		s.LimitHit = &t
	}
	if h.state.Compacting != nil {
		t := *h.state.Compacting
		s.Compacting = &t
	}
	if h.state.SwitchedAt != nil {
		t := *h.state.SwitchedAt
		s.SwitchedAt = &t
	}
	if h.state.BgProcs != nil {
		n := *h.state.BgProcs
		s.BgProcs = &n
	}
	if h.state.BgClearAt != nil {
		t := *h.state.BgClearAt
		s.BgClearAt = &t
	}
	waiting := make([]string, 0, len(s.Pending)+1)
	uses := make([]string, 0, len(s.Pending)+1)
	if s.Ask != nil {
		waiting = append(waiting, "AskUserQuestion")
		uses = append(uses, s.Ask.ToolUseID)
	}
	for _, p := range s.Pending {
		waiting = append(waiting, p.Tool)
		uses = append(uses, p.ToolUseID)
	}
	queued := make([]stream.QueueRef, 0, len(s.Queue))
	for _, q := range s.Queue {
		queued = append(queued, stream.QueueRef{
			MessageID:   q.UUID,
			Fingerprint: stream.Fingerprint(q.Text),
			Since:       q.Since,
		})
	}
	s.Waiting = waiting
	s.WaitingUses = uses
	s.QueueCount(len(s.Queue))
	s.Queued = queued
	return s
}

// QueueCount sets the numeric queue count on Summary without clashing with
// State.Queue slice field.
func (s *State) QueueCount(n int) { s.Summary.Queue = n }

// reset opens a fresh ACP session inside the running agy process, reapplies
// the current model/effort/mode, switches the holder's socket and state file
// to the new session id, closes the old ACP session, and optionally sends
// intent as the first prompt of the new context.
func (h *Holder) reset(intent string, force bool) (string, string, error) {
	if !h.resetMu.TryLock() {
		return "", "", errors.New("a reset is still pending")
	}
	defer h.resetMu.Unlock()

	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		return "", "", errors.New("the session is closing")
	}
	if h.runningPrompt && !force {
		h.mu.Unlock()
		return "", "", errors.New("the session is busy; wait for the turn to end or force the reset")
	}
	oldSID := h.state.SessionID
	wantModel, wantEffort, wantMode := h.state.Model, h.state.Effort, h.state.Mode
	wasBusy := h.runningPrompt
	turnSent := h.turnSent
	turnDone := h.turnDone
	pending := slices.Clone(h.state.Pending)
	h.resetting = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.resetting {
			h.resetting = false
			h.pumpLocked(h.state.LimitHit != nil)
		}
		h.mu.Unlock()
		h.saveSummary()
	}()

	if wasBusy && force {
		ctx, cancel := context.WithTimeout(h.runCtx, 10*time.Second)
		if turnSent != nil {
			select {
			case <-turnSent:
			case <-ctx.Done():
			}
		}
		for _, p := range pending {
			for _, opt := range p.Options {
				if opt.Kind == "reject_once" || opt.Kind == "reject_always" {
					_ = h.client.ReplyPermission(p.rawID, opt.OptionID)
					break
				}
			}
		}
		if oldSID != "" {
			_ = h.client.Cancel(oldSID)
		}
		if turnDone != nil {
			select {
			case <-turnDone:
			case <-ctx.Done():
			}
		}
		cancel()
	}

	ctx, cancel := context.WithTimeout(h.runCtx, controlWait)
	defer cancel()

	sessRes, err := h.client.NewSession(ctx, h.spec.Dir, h.spec.MCPServers)
	if err != nil {
		return "", "", fmt.Errorf("agy acp session/new failed: %w", err)
	}
	newSID := sessRes.SessionID
	if !uuidLike(newSID) {
		return "", "", fmt.Errorf("agy acp returned invalid session id %q", newSID)
	}
	if newSID == oldSID {
		return "", "", fmt.Errorf("agy acp returned the same session id %s", newSID)
	}

	filteredOpts := FilterConfigOptions(sessRes.ConfigOptions)
	var avail []AvailableModel
	if sessRes.Models != nil {
		avail = sessRes.Models.AvailableModels
	}
	models := ModelsFromSession(avail, filteredOpts)
	modes := []ModeOption{}
	if sessRes.Modes != nil && len(sessRes.Modes.AvailableModes) > 0 {
		modes = slices.Clone(sessRes.Modes.AvailableModes)
	}

	curModel, curEffort, curMode, hasThought := configValues(filteredOpts, sessRes)
	if wantModel != "" && IsGeminiModel(wantModel) && wantModel != curModel {
		if opts, err := h.client.SetConfigOption(ctx, newSID, "model", wantModel); err == nil && len(opts) > 0 {
			filteredOpts = FilterConfigOptions(opts)
			curModel, curEffort, curMode, hasThought = configValues(filteredOpts, sessRes)
		} else if err != nil {
			h.logf("reset could not reapply model %q: %v", wantModel, err)
		}
	}
	if wantEffort != "" && hasThought && wantEffort != curEffort {
		if opts, err := h.client.SetConfigOption(ctx, newSID, "thought_level", wantEffort); err == nil && len(opts) > 0 {
			filteredOpts = FilterConfigOptions(opts)
			curModel, curEffort, curMode, hasThought = configValues(filteredOpts, sessRes)
		} else if err != nil {
			h.logf("reset could not reapply thought_level %q: %v", wantEffort, err)
		}
	}
	if wantMode != "" && slices.Contains(Modes, wantMode) && wantMode != curMode {
		if opts, err := h.client.SetConfigOption(ctx, newSID, "mode", wantMode); err == nil {
			if len(opts) > 0 {
				filteredOpts = FilterConfigOptions(opts)
				curModel, curEffort, curMode, _ = configValues(filteredOpts, sessRes)
			} else {
				curMode = wantMode
			}
		} else {
			h.logf("reset could not reapply mode %q: %v", wantMode, err)
		}
	}

	newLn, err := listen(newSID)
	if err != nil {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), 3*time.Second)
		_ = h.client.CloseSession(closeCtx, newSID)
		cancelClose()
		return "", "", err
	}
	go h.serve(newLn)

	h.saveMu.Lock()
	if h.finished {
		h.saveMu.Unlock()
		_ = newLn.Close()
		_ = os.Remove(stream.SocketPath(newSID))
		return "", "", errors.New("the session ended during reset")
	}
	h.mu.Lock()
	oldLn := h.ln
	oldSocket := h.socketPath
	oldStatePath := h.statePath
	switchedAt := time.Now().UTC()
	quotaHit := h.state.LimitHit != nil
	h.state.SessionID = newSID
	h.state.SwitchedFrom = oldSID
	h.state.SwitchedAt = &switchedAt
	h.state.Transcript = TranscriptPath(h.spec.Home, newSID)
	h.state.Models = models
	h.state.Modes = modes
	h.applyConfigOptionsLocked(filteredOpts)
	if curModel != "" {
		h.state.Model = curModel
	}
	if hasThought && curEffort != "" {
		h.state.Effort = curEffort
	} else if !hasThought {
		h.state.Effort = ""
	}
	if curMode != "" {
		h.state.Mode = curMode
	}
	h.state.Context = nil
	h.state.Ask = nil
	h.state.Pending = []Pending{}
	// Keep h.state.Queue and h.letters across the reset: messages and child
	// report letters acknowledged while resetting must reach the new session
	// after the opening intent, never be dropped.
	h.state.Title = ""
	h.state.LimitHit = nil
	h.state.Compacting = nil
	h.state.Busy = false
	h.state.Said = false
	h.bgSeq++
	h.delivered = nil
	h.askArgs = map[string]json.RawMessage{}
	clear(h.answeredPerms)
	h.turnLastStep = ""
	h.turnCanceled = false
	h.modelRetries = 0
	h.modelRetryLastStep = ""
	h.turnMsg.Reset()
	h.ln = newLn
	h.socketPath = stream.SocketPath(newSID)
	name := h.state.Name
	h.mu.Unlock()

	h.statePath = stream.StatePath(newSID)
	h.writeSummaryLocked()
	if oldStatePath != "" && oldStatePath != h.statePath {
		_ = os.Remove(oldStatePath)
	}
	h.saveMu.Unlock()
	h.syncPending()

	if oldLn != nil {
		_ = oldLn.Close()
	}
	if oldSocket != "" && oldSocket != stream.SocketPath(newSID) {
		_ = os.Remove(oldSocket)
	}
	if oldSID != "" {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), 3*time.Second)
		_ = h.client.CloseSession(closeCtx, oldSID)
		cancelClose()
		// Migrate the helper opening record and child ownership before starting
		// the opening turn so reports from fast turns or children land on newSID.
		if opened := stream.OpenedOf(oldSID); opened.Conversation != "" {
			moved := stream.OpenedSession{
				SessionOwner: opened.SessionOwner,
				Session:      name,
				SessionID:    newSID,
				Agent:        Agent,
				Profile:      opened.Profile,
			}
			if err := stream.KeepOpened(newSID, moved); err == nil {
				_ = os.Remove(stream.OpenedPath(oldSID))
			}
		}
		if _, err := stream.PassOwners(oldSID, stream.SessionOwner{Name: name, Conversation: newSID}); err != nil {
			h.logf("child ownership transfer from %s to %s failed: %v", oldSID, newSID, err)
		}
	}
	h.logf("agy acp switched from %s to %s", oldSID, newSID)

	// End resetting atomically with starting the opening intent so intent always
	// runs ahead of any user messages or child letters held during reset.
	var warn string
	h.mu.Lock()
	h.resetting = false
	if strings.TrimSpace(intent) != "" {
		if h.closing || h.closeAfterTurn {
			warn = "the opening message was not sent: the session is closing and takes no more input"
		} else {
			h.startTurnLocked(turnInput{text: intent}, "", sourceDirect)
		}
	} else {
		h.pumpLocked(quotaHit)
	}
	h.mu.Unlock()
	h.saveSummary()
	h.triggerBgCheck()
	return newSID, warn, nil
}

func configValues(opts []ConfigOption, sessRes SessionResult) (model, effort, mode string, hasThought bool) {
	for _, opt := range opts {
		switch opt.ID {
		case "model":
			if opt.CurrentValue != "" {
				base, eff := SplitModelID(opt.CurrentValue)
				model = base
				if eff != "" {
					effort = eff
				}
			}
		case "thought_level":
			hasThought = true
			effort = opt.CurrentValue
		case "mode":
			mode = opt.CurrentValue
		}
	}
	if mode == "" && sessRes.Modes != nil {
		mode = sessRes.Modes.CurrentModeID
	}
	if model == "" && sessRes.Models != nil && IsGeminiModel(sessRes.Models.CurrentModelID) {
		base, eff := SplitModelID(sessRes.Models.CurrentModelID)
		model = base
		if effort == "" {
			effort = eff
		}
	}
	return model, effort, mode, hasThought
}

// ------------------------------------------------------------ state file and shutdown

func (h *Holder) triggerBgCheck() {
	if h.bgCheckCh == nil {
		return
	}
	select {
	case h.bgCheckCh <- struct{}{}:
	default:
	}
}

func (h *Holder) pollBgProcs(save bool) {
	if h.cmd == nil || h.cmd.Process == nil {
		return
	}
	h.mu.Lock()
	seq := h.bgSeq
	h.mu.Unlock()

	count, ok := countBgProcsFrom(procRoot, h.cmd.Process.Pid, h.mcpMatch, h.selfExe, h.selfReal)
	if !ok {
		return
	}
	now := time.Now().UTC()

	h.mu.Lock()
	prevKnown := h.state.BgProcs != nil
	prevCount := 0
	if prevKnown {
		prevCount = *h.state.BgProcs
	}
	prevClear := h.state.BgClearAt != nil
	dirty := seq != h.bgCheckedSeq
	changed := false
	if count > 0 {
		if !prevKnown || prevCount != count || prevClear {
			n := count
			h.state.BgProcs = &n
			h.state.BgClearAt = nil
			changed = true
		}
	} else if !prevKnown || prevCount > 0 || dirty || !prevClear {
		zero := 0
		h.state.BgProcs = &zero
		h.state.BgClearAt = &now
		changed = true
	}
	h.bgCheckedSeq = seq
	h.mu.Unlock()

	if save && changed {
		h.saveSummary()
	}
}

func (h *Holder) watchBgProcs(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(bgPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.pollBgProcs(true)
		case <-h.bgCheckCh:
			h.pollBgProcs(true)
		}
	}
}

func (h *Holder) saveSummary() {
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	if h.finished || h.statePath == "" {
		return
	}
	h.writeSummaryLocked()
}

func (h *Holder) writeSummaryLocked() {
	s := h.snapshot()
	sum := s.Summary
	sum.Updated = time.Now()

	body, err := json.Marshal(sum)
	if err != nil {
		return
	}
	tmp := h.statePath + ".tmp"
	if os.WriteFile(tmp, body, 0o600) == nil {
		_ = os.Rename(tmp, h.statePath)
	}
	h.writeOutboxLocked(s.Queue)
}

// outboxPath keeps the words of the queue of the conversation a state file
// belongs to. The state file names a queued message by its fingerprint alone,
// and agy writes nothing of a message into the transcript until a turn takes
// it: without this file a queued message is drawn only on the screen that sent
// it, and goes from there with the first redraw that drops what that screen
// kept. The file is the owner's alone, as the outbox of a codex thread is.
func outboxPath(statePath string) string {
	return filepath.Join(filepath.Dir(statePath), "agy-outbox", filepath.Base(statePath))
}

type outboxRow struct {
	ID    string    `json:"id"`
	Text  string    `json:"text"`
	Since time.Time `json:"since"`
}

// writeOutboxLocked keeps the queue file in step with the queue: written when
// the queue changes, gone when it empties. Called with saveMu held.
func (h *Holder) writeOutboxLocked(queue []Queued) {
	path := outboxPath(h.statePath)
	if h.outbox != "" && h.outbox != path {
		_ = os.Remove(h.outbox)
		h.outbox, h.outboxBody = "", ""
	}
	if len(queue) == 0 {
		if h.outbox != "" {
			_ = os.Remove(h.outbox)
			h.outbox, h.outboxBody = "", ""
		}
		return
	}
	rows := make([]outboxRow, 0, len(queue))
	for _, q := range queue {
		rows = append(rows, outboxRow{ID: q.UUID, Text: q.Text, Since: q.Since})
	}
	body, err := json.Marshal(map[string][]outboxRow{"queue": rows})
	if err != nil || (h.outbox == path && h.outboxBody == string(body)) {
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, body, 0o600) == nil && os.Rename(tmp, path) == nil {
		h.outbox, h.outboxBody = path, string(body)
	}
}

type pendingInput struct {
	Queue   []Queued `json:"queue,omitempty"`
	Letters []string `json:"letters,omitempty"`
	Panel   []string `json:"panel,omitempty"`
}

// PendingPath keeps undelivered queued human messages (with inline images) and
// peer letters for a conversation across holder replacement and host reboot.
// It lives under hostpaths.Stream() rather than the tmpfs runtime directory,
// and carries no Summary or agy-outbox exposure.
func PendingPath(sessionID string) string {
	if !uuidLike(sessionID) {
		return ""
	}
	return filepath.Join(hostpaths.Stream(), "agy-pending", sessionID+".json")
}

// ClearPending removes any persisted pending input for sessionID.
func ClearPending(sessionID string) {
	if path := PendingPath(sessionID); path != "" {
		_ = os.Remove(path)
	}
}

func writePrivateAtomic(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (h *Holder) loadPending(fromSID string) {
	path := PendingPath(fromSID)
	if path == "" {
		return
	}
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			h.logf("pending input %s was not read: %v", path, err)
		}
		return
	}
	var p pendingInput
	if err := json.Unmarshal(raw, &p); err != nil {
		h.logf("pending input %s did not parse, dropping: %v", path, err)
		_ = os.Remove(path)
		return
	}
	queue := make([]Queued, 0, len(p.Queue))
	for _, q := range p.Queue {
		if strings.TrimSpace(q.Text) == "" && len(q.Images) == 0 {
			continue
		}
		if !uuidLike(q.UUID) {
			q.UUID = newUUID()
		}
		q.Images = slices.Clone(q.Images)
		queue = append(queue, q)
	}
	letters := make([]string, 0, len(p.Letters))
	for _, l := range p.Letters {
		if strings.TrimSpace(l) == "" {
			continue
		}
		letters = append(letters, l)
	}
	panel := make([]string, 0, len(p.Panel))
	for _, msg := range p.Panel {
		if strings.TrimSpace(msg) == "" {
			continue
		}
		panel = append(panel, msg)
	}
	h.pendingFile = path
	h.pendingBody = string(raw)
	if len(queue) == 0 && len(letters) == 0 && len(panel) == 0 {
		if err := os.Remove(path); err == nil || os.IsNotExist(err) {
			h.pendingFile = ""
			h.pendingBody = ""
		}
		return
	}
	h.mu.Lock()
	h.state.Queue = append(h.state.Queue, queue...)
	h.letters = append(h.letters, letters...)
	h.panel = append(h.panel, panel...)
	curSID := h.state.SessionID
	h.mu.Unlock()
	if curSID != "" && curSID != fromSID {
		h.logf("restored %d queued message(s) and %d letter(s) from session %s into %s", len(queue), len(letters), fromSID, curSID)
	} else {
		h.logf("restored %d queued message(s) and %d letter(s) for session %s", len(queue), len(letters), fromSID)
	}
}

func (h *Holder) syncPending() {
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()

	h.mu.Lock()
	sid := h.state.SessionID
	drop := h.dropPendingOnExit
	queue := make([]Queued, len(h.state.Queue))
	for i, q := range h.state.Queue {
		q.Images = slices.Clone(q.Images)
		queue[i] = q
	}
	letters := slices.Clone(h.letters)
	panel := slices.Clone(h.panel)
	h.mu.Unlock()

	path := PendingPath(sid)
	if drop || (len(queue) == 0 && len(letters) == 0 && len(panel) == 0) {
		prevFile := h.pendingFile
		if prevFile != "" {
			if err := os.Remove(prevFile); err == nil || os.IsNotExist(err) {
				h.pendingFile = ""
				h.pendingBody = ""
			} else {
				h.logf("pending file %s was not removed: %v", prevFile, err)
			}
		}
		if drop && path != "" && path != prevFile {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				h.logf("pending file %s was not removed: %v", path, err)
			}
		}
		return
	}
	if path == "" {
		return
	}
	body, err := json.Marshal(pendingInput{Queue: queue, Letters: letters, Panel: panel})
	if err != nil {
		h.logf("pending input was not serialized: %v", err)
		return
	}
	if h.pendingFile == path && h.pendingBody == string(body) {
		return
	}
	oldFile := h.pendingFile
	if err := writePrivateAtomic(path, body); err != nil {
		h.logf("pending input was not written to %s: %v", path, err)
		return
	}
	h.pendingFile = path
	h.pendingBody = string(body)
	if oldFile != "" && oldFile != path {
		if err := os.Remove(oldFile); err != nil && !os.IsNotExist(err) {
			h.logf("previous pending file %s was not removed: %v", oldFile, err)
		}
	}
}

func (h *Holder) shutdown(exit <-chan error) {
	h.mu.Lock()
	h.closing = true
	busy := h.runningPrompt
	sid := h.state.SessionID
	h.mu.Unlock()

	if busy && sid != "" {
		_ = h.client.Cancel(sid)
	}
	if sid != "" {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = h.client.CloseSession(closeCtx, sid)
		cancel()
	}
	h.stopChild(exit)
	// Wait briefly for an interrupted turn's goroutine to spool its helper
	// report before the holder process exits.
	h.waitTurnDone()
}

func (h *Holder) stopChild(exit <-chan error) {
	if h.client != nil {
		_ = h.client.Close()
	}
	select {
	case err := <-exit:
		h.exited(err)
	case <-time.After(closeWait):
		_ = h.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-exit:
			h.exited(err)
		case <-time.After(5 * time.Second):
			_ = h.cmd.Process.Kill()
			h.exited(<-exit)
		}
	}
}

func (h *Holder) exited(err error) {
	code := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	h.logf("agy acp ended, exit %d", code)
	failed := code != 0 && time.Since(h.state.Started) < startGrace && !h.isClosing()
	h.clean = !failed
	if failed {
		if said := strings.TrimSpace(h.stderr.String()); said != "" {
			h.logf("what it said on the way out:\n%s", said)
		}
	}
}

func (h *Holder) isClosing() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closing
}

func (h *Holder) cleanup() {
	h.mu.Lock()
	drop := h.dropPendingOnExit
	h.mu.Unlock()
	if drop {
		h.syncPending()
	}
	h.saveMu.Lock()
	h.finished = true
	statePath := h.statePath
	if h.outbox != "" {
		_ = os.Remove(h.outbox)
		h.outbox, h.outboxBody = "", ""
	}
	h.saveMu.Unlock()
	h.mu.Lock()
	ln := h.ln
	socketPath := h.socketPath
	logPath := h.logPath
	h.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	if socketPath != "" {
		_ = os.Remove(socketPath)
	}
	if statePath != "" {
		_ = os.Remove(statePath)
	}
	if h.log != nil {
		_ = h.log.Close()
	}
	if h.clean && logPath != "" {
		_ = os.Remove(logPath)
	}
}

func (h *Holder) logf(format string, args ...any) {
	if h.log == nil {
		return
	}
	fmt.Fprintf(h.log, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func writeReady(path string, r Ready) {
	if path == "" {
		return
	}
	body, err := json.Marshal(r)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, body, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

type tail struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.limit; over > 0 {
		t.buf = t.buf[over:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
