package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	"aacpanel/internal/contourrules"
	"aacpanel/internal/hook"
	"aacpanel/internal/mcp"
	"aacpanel/internal/toolset"
)

func TestMain(m *testing.M) {
	_ = os.Setenv("AACP_PANEL_URL", "http://127.0.0.1:1")
	if os.Getenv("AACP_TEST_HOOK") == "1" {
		main()
	}
	if os.Getenv("AACP_TEST_CCTM") == "1" {
		_ = os.Setenv("AACP_PANEL_URL", os.Getenv("AACP_TEST_CCTM_PANEL"))
		os.Args[0] = "cctm"
		main()
	}
	os.Exit(m.Run())
}

// fakeClaude puts a live claude process into a fake /proc, with the file it
// keeps of itself in its config directory: a session named name in
// /srv/proj/lab.
func fakeClaude(t *testing.T, proc, config string, pid int, start, id, name string) {
	t.Helper()
	fakeClaudeIn(t, proc, config, pid, start, id, name, "/srv/proj/lab")
}

// fakeClaudeIn is fakeClaude working in cwd.
func fakeClaudeIn(t *testing.T, proc, config string, pid int, start, id, name, cwd string) {
	t.Helper()
	dir := filepath.Join(proc, fmt.Sprint(pid))
	fields := append([]string{"S", "1"}, strings.Split(strings.Repeat("0 ", 17), " ")[:17]...)
	for name, body := range map[string]string{
		"stat":    fmt.Sprintf("%d (claude) %s %s\n", pid, strings.Join(fields, " "), start),
		"environ": "HOME=/home/u\x00CLAUDE_CONFIG_DIR=" + config + "\x00",
		"comm":    "claude\n",
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(config, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	session := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":%q,"procStart":%q,"kind":"interactive","name":%q}`,
		pid, id, cwd, start, name)
	if err := os.WriteFile(filepath.Join(config, "sessions", fmt.Sprintf("%d.json", pid)), []byte(session), 0o644); err != nil {
		t.Fatal(err)
	}
}

// talk runs the MCP server for one claude over the lines given and returns
// its replies.
func talk(t *testing.T, parent int, lines ...string) []map[string]any {
	t.Helper()
	var out strings.Builder
	if code := runMCP(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, parent); code != 0 {
		t.Fatalf("the MCP server ended with %d", code)
	}
	var replies []map[string]any
	scan := bufio.NewScanner(strings.NewReader(out.String()))
	for scan.Scan() {
		var m map[string]any
		if err := json.Unmarshal(scan.Bytes(), &m); err != nil {
			t.Fatalf("the server wrote %q", scan.Text())
		}
		replies = append(replies, m)
	}
	return replies
}

const handshake = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-code","version":"2.1.283"}}}`

// Without standing, the handshake carries only the lead; guidance arrives
// through the session's start hook.
const noChecklist = "The person follows this session in the panel, on phone and desk. A blocking question: " +
	"AskUserQuestion; a phone call: notify; a file to show: file_send; a long read with questions: brief_publish; a credential: secret_ask; " +
	"a task for their hands: request; another session: send_to_session; a command to watch: observer_start; " +
	"a time to return: alarm_set."

func TestTheHookCommandDeliversTheCompiledGuideWithoutThePanel(t *testing.T) {
	t.Setenv("AACP_HOSTCFG", filepath.Join(t.TempDir(), "host.env"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, home := range []string{"", "/home/u/.codex"} {
		cmd := exec.CommandContext(t.Context(), self, "hook", "task-context")
		cmd.Env = append(os.Environ(), "AACP_TEST_HOOK=1", hook.CodexHomeEnv+"="+home)
		cmd.Stdin = strings.NewReader(`{"cwd":"/srv/proj","source":"startup","session_id":"conversation"}`)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hook command: %v, %s", err, out)
		}
		if home != "" {
			if len(out) != 0 {
				t.Fatalf("the hook command gave codex a guide: %s", out)
			}
			continue
		}
		var reply struct {
			Output struct {
				Event   string `json:"hookEventName"`
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out, &reply); err != nil || reply.Output.Event != "SessionStart" || reply.Output.Context != "## Panel tools\n\n"+toolset.Guide(false) {
			t.Fatalf("the hook command lost the compiled guide: %s (%v)", out, err)
		}
	}
}

// Both flags start the one server: the launcher writes -mcp into the MCP
// configuration of a session, and a live session whose configuration names
// -plan starts the same server when it reconnects to it.
func TestThePlanAndMCPFlagsStartOneServer(t *testing.T) {
	if mcp.Flag != "-mcp" {
		t.Errorf("the launcher writes %s", mcp.Flag)
	}
	for _, args := range [][]string{{"-mcp"}, {"-plan"}, {"-plan", "-mcp"}, {}} {
		set := flag.NewFlagSet("aacpanel-exec", flag.ContinueOnError)
		on := mcpFlags(set)
		if err := set.Parse(args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if *on != (len(args) > 0) {
			t.Errorf("%v start the server: %v", args, *on)
		}
	}
}

// The server as a session runs it: claude starts the executor with the flag
// of its configuration, shakes hands and calls the checklist tool, and the
// checklist lands under the session of the claude that is the server's parent
// — the config directory it keeps the file of itself in, and the directory
// and the name that file names. The session started again under its name,
// another process in another conversation, is told of the checklist at its
// handshake; another session of the directory is told of none.
func TestTheServerKeepsTheChecklistOfItsParentsSession(t *testing.T) {
	const (
		first     = "9e3f0a4b-5c6d-4e7f-8a9b-0c1d2e3f4a5b"
		restarted = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
		beside    = "1b2c3d4e-5f6a-4b7c-8d9e-0f1a2b3c4d5e"
	)
	proc, config, state := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("AACP_PROC", proc)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("AACP_CLAUDE_HOME", filepath.Join(t.TempDir(), "no-contour"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fakeClaude(t, proc, config, 4242, "5555", first, "lab")

	replies := talk(t, 4242, handshake,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"checklist","arguments":{"items":[{"text":"read the code","status":"done"},{"text":"write the tests","status":"active"}]}}}`,
	)
	if len(replies) != 2 {
		t.Fatalf("meant two replies, one to the handshake and one to the call: %v", replies)
	}
	hello, _ := replies[0]["result"].(map[string]any)
	told, _ := hello["instructions"].(string)
	if told != noChecklist {
		t.Errorf("a place with no checklist was told otherwise: %v", replies[0])
	}
	if res, _ := replies[1]["result"].(map[string]any); res == nil || res["isError"] != nil {
		t.Fatalf("the call answered %v", replies[1])
	}

	lab := mcp.Place{ConfigDir: config, Dir: "/srv/proj/lab"}
	got := checklist.Read(filepath.Join(state, "aacpanel", "checklists"), lab, "lab")
	if got == nil || got.PID != 4242 || got.SessionID != first || len(got.Items) != 2 || got.Items[1].Status != checklist.Active {
		t.Fatalf("the checklist on disk is %+v", got)
	}

	fakeClaude(t, proc, config, 6262, "8888", beside, "lab-review")
	replies = talk(t, 6262, handshake)
	res, _ := replies[0]["result"].(map[string]any)
	said, _ := res["instructions"].(string)
	if said != noChecklist {
		t.Errorf("another session of the directory was told of the checklist of this one: %q", said)
	}

	fakeClaude(t, proc, config, 5151, "7777", restarted, "lab")
	replies = talk(t, 5151, handshake)
	res, _ = replies[0]["result"].(map[string]any)
	said, _ = res["instructions"].(string)
	if !strings.HasPrefix(said, noChecklist+"\nThis session already has a checklist") ||
		!strings.Contains(said, "1 of 2 steps finished, the current step: “write the tests”") {
		t.Errorf("the session started again under its name was not told of its checklist: %q", said)
	}
}

// The server as a session runs it keeps the role the session sets with the
// role tool, and the session started again under its name — another process
// in another conversation, gone into a worktree of its repository — is told
// the role at its handshake, before its first word. Another session of the
// repository is told none.
func TestTheServerTellsTheSessionItsRole(t *testing.T) {
	const (
		first     = "9e3f0a4b-5c6d-4e7f-8a9b-0c1d2e3f4a5b"
		restarted = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
		beside    = "1b2c3d4e-5f6a-4b7c-8d9e-0f1a2b3c4d5e"
	)
	proc, config, state, root := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("AACP_PROC", proc)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("AACP_CLAUDE_HOME", filepath.Join(t.TempDir(), "no-contour"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	lab, worktree := filepath.Join(root, "lab"), filepath.Join(root, "lab-fix")
	gitdir := filepath.Join(lab, ".git", "worktrees", "lab-fix")
	for _, dir := range []string{gitdir, worktree} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(lab, ".git", "HEAD"): "ref: refs/heads/main\n",
		filepath.Join(gitdir, "commondir"): "../..\n",
		filepath.Join(worktree, ".git"):    "gitdir: " + gitdir + "\n",
		filepath.Join(gitdir, "HEAD"):      "ref: refs/heads/fix\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	told := func(replies []map[string]any) string {
		res, _ := replies[0]["result"].(map[string]any)
		said, _ := res["instructions"].(string)
		return said
	}

	fakeClaudeIn(t, proc, config, 4242, "5555", first, "lab", lab)
	replies := talk(t, 4242, handshake,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"role","arguments":{"role":"the lead of the db split"}}}`,
	)
	if len(replies) != 2 {
		t.Fatalf("meant two replies, one to the handshake and one to the call: %v", replies)
	}
	if said := told(replies); strings.Contains(said, "This session's role") {
		t.Errorf("a session with no role was told one: %q", said)
	}
	if res, _ := replies[1]["result"].(map[string]any); res == nil || res["isError"] != nil {
		t.Fatalf("the call answered %v", replies[1])
	}

	fakeClaudeIn(t, proc, config, 5151, "7777", restarted, "lab", worktree)
	if said := told(talk(t, 5151, handshake)); !strings.Contains(said, "This session's role, set by itself: “the lead of the db split”") {
		t.Errorf("the session started again in a worktree was not told its role: %q", said)
	}
	fakeClaudeIn(t, proc, config, 6262, "8888", beside, "lab-review", lab)
	if said := told(talk(t, 6262, handshake)); strings.Contains(said, "This session's role") {
		t.Errorf("another session of the repository was told the role of this one: %q", said)
	}
}

// fakeCodex puts a live codex into a fake /proc: a daemon holding the locks
// of the threads given, under home.
func fakeCodex(t *testing.T, proc, home string, pid int, threads ...string) {
	t.Helper()
	dir := filepath.Join(proc, fmt.Sprint(pid))
	if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte("codex\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, thread := range threads {
		lock := filepath.Join(home, "thread-writer-locks", thread+".lock")
		if err := os.Symlink(lock, filepath.Join(dir, "fd", fmt.Sprint(20+i))); err != nil {
			t.Fatal(err)
		}
	}
}

// The server under codex serves one codex thread a call: the one the call
// names in its _meta, held by the codex that started the server. It offers the
// tools of a thread; a letter goes from that thread, with its Codex home and
// the directory
// codex started the server in, and a checklist is kept as the thread's; a
// call that names no thread, or one the codex does not hold, sends nothing and
// keeps nothing.
func TestTheServerUnderCodexWritesFromTheThreadTheCallNames(t *testing.T) {
	const (
		first  = "019a1f00-0000-7000-8000-00000000aaaa"
		second = "019a1f00-0000-7000-8000-00000000bbbb"
		stray  = "019a1f00-0000-7000-8000-00000000cccc"
	)
	proc, home, dir, state := t.TempDir(), filepath.Join(t.TempDir(), ".codex"), t.TempDir(), t.TempDir()
	t.Setenv("AACP_PROC", proc)
	t.Setenv("XDG_STATE_HOME", state)
	t.Chdir(dir)
	fakeCodex(t, proc, home, 800, first, second)
	var asked []map[string]any
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tasks/registry" {
			_, _ = w.Write([]byte(`{"project":{"writer":"cctm"}}`))
			return
		}
		if r.URL.Path == "/api/briefs" {
			_, _ = w.Write([]byte(`{"briefs":[]}`))
			return
		}
		if r.URL.Path == "/api/contour-rules/session" {
			_, _ = w.Write([]byte(`{"rules":[]}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body)
		_, _ = w.Write([]byte(`{"ok":true,"detail":"a letter from codex-0000bbbb to lab"}`))
	}))
	t.Cleanup(panel.Close)
	t.Setenv("AACP_PANEL_URL", panel.URL)

	steps := `{"items":[{"text":"read the code","status":"done"},{"text":"write the tests","status":"active"}]}`
	replies := talk(t, 800, handshake,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_to_session","arguments":{"to":"lab","text":"done"},`+
			`"_meta":{"threadId":"`+second+`","callId":"call_1"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"send_to_session","arguments":{"to":"lab","text":"done"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"checklist","arguments":`+steps+`,`+
			`"_meta":{"threadId":"`+second+`","callId":"call_2"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"checklist","arguments":`+steps+`}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"checklist","arguments":`+steps+`,`+
			`"_meta":{"threadId":"`+stray+`"}}}`,
	)
	if len(replies) != 7 {
		t.Fatalf("meant seven replies: %v", replies)
	}
	list, _ := replies[1]["result"].(map[string]any)
	tools, _ := list["tools"].([]any)
	var offered []string
	for _, tool := range tools {
		offered = append(offered, tool.(map[string]any)["name"].(string))
	}
	if want := []string{"checklist", "role", "contour_rules", "brief_publish", "brief_delete", "notify", "file_send", "secret_ask", "request", "session_restart", "session_convert", "session_move", "session_ready", "session_close", "crew_status", "session_answer", "session_open",
		"send_to_session", "observer_start", "observer_list", "observer_stop", "observer_tail", "alarm_set", "alarm_list",
		"alarm_cancel"}; !slices.Equal(offered, want) {
		t.Errorf("codex was offered %v", offered)
	}
	if res, _ := replies[2]["result"].(map[string]any); res == nil || res["isError"] != nil {
		t.Fatalf("the letter answered %v", replies[2])
	}
	for _, at := range []int{3, 5, 6} {
		if res, _ := replies[at]["result"].(map[string]any); res == nil || res["isError"] != true {
			t.Errorf("a call of no thread the codex holds answered %v", replies[at])
		}
	}
	if res, _ := replies[4]["result"].(map[string]any); res == nil || res["isError"] != nil {
		t.Fatalf("the checklist answered %v", replies[4])
	}
	kept := filepath.Join(state, "aacpanel", "checklists")
	got := checklist.ReadThread(kept, second)
	if got == nil || got.PID != 800 || got.ConfigDir != home || got.Dir != dir || got.Name != "codex-0000bbbb" ||
		len(got.Items) != 2 || got.Items[1].Status != checklist.Active {
		t.Fatalf("the checklist of the thread is %+v", got)
	}
	if entries, _ := os.ReadDir(kept); len(entries) != 1 {
		t.Errorf("the calls kept %v", entries)
	}
	if len(asked) != 1 {
		t.Fatalf("the panel was asked %v", asked)
	}
	params, _ := asked[0]["params"].(map[string]any)
	sender, _ := params["fromCodex"].(map[string]any)
	if params["from"] != second || sender["home"] != home || sender["dir"] != dir {
		t.Errorf("the letter went as %v", asked[0])
	}
}

// The close the server under a claude asks for names the conversation of that
// claude, and the one under codex the thread the call names, held by the codex
// that started the server: never a session of the model's choosing. A call of
// a thread the codex does not hold, of no thread, or one that names a session
// to close closes nothing and reaches no panel.
func TestTheServerClosesOnlyTheSessionItServes(t *testing.T) {
	const (
		conversation = "9e3f0a4b-5c6d-4e7f-8a9b-0c1d2e3f4a5b"
		thread       = "019a1f00-0000-7000-8000-00000000aaaa"
		stray        = "019a1f00-0000-7000-8000-00000000cccc"
	)
	proc, config, home, dir := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), ".codex"), t.TempDir()
	t.Setenv("AACP_PROC", proc)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_STATE_DIR", t.TempDir())
	t.Setenv("AACP_CLAUDE_HOME", filepath.Join(t.TempDir(), "no-contour"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Chdir(dir)
	fakeClaude(t, proc, config, 4242, "5555", conversation, "lab")
	fakeCodex(t, proc, home, 800, thread)
	var asked []map[string]any
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tasks/registry" {
			_, _ = w.Write([]byte(`{"project":{"writer":"cctm"}}`))
			return
		}
		if r.URL.Path == "/api/briefs" {
			_, _ = w.Write([]byte(`{"briefs":[]}`))
			return
		}
		if r.URL.Path == "/api/contour-rules/session" {
			_, _ = w.Write([]byte(`{"rules":[]}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body)
		_, _ = w.Write([]byte(`{"ok":true,"detail":"session closed gracefully, the transcript is complete"}`))
	}))
	t.Cleanup(panel.Close)
	t.Setenv("AACP_PANEL_URL", panel.URL)

	closeAs := func(id int, args, meta string) string {
		line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"session_close","arguments":%s`,
			id, args)
		if meta != "" {
			line += `,"_meta":` + meta
		}
		return line + "}}"
	}
	byClaude := talk(t, 4242, handshake, closeAs(2, `{}`, ""), closeAs(3, `{"session":"shop"}`, ""))
	byCodex := talk(t, 800, handshake,
		closeAs(2, `{}`, `{"threadId":"`+thread+`","callId":"call_1"}`),
		closeAs(3, `{}`, `{"threadId":"`+stray+`"}`),
		closeAs(4, `{}`, ""),
	)
	if len(byClaude) != 3 || len(byCodex) != 4 {
		t.Fatalf("meant a reply to the handshake and one a call: %v %v", byClaude, byCodex)
	}
	for name, reply := range map[string]map[string]any{"the claude": byClaude[1], "the thread": byCodex[1]} {
		if res, _ := reply["result"].(map[string]any); res == nil || res["isError"] != nil {
			t.Errorf("the close of %s answered %v", name, reply)
		}
	}
	for _, reply := range []map[string]any{byClaude[2], byCodex[2], byCodex[3]} {
		if res, _ := reply["result"].(map[string]any); res == nil || res["isError"] != true {
			t.Errorf("a close of no session the server serves answered %v", reply)
		}
	}
	if len(asked) != 2 {
		t.Fatalf("the panel was asked %v", asked)
	}
	for i, want := range []string{conversation, thread} {
		params, _ := asked[i]["params"].(map[string]any)
		if asked[i]["kind"] != "session.close" || asked[i]["target"] != "" || len(params) != 1 ||
			params["conversation"] != want {
			t.Errorf("the panel was asked %v, meant the close of conversation %s", asked[i], want)
		}
	}
}

func fakeAgy(t *testing.T, proc, home string, pid int) {
	t.Helper()
	dir := filepath.Join(proc, fmt.Sprint(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte("agy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdline := "agy\x00--gemini-dir=" + home + "\x00acp\x00"
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTheServerUnderAgyBindsByMetaAndHonorsMCPOff(t *testing.T) {
	const conv = "44444444-5555-4666-8777-888888888888"
	proc, home, dir, state := t.TempDir(), filepath.Join(t.TempDir(), ".gemini"), t.TempDir(), t.TempDir()
	t.Setenv("AACP_PROC", proc)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Chdir(dir)
	fakeAgy(t, proc, home, 901)

	artifacts := filepath.Join(home, "antigravity-cli", "brain", conv)
	meta := fmt.Sprintf(`{"antigravity.google/conversation_id":%q,"antigravity.google/artifacts_dir":%q}`, conv, artifacts)
	steps := `{"items":[{"text":"ship release","status":"active"}]}`

	replies := talk(t, 901,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"checklist","arguments":`+steps+`,"_meta":`+meta+`}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"checklist","arguments":`+steps+`}}`,
	)
	if len(replies) != 5 {
		t.Fatalf("got %d replies, want 5: %v", len(replies), replies)
	}
	if errObj, _ := replies[0]["error"].(map[string]any); errObj == nil || errObj["code"] != float64(-32601) {
		t.Errorf("server/discover reply = %v, want -32601", replies[0])
	}
	hello, _ := replies[1]["result"].(map[string]any)
	if said, _ := hello["instructions"].(string); !strings.Contains(said, "ask_question") {
		t.Errorf("agy instructions = %q, want ask_question", said)
	}
	list, _ := replies[2]["result"].(map[string]any)
	if tools, _ := list["tools"].([]any); len(tools) == 0 {
		t.Fatalf("agy tools/list was empty")
	}
	if res, _ := replies[3]["result"].(map[string]any); res == nil || res["isError"] != nil {
		t.Fatalf("agy checklist call failed: %v", replies[3])
	}
	if res, _ := replies[4]["result"].(map[string]any); res == nil || res["isError"] != true {
		t.Fatalf("agy checklist call without _meta succeeded: %v", replies[4])
	}
	kept := checklist.Read(filepath.Join(state, "aacpanel", "checklists"), mcp.Place{ConfigDir: home, Dir: dir}, "")
	if kept == nil || kept.SessionID != conv || kept.PID != 901 {
		t.Fatalf("agy checklist on disk = %+v", kept)
	}

	// AACP_MCP_OFF=1 disables all panel tools cleanly without breaking the handshake.
	t.Setenv(agy.MCPOffEnv, "1")
	offReplies := talk(t, 901,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"checklist","arguments":`+steps+`,"_meta":`+meta+`}}`,
	)
	if len(offReplies) != 3 {
		t.Fatalf("AACP_MCP_OFF replies = %v", offReplies)
	}
	offList, _ := offReplies[1]["result"].(map[string]any)
	if tools, _ := offList["tools"].([]any); len(tools) != 0 {
		t.Errorf("AACP_MCP_OFF=1 exposed tools: %v", tools)
	}
	if offReplies[2]["error"] == nil {
		t.Errorf("AACP_MCP_OFF=1 allowed checklist call: %v", offReplies[2])
	}
}

func TestTheCodexServerDeliversContourRulesAtHandshake(t *testing.T) {
	proc, dir, state := t.TempDir(), t.TempDir(), t.TempDir()
	codexHome := filepath.Join(t.TempDir(), ".codex-work")
	t.Setenv("AACP_PROC", proc)
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("AACP_HOSTCFG", filepath.Join(t.TempDir(), "host.env"))
	t.Chdir(dir)
	fakeCodex(t, proc, codexHome, 800, "019a1f00-0000-7000-8000-00000000aaaa")
	if err := os.WriteFile(filepath.Join(proc, "800", "environ"), []byte("HOME=/home/u\x00CODEX_HOME="+codexHome+"\x00"), 0o644); err != nil {
		t.Fatal(err)
	}

	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"files"}}`))
		case "/api/contour-rules/session":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["agent"] != "codex" || body["codexHome"] != codexHome {
				t.Errorf("unexpected Codex lookup from runMCP: %v", body)
			}
			_, _ = w.Write([]byte(`{"contourId":2,"contour":"work","hash":"h1","rules":["Follow work rules."]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv("AACP_PANEL_URL", panel.URL)

	replies := talk(t, 800, handshake)
	if len(replies) != 1 {
		t.Fatalf("expected 1 reply, got %d: %v", len(replies), replies)
	}
	res, _ := replies[0]["result"].(map[string]any)
	said, _ := res["instructions"].(string)
	if !strings.Contains(said, "## Contour rules (work)") || !strings.Contains(said, "1. Follow work rules.") {
		t.Fatalf("Codex runMCP initialize missed contour rules:\n%s", said)
	}
	// Note: macOS/Linux clean cwd matches os.Getwd(), so check marker exists.
	wd, _ := os.Getwd()
	if _, err := os.Stat(contourrules.CodexMCPPath(state, codexHome, wd)); err != nil {
		t.Errorf("Codex MCP delivery marker missing: %v", err)
	}
}
