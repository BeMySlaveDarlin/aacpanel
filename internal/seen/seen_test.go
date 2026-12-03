package seen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The executor asks where the socket unit binds the socket, and at the
// runtime directory of the collector while only that has one: a collector
// that binds it itself, older than the unit or handed none. A directory set
// for a test wins.
func TestTheSocketIsWhereTheUnitBindsIt(t *testing.T) {
	t.Setenv(DirEnv, "")
	root := t.TempDir()
	unit, own := filepath.Join(root, "seen"), filepath.Join(root, "agent")
	was := dirs
	dirs = []string{unit, own}
	t.Cleanup(func() { dirs = was })
	put := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, Name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		put  string
		want string
	}{
		{"", filepath.Join(unit, Name)},
		{own, filepath.Join(own, Name)},
		{unit, filepath.Join(unit, Name)},
	} {
		if c.put != "" {
			put(c.put)
		}
		if got := Socket(); got != c.want {
			t.Errorf("with %q in place the socket is %s, want %s", c.put, got, c.want)
		}
	}
	t.Setenv(DirEnv, filepath.Join(root, "test"))
	if got := Socket(); got != filepath.Join(root, "test", Name) {
		t.Errorf("with %s set the socket is %s", DirEnv, got)
	}
}

// The socket unit binds the socket where the executor asks first, and hands
// it over by the name the collector takes it by; a collector handed none
// binds it where the executor asks next.
func TestTheUnitTheCollectorAndTheExecutorAgreeOnTheSocket(t *testing.T) {
	read := func(rel string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	unit, collector := read("deploy/systemd/aacpanel-agent@.socket"), read("agent/seen.py")
	for _, want := range []string{"\nListenStream=" + filepath.Join(dirs[0], Name) + "\n", "\nFileDescriptorName=seen\n"} {
		if !strings.Contains(unit, want) {
			t.Errorf("the socket unit has no %q", strings.TrimSpace(want))
		}
	}
	for _, want := range []string{
		`SOCKET_DIR = os.environ.get("` + DirEnv + `", "` + dirs[1] + `")`,
		`SOCKET_NAME = "` + Name + `"`,
		`FD_NAME = "seen"`,
	} {
		if !strings.Contains(collector, want) {
			t.Errorf("agent/seen.py has no %s", want)
		}
	}
}
