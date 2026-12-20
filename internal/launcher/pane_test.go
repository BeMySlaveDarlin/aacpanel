package launcher

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// paneStand launches into a tmux server of the test's own, with no window,
// claude being a script of the body given: the kernel names a process after
// the script it runs, so the launcher finds it as claude. It gives the config
// directory the files of sessions go into.
func paneStand(t *testing.T, wait time.Duration, body string) (tmux, config string) {
	t.Helper()
	tmux = ownTmux(t)
	config = t.TempDir()
	contourDirs(t, config)
	t.Setenv(terminalAutoEnv, "0")
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\n"+strings.ReplaceAll(body, "CONFIG", config)), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(claudeEnv, claude)
	was := paneWait
	paneWait = wait
	t.Cleanup(func() { paneWait = was })
	return tmux, config
}

// paneName is a name no live session of the machine has: the launcher looks
// for the claude of the session among all of them.
func paneName() string { return fmt.Sprintf("startcheck-%d", os.Getpid()) }

func launchPane(t *testing.T, name string) (Report, time.Duration, error) {
	t.Helper()
	began := time.Now()
	rep, err := Run(context.Background(), Spec{Dir: t.TempDir(), Session: name})
	return rep, time.Since(began), err
}

// remainOnExit is the remain-on-exit the window of a session carries itself.
func remainOnExit(t *testing.T, tmux, name string) string {
	t.Helper()
	out, err := exec.Command(tmux, "show-options", "-w", "-t", paneTarget(name), "remain-on-exit").Output()
	if err != nil {
		t.Fatalf("the options of session %s are not to be read: %v", name, err)
	}
	return strings.TrimSpace(string(out))
}

// A claude that ends at its start — the check of the connection failed, say —
// is no session started: the launch is refused with what it showed, read from
// the pane before it goes, on one line, and the session goes with it. The
// refusal comes when claude ends, not when the wait runs out.
func TestATmuxStartThatEndsIsRefusedWithWhatItShowed(t *testing.T) {
	const said = "echo 'Unable to connect to Anthropic services'\necho\necho 'Failed to connect to platform.claude.com: ECONNREFUSED'\n"
	for _, c := range []struct{ name, body string }{
		{"at once", said + "exit 1\n"},
		{"once it showed itself", said + "sleep 0.1\nexit 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			const wait = 10 * time.Second
			tmux, _ := paneStand(t, wait, c.body)
			name := paneName()
			_, took, err := launchPane(t, name)
			want := "session " + name + " did not start: claude ended with status 1 at its start; its screen ended with: " +
				"Unable to connect to Anthropic services / Failed to connect to platform.claude.com: ECONNREFUSED"
			if err == nil || err.Error() != want {
				t.Fatalf("a claude that ended at its start gave %v, want %q", err, want)
			}
			if took >= wait {
				t.Errorf("the refusal came after the whole wait, %s", took)
			}
			if exec.Command(tmux, "has-session", "-t", "="+name).Run() == nil {
				t.Error("the session of a claude that ended at its start stays")
			}
		})
	}
}

// A claude that wrote the file of its session is past its setup: the launch
// is done then, not at the end of the wait, and the window has its option back.
func TestATmuxStartIsDoneOnceClaudeWritesItsSession(t *testing.T) {
	const wait = 10 * time.Second
	tmux, _ := paneStand(t, wait, "mkdir -p CONFIG/sessions\n"+
		"start=$(cut -d' ' -f22 /proc/$$/stat)\n"+
		"printf '{\"pid\":%s,\"procStart\":\"%s\",\"kind\":\"interactive\"}' $$ \"$start\" > CONFIG/sessions/$$.tmp\n"+
		"mv CONFIG/sessions/$$.tmp CONFIG/sessions/$$.json\n"+
		"sleep 30\n")
	name := paneName()
	rep, took, err := launchPane(t, name)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Agent == 0 {
		t.Errorf("the report names no claude: %+v", rep)
	}
	if took >= wait/2 {
		t.Errorf("the start was told only after %s: the file of the session went unseen", took)
	}
	if got := remainOnExit(t, tmux, name); got != "" {
		t.Errorf("the window keeps %q after the start", got)
	}
}

// A claude that ends while its window gets its option back ended held: the
// pane stays dead, and the start is refused all the same. The wrapper signals
// claude as soon as release starts and waits until tmux marks the pane dead
// before letting set-option through.
func TestAClaudeThatEndsWhileItsPaneIsLetGoIsRefused(t *testing.T) {
	releaseMark := filepath.Join(t.TempDir(), "releasing")
	tmux, _ := paneStand(t, 10*time.Second, "mkdir -p CONFIG/sessions\n"+
		"start=$(cut -d' ' -f22 /proc/$$/stat)\n"+
		"printf '{\"pid\":%s,\"procStart\":\"%s\",\"kind\":\"interactive\"}' $$ \"$start\" > CONFIG/sessions/$$.tmp\n"+
		"mv CONFIG/sessions/$$.tmp CONFIG/sessions/$$.json\n"+
		"while [ ! -f "+releaseMark+" ]; do sleep 0.01; done\n"+
		"echo 'the end'\nexit 3\n")
	slow := filepath.Join(t.TempDir(), "tmux")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = set-option ] && [ \"$2\" = -wu ]; then\n" +
		"  : > " + releaseMark + "\n" +
		"  target=\n" +
		"  prev=\n" +
		"  for a in \"$@\"; do\n" +
		"    if [ \"$prev\" = -t ]; then target=$a; fi\n" +
		"    prev=$a\n" +
		"  done\n" +
		"  i=0\n" +
		"  while [ \"$i\" -lt 200 ]; do\n" +
		"    case \"$(" + tmux + " list-panes -t \"$target\" -F '#{pane_dead}' 2>/dev/null)\" in\n" +
		"      1*) break ;;\n" +
		"    esac\n" +
		"    sleep 0.01\n" +
		"    i=$((i + 1))\n" +
		"  done\n" +
		"fi\n" +
		"exec " + tmux + " \"$@\"\n"
	if err := os.WriteFile(slow, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, slow)
	name := paneName()
	_, _, err := launchPane(t, name)
	want := "session " + name + " did not start: claude ended with status 3 at its start; its screen ended with: the end"
	if err == nil || err.Error() != want {
		t.Fatalf("a claude that ended as its pane was let go gave %v, want %q", err, want)
	}
}

// A claude still up when the wait is over has started, whether slow or at a
// question of its setup: the launch is done, and the window has its option back.
func TestATmuxStartStillUpAtTheEndOfTheWaitHasStarted(t *testing.T) {
	tmux, _ := paneStand(t, 150*time.Millisecond, "sleep 30\n")
	name := paneName()
	rep, _, err := launchPane(t, name)
	if err != nil {
		t.Fatalf("a claude still up at the end of the wait gave %v", err)
	}
	if rep.Agent == 0 {
		t.Errorf("the report names no claude: %+v", rep)
	}
	if got := remainOnExit(t, tmux, name); got != "" {
		t.Errorf("the window keeps %q after the start", got)
	}
}

// A refusal carries the last lines of the screen, where the reason is, and
// neither its empty lines nor the line tmux adds to a dead pane.
func TestARefusalCarriesTheLastLinesOfTheScreen(t *testing.T) {
	var screen []string
	for i := 1; i <= startLines+2; i++ {
		screen = append(screen, fmt.Sprintf("line %d  ", i), "")
	}
	screen = append(screen, "Pane is dead (status 1, Fri Dec  4 02:19:10 2026)", "", "")
	var want []string
	for i := 3; i <= startLines+2; i++ {
		want = append(want, fmt.Sprintf("line %d", i))
	}
	if got := lastLines(strings.Join(screen, "\n"), startLines); got != strings.Join(want, " / ") {
		t.Errorf("the refusal carries %q", got)
	}
}
