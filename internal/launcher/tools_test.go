package launcher

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/hostproc/hostproctest"
	"aacpanel/internal/mcp"
	"aacpanel/internal/stream"
	"aacpanel/internal/toolset"
)

const toolsExec = "/srv/bin/aacpanel-exec"

// toolsConfig is the configuration a launch hands claude when the executor
// lives at toolsExec: the flag is the one that starts the panel's MCP server.
const toolsConfig = `{"mcpServers":{"aacpanel":{"args":["-mcp"],"command":"` + toolsExec + `","type":"stdio"}}}`

// allowedTools are the tools the launcher allows, as the command line spells
// them after --allowedTools.
func allowedTools() string {
	return strings.Join(toolset.Allowed(), " ")
}

func stubToolServer(t *testing.T) {
	t.Helper()
	was := toolServer
	toolServer = func() (string, error) { return toolsExec, nil }
	t.Cleanup(func() { toolServer = was })
}

// withToolsOf returns the arguments a launch gives claude with the panel's
// tools set the way Run sets them.
func withToolsOf(t *testing.T, launch string) Params {
	t.Helper()
	p, warns := parseParams(json.RawMessage(launch))
	if len(warns) != 0 {
		t.Fatalf("%s drew complaints: %v", launch, warns)
	}
	p, warn := withTools(p)
	if warn != "" {
		t.Fatalf("%s: %s", launch, warn)
	}
	return p
}

// The panel's tools are on unless the map turns them off, in tmux and on the
// stream alike: the executor as the panel's MCP server, and the tools its
// list marks allowed. Both flags take lists, so the name follows them and ends
// the list: an opening message after them would be read as one more server.
func TestTheArgumentsHandTheSessionThePanelsTools(t *testing.T) {
	stubToolServer(t)
	want := append(append([]string{"--mcp-config", toolsConfig, "--allowedTools"}, toolset.Allowed()...), "-n", "home")

	for launch, words := range map[string][]string{
		`{}`:                                  {"-n", "home"},
		`{"intent":"go"}`:                     {"-n", "home", "go"},
		`{"panelTools":true,"model":"haiku"}`: {"-n", "home", "--model", "haiku"},
	} {
		got := claudeArgs("home", "", withToolsOf(t, launch))
		if !slices.Equal(got[:len(want)], want) || !slices.Equal(got[len(want)-2:], words) {
			t.Errorf("%s: console arguments %v", launch, got)
		}
		fresh := streamArgs("home", "11111111-1111-4111-8111-111111111111", "", withToolsOf(t, launch))
		at := slices.Index(fresh, "--mcp-config")
		if at < 0 || !slices.Equal(fresh[at:at+len(want)], want) {
			t.Errorf("%s: stream arguments %v", launch, fresh)
		}
	}

	off := withToolsOf(t, `{"panelTools":false,"intent":"go"}`)
	for _, args := range [][]string{claudeArgs("home", "", off), streamArgs("home", "id", "", off)} {
		if slices.Contains(args, "--mcp-config") || slices.Contains(args, "--allowedTools") {
			t.Errorf("the map turned the panel's tools off, and the session gets them: %v", args)
		}
	}
}

// The launcher allows the tools the server marks allowed and nothing else,
// and each of them is one the server lists over the protocol: a session is
// never allowed a tool the server does not have, nor asked about one it
// allows.
func TestTheLauncherAllowsWhatTheServerAllows(t *testing.T) {
	stubToolServer(t)
	args := claudeArgs("home", "", withToolsOf(t, `{}`))
	from, to := slices.Index(args, "--allowedTools")+1, slices.Index(args, "-n")
	if from == 0 || to < from {
		t.Fatalf("no list of allowed tools: %v", args)
	}
	allowed := args[from:to]

	srv := toolset.Server(func() (mcp.Binding, error) { return mcp.Binding{}, fmt.Errorf("no place") })
	if want := srv.Allowed(); len(want) == 0 || !slices.Equal(allowed, want) {
		t.Errorf("the launcher allows %v, the server allows %v", allowed, want)
	}
	var out strings.Builder
	if err := srv.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out.String()), &reply); err != nil {
		t.Fatalf("the server listed %q: %v", out.String(), err)
	}
	var listed []string
	for _, tool := range reply.Result.Tools {
		listed = append(listed, mcp.Qualified(tool.Name))
	}
	for _, name := range allowed {
		if !slices.Contains(listed, name) {
			t.Errorf("the launcher allows %s, which the server does not list: %v", name, listed)
		}
	}
}

func TestAPanelToolsSwitchThatIsNotASwitchIsNamed(t *testing.T) {
	p, warns := parseParams(json.RawMessage(`{"panelTools":"no"}`))
	if len(warns) != 1 || !strings.Contains(warns[0], "panelTools is not true/false") || !toolsOn(p) {
		t.Errorf("a broken switch: %+v %v", p, warns)
	}
}

func TestAnExecutorThatDoesNotKnowItsPathStartsTheSessionWithoutTheTools(t *testing.T) {
	was := toolServer
	toolServer = func() (string, error) { return "", fmt.Errorf("no /proc") }
	t.Cleanup(func() { toolServer = was })
	p, warn := withTools(Params{})
	if !strings.Contains(warn, "without the panel's tools") || slices.Contains(claudeArgs("home", "", p), "--mcp-config") {
		t.Errorf("warned %q, arguments %v", warn, claudeArgs("home", "", p))
	}
}

// A session in tmux gets the panel's tools from Run itself.
func TestRunInAConsoleHandsThePanelsTools(t *testing.T) {
	stubToolServer(t)
	for launch, on := range map[string]bool{`{}`: true, `{"panelTools":false}`: false} {
		t.Run(launch, func(t *testing.T) {
			proc := fakeProc(t, fproc{pid: 100, comm: "konsole", args: []string{"konsole"}})
			log := fakeTmuxLauncher(t, proc, "aacpanel", 200, 4242)
			fakeWindow(t)
			machineClaude(t)
			if _, err := Run(context.Background(), Spec{Dir: t.TempDir(), Session: "aacpanel", Launch: json.RawMessage(launch)}); err != nil {
				t.Fatal(err)
			}
			said := string(readFile(t, log))
			has := strings.Contains(said, "--mcp-config "+toolsConfig+" --allowedTools "+allowedTools()+" -n aacpanel")
			if has != on || (!on && strings.Contains(said, "--mcp-config")) {
				t.Errorf("panel tools %v, and tmux was called with %s", on, said)
			}
		})
	}
}

// A session on the stream gets them through the command its holder starts.
func TestRunOnTheStreamHandsThePanelsTools(t *testing.T) {
	stubToolServer(t)
	for launch, on := range map[string]bool{`{"transport":"stream"}`: true, `{"transport":"stream","panelTools":false}`: false} {
		t.Run(launch, func(t *testing.T) {
			shortRuntime(t)
			proc := fakeProc(t)
			specPath := fakeHolder(t, "sleep 5")
			machineClaude(t)
			playHolder(t, proc, specPath)
			if _, err := Run(context.Background(), Spec{Dir: t.TempDir(), Session: "demo", Launch: json.RawMessage(launch)}); err != nil {
				t.Fatal(err)
			}
			var spec stream.Spec
			if err := json.Unmarshal(readFile(t, specPath), &spec); err != nil {
				t.Fatal(err)
			}
			argv := strings.Join(spec.Argv, " ")
			has := strings.Contains(argv, "--mcp-config "+toolsConfig+" --allowedTools "+allowedTools()+" -n demo")
			if has != on || (!on && strings.Contains(argv, "--mcp-config")) {
				t.Errorf("panel tools %v, and the holder was handed %s", on, argv)
			}
		})
	}
}

// sessionFileAt writes the file claude keeps of a live session.
func sessionFileAt(t *testing.T, config string, pid int, start, id string) {
	t.Helper()
	dir := filepath.Join(config, "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/srv/proj/lab","procStart":%q,"kind":"interactive","entrypoint":"sdk-cli"}`,
		pid, id, start)
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The panel's server finds where its parent works through the file claude
// keeps of itself — in the config directory the process was started with, and
// only while the file is that process's: the place is that directory and the
// one the file names, and the conversation is the file's too.
func TestWhereIsReadFromTheFileOfTheProcess(t *testing.T) {
	const id = "8d2e9f3a-4b5c-4d6e-8f7a-9b0c1d2e3f4a"
	contour, personal := t.TempDir(), t.TempDir()
	contourDirs(t, personal)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fakeProc(t,
		fproc{pid: 300, comm: "claude", start: "5555", env: []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=" + contour}},
		fproc{pid: 301, comm: "claude", start: "6666"},
	)

	sessionFileAt(t, contour, 300, "5555", id)
	want := mcp.Binding{Place: mcp.Place{ConfigDir: contour, Dir: "/srv/proj/lab"}, SessionID: id, PID: 300}
	if got, err := Where(300); err != nil || got != want {
		t.Errorf("a process in a contour: %+v %v", got, err)
	}

	// The file a dead process with the same pid left is not this one's, and a
	// process without a working directory to read is placed nowhere.
	sessionFileAt(t, contour, 300, "4444", id)
	if got, err := Where(300); err == nil {
		t.Errorf("the file a dead process with the same pid left was taken: %+v", got)
	} else if !strings.Contains(err.Error(), contour) {
		t.Errorf("the refusal does not say where it looked: %v", err)
	}

	// A process that names no directory of its own is looked for in the
	// directories of the contours.
	sessionFileAt(t, personal, 301, "6666", id)
	if got, err := Where(301); err != nil || got.Place.ConfigDir != personal || got.SessionID != id {
		t.Errorf("a process in the personal directory: %+v %v", got, err)
	}

	if _, err := Where(302); err == nil {
		t.Error("a process that is not there is placed")
	}
}

// After /clear inside a stream process, claude's sessions/<pid>.json may still
// carry the initial conversation id while the holder already moved to the new
// one. Where follows the holder so MCP tools report the live conversation.
func TestWhereFollowsSwitchedStreamHolder(t *testing.T) {
	shortRuntime(t)
	const oldID = "8d2e9f3a-4b5c-4d6e-8f7a-9b0c1d2e3f4a"
	const newID = "9e3f0a4b-5c6d-4e7f-8a9b-0c1d2e3f4a5b"
	contour := t.TempDir()
	contourDirs(t, t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fakeProc(t, fproc{
		pid:   300,
		comm:  "claude",
		start: "5555",
		args:  []string{"claude", "-p", "--session-id", oldID, "-n", "demo"},
		env:   []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=" + contour},
	})
	sessionFileAt(t, contour, 300, "5555", oldID)
	heldStream(t, newID, 300)

	got, err := Where(300)
	if err != nil {
		t.Fatalf("Where(300): %v", err)
	}
	if got.SessionID != newID {
		t.Errorf("SessionID = %q, want switched holder id %q", got.SessionID, newID)
	}
}

func TestOpenFollowsStreamHolderIDWhenSessionFileKeepsOldID(t *testing.T) {
	shortRuntime(t)
	const oldID = "8d2e9f3a-4b5c-4d6e-8f7a-9b0c1d2e3f4a"
	const newID = "9e3f0a4b-5c6d-4e7f-8a9b-0c1d2e3f4a5b"
	contour := t.TempDir()
	contourDirs(t, contour)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fakeProc(t, fproc{
		pid:   305,
		comm:  "claude",
		start: "5555",
		args:  []string{"claude", "-p", "--session-id", oldID, "-n", "demo"},
		env:   []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=" + contour},
	})
	sessionFileAt(t, contour, 305, "5555", oldID)
	heldStream(t, newID, 305)

	got := Open()
	if len(got) != 1 {
		t.Fatalf("Open() = %+v, want 1 console", got)
	}
	if got[0].Transport != TransportStream || got[0].Conversation != newID || got[0].Session != "demo" {
		t.Fatalf("Open()[0] = %+v, want transport=%q conversation=%q session=demo", got[0], TransportStream, newID)
	}
}

// The executor asks where a session it started works from a user namespace
// of its own, where the kernel refuses it the environment and the working
// directory of the process: the collector reads both, and the session is
// placed in its contour, before claude writes the file of itself and after.
func TestWhereFromTheExecutorsNamespaceAsksTheCollector(t *testing.T) {
	const id = "8d2e9f3a-4b5c-4d6e-8f7a-9b0c1d2e3f4a"
	contour := t.TempDir()
	contourDirs(t, t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	hostproctest.Confine(t, fakeProc(t, fproc{pid: 500, comm: "claude", start: "5555"}))
	collector := hostproctest.Start(t)
	collector.Env(500, "CLAUDE_CONFIG_DIR", contour)
	collector.Cwd(500, "/srv/proj/lab")

	if got, err := Where(500); err != nil || got != (mcp.Binding{Place: mcp.Place{ConfigDir: contour, Dir: "/srv/proj/lab"}, PID: 500}) {
		t.Errorf("a process with no file of itself yet: %+v %v", got, err)
	}
	sessionFileAt(t, contour, 500, "5555", id)
	if got, err := Where(500); err != nil || got.Place.ConfigDir != contour || got.SessionID != id {
		t.Errorf("a process with the file of itself: %+v %v", got, err)
	}
}

// A session asked before claude has written the file of itself — the
// handshake at its very start — is placed by what the process says of
// itself: the config directory it was started with, or the default under its
// home, and its working directory. It has no conversation yet.
func TestWhereWithoutAFileIsReadFromTheProcess(t *testing.T) {
	contour := t.TempDir()
	contourDirs(t, t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fakeProc(t,
		fproc{pid: 400, comm: "claude", env: []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=" + contour}, cwd: "/srv/proj/lab"},
		fproc{pid: 401, comm: "claude", env: []string{"HOME=/home/u"}, cwd: "/srv/proj/home"},
	)
	if got, err := Where(400); err != nil || got != (mcp.Binding{Place: mcp.Place{ConfigDir: contour, Dir: "/srv/proj/lab"}, PID: 400}) {
		t.Errorf("a process in a contour: %+v %v", got, err)
	}
	if got, err := Where(401); err != nil || got != (mcp.Binding{Place: mcp.Place{ConfigDir: "/home/u/.claude", Dir: "/srv/proj/home"}, PID: 401}) {
		t.Errorf("a process with the default directory: %+v %v", got, err)
	}

	// Once the file is there, it is what places the process.
	sessionFileAt(t, contour, 400, "1000", "8d2e9f3a-4b5c-4d6e-8f7a-9b0c1d2e3f4a")
	if got, err := Where(400); err != nil || got.SessionID == "" {
		t.Errorf("the file written, the process is still placed without it: %+v %v", got, err)
	}
}

// The name of the session is the one claude keeps in the file of it: a
// session renamed since its start goes by its new name. A process whose file
// names none, or that has no file yet, goes by the name it was started with,
// in either form claude takes; a process started without one has no name.
func TestWhereNamesTheSession(t *testing.T) {
	const id = "8d2e9f3a-4b5c-4d6e-8f7a-9b0c1d2e3f4a"
	contour := t.TempDir()
	contourDirs(t, t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	env := []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=" + contour}
	fakeProc(t,
		fproc{pid: 500, comm: "claude", env: env, args: []string{"claude", "-n", "lab-old"}},
		fproc{pid: 501, comm: "claude", env: env, args: []string{"claude", "--name=lab"}},
		fproc{pid: 502, comm: "claude", env: env, cwd: "/srv/proj/lab", args: []string{"claude", "--resume", id, "-n", "lab"}},
		fproc{pid: 503, comm: "claude", env: env, cwd: "/srv/proj/lab", args: []string{"claude", "--name", "lab"}},
		fproc{pid: 504, comm: "claude", env: env, cwd: "/srv/proj/lab", args: []string{"claude"}},
	)
	for pid, name := range map[int]string{500: "lab", 501: ""} {
		dir := filepath.Join(contour, "sessions")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/srv/proj/lab","procStart":"1000","kind":"interactive","name":%q}`,
			pid, id, name)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for pid, want := range map[int]string{500: "lab", 501: "lab", 502: "lab", 503: "lab", 504: ""} {
		got, err := Where(pid)
		if err != nil || got.Name != want || got.Place != (mcp.Place{ConfigDir: contour, Dir: "/srv/proj/lab"}) {
			t.Errorf("process %d: %+v %v, meant the name %q", pid, got, err, want)
		}
	}
}

func TestRunAddsRegistryPermissionsOnlyForPanelProjects(t *testing.T) {
	stubToolServer(t)
	for _, writer := range []string{"cctm", "panel"} {
		t.Run(writer, func(t *testing.T) {
			dir := t.TempDir()
			panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/plugins/agent/tools" {
					_, _ = w.Write([]byte(`{"tools":[]}`))
					return
				}
				var in struct {
					CWD       string `json:"cwd"`
					Operation string `json:"operation"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
				}
				if in.CWD != dir || in.Operation != "project" {
					t.Errorf("permission scope: %+v", in)
				}
				fmt.Fprintf(w, `{"project":{"writer":%q}}`, writer)
			}))
			t.Cleanup(panel.Close)
			t.Setenv("AACP_PANEL_URL", panel.URL)
			proc := fakeProc(t, fproc{pid: 100, comm: "konsole", args: []string{"konsole"}})
			log := fakeTmuxLauncher(t, proc, "aacpanel", 200, 4242)
			fakeWindow(t)
			machineClaude(t)
			if _, err := Run(t.Context(), Spec{Dir: dir, Session: "aacpanel"}); err != nil {
				t.Fatal(err)
			}
			said := string(readFile(t, log))
			for _, tool := range []string{"task_list", "task_show", "task_create", "task_update", "handoff_write", "handoff_read"} {
				if strings.Contains(said, "mcp__aacpanel__"+tool) != (writer == "panel") {
					t.Fatalf("%s permission under %s: %s", tool, writer, said)
				}
			}
		})
	}
}

func TestRunPassesPluginAllowAndAskPoliciesForTmuxAndStream(t *testing.T) {
	stubToolServer(t)
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"cctm"}}`))
		case "/api/plugins/agent/tools":
			_, _ = w.Write([]byte(`{"tools":[{"name":"gh_acme__view_prs","policy":"allow"},{"name":"gh_acme__rerun_ci","policy":"ask"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv("AACP_PANEL_URL", panel.URL)

	dir := t.TempDir()
	// tmux launch passes allow in --allowedTools and ask in --settings.
	proc := fakeProc(t, fproc{pid: 100, comm: "konsole", args: []string{"konsole"}})
	log := fakeTmuxLauncher(t, proc, "aacpanel", 200, 4242)
	fakeWindow(t)
	machineClaude(t)
	if _, err := Run(t.Context(), Spec{Dir: dir, Session: "aacpanel"}); err != nil {
		t.Fatal(err)
	}
	said := string(readFile(t, log))
	if !strings.Contains(said, "mcp__aacpanel__gh_acme__view_prs") {
		t.Fatalf("tmux launch missing allowed plugin tool: %s", said)
	}
	if !strings.Contains(said, `--settings {"permissions":{"ask":["mcp__aacpanel__gh_acme__rerun_ci"]}}`) {
		t.Fatalf("tmux launch missing --settings ask rule: %s", said)
	}

	// stream launch passes allow in --allowedTools and omits --settings (holder hook checks live policy).
	shortRuntime(t)
	proc2 := fakeProc(t)
	specPath := fakeHolder(t, "sleep 5")
	machineClaude(t)
	playHolder(t, proc2, specPath)
	if _, err := Run(t.Context(), Spec{Dir: dir, Session: "demo", Launch: json.RawMessage(`{"transport":"stream"}`)}); err != nil {
		t.Fatal(err)
	}
	var spec stream.Spec
	if err := json.Unmarshal(readFile(t, specPath), &spec); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(spec.Argv, "mcp__aacpanel__gh_acme__view_prs") {
		t.Fatalf("stream launch missing allowed plugin tool: %v", spec.Argv)
	}
	if slices.Contains(spec.Argv, "--settings") {
		t.Fatalf("stream launch must not pin --settings (live PreToolUse hook handles ask): %v", spec.Argv)
	}
}
