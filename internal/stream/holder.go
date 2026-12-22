package stream

import (
	"bufio"
	"context"
	"crypto/rand"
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
	"aacpanel/internal/hook"
)

const (
	// How long claude may take to answer the handshake. It reads its
	// settings, plugins and MCP servers first, and a cold start with a few of
	// them is seconds.
	initWait = 90 * time.Second
	// How long claude may take to bring Remote Control up: it registers the
	// session with claude.ai before it answers.
	remoteWait = 60 * time.Second
	// How long a control request may wait for its answer.
	controlWait = 30 * time.Second
	// A question aside is answered by the model, and thinking takes as long
	// as it takes; the panel's own wait for the executor ends a little later.
	sideWait = 110 * time.Second
	// How long a closed session gets to finish its turn and write its
	// transcript before it is asked to stop harder.
	closeWait = 20 * time.Second
	// The largest request the socket reads. A message is text a person typed.
	maxRequest = 1 << 20
	// What of claude's own complaints is kept for the log when it dies at
	// start. Past the first minute it is nothing: claude is running, and what
	// it says after that is not the holder's to keep.
	stderrKeep = 4 << 10
	startGrace = time.Minute
)

var (
	// How long OpReset waits for claude to report a new conversation id after
	// /clear, how long a late switch remains armed after resetWait expires
	// (strictly below the service's 5m restartGrace retry window), and how long
	// it waits for the /clear turn to settle before sending the fresh intent.
	resetWait       = 25 * time.Second
	resetLateWait   = 2 * time.Minute
	resetSettleWait = 2 * time.Second
)

// handshakeFields is what the holder tells claude of the panel as it greets
// it. The panel stops a background task on its own, by stop_task, and saying
// so is what keeps a stop of the turn to the turn, as Esc in the terminal
// does: without it claude takes an interrupt for the only stop a person has
// and kills every background agent with the turn, with no word of it to the
// model. The reason an interrupt carries changes nothing of that. It is said
// once, at the greeting: claude keeps what the first client declared.
var handshakeFields = map[string]any{
	"perTaskStopAffordance": true,
	"hooks":                 heldHooks(),
}

// heldHooks are the hooks the holder answers as callbacks, grouped by event
// and matcher.
func heldHooks() map[string][]hookMatcher {
	out := map[string][]hookMatcher{}
	for _, name := range hook.Held() {
		spec, ok := hook.Of(name)
		if !ok || spec.Event == "" {
			continue
		}
		idx := slices.IndexFunc(out[spec.Event], func(m hookMatcher) bool { return m.Matcher == spec.Matcher })
		if idx < 0 {
			out[spec.Event] = append(out[spec.Event], hookMatcher{Matcher: spec.Matcher})
			idx = len(out[spec.Event]) - 1
		}
		out[spec.Event][idx].CallbackIDs = append(out[spec.Event][idx].CallbackIDs, name)
	}
	return out
}

// Holder keeps one claude session on the stream protocol.
type Holder struct {
	spec     Spec
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	hookPath string
	hookCtx  context.Context

	writeMu sync.Mutex
	sendMu  sync.Mutex
	resetMu sync.Mutex

	mu    sync.Mutex
	state State
	// pendingMu serializes reads and writes of stream-pending/<sid>.json.
	// Lock order is resetMu -> sendMu -> pendingMu -> mu; saveMu and pendingMu
	// are never nested.
	pendingMu         sync.Mutex
	pendingFile       string
	pendingBody       string
	pending           []pendingItem
	dropPendingOnExit bool
	replayOnce        sync.Once
	replayDone        chan struct{}
	// One writer of the state file at a time. Two writing it at once through
	// one temporary file leave whichever renamed last — not the newest — and a
	// collector reading it would see a question already gone or not yet there.
	saveMu  sync.Mutex
	waiters map[string]chan json.RawMessage
	seq     int
	closed  bool
	// Active socket listener and paths follow conversation id switches (/clear).
	ln         net.Listener
	socketPath string
	logPath    string
	// Waiters for an in-flight OpReset: resetPending is true only after OpReset
	// writes /clear to claude so events with another session_id outside a reset
	// never switch the holder; resetWaiter receives the new conversation id for
	// the calling RPC; pendingIntent delivers the opening message even if claude
	// switches after resetWait expires; clearDone closes when /clear completes.
	resetPending  bool
	resetExpires  time.Time
	resetTimer    *time.Timer
	resetGen      uint64
	resetWaiter   chan string
	pendingIntent string
	clearDone     chan struct{}
	clearCmdID    string
	// Foreign session_ids already logged outside reset, so each is logged once.
	ignoredIDs map[string]bool
	// The output of the shell command claude has just ended, until the end
	// of the command that comes right after it names which one it was.
	printed string
	// The shell commands claude has reported ended before handing back their
	// output, oldest first; see shellPrinted.
	accepted []Shell

	stderr *tail
	log    *os.File
	// Where this holder's state file lies, updated atomically when /clear
	// switches the conversation id.
	statePath string
	// Set when the holder has cleaned up: nothing is written after that, or
	// a state file would outlive the session it describes.
	finished bool
	// A session that ended cleanly leaves no log behind: the log is for the
	// launch that failed, read by the launcher to say why.
	clean bool
}

// Run starts claude under a holder and keeps it until claude ends. It returns
// when the session is over.
func Run(ctx context.Context, spec Spec) error {
	if err := checkSpec(spec); err != nil {
		return err
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return fmt.Errorf("the directory of the stream sessions was not made: %w", err)
	}
	ln, err := listen(spec.SessionID)
	if err != nil {
		return err
	}
	logPath := LogPath(spec.SessionID)
	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)

	h := &Holder{
		spec:       spec,
		waiters:    map[string]chan json.RawMessage{},
		stderr:     &tail{limit: stderrKeep},
		log:        logFile,
		ln:         ln,
		socketPath: SocketPath(spec.SessionID),
		logPath:    logPath,
		statePath:  StatePath(spec.SessionID),
		state: State{
			Protocol:   Protocol,
			Name:       spec.Name,
			SessionID:  spec.SessionID,
			Holder:     os.Getpid(),
			Started:    time.Now(),
			Pending:    []Pending{},
			Queue:      []Queued{},
			Tasks:      []Task{},
			Foreground: []Task{},
			Shells:     []Shell{},
			Launched:   spec.Launched,
			Said:       spec.Resumed,
		},
	}
	defer h.cleanup()
	hookCtx, cancelHooks := context.WithCancel(ctx)
	defer cancelHooks()
	h.hookCtx = hookCtx

	if err := h.start(); err != nil {
		h.logf("claude did not start: %v", err)
		return err
	}
	h.logf("claude started, pid %d", h.cmd.Process.Pid)
	pendingFrom := ""
	switch {
	case spec.Resumed:
		pendingFrom = spec.SessionID
	case spec.PendingFrom != "":
		pendingFrom = spec.PendingFrom
	}
	if pendingFrom != "" {
		h.loadPending(pendingFrom)
		if pendingFrom != spec.SessionID {
			// Adopt the old file onto the new conversation id before any turn
			// starts; a write error leaves the previous file intact.
			h.syncPending()
		}
	}
	h.mu.Lock()
	if len(h.pending) > 0 {
		h.replayDone = make(chan struct{})
	}
	h.mu.Unlock()
	h.saveSummary()

	go h.serve(ln)
	go h.handshake()

	exit := make(chan error, 1)
	go func() { exit <- h.cmd.Wait() }()

	select {
	case err := <-exit:
		h.exited(err)
		return nil
	case <-ctx.Done():
		h.closeStdin()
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
		return nil
	}
}

func checkSpec(spec Spec) error {
	switch {
	case !uuidLike(spec.SessionID):
		return fmt.Errorf("the session id %q is not a uuid", spec.SessionID)
	case strings.TrimSpace(spec.Name) == "":
		return errors.New("the session has no name")
	case !filepath.IsAbs(spec.Dir):
		return fmt.Errorf("the project directory %q is not absolute", spec.Dir)
	case len(spec.Argv) == 0:
		return errors.New("there is no command to start")
	case spec.PendingFrom != "" && !uuidLike(spec.PendingFrom):
		return fmt.Errorf("the previous pending session id %q is not a uuid", spec.PendingFrom)
	}
	return nil
}

// listen takes the socket of a conversation. A socket left by a holder that
// died is taken over; one a live holder answers on is not — two holders of one
// conversation would write into one transcript from two processes.
func listen(sessionID string) (net.Listener, error) {
	path := SocketPath(sessionID)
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

func (h *Holder) start() error {
	// Keep the installed path before an update replaces our running inode.
	// Each callback opens that path anew, so hook logic follows the release.
	var err error
	h.hookPath, err = hookExecutable()
	if err != nil {
		return fmt.Errorf("the executor does not know its installed path: %w", err)
	}
	cmd := exec.Command(h.spec.Argv[0], h.spec.Argv[1:]...)
	cmd.Dir = h.spec.Dir
	cmd.Env = h.spec.Env
	cmd.Env = append(cmd.Environ(), hook.HeldEnv+"=1", hook.PIDEnv+"=")
	cmd.Stderr = h.stderr
	// Its own process group: a signal meant for the holder is not a signal to
	// the session, and the session ends by its stdin being closed.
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
		return err
	}
	h.cmd, h.stdin = cmd, stdin
	h.mu.Lock()
	h.state.PID = cmd.Process.Pid
	h.mu.Unlock()
	go h.read(stdout)
	return nil
}

func (h *Holder) finishReplay() {
	if h.replayDone != nil {
		h.replayOnce.Do(func() { close(h.replayDone) })
	}
}

func (h *Holder) waitReplay() {
	if h.replayDone != nil {
		<-h.replayDone
	}
}

// handshake asks claude what it is and, once it has answered, sends the
// first message and replays any restored pending input in order. A message sent
// before the handshake is read all the same, but a session that failed to
// start would then take a message nobody knows was lost.
func (h *Holder) handshake() {
	defer func() {
		if p := recover(); p != nil {
			h.logf("the handshake failed inside the holder: %v\n%s", p, debug.Stack())
		}
	}()
	defer h.finishReplay()
	resp, err := h.control(context.Background(), "initialize", handshakeFields, initWait)
	if err != nil {
		h.logf("claude did not answer the handshake: %v", err)
		return
	}
	var body struct {
		Response json.RawMessage `json:"response"`
	}
	_ = json.Unmarshal(resp, &body)
	var init struct {
		Mode string `json:"current_permission_mode"`
	}
	_ = json.Unmarshal(body.Response, &init)
	h.mu.Lock()
	h.state.Init = body.Response
	if init.Mode != "" {
		h.state.Mode = init.Mode
		if h.state.StartMode == "" {
			h.state.StartMode = init.Mode
		}
	}
	h.mu.Unlock()
	h.saveSummary()
	if err := keepTraits(body.Response, time.Now()); err != nil {
		h.logf("what claude said of its models was not kept: %v", err)
	}
	if err := keepCatalog(configDirOf(h.claudeEnv()), body.Response, time.Now()); err != nil {
		h.logf("the menu of the models of the account was not kept: %v", err)
	}
	if h.spec.RemoteControl {
		if _, err := h.control(context.Background(), "remote_control", map[string]any{"enabled": true}, remoteWait); err != nil {
			h.logf("remote control was not switched on: %v", err)
		}
	}
	h.sendMu.Lock()
	if strings.TrimSpace(h.spec.Intent) != "" {
		if _, err := h.sayLocked(h.spec.Intent, "", nil, false); err != nil {
			h.logf("the opening message was not sent: %v", err)
		} else {
			h.picked(h.spec.Intent)
		}
	}
	h.replayPendingLocked()
	h.sendMu.Unlock()
	h.saveSummary()
}

// ------------------------------------------------------------ reading claude

type event struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	ParentToolUseID string          `json:"parent_tool_use_id"`
	RequestID       string          `json:"request_id"`
	Request         json.RawMessage `json:"request"`
	Response        json.RawMessage `json:"response"`
	UUID            string          `json:"uuid"`
	Model           string          `json:"model"`
	PermissionMode  string          `json:"permissionMode"`
	Tasks           []Task          `json:"tasks"`
	TaskID          string          `json:"task_id"`
	TaskType        string          `json:"task_type"`
	ToolUseID       string          `json:"tool_use_id"`
	Description     string          `json:"description"`
	IsBackgrounded  *bool           `json:"is_backgrounded"`
	Message         json.RawMessage `json:"message"`
	Status          json.RawMessage `json:"status"`
	CompactResult   string          `json:"compact_result"`
	CommandUUID     string          `json:"command_uuid"`
	MessageUUID     string          `json:"message_uuid"`
	State           string          `json:"state"`
}

type toolAsk struct {
	Subtype     string          `json:"subtype"`
	CallbackID  string          `json:"callback_id"`
	ToolName    string          `json:"tool_name"`
	ToolUseID   string          `json:"tool_use_id"`
	Input       json.RawMessage `json:"input"`
	Description string          `json:"description"`
	Reason      string          `json:"decision_reason"`
	Suggestions json.RawMessage `json:"permission_suggestions"`
}

// read follows what claude writes. Everything that is not the state of the
// session or a request to it is dropped as it passes: the conversation is the
// transcript's, and the holder keeps no copy.
func (h *Holder) read(stdout io.Reader) {
	r := bufio.NewReaderSize(stdout, 1<<16)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var ev event
			if json.Unmarshal(line, &ev) == nil {
				h.handleSafely(ev)
			}
		}
		if err != nil {
			return
		}
	}
}

// The holder is claude's only way out: a holder that falls takes the session
// with it. A mistake in reading one event of claude's or in answering one
// request of the panel's costs that event or that request, not the session.
// Tests put a fault in here; the running holder has none.
var (
	faultInEvent   = func(event) {}
	faultInRequest = func(Request) {}
)

func (h *Holder) handleSafely(ev event) {
	defer func() {
		if p := recover(); p != nil {
			h.logf("reading a %s event failed, the event is skipped: %v\n%s", ev.Type, p, debug.Stack())
		}
	}()
	faultInEvent(ev)
	h.handle(ev)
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

func (h *Holder) sessionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state.SessionID != "" {
		return h.state.SessionID
	}
	return h.spec.SessionID
}

// switchSession moves the holder's socket, state file and active session id
// when claude starts a new conversation during an in-flight OpReset.
// The new socket and state file are published before the old ones are removed,
// so neither the collector nor the executor sees a gap.
func (h *Holder) switchSession(newID string) {
	if !uuidLike(newID) || newID == h.sessionID() {
		return
	}
	newLn, err := listen(newID)
	if err != nil {
		h.logf("conversation switch to %s failed to open socket: %v", newID, err)
		return
	}
	go h.serve(newLn)

	h.saveMu.Lock()
	if h.finished {
		h.saveMu.Unlock()
		_ = newLn.Close()
		_ = os.Remove(SocketPath(newID))
		return
	}
	h.mu.Lock()
	expired := h.expireResetLocked(time.Now())
	oldID := h.state.SessionID
	if expired || !h.resetPending || oldID == newID {
		h.mu.Unlock()
		h.saveMu.Unlock()
		if expired {
			h.logf("late reset window expired after %s; clearing pending reset", resetLateWait)
		}
		_ = newLn.Close()
		_ = os.Remove(SocketPath(newID))
		return
	}
	oldLn := h.ln
	oldSocket := h.socketPath
	oldState := h.statePath
	name := h.state.Name
	switchedAt := time.Now().UTC()
	h.state.SessionID = newID
	h.state.SwitchedFrom = oldID
	h.state.SwitchedAt = &switchedAt
	h.state.Pending = []Pending{}
	h.state.Foreground = []Task{}
	h.state.Compacting = nil
	h.state.Shells = []Shell{}
	h.state.Said = false
	if h.clearCmdID != "" {
		kept := h.state.Queue[:0]
		for _, q := range h.state.Queue {
			if q.UUID != h.clearCmdID {
				kept = append(kept, q)
			}
		}
		h.state.Queue = kept
	}
	h.ln = newLn
	h.socketPath = SocketPath(newID)
	h.resetPending = false
	h.resetExpires = time.Time{}
	if h.resetTimer != nil {
		h.resetTimer.Stop()
		h.resetTimer = nil
	}
	waiter := h.resetWaiter
	h.resetWaiter = nil
	lateIntent := h.pendingIntent
	h.pendingIntent = ""
	done := h.clearDone
	h.ignoredIDs = nil
	h.mu.Unlock()

	h.statePath = StatePath(newID)
	h.writeSummaryLocked()
	if oldState != "" && oldState != h.statePath {
		_ = os.Remove(oldState)
	}
	h.saveMu.Unlock()
	h.syncPending()

	if oldLn != nil {
		_ = oldLn.Close()
	}
	if oldSocket != "" && oldSocket != SocketPath(newID) {
		_ = os.Remove(oldSocket)
	}
	// Transfer host-side opening records right away so even a late switch after
	// resetWait expired never leaves child reports or own opening records on oldID.
	if err := KeepOpenedBySessionID(oldID, newID); err != nil {
		h.logf("opening record update from %s to %s failed: %v", oldID, newID, err)
	}
	if _, err := PassOwners(oldID, SessionOwner{Name: name, Conversation: newID}); err != nil {
		h.logf("child ownership transfer from %s to %s failed: %v", oldID, newID, err)
	}
	h.logf("conversation switched from %s to %s", oldID, newID)
	if waiter != nil {
		select {
		case waiter <- newID:
		default:
		}
		return
	}
	// The caller's resetWait already timed out before claude switched: wait
	// briefly for /clear to settle and still deliver the opening message.
	if strings.TrimSpace(lateIntent) != "" {
		go h.deliverLateIntent(done, lateIntent)
	}
}

func (h *Holder) deliverLateIntent(done chan struct{}, intent string) {
	if done != nil {
		select {
		case <-done:
		case <-time.After(resetSettleWait):
			h.mu.Lock()
			if h.clearDone == done {
				h.clearDone = nil
				h.clearCmdID = ""
				h.state.Busy = false
			}
			h.mu.Unlock()
			h.saveSummary()
		}
	}
	if _, err := h.say(intent, "", nil); err != nil {
		h.logf("late reset opening message was not sent: %v", err)
	}
}

// expireResetLocked clears an armed late-switch reset once its deadline has
// passed, reporting whether it expired one. Called under h.mu.
func (h *Holder) expireResetLocked(now time.Time) bool {
	if !h.resetPending || h.resetExpires.IsZero() || now.Before(h.resetExpires) {
		return false
	}
	h.resetPending = false
	h.pendingIntent = ""
	h.resetExpires = time.Time{}
	if h.resetTimer != nil {
		h.resetTimer.Stop()
		h.resetTimer = nil
	}
	h.clearDone = nil
	h.clearCmdID = ""
	return true
}

func (h *Holder) expireReset(gen uint64) {
	h.mu.Lock()
	expired := h.resetPending && h.resetGen == gen && h.resetWaiter == nil
	if expired {
		h.resetPending = false
		h.pendingIntent = ""
		h.resetExpires = time.Time{}
		h.resetTimer = nil
		h.clearDone = nil
		h.clearCmdID = ""
	}
	h.mu.Unlock()
	if expired {
		h.logf("late reset window expired after %s; clearing pending reset", resetLateWait)
	}
}

func (h *Holder) awaitingReset() bool {
	h.mu.Lock()
	expired := h.expireResetLocked(time.Now())
	pending := h.resetPending
	h.mu.Unlock()
	if expired {
		h.logf("late reset window expired after %s; clearing pending reset", resetLateWait)
	}
	return pending
}

func (h *Holder) noteIgnoredID(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ignoredIDs == nil {
		h.ignoredIDs = map[string]bool{}
	}
	if h.ignoredIDs[id] {
		return false
	}
	h.ignoredIDs[id] = true
	return true
}

func (h *Holder) signalClearDoneLocked() {
	if h.clearDone != nil {
		close(h.clearDone)
		h.clearDone = nil
		h.clearCmdID = ""
	}
}

func (h *Holder) handle(ev event) {
	if ev.ParentToolUseID == "" && uuidLike(ev.SessionID) && ev.SessionID != h.sessionID() {
		switch ev.Type {
		case "system", "result", "command_lifecycle", "assistant", "user":
			if h.awaitingReset() {
				h.switchSession(ev.SessionID)
			} else if h.noteIgnoredID(ev.SessionID) {
				h.logf("ignoring unexpected session_id %s on %s event outside reset (staying on %s)", ev.SessionID, ev.Type, h.sessionID())
			}
		}
	}
	switch ev.Type {
	case "control_request":
		h.onRequest(ev)
	case "control_response":
		h.onResponse(ev)
	case "control_cancel_request":
		h.dropPending(ev.RequestID)
	case "user":
		h.onUser(ev)
	case "command_lifecycle":
		h.onCommand(ev)
	case "system":
		h.onSystem(ev)
	case "result":
		h.mu.Lock()
		h.state.Busy = false
		// A turn that ended waits for nobody: a request left from it was
		// answered or withdrawn with the turn.
		h.state.Pending = []Pending{}
		// Nor does it wait on a call: a call in the foreground is part of
		// its turn.
		h.state.Foreground = []Task{}
		// Nor does it compact: a compaction interrupted ends with the turn,
		// and claude says nothing else about it.
		h.state.Compacting = nil
		if !h.resetPending {
			h.signalClearDoneLocked()
		}
		h.mu.Unlock()
		h.saveSummary()
	}
}

func (h *Holder) onRequest(ev event) {
	var ask toolAsk
	_ = json.Unmarshal(ev.Request, &ask)
	if ask.Subtype == "hook_callback" {
		go h.onHook(ev.RequestID, ask.CallbackID, ask.Input)
		return
	}
	if ask.Subtype != "can_use_tool" {
		// No other requests are registered by the panel. One it cannot answer is
		// refused at once rather than left to hang the turn.
		h.write(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": ev.RequestID,
			"error": fmt.Sprintf("the panel does not answer %s requests", ask.Subtype),
		}})
		return
	}
	h.mu.Lock()
	h.state.Pending = append(h.state.Pending, Pending{
		RequestID: ev.RequestID, Tool: ask.ToolName, ToolUseID: ask.ToolUseID, Input: ask.Input,
		Description: ask.Description, Reason: ask.Reason, Suggestions: ask.Suggestions, Since: time.Now(),
	})
	h.mu.Unlock()
	h.saveSummary()
}

func (h *Holder) onResponse(ev event) {
	var head struct {
		RequestID string `json:"request_id"`
	}
	_ = json.Unmarshal(ev.Response, &head)
	h.mu.Lock()
	ch := h.waiters[head.RequestID]
	delete(h.waiters, head.RequestID)
	h.mu.Unlock()
	if ch != nil {
		ch <- ev.Response
	}
}

// onUser notices that a message sent while claude was busy has been taken up:
// claude echoes a message back when it reads it.
func (h *Holder) onUser(ev event) {
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(ev.Message, &msg)
	h.callsAnswered(msg.Content)
	var text string
	_ = json.Unmarshal(msg.Content, &text)
	h.shellPrinted(text)
	if h.take(ev.UUID, text) {
		h.saveSummary()
	}
}

// callsAnswered takes the calls whose answer has come off the ones the turn
// waits on. The answer is the one end every call has — a command that
// finished, a subagent that reported, a call moved to the background, which
// answers at once — whatever claude says of the task behind it.
func (h *Holder) callsAnswered(content json.RawMessage) {
	var blocks []struct {
		Type      string `json:"type"`
		ToolUseID string `json:"tool_use_id"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, b := range blocks {
		if b.Type == "tool_result" {
			h.dropForeground(b.ToolUseID)
		}
	}
}

// onCommand notices that claude has taken up a message by the lifecycle it
// reports for it. A slash command claude runs itself — /cost, or /plugins it
// turns down — is never echoed back as a user message, and without this word
// it would stay in the queue for good and stand in the way of a switch.
//
// "started" is also where a turn begins that nobody sent a message for right
// now: a message left in the queue when the turn before it ended, a scheduled
// prompt, a turn resumed — claude starts them itself. The session is busy from
// that word to the result, or a switch would take it for free and cut the
// answer off. A shell command claude starts is no turn: it runs beside the
// conversation, and no result ends it.
func (h *Holder) onCommand(ev event) {
	switch ev.State {
	case "started":
		h.mu.Lock()
		if _, shell := h.shellOf(ev.CommandUUID); !shell {
			h.state.Busy = true
		}
		h.mu.Unlock()
		h.take(ev.CommandUUID, "")
		h.saveSummary()
	case "completed":
		if h.shellEnded(ev.CommandUUID) {
			return
		}
		changed := h.take(ev.CommandUUID, "")
		h.mu.Lock()
		if h.clearCmdID != "" && ev.CommandUUID == h.clearCmdID && h.resetWaiter == nil {
			h.state.Busy = false
			h.signalClearDoneLocked()
			changed = true
		}
		h.mu.Unlock()
		if changed {
			h.saveSummary()
		}
	}
}

// take removes a message or letter claude has read from the queue and the
// durable pending list, found by its id or, for an echo that lost it, by its
// text, and says whether the visible queue changed.
func (h *Holder) take(id, text string) bool {
	h.mu.Lock()
	queueChanged := false
	for i, q := range h.state.Queue {
		if (id != "" && q.UUID == id) || (text != "" && q.Text == text) {
			h.state.Queue = append(h.state.Queue[:i], h.state.Queue[i+1:]...)
			queueChanged = true
			break
		}
	}
	pendingChanged := false
	for i, item := range h.pending {
		if (id != "" && item.UUID == id) || (item.Kind == pendingMessage && text != "" && item.Text == text) {
			h.pending = append(h.pending[:i], h.pending[i+1:]...)
			pendingChanged = true
			break
		}
	}
	h.mu.Unlock()
	if pendingChanged {
		h.syncPending()
	}
	return queueChanged
}

func (h *Holder) onSystem(ev event) {
	h.mu.Lock()
	switch ev.Subtype {
	case "init":
		// Claude writes it as a turn begins, and only then — a turn it starts
		// on its own for the news of a background task too, with no word of a
		// message before it.
		h.state.Busy = true
		if ev.Model != "" {
			h.state.Model = ev.Model
		}
		if ev.PermissionMode != "" {
			h.state.Mode = ev.PermissionMode
		}
	case "status":
		if ev.PermissionMode != "" {
			h.state.Mode = ev.PermissionMode
		}
		h.compacting(ev)
	case "compact_boundary":
		h.state.Compacting = nil
	case "background_tasks_changed":
		h.state.Tasks = append([]Task{}, ev.Tasks...)
	case "task_started":
		// A shell command or a subagent the turn waits on is a task claude
		// registers in the foreground; one started in the background is
		// followed by background_tasks_changed. The calls in the foreground
		// are not in the state file, so nothing is written for them.
		if ev.IsBackgrounded != nil && !*ev.IsBackgrounded && ev.TaskID != "" {
			h.state.Foreground = append(h.state.Foreground, Task{
				ID: ev.TaskID, Type: ev.TaskType, Description: ev.Description, ToolUseID: ev.ToolUseID,
			})
		}
		h.mu.Unlock()
		return
	case "peer_message_hold":
		h.mu.Unlock()
		// Held peer letters stay pending on disk until claude either accepts
		// them (onUser / onCommand) or reports them discarded.
		if ev.MessageUUID != "" {
			switch ev.State {
			case "dismissed", "denied", "rejected", "dropped":
				h.dropPendingItem(ev.MessageUUID)
			}
		}
		return
	default:
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	h.saveSummary()
}

// dropForeground takes the call a tool_result answers off the calls the turn
// waits on. Called under h.mu.
func (h *Holder) dropForeground(use string) {
	for i, t := range h.state.Foreground {
		if use != "" && t.ToolUseID == use {
			h.state.Foreground = append(h.state.Foreground[:i], h.state.Foreground[i+1:]...)
			return
		}
	}
}

// compacting follows a compaction by the status claude reports: "compacting"
// when it starts and again every half a minute while it runs, anything else
// once it is over. The start is kept from the first report — the repeats would
// set the clock back. A status that carries a mode and no outcome of a
// compaction reports a change of mode, not the end of one. Called under h.mu.
func (h *Holder) compacting(ev event) {
	var status *string
	if len(ev.Status) == 0 || json.Unmarshal(ev.Status, &status) != nil {
		return
	}
	if status != nil && *status == "compacting" {
		if h.state.Compacting == nil {
			now := time.Now()
			h.state.Compacting = &now
		}
		return
	}
	if ev.PermissionMode != "" && ev.CompactResult == "" {
		return
	}
	h.state.Compacting = nil
}

func (h *Holder) dropPending(requestID string) {
	h.mu.Lock()
	for i, p := range h.state.Pending {
		if p.RequestID == requestID {
			h.state.Pending = append(h.state.Pending[:i], h.state.Pending[i+1:]...)
			break
		}
	}
	h.mu.Unlock()
	h.saveSummary()
}

// ------------------------------------------------------------ writing claude

func (h *Holder) write(obj any) error {
	line, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if h.closed {
		return errors.New("the session is closing and takes no more input")
	}
	_, err = h.stdin.Write(append(line, '\n'))
	return err
}

// clearing are the commands that start a conversation under a new id. A plain
// send bypasses the panel's handoff and ownership transfer, so clearing must
// reach claude only through OpReset.
var clearing = map[string]bool{"/clear": true, "/reset": true, "/new": true}

func (h *Holder) send(text, id string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.New("the message is empty")
	}
	if fields := strings.Fields(text); clearing[fields[0]] {
		return "", fmt.Errorf("%s clears the conversation under a new id and bypasses handoff and ownership transfer: use Reset context instead", fields[0])
	}
	h.waitReplay()
	h.sendMu.Lock()
	id, err := h.sayLocked(text, id, nil, true)
	h.sendMu.Unlock()
	if err != nil {
		return "", err
	}
	h.picked(text)
	h.saveSummary()
	return id, nil
}

// reset runs /clear inside the running claude process, waits for the holder to
// follow the new conversation id, and sends intent into the fresh context when
// provided. Once /clear has switched to a new conversation id, a failed
// opening message is returned as a warning rather than a hard failure so the
// caller still transfers ownership and live service state to the new id.
func (h *Holder) reset(intent string, force bool) (string, string, error) {
	if !h.resetMu.TryLock() {
		return "", "", errors.New("a reset is still pending")
	}
	defer h.resetMu.Unlock()

	h.mu.Lock()
	expired := h.expireResetLocked(time.Now())
	if h.closed {
		h.mu.Unlock()
		return "", "", errors.New("the session is closing and takes no more input")
	}
	if h.resetPending {
		h.mu.Unlock()
		return "", "", errors.New("a reset is still pending")
	}
	wasBusy := h.state.Busy
	if wasBusy && !force {
		h.mu.Unlock()
		return "", "", errors.New("the session is busy; wait for the turn to end or force the reset")
	}
	h.mu.Unlock()
	if expired {
		h.logf("late reset window expired after %s; clearing pending reset", resetLateWait)
	}

	if wasBusy && force {
		_, _ = h.control(context.Background(), "interrupt", nil, controlWait)
	}

	cmdID := newUUID()
	waiter := make(chan string, 1)
	done := make(chan struct{})
	h.mu.Lock()
	h.resetGen++
	gen := h.resetGen
	h.resetPending = true
	h.resetExpires = time.Time{}
	if h.resetTimer != nil {
		h.resetTimer.Stop()
		h.resetTimer = nil
	}
	h.resetWaiter = waiter
	h.pendingIntent = intent
	h.clearDone = done
	h.clearCmdID = cmdID
	h.mu.Unlock()

	if _, err := h.say("/clear", cmdID, nil); err != nil {
		h.mu.Lock()
		if h.resetWaiter == waiter {
			h.resetPending = false
			h.resetExpires = time.Time{}
			h.resetWaiter = nil
			h.pendingIntent = ""
		}
		if h.clearDone == done {
			h.clearDone = nil
			h.clearCmdID = ""
		}
		h.mu.Unlock()
		return "", "", err
	}

	var newID string
	select {
	case got, ok := <-waiter:
		if !ok || got == "" {
			return "", "", errors.New("claude ended before the conversation reset")
		}
		newID = got
	case <-time.After(resetWait):
		// Keep resetPending and pendingIntent armed for a bounded late-switch
		// window (resetLateWait, ending well before the service's restartGrace
		// retry) because /clear was already sent to claude.
		h.mu.Lock()
		if h.resetWaiter == waiter {
			h.resetWaiter = nil
			if h.resetPending && h.resetGen == gen {
				h.resetExpires = time.Now().Add(resetLateWait)
				h.resetTimer = time.AfterFunc(resetLateWait, func() { h.expireReset(gen) })
			}
		}
		h.mu.Unlock()
		return "", "", fmt.Errorf("claude did not report a new conversation id after /clear in %s", resetWait)
	}

	select {
	case <-done:
	case <-time.After(resetSettleWait):
		h.mu.Lock()
		if h.clearDone == done {
			h.clearDone = nil
			h.clearCmdID = ""
			h.state.Busy = false
		}
		h.mu.Unlock()
		h.saveSummary()
	}

	if strings.TrimSpace(intent) != "" {
		if _, err := h.say(intent, "", nil); err != nil {
			return newID, fmt.Sprintf("the opening message was not sent: %v", err), nil
		}
	}
	return newID, "", nil
}

// say writes a transient message to claude without persisting it across
// restarts. Extra are fields of the message beside its text.
func (h *Holder) say(text, id string, extra map[string]any) (string, error) {
	h.sendMu.Lock()
	id, err := h.sayLocked(text, id, extra, false)
	h.sendMu.Unlock()
	if err != nil {
		return "", err
	}
	h.saveSummary()
	return id, nil
}

// sayLocked writes a message to claude and keeps it in the queue (and, when
// persist is true for non-panel input, on disk) until claude accepts it.
// Caller holds h.sendMu.
func (h *Holder) sayLocked(text, id string, extra map[string]any, persist bool) (string, error) {
	if id == "" {
		id = newUUID()
	} else if !uuidLike(id) {
		return "", fmt.Errorf("the message id %q is not a uuid", id)
	}
	panel := action.IsPanelMessage(text)
	keep := persist && !panel
	h.mu.Lock()
	if h.dropPendingOnExit {
		h.mu.Unlock()
		return "", errors.New("the session is closing and takes no more input")
	}
	sid := h.state.SessionID
	if sid == "" {
		sid = h.spec.SessionID
	}
	now := time.Now()
	if !panel {
		h.state.Queue = append(h.state.Queue, Queued{UUID: id, Text: text, Since: now})
	}
	if keep {
		h.pending = append(h.pending, pendingItem{Kind: pendingMessage, UUID: id, Text: text, Since: now})
	}
	h.state.Busy = true
	h.mu.Unlock()
	if keep {
		// Persist before writing so a hard shutdown cannot lose the message
		// without claude having acknowledged it.
		h.syncPending()
	}
	msg := map[string]any{
		"type": "user", "session_id": sid, "parent_tool_use_id": nil, "uuid": id,
		"message": map[string]any{"role": "user", "content": text},
	}
	for key, value := range extra {
		msg[key] = value
	}
	if err := h.write(msg); err != nil {
		h.mu.Lock()
		if !panel {
			h.removeQueuedLocked(id)
		}
		if keep {
			h.removePendingLocked(id)
		}
		h.mu.Unlock()
		if keep {
			h.syncPending()
		}
		return "", err
	}
	h.mu.Lock()
	h.state.Said = true
	h.mu.Unlock()
	return id, nil
}

// letter writes a peer letter to claude. Claude takes a message on its input
// as its person's words unless origin names peer; unasserted cross-session
// letters omit fromMode so bypass recipients run their own crossSessionInbound
// check while panel letters assert the recipient class to avoid prompt holds.
func (h *Holder) letter(req Request) error {
	if strings.TrimSpace(req.Text) == "" {
		return errors.New("the letter is empty")
	}
	id := req.UUID
	if id == "" {
		id = newUUID()
	} else if !uuidLike(id) {
		return errors.New("the letter id is not a uuid")
	}
	h.waitReplay()
	h.sendMu.Lock()
	h.mu.Lock()
	if h.dropPendingOnExit {
		h.mu.Unlock()
		h.sendMu.Unlock()
		return errors.New("the session is closing and takes no more input")
	}
	sid := h.state.SessionID
	if sid == "" {
		sid = h.spec.SessionID
	}
	from, class := letterOrigin(req.PeerFrom, req.Unasserted, h.state.Mode, h.spec.Argv)
	h.pending = append(h.pending, pendingItem{
		Kind:       pendingLetter,
		UUID:       id,
		Text:       req.Text,
		PeerFrom:   from,
		Unasserted: req.Unasserted,
		Since:      time.Now(),
	})
	h.mu.Unlock()
	h.syncPending()
	msg := letterMessage(sid, id, req.Text, from, class)
	if err := h.write(msg); err != nil {
		h.mu.Lock()
		h.removePendingLocked(id)
		h.mu.Unlock()
		h.syncPending()
		h.sendMu.Unlock()
		return err
	}
	h.mu.Lock()
	h.state.Said = true
	h.mu.Unlock()
	h.sendMu.Unlock()
	h.saveSummary()
	return nil
}

// peerClass is the permission class claude counts a session in for the
// letters of other sessions: "bypass" for one that runs tools without asking
// — bypassPermissions, and plan mode entered from it — "prompting" for any
// other. Before claude has named its mode, the mode it was started in is the
// one it runs.
func peerClass(mode string, argv []string) string {
	bypassable := false
	start := ""
	for i, a := range argv {
		switch {
		case a == "--dangerously-skip-permissions" || a == "--allow-dangerously-skip-permissions":
			bypassable = true
		case a == "--permission-mode" && i+1 < len(argv):
			start = argv[i+1]
		case strings.HasPrefix(a, "--permission-mode="):
			start = strings.TrimPrefix(a, "--permission-mode=")
		}
	}
	if start == "bypassPermissions" {
		bypassable = true
	}
	if mode == "" {
		mode = start
	}
	if mode == "bypassPermissions" || (mode == "plan" && bypassable) {
		return "bypass"
	}
	return "prompting"
}

// cancelled reads whether claude took a message back from its queue.
func cancelled(resp json.RawMessage) bool {
	var body struct {
		Response struct {
			Cancelled bool `json:"cancelled"`
		} `json:"response"`
	}
	return json.Unmarshal(resp, &body) == nil && body.Response.Cancelled
}

// unqueue forgets a message claude took back: it will never be read, and a
// queue that still held it would stand in the way of a switch for good.
func (h *Holder) unqueue(id string) {
	h.mu.Lock()
	kept := h.state.Queue[:0]
	var gone []string
	for _, q := range h.state.Queue {
		if q.UUID != id {
			kept = append(kept, q)
			continue
		}
		gone = append(gone, q.Text)
	}
	h.state.Queue = kept
	pendingChanged := h.removePendingLocked(id)
	sid := h.state.SessionID
	if sid == "" {
		sid = h.spec.SessionID
	}
	h.mu.Unlock()
	if pendingChanged {
		h.syncPending()
	}
	h.saveSummary()
	for _, text := range gone {
		if err := withdraw(sid, text); err != nil {
			h.logf("a message taken back was not marked as such: %v", err)
		}
	}
}

// withdraw adds the fingerprint of a message taken back to the list of its
// conversation. A message sent twice and taken back once is listed once: the
// feed marks only as many of its copies as were taken back.
func withdraw(sessionID, text string) error {
	return rewrite(WithdrawnPath(sessionID), func(list []string) []string {
		return append(list, Fingerprint(text))
	})
}

// keptMu keeps the files that outlive the holder to one writer at a time: two
// answers given at once would each write the list back without the other.
var keptMu sync.Mutex

// rewrite reads a list kept in a file, changes it and puts it back whole, so a
// reader never finds half of it.
func rewrite[T any](path string, change func([]T) []T) error {
	keptMu.Lock()
	defer keptMu.Unlock()
	var list []T
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	body, err := json.Marshal(change(list))
	if err != nil {
		return err
	}
	return Keep(path, body)
}

// picked remembers a model or an effort chosen by a message: a slash command
// is a message on the stream, whether the panel sent it or a person typed it.
func (h *Holder) picked(text string) {
	fields := strings.Fields(text)
	if len(fields) != 2 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch fields[0] {
	case "/model":
		h.state.Picked = fields[1]
	case "/effort":
		h.state.Effort = fields[1]
	}
}

func (h *Holder) respond(requestID string, response json.RawMessage) error {
	if len(response) == 0 || !json.Valid(response) {
		return errors.New("the answer is not JSON")
	}
	h.mu.Lock()
	var asked *Pending
	for _, p := range h.state.Pending {
		if p.RequestID == requestID {
			asked = &p
			break
		}
	}
	h.mu.Unlock()
	if asked == nil {
		return fmt.Errorf("the session is not asking %q — it was answered or withdrawn", requestID)
	}
	// The answer is on the disk before claude has it: the collector parses
	// a record once, and a result read before its permit stays without one.
	permit, kept := permitOf(*asked, response)
	if kept {
		if err := h.keepPermit(permit); err != nil {
			h.logf("an answer to a permission was not kept for the feed: %v", err)
			kept = false
		}
	}
	err := h.write(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": requestID, "response": response,
	}})
	if err != nil {
		if kept {
			h.dropPermit(permit.Use)
		}
		return err
	}
	h.dropPending(requestID)
	return nil
}

// permitOf reads the answer to a permission the feed shows. A question is
// not one: its answer is in the transcript, and the feed has a card for it.
func permitOf(p Pending, response json.RawMessage) (Permit, bool) {
	if p.Tool == "AskUserQuestion" || p.ToolUseID == "" {
		return Permit{}, false
	}
	var answer struct {
		Behavior string            `json:"behavior"`
		Rules    []json.RawMessage `json:"updatedPermissions"`
	}
	if json.Unmarshal(response, &answer) != nil || (answer.Behavior != "allow" && answer.Behavior != "deny") {
		return Permit{}, false
	}
	return Permit{
		Use: p.ToolUseID, Tool: p.Tool, Decision: answer.Behavior,
		Lasting: answer.Behavior == "allow" && len(answer.Rules) > 0,
	}, true
}

func (h *Holder) keepPermit(p Permit) error {
	return rewrite(PermitsPath(h.sessionID()), func(list []Permit) []Permit {
		return append(list, p)
	})
}

// dropPermit takes back an answer claude never got.
func (h *Holder) dropPermit(use string) {
	err := rewrite(PermitsPath(h.sessionID()), func(list []Permit) []Permit {
		kept := list[:0]
		for _, p := range list {
			if p.Use != use {
				kept = append(kept, p)
			}
		}
		return kept
	})
	if err != nil {
		h.logf("an answer claude never got is still kept for the feed: %v", err)
	}
}

func (h *Holder) control(ctx context.Context, subtype string, fields map[string]any, wait time.Duration) (json.RawMessage, error) {
	h.mu.Lock()
	h.seq++
	id := fmt.Sprintf("panel-%d", h.seq)
	ch := make(chan json.RawMessage, 1)
	h.waiters[id] = ch
	h.mu.Unlock()

	req := map[string]any{"subtype": subtype}
	for k, v := range fields {
		if k != "subtype" {
			req[k] = v
		}
	}
	if err := h.write(map[string]any{"type": "control_request", "request_id": id, "request": req}); err != nil {
		h.forget(id)
		return nil, err
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("claude ended before it answered %s", subtype)
		}
		var head struct {
			Subtype string `json:"subtype"`
			Error   string `json:"error"`
		}
		_ = json.Unmarshal(resp, &head)
		if head.Subtype == "error" {
			return resp, fmt.Errorf("claude refused %s: %s", subtype, head.Error)
		}
		return resp, nil
	case <-time.After(wait):
		h.forget(id)
		return nil, fmt.Errorf("claude did not answer %s in %s", subtype, wait)
	case <-ctx.Done():
		h.forget(id)
		return nil, ctx.Err()
	}
}

func (h *Holder) forget(id string) {
	h.mu.Lock()
	delete(h.waiters, id)
	h.mu.Unlock()
}

func (h *Holder) closeStdin() {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if !h.closed {
		h.closed = true
		_ = h.stdin.Close()
	}
}

// ------------------------------------------------------------ the socket

func (h *Holder) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go h.answer(conn)
	}
}

func requestWait(req Request) time.Duration {
	if req.Op == OpReset {
		// Forced reset may wait on interrupt (controlWait), new session id
		// (resetWait), and /clear settling (resetSettleWait).
		return controlWait + resetWait + resetSettleWait + 10*time.Second
	}
	if req.Op == OpControl {
		return replyWait(req.Subtype)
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
	_ = conn.SetDeadline(time.Now().Add(requestWait(req) + 5*time.Second))
	_ = json.NewEncoder(conn).Encode(h.doSafely(req))
}

func (h *Holder) do(req Request) Reply {
	switch req.Op {
	case OpState:
		s := h.snapshot()
		return Reply{OK: true, State: &s}
	case OpSend:
		id, err := h.send(req.Text, req.UUID)
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true, UUID: id}
	case OpShell:
		id, err := h.shell(req.Text, req.UUID)
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true, UUID: id}
	case OpLetter:
		if err := h.letter(req); err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	case OpRespond:
		if err := h.respond(req.RequestID, req.Response); err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	case OpControl:
		if !Controls[req.Subtype] {
			return Reply{Error: fmt.Sprintf("%q %s", req.Subtype, NoSuchControl)}
		}
		if err := vetSettings(req.Subtype, req.Fields); err != nil {
			return Reply{Error: err.Error()}
		}
		resp, err := h.control(context.Background(), req.Subtype, req.Fields, replyWait(req.Subtype))
		resp = trimAnswer(req.Subtype, resp)
		if err != nil {
			return Reply{Error: err.Error(), Response: resp}
		}
		if req.Subtype == "apply_flag_settings" {
			if err := h.flagsApplied(context.Background(), req.Fields); err != nil {
				return Reply{Error: err.Error()}
			}
		}
		// Claude names the model it runs on with the next turn, not with the
		// answer: the model the person has just been told was set is not left
		// to arrive with it.
		if model, ok := req.Fields["model"].(string); ok && req.Subtype == "set_model" {
			h.picked("/model " + model)
			h.mu.Lock()
			h.state.Model = model
			h.mu.Unlock()
			h.saveSummary()
		}
		// claude reports a new mode by an event of its own, but a mode the
		// person has just been told was set is not left to arrive later.
		if mode, ok := req.Fields["mode"].(string); ok && req.Subtype == "set_permission_mode" {
			h.mu.Lock()
			h.state.Mode = mode
			h.mu.Unlock()
			h.saveSummary()
		}
		if id, ok := req.Fields["message_uuid"].(string); ok && req.Subtype == "cancel_async_message" && cancelled(resp) {
			h.unqueue(id)
		}
		return Reply{OK: true, Response: resp}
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
			h.pending = nil
		}
		busy := h.state.Busy && len(h.state.Pending) == 0
		h.mu.Unlock()
		if req.DropPending {
			h.syncPending()
		}
		h.closeStdin()
		return Reply{OK: true, WasBusy: &busy}
	}
	return Reply{Error: fmt.Sprintf("%s: %q", NoSuchOp, req.Op)}
}

func (h *Holder) snapshot() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.state
	s.Pending = append([]Pending{}, h.state.Pending...)
	s.Queue = append([]Queued{}, h.state.Queue...)
	s.Tasks = append([]Task{}, h.state.Tasks...)
	s.Foreground = append([]Task{}, h.state.Foreground...)
	s.Shells = append([]Shell{}, h.state.Shells...)
	return s
}

// ------------------------------------------------------------ the state file

func (h *Holder) saveSummary() {
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	if h.finished {
		return
	}
	h.writeSummaryLocked()
}

func (h *Holder) writeSummaryLocked() {
	s := h.snapshot()
	sum := Summary{
		Protocol: s.Protocol, Name: s.Name, SessionID: s.SessionID, PID: s.PID, Holder: s.Holder,
		Started: s.Started, Busy: s.Busy, Model: s.Model, Mode: s.Mode, Effort: s.Effort, Waiting: []string{}, WaitingUses: []string{},
		Queue: len(s.Queue), Tasks: len(s.Tasks), Compacting: s.Compacting, SwitchedFrom: s.SwitchedFrom, SwitchedAt: s.SwitchedAt, Updated: time.Now(),
		Queued: []QueueRef{},
	}
	for _, q := range s.Queue {
		sum.Queued = append(sum.Queued, QueueRef{MessageID: q.UUID, Fingerprint: Fingerprint(q.Text), Since: q.Since})
	}
	for _, p := range s.Pending {
		sum.Waiting = append(sum.Waiting, p.Tool)
		sum.WaitingUses = append(sum.WaitingUses, p.ToolUseID)
	}
	body, err := json.Marshal(sum)
	if err != nil {
		return
	}
	path := h.statePath
	tmp := path + ".tmp"
	if os.WriteFile(tmp, body, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

func (h *Holder) exited(err error) {
	code := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	h.logf("claude ended, exit %d", code)
	failed := failedStart(code, time.Since(h.state.Started))
	h.clean = !failed
	if failed {
		if said := strings.TrimSpace(h.stderr.String()); said != "" {
			h.logf("what it said on the way out:\n%s", said)
		}
	}
	h.mu.Lock()
	for id, ch := range h.waiters {
		close(ch)
		delete(h.waiters, id)
	}
	if h.resetWaiter != nil {
		close(h.resetWaiter)
		h.resetWaiter = nil
	}
	h.signalClearDoneLocked()
	h.mu.Unlock()
}

// failedStart says whether a session ended as a launch that did not take: an
// error within its first minute. Anything else is a session that lived — the
// panel closes one with a signal, and its exit code says so — and leaves no
// log behind.
func failedStart(code int, lived time.Duration) bool {
	return code != 0 && lived < startGrace
}

func (h *Holder) cleanup() {
	h.saveMu.Lock()
	h.finished = true
	statePath := h.statePath
	h.saveMu.Unlock()
	h.mu.Lock()
	ln := h.ln
	socketPath := h.socketPath
	logPath := h.logPath
	if h.resetTimer != nil {
		h.resetTimer.Stop()
		h.resetTimer = nil
	}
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

// tail keeps the last bytes written to it.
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

// ------------------------------------------------------------ ids

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// NewSessionID returns an id for a new conversation.
func NewSessionID() string { return newUUID() }

func uuidLike(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}
