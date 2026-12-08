// Package codextest is a codex app-server daemon for tests: WebSocket on the
// unix socket of a codex home, the JSON-RPC of the daemon without the
// "jsonrpc" field, and threads a test sets up and drives. It answers the way
// codex 0.162 answered the probes; what it does not know it refuses.
package codextest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Thread is a thread of the daemon as a test sets it up.
type Thread struct {
	ID      string
	CWD     string
	Path    string
	Model   string
	Effort  string
	Parent  string
	Created int64
	// Status is idle, active, systemError or notLoaded.
	Status string
	Flags  []string
	// Approval, Reviewer and Profile are the permissions of the thread: when
	// codex asks, who answers, and its permission profile — empty for a
	// thread started with a sandbox rather than a profile, whose Sandbox, a
	// type of the sandbox policy, says it then. Plan says the thread is in
	// plan mode. Add fills in what a thread started from a default
	// config.toml has.
	Approval string
	Reviewer string
	Profile  string
	Sandbox  string
	Plan     bool
	// Name is the name of the thread, empty for none.
	Name string
	// Updated is the time of the thread's last change, in seconds.
	Updated int64
	// Goal is the goal of the thread as thread/goal/get gives it, nil for
	// none.
	Goal map[string]any
	// Processes are the background terminals of the thread, as
	// thread/backgroundTerminals/list gives them.
	Processes []map[string]any
}

// Model is a model of the catalogue the daemon lists.
type Model struct {
	ID      string
	Model   string
	Name    string
	Efforts []string
	Default string
	Hidden  bool
}

// modelPage is how many models one answer of model/list holds: fewer than a
// catalogue, so a client that reads one page sees only part of it.
const modelPage = 2

// Call is a request a client made, as it came.
type Call struct {
	Method string
	Params json.RawMessage
}

// Answer is a reply of a client to a request of the server.
type Answer struct {
	ID     int
	Result json.RawMessage
}

type turn struct {
	id     string
	status string
	// inner is the turn a review runs under its root turn: the daemon
	// interrupts only it.
	inner string
	// compact says the turn summarises the conversation: like a review, it
	// takes no message steered into it.
	compact bool
}

type thread struct {
	Thread
	turns []turn
	items map[string][]map[string]any
	subs  map[*client]bool
	// conns are the MCP servers as the thread's own connections have them
	// since the daemon last loaded it; nil for those every thread has.
	conns []map[string]any
	// archived says the thread is in codex's archive.
	archived bool
	// loads is how many times the daemon loaded the thread from the disk.
	loads int
}

type approval struct {
	id     int
	thread string
	method string
	params map[string]any
}

type client struct {
	ws *websocket.Conn
	// quiet are the notifications the client turned off at initialize.
	quiet map[string]bool
}

// Server is the fake daemon.
type Server struct {
	// Home is the codex home the daemon serves.
	Home string

	ln  *net.UnixListener
	srv *http.Server

	mu        sync.Mutex
	threads   map[string]*thread
	order     []string
	clients   map[*client]bool
	calls     []Call
	answers   []Answer
	approvals []*approval
	models    []Model
	nextID    int
	turnN     int
	startN    int
	// refuse are the methods the daemon does not know, as an older or a
	// newer release would not.
	refuse map[string]bool
	// refuseTimes refuses the next N calls to a method before accepting.
	refuseTimes map[string]int
	// limits is what account/rateLimits/read answers.
	limits map[string]any
	// agent is the user agent initialize answers with, which names the
	// release the daemon runs; empty for the fake's own.
	agent string
	// lag leaves a thread as it was after the start of a turn: the daemon
	// answers it before the thread turns active.
	lag bool
	// ending are the threads whose turn ends as the next turn/steer to them
	// arrives, before the daemon reads it.
	ending map[string]bool
	// mcp are the MCP servers as the threads' own connections have them,
	// changed those a discovery finds changed or added since, fromStart the
	// names the threads got from their start rather than from config.toml,
	// off the servers of plugins switched off by plugin, and mcpStarts how
	// many server processes the discoveries started. skills are what
	// skills/list answers.
	mcp       []map[string]any
	changed   []map[string]any
	fromStart map[string]bool
	off       map[string][]string
	mcpStarts int
	skills    []map[string]any
	// hooks is the discovery result for hooks/list, set by a test without
	// repeating the installer's calculation of trust.
	hooks []map[string]any
	// onLoad are the MCP servers as a thread the daemon loads now starts them,
	// nil for those every thread has.
	onLoad []map[string]any
	// stalls are the requests answered late, by method and thread, each once.
	stalls map[string]time.Duration
	// dropReply executes the next N requests of a method and withholds their
	// RPC replies so callers time out after the side effect has landed.
	dropReply map[string]int
	// sandboxMode and sandboxTable are what config.toml says of the sandbox:
	// see Sandbox.
	sandboxMode  string
	sandboxTable map[string]any
	// Shell commands use a supplied result without executing on the host.
	shellOutput string
	shellCode   int
}

// New starts a daemon in a home of its own. The home is short on purpose: a
// unix socket takes a path of 108 bytes at most, and a test's own temporary
// directory is longer than that once the socket's place is added.
func New(t testing.TB) *Server {
	t.Helper()
	home, err := os.MkdirTemp("", "cx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	s := &Server{Home: home, threads: map[string]*thread{}, clients: map[*client]bool{}, refuse: map[string]bool{},
		refuseTimes: map[string]int{}, ending: map[string]bool{}, stalls: map[string]time.Duration{},
		dropReply: map[string]int{}}
	s.Start(t)
	t.Cleanup(s.Close)
	return s
}

// Socket is where the daemon listens.
func (s *Server) Socket() string {
	return filepath.Join(s.Home, "app-server-control", "app-server-control.sock")
}

// Start listens on the socket: once at New, and again after Close or Crash
// for a daemon that comes back.
func (s *Server) Start(t testing.TB) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(s.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(s.Socket())
	// The daemon exposes its control socket through a symlink too. Keeping
	// the bound path short leaves room for a test home inside a worktree.
	socket := filepath.Join(s.Home, "control.sock")
	_ = os.Remove(socket)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../control.sock", s.Socket()); err != nil {
		_ = ln.Close()
		t.Fatal(err)
	}
	s.mu.Lock()
	s.ln = ln
	s.srv = &http.Server{Handler: http.HandlerFunc(s.accept), ReadHeaderTimeout: 5 * time.Second}
	srv := s.srv
	s.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
}

// Close stops the daemon: the socket goes and every client is dropped.
func (s *Server) Close() { s.stop(true) }

// Crash stops the daemon as a host going down stops it: every client is
// dropped and nothing listens any more, but the socket and the symlink to it
// stay where they were, as they stay on a disk the host's restart does not
// clear. Start brings the daemon back in their place.
func (s *Server) Crash() { s.stop(false) }

// stop drops every client and the listener, and with unlink the socket and
// its symlink too.
func (s *Server) stop(unlink bool) {
	s.mu.Lock()
	srv := s.srv
	ln := s.ln
	s.srv = nil
	s.ln = nil
	clients := s.clients
	s.clients = map[*client]bool{}
	for _, t := range s.threads {
		t.subs = map[*client]bool{}
	}
	s.mu.Unlock()
	// Serve may not have registered the listener yet. Close it here so a
	// late Serve cannot unlink the next daemon's socket after Start.
	if ln != nil {
		ln.SetUnlinkOnClose(unlink)
		_ = ln.Close()
	}
	if srv != nil {
		_ = srv.Close()
	}
	for c := range clients {
		_ = c.ws.CloseNow()
	}
	if unlink {
		_ = os.Remove(s.Socket())
	}
}

// Catalogue sets the models the daemon lists.
func (s *Server) Catalogue(models ...Model) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models = models
}

// Hooks sets the entries hooks/list returns, in the shape of the protocol.
func (s *Server) Hooks(entries ...map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hooks = entries
}

// Lag makes the daemon answer the start of a turn — turn/start, a compaction
// — before the thread turns active, as the real one does: the turn is in
// progress, and the status says nothing yet until the test sets it.
func (s *Server) Lag() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lag = true
}

// EndAtSteer has the turn a thread runs end as the next turn/steer to it
// arrives: a message sent as the turn finishes finds no turn to go into.
func (s *Server) EndAtSteer(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ending[id] = true
}

// Mcp sets the MCP servers of the threads as their own connections have them,
// in the shape of the protocol. A list of one server by name answers with
// the thread's own, and a list of every server with all of them, McpChanged
// taking the place of those it names. A server with a pluginId comes from
// that plugin, installed and enabled; config.toml names the others.
//
// A server codex gives no status is one the thread does not have: a list of
// one server by name answers it with nothing, as codex answers a server
// added after the thread started.
func (s *Server) Mcp(servers ...map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcp = servers
}

// McpChanged sets the servers whose configuration changed or that were added
// after the threads started, as a discovery finds them: with no status and
// with the tools of the server started anew. A list of one server by name
// does not see them.
func (s *Server) McpChanged(servers ...map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changed = servers
}

// Sandbox sets what config.toml of the home says of the sandbox, as config/read
// answers it: mode is sandbox_mode, empty for none, and table the keys of a
// sandbox_workspace_write table, nil for none. codex answers a table with every
// key, those it leaves out at their defaults, and so does the fake.
func (s *Server) Sandbox(mode string, table map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sandboxMode, s.sandboxTable = mode, table
}

// McpOnLoad sets the MCP servers as a thread the daemon loads from now on
// starts them: a program updated since the threads started offers what it
// offers now. A thread already loaded keeps its own connections, as codex
// keeps them until it unloads the thread.
func (s *Server) McpOnLoad(servers ...map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onLoad = servers
}

// DropReplyOnce executes the next request of method (recording its state
// change, such as a started turn) and withholds its reply so the client times
// out after the call landed.
func (s *Server) DropReplyOnce(method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropReply[method]++
}

func (s *Server) takeDropReply(method string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dropReply[method] <= 0 {
		return false
	}
	s.dropReply[method]--
	return true
}

// Turns returns how many turns the daemon has recorded on thread id.
func (s *Server) Turns(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.threads[id]; t != nil {
		return len(t.turns)
	}
	return 0
}

// StallOnce has the daemon answer the next request of the method about the
// thread after d, and answer what else comes meanwhile: the daemon serves the
// requests of a connection side by side, and one that takes long does not
// hold the next. The request is served when its answer goes.
func (s *Server) StallOnce(method, threadID string, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stalls[method+" "+threadID] = d
}

func (s *Server) stall(method string, params json.RawMessage) time.Duration {
	var p struct {
		ThreadID string `json:"threadId"`
	}
	_ = json.Unmarshal(params, &p)
	s.mu.Lock()
	defer s.mu.Unlock()
	key := method + " " + p.ThreadID
	d := s.stalls[key]
	delete(s.stalls, key)
	return d
}

// Loads is how many times the daemon loaded a thread from the disk: a resume
// of a thread it does not have loaded loads it.
func (s *Server) Loads(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threads[id].loads
}

// Archived says the thread is in codex's archive.
func (s *Server) Archived(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threads[id].archived
}

// McpFromStart names servers the threads got from their start, as the panel
// gives a thread its own: config/read does not name them.
func (s *Server) McpFromStart(names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fromStart = map[string]bool{}
	for _, n := range names {
		s.fromStart[n] = true
	}
}

// PluginOff installs a plugin switched off in config.toml, with the MCP
// servers it carries: plugin/installed lists it as not enabled, and no thread
// has its servers.
func (s *Server) PluginOff(id string, servers ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.off == nil {
		s.off = map[string][]string{}
	}
	s.off[id] = servers
}

// McpStarts is how many processes of MCP servers codex started to discover
// them: a list of every server of a thread starts each stdio server it
// lists, and a list of one server by name starts none.
func (s *Server) McpStarts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mcpStarts
}

// Skills sets the skills skills/list answers with for any directory.
func (s *Server) Skills(skills ...map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skills = skills
}

// Notify sends a notification to the clients of a thread, as the daemon does.
func (s *Server) Notify(id, method string, params map[string]any) {
	s.mu.Lock()
	subs := clientsOf(s.threads[id])
	s.mu.Unlock()
	params["threadId"] = id
	for _, c := range subs {
		c.send(map[string]any{"method": method, "params": params})
	}
}

// Accept makes the daemon know a method it refused, as a release after it.
func (s *Server) Accept(method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.refuse, method)
}

// Refuse makes the daemon refuse a method as one it does not know.
func (s *Server) Refuse(method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse[method] = true
}

// RefuseTimes makes the daemon refuse the next n calls to method before
// accepting subsequent calls.
func (s *Server) RefuseTimes(method string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuseTimes[method] = n
}

// Limits sets the snapshot of the rate limits account/rateLimits/read
// answers with, in the shape of the protocol.
func (s *Server) Limits(snapshot map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limits = snapshot
}

// Agent sets the user agent initialize answers with, as a daemon that
// updated itself names another release at the next handshake.
func (s *Server) Agent(userAgent string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agent = userAgent
}

// LimitsUpdate sends account/rateLimits/updated with a snapshot that may be
// sparse, as the daemon does after a turn. It goes to every client.
func (s *Server) LimitsUpdate(snapshot map[string]any) {
	s.mu.Lock()
	var all []*client
	for c := range s.clients {
		all = append(all, c)
	}
	s.mu.Unlock()
	for _, c := range all {
		c.send(map[string]any{"method": "account/rateLimits/updated", "params": map[string]any{"rateLimits": snapshot}})
	}
}

// Usage tells the clients of a thread how full its context is, as the daemon
// does after every request of a turn.
func (s *Server) Usage(id string, input, window int64) {
	s.mu.Lock()
	subs := clientsOf(s.threads[id])
	s.mu.Unlock()
	breakdown := map[string]any{"totalTokens": input + 5, "inputTokens": input, "cachedInputTokens": 0,
		"cacheWriteInputTokens": 0, "outputTokens": 5, "reasoningOutputTokens": 0}
	for _, c := range subs {
		c.send(map[string]any{"method": "thread/tokenUsage/updated", "params": map[string]any{
			"threadId": id, "turnId": "turn-x",
			"tokenUsage": map[string]any{"total": breakdown, "last": breakdown, "modelContextWindow": window}}})
	}
}

// Update changes the settings of a thread as another client does, and tells
// the clients of the thread.
func (s *Server) Update(id string, change func(*Thread)) {
	s.mu.Lock()
	t := s.threads[id]
	change(&t.Thread)
	subs, note := clientsOf(t), t.settingsUpdated()
	s.mu.Unlock()
	for _, c := range subs {
		c.send(note)
	}
}

// Settings returns the thread as the daemon holds it now.
func (s *Server) Settings(id string) Thread {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threads[id].Thread
}

// Add puts a thread on the daemon.
func (s *Server) Add(th Thread) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if th.Status == "" {
		th.Status = "idle"
	}
	permissions(&th)
	if _, ok := s.threads[th.ID]; !ok {
		s.order = append(s.order, th.ID)
	}
	s.threads[th.ID] = &thread{Thread: th, items: map[string][]map[string]any{}, subs: map[*client]bool{}}
}

// Set changes the status of a thread and tells its clients. A thread that is
// not active has no turn in progress: the one that ran is completed.
func (s *Server) Set(id, status string, flags ...string) {
	s.mu.Lock()
	t := s.threads[id]
	t.Status, t.Flags = status, flags
	if last := t.last(); last != nil && status != "active" && last.status == "inProgress" {
		last.status = "completed"
	}
	subs, note := clientsOf(t), t.statusChanged()
	s.mu.Unlock()
	for _, c := range subs {
		c.send(note)
	}
}

// Running gives a thread a turn in progress, as one started by another client.
func (s *Server) Running(id, turnID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.threads[id]
	t.turns = append(t.turns, turn{id: turnID, status: "inProgress"})
	t.Status = "active"
}

// Starting gives a thread a turn in progress that has not made it active yet,
// as a turn another client has just started: the daemon answers turn/start
// before the thread turns active.
func (s *Server) Starting(id, turnID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.threads[id]
	t.turns = append(t.turns, turn{id: turnID, status: "inProgress"})
}

// Unload takes a thread off the list of the loaded ones, as the daemon does a
// while after its last client leaves.
func (s *Server) Unload(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.threads[id]
	t.Status, t.Flags, t.subs = "notLoaded", nil, map[*client]bool{}
}

// Drop forgets the clients of a thread without a word to them: a client that
// believes it follows the thread gets nothing of it any more.
func (s *Server) Drop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threads[id].subs = map[*client]bool{}
}

// Item adds an item to a turn of a thread.
func (s *Server) Item(threadID, turnID string, item map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.threads[threadID]
	t.items[turnID] = append(t.items[turnID], item)
}

// ShellResult sets what a command the person runs prints and exits with.
func (s *Server) ShellResult(output string, code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shellOutput, s.shellCode = output, code
}

// shellCommand acknowledges the request before its item lifecycle, as the
// daemon does. An auxiliary shell leaves an active model turn running.
func (s *Server) shellCommand(c *client, t *thread, raw json.RawMessage) (any, []map[string]any, string) {
	var p struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(raw, &p)
	t.subs[c] = true
	standalone := t.last() == nil || t.last().status != "inProgress"
	if standalone {
		s.turnN++
		t.turns = append(t.turns, turn{id: fmt.Sprintf("shell-turn-%d", s.turnN), status: "inProgress"})
	}
	turn := t.last()
	s.nextID++
	started := map[string]any{"id": fmt.Sprintf("shell-%d", s.nextID), "type": "commandExecution",
		"command": p.Command, "cwd": t.CWD, "commandActions": []any{}, "source": "userShell",
		"status": "inProgress", "aggregatedOutput": nil, "exitCode": nil, "durationMs": nil, "processId": nil}
	note := func(method string, fields map[string]any) map[string]any {
		fields["threadId"], fields["turnId"] = t.ID, turn.id
		return map[string]any{"method": method, "params": fields, "to": clientsOf(t)}
	}
	after := []map[string]any{note("item/started", map[string]any{"item": started, "startedAtMs": 1000})}
	if s.shellOutput != "" {
		after = append(after, note("item/commandExecution/outputDelta", map[string]any{"itemId": started["id"], "delta": s.shellOutput}))
	}
	ended := maps.Clone(started)
	ended["status"], ended["aggregatedOutput"], ended["exitCode"], ended["durationMs"] = "completed", s.shellOutput, s.shellCode, 10
	if s.shellCode != 0 {
		ended["status"] = "failed"
	}
	t.items[turn.id] = append(t.items[turn.id], ended)
	after = append(after, note("item/completed", map[string]any{"item": ended, "startedAtMs": 1000, "completedAtMs": 1010}))
	if standalone {
		turn.status = "completed"
		after = append(after, note("turn/completed", map[string]any{"turn": map[string]any{
			"id": turn.id, "status": turn.status, "items": []any{}, "error": nil}}))
	}
	return map[string]any{}, after, ""
}

// Complete ends the current turn and sends the terminal notification,
// whose items may be unloaded: clients read them with thread/items/list.
func (s *Server) Complete(id, status, failure string) string {
	s.mu.Lock()
	t := s.threads[id]
	last := t.last()
	last.status = status
	t.Status, t.Flags = "idle", nil
	turnID := last.id
	note, subs := t.statusChanged(), clientsOf(t)
	s.mu.Unlock()
	var turnError any
	if failure != "" {
		turnError = map[string]any{"message": failure}
	}
	s.Notify(id, "turn/completed", map[string]any{"turn": map[string]any{
		"id": turnID, "status": status, "error": turnError, "items": []any{}}})
	for _, c := range subs {
		c.send(note)
	}
	return turnID
}

// Ask makes a request that waits for a person in a thread and sends it to
// every client of the thread: an approval, a grant, a question or what an MCP
// server asks. It returns the id of the request.
func (s *Server) Ask(threadID, method string, params map[string]any) int {
	s.mu.Lock()
	t := s.threads[threadID]
	s.nextID++
	a := &approval{id: s.nextID, thread: threadID, method: method, params: params}
	a.params["threadId"] = threadID
	s.approvals = append(s.approvals, a)
	t.Status = "active"
	if flag := flagOf(method); !slices.Contains(t.Flags, flag) {
		t.Flags = append(t.Flags, flag)
	}
	subs := clientsOf(t)
	s.mu.Unlock()
	for _, c := range subs {
		c.send(map[string]any{"id": a.id, "method": a.method, "params": a.params})
	}
	return a.id
}

// Resolve answers a request as another client did: it is gone, and the
// clients of the thread are told so.
func (s *Server) Resolve(id int) {
	s.mu.Lock()
	subs, thread := s.resolve(id)
	s.mu.Unlock()
	for _, c := range subs {
		c.send(map[string]any{"method": "serverRequest/resolved",
			"params": map[string]any{"threadId": thread, "requestId": id}})
	}
}

func (s *Server) resolve(id int) ([]*client, string) {
	i := slices.IndexFunc(s.approvals, func(a *approval) bool { return a.id == id })
	if i < 0 {
		return nil, ""
	}
	a := s.approvals[i]
	s.approvals = slices.Delete(s.approvals, i, i+1)
	t := s.threads[a.thread]
	flag := flagOf(a.method)
	if !slices.ContainsFunc(s.approvals, func(o *approval) bool { return o.thread == a.thread && flagOf(o.method) == flag }) {
		t.Flags = slices.DeleteFunc(t.Flags, func(f string) bool { return f == flag })
	}
	return clientsOf(t), a.thread
}

// flagOf is the flag a thread shows while a request of the method waits: a
// question of plan mode waits on the person's input, anything else on an
// approval.
func flagOf(method string) string {
	if method == "item/tool/requestUserInput" {
		return "waitingOnUserInput"
	}
	return "waitingOnApproval"
}

// Calls returns the params of the requests clients made with the method.
func (s *Server) Calls(method string) []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []json.RawMessage
	for _, c := range s.calls {
		if c.Method == method {
			out = append(out, c.Params)
		}
	}
	return out
}

// Answers returns the replies clients sent to requests of the server.
func (s *Server) Answers() []Answer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.answers)
}

// Subscribed says whether a client is subscribed to a thread.
func (s *Server) Subscribed(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.threads[id].subs) > 0
}

func clientsOf(t *thread) []*client {
	var out []*client
	for c := range t.subs {
		out = append(out, c)
	}
	return out
}

// send writes a message to the client, unless it is a notification the
// client turned off.
func (c *client) send(msg map[string]any) {
	if _, request := msg["id"]; !request && c.quiet[fmt.Sprint(msg["method"])] {
		return
	}
	body, _ := json.Marshal(msg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.ws.Write(ctx, websocket.MessageText, body)
}

func (s *Server) accept(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(-1)
	c := &client{ws: ws, quiet: map[string]bool{}}
	s.mu.Lock()
	if s.srv == nil {
		s.mu.Unlock()
		_ = ws.CloseNow()
		return
	}
	s.clients[c] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, c)
		for _, t := range s.threads {
			delete(t.subs, c)
		}
		s.mu.Unlock()
		_ = ws.CloseNow()
	}()
	for {
		_, data, err := ws.Read(context.Background())
		if err != nil {
			return
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if msg.Method == "" {
			s.answered(msg.ID, msg.Result)
			continue
		}
		s.mu.Lock()
		s.calls = append(s.calls, Call{Method: msg.Method, Params: msg.Params})
		s.mu.Unlock()
		if len(msg.ID) == 0 {
			continue
		}
		if msg.Method == "initialize" {
			var p struct {
				Capabilities struct {
					Quiet []string `json:"optOutNotificationMethods"`
				} `json:"capabilities"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			for _, m := range p.Capabilities.Quiet {
				c.quiet[m] = true
			}
		}
		answer := func() {
			result, after, fail := s.serve(c, msg.Method, msg.Params)
			if fail == "" && s.takeDropReply(msg.Method) {
				return
			}
			reply := map[string]any{"id": msg.ID}
			if fail != "" {
				reply["error"] = map[string]any{"code": -32600, "message": fail}
			} else {
				reply["result"] = result
			}
			c.send(reply)
			for _, m := range after {
				if to, ok := m["to"].([]*client); ok {
					delete(m, "to")
					for _, other := range to {
						other.send(m)
					}
					continue
				}
				c.send(m)
			}
		}
		if d := s.stall(msg.Method, msg.Params); d > 0 {
			go func() {
				time.Sleep(d)
				answer()
			}()
			continue
		}
		answer()
	}
}

func (s *Server) answered(rawID, result json.RawMessage) {
	var id int
	if json.Unmarshal(rawID, &id) != nil {
		return
	}
	s.mu.Lock()
	s.answers = append(s.answers, Answer{ID: id, Result: result})
	subs, thread := s.resolve(id)
	s.mu.Unlock()
	for _, c := range subs {
		c.send(map[string]any{"method": "serverRequest/resolved",
			"params": map[string]any{"threadId": thread, "requestId": id}})
	}
}

// serve answers one request of a client: the result, the messages that go to
// the client after it, or the refusal.
func (s *Server) serve(c *client, method string, raw json.RawMessage) (any, []map[string]any, string) {
	var p struct {
		ThreadID       string `json:"threadId"`
		TurnID         string `json:"turnId"`
		ExpectedTurnID string `json:"expectedTurnId"`
		SortDirection  string `json:"sortDirection"`
		Cursor         string `json:"cursor"`
		IncludeHidden  bool   `json:"includeHidden"`
	}
	_ = json.Unmarshal(raw, &p)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refuse[method] {
		return nil, nil, "Invalid request: unknown variant `" + method + "`, expected one of `initialize`, `thread/start`"
	}
	if n := s.refuseTimes[method]; n > 0 {
		s.refuseTimes[method] = n - 1
		return nil, nil, "Invalid request: transient refusal of `" + method + "`"
	}
	if method == "account/rateLimits/read" {
		if s.limits == nil {
			return nil, nil, "codex account authentication required to read rate limits"
		}
		return map[string]any{"rateLimits": s.limits, "rateLimitsByLimitId": nil, "ordinaryUsageAllowed": true}, nil, ""
	}
	if method == "initialize" {
		agent := s.agent
		if agent == "" {
			agent = "fake/0.162.0"
		}
		return map[string]any{"userAgent": agent, "codexHome": s.Home,
			"platformFamily": "unix", "platformOs": "linux"}, nil, ""
	}
	if method == "thread/loaded/list" {
		data := []string{}
		for _, id := range s.order {
			if s.threads[id].Status != "notLoaded" {
				data = append(data, id)
			}
		}
		return map[string]any{"data": data, "nextCursor": nil}, nil, ""
	}
	if method == "hooks/list" {
		return map[string]any{"data": append([]map[string]any{}, s.hooks...)}, nil, ""
	}
	if method == "model/list" {
		return s.modelList(p.Cursor, p.IncludeHidden), nil, ""
	}
	if method == "thread/start" {
		return s.start(c, raw), nil, ""
	}
	if method == "skills/list" {
		var q struct {
			CWDs []string `json:"cwds"`
		}
		_ = json.Unmarshal(raw, &q)
		data := []any{}
		for _, cwd := range q.CWDs {
			skills := []any{}
			for _, sk := range s.skills {
				skills = append(skills, sk)
			}
			data = append(data, map[string]any{"cwd": cwd, "skills": skills, "errors": []any{}})
		}
		return map[string]any{"data": data}, nil, ""
	}
	switch method {
	case "config/read":
		return s.configRead(), nil, ""
	case "plugin/installed":
		return s.pluginsInstalled(), nil, ""
	case "plugin/read":
		return s.pluginRead(raw)
	}
	t := s.threads[p.ThreadID]
	if t == nil {
		return nil, nil, "thread not found: " + p.ThreadID
	}
	switch method {
	case "thread/read":
		return map[string]any{"thread": t.json()}, nil, ""
	case "thread/shellCommand":
		return s.shellCommand(c, t, raw)
	case "thread/resume":
		if t.Status == "notLoaded" {
			// A load starts the servers of the thread anew, and the sandbox
			// the thread started with is not on the disk: it runs as the
			// config.toml of the home says, as codex 0.162 did.
			t.Status = "idle"
			t.loads++
			if s.onLoad != nil {
				t.conns = slices.Clone(s.onLoad)
			}
			t.Profile, t.Sandbox = "", "workspaceWrite"
		}
		t.Thread.launch(raw)
		t.subs[c] = true
		var after []map[string]any
		for _, a := range s.approvals {
			if a.thread == t.ID {
				after = append(after, map[string]any{"id": a.id, "method": a.method, "params": a.params})
			}
		}
		answer := t.settingsAnswer()
		answer["thread"] = t.json()
		answer["collaborationMode"] = t.collaboration()
		return answer, after, ""
	case "thread/unsubscribe":
		delete(t.subs, c)
		return map[string]any{"status": "unsubscribed"}, nil, ""
	case "thread/archive":
		// An archive unloads the thread at once, whoever follows it: the
		// turn that runs is interrupted, and its servers end with it.
		if last := t.last(); last != nil && last.status == "inProgress" {
			last.status = "interrupted"
		}
		subs := clientsOf(t)
		t.Status, t.Flags, t.archived, t.subs = "notLoaded", nil, true, map[*client]bool{}
		note := t.statusChanged()
		note["to"] = subs
		return map[string]any{}, []map[string]any{note}, ""
	case "thread/unarchive":
		if !t.archived {
			return nil, nil, "thread " + t.ID + " already has an active writer"
		}
		t.archived = false
		return map[string]any{"thread": t.json()}, nil, ""
	case "thread/name/set":
		var q struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(raw, &q)
		t.Name = q.Name
		note := map[string]any{"method": "thread/name/updated", "params": map[string]any{"threadId": t.ID,
			"threadName": q.Name}, "to": clientsOf(t)}
		return map[string]any{}, []map[string]any{note}, ""
	case "thread/goal/get":
		if t.Goal == nil {
			return map[string]any{"goal": nil}, nil, ""
		}
		return map[string]any{"goal": t.Goal}, nil, ""
	case "thread/goal/set":
		var q struct {
			Objective *string `json:"objective"`
			Status    *string `json:"status"`
			Budget    *int64  `json:"tokenBudget"`
		}
		_ = json.Unmarshal(raw, &q)
		if t.Goal == nil {
			if q.Objective == nil {
				return nil, nil, "thread has no goal to update"
			}
			t.Goal = map[string]any{"threadId": t.ID, "objective": "", "status": "active", "tokenBudget": nil,
				"tokensUsed": 0, "timeUsedSeconds": 0, "createdAt": 1791554348, "updatedAt": 1791554348}
		}
		if q.Objective != nil {
			t.Goal["objective"] = *q.Objective
		}
		if q.Status != nil {
			t.Goal["status"] = *q.Status
		}
		if q.Budget != nil {
			t.Goal["tokenBudget"] = *q.Budget
		}
		t.Goal["updatedAt"] = time.Now().Unix()
		note := map[string]any{"method": "thread/goal/updated", "params": map[string]any{"threadId": t.ID,
			"turnId": nil, "goal": t.Goal}, "to": clientsOf(t)}
		return map[string]any{"goal": t.Goal}, []map[string]any{note}, ""
	case "thread/goal/clear":
		had := t.Goal != nil
		t.Goal = nil
		note := map[string]any{"method": "thread/goal/cleared", "params": map[string]any{"threadId": t.ID},
			"to": clientsOf(t)}
		return map[string]any{"cleared": had}, []map[string]any{note}, ""
	case "thread/compact/start":
		// A compaction is a turn of its own, even on a thread with nothing
		// to compact.
		s.turnN++
		t.turns = append(t.turns, turn{id: fmt.Sprintf("turn-%d", s.turnN), status: "inProgress", compact: true})
		if s.lag {
			return map[string]any{}, nil, ""
		}
		t.Status = "active"
		note := t.statusChanged()
		note["to"] = clientsOf(t)
		return map[string]any{}, []map[string]any{note}, ""
	case "review/start":
		// A review answers with its root turn and runs an inner one under
		// another id, the one turn/interrupt takes.
		t.subs[c] = true
		s.turnN++
		id := fmt.Sprintf("turn-%d", s.turnN)
		t.turns = append(t.turns, turn{id: id, status: "inProgress", inner: id + "-review"})
		t.Status = "active"
		note := t.statusChanged()
		note["to"] = clientsOf(t)
		return map[string]any{"turn": map[string]any{"id": id, "items": []any{}, "status": "inProgress"},
			"reviewThreadId": t.ID}, []map[string]any{note}, ""
	case "thread/backgroundTerminals/list":
		data := []any{}
		for _, p := range t.Processes {
			data = append(data, p)
		}
		return map[string]any{"data": data, "nextCursor": nil}, nil, ""
	case "thread/backgroundTerminals/terminate":
		var q struct {
			ID string `json:"processId"`
		}
		_ = json.Unmarshal(raw, &q)
		n := len(t.Processes)
		t.Processes = slices.DeleteFunc(t.Processes, func(p map[string]any) bool { return p["processId"] == q.ID })
		return map[string]any{"terminated": len(t.Processes) < n}, nil, ""
	case "thread/backgroundTerminals/clean":
		t.Processes = nil
		return map[string]any{}, nil, ""
	case "mcpServerStatus/list":
		return s.mcpList(t, raw), nil, ""
	case "turn/start":
		var q struct {
			Model  string `json:"model"`
			Effort string `json:"effort"`
		}
		_ = json.Unmarshal(raw, &q)
		if q.Model != "" {
			t.Model = q.Model
		}
		if q.Effort != "" {
			t.Effort = q.Effort
		}
		t.subs[c] = true
		s.turnN++
		id := fmt.Sprintf("turn-%d", s.turnN)
		t.turns = append(t.turns, turn{id: id, status: "inProgress"})
		answer := map[string]any{"turn": map[string]any{"id": id, "items": []any{}, "itemsView": "notLoaded",
			"status": "inProgress"}}
		if s.lag {
			return answer, nil, ""
		}
		t.Status = "active"
		note := t.statusChanged()
		note["to"] = clientsOf(t)
		return answer, []map[string]any{note}, ""
	case "thread/settings/update":
		t.apply(raw)
		note := t.settingsUpdated()
		note["to"] = clientsOf(t)
		return map[string]any{}, []map[string]any{note}, ""
	case "turn/steer":
		// A message steered into a turn goes into the turn the thread runs
		// — the inner one of a review — and into no turn that summarises or
		// reviews, with codex's own words for each refusal.
		last := t.last()
		var after []map[string]any
		if s.ending[t.ID] && last != nil && last.status == "inProgress" {
			delete(s.ending, t.ID)
			last.status = "completed"
			t.Status, t.Flags = "idle", nil
			note := t.statusChanged()
			note["to"] = clientsOf(t)
			after = append(after, note)
		}
		if last == nil || last.status != "inProgress" {
			return nil, after, "no active turn to steer"
		}
		active := last.id
		if last.inner != "" {
			active = last.inner
		}
		switch {
		case p.ExpectedTurnID != active:
			return nil, after, "expected active turn id `" + p.ExpectedTurnID + "` but found `" + active + "`"
		case last.inner != "":
			return nil, after, "cannot steer a review turn"
		case last.compact:
			return nil, after, "cannot steer a compact turn"
		}
		return map[string]any{"turnId": active}, after, ""
	case "turn/interrupt":
		last := t.last()
		if last != nil && last.inner != "" && last.inner != p.TurnID {
			return nil, nil, "expected active turn id " + p.TurnID + " but found " + last.inner
		}
		if last == nil || (last.id != p.TurnID && last.inner != p.TurnID) {
			return nil, nil, "no such turn"
		}
		last.status = "interrupted"
		t.Status, t.Flags = "idle", nil
		note := map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": t.ID,
			"turn": map[string]any{"id": last.id, "status": "interrupted", "items": []any{}, "error": nil}},
			"to": clientsOf(t)}
		return map[string]any{}, []map[string]any{note}, ""
	case "thread/turns/list":
		// A thread nobody has written to is not on the disk yet, and the
		// daemon refuses to list its turns rather than list none.
		if t.last() == nil {
			return nil, nil, "thread " + t.ID + " is not materialized yet; thread/turns/list is unavailable " +
				"before first user message"
		}
		data := []any{}
		if last := t.last(); last != nil {
			data = append(data, map[string]any{"id": last.id, "items": []any{}, "itemsView": "notLoaded",
				"status": last.status})
		}
		return map[string]any{"data": data, "nextCursor": nil}, nil, ""
	case "thread/items/list":
		data := []any{}
		items := slices.Clone(t.items[p.TurnID])
		if p.SortDirection == "desc" {
			slices.Reverse(items)
		}
		for _, item := range items {
			data = append(data, map[string]any{"turnId": p.TurnID, "item": item,
				"startedAtMs": nil, "completedAtMs": nil})
		}
		return map[string]any{"data": data, "nextCursor": nil, "backwardsCursor": nil}, nil, ""
	}
	return nil, nil, "method not found: " + method
}

// mcpList answers mcpServerStatus/list of a thread the way codex 0.162 did. A
// list for one server by name answers from the thread's own connection and
// starts nothing; a list of every server discovers each anew, starting every
// stdio server it lists that is not disabled.
func (s *Server) mcpList(t *thread, raw json.RawMessage) map[string]any {
	var p struct {
		Name *string `json:"serverName"`
	}
	_ = json.Unmarshal(raw, &p)
	data := []any{}
	if p.Name != nil {
		conns := t.conns
		if conns == nil {
			conns = s.mcp
		}
		for _, m := range conns {
			if m["name"] == *p.Name && m["runtimeStatus"] != nil {
				data = append(data, m)
			}
		}
		return map[string]any{"data": data, "nextCursor": nil}
	}
	listed := slices.Clone(s.mcp)
	for _, m := range s.changed {
		if i := slices.IndexFunc(listed, func(o map[string]any) bool { return o["name"] == m["name"] }); i >= 0 {
			listed[i] = m
		} else {
			listed = append(listed, m)
		}
	}
	for _, m := range listed {
		if m["httpOrigin"] == nil && m["runtimeStatus"] != "disabled" {
			s.mcpStarts++
		}
		data = append(data, m)
	}
	return map[string]any{"data": data, "nextCursor": nil}
}

// configRead is config/read with the servers config.toml names — those of the
// threads and the changed ones that come from no plugin and not from the
// start of a thread — and its sandbox, null where it says none, as codex
// answers. The rest of a config the panel does not read.
func (s *Server) configRead() map[string]any {
	servers := map[string]any{}
	for _, m := range append(slices.Clone(s.mcp), s.changed...) {
		name, _ := m["name"].(string)
		if m["pluginId"] == nil && !s.fromStart[name] {
			servers[name] = map[string]any{"command": "mcp-" + name, "enabled": m["runtimeStatus"] != "disabled"}
		}
	}
	config := map[string]any{"model": "gpt-home", "mcp_servers": servers, "sandbox_mode": nil,
		"sandbox_workspace_write": nil}
	if s.sandboxMode != "" {
		config["sandbox_mode"] = s.sandboxMode
	}
	if s.sandboxTable != nil {
		table := map[string]any{"writable_roots": []any{}, "network_access": false, "exclude_tmpdir_env_var": false,
			"exclude_slash_tmp": false}
		maps.Copy(table, s.sandboxTable)
		config["sandbox_workspace_write"] = table
	}
	return map[string]any{"config": config, "origins": map[string]any{}}
}

// pluginServers are the MCP servers of every plugin by its id, name@market,
// and whether the plugin is enabled.
func (s *Server) pluginServers() (map[string][]string, map[string]bool) {
	servers, enabled := map[string][]string{}, map[string]bool{}
	for _, m := range append(slices.Clone(s.mcp), s.changed...) {
		if id, ok := m["pluginId"].(string); ok && id != "" {
			name, _ := m["name"].(string)
			if !slices.Contains(servers[id], name) {
				servers[id] = append(servers[id], name)
			}
			enabled[id] = true
		}
	}
	for id, names := range s.off {
		servers[id] = names
	}
	return servers, enabled
}

// marketPath is where the marketplace file of a market lies.
func marketPath(market string) string {
	return "/srv/plugins/" + market + "/.agents/plugins/marketplace.json"
}

// pluginsInstalled is plugin/installed: every plugin a server comes from, by
// the marketplace of its id, installed.
func (s *Server) pluginsInstalled() map[string]any {
	servers, enabled := s.pluginServers()
	markets := map[string][]any{}
	for _, id := range slices.Sorted(maps.Keys(servers)) {
		name, market, _ := strings.Cut(id, "@")
		markets[market] = append(markets[market], map[string]any{"id": id, "name": name, "installed": true,
			"enabled": enabled[id], "source": map[string]any{"type": "local", "path": "/srv/plugins/" + market + "/" + name},
			"authPolicy": "ON_INSTALL", "installPolicy": "AVAILABLE"})
	}
	list := []any{}
	for _, market := range slices.Sorted(maps.Keys(markets)) {
		list = append(list, map[string]any{"name": market, "path": marketPath(market), "plugins": markets[market]})
	}
	return map[string]any{"marketplaces": list, "marketplaceLoadErrors": []any{}}
}

// pluginRead is plugin/read of a plugin by its name and the path of its
// marketplace, refused the way codex refuses it without exactly one of a
// path and the name of a remote marketplace.
func (s *Server) pluginRead(raw json.RawMessage) (any, []map[string]any, string) {
	var p struct {
		Name   string  `json:"pluginName"`
		Path   *string `json:"marketplacePath"`
		Remote *string `json:"remoteMarketplaceName"`
	}
	_ = json.Unmarshal(raw, &p)
	if (p.Path == nil) == (p.Remote == nil) {
		return nil, nil, "plugin/read requires exactly one of marketplacePath or remoteMarketplaceName"
	}
	servers, enabled := s.pluginServers()
	for id, names := range servers {
		name, market, _ := strings.Cut(id, "@")
		if name != p.Name || (p.Path != nil && *p.Path != marketPath(market)) {
			continue
		}
		return map[string]any{"plugin": map[string]any{"marketplaceName": market, "marketplacePath": marketPath(market),
			"mcpServers": names, "skills": []any{}, "apps": []any{}, "hooks": []any{}, "appTemplates": []any{},
			"summary": map[string]any{"id": id, "name": name, "installed": true, "enabled": enabled[id]}}}, nil, ""
	}
	return nil, nil, "plugin not found: " + p.Name
}

// start makes a thread the way thread/start does: in the directory asked,
// with the model and the effort asked or the home's own, idle and with the
// caller as its client. Its id ends in the number of the thread.
func (s *Server) start(c *client, raw json.RawMessage) map[string]any {
	s.startN++
	th := Thread{ID: fmt.Sprintf("019a2000-0000-7000-8000-0000beef%04x", s.startN),
		Status: "idle", Created: time.Now().Unix()}
	th.launch(raw)
	if th.Model == "" {
		th.Model = "gpt-home"
	}
	permissions(&th)
	s.order = append(s.order, th.ID)
	t := &thread{Thread: th, items: map[string][]map[string]any{}, subs: map[*client]bool{c: true}}
	s.threads[th.ID] = t
	answer := t.settingsAnswer()
	answer["thread"] = t.json()
	answer["cwd"] = th.CWD
	return answer
}

// launch applies the overrides shared by thread/start and thread/resume.
func (th *Thread) launch(raw json.RawMessage) {
	var p struct {
		CWD      string `json:"cwd"`
		Model    string `json:"model"`
		Approval string `json:"approvalPolicy"`
		Reviewer string `json:"approvalsReviewer"`
		Sandbox  string `json:"sandbox"`
		Config   struct {
			Effort string `json:"model_reasoning_effort"`
		} `json:"config"`
	}
	_ = json.Unmarshal(raw, &p)
	for to, from := range map[*string]string{&th.CWD: p.CWD, &th.Model: p.Model, &th.Effort: p.Config.Effort,
		&th.Approval: p.Approval, &th.Reviewer: p.Reviewer} {
		if from != "" {
			*to = from
		}
	}
	if p.Sandbox != "" {
		th.Profile, th.Sandbox = "", legacySandbox[p.Sandbox]
	}
}

// legacySandbox is the type of the sandbox policy a sandbox mode of
// thread/start stands for.
var legacySandbox = map[string]string{"read-only": "readOnly", "workspace-write": "workspaceWrite",
	"danger-full-access": "dangerFullAccess"}

// profileSandbox is the sandbox policy a permission profile of codex's own
// comes down to.
var profileSandbox = map[string]string{":read-only": "readOnly", ":workspace": "workspaceWrite",
	":danger-full-access": "dangerFullAccess"}

// permissions fills in what a thread started from a default config.toml has:
// it asks on request, the person answers, and it writes in its workspace.
func permissions(th *Thread) {
	if th.Approval == "" {
		th.Approval = "on-request"
	}
	if th.Reviewer == "" {
		th.Reviewer = "user"
	}
	if th.Profile == "" && th.Sandbox == "" {
		th.Sandbox = "workspaceWrite"
	}
}

// sandbox is the policy of the thread: its profile's, or the one it started with.
func (t *thread) sandbox() map[string]any {
	if t.Profile != "" {
		return map[string]any{"type": profileSandbox[t.Profile]}
	}
	return map[string]any{"type": t.Sandbox}
}

func (t *thread) profile() any {
	if t.Profile == "" {
		return nil
	}
	return map[string]any{"id": t.Profile, "extends": nil}
}

func (t *thread) collaboration() map[string]any {
	mode := "default"
	if t.Plan {
		mode = "plan"
	}
	return map[string]any{"mode": mode, "settings": map[string]any{"model": t.Model,
		"reasoning_effort": nullable(t.Effort), "developer_instructions": "the built-in words of the mode"}}
}

// settingsAnswer is what the answers of thread/start and thread/resume say of
// the settings: the start says no collaboration mode.
func (t *thread) settingsAnswer() map[string]any {
	return map[string]any{"model": t.Model, "modelProvider": "openai", "approvalPolicy": t.Approval,
		"approvalsReviewer": t.Reviewer, "sandbox": t.sandbox(), "activePermissionProfile": t.profile(),
		"reasoningEffort": nullable(t.Effort)}
}

// settingsUpdated is the notification of the thread's settings, whole.
func (t *thread) settingsUpdated() map[string]any {
	return map[string]any{"method": "thread/settings/updated", "params": map[string]any{"threadId": t.ID,
		"threadSettings": map[string]any{"cwd": t.CWD, "approvalPolicy": t.Approval, "approvalsReviewer": t.Reviewer,
			"sandboxPolicy": t.sandbox(), "activePermissionProfile": t.profile(), "model": t.Model,
			"modelProvider": "openai", "effort": nullable(t.Effort), "collaborationMode": t.collaboration()}}}
}

func (t *thread) statusChanged() map[string]any {
	status := map[string]any{"type": t.Status}
	if t.Status == "active" {
		status["activeFlags"] = append([]string{}, t.Flags...)
	}
	return map[string]any{"method": "thread/status/changed", "params": map[string]any{"threadId": t.ID,
		"status": status}}
}

// apply takes thread/settings/update the way the daemon does: whatever is
// named, with no check of a model or an effort — the daemon takes any name.
// A collaboration mode brings its model and effort with it.
func (t *thread) apply(raw json.RawMessage) {
	var p struct {
		Model       *string `json:"model"`
		Effort      *string `json:"effort"`
		Permissions *string `json:"permissions"`
		Approval    *string `json:"approvalPolicy"`
		Reviewer    *string `json:"approvalsReviewer"`
		Sandbox     *struct {
			Type string `json:"type"`
		} `json:"sandboxPolicy"`
		Mode *struct {
			Mode     string `json:"mode"`
			Settings struct {
				Model  string  `json:"model"`
				Effort *string `json:"reasoning_effort"`
			} `json:"settings"`
		} `json:"collaborationMode"`
	}
	_ = json.Unmarshal(raw, &p)
	for to, from := range map[*string]*string{&t.Model: p.Model, &t.Effort: p.Effort, &t.Profile: p.Permissions,
		&t.Approval: p.Approval, &t.Reviewer: p.Reviewer} {
		if from != nil {
			*to = *from
		}
	}
	if p.Sandbox != nil {
		t.Profile, t.Sandbox = "", p.Sandbox.Type
	}
	if p.Mode != nil {
		t.Plan = p.Mode.Mode == "plan"
		t.Model = p.Mode.Settings.Model
		t.Effort = ""
		if p.Mode.Settings.Effort != nil {
			t.Effort = *p.Mode.Settings.Effort
		}
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// modelList is a page of the catalogue as model/list gives it, the cursor
// being where the page starts. A hidden model is listed only when asked for.
func (s *Server) modelList(cursor string, hidden bool) map[string]any {
	var shown []Model
	for _, m := range s.models {
		if hidden || !m.Hidden {
			shown = append(shown, m)
		}
	}
	from := 0
	if cursor != "" {
		_, _ = fmt.Sscanf(cursor, "at-%d", &from)
	}
	data := []any{}
	var next any
	for i := from; i < len(shown); i++ {
		if len(data) == modelPage {
			next = fmt.Sprintf("at-%d", i)
			break
		}
		m := shown[i]
		efforts := []any{}
		for _, e := range m.Efforts {
			efforts = append(efforts, map[string]any{"reasoningEffort": e, "description": "thinks " + e})
		}
		data = append(data, map[string]any{
			"id": m.ID, "model": m.Model, "displayName": m.Name, "description": "a model of the catalogue",
			"hidden": m.Hidden, "isDefault": i == 0, "supportedReasoningEfforts": efforts,
			"defaultReasoningEffort": m.Default, "inputModalities": []string{"text", "image"},
		})
	}
	return map[string]any{"data": data, "nextCursor": next}
}

func (t *thread) last() *turn {
	if len(t.turns) == 0 {
		return nil
	}
	return &t.turns[len(t.turns)-1]
}

// json is the thread as thread/read gives it, with a field a client must not
// keep: the preview of the thread is its first message.
func (t *thread) json() map[string]any {
	status := map[string]any{"type": t.Status}
	if t.Status == "active" {
		status["activeFlags"] = append([]string{}, t.Flags...)
	}
	return map[string]any{
		"id": t.ID, "sessionId": t.ID, "parentThreadId": nullable(t.Parent),
		"preview": "the first words of the conversation", "name": nullable(t.Name),
		"ephemeral": false, "modelProvider": "openai", "model": nullable(t.Model),
		"reasoningEffort": nullable(t.Effort), "createdAt": t.Created, "updatedAt": max(t.Created, t.Updated),
		"status": status, "path": nullable(t.Path), "cwd": t.CWD, "cliVersion": "0.162.0",
		"source": "vscode", "turns": []any{},
	}
}
