package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxRequest    = UploadBytesMax/3*4 + 64<<10
	writeTimeout  = 5 * time.Second
	resultTTL     = 10 * time.Minute
	socketMode    = 0o600
	dirMode       = 0o700
	maxSocketPath = 100
)

// Executor performs one permitted action.
type Executor interface {
	Execute(ctx context.Context, req Request) (detail string, err error)
}

// Asker is an executor that can answer questions about a session.
type Asker interface {
	Permission(ctx context.Context, target string) (*Permission, error)
}

// WindowAsker is an executor that can tell whether a session has a window open.
type WindowAsker interface {
	Window(ctx context.Context, target string) (*Window, error)
}

// ModelsAsker is an executor that knows what a session can be switched to.
type ModelsAsker interface {
	Models(ctx context.Context, target string) (*Models, error)
}

// McpAsker is an executor that knows the MCP servers of a session; discover
// lists those of a codex session as configured now.
type McpAsker interface {
	Mcp(ctx context.Context, target string, discover bool) (*Mcp, error)
}

// StatusAsker is an executor that knows what a session says about itself.
type StatusAsker interface {
	Status(ctx context.Context, target string) (*Status, error)
}

// SetupAsker is an executor that knows what a session is set up with.
type SetupAsker interface {
	Setup(ctx context.Context, target, part string) (*Setup, error)
}

// Opener is an executor that names the session a New or a resume of codex
// brought up. Claude comes up under the name of its project or the first free
// one after it; a codex thread is named by its id, which nobody knows before
// the daemon makes it or the archive is read, and the screen opens the session
// by this name.
type Opener interface {
	Open(ctx context.Context, req Request) (detail, session string, err error)
}

// Homes is an executor that starts sessions on the accounts of working
// contours. StartHome guards the home of the account a project starts on and
// points the project at it, or returns nil for a project on a config
// directory; it refuses a project naming the home of an account by its path,
// which the executor builds from the account's names alone.
type Homes interface {
	StartHome(p *Project) (*AccountHome, error)
}

// Capable is an executor that does not do everything listed in Kinds.
type Capable interface {
	Kinds() []Kind
}

// ExecutorFunc adapts a plain function into an Executor.
type ExecutorFunc func(ctx context.Context, req Request) (string, error)

func (f ExecutorFunc) Execute(ctx context.Context, req Request) (string, error) { return f(ctx, req) }

// Server accepts requests from the service.
type Server struct {
	path    string
	exec    Executor
	timeout time.Duration
	drain   time.Duration

	mu      sync.Mutex
	results map[string]*result
}

func (s *Server) kinds() []Kind {
	if able, ok := s.exec.(Capable); ok {
		return able.Kinds()
	}
	return Kinds
}

type result struct {
	done chan struct{}
	resp Response
	at   time.Time
}

// NewServer prepares an executor with a ceiling on one action.
func NewServer(path string, exec Executor, timeout time.Duration) *Server {
	if timeout <= 0 {
		timeout = time.Minute
	}
	return &Server{path: path, exec: exec, timeout: timeout, drain: 30 * time.Second, results: map[string]*result{}}
}

// Listen opens the socket with owner-only permissions.
func (s *Server) Listen() (net.Listener, error) {
	if len(s.path) > maxSocketPath {
		return nil, fmt.Errorf("the socket path is %d characters, the kernel takes no more than %d: %s",
			len(s.path), maxSocketPath, s.path)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("socket directory: %w", err)
	}
	if err := os.Chmod(dir, dirMode); err != nil {
		return nil, fmt.Errorf("socket directory permissions: %w", err)
	}
	if info, err := os.Stat(s.path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is taken by something that is not a socket", s.path)
		}
		// A socket another executor answers on is that executor's, not a
		// stale one: taking its path leaves the live executor serving nobody.
		if conn, err := net.DialTimeout("unix", s.path, time.Second); err == nil {
			conn.Close()
			return nil, fmt.Errorf("another executor answers on %s", s.path)
		}
		if err := os.Remove(s.path); err != nil {
			return nil, fmt.Errorf("stale socket: %w", err)
		}
	}

	ln, err := net.Listen("unix", s.path)
	if err != nil {
		return nil, fmt.Errorf("socket %s: %w", s.path, err)
	}
	if err := os.Chmod(s.path, socketMode); err != nil {
		ln.Close()
		return nil, fmt.Errorf("socket permissions: %w", err)
	}
	return ln, nil
}

// Run serves the socket until the context is cancelled.
func (s *Server) Run(ctx context.Context, ln net.Listener) error {
	// Stop accepting at once, but let an accepted restart finish its launch.
	// The drain ends before the service manager's stop deadline.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
		case <-finished:
			return
		}
		ln.Close()
		timer := time.NewTimer(s.drain)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-finished:
		}
	}()

	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accepting a connection: %w", err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.serve(ctx, runCtx, conn)
		}()
	}
}

func (s *Server) serve(ctx, launchCtx context.Context, conn net.Conn) {
	defer conn.Close()

	var req Request
	if err := json.NewDecoder(io.LimitReader(idleReader{conn}, maxRequest)).Decode(&req); err != nil {
		if errors.Is(err, io.EOF) {
			return
		}
		s.reply(conn, Response{OK: false, Error: "the request was not parsed: " + err.Error()})
		return
	}

	switch req.Kind {
	case SessionOpen, SessionResume, SessionRestart, SessionReset, SessionConvert, SessionMove, SessionSwitch, SessionBGAdopt:
		ctx = launchCtx
	}
	resp := s.handle(ctx, req)
	s.reply(conn, resp)
}

func (s *Server) handle(ctx context.Context, req Request) Response {
	if err := req.Validate(); err != nil {
		log.Printf("aacpanel-exec: rejected: %v", err)
		return Failed(req.ID, err, 0)
	}

	if req.Ask == AskKinds {
		return Response{ID: req.ID, OK: true, Kinds: s.kinds()}
	}
	if req.Ask == AskHeavy {
		asker, ok := s.exec.(HeavyAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor keeps no queue of heavy runs"), 0)
		}
		view, err := asker.Heavy(ctx)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Heavy: view}
	}

	if req.Ask == AskHeadroom {
		asker, ok := s.exec.(HeadroomAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor cannot measure the host's headroom"), 0)
		}
		room, err := asker.Headroom(ctx)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Headroom: room}
	}
	if req.Ask == AskSleepingAlarms {
		asker, ok := s.exec.(SleepingAlarmsAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not read sleeping alarms"), 0)
		}
		alarms, err := asker.SleepingAlarms(ctx)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, SleepingAlarms: alarms}
	}

	if req.Ask == AskTerms {
		asker, ok := s.exec.(TermsAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor keeps no terminals of the panel"), 0)
		}
		terms, err := asker.Terms(ctx)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Terms: terms}
	}

	if req.Ask == AskSecrets {
		asker, ok := s.exec.(SecretsAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor keeps no secrets"), 0)
		}
		secrets, err := asker.Secrets(ctx)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Secrets: secrets}
	}

	if req.Ask == AskPlugin {
		asker, ok := s.exec.(PluginAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not host plugins"), 0)
		}
		out, err := asker.PluginOp(ctx, *req.PluginOp)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, PluginOp: out}
	}

	if req.Ask == AskCodexModels {
		asker, ok := s.exec.(CodexModelsAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know the models of codex"), 0)
		}
		account := ""
		if req.Account != nil {
			account = req.Account.Name
		}
		models, err := asker.CodexModels(ctx, req.Contour, account)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, CodexModels: models}
	}

	if req.Ask == AskAgyModels {
		asker, ok := s.exec.(AgyModelsAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know the models of agy"), 0)
		}
		models, err := asker.AgyModels(ctx)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, AgyModels: models}
	}

	if req.Ask == AskProcesses {
		asker, ok := s.exec.(ProcessesAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know the background terminals of codex"), 0)
		}
		list, err := asker.Processes(ctx, req.Target)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Processes: list}
	}

	if req.Ask == AskGuards {
		keeper, ok := s.exec.(GuardKeeper)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not keep the context guards"), 0)
		}
		if err := keeper.KeepGuards(ctx, req.Guards); err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true}
	}

	if req.Ask == AskPermission {
		asker, ok := s.exec.(Asker)
		if !ok {
			return Failed(req.ID, errors.New("this executor cannot read session dialogs"), 0)
		}
		perm, err := asker.Permission(ctx, req.Target)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Permission: perm}
	}

	if req.Ask == AskWindow {
		asker, ok := s.exec.(WindowAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know about session windows"), 0)
		}
		win, err := asker.Window(ctx, req.Target)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Window: win}
	}

	if req.Ask == AskModels {
		asker, ok := s.exec.(ModelsAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know the models of a session"), 0)
		}
		models, err := asker.Models(ctx, req.Target)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Models: models}
	}

	if req.Ask == AskMcp {
		asker, ok := s.exec.(McpAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know the MCP servers of a session"), 0)
		}
		mcp, err := asker.Mcp(ctx, req.Target, req.Discover)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Mcp: mcp}
	}

	if req.Ask == AskIntent {
		asker, ok := s.exec.(IntentAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know the messages of a session"), 0)
		}
		values, err := asker.Intents(ctx, req.Target)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Intents: values}
	}

	if req.Ask == AskStatus {
		asker, ok := s.exec.(StatusAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know what a session says about itself"), 0)
		}
		status, err := asker.Status(ctx, req.Target)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Status: status}
	}

	if req.Ask == AskSetup {
		asker, ok := s.exec.(SetupAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know what a session is set up with"), 0)
		}
		setup, err := asker.Setup(ctx, req.Target, req.Part)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Setup: setup}
	}

	if req.Ask == AskCommands {
		asker, ok := s.exec.(CommandsAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not know the commands of a session"), 0)
		}
		commands, err := asker.Commands(ctx, req.Target)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Commands: commands}
	}

	if req.Ask == AskOpening {
		asker, ok := s.exec.(OpeningAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not read session openings"), 0)
		}
		opening, err := asker.Opening(ctx, req.Target, req.Conversation)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Opening: opening}
	}
	if req.Ask == AskChild {
		asker, ok := s.exec.(ChildAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not check child ownership"), 0)
		}
		conversation, err := asker.CheckChild(ctx, req.Target, req.Caller)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Conversation: conversation}
	}
	if req.Ask == AskChildren {
		asker, ok := s.exec.(ChildrenAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not read child sessions"), 0)
		}
		children, err := asker.Children(ctx, req.Target, req.Conversation)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Children: children}
	}
	if req.Ask == AskChecklist {
		asker, ok := s.exec.(ChecklistAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not review checklists"), 0)
		}
		ctx, cancel := context.WithTimeout(ctx, s.timeout)
		defer cancel()
		verdict, err := asker.ChecklistCurrent(ctx, req.Target, req.Conversation, *req.Checklist)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Checklist: &verdict}
	}
	if req.Ask == AskDraft {
		drafter, ok := s.exec.(CardDrafter)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not draft cards"), 0)
		}
		ctx, cancel := context.WithTimeout(ctx, s.timeout)
		defer cancel()
		draft, err := drafter.DraftCard(ctx, req.Target, req.Conversation, req.Text, req.Human, *req.Draft)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Draft: &draft}
	}
	if req.Ask == AskQuestion {
		asker, ok := s.exec.(QuestionAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not classify questions"), 0)
		}
		ctx, cancel := context.WithTimeout(ctx, s.timeout)
		defer cancel()
		verdict, err := asker.Question(ctx, req.Target, req.Conversation, req.Text, req.Human, req.AlreadyAsked)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Question: &verdict}
	}

	if req.Ask == AskSide {
		asker, ok := s.exec.(SideAsker)
		if !ok {
			return Failed(req.ID, errors.New("this executor does not ask a session questions aside"), 0)
		}
		side, err := asker.Side(ctx, req.Target, req.Text, req.History)
		if err != nil {
			return Failed(req.ID, err, 0)
		}
		return Response{ID: req.ID, OK: true, Side: side}
	}

	s.mu.Lock()
	s.sweepLocked()
	if prev, ok := s.results[req.ID]; ok {
		s.mu.Unlock()
		select {
		case <-prev.done:
			log.Printf("aacpanel-exec: repeat of %s, returning the earlier result", req.ID)
			return prev.resp
		case <-ctx.Done():
			return Failed(req.ID, errors.New("the executor is shutting down"), 0)
		}
	}
	cur := &result{done: make(chan struct{}), at: time.Now()}
	s.results[req.ID] = cur
	s.mu.Unlock()

	started := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, Timeout(req.Kind, s.timeout))
	var detail, session string
	var ownership *OwnerTransfer
	var guard *AccountHome
	var pluginRes *PluginActionResult
	var err error
	if req.Project != nil {
		guard, err = s.startHome(req.Project)
	} else if req.Account != nil && req.Kind == SessionResume {
		// A codex thread resumes in the daemon of its account's home, which
		// is guarded first as a start guards it.
		guard, err = s.startHome(&Project{Account: req.Account})
	}
	if err == nil {
		detail, session, ownership, pluginRes, err = s.run(runCtx, req)
	}
	cancel()
	took := time.Since(started)

	if err != nil {
		cur.resp = Failed(req.ID, err, took)
		log.Printf("aacpanel-exec: %s %s (%s): %v", req.Kind, req.Target, took.Round(time.Millisecond), err)
	} else {
		cur.resp = Done(req.ID, detail, took)
		if AccountKind(req.Kind) && req.Kind != AccountLogin && !TokenKind(req.Kind) {
			var home AccountHome
			if err := json.Unmarshal([]byte(detail), &home); err != nil {
				cur.resp = Failed(req.ID, fmt.Errorf("the home of the account was not parsed: %w", err), took)
			} else {
				cur.resp.Account = &home
				cur.resp.Detail = "the home of the account is " + home.Dir
			}
		}
		if req.Kind == TermPeek {
			var peek TermPeekResult
			if err := json.Unmarshal([]byte(detail), &peek); err != nil {
				cur.resp = Failed(req.ID, fmt.Errorf("the terminal capture was not parsed: %w", err), took)
			} else {
				cur.resp.TermPeek = &peek
				cur.resp.Detail = "terminal captured"
			}
		}
		log.Printf("aacpanel-exec: %s %s done in %s", req.Kind, req.Target, took.Round(time.Millisecond))
	}
	if session != "" {
		cur.resp.Session = session
	}
	cur.resp.Ownership = ownership
	cur.resp.PluginAction = pluginRes
	if guard != nil {
		// The guard ran before the start, whatever came of the start.
		cur.resp.Account = guard
	}
	close(cur.done)
	return cur.resp
}

// startHome is the home of the account a project starts on, guarded.
func (s *Server) startHome(p *Project) (*AccountHome, error) {
	homes, ok := s.exec.(Homes)
	if !ok {
		if p.Account != nil {
			return nil, errors.New("this executor starts no session on an account")
		}
		return nil, nil
	}
	return homes.StartHome(p)
}

// run hands the request to the executor by what it is.
func (s *Server) run(ctx context.Context, req Request) (detail, session string, ownership *OwnerTransfer, pluginRes *PluginActionResult, err error) {
	if runner, ok := s.exec.(PluginRunner); ok && req.Kind == PluginAction {
		detail, pluginRes, err = runner.RunPluginAction(ctx, req)
	} else if converter, ok := s.exec.(Converter); ok && req.Kind == SessionConvert {
		detail, session, ownership, err = converter.Convert(ctx, req)
	} else if mover, ok := s.exec.(Mover); ok && req.Kind == SessionMove {
		detail, session, ownership, err = mover.Move(ctx, req)
	} else if restarter, ok := s.exec.(Restarter); ok && (req.Kind == SessionRestart || req.Kind == SessionReset ||
		(req.Kind == SessionCommand && req.Command != nil && req.Command.Name == "clear")) {
		detail, ownership, err = restarter.Restart(ctx, req)
		if req.Kind == SessionReset && ownership != nil && ownership.Name != "" && ownership.Name != req.Target {
			session = ownership.Name
		}
	} else if ro, ok := s.exec.(RecoveryOpener); ok && req.Kind == SessionOpen && req.Conversation != "" {
		detail, session, ownership, err = ro.RecoverOpen(ctx, req)
	} else if opener, ok := s.exec.(Opener); ok && (req.Kind == SessionOpen || req.Kind == SessionResume && (req.Agent == ResumeCodex || req.Agent == ResumeAgy)) {
		detail, session, err = opener.Open(ctx, req)
	} else {
		detail, err = s.exec.Execute(ctx, req)
	}
	return detail, session, ownership, pluginRes, err
}

// readIdle is how long the executor waits for the next bytes of a request.
var readIdle = 5 * time.Second

// idleReader reads a request with a deadline that moves on with every read:
// readIdle is a pause between bytes, not a ceiling on the whole request. A
// batch of photos with their copies is some sixty megabytes of JSON, and on a
// loaded host taking it in outlasts any fixed window a short request needs: a
// window counted from the connection cuts the batch halfway, and the service
// is left with a broken pipe for a request the executor was still reading. A
// client that went quiet is let go all the same, readIdle after its last bytes.
type idleReader struct{ conn net.Conn }

func (r idleReader) Read(p []byte) (int, error) {
	r.conn.SetReadDeadline(time.Now().Add(readIdle))
	return r.conn.Read(p)
}

func (s *Server) reply(conn net.Conn, resp Response) {
	conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := json.NewEncoder(conn).Encode(resp); err != nil {
		log.Printf("aacpanel-exec: the reply was not sent: %v", err)
	}
}

func (s *Server) sweepLocked() {
	for id, r := range s.results {
		select {
		case <-r.done:
			if time.Since(r.at) > resultTTL {
				delete(s.results, id)
			}
		default:
		}
	}
}
