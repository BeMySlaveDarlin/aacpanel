package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
)

// The fake unit runs the poll's real path in a fresh process, with a script
// in place of agy. No test starts agy or a live unit.
func TestAgyUsageLauncherHelper(t *testing.T) {
	if os.Getenv("AACP_AGY_HELPER") != "1" {
		return
	}
	var spec launcher.AgyUsageSpec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(launcher.AgyUsage(context.Background(), spec)); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// agyScene is a host whose desktop holds a bus of its own, an executor whose
// environment carries a desktop's variables and the bus of the user's
// manager, and a script in place of agy that writes down how it was run and
// says what the test gives it to say.
type agyScene struct {
	root, agy, desktopBus, unitLog string
}

func newAgyScene(t *testing.T) *agyScene {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &agyScene{root: root, agy: filepath.Join(root, "agy")}
	for _, key := range []string{"HOME", "XDG_RUNTIME_DIR", "XDG_CACHE_HOME", procEnv} {
		place := filepath.Join(root, key)
		if err := os.MkdirAll(place, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, place)
	}
	t.Setenv(hostcfg.PathEnv, filepath.Join(root, "no-host.env"))
	t.Setenv(registry.AgentsEnv, "claude,agy")
	t.Setenv("AACP_AGY_HELPER", "1")
	desktop := map[string]string{
		"DISPLAY": ":10", "XAUTHORITY": "/home/u/.Xauthority", "WAYLAND_DISPLAY": "wayland-0",
		"XDG_CURRENT_DESKTOP": "KDE", "XDG_SESSION_TYPE": "x11", "XDG_SESSION_CLASS": "user", "XDG_SESSION_ID": "3",
		"KDE_FULL_SESSION": "true", "KDE_SESSION_VERSION": "6", "BROWSER": "firefox",
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus",
	}
	for key, value := range desktop {
		t.Setenv(key, value)
	}
	s.desktopBus = agyBus(t)
	s.desktop(t, s.desktopBus)

	body := `#!/bin/sh
d='` + root + `'
echo run >> "$d/agy.runs"
printf '%s\n' "$@" > "$d/agy.args"
env > "$d/agy.env"
pwd > "$d/agy.cwd"
cat > "$d/agy.stdin"
if [ -f "$d/agy.signedin" ] && ! grep -qxF -- "--gemini_dir=$(cat "$d/agy.signedin")" "$d/agy.args"; then
	echo "Error: Please sign in to view account usage."
	exit 0
fi
cat "$d/agy.out" 2>/dev/null
cat "$d/agy.err" >&2 2>/dev/null
exit "$(cat "$d/agy.exit" 2>/dev/null || echo 0)"
`
	if err := os.WriteFile(s.agy, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_AGY", s.agy)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(root, "launcher")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexec '"+exe+"' -test.run='^TestAgyUsageLauncherHelper$'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(launcherEnv, helper)
	s.unitLog = fakeSystemdRun(t)
	return s
}

// desktop stands a plasmashell of the owner's on the display the host names,
// holding the bus given.
func (s *agyScene) desktop(t *testing.T, bus string) {
	t.Helper()
	dir := filepath.Join(os.Getenv(procEnv), "10")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	env := "DISPLAY=:10\x00KDE_FULL_SESSION=true\x00DBUS_SESSION_BUS_ADDRESS=" + bus + "\x00"
	for name, body := range map[string]string{"comm": "plasmashell\n", "environ": env} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// agyBus is an address a bus really answers at, in a directory short enough
// for AF_UNIX: one named after the test is not.
func agyBus(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "bus")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return "unix:path=" + filepath.Join(dir, "socket")
}

// says is what agy prints next, and how it ends.
func (s *agyScene) says(t *testing.T, stdout, stderr string, exit int) {
	t.Helper()
	for name, body := range map[string]string{"agy.out": stdout, "agy.err": stderr, "agy.exit": fmt.Sprint(exit)} {
		if err := os.WriteFile(filepath.Join(s.root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func (s *agyScene) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(s.root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (s *agyScene) runs() int {
	raw, _ := os.ReadFile(filepath.Join(s.root, "agy.runs"))
	return strings.Count(string(raw), "run\n")
}

// written is the file of the host's quota, or "" where there is none.
func written(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(AgyLimitsPath(AgyHostSignIn))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// renew runs a poll and returns what it logged.
func renew(p *AgyPoll, now time.Time) string {
	var said bytes.Buffer
	log.SetOutput(&said)
	defer log.SetOutput(os.Stderr)
	p.Renew(context.Background(), now, time.Minute)
	return said.String()
}

// usage is an answer of agy's with both groups, the other vendors' first or
// last, their buckets under windows of the names the Gemini ones have and
// with other numbers.
func usage(othersFirst bool) string {
	bucket := func(id, window string, left float64, reset string) map[string]any {
		return map[string]any{"id": id, "name": "Limit Remaining", "window": window, "remaining_fraction": left, "reset_time": reset}
	}
	gemini := map[string]any{"name": "Gemini Models", "buckets": []any{
		bucket("gemini-weekly", "weekly", 0.75, "2026-12-08T13:16:10Z"),
		bucket("gemini-5h", "5h", 0.4, "2026-12-04T00:10:39Z"),
	}}
	others := map[string]any{"name": "Claude and GPT models", "buckets": []any{
		bucket("3p-weekly", "weekly", 0.1, "2026-12-09T00:00:00Z"),
		bucket("3p-5h", "5h", 0.2, "2026-12-05T00:00:00Z"),
	}}
	groups := []any{gemini, others}
	if othersFirst {
		groups = []any{others, gemini}
	}
	raw, _ := json.Marshal(map[string]any{"status": "SUCCESS", "command": map[string]any{"name": "usage",
		"data": map[string]any{"groups": groups}}})
	return string(raw) + "\n"
}

// The poll asks agy for the quota of the Gemini models alone and keeps the
// share used of each window, as claude's limits are kept; the buckets of the
// other vendors' models never reach the file, whichever group comes first.
func TestAgyPollKeepsTheGeminiQuotaAlone(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	want := fmt.Sprintf(`{"at":%d,"signedIn":true,"fiveHour":{"pct":60,"resetsAt":%d},"sevenDay":{"pct":25,"resetsAt":%d}}`+"\n",
		now.Unix(), time.Date(2026, 12, 4, 0, 10, 39, 0, time.UTC).Unix(), time.Date(2026, 12, 8, 13, 16, 10, 0, time.UTC).Unix())
	for _, othersFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("others-first-%v", othersFirst), func(t *testing.T) {
			s := newAgyScene(t)
			s.says(t, usage(othersFirst), "", 0)
			if said := renew(New(nil, "").AgyPoll(), now); said != "" {
				t.Fatalf("the poll logged %q", said)
			}
			if got := written(t); got != want {
				t.Errorf("the quota reads %s, meant %s", got, want)
			}
			if signedIn, known := AgySignIn(); !signedIn || !known {
				t.Errorf("the sign-in reads %v (known %v), meant signed in", signedIn, known)
			}
		})
	}
}

// agy's real answer gives the windows of the Gemini group, and the reset of
// a window agy dates at the epoch is none.
func TestAgyPollReadsAgysRealAnswer(t *testing.T) {
	raw, err := os.ReadFile("testdata/agy-usage.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	quota := func(stdout string) string {
		t.Helper()
		l, err := agyQuota(launcher.AgyUsageReport{Stdout: stdout}, now)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		return string(snap)
	}
	want := fmt.Sprintf(`{"at":%d,"signedIn":true,"fiveHour":{"pct":0,"resetsAt":%d},"sevenDay":{"pct":0,"resetsAt":%d}}`,
		now.Unix(), time.Date(2026, 12, 4, 0, 10, 39, 0, time.UTC).Unix(), time.Date(2026, 12, 8, 13, 16, 10, 0, time.UTC).Unix())
	if snap := quota(string(raw)); snap != want {
		t.Errorf("the quota reads %s, meant %s", snap, want)
	}
	only := strings.Replace(string(raw), `"gemini-5h"`, `"gemini-5h-gone"`, 1)
	if snap := quota(only); strings.Contains(snap, "fiveHour") {
		t.Errorf("with the Gemini five hours untold the quota reads %s, meant the week alone", snap)
	}
}

// agy runs with nothing of the desktop but its bus, which is the desktop's
// and not the manager's the executor has: with a display, or a browser to
// call, agy finding no sign-in would open a browser on the owner's screen at
// every poll. It runs in the panel's own data directory, with no input, on
// the arguments that tell the quota and start no conversation, and its unit
// goes with everything it started.
func TestAgyPollRunsAgyOffTheDesktop(t *testing.T) {
	s := newAgyScene(t)
	s.says(t, usage(false), "", 0)
	renew(New(nil, "").AgyPoll(), time.Now())

	dir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "aacpanel", "agy-usage")
	if got := s.read(t, "agy.args"); got != "--gemini_dir="+dir+"\nusage\n--json\n" {
		t.Errorf("agy was run with %q", got)
	}
	if got := strings.TrimSpace(s.read(t, "agy.cwd")); got != dir {
		t.Errorf("agy ran in %s, meant its data directory %s", got, dir)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the data directory is %v (%v), meant one of the owner's alone", st, err)
	}
	if got := s.read(t, "agy.stdin"); got != "" {
		t.Errorf("agy read %q from its input", got)
	}
	env := map[string]string{}
	for _, kv := range strings.Split(s.read(t, "agy.env"), "\n") {
		if name, value, ok := strings.Cut(kv, "="); ok {
			env[name] = value
		}
	}
	for _, name := range []string{"DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY", "XDG_CURRENT_DESKTOP", "XDG_SESSION_TYPE",
		"XDG_SESSION_CLASS", "XDG_SESSION_ID", "KDE_FULL_SESSION", "KDE_SESSION_VERSION"} {
		if value, ok := env[name]; ok {
			t.Errorf("%s=%s reached agy", name, value)
		}
	}
	for name, value := range map[string]string{"BROWSER": "true", "AGY_CLI_DISABLE_AUTO_UPDATE": "true",
		"DBUS_SESSION_BUS_ADDRESS": s.desktopBus} {
		if env[name] != value {
			t.Errorf("agy got %s=%q, meant %q", name, env[name], value)
		}
	}
	raw, err := os.ReadFile(s.unitLog)
	if err != nil {
		t.Fatal(err)
	}
	unit := string(raw)
	for _, want := range []string{"--property=KillMode=control-group\n", "--property=RuntimeMaxSec=90s\n", "--property=LogLevelMax=notice\n",
		"\n" + AgyUsageFlag + "\n"} {
		if !strings.Contains(unit, want) {
			t.Errorf("the unit is missing %q", strings.TrimSpace(want))
		}
	}
}

// A desktop whose bus has no socket behind it leaves agy the bus it
// inherited: a dead address would hang agy, where the inherited one says
// "Please sign in".
func TestAgyPollKeepsTheInheritedBusWhenTheDesktopsIsGone(t *testing.T) {
	s := newAgyScene(t)
	s.desktop(t, "unix:path="+filepath.Join(s.root, "no-socket"))
	s.says(t, usage(false), "", 0)
	renew(New(nil, "").AgyPoll(), time.Now())
	if env := s.read(t, "agy.env"); !strings.Contains(env, "\nDBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus\n") {
		t.Errorf("agy did not get the inherited bus: %s", env)
	}
}

// agy that is not signed in says so and ends as if all went well: the poll
// writes the host signed out and logs nothing, and asks no sooner than the
// interval after it, as after any answer.
func TestAgyPollTakesASignedOutHostForAnAnswer(t *testing.T) {
	for name, said := range map[string][2]string{
		"stdout": {"Error: Please sign in to view account usage.\n", ""},
		"stderr": {"", "Error: Please sign in to view account usage.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newAgyScene(t)
			s.says(t, said[0], said[1], 0)
			p := New(nil, "").AgyPoll()
			now := time.Unix(1_800_000_000, 0)
			if logged := renew(p, now); logged != "" {
				t.Errorf("a signed-out host was logged as a failure: %q", logged)
			}
			if got, want := written(t), fmt.Sprintf(`{"at":%d,"signedIn":false}`+"\n", now.Unix()); got != want {
				t.Errorf("the quota reads %q, meant %q", got, want)
			}
			if signedIn, known := AgySignIn(); signedIn || !known {
				t.Errorf("the sign-in reads %v (known %v), meant signed out", signedIn, known)
			}
			renew(p, now.Add(30*time.Second))
			if n := s.runs(); n != 1 {
				t.Errorf("agy ran %d times within the interval", n)
			}
			renew(p, now.Add(time.Minute))
			if n := s.runs(); n != 2 {
				t.Errorf("agy ran %d times by the end of the interval, meant 2", n)
			}
		})
	}
}

// Without a Secret Service the sign-in is a file of the directory agy was
// signed in with: the poll goes on from its own directory to the person's, and
// starts there once it answered. A sign-in moved back is found again.
func TestAgyPollFindsASignInKeptInAFile(t *testing.T) {
	s := newAgyScene(t)
	person := filepath.Join(os.Getenv("HOME"), ".gemini")
	if err := os.Mkdir(person, 0o700); err != nil {
		t.Fatal(err)
	}
	signedIn := func(dir string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(s.root, "agy.signedin"), []byte(dir), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.says(t, usage(false), "", 0)
	p := New(nil, "").AgyPoll()
	now := time.Unix(1_800_000_000, 0)
	steps := []struct {
		name, dir string
		in        bool
		runs      int
	}{
		{"found in the person's directory", person, true, 2},
		{"asked there first", person, true, 3},
		{"moved to the desktop", filepath.Join(os.Getenv("XDG_CACHE_HOME"), "aacpanel", "agy-usage"), true, 5},
		{"signed out everywhere", "nowhere", false, 7},
	}
	for i, step := range steps {
		signedIn(step.dir)
		if logged := renew(p, now.Add(time.Duration(i)*time.Minute)); logged != "" {
			t.Errorf("%s: logged %q", step.name, logged)
		}
		if in, known := AgySignIn(); in != step.in || !known {
			t.Errorf("%s: the sign-in reads %v (known %v), meant %v", step.name, in, known, step.in)
		}
		if n := s.runs(); n != step.runs {
			t.Errorf("%s: agy ran %d times in all, meant %d", step.name, n, step.runs)
		}
	}
}

// A poll that failed writes nothing, so the last quota stays with its time;
// it is logged once for as long as it fails the same way, and tried again no
// sooner than the interval: agy that hangs or is gone is no storm of runs.
func TestAgyPollThatFailsIsNoStorm(t *testing.T) {
	cases := map[string]func(t *testing.T, s *agyScene){
		"unparsable": func(t *testing.T, s *agyScene) { s.says(t, "{not json\n", "", 0) },
		"exit":       func(t *testing.T, s *agyScene) { s.says(t, "", "AGY_ERROR: {\"short_error\":\"backend\"}\n", 3) },
		"missing":    func(t *testing.T, s *agyScene) { t.Setenv("AACP_AGY", filepath.Join(s.root, "no-agy")) },
	}
	for name, fail := range cases {
		t.Run(name, func(t *testing.T) {
			s := newAgyScene(t)
			s.says(t, usage(false), "", 0)
			p := New(nil, "").AgyPoll()
			now := time.Unix(1_800_000_000, 0)
			renew(p, now)
			before := written(t)
			if before == "" {
				t.Fatal("the first poll wrote nothing")
			}
			fail(t, s)
			first := renew(p, now.Add(time.Minute))
			if !strings.Contains(first, "agy's quota was not read") {
				t.Errorf("the failure was not logged: %q", first)
			}
			if got := written(t); got != before {
				t.Errorf("a failed poll wrote %q over %q", got, before)
			}
			runs := s.runs()
			if again := renew(p, now.Add(time.Minute+30*time.Second)); again != "" || s.runs() != runs {
				t.Errorf("a failed poll was tried again within the interval (%d runs, logged %q)", s.runs()-runs, again)
			}
			if again := renew(p, now.Add(2*time.Minute)); again != "" {
				t.Errorf("the same failure was logged again: %q", again)
			}
		})
	}
}

// A host that does not serve agy is never polled.
func TestAgyPollAsksNothingOfAHostWithoutAgy(t *testing.T) {
	s := newAgyScene(t)
	t.Setenv(registry.AgentsEnv, "claude,codex")
	s.says(t, usage(false), "", 0)
	renew(New(nil, "").AgyPoll(), time.Now())
	if s.runs() != 0 || written(t) != "" {
		t.Errorf("agy was polled on a host that does not serve it: %d runs", s.runs())
	}
	if _, known := AgySignIn(); known {
		t.Error("a host never polled reads as told")
	}
}

// A host that serves agy without agy on it starts no unit for a poll: the
// poll says once what is missing, and polls again the interval after agy is
// there, without a restart of the executor.
func TestAgyPollStartsNoUnitWhereThereIsNoAgy(t *testing.T) {
	s := newAgyScene(t)
	s.says(t, usage(false), "", 0)
	t.Setenv("AACP_AGY", "")
	bin := filepath.Join(s.root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", bin)
	p := New(nil, "").AgyPoll()
	now := time.Unix(1_800_000_000, 0)

	first := renew(p, now)
	if !strings.Contains(first, "there is no agy to ask") {
		t.Errorf("the missing agy was not logged: %q", first)
	}
	if again := renew(p, now.Add(time.Minute)); again != "" {
		t.Errorf("the missing agy was logged again: %q", again)
	}
	if _, err := os.Stat(s.unitLog); !os.IsNotExist(err) {
		t.Errorf("a unit was started for a poll on a host without agy (%v)", err)
	}
	if s.runs() != 0 || written(t) != "" {
		t.Errorf("agy was polled where there is none: %d runs", s.runs())
	}

	// agy comes, first on PATH, so the agy the person has stays unrun.
	if err := os.Symlink(s.agy, filepath.Join(bin, "agy")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	renew(p, now.Add(2*time.Minute))
	if s.runs() != 1 || written(t) == "" {
		t.Errorf("agy was not polled once it was there: %d runs, wrote %q", s.runs(), written(t))
	}
}
