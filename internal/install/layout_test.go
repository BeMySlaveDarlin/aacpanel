package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/hostcfg"
)

func TestInspectionSelectsTheInstalledLayout(t *testing.T) {
	legacyManifest := home + "/.local/state/aacpanel-install/manifest.tsv"
	for _, tc := range []struct {
		name   string
		files  map[string]string
		layout int
		mode   Mode
		state  string
	}{
		{"fresh", nil, 1, Fresh, DefaultStateDir},
		{"legacy manifest", map[string]string{legacyManifest: ""}, 0, Upgrade, DefaultStateDir},
		{"marked", map[string]string{home + "/.aacpanel/layout": "1\n", legacyManifest: ""}, 1, Upgrade, DefaultStateDir},
		{"unsupported marker", map[string]string{home + "/.aacpanel/layout": "2\n", legacyManifest: ""}, 0, Upgrade, DefaultStateDir},
		{"legacy adopt", map[string]string{clone + "/.env": "AACP_STATE_DIR=/srv/panel\n"}, 0, Adopt, "/srv/panel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := healthy()
			for p, v := range tc.files {
				m.Files[p] = v
			}
			in := Inspect(m, clone)
			if in.Layout != tc.layout || in.Mode != tc.mode {
				t.Fatalf("layout %d, mode %s", in.Layout, in.Mode)
			}
			if in.InstallDir != home+"/.local/state/aacpanel-install" {
				t.Errorf("manifest directory %s", in.InstallDir)
			}
			if in.StateDir != tc.state {
				t.Errorf("state %s, want %s", in.StateDir, tc.state)
			}
		})
	}
}

// A marked install reads its description among the configuration: one there
// that names another clone stops the run as the one in the state directory
// does without the marker.
func TestInspectionReadsTheDescriptionOfItsLayout(t *testing.T) {
	m := healthy()
	m.Files[home+"/.local/state/aacpanel-install/manifest.tsv"] = ""
	m.Files[home+"/.aacpanel/layout"] = "1\n"
	m.Files[home+"/.aacpanel/config/host/host.env"] = "AACP_REPO=/srv/other\n"
	m.Files[DefaultStateDir+"/host.env"] = "AACP_REPO=" + clone + "\n"
	says(t, Inspect(m, clone), "✗ stop: "+home+"/.aacpanel/config/host/host.env names another clone (/srv/other): run the installer from there or change AACP_REPO.")
}

func newLayoutRig(t *testing.T) *rig {
	t.Helper()
	g := newRig(t)
	g.in.S.Facts.Layout = 1
	return g
}

func TestFreshLayoutCreatesItsDirectoriesBeforePublishingTheMarker(t *testing.T) {
	g := newLayoutRig(t)
	root := g.in.paths().Root()
	var ids []string
	for _, step := range g.in.Steps() {
		ids = append(ids, step.ID)
	}
	if len(ids) == 0 || ids[0] != "layout" || !slices.Contains(ids, "cctm") {
		t.Fatalf("steps %v", ids)
	}
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	if got := g.read(filepath.Join(root, "layout")); got != "1\n" {
		t.Errorf("marker %q", got)
	}
	for _, dir := range []string{root, filepath.Join(root, "config", "host"), filepath.Join(root, "config", "tls"), filepath.Join(root, "config", "lego")} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
			t.Errorf("%s is not a private directory: %v, %v", dir, st, err)
		}
	}
	// Nothing but the configuration lives in the root.
	for dir, want := range map[string][]string{root: {"config", "layout"}, filepath.Join(root, "config"): {"host", "lego", "tls"}} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s holds %v, want %v", dir, names, want)
		}
	}
	entries, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	markerAt := slices.IndexFunc(entries, func(e Entry) bool { return e.Target == filepath.Join(root, "layout") })
	if markerAt < 0 {
		t.Fatal("marker is not recorded")
	}
	for i, e := range entries {
		if e.Kind == string(Dir) && i > markerAt {
			t.Errorf("directory %s recorded after the marker", e.Target)
		}
	}
	if !g.already(g.step("layout")) {
		t.Error("second run changed a complete layout")
	}
}

func TestAnUnfinishedLayoutPublishesNoMarker(t *testing.T) {
	g := newLayoutRig(t)
	root := g.in.paths().Root()
	g.write(filepath.Join(root, "config", "tls"), "another file", 0o600)
	if err := g.do(g.step("layout")); err == nil {
		t.Fatal("a file in place of a directory was accepted")
	}
	if _, err := os.Stat(filepath.Join(root, "layout")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unfinished layout published its marker: %v", err)
	}
}

func TestLayoutMakesItsDirectoriesPrivate(t *testing.T) {
	g := newLayoutRig(t)
	root := g.in.paths().Root()
	for _, dir := range []string{root, filepath.Join(root, "config", "host")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, filepath.Join(root, "config", "host")} {
		if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("%s is not private: %v, %v", dir, st, err)
		}
	}
	if err := os.Chmod(filepath.Join(root, "config", "host"), 0o755); err != nil {
		t.Fatal(err)
	}
	if g.already(g.step("layout")) {
		t.Fatal("a public directory of the description was accepted as complete")
	}
}

// A root that is the home or above it is refused before anything is made in
// it: neither the home's mode nor its contents change, and no marker appears.
func TestLayoutRefusesARootThatHoldsTheHome(t *testing.T) {
	for _, tc := range []struct {
		name string
		root func(g *rig) string
	}{
		{"the home", func(g *rig) string { return g.home }},
		{"above the home", func(g *rig) string { return filepath.Dir(g.home) }},
		{"a link to the home", func(g *rig) string {
			link := filepath.Join(g.root, "panel")
			if err := os.Symlink(g.home, link); err != nil {
				g.t.Fatal(err)
			}
			g.m.Links = map[string]string{link: g.home}
			return link
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newLayoutRig(t)
			root := tc.root(g)
			g.m.Vars["AACP_ROOT"] = root
			if err := os.Chmod(g.home, 0o755); err != nil {
				t.Fatal(err)
			}
			listing := func() []string {
				var out []string
				_ = filepath.WalkDir(filepath.Dir(g.home), func(p string, d os.DirEntry, err error) error {
					if err == nil {
						info, _ := d.Info()
						out = append(out, p+" "+info.Mode().String())
					}
					return nil
				})
				return out
			}
			before := listing()
			f := failedWith(t, g.do(g.step("layout")), root+" cannot hold the panel's configuration: it is the home "+g.home+" or above it")
			if !slices.Contains(f.Fix, rootFix) {
				t.Errorf("the refusal says no way out: %v", f.Fix)
			}
			if after := listing(); !slices.Equal(after, before) {
				t.Errorf("the refused step changed the home:\n%s\nagainst\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
			}
			if _, err := os.Stat(filepath.Join(root, "layout")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a marker appeared: %v", err)
			}
			if lines := g.lines(); len(lines) != 0 {
				t.Errorf("the refused step left lines: %q", lines)
			}
		})
	}
}

// A home an earlier installer laid out as the root looks complete — private,
// marked, its directories in place — and is still refused, not passed over.
func TestLayoutRefusesAHomeLaidOutEarlier(t *testing.T) {
	g := newLayoutRig(t)
	g.m.Vars["AACP_ROOT"] = g.home
	g.unguardedLayout(g.home)
	if err := os.Chmod(g.home, 0o700); err != nil {
		t.Fatal(err)
	}
	failedWith(t, g.do(g.step("layout")), g.home+" cannot hold the panel's configuration")
}

// The check of the machine says the same before the plan, so that
// ./install.sh plan stops there instead of at the step.
func TestInspectionRefusesARootThatHoldsTheHome(t *testing.T) {
	m := healthy()
	m.Vars["AACP_ROOT"] = home
	in := Inspect(m, clone)
	says(t, in, "✗ stop: the panel's configuration cannot go into "+home+": it is the home "+home+" or above it. "+rootFix)
	if in.Stops() == 0 {
		t.Error("the run goes on")
	}
	legacy := healthy()
	legacy.Vars["AACP_ROOT"] = home
	legacy.Files[home+"/.local/state/aacpanel-install/manifest.tsv"] = ""
	if in := Inspect(legacy, clone); in.Layout != 0 || in.Stops() != 0 {
		t.Errorf("an install without the marker was stopped: layout %d, %d stops", in.Layout, in.Stops())
	}
}

// Layout 1 moves the configuration alone: the description, the TLS answers
// and lego's account. The state, the binary and the units stay where every
// installation keeps them, and the units read the description where it is.
func TestFreshLayoutMovesOnlyTheConfiguration(t *testing.T) {
	g := newLayoutRig(t)
	root := g.in.paths().Root()
	hostEnv := filepath.Join(root, "config", "host", "host.env")
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	if g.in.hostEnvPath() != hostEnv {
		t.Fatalf("description at %s", g.in.hostEnvPath())
	}
	if err := g.do(g.step("hostenv")); err != nil {
		t.Fatal(err)
	}
	if got := hostcfg.Parse([]byte(g.read(hostEnv)))[hostcfg.StateDirEnv]; got != g.state {
		t.Errorf("the description names the state %q", got)
	}
	if _, err := os.Stat(g.in.stagedPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the description was staged for root: %v", err)
	}
	argv := g.rootMachine("dir\t" + g.state + "\tcreated")
	if !slices.Contains(argv, "--host-env") || slices.Contains(argv, "--staged") {
		t.Fatalf("root arguments %v", argv)
	}
	if err := g.do(g.step("root")); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(g.m.Ran, Command(argv[0], argv[1:]...)) {
		t.Fatalf("root part ran %v", g.m.Ran)
	}

	collector, err := g.in.collectorUnit()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"EnvironmentFile=-" + hostEnv, "ReadWritePaths=" + g.state, "ProtectHome=read-only"} {
		if !bytes.Contains(collector, []byte("\n"+want+"\n")) {
			t.Errorf("collector unit lacks %s:\n%s", want, collector)
		}
	}
	if bytes.Contains(collector, []byte("Environment=AACP_STATE_DIR")) {
		t.Errorf("collector unit pins the state:\n%s", collector)
	}
	execUnit, err := g.in.execUnit()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"EnvironmentFile=-" + hostEnv, "ExecStart=%h/bin/aacpanel-exec"} {
		if !bytes.Contains(execUnit, []byte("\n"+want+"\n")) {
			t.Errorf("executor unit lacks %s:\n%s", want, execUnit)
		}
	}

	if want := filepath.Join(g.home, "bin", "aacpanel-exec"); g.in.execPath() != want {
		t.Errorf("executor at %s, want %s", g.in.execPath(), want)
	}
	g.goBuild("executor")
	if err := g.do(g.step("exec-build")); err != nil {
		t.Fatal(err)
	}
	if g.read(filepath.Join(g.home, "bin", "aacpanel-exec")) != "executor" {
		t.Error("the executor is not on its place")
	}

	g.composeConfig(os.Getuid(), os.Getgid(), g.in.f().ExecDir())
	if err := g.do(g.step("envfile")); err != nil {
		t.Fatal(err)
	}
	env := hostcfg.Parse([]byte(g.read(g.in.dotEnvPath())))
	if env[HostCfgDirEnv] != filepath.Dir(hostEnv) || env[hostcfg.StateDirEnv] != g.state {
		t.Errorf("compose reads %s=%q, %s=%q", HostCfgDirEnv, env[HostCfgDirEnv], hostcfg.StateDirEnv, env[hostcfg.StateDirEnv])
	}

	if got := g.in.tlsConfigPath(); got != filepath.Join(root, "config", "tls", "lan-tls.json") {
		t.Errorf("TLS answers at %s", got)
	}
	if got := g.in.S.tlsBefore().State; got != filepath.Join(root, "config", "lego") {
		t.Errorf("lego keeps its account at %s", got)
	}
	for _, p := range []string{g.in.f().InstallDir, g.in.paths().State(), g.in.paths().Files()} {
		if withinRoot(root, p) {
			t.Errorf("%s is in the panel's root", p)
		}
	}
}

// The compose of the clone mounts the description from the key the installer
// wrote; mounted from elsewhere, the panel would read defaults silently.
func TestTheEnvFileCheckReadsWhereComposeMountsTheDescription(t *testing.T) {
	g := newLayoutRig(t)
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	g.says([]string{"docker", "compose", "config", "--format", "json"},
		`{"services":{"aacpanel":{"user":"`+strconv.Itoa(os.Getuid())+":"+strconv.Itoa(os.Getgid())+`","volumes":[`+
			`{"type":"bind","source":"`+g.state+`","target":"/host-config"},`+
			`{"type":"bind","source":"`+g.in.f().ExecDir()+`","target":"/run/aacpanel-exec"}]}}}`)
	failedWith(t, g.do(g.step("envfile")), `compose mounts "`+g.state+`" as the directory of the host description, not `+filepath.Dir(g.in.hostEnvPath()))
}

func TestAnUpgradeOfALegacyInstallKeepsItsLayout(t *testing.T) {
	g := newRig(t, mode(Upgrade))
	root := g.in.paths().Root()
	for _, step := range g.in.Steps() {
		if step.ID == "layout" {
			t.Fatal("a legacy upgrade creates the panel's root")
		}
	}
	if err := g.do(g.step("hostenv")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(g.in.stagedPath()); err != nil {
		t.Errorf("the description is not staged for the root part: %v", err)
	}
	if g.in.hostEnvPath() != filepath.Join(g.state, "host.env") {
		t.Errorf("description at %s", g.in.hostEnvPath())
	}
	shipped, err := os.ReadFile(filepath.Join("..", "..", "deploy", "systemd", "aacpanel-agent@.service"))
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.ReplaceAll(shipped, []byte(DefaultStateDir), []byte(g.state))
	if got, err := g.in.collectorUnit(); err != nil || !bytes.Equal(got, want) {
		t.Errorf("collector unit changed beyond its state directory: %v\n%s", err, got)
	}
	g.composeConfig(os.Getuid(), os.Getgid(), g.in.f().ExecDir())
	if err := g.do(g.step("envfile")); err != nil {
		t.Fatal(err)
	}
	if _, ok := hostcfg.Parse([]byte(g.read(g.in.dotEnvPath())))[HostCfgDirEnv]; ok {
		t.Errorf("a legacy .env names %s", HostCfgDirEnv)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a legacy install gained the panel's root: %v", err)
	}
}

// layoutInstalled is a layout 1 install with its configuration filled in,
// on record as the steps record it, over a layout already in place.
func (g *rig) layoutInstalled() (*Removal, string) {
	g.t.Helper()
	p := g.in.paths()
	lego := p.Lego()
	g.write(g.in.hostEnvPath(), "AACP_HOST=lab\n", 0o644)
	g.write(g.in.tlsConfigPath(), "{}\n", 0o600)
	g.write(filepath.Join(lego, "certificates", "panel.crt"), "certificate", 0o600)
	for _, e := range []Entry{
		{"hostenv", "file", g.in.hostEnvPath(), "created"},
		{"lan-tls", "file", lego, "data"},
		{"lan-tls", "file", g.in.tlsConfigPath(), "created"},
	} {
		if err := g.r.Manifest.Append(e); err != nil {
			g.t.Fatal(err)
		}
	}
	return g.installed("by-installer")
}

func TestUninstallOfLayoutRemovesItsRootLast(t *testing.T) {
	g := newLayoutRig(t)
	g.write(filepath.Join(g.in.paths().State(), "checklists", "s.json"), "{}", 0o600)
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	rm, original := g.layoutInstalled()
	root := g.in.paths().Root()
	if err := rm.Choose(nil, "", false); err != nil {
		t.Fatal(err)
	}
	var plan []string
	for _, row := range rm.Plan() {
		plan = append(plan, row.Text)
	}
	short := g.in.f().Short(root)
	if !slices.ContainsFunc(plan, func(l string) bool { return strings.Contains(l, "the panel's configuration "+short+" whole") }) {
		t.Errorf("the plan does not name the root:\n%s", strings.Join(plan, "\n"))
	}
	if rm.AsksContours() {
		t.Error("a root without contours asks about them")
	}
	for _, l := range append(rm.kept(), rm.Left()...) {
		if strings.Contains(l, root) || strings.Contains(l, short) {
			t.Errorf("the root is named as kept: %s", l)
		}
	}
	g.uninstall(rm, "remove", "--user", "u", "--state", g.state, "--linger")
	if got := g.read(filepath.Join(g.home, ".claude", "settings.json")); got != original {
		t.Errorf("claude settings were not restored: %s", got)
	}
	if _, err := ReadManifest(g.r.Manifest.Path); err != nil {
		t.Fatalf("the manifest went before the last step: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "layout")); err != nil {
		t.Fatalf("the marker went before the last step: %v", err)
	}
	lines := g.said()
	if err := g.do(rm.LastStep()); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{root, g.in.f().InstallDir, g.in.execPath()} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s remains: %v", p, err)
		}
	}
	// The data stays where every install keeps it unless chosen.
	for _, p := range []string{filepath.Join(g.state, "host.env"), filepath.Join(g.in.paths().State(), "checklists", "s.json")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s went without being chosen: %v", p, err)
		}
	}
	if !slices.Contains(*lines, "✓ "+g.in.f().Short(root)+" removed, the panel's configuration with it") {
		t.Errorf("the last step said:\n%s", strings.Join(*lines, "\n"))
	}
	if err := g.do(rm.LastStep()); err != nil {
		t.Errorf("a second removal: %v", err)
	}
}

// unguardedLayout is what an installer that let AACP_ROOT name the home left
// there: the configuration directories and the marker, on record.
func (g *rig) unguardedLayout(root string) {
	g.t.Helper()
	var entries []Entry
	for _, rel := range []string{"config", "config/host", "config/tls", "config/lego"} {
		dir := filepath.Join(root, rel)
		if err := os.Mkdir(dir, 0o700); err != nil {
			g.t.Fatal(err)
		}
		entries = append(entries, Entry{"layout", "dir", dir, "created"})
	}
	g.write(filepath.Join(root, "layout"), "1\n", 0o600)
	for _, e := range append(entries, Entry{"layout", "file", filepath.Join(root, "layout"), "created"}) {
		if err := g.r.Manifest.Append(e); err != nil {
			g.t.Fatal(err)
		}
	}
}

// AACP_ROOT may name any directory; uninstall takes it whole only when it
// holds the marker and is neither the home nor above it.
func TestUninstallLeavesARootThatHoldsTheHome(t *testing.T) {
	for _, tc := range []struct {
		name string
		root func(g *rig) string
	}{
		{"the home", func(g *rig) string { return g.home }},
		{"above the home", func(g *rig) string { return filepath.Dir(g.home) }},
		{"a link to the home", func(g *rig) string {
			link := filepath.Join(g.root, "panel")
			if err := os.Symlink(g.home, link); err != nil {
				g.t.Fatal(err)
			}
			g.m.Links = map[string]string{link: g.home}
			return link
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newLayoutRig(t)
			root := tc.root(g)
			g.m.Vars["AACP_ROOT"] = root
			g.unguardedLayout(root)
			rm, _ := g.layoutInstalled()
			if rm.paths.Root() != root {
				t.Fatalf("the removal resolves the root to %s", rm.paths.Root())
			}
			if err := rm.Choose(nil, "", false); err != nil {
				t.Fatal(err)
			}
			g.uninstall(rm, "remove", "--user", "u", "--state", g.state, "--linger")
			lines := g.said()
			if err := g.do(rm.LastStep()); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{g.clone, filepath.Join(g.home, ".claude", "settings.json"), g.in.paths().Lego()} {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("%s went with the root: %v", p, err)
				}
			}
			// A root that stays is walked like any other place: what the
			// installer made in it goes, what it found or keeps as data stays.
			for _, p := range []string{g.in.execPath(), g.in.hostEnvPath(), filepath.Join(root, "layout")} {
				if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s remains: %v", p, err)
				}
			}
			if !slices.ContainsFunc(*lines, func(l string) bool {
				return strings.HasPrefix(l, "⚠ ") && strings.Contains(l, "is left: it is the home")
			}) {
				t.Errorf("the last step said:\n%s", strings.Join(*lines, "\n"))
			}
			if !slices.ContainsFunc(rm.Left(), func(l string) bool { return strings.Contains(l, "it is the home") }) {
				t.Errorf("the report does not name the root left:\n%s", strings.Join(rm.Left(), "\n"))
			}
		})
	}
}

func TestUninstallLeavesARootWithoutItsMarker(t *testing.T) {
	g := newLayoutRig(t)
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	rm, _ := g.layoutInstalled()
	root := g.in.paths().Root()
	held := g.contoursIn(root)
	if err := os.Remove(filepath.Join(root, "layout")); err != nil {
		t.Fatal(err)
	}
	if err := rm.Choose(nil, "", false); err != nil {
		t.Fatal(err)
	}
	// The root stays whole, so its contours are no question of their own.
	if rm.AsksContours() {
		t.Error("the contours of a root that stays anyway are asked about")
	}
	g.uninstall(rm, "remove", "--user", "u", "--state", g.state, "--linger")
	if left := strings.Join(rm.Left(), "\n"); strings.Contains(left, strings.ToLower(Contours.Label)) {
		t.Errorf("the report names the contours of a root that stays anyway:\n%s", left)
	}
	lines := g.said()
	if err := g.do(rm.LastStep()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(g.in.paths().Lego()); err != nil {
		t.Errorf("a root without its marker went: %v", err)
	}
	if !slices.Contains(*lines, "⚠ "+g.in.f().Short(root)+" is left: no layout marker in it, so not removed") {
		t.Errorf("the last step said:\n%s", strings.Join(*lines, "\n"))
	}
	for _, p := range held {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s of a root that stays went: %v", p, err)
		}
	}
}

// contoursIn puts a working contour in the panel's root: the sign-in of an
// account, and a transcript its accounts share.
func (g *rig) contoursIn(root string) []string {
	g.t.Helper()
	of := filepath.Join(root, contourhome.Dir, "work", "claude")
	held := []string{filepath.Join(of, "accounts", "a", ".credentials.json"), filepath.Join(of, "shared", "projects", "p", "s.jsonl")}
	for _, p := range held {
		g.write(p, "{}", 0o600)
	}
	return held
}

// TestUninstallKeepsTheContoursOfAccounts: the contours in the panel's root
// are a question of their own, which Enter answers by keeping them; the rest
// of the root goes, the panel goes out of the contours kept, and the report
// names what stayed and where.
func TestUninstallKeepsTheContoursOfAccounts(t *testing.T) {
	g := newLayoutRig(t)
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	rm, _ := g.layoutInstalled()
	root := g.in.paths().Root()
	short := g.in.f().Short(root)
	held := g.contoursIn(root)
	claude, codex := g.workingContour(root, g.in.wiring())
	g.says(MCPRemove(g.nativeClaude()), "")
	if !rm.AsksContours() {
		t.Fatal("the contours of accounts are not asked about")
	}
	if q := rm.ContoursQuestion(); q.Default != no || q.Flag != "--purge-contours" {
		t.Errorf("the question about the contours takes %q by Enter and %q on a command line", q.Default, q.Flag)
	}
	if err := rm.Choose(nil, "", false); err != nil {
		t.Fatal(err)
	}
	var plan []string
	for _, row := range rm.Plan() {
		plan = append(plan, row.Text)
	}
	for _, w := range []string{"the panel's configuration " + short + ", all but contours/:", short + "/contours: the contours of accounts — sign-ins, transcripts, memory"} {
		if !slices.ContainsFunc(plan, func(l string) bool { return strings.Contains(l, w) }) {
			t.Errorf("the plan does not say %q:\n%s", w, strings.Join(plan, "\n"))
		}
	}
	if slices.ContainsFunc(plan, func(l string) bool { return strings.Contains(l, short+" whole") }) {
		t.Errorf("the plan takes the root whole:\n%s", strings.Join(plan, "\n"))
	}
	g.uninstall(rm, "remove", "--user", "u", "--state", g.state, "--linger")
	g.unwired(claude, codex)
	left := strings.Join(rm.Left(), "\n")
	if w := short + "/contours, the contours of accounts (sign-ins, transcripts, memory), all that is left of " + short + ": rm -r " + short; !strings.Contains(left, w) {
		t.Errorf("the report of what is left does not say %q:\n%s", w, left)
	}
	lines := g.said()
	if err := g.do(rm.LastStep()); err != nil {
		t.Fatal(err)
	}
	for _, p := range held {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s went without being chosen: %v", p, err)
		}
	}
	if names, err := os.ReadDir(root); err != nil || len(names) != 1 || names[0].Name() != contourhome.Dir {
		t.Errorf("the root holds %v besides the contours: %v", names, err)
	}
	if !slices.Contains(*lines, "✓ "+short+": the panel's configuration removed, "+short+"/contours kept") {
		t.Errorf("the last step said:\n%s", strings.Join(*lines, "\n"))
	}
	if _, err := os.Stat(g.in.f().InstallDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the installer's directory remains: %v", err)
	}
}

// TestUninstallDeletesTheContoursChosen: the contours chosen go with the
// root, only with the host name typed as for any data, and the report has
// nothing left to name of them.
func TestUninstallDeletesTheContoursChosen(t *testing.T) {
	g := newLayoutRig(t)
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	rm, _ := g.layoutInstalled()
	root := g.in.paths().Root()
	g.contoursIn(root)
	for _, c := range []struct {
		typed string
		yes   bool
		err   error
	}{{"", false, ErrNotTyped}, {"helios", false, ErrNotTyped}, {"", true, nil}, {"lab", false, nil}} {
		if err := rm.Choose([]string{Contours.ID}, c.typed, c.yes); !errors.Is(err, c.err) {
			t.Errorf("typed %q, yes %v: %v", c.typed, c.yes, err)
		}
	}
	g.uninstall(rm, "remove", "--user", "u", "--state", g.state, "--linger")
	if left := strings.Join(rm.Left(), "\n"); strings.Contains(left, g.in.f().Short(root)+"/"+contourhome.Dir) {
		t.Errorf("the report names the contours deleted:\n%s", left)
	}
	if err := g.do(rm.LastStep()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the root remains with the contours chosen: %v", err)
	}
}

// TestUninstallNamesTheCopiesOfTheContours: the copies the guard set aside
// in a contour rolled back, and the homes the accounts deleted before it
// left, lie in the installer's own directory, which goes whole; the plan
// names them before anything is chosen, and the last step warns as it takes
// them. Without them, neither says a word of them.
// A rollback of the migration leaves the root of layout 1 where a home of
// agy the panel kept still lives in it. The removal at layout 0 has no record
// of it: it names it in the plan and at its end, and leaves it.
func TestUninstallNamesTheRootARollbackLeft(t *testing.T) {
	for _, left := range []bool{false, true} {
		t.Run(map[bool]string{false: "no root", true: "root left"}[left], func(t *testing.T) {
			g := newRig(t)
			rm, _ := g.installed("by-installer")
			root := g.in.layoutAt(1).Root
			home := filepath.Join(root, contourhome.Dir, "work", "agy", "accounts", "w")
			if left {
				g.write(filepath.Join(home, "config", "mcp_config.json"), "{}", 0o600)
			}
			if err := rm.Choose(nil, "", false); err != nil {
				t.Fatal(err)
			}
			var plan []string
			for _, row := range rm.Plan() {
				plan = append(plan, row.Text)
			}
			named := slices.ContainsFunc(plan, func(l string) bool { return strings.Contains(l, g.in.f().Short(root)+": "+strayWhy) })
			lines := g.said()
			if err := g.do(rm.LastStep()); err != nil {
				t.Fatal(err)
			}
			warned := slices.Contains(*lines, "⚠ "+g.in.f().Short(root)+" is left: "+strayWhy)
			if named != left || warned != left {
				t.Errorf("a root left %v: named %v in the plan\n%s\nwarned %v at the end\n%s",
					left, named, strings.Join(plan, "\n"), warned, strings.Join(*lines, "\n"))
			}
			if left && !there(home) {
				t.Error("the removal took the home of agy along")
			}
		})
	}
}

func TestUninstallNamesTheCopiesOfTheContours(t *testing.T) {
	for _, kept := range []struct{ dir, what string }{
		{"contour-detached", "the copies the guard set aside in the contours rolled back"},
		{"contour-accounts", "the homes of the accounts a rollback took out of the contours, the sign-ins of claude and codex in them"},
		{"", ""},
	} {
		t.Run(map[string]string{"contour-detached": "copies kept", "contour-accounts": "homes kept", "": "nothing kept"}[kept.dir], func(t *testing.T) {
			g := newLayoutRig(t)
			if err := g.do(g.step("layout")); err != nil {
				t.Fatal(err)
			}
			rm, _ := g.layoutInstalled()
			backups := filepath.Join(g.in.f().InstallDir, "backups")
			if kept.dir != "" {
				if err := os.MkdirAll(filepath.Join(backups, kept.dir, "~%2F.claude-work", "20261203T120000Z", "work"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := rm.Choose(nil, "", false); err != nil {
				t.Fatal(err)
			}
			var plan []string
			for _, row := range rm.Plan() {
				plan = append(plan, row.Text)
			}
			lines := g.said()
			if err := g.do(rm.LastStep()); err != nil {
				t.Fatal(err)
			}
			for _, kind := range []struct{ dir, what string }{
				{"contour-detached", "the copies the guard set aside in the contours rolled back"},
				{"contour-accounts", "the homes of the accounts a rollback took out of the contours, the sign-ins of claude and codex in them"},
			} {
				short := g.in.f().Short(filepath.Join(backups, kind.dir))
				named := slices.ContainsFunc(plan, func(l string) bool {
					return strings.Contains(l, "with it "+short+": "+kind.what)
				})
				if named != (kind.dir == kept.dir) {
					t.Errorf("with %q kept the plan names %s %v:\n%s", kept.dir, kind.dir, named, strings.Join(plan, "\n"))
				}
				warned := slices.Contains(*lines, "⚠ "+short+" goes with "+g.in.f().Short(g.in.f().InstallDir)+": "+kind.what)
				if warned != (kind.dir == kept.dir) {
					t.Errorf("with %q kept the last step warned of %s %v:\n%s", kept.dir, kind.dir, warned, strings.Join(*lines, "\n"))
				}
			}
			if _, err := os.Stat(g.in.f().InstallDir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the installer's directory remains: %v", err)
			}
		})
	}
}
