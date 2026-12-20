package action

import (
	"aacpanel/internal/question"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type stand struct {
	socket string
	client *Client
	calls  *atomic.Int32
}

func newStand(t *testing.T, exec Executor) *stand {
	t.Helper()
	calls := &atomic.Int32{}
	counted := ExecutorFunc(func(ctx context.Context, req Request) (string, error) {
		calls.Add(1)
		return exec.Execute(ctx, req)
	})

	socket := filepath.Join(t.TempDir(), "exec.sock")
	srv := NewServer(socket, counted, 5*time.Second)
	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("socket: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Run(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	return &stand{socket: socket, client: NewClient(socket, 5*time.Second), calls: calls}
}

func serve(t *testing.T, exec Executor) *Client {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "exec.sock")
	srv := NewServer(socket, exec, 5*time.Second)
	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("socket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Run(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return NewClient(socket, 5*time.Second)
}

type limitedExec struct{ kinds []Kind }

func (e limitedExec) Execute(context.Context, Request) (string, error) { return "", nil }
func (e limitedExec) Kinds() []Kind                                    { return e.kinds }

func TestServerLeavesALiveSocket(t *testing.T) {
	st := newStand(t, limitedExec{})
	if _, err := NewServer(st.socket, limitedExec{}, 5*time.Second).Listen(); err == nil ||
		!strings.Contains(err.Error(), "another executor answers") {
		t.Fatalf("a second executor took the socket of a live one: %v", err)
	}
	conn, err := net.DialTimeout("unix", st.socket, time.Second)
	if err != nil {
		t.Fatalf("the live executor lost its socket: %v", err)
	}
	conn.Close()
}

func TestServerTakesAStaleSocket(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "exec.sock")
	gone, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	gone.SetUnlinkOnClose(false)
	gone.Close()
	ln, err := NewServer(socket, limitedExec{}, 5*time.Second).Listen()
	if err != nil {
		t.Fatalf("a stale socket was not taken over: %v", err)
	}
	ln.Close()
}

func TestServerAnswersWithWhatTheHostCanDo(t *testing.T) {
	client := serve(t, limitedExec{kinds: []Kind{ContainerStart, ContainerStop}})

	got, err := client.Kinds(context.Background())
	if err != nil {
		t.Fatalf("the list did not arrive: %v", err)
	}
	if len(got) != 2 || got[0] != ContainerStart || got[1] != ContainerStop {
		t.Errorf("the executor named %v, while it can do two actions", got)
	}
}

func TestServerKeepsFullListForPlainExecutor(t *testing.T) {
	client := serve(t, okExecutor("done"))

	got, err := client.Kinds(context.Background())
	if err != nil {
		t.Fatalf("the list did not arrive: %v", err)
	}
	if len(got) != len(Kinds) {
		t.Errorf("a plain executor named %d actions out of %d", len(got), len(Kinds))
	}
}

func okExecutor(detail string) Executor {
	return ExecutorFunc(func(context.Context, Request) (string, error) { return detail, nil })
}

func request(id string, kind Kind, target string) Request {
	return Request{ID: id, Kind: kind, Target: target, Device: "phone"}
}

func TestServerRunsAllowedAction(t *testing.T) {
	s := newStand(t, okExecutor("the container is stopped"))

	resp, err := s.client.Do(context.Background(), request("req-1", ContainerStop, "shop"))
	if err != nil {
		t.Fatalf("the request: %v", err)
	}
	if !resp.OK || resp.Detail != "the container is stopped" {
		t.Fatalf("the answer: %+v", resp)
	}
	if resp.ID != "req-1" {
		t.Fatalf("the answer belongs to another request: %q", resp.ID)
	}
	if resp.DurationMs < 0 {
		t.Fatalf("the duration: %d", resp.DurationMs)
	}
}

func TestServerRejectsUnknownKind(t *testing.T) {
	s := newStand(t, okExecutor(""))

	resp := rawRequest(t, s.socket, `{"id":"req-2","kind":"container.remove","target":"shop"}`)
	if resp.OK {
		t.Fatalf("an unknown action was executed: %+v", resp)
	}
	if resp.Error == "" {
		t.Fatal("a refusal with no explanation")
	}
	if got := s.calls.Load(); got != 0 {
		t.Fatalf("the executor was called %d times for an unknown action", got)
	}
}

func TestServerRejectsShellInTarget(t *testing.T) {
	s := newStand(t, okExecutor(""))

	targets := []string{
		"shop; rm -rf /",
		"shop && docker rm -f shop",
		"shop\nrm -rf /",
		"$(whoami)",
		"`id`",
		"shop|tee /etc/passwd",
		"../../etc/passwd",
		"'shop'",
		"shop\u0000",
		"shop\u00a0",
		// What tmux reads in a target as the address of something else: a
		// pane of a session, a pane by its id, the last session.
		"shop:0.1",
		"%3",
		"{last}",
	}
	for i, target := range targets {
		payload, err := json.Marshal(Request{ID: fmt.Sprintf("shell-%d", i), Kind: ContainerStop, Target: target})
		if err != nil {
			t.Fatalf("building the request: %v", err)
		}
		resp := rawRequest(t, s.socket, string(payload))
		if resp.OK {
			t.Fatalf("the executor accepted target %q", target)
		}
		if resp.Error == "" {
			t.Fatalf("target %q is rejected with no explanation", target)
		}
	}
	if got := s.calls.Load(); got != 0 {
		t.Fatalf("the executor was called %d times on planted targets", got)
	}
}

func TestClientRejectsShellInTargetBeforeSending(t *testing.T) {
	s := newStand(t, okExecutor(""))

	_, err := s.client.Do(context.Background(), request("req-shell", ContainerStop, "shop; rm -rf /"))
	if err == nil {
		t.Fatal("the client sent a target with a command inside")
	}
	var bad ErrBadRequest
	if !errors.As(err, &bad) {
		t.Fatalf("the error is %v, ErrBadRequest expected", err)
	}
	if got := s.calls.Load(); got != 0 {
		t.Fatalf("the executor was called %d times", got)
	}
}

func TestServerIsIdempotent(t *testing.T) {
	s := newStand(t, okExecutor("done"))
	req := request("req-3", ContainerRestart, "shop")

	first, err := s.client.Do(context.Background(), req)
	if err != nil {
		t.Fatalf("the first request: %v", err)
	}
	second, err := s.client.Do(context.Background(), req)
	if err != nil {
		t.Fatalf("the repeat: %v", err)
	}

	if got := s.calls.Load(); got != 1 {
		t.Fatalf("the action ran %d times, one expected", got)
	}
	if second.Detail != first.Detail || second.OK != first.OK {
		t.Fatalf("the repeat returned a different result: %+v against %+v", second, first)
	}
}

func TestServerCollapsesConcurrentRepeats(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	s := newStand(t, ExecutorFunc(func(ctx context.Context, req Request) (string, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return "done", nil
	}))
	req := request("req-4", ContainerStop, "shop")

	var wg sync.WaitGroup
	results := make([]Response, 3)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := s.client.Do(context.Background(), req)
			if err != nil {
				t.Errorf("request %d: %v", i, err)
				return
			}
			results[i] = resp
		}()
	}

	<-started
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := s.calls.Load(); got != 1 {
		t.Fatalf("the action ran %d times on concurrent repeats", got)
	}
	for i, r := range results {
		if !r.OK || r.Detail != "done" {
			t.Fatalf("answer %d: %+v", i, r)
		}
	}
}

func TestServerDistinguishesRequests(t *testing.T) {
	s := newStand(t, okExecutor("done"))

	for _, id := range []string{"req-5", "req-6"} {
		if _, err := s.client.Do(context.Background(), request(id, ContainerStop, "shop")); err != nil {
			t.Fatalf("request %s: %v", id, err)
		}
	}
	if got := s.calls.Load(); got != 2 {
		t.Fatalf("%d actions ran, two expected", got)
	}
}

func TestServerReportsExecutorError(t *testing.T) {
	s := newStand(t, ExecutorFunc(func(context.Context, Request) (string, error) {
		return "", errors.New("the container does not answer SIGTERM")
	}))

	resp, err := s.client.Do(context.Background(), request("req-7", ContainerStop, "shop"))
	if err != nil {
		t.Fatalf("the request: %v", err)
	}
	if resp.OK || resp.Error != "the container does not answer SIGTERM" {
		t.Fatalf("the answer: %+v", resp)
	}
}

func TestServerStopsHangingAction(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "exec.sock")
	srv := NewServer(socket, ExecutorFunc(func(ctx context.Context, req Request) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}), 50*time.Millisecond)

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("socket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.Run(ctx, ln)

	resp, err := NewClient(socket, 5*time.Second).Do(context.Background(), request("req-8", SessionClose, "shop"))
	if err != nil {
		t.Fatalf("the request: %v", err)
	}
	if resp.OK {
		t.Fatal("a hanging action returned success")
	}
}

func TestSocketIsPrivate(t *testing.T) {
	s := newStand(t, okExecutor(""))

	info, err := os.Stat(s.socket)
	if err != nil {
		t.Fatalf("socket: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("the socket permissions are %o, 600 expected", mode)
	}
	dir, err := os.Stat(filepath.Dir(s.socket))
	if err != nil {
		t.Fatalf("the directory: %v", err)
	}
	if mode := dir.Mode().Perm(); mode&0o077 != 0 {
		t.Fatalf("the directory permissions are %o: outsiders can reach it", mode)
	}
}

func TestListenReplacesStaleSocket(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "exec.sock")

	first := NewServer(socket, okExecutor(""), time.Second)
	ln, err := first.Listen()
	if err != nil {
		t.Fatalf("the first start: %v", err)
	}
	ln.Close()

	second := NewServer(socket, okExecutor(""), time.Second)
	ln2, err := second.Listen()
	if err != nil {
		t.Fatalf("the second start: %v", err)
	}
	ln2.Close()
}

func TestListenRefusesNonSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(path, []byte("not a socket"), 0o600); err != nil {
		t.Fatalf("the file: %v", err)
	}

	if _, err := NewServer(path, okExecutor(""), time.Second).Listen(); err == nil {
		t.Fatal("the executor took over the path of a foreign file")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the foreign file is gone: %v", err)
	}
}

func TestServerAnswersGarbage(t *testing.T) {
	s := newStand(t, okExecutor(""))

	resp := rawRequest(t, s.socket, "this is not json")
	if resp.OK || resp.Error == "" {
		t.Fatalf("garbage got an ok answer or a refusal with no explanation: %+v", resp)
	}

	if _, err := s.client.Do(context.Background(), request("req-9", ContainerStop, "shop")); err != nil {
		t.Fatalf("after garbage: %v", err)
	}
}

func TestQuietConnectionGetsNoAnswer(t *testing.T) {
	s := newStand(t, okExecutor(""))

	conn, err := net.DialTimeout("unix", s.socket, time.Second)
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))

	if half, ok := conn.(*net.UnixConn); ok {
		if err := half.CloseWrite(); err != nil {
			t.Fatalf("half-closing the connection: %v", err)
		}
	}

	var buf [1]byte
	switch n, err := conn.Read(buf[:]); {
	case err == nil || !errors.Is(err, io.EOF):
		t.Fatalf("an empty connection got an answer: %d bytes read, error %v", n, err)
	}

	half := rawRequest(t, s.socket, `{"kind":`)
	if half.OK || half.Error == "" {
		t.Fatalf("a truncated request got no refusal with an explanation: %+v", half)
	}

	if _, err := s.client.Do(context.Background(), request("req-11", ContainerStop, "shop")); err != nil {
		t.Fatalf("after a quiet connection: %v", err)
	}
}

// shortIdle cuts the executor's wait for the next bytes of a request for one
// test. It goes before newStand, so the stand is gone before the wait is put
// back.
func shortIdle(t *testing.T, idle time.Duration) {
	t.Helper()
	prev := readIdle
	readIdle = idle
	t.Cleanup(func() { readIdle = prev })
}

// A request is read for as long as its bytes keep coming, however long that
// takes all told: a batch at the ceiling taken in on a loaded host arrives
// over more than the wait for the next bytes, and is not cut halfway.
func TestServerReadsARequestThatKeepsComing(t *testing.T) {
	shortIdle(t, 50*time.Millisecond)
	s := newStand(t, okExecutor("the container is stopped"))

	payload, err := json.Marshal(request("req-12", ContainerStop, "shop"))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("unix", s.socket, time.Second)
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	began := time.Now()
	for i, b := range payload {
		if _, err := conn.Write([]byte{b}); err != nil {
			t.Fatalf("the executor let go of a request still coming, %d bytes of %d in %s: %v",
				i, len(payload), time.Since(began).Round(time.Millisecond), err)
		}
		time.Sleep(1500 * time.Microsecond)
	}
	if took := time.Since(began); took <= readIdle {
		t.Fatalf("the request came in %s, within one wait of %s: the test proves nothing", took, readIdle)
	}
	conn.(*net.UnixConn).CloseWrite()

	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	if !resp.OK || resp.Detail != "the container is stopped" {
		t.Fatalf("a request that kept coming was not run: %+v", resp)
	}
}

// A client that went quiet halfway is let go one wait after its last bytes,
// with an answer that says the request was not read, and nothing is run.
func TestServerLetsGoOfAClientThatWentQuiet(t *testing.T) {
	shortIdle(t, 50*time.Millisecond)
	s := newStand(t, okExecutor(""))

	payload, err := json.Marshal(request("req-13", ContainerStop, "shop"))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("unix", s.socket, time.Second)
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := conn.Write(payload[:len(payload)/2]); err != nil {
		t.Fatalf("sending: %v", err)
	}
	began := time.Now()
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatalf("the executor held on to a quiet client for %s: %v", time.Since(began).Round(time.Millisecond), err)
	}
	if resp.OK || !strings.Contains(resp.Error, "not parsed") {
		t.Errorf("half a request got %+v instead of a refusal to read it", resp)
	}
	if n := s.calls.Load(); n != 0 {
		t.Errorf("half a request was run %d times", n)
	}
}

func TestClientReportsUnavailable(t *testing.T) {
	client := NewClient(filepath.Join(t.TempDir(), "missing.sock"), time.Second)

	if client.Available(context.Background()) {
		t.Fatal("a non-existent socket is reported available")
	}
	_, err := client.Do(context.Background(), request("req-10", ContainerStop, "shop"))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("the error is %v, ErrUnavailable expected", err)
	}
}

func rawRequest(t *testing.T, socket, payload string) Response {
	t.Helper()
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	defer conn.Close()

	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte(payload + "\n")); err != nil {
		t.Fatalf("sending: %v", err)
	}
	if half, ok := conn.(*net.UnixConn); ok {
		half.CloseWrite()
	}

	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	return resp
}

func TestListenRejectsLongPath(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("a-long-path/", 12), "exec.sock")

	_, err := NewServer(long, okExecutor(""), time.Second).Listen()
	if err == nil {
		t.Fatal("a path that is too long is accepted")
	}
	if !strings.Contains(err.Error(), "characters") {
		t.Fatalf("the error does not explain the reason: %v", err)
	}
}

type sideExec struct {
	question string
	history  []SideTurn
}

func (e *sideExec) Execute(context.Context, Request) (string, error) { return "", nil }
func (e *sideExec) Side(_ context.Context, _, question string, history []SideTurn) (*Side, error) {
	e.question, e.history = question, history
	return &Side{Answer: strings.Repeat("an answer that runs long. ", 400)}, nil
}
func (e *sideExec) Commands(context.Context, string) (*SessionCommands, error) {
	return &SessionCommands{Transport: SwitchStream, List: []SlashCommand{{Name: "brief"}}}, nil
}

// A question aside reaches the executor with the side chat so far, and its
// answer comes back whole, however long claude wrote it.
func TestAQuestionAsideCrossesTheSocketWithItsHistory(t *testing.T) {
	exec := &sideExec{}
	client := serve(t, exec)
	side, err := client.Side(context.Background(), "aacpanel", "and its first letter?",
		[]SideTurn{{Question: "which word?", Response: "tangerine"}})
	if err != nil {
		t.Fatal(err)
	}
	if exec.question != "and its first letter?" || len(exec.history) != 1 || exec.history[0].Response != "tangerine" {
		t.Errorf("the executor was asked %q with %+v", exec.question, exec.history)
	}
	if len(side.Answer) < 10_000 {
		t.Errorf("the answer came back cut to %d bytes", len(side.Answer))
	}
	cmds, err := client.Commands(context.Background(), "aacpanel")
	if err != nil || len(cmds.List) != 1 || cmds.List[0].Name != "brief" {
		t.Errorf("the commands came back as %+v (%v)", cmds, err)
	}
}

type codexExec struct{}

func (codexExec) Execute(context.Context, Request) (string, error) { return "", nil }
func (codexExec) CodexModels(_ context.Context, contour, account string) ([]CodexModel, error) {
	return []CodexModel{{Model: "gpt-5.5", Name: "GPT-5.5 of " + contour + "/" + account, Efforts: []string{"low", "high"}, Effort: "low"}}, nil
}
func (codexExec) Processes(_ context.Context, target string) ([]Process, error) {
	pid := int64(4242)
	return []Process{{ID: "71", Command: "sleep 300 in " + target, CWD: "/srv/proj", PID: &pid}}, nil
}

// The models of codex are a question of no session: it crosses the socket to
// an executor that knows them, with the contour whose daemon to ask and the
// account of codex the contour is bound to, and one that does not know them
// says so. The account is one of codex of the contour asked.
func TestTheModelsOfCodexCrossTheSocket(t *testing.T) {
	got, err := serve(t, codexExec{}).CodexModels(context.Background(), "acme", "")
	if err != nil || len(got) != 1 || got[0].Model != "gpt-5.5" || strings.Join(got[0].Efforts, " ") != "low high" ||
		got[0].Effort != "low" || got[0].Name != "GPT-5.5 of acme/" {
		t.Errorf("the models came back as %+v (%v)", got, err)
	}
	if got, err := serve(t, codexExec{}).CodexModels(context.Background(), "acme", "one"); err != nil ||
		len(got) != 1 || got[0].Name != "GPT-5.5 of acme/one" {
		t.Errorf("the models of an account came back as %+v (%v)", got, err)
	}
	for name, a := range map[string]*AccountRef{
		"of another contour": {Contour: "work", Agent: ResumeCodex, Name: "one"},
		"of claude":          {Contour: "acme", Agent: "claude", Name: "one"},
		"up":                 {Contour: "acme", Agent: ResumeCodex, Name: ".."},
	} {
		if err := (Request{Ask: AskCodexModels, Contour: "acme", Account: a}).Validate(); err == nil {
			t.Errorf("the models of codex were asked of an account %s", name)
		}
	}
	if err := (Request{Ask: AskTerms, Account: &AccountRef{Contour: "acme", Agent: ResumeCodex, Name: "one"}}).Validate(); err == nil {
		t.Error("a question of the terminals named an account")
	}
	if _, err := serve(t, okExecutor("done")).CodexModels(context.Background(), "", ""); err == nil ||
		!strings.Contains(err.Error(), "models of codex") {
		t.Errorf("an executor without codex answered %v", err)
	}
	if err := (Request{Ask: AskCodexModels, Target: "aacpanel"}).Validate(); err == nil {
		t.Error("the models of codex were asked of a session")
	}
	if err := (Request{Ask: AskCodexModels, Contour: "acme/../x"}).Validate(); err == nil {
		t.Error("a contour that is no name went")
	}
	if err := (Request{Ask: AskModels, Target: "aacpanel", Contour: "acme"}).Validate(); err == nil {
		t.Error("a contour went with a question that names none")
	}
}

// The background terminals of a codex session cross the socket whole.
func TestTheProcessesOfCodexCrossTheSocket(t *testing.T) {
	got, err := serve(t, codexExec{}).Processes(context.Background(), "codex-0000abcd")
	if err != nil || len(got) != 1 || got[0].ID != "71" || got[0].Command != "sleep 300 in codex-0000abcd" ||
		got[0].PID == nil || *got[0].PID != 4242 || got[0].CPU != nil {
		t.Errorf("the processes came back as %+v (%v)", got, err)
	}
	if _, err := serve(t, okExecutor("done")).Processes(context.Background(), "codex-0000abcd"); err == nil ||
		!strings.Contains(err.Error(), "background terminals") {
		t.Errorf("an executor without codex answered %v", err)
	}
	if err := (Request{Ask: AskProcesses}).Validate(); err == nil {
		t.Error("the processes were asked of no session")
	}
}

// opener starts sessions under names of their own.
type opener struct{ ExecutorFunc }

func (opener) Open(_ context.Context, req Request) (string, string, error) {
	return "started", "codex-0000beef", nil
}

// New answers with the session it brought up where the executor names it;
// every other action goes the plain way and names none.
func TestNewAnswersWithTheSessionItBroughtUp(t *testing.T) {
	plain := ExecutorFunc(func(context.Context, Request) (string, error) { return "done", nil })
	client := serve(t, opener{plain})
	req := request("req-open", SessionOpen, "shop")
	req.Project = &Project{Path: "/srv/shop", Session: "shop"}
	resp, err := client.Do(context.Background(), req)
	if err != nil || !resp.OK || resp.Session != "codex-0000beef" || resp.Detail != "started" {
		t.Fatalf("New answered %+v, %v", resp, err)
	}
	resp, err = client.Do(context.Background(), request("req-stop", ContainerStop, "shop"))
	if err != nil || resp.Session != "" || resp.Detail != "done" {
		t.Errorf("another action answered %+v, %v", resp, err)
	}
	// A resume of codex brings up a session named by the thread: the answer
	// names it, while a resume of claude comes up under its project's name.
	codex := request("req-codex", SessionResume, "shop")
	codex.Resume, codex.Agent, codex.Contour = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1", ResumeCodex, "acme"
	resp, err = client.Do(context.Background(), codex)
	if err != nil || !resp.OK || resp.Session != "codex-0000beef" {
		t.Errorf("a resume of codex answered %+v, %v", resp, err)
	}
	claude := request("req-claude", SessionResume, "shop")
	claude.Resume = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1"
	resp, err = client.Do(context.Background(), claude)
	if err != nil || resp.Session != "" || resp.Detail != "done" {
		t.Errorf("a resume of claude answered %+v, %v", resp, err)
	}
	// A restart of codex names the thread's agent too, and goes the plain
	// way: as an open it would start a session of the map under the thread's
	// name.
	restart := request("req-restart", SessionRestart, "codex-0000abcd")
	restart.Agent, restart.Project = ResumeCodex, &Project{Path: "/srv/shop", Session: "codex-0000abcd"}
	resp, err = client.Do(context.Background(), restart)
	if err != nil || resp.Session != "" || resp.Detail != "done" {
		t.Errorf("a restart of codex answered %+v, %v", resp, err)
	}
}

type questionExec struct {
	verdict      question.Verdict
	alreadyAsked []string
}

func (questionExec) Execute(context.Context, Request) (string, error) { return "", nil }
func (e questionExec) Question(_ context.Context, target, conversation, text, _ string, alreadyAsked []string) (question.Verdict, error) {
	if target != "work" || conversation != "01234567-1234-4321-aaaa-123456789012" || text != "Publish or wait?" || !reflect.DeepEqual(alreadyAsked, e.alreadyAsked) {
		return question.Verdict{}, errors.New("wrong question")
	}
	return e.verdict, nil
}
func TestTurnVerdictTravelsThroughTheExecutorSocket(t *testing.T) {
	want := question.Verdict{What: "Publish or wait?", Action: "Merge the change", Questions: []question.Question{{Question: "Publish or wait?", Header: "Release", Options: []question.Option{{Label: "Publish"}, {Label: "Wait"}}}}}
	client := serve(t, questionExec{verdict: want})
	got, err := client.Question(t.Context(), "work", "01234567-1234-4321-aaaa-123456789012", "Publish or wait?", "", nil)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("verdict: %+v, %v", got, err)
	}
	reply := rawRequest(t, client.path, `{"id":"verdict","ask":"question","target":"work","conversation":"01234567-1234-4321-aaaa-123456789012","text":"Publish or wait?"}`)
	wire, err := json.Marshal(reply)
	if err != nil || strings.Contains(string(wire), `"answers"`) || !strings.Contains(string(wire), `"questions"`) {
		t.Fatalf("wire: %s, %v", wire, err)
	}
	asked := []string{"Restart it?", "Which region?"}
	withOpen := serve(t, questionExec{verdict: want, alreadyAsked: asked})
	if got, err := withOpen.Question(t.Context(), "work", "01234567-1234-4321-aaaa-123456789012", "Publish or wait?", "", asked); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("verdict with open questions: %+v, %v", got, err)
	}
}
