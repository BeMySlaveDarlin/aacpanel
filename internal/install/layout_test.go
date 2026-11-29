package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/hostcfg"
)

func TestInspectionSelectsTheInstalledLayout(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  map[string]string
		layout int
		mode   Mode
	}{
		{"fresh", nil, 1, Fresh},
		{"legacy manifest", map[string]string{home + "/.local/state/aacpanel-install/manifest.tsv": ""}, 0, Upgrade},
		{"marked", map[string]string{home + "/.aacpanel/layout": "1\n", home + "/.aacpanel/install/manifest.tsv": ""}, 1, Upgrade},
		{"interrupted before marker", map[string]string{home + "/.aacpanel/install/manifest.tsv": ""}, 1, Upgrade},
		{"legacy adopt", map[string]string{clone + "/.env": "AACP_STATE_DIR=/srv/panel\n"}, 0, Adopt},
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
			p := in.Facts.paths(m.Env)
			if in.InstallDir != p.Install() {
				t.Fatalf("manifest directory %s, want %s", in.InstallDir, p.Install())
			}
			wantState := p.HostState()
			if tc.mode == Adopt {
				wantState = "/srv/panel"
			}
			if in.StateDir != wantState {
				t.Errorf("state %s, want %s", in.StateDir, wantState)
			}
			if _, ok := m.Files[p.Root()+"/layout"]; ok != (tc.name == "marked") {
				t.Error("inspection changed the marker")
			}
		})
	}
}

func newLayoutRig(t *testing.T) *rig {
	t.Helper()
	g := newRig(t)
	g.journal.Close()
	if err := os.RemoveAll(g.in.f().InstallDir); err != nil {
		t.Fatal(err)
	}
	g.in.S.Facts.Layout = 1
	p := g.in.paths()
	g.state = p.HostState()
	g.in.S.Facts.StateDir = g.state
	g.in.S.Facts.InstallDir = p.Install()
	g.in.S.given["state"] = Given{Value: g.state, Source: "recommended"}
	man, err := OpenManifest(p.Install())
	if err != nil {
		t.Fatal(err)
	}
	g.r.Manifest = man
	return g
}

func TestFreshLayoutCreatesDirectoriesBeforePublishingMarker(t *testing.T) {
	g := newLayoutRig(t)
	p := g.in.paths()
	ids := []string{}
	for _, step := range g.in.Steps() {
		ids = append(ids, step.ID)
	}
	if len(ids) == 0 || ids[0] != "layout" || slices.Contains(ids, "cctm") {
		t.Fatalf("steps %v", ids)
	}
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	if got := g.read(filepath.Join(p.Root(), "layout")); got != "1\n" {
		t.Errorf("marker %q", got)
	}
	for _, dir := range []string{"bin", "host", "state", "stream", "files", "config", "cache", "install"} {
		if st, err := os.Stat(filepath.Join(p.Root(), dir)); err != nil || !st.IsDir() {
			t.Errorf("directory %s missing: %v", dir, err)
		}
	}
	entries, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	markerAt := slices.IndexFunc(entries, func(e Entry) bool { return e.Target == filepath.Join(p.Root(), "layout") })
	for i, e := range entries {
		if e.Kind == string(Dir) && i > markerAt {
			t.Error("marker recorded before a directory")
		}
	}
	if markerAt < 0 {
		t.Error("marker is not recorded")
	}
	if !g.already(g.step("layout")) {
		t.Error("second run changed a complete layout")
	}
}

func TestAnUnfinishedLayoutPublishesNoMarker(t *testing.T) {
	g := newLayoutRig(t)
	p := g.in.paths()
	g.write(filepath.Join(p.Root(), "state"), "another file", 0o600)
	if err := g.do(g.step("layout")); err == nil {
		t.Fatal("a file in place of a directory was accepted")
	}
	if _, err := os.Stat(filepath.Join(p.Root(), "layout")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unfinished layout published its marker: %v", err)
	}
}

func TestFreshLayoutWritesResolvedPaths(t *testing.T) {
	g := newLayoutRig(t)
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	g.goBuild("executor")
	if err := g.do(g.step("exec-build")); err != nil {
		t.Fatal(err)
	}
	if g.read(g.in.execPath()) != "executor" {
		t.Error("executor absent from the resolved path")
	}
	if err := g.do(g.step("hostenv")); err != nil {
		t.Fatal(err)
	}
	if got := hostcfg.Parse([]byte(g.read(g.in.hostEnvPath())))[hostcfg.StateDirEnv]; got != g.state {
		t.Errorf("host state %s", got)
	}
	collector, err := g.in.collectorUnit()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"EnvironmentFile=-" + g.state + "/host.env", "ReadWritePaths=" + g.state, "Environment=AACP_STATE_DIR=" + g.state, "ProtectHome=read-only"} {
		if !bytes.Contains(collector, []byte(want+"\n")) {
			t.Errorf("collector lacks %s", want)
		}
	}
	execUnit, err := g.in.execUnit()
	if err != nil {
		t.Fatal(err)
	}
	timers, err := g.in.timerUnits("aacpanel-codex-update.service", "aacpanel-codex-update.timer")
	if err != nil {
		t.Fatal(err)
	}
	for _, unit := range [][]byte{execUnit, timers["aacpanel-codex-update.service"]} {
		if !bytes.Contains(unit, []byte("ExecStart="+g.in.execPath())) || bytes.Contains(unit, []byte("%h/bin/")) {
			t.Errorf("executor path missing:\n%s", unit)
		}
	}
	g.composeConfig(os.Getuid(), os.Getgid(), g.in.f().ExecDir())
	if err := g.do(g.step("envfile")); err != nil {
		t.Fatal(err)
	}
	env := hostcfg.Parse([]byte(g.read(g.in.dotEnvPath())))
	if env["AACP_STATE_DIR"] != g.state || env["AACP_EXEC_DIR"] != g.in.f().ExecDir() {
		t.Errorf("compose paths %v", env)
	}
	before := g.in.S.tlsBefore()
	if before.State != filepath.Join(g.in.paths().Config(), "lego") || g.in.tlsConfigPath() != filepath.Join(g.in.paths().Config(), "lan-tls.json") {
		t.Errorf("TLS paths %+v", before)
	}
	for _, v := range g.in.S.tlsVars(filepath.Join(before.State, "certificates", "panel.example.org.crt")) {
		if v.Key == "AACP_TLS_DIR" && v.Value != filepath.Join(before.State, "certificates") {
			t.Errorf("TLS mount %s", v.Value)
		}
	}
	w := g.in.wiring()
	wired, _, err := Wire([]byte("{}"), w)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(wired, []byte(g.in.execPath())) || bytes.Contains(wired, []byte("AACP_STATE_DIR=")) {
		t.Errorf("claude wiring %s", wired)
	}
	hooks, _, _, err := WireCodex(nil, nil, codexHooksFile(filepath.Join(g.home, ".codex")), w)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(hooks, []byte(g.in.execPath())) || bytes.Contains(hooks, []byte("AACP_STATE_DIR=")) {
		t.Errorf("codex wiring %s", hooks)
	}
	if want := g.in.mcpWant(); want.Command != g.in.execPath() || len(want.Env) != 0 {
		t.Errorf("MCP %+v", want)
	}
	g.in.S.given["state"] = Given{Value: filepath.Join(g.root, "custom")}
	if !strings.Contains(g.in.wiring().command(kitHook{State: true, Hook: "prompt-stamp"}), "AACP_STATE_DIR="+filepath.Join(g.root, "custom")) {
		t.Error("custom host path absent from hook")
	}
}

func TestNewLayoutUninstallRemovesItsRootLast(t *testing.T) {
	g := newLayoutRig(t)
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	root := g.in.paths().Root()
	for _, rel := range []string{"host/state.json", "state/secrets/token", "stream/parents/id", "files/upload", "config/lego/certificates/panel.crt", "cache/install/gomod/m@v1/go.mod"} {
		g.write(filepath.Join(root, rel), "panel data", 0o400)
	}
	rm, original := g.installed("by-installer")
	rm.Entries = append(rm.Entries, Entry{Step: "lan-tls", Kind: string(File), Target: filepath.Join(root, "config", "lego"), Meta: "data"})
	if err := rm.Choose([]string{"db", "env"}, "", true); err != nil {
		t.Fatal(err)
	}
	g.uninstall(rm, "remove", "--user", "u", "--state", g.state, "--linger")
	if got := g.read(filepath.Join(g.home, ".claude", "settings.json")); got != original {
		t.Errorf("claude settings were not restored: %s", got)
	}
	if got := g.read(codexConfigFile(filepath.Join(g.home, ".codex"))); got != codexOrig {
		t.Errorf("codex config was not restored: %s", got)
	}
	if _, err := ReadManifest(g.r.Manifest.Path); err != nil {
		t.Fatalf("manifest disappeared before the last step: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "layout")); err != nil {
		t.Fatalf("marker disappeared while removal still used paths: %v", err)
	}
	if err := g.do(rm.LastStep()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("panel root remains: %v", err)
	}
	for _, path := range []string{g.in.execUnitPath(), filepath.Join(g.home, "bin"), filepath.Join(g.home, ".local", "state", "aacpanel-install"), g.in.dotEnvPath()} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("panel trace remains at %s: %v", path, err)
		}
	}
	if err := g.do(rm.LastStep()); err != nil {
		t.Errorf("second removal: %v", err)
	}
}

func TestLegacyLayoutKeepsDeliveredPathsAndSteps(t *testing.T) {
	g := newRig(t, mode(Upgrade))
	p := g.in.paths()
	if p.Executor() != filepath.Join(g.home, "bin", "aacpanel-exec") {
		t.Errorf("legacy executor %s", p.Executor())
	}
	for _, step := range g.in.Steps() {
		if step.ID == "layout" {
			t.Fatal("legacy upgrade creates a new layout")
		}
	}
	g.in.S.given["state"] = Given{Value: DefaultStateDir}
	for _, get := range []func() ([]byte, error){g.in.collectorUnit, g.in.execUnit} {
		raw, err := get()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(".aacpanel")) {
			t.Errorf("legacy unit changed layout: %s", raw)
		}
	}
	if _, err := os.Stat(filepath.Join(p.Root(), "layout")); !errors.Is(err, os.ErrNotExist) {
		t.Error("legacy installation gained a marker")
	}
}

func TestLayoutMakesAnExistingRootPrivate(t *testing.T) {
	g := newLayoutRig(t)
	root := g.in.paths().Root()
	if err := os.Chmod(g.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(root); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("root is not private: %v, %v", st, err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if g.already(g.step("layout")) {
		t.Fatal("a public root was accepted as complete")
	}
	if st, err := os.Stat(root); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("root was not repaired: %v, %v", st, err)
	}
}

func TestFreshExternalStateIsCreatedAsRoot(t *testing.T) {
	g := newLayoutRig(t)
	g.state = filepath.Join(g.root, "external-state")
	g.in.S.Facts.StateDir = g.state
	g.in.S.given["state"] = Given{Value: g.state, Source: "flag"}
	if slices.Contains(g.in.layoutDirs(), g.state) {
		t.Fatal("the user layout step owns external state")
	}
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(g.state); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the layout step created external state: %v", err)
	}
	section, found := "", false
	for _, row := range g.in.S.Plan() {
		if row.Head {
			section = row.Text
		}
		if row.Text == "  · "+g.state+", owner u" {
			found = true
			if section != "As root — one sudo" {
				t.Errorf("external state is listed under %s", section)
			}
		}
	}
	if !found {
		t.Error("plan omits the external directory")
	}
	if !strings.Contains(strings.ToLower(g.in.rootSays()), strings.ToLower("creates "+g.state+" for u")) {
		t.Errorf("root description omits state creation: %s", g.in.rootSays())
	}
	if err := g.do(g.step("hostenv")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(g.in.stagedPath()); err != nil {
		t.Fatalf("external host description was not staged: %v", err)
	}
	root := g.rootMachine("dir\t"+g.state+"\tcreated", "file\t"+g.in.hostEnvPath()+"\tcreated")
	if slices.Contains(root, "--user-state") {
		t.Fatal("root arguments require user-created external state")
	}
	if !slices.Contains(root, "--state-env") {
		t.Fatal("collector environment is not pinned")
	}
	if err := g.do(g.step("root")); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(g.m.Ran, Command(root[0], root[1:]...)) {
		t.Fatalf("root did not receive its state arguments: %v", g.m.Ran)
	}
	if !slices.ContainsFunc(g.lines(), func(line string) bool { return line == "dir "+g.state+" created" }) {
		t.Error("root state creation is not recorded")
	}
	unit, err := g.in.collectorUnit()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Environment=AACP_STATE_DIR=" + g.state, "ReadWritePaths=" + g.state} {
		if !bytes.Contains(unit, []byte(want+"\n")) {
			t.Errorf("collector lacks %s", want)
		}
	}
	entries, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	rm := NewRemoval(g.m, g.in.f(), entries, "")
	if !slices.Contains(rm.Left(), g.state+": sudo rm -r "+g.state) {
		t.Error("uninstall omits the external state left behind")
	}
	if err := rm.Choose([]string{"state"}, "", true); err != nil {
		t.Fatal(err)
	}
	args, any := rm.RootArgs()
	if !any || !slices.Contains(args, "--purge-state") {
		t.Errorf("uninstall does not purge external state: %v", args)
	}
}
