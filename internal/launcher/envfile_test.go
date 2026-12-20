package launcher

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain gives the run a runtime directory and a home of its own. The
// launcher reads the account a session starts in — its .claude.json in
// CLAUDE_CONFIG_DIR or else in HOME, the registry of contours in the home —
// and the stream keeps its files under XDG_STATE_HOME. Against the machine's,
// a test reads what this machine's account says — claude in Chrome by default
// puts --chrome into every argv a test compares — and writes where live
// holders keep theirs. make test substitutes the home too, but a run of this
// package alone does not, and neither touches CLAUDE_CONFIG_DIR a session of a
// contour carries.
//
// The runtime directory is the run's directory itself: a socket path under it
// is near the 108 bytes a unix socket takes, and one level more puts it over.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "aacpanel-launcher-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "the directory for this run was not created:", err)
		os.Exit(1)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "the home of this run was not created:", err)
		os.Exit(1)
	}
	os.Setenv("XDG_RUNTIME_DIR", dir)
	os.Setenv("HOME", home)
	for name, sub := range map[string]string{
		"XDG_CONFIG_HOME": ".config", "XDG_DATA_HOME": ".local/share",
		"XDG_STATE_HOME": ".local/state", "XDG_CACHE_HOME": ".cache",
	} {
		os.Setenv(name, filepath.Join(home, sub))
	}
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	// The fake tmux, codex and agy processes in this package answer immediately
	// or never, so polling every 10ms and watching codex for 80ms keeps the
	// same state transitions and checks without sitting out production waits.
	// startWait and agyStartWait stay whole because several tests assert that
	// a fast path finishes well before half of them.
	startPoll = 10 * time.Millisecond
	codexGrace = 80 * time.Millisecond
	agyTmuxPoll = 10 * time.Millisecond
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// envChain is what a start through the file of the environment showed: the
// environment claude got, its arguments and the command line of its process,
// and every command the shell reading the file ran, as its trace says.
type envChain struct {
	env                map[string]string
	argv, trace, warns []string
	cmdline, stub      string
}

// runEnvChain starts a stub of claude the way a pane does — env -i sh, the
// file, claude and its arguments — with the shell tracing what it runs.
func runEnvChain(t *testing.T, vars, args []string) envChain {
	t.Helper()
	drop, warns, err := writeSessionEnv(vars)
	if err != nil {
		t.Fatal(err)
	}
	defer drop.remove()

	work := t.TempDir()
	envOut := filepath.Join(work, "environment")
	argvOut := filepath.Join(work, "arguments")
	cmdlineOut := filepath.Join(work, "cmdline")
	stub := filepath.Join(work, "claude")
	body := "#!/bin/sh\ncat /proc/$$/environ > " + envOut + "\nprintf '%s\\0' \"$@\" > " + argvOut +
		"\ncat /proc/$$/cmdline > " + cmdlineOut + "\n"
	if err := os.WriteFile(stub, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	var trace strings.Builder
	cmd := exec.Command("env", append([]string{"-i", "sh", "-x", drop.path, stub}, args...)...)
	cmd.Stderr = &trace
	if out, err := cmd.Output(); err != nil {
		t.Fatalf("the start chain did not work: %v: %s%s", err, out, trace.String())
	}
	if _, err := os.Stat(drop.path); err == nil {
		t.Error("the environment file was left behind — any process of the owner can read it")
	}

	got := envChain{env: map[string]string{}, warns: warns, cmdline: string(readFile(t, cmdlineOut)), stub: stub}
	for _, kv := range strings.Split(strings.TrimSuffix(string(readFile(t, envOut)), "\x00"), "\x00") {
		if name, value, ok := strings.Cut(kv, "="); ok {
			got.env[name] = value
		}
	}
	got.argv = strings.Split(strings.TrimSuffix(string(readFile(t, argvOut)), "\x00"), "\x00")
	for _, line := range strings.Split(trace.String(), "\n") {
		if strings.HasPrefix(line, "+ ") {
			got.trace = append(got.trace, strings.TrimPrefix(line, "+ "))
		}
	}
	return got
}

// The session gets the list of the launch and nothing else, values of any
// shape whole; the file sets them by builtins, and the one program it runs is
// claude, with its own arguments: no process on the way carries a value in
// its argv, where every user of the host reads it.
func TestSessionEnvArrivesThroughFileNotArgv(t *testing.T) {
	work := t.TempDir()
	vars := []string{
		"HOME=" + work,
		"TERM=xterm-256color",
		"CLAUDE_PROFILE=acme",
		"CLAUDE_CONFIG_DIR=" + work + "/.claude-contours/acme",
		"GITLAB_TOKEN=gl'itch $(id) `whoami` \"quotes\" \\ end $HOME",
		"MULTI=first\nsecond",
		"SPACED=two words",
		"EMPTY=",
	}
	args := []string{"-n", "probe", "--model", "opus"}
	got := runEnvChain(t, vars, args)
	if len(got.warns) != 0 {
		t.Errorf("an honest environment drew complaints: %v", got.warns)
	}

	want := map[string]string{}
	for _, kv := range vars {
		name, value, _ := strings.Cut(kv, "=")
		want[name] = value
	}
	for name, value := range want {
		if have, ok := got.env[name]; !ok {
			t.Errorf("variable %s did not reach the session at all", name)
		} else if have != value {
			t.Errorf("variable %s arrived as %q, while it was set to %q", name, have, value)
		}
	}
	for name := range got.env {
		if _, ok := want[name]; !ok {
			t.Errorf("variable %s reached the session from outside its list", name)
		}
	}

	if !slices.Equal(got.argv, args) {
		t.Errorf("claude got the arguments %q, want %q", got.argv, args)
	}
	for _, kv := range vars {
		_, value, _ := strings.Cut(kv, "=")
		if len(value) > 4 && strings.Contains(got.cmdline, value) {
			t.Errorf("the command line of claude carries a value: %q", got.cmdline)
		}
	}
	var ran []string
	for _, line := range got.trace {
		word, _, _ := strings.Cut(line, " ")
		switch word {
		case "rm", "export", "unset":
		case "exec":
			ran = append(ran, line)
		default:
			t.Errorf("the file ran %q: a program started with the values in its argv", word)
		}
	}
	if want := "exec " + strings.Join(append([]string{got.stub}, args...), " "); len(ran) != 1 || ran[0] != want {
		t.Errorf("the file went on with %q, meant claude and its arguments alone", ran)
	}
}

// PWD the shell exports of its own goes, and one in the list of the launch
// arrives as the list says. A name no shell exports is dropped by name — the
// shell would die on it with the session unstarted — and its neighbours
// arrive.
func TestSessionEnvKeepsTheShellOutOfIt(t *testing.T) {
	got := runEnvChain(t, []string{"GOOD=yes", "BASH_FUNC_greet%%=() {  echo hi\n}", "A-B=1", "1X=1"}, nil)
	if _, ok := got.env["PWD"]; ok {
		t.Errorf("the session got PWD=%q, which its list has none of", got.env["PWD"])
	}
	if got.env["GOOD"] != "yes" || len(got.env) != 1 {
		t.Errorf("the session got %v, meant GOOD alone", got.env)
	}
	if len(got.warns) != 3 || !strings.Contains(strings.Join(got.warns, "\n"), "BASH_FUNC_greet%%") {
		t.Errorf("complaints %q — a variable was dropped silently", got.warns)
	}

	there := runEnvChain(t, []string{"PWD=/srv/elsewhere", "GOOD=yes"}, nil)
	if there.env["PWD"] != "/srv/elsewhere" {
		t.Errorf("PWD of the list arrived as %q", there.env["PWD"])
	}
}

func TestSessionEnvFileIsPrivate(t *testing.T) {
	drop, _, err := writeSessionEnv([]string{"FOO=bar"})
	if err != nil {
		t.Fatal(err)
	}
	defer drop.remove()

	file, err := os.Stat(drop.path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := file.Mode().Perm(); mode != 0o600 {
		t.Errorf("the environment file is %v, want 0600", mode)
	}
	dir, err := os.Stat(drop.dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := dir.Mode().Perm(); mode != 0o700 {
		t.Errorf("the environment directory is %v, want 0700", mode)
	}
}

// The executor tells a tmux session the launcher started by the command tmux
// keeps for its pane, and kills only such a session with its claude: the
// command the launcher starts a pane with is known for one, and nothing a
// person starts by hand is.
func TestLaunchedKnowsThePaneOfALaunchAndNothingElse(t *testing.T) {
	drop, _, err := writeSessionEnv([]string{"FOO=bar"})
	if err != nil {
		t.Fatal(err)
	}
	defer drop.remove()

	var words []string
	for _, w := range sessionCommand(drop.path, "/usr/bin/claude", []string{"-n", "probe", "--mcp-config", `{"a": 1}`}) {
		if strings.ContainsAny(w, ` "`) {
			w = `"` + strings.ReplaceAll(w, `"`, `\"`) + `"`
		}
		words = append(words, w)
	}
	if kept := strings.Join(words, " "); !Launched(kept) {
		t.Errorf("the pane of a launch, kept by tmux as %q, is not known for one", kept)
	}
	for _, hand := range []string{
		"", "bash", "/bin/sh", "claude -n work",
		"env -i sh /tmp/env.sh /usr/bin/claude",
		"env -i sh /tmp/scripts/env.sh /usr/bin/claude",
		"env sh " + drop.path + " /usr/bin/claude",
		"env -i sh " + drop.path,
	} {
		if Launched(hand) {
			t.Errorf("a pane started with %q is taken for one the launcher started", hand)
		}
	}
}

func TestSessionEnvNamesTheVariableItDropped(t *testing.T) {
	drop, warns, err := writeSessionEnv([]string{"GOOD=yes", "GITLAB_TOKEN=beg\x00in"})
	if err != nil {
		t.Fatal(err)
	}
	defer drop.remove()

	if len(warns) != 1 || !strings.Contains(warns[0], "GITLAB_TOKEN") {
		t.Errorf("complaints %q — the variable was dropped silently, and that is found out inside another account", warns)
	}
	body := string(readFile(t, drop.path))
	if strings.Contains(body, "beg") {
		t.Errorf("the truncated value reached the session anyway: %s", body)
	}
	if !strings.Contains(body, "'GOOD=yes'") {
		t.Errorf("a neighbour in the list vanished together with the dropped variable: %s", body)
	}
}

func TestSessionEnvNeverGoesThroughTmuxArgv(t *testing.T) {
	proc := fakeProc(t, fproc{pid: 10, comm: "plasmashell", env: []string{"DISPLAY=:10"}})
	tmuxLog := fakeTmuxLauncher(t, proc, "aacpanel", 200, 4242)
	fakeWindow(t)
	t.Setenv("DISPLAY", ":10")
	machineClaude(t)

	const secret = "s3cr3t-from-the-map"
	if _, err := Run(context.Background(), Spec{
		Dir: t.TempDir(), Session: "aacpanel",
		Launch: json.RawMessage(`{"env":{"GITLAB_TOKEN":"` + secret + `"}}`),
	}); err != nil {
		t.Fatal(err)
	}

	if said := string(readFile(t, tmuxLog)); strings.Contains(said, secret) {
		t.Errorf("the secret from the map went into the tmux arguments — the server keeps them and shows them to anyone: %s", said)
	}
	if said := string(readFile(t, envLog(tmuxLog))); !strings.Contains(said, secret) {
		t.Errorf("the secret was hidden at the price of never reaching the session: %s", said)
	}
}

func TestRunTakesTheEnvFileAway(t *testing.T) {
	proc := fakeProc(t, fproc{pid: 10, comm: "plasmashell", env: []string{"DISPLAY=:10"}})
	tmuxLog := fakeTmuxLauncher(t, proc, "aacpanel", 200, 4242)
	fakeWindow(t)
	t.Setenv("DISPLAY", ":10")
	machineClaude(t)

	if _, err := Run(context.Background(), Spec{Dir: t.TempDir(), Session: "aacpanel"}); err != nil {
		t.Fatal(err)
	}

	path := envFileFromArgv(t, string(readFile(t, tmuxLog)))
	if _, err := os.Stat(path); err == nil {
		t.Errorf("the session environment was left in %s — the same leak, only on disk", path)
	}
	if _, err := os.Stat(filepath.Dir(path)); err == nil {
		t.Errorf("directory %s was left behind — in a month there will be one per start", filepath.Dir(path))
	}
}

func envFileFromArgv(t *testing.T, argv string) string {
	t.Helper()
	fields := strings.Fields(argv)
	for i, f := range fields {
		if f == "sh" && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	t.Fatalf("the tmux arguments carry no environment file: %s", argv)
	return ""
}
