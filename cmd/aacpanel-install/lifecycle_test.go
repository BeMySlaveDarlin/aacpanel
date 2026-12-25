package main

import (
	"bytes"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/contours"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/install"
	"aacpanel/internal/testpanel"
)

// here is a machine for the lifecycle commands: an installer's directory in
// a temporary tree, and the user the test runs as.
func here(t *testing.T, mode install.Mode, traces ...string) (env, *bytes.Buffer, install.Facts) {
	t.Helper()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := strconv.Atoi(me.Uid)
	root := t.TempDir()
	repo, _ := filepath.Abs(filepath.Join("..", ".."))
	t.Setenv(cloneEnv, repo)
	t.Setenv(cacheEnv, filepath.Join(root, "cache"))
	f := install.Facts{Account: install.Account{Name: me.Username, UID: uid, Home: root}, Clone: repo,
		InstallDir: filepath.Join(root, "aacpanel-install"), StateDir: filepath.Join(root, "state"), Mode: mode, Traces: traces}
	var out bytes.Buffer
	return env{stdout: &out, stderr: &out, terminal: func() bool { return false },
		inspect: func(string) install.Inspection { return install.Inspection{Facts: f} },
		machine: &install.Table{Acct: f.Account, Disk: root}, panel: testpanel.Guard(t)}, &out, f
}

// TestUninstallWithoutAManifestRefuses: the manifest is the one account of
// the install; without it nothing is taken, and what the machine holds of
// the panel is named.
func TestUninstallWithoutAManifestRefuses(t *testing.T) {
	e, out, f := here(t, install.Adopt, "/var/lib/aacpanel/host.env", "compose project aacpanel: aacpanel, aacpanel-db")
	for _, args := range [][]string{{"uninstall", "--yes", "--purge-data"}, {"uninstall", "--dry-run"}} {
		out.Reset()
		status := runWith(args, e)
		said := out.String()
		if status != 1 || !strings.Contains(said, "stop: ~/aacpanel-install/manifest.tsv is not here") ||
			!strings.Contains(said, "compose project aacpanel: aacpanel, aacpanel-db") {
			t.Errorf("%q: status %d:\n%s", args, status, said)
		}
		if _, err := os.Stat(f.InstallDir); !os.IsNotExist(err) {
			t.Errorf("%q made the installer's directory", args)
		}
	}
}

// TestUninstallInAMoveStoppedBeforeItsMarkerRefuses: the move of the
// configuration stopped before its marker; the removal would not know the
// panel's root and would leave what moved there. It changes nothing, names
// what moved and how the move ends; a move ended either way does not stop it.
func TestUninstallInAMoveStoppedBeforeItsMarkerRefuses(t *testing.T) {
	e, out, f := here(t, install.Upgrade)
	m, err := install.OpenManifest(f.InstallDir)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(f.Account.Home, ".aacpanel", "config", "host", "host.env")
	if err := m.Append(install.Entry{Step: "migrate-host", Kind: "moved", Target: moved, Meta: "from=/var/lib/aacpanel/host.env"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(m.Path)
	if err != nil {
		t.Fatal(err)
	}
	// Without --yes: a removal let through would stop at the question, not
	// remove anything of the machine the test runs on.
	for _, args := range [][]string{{"uninstall"}, {"uninstall", "--dry-run"}} {
		out.Reset()
		status := runWith(args, e)
		said := strings.Join(strings.Fields(out.String()), " ")
		if status != 1 || !strings.Contains(said, "stop: the move of the configuration into the panel's root stopped before its end") ||
			!strings.Contains(said, "~/.aacpanel/config/host/host.env, moved from /var/lib/aacpanel/host.env") {
			t.Errorf("%q: status %d:\n%s", args, status, said)
		}
		if after, err := os.ReadFile(m.Path); err != nil || !bytes.Equal(after, before) {
			t.Errorf("%q changed the manifest: %v", args, err)
		}
	}

	f.Layout = 1
	e.inspect = func(string) install.Inspection { return install.Inspection{Facts: f} }
	out.Reset()
	if runWith([]string{"uninstall", "--dry-run"}, e); strings.Contains(strings.Join(strings.Fields(out.String()), " "), "stopped before its end") {
		t.Errorf("a move that wrote its marker stops uninstall:\n%s", out.String())
	}
}

// TestThePurgeFlagsChooseTheData: --purge-data chooses every kind of data
// but the contours of accounts, which only --purge-contours chooses.
func TestThePurgeFlagsChooseTheData(t *testing.T) {
	var data []string
	for _, d := range install.Data {
		data = append(data, d.ID)
	}
	for _, c := range []struct{ args, want []string }{
		{nil, nil},
		{[]string{"--purge-data"}, data},
		{[]string{"--purge-contours"}, []string{install.Contours.ID}},
		{[]string{"--purge-data", "--purge-contours"}, append(slices.Clone(data), install.Contours.ID)},
	} {
		fs := flag.NewFlagSet("aacpanel-install uninstall", flag.ContinueOnError)
		chosen := purgeFlags(fs)
		if err := fs.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		if got := chosen(); !slices.Equal(got, c.want) {
			t.Errorf("%q chose %q, want %q", c.args, got, c.want)
		}
	}
}

// TestADryUninstallChangesNothing shows the plan and what root.sh would
// run, and leaves the manifest where it is.
func TestADryUninstallChangesNothing(t *testing.T) {
	e, out, f := here(t, install.Upgrade)
	m, err := install.OpenManifest(f.InstallDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []install.Entry{
		{Step: "root", Kind: "linger", Target: f.Account.Name, Meta: "by-installer"},
		{Step: "root", Kind: "sysunit", Target: "/etc/systemd/system/aacpanel-agent@.service", Meta: "created sha=1"},
		{Step: "compose", Kind: "compose", Target: "aacpanel", Meta: "project"},
	} {
		if err := m.Append(l); err != nil {
			t.Fatal(err)
		}
	}
	status := runWith([]string{"uninstall", "--dry-run", "--purge-state"}, e)
	said := out.String()
	for _, w := range []string{"Uninstall plan", "linger for " + f.Account.Name + ", which the installer turned on — last",
		"Root part — what root.sh would run", "Nothing on this machine was changed: --dry-run only looks."} {
		if !strings.Contains(said, w) {
			t.Errorf("a dry uninstall does not say %q:\n%s", w, said)
		}
	}
	if status != 0 {
		t.Errorf("status %d", status)
	}
	if _, err := os.Stat(m.Path); err != nil {
		t.Errorf("the manifest went: %v", err)
	}
}

// TestUninstallWithoutATerminalTakesYes: the question has no one to answer
// it, and --yes is named.
func TestUninstallWithoutATerminalTakesYes(t *testing.T) {
	e, out, f := here(t, install.Upgrade)
	if _, err := install.OpenManifest(f.InstallDir); err != nil {
		t.Fatal(err)
	}
	if status := runWith([]string{"uninstall"}, e); status != 1 || !strings.Contains(out.String(), `no terminal to ask "Remove the panel?"; pass --yes`) {
		t.Errorf("status %d:\n%s", status, out.String())
	}
}

// TestAnUpdateThatMovedHandsOver: the installer of the new tree carries on,
// told where the clone was; one that did not move goes on as install.
func TestAnUpdateThatMovedHandsOver(t *testing.T) {
	e, _, f := here(t, install.Upgrade)
	var gotTo int
	var argv, envs []string
	e.move = func(clone string, to int) (install.Moved, error) {
		gotTo = to
		return install.Moved{From: "aaaaaaa1", To: "bbbbbbb2", Says: "v1.0.0 → v1.1.0"}, nil
	}
	e.handover = func(a, en []string) error { argv, envs = a, en; return nil }
	t.Setenv(install.UpdatedEnv, "")
	os.Unsetenv(install.UpdatedEnv)
	if status := runWith([]string{"update", "--to", "1", "--yes", "--plain"}, e); status != 0 {
		t.Fatalf("status %d", status)
	}
	if gotTo != 1 || !slices.Equal(argv, []string{filepath.Join(f.Clone, "install.sh"), "update", "--to", "1", "--yes", "--plain"}) ||
		!slices.Contains(envs, install.UpdatedEnv+"=aaaaaaa1") {
		t.Errorf("to %d, handed over %q with %v", gotTo, argv, slices.ContainsFunc(envs, func(s string) bool { return strings.HasPrefix(s, install.UpdatedEnv) }))
	}
}

// TestCheckWantsAnInstall: a machine with no trace of the panel has no
// chain to check.
func TestCheckWantsAnInstall(t *testing.T) {
	e, out, _ := here(t, install.Fresh)
	if status := runWith([]string{"check"}, e); status != 1 || !strings.Contains(out.String(), "there is no install of the panel here") {
		t.Errorf("status %d:\n%s", status, out.String())
	}
}

// TestContourTakesItsHomeAmongTheFlags: the home of a contour comes before
// the flags or among them, and the command goes on to the install it moves
// the home of.
func TestContourTakesItsHomeAmongTheFlags(t *testing.T) {
	e, out, _ := here(t, install.Fresh)
	for _, args := range [][]string{{"contour", "plan", "~/.claude-work", "--plain", "--account", "main"},
		{"contour", "apply", "--account=main", "~/.claude-work", "--plain"}} {
		out.Reset()
		if status := runWith(args, e); status != 1 || !strings.Contains(out.String(), "there is no install of the panel here") {
			t.Errorf("%q: status %d:\n%s", args, status, out.String())
		}
	}
}

// TestContourPlanNamesTheAccountYesTakes: --yes reaches the run of contour,
// and the plan names the account apply takes under it, the contour's name;
// without it the name is asked at apply. No panel answers the test.
func TestContourPlanNamesTheAccountYesTakes(t *testing.T) {
	e, out, f := here(t, install.Upgrade)
	f.Layout = 1
	e.inspect = func(string) install.Inspection { return install.Inspection{Facts: f} }
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	e.panel = dead.URL
	if _, err := install.OpenManifest(f.InstallDir); err != nil {
		t.Fatal(err)
	}
	p := hostpaths.New(e.machine.Env).WithHome(f.Account.Home).WithLayout(1)
	home := filepath.Join(f.Account.Home, ".claude-work")
	for path, body := range map[string]string{
		p.Marker():                           "1\n",
		p.HostEnv():                          contours.HomeEnv + "=" + home + "\n",
		filepath.Join(home, "settings.json"): "{}",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		flags []string
		want  string
	}{{nil, "the first account: asked at apply"}, {[]string{"--yes"}, "the first account: work (--yes)"}} {
		args := append([]string{"contour", "plan", "~/.claude-work", "--plain"}, c.flags...)
		out.Reset()
		if status := runWith(args, e); status != 0 || !strings.Contains(out.String(), c.want) {
			t.Errorf("%q: status %d, want %q:\n%s", args, status, c.want, out.String())
		}
	}
}

// TestMigrateRollbackRefusesWithYesAndPlain: --yes and --plain do not bypass
// the pre-check for unmoved claude/codex contours, and neither the panel nor
// the manifest nor the contour files are touched.
func TestMigrateRollbackRefusesWithYesAndPlain(t *testing.T) {
	e, out, f := here(t, install.Upgrade)
	f.Layout = 1
	e.inspect = func(string) install.Inspection { return install.Inspection{Facts: f} }
	m, err := install.OpenManifest(f.InstallDir)
	if err != nil {
		t.Fatal(err)
	}
	p := hostpaths.New(e.machine.Env).WithHome(f.Account.Home).WithLayout(1)
	movedHost := p.HostEnv()
	oldHost := filepath.Join(f.StateDir, "host.env")
	if err := m.Append(install.Entry{Step: "migrate-host", Kind: "moved", Target: movedHost, Meta: "from=" + oldHost}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(movedHost), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(movedHost, []byte("AACP_HOST=lab\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Marker(), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := contourhome.Of(p.Root(), "team", "claude")
	if err != nil {
		t.Fatal(err)
	}
	tx := filepath.Join(a.Shared(), "projects", "-home-u-app", "t.jsonl")
	if err := os.MkdirAll(filepath.Dir(tx), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tx, []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Make("one"); err != nil {
		t.Fatal(err)
	}
	manifestBefore, err := os.ReadFile(m.Path)
	if err != nil {
		t.Fatal(err)
	}
	// e.panel is testpanel.Guard(t): rollback must not touch the panel.
	status := runWith([]string{"migrate", "rollback", "--yes", "--plain"}, e)
	said := out.String()
	if status != 1 {
		t.Fatalf("status %d, want 1:\n%s", status, said)
	}
	for _, want := range []string{
		"team", "claude", "one",
		"delete account one of claude in contour team",
		"mv ",
		"shared/",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("plain refusal missing %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, "rm ") || strings.Contains(said, "rm -") {
		t.Errorf("plain refusal must not suggest rm:\n%s", said)
	}
	if manifestAfter, err := os.ReadFile(m.Path); err != nil || !bytes.Equal(manifestBefore, manifestAfter) {
		t.Errorf("manifest changed: %v", err)
	}
	if _, err := os.Stat(p.Marker()); err != nil {
		t.Errorf("marker missing after refused rollback: %v", err)
	}
	if _, err := os.Stat(tx); err != nil {
		t.Errorf("transcript missing after refused rollback: %v", err)
	}
}
