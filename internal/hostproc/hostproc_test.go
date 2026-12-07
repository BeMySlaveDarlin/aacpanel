package hostproc

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/hostproc/hostproctest"
	"aacpanel/internal/seen"
)

// process lays out a process under root as /proc shows it: a stat line with
// its start, and its environment and working directory where given.
func process(t *testing.T, root string, pid int, start string, env []string, cwd string) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fields := append([]string{"S", "1"}, slices.Repeat([]string{"0"}, 17)...)
	stat := fmt.Sprintf("%d (claude) %s %s\n", pid, strings.Join(fields, " "), start)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	if env != nil {
		if err := os.WriteFile(filepath.Join(dir, "environ"), []byte(strings.Join(env, "\x00")+"\x00"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if cwd != "" {
		if err := os.Symlink(cwd, filepath.Join(dir, "cwd")); err != nil {
			t.Fatal(err)
		}
	}
}

func journal(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr); unanswered.Store(false) })
	return &out
}

// A reader in a user namespace of its own, which the kernel refuses the
// environment and the working directory of other processes, has the
// collector read them, naming the process by its start; a process gone is
// not asked about.
func TestAConfinedReaderAsksTheCollector(t *testing.T) {
	root := t.TempDir()
	hostproctest.Confine(t, root)
	process(t, root, 4242, "777", nil, "")
	c := hostproctest.Start(t)
	c.Env(4242, "CLAUDE_CONFIG_DIR", "/home/u/.claude-two")
	c.Cwd(4242, "/work/proj")

	if got := Getenv(root, 4242, "CLAUDE_CONFIG_DIR"); got != "/home/u/.claude-two" {
		t.Errorf("Getenv gave %q", got)
	}
	if got := Cwd(root, 4242); got != "/work/proj" {
		t.Errorf("Cwd gave %q", got)
	}
	if got := Getenv(root, 5151, "CLAUDE_CONFIG_DIR"); got != "" {
		t.Errorf("a process that is gone has %q", got)
	}
	want := []hostproctest.Ask{
		{Ask: "environ", PID: 4242, Start: "777", Name: "CLAUDE_CONFIG_DIR"},
		{Ask: "cwd", PID: 4242, Start: "777"},
	}
	if got := c.Asks(); !slices.Equal(got, want) {
		t.Errorf("the collector was asked %+v, want %+v", got, want)
	}
}

// The environment a process started with does not change: the collector is
// asked a variable of a process once, and a process that took the pid since
// is asked anew.
func TestTheCollectorIsAskedAVariableOfAProcessOnce(t *testing.T) {
	root := t.TempDir()
	hostproctest.Confine(t, root)
	process(t, root, 4243, "777", nil, "")
	c := hostproctest.Start(t)
	c.Env(4243, "CLAUDE_CONFIG_DIR", "/home/u/.claude-two")
	for range 3 {
		if got := Getenv(root, 4243, "CLAUDE_CONFIG_DIR"); got != "/home/u/.claude-two" {
			t.Fatalf("Getenv gave %q", got)
		}
	}
	if n := len(c.Asks()); n != 1 {
		t.Errorf("the collector was asked %d times", n)
	}

	if err := os.RemoveAll(filepath.Join(root, "4243")); err != nil {
		t.Fatal(err)
	}
	process(t, root, 4243, "888", nil, "")
	c.Env(4243, "CLAUDE_CONFIG_DIR", "/home/u/.claude")
	if got := Getenv(root, 4243, "CLAUDE_CONFIG_DIR"); got != "/home/u/.claude" {
		t.Errorf("a process that took the pid since has %q", got)
	}
}

// A reader in the first user namespace reads a process itself, and the
// collector is not asked.
func TestAReaderInTheFirstNamespaceReadsTheProcess(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "self", "uid_map"), []byte("         0          0 4294967295\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	process(t, root, 4242, "777", []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=/home/u/.claude"}, "/work/proj")
	c := hostproctest.Start(t)
	c.Env(4242, "CLAUDE_CONFIG_DIR", "/elsewhere")

	if got := Getenv(root, 4242, "CLAUDE_CONFIG_DIR"); got != "/home/u/.claude" {
		t.Errorf("Getenv gave %q", got)
	}
	if got := Cwd(root, 4242); got != "/work/proj" {
		t.Errorf("Cwd gave %q", got)
	}
	if asks := c.Asks(); len(asks) != 0 {
		t.Errorf("the collector was asked %+v", asks)
	}
}

// A variable a process has not is told from an environment nobody read: one
// the kernel refuses, a process gone, a collector that would not read it or
// does not answer at all.
func TestAnUnreadEnvironmentIsToldFromAVariableItHasNot(t *testing.T) {
	journal(t)
	lookup := func(root string, pid int, name string, value string, read bool) {
		t.Helper()
		if v, ok := LookupEnv(root, pid, name); v != value || ok != read {
			t.Errorf("LookupEnv(%d, %s) gave %q, %v, want %q, %v", pid, name, v, ok, value, read)
		}
	}
	first := t.TempDir()
	process(t, first, 4242, "777", []string{"HOME=/home/u"}, "")
	process(t, first, 4243, "777", nil, "")
	lookup(first, 4242, "HOME", "/home/u", true)
	lookup(first, 4242, "CLAUDE_CONFIG_DIR", "", true)
	lookup(first, 4243, "CLAUDE_CONFIG_DIR", "", false)

	confinedRoot := t.TempDir()
	hostproctest.Confine(t, confinedRoot)
	process(t, confinedRoot, 4242, "777", nil, "")
	t.Setenv(seen.DirEnv, t.TempDir())
	lookup(confinedRoot, 4242, "CLAUDE_CONFIG_DIR", "", false)
	c := hostproctest.Start(t)
	c.Env(4242, "HOME", "/home/u")
	c.Refuse("CODEX_HOME")
	lookup(confinedRoot, 4242, "HOME", "/home/u", true)
	lookup(confinedRoot, 4242, "CLAUDE_CONFIG_DIR", "", true)
	lookup(confinedRoot, 4242, "CODEX_HOME", "", false)
	lookup(confinedRoot, 5151, "HOME", "", false)
}

// A collector that does not answer leaves the reading as it was, and the
// journal says so once, and once more when it answers again.
func TestACollectorThatDoesNotAnswerLeavesTheReadingAsItWas(t *testing.T) {
	out := journal(t)
	root := t.TempDir()
	hostproctest.Confine(t, root)
	process(t, root, 4242, "777", []string{"CLAUDE_CONFIG_DIR=/as/it/was"}, "")
	t.Setenv(seen.DirEnv, t.TempDir())

	for i := range 2 {
		if got := Getenv(root, 4242, "CLAUDE_CONFIG_DIR"); got != "/as/it/was" {
			t.Errorf("Getenv gave %q with no collector", got)
		}
		if n := strings.Count(out.String(), "the collector does not answer"); n != 1 {
			t.Errorf("after %d readings the journal said the collector is down %d times:\n%s", i+1, n, out)
		}
	}

	hostproctest.Start(t).Env(4242, "CLAUDE_CONFIG_DIR", "/from/the/collector")
	if got := Getenv(root, 4242, "CLAUDE_CONFIG_DIR"); got != "/from/the/collector" {
		t.Errorf("Getenv gave %q with the collector back", got)
	}
	if !strings.Contains(out.String(), "the collector answers on") {
		t.Errorf("the journal did not say the collector is back:\n%s", out)
	}
}

func TestAgyConversationsReadsDirectOrViaCollector(t *testing.T) {
	const conv = "6b0a0f2c-3d1e-4a5b-8c7d-9e0f1a2b3c4d"
	home := t.TempDir()
	presence := filepath.Join(home, "antigravity-cli", "presence")
	if err := os.MkdirAll(presence, 0o755); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(presence, conv+".lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	process(t, root, 4244, "777", nil, "")
	fdDir := filepath.Join(root, "4244", "fd")
	if err := os.MkdirAll(fdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(lock, filepath.Join(fdDir, "9")); err != nil {
		t.Fatal(err)
	}
	if got := AgyConversations(root, 4244, home); !slices.Equal(got, []string{conv}) {
		t.Errorf("direct AgyConversations = %v, want [%s]", got, conv)
	}

	confinedRoot := t.TempDir()
	hostproctest.Confine(t, confinedRoot)
	process(t, confinedRoot, 4245, "779", nil, "")
	c := hostproctest.Start(t)
	c.AgyConversations(4245, conv)
	if got := AgyConversations(confinedRoot, 4245, home); !slices.Equal(got, []string{conv}) {
		t.Errorf("confined AgyConversations = %v, want [%s]", got, conv)
	}
	want := []hostproctest.Ask{{Ask: "agy_conversations", PID: 4245, Start: "779"}}
	if got := c.Asks(); !slices.Equal(got, want) {
		t.Errorf("collector asks = %+v, want %+v", got, want)
	}
}
