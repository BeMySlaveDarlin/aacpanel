package codextest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// updaterEnv makes this test executable an updater of codex's daemon.
const updaterEnv = "AACP_CODEX_TEST_UPDATER"

func init() {
	if os.Getenv(updaterEnv) == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

// Updater starts an updater of the daemon of a home, as `daemon start` leaves
// one beside the daemon: `codex app-server daemon pid-update-loop` under the
// home's CODEX_HOME — this test executable, called codex, asleep until it is
// told to go. Alive says whether it is still there; it ends with the test if
// nobody stops it first.
func Updater(t testing.TB, home string) (pid int, alive func() bool) {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "codex")
	if err := os.Symlink(bin, program); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "app-server", "daemon", "pid-update-loop")
	cmd.Env = append(os.Environ(), updaterEnv+"=1", "CODEX_HOME="+home)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(gone)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-gone
	})
	return cmd.Process.Pid, func() bool {
		select {
		case <-gone:
			return false
		default:
			return true
		}
	}
}
