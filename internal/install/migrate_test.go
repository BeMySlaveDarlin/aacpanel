package install

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/hostcfg"
)

// moveRig is an install of layout 0 with every piece of its configuration,
// what names each piece, a file of somebody else's beside them, and a
// machine that answers the commands of a move.
type moveRig struct {
	*rig
	from, to      panelLayout
	foreignFile   string
	collectorWas  string
	collectorMove string
}

func newMoveRig(t *testing.T) *moveRig {
	t.Helper()
	g := &moveRig{rig: newRig(t, mode(Upgrade))}
	g.from, g.to = g.in.layoutAt(0), g.in.layoutAt(1)
	host, tls, lego := g.from.thing(thingHost).Path, g.from.thing(thingTLS).Path, g.from.thing(thingLego).Path
	g.write(host, "AACP_HOST=lab\nAACP_REPO="+g.clone+"\n", 0o644)
	answers, _ := json.MarshalIndent(lanTLS{Domain: "panel.example.org", Email: "owner@example.org", State: lego, Provider: "exec", Hook: "/usr/local/bin/dns-hook"}, "", "  ")
	g.write(tls, string(answers)+"\n", 0o600)
	g.write(filepath.Join(lego, "certificates", "panel.example.org.crt"), "certificate", 0o600)
	if err := os.Chmod(lego, 0o700); err != nil {
		t.Fatal(err)
	}
	g.foreignFile = filepath.Join(filepath.Dir(tls), "brief-guide.md")
	g.write(g.foreignFile, "a guide of the person's own", 0o644)
	exec, err := g.in.execUnit()
	if err != nil {
		t.Fatal(err)
	}
	g.write(g.in.execUnitPath(), string(exec), 0o644)
	g.write(filepath.Join(g.in.userUnitDir(), tlsService), "[Service]\nExecStart=/usr/bin/lego --accept-tos --email owner@example.org --path "+lego+
		" --dns exec --domains panel.example.org renew --days 30\n", 0o644)
	g.write(g.in.dotEnvPath(), "AACP_SECRET=s3cr3t\nAACP_DB_PASSWORD=db-pass\n#AACP_HOSTCFG_DIR=/home/user/.aacpanel/config/host\nAACP_STATE_DIR="+g.state+
		"\nAACP_TLS_DIR="+lego+"/certificates\nAACP_TLS_CERT=/tls/panel.example.org.crt\n", 0o600)
	unit, err := g.in.collectorUnit()
	if err != nil {
		t.Fatal(err)
	}
	g.collectorWas = string(unit)
	g.collectorMove = strings.Replace(g.collectorWas, "EnvironmentFile=-"+host, "EnvironmentFile=-"+g.to.thing(thingHost).Path, 1)
	g.m.Files[collectorUnitPath] = g.collectorWas

	script := filepath.Join(g.clone, "deploy/install/root.sh")
	apply := []string{"sudo", "-n", "bash", script, "apply", "--user", "u", "--state", g.state, "--host-env", g.to.thing(thingHost).Path}
	back := []string{"sudo", "-n", "bash", script, "apply", "--user", "u", "--state", g.state}
	g.says(apply, "MANIFEST\tsysunit\t"+collectorUnitPath+"\treplaced sha=moved\n")
	g.m.Effects[Command(apply[0], apply[1:]...)] = func(Cmd) error { g.m.Files[collectorUnitPath] = g.collectorMove; return nil }
	g.says(back, "MANIFEST\tsysunit\t"+collectorUnitPath+"\treplaced sha=back\n")
	g.m.Effects[Command(back[0], back[1:]...)] = func(Cmd) error { g.m.Files[collectorUnitPath] = g.collectorWas; return nil }
	g.says([]string{"sudo", "-n", "bash", script, "restart-agent", "--user", "u"}, "")
	g.says([]string{"systemctl", "--user", "daemon-reload"}, "")
	g.says([]string{"systemctl", "--user", "restart", execService}, "")
	g.says([]string{"docker", "inspect", "-f", "{{.Name}} {{.Id}} {{.State.StartedAt}}", "aacpanel", "aacpanel-db", "aacpanel-socket-proxy"},
		"/aacpanel panel-id earlier\n/aacpanel-db db-id earlier\n/aacpanel-socket-proxy proxy-id earlier\n")
	g.says([]string{"docker", "compose", "up", "-d"}, "")
	newHost := g.to.thing(thingHost).Path
	g.says([]string{"systemctl", "--user", "show", "-p", "EnvironmentFiles", execService}, "EnvironmentFiles="+newHost+" (ignore_errors=yes)\n")
	g.says([]string{"systemctl", "show", "-p", "EnvironmentFiles", g.in.agent()}, "EnvironmentFiles="+newHost+" (ignore_errors=yes)\n")
	g.says([]string{"docker", "inspect", "-f", "{{range .Mounts}}{{.Destination}}={{.Source}} {{end}}", "aacpanel"},
		"/host-state="+g.state+" /host-config="+filepath.Dir(newHost)+" \n")
	return g
}

// migrate runs an action the way the command does, and gives what it said.
func (g *moveRig) migrate(action string) ([]string, error) {
	g.t.Helper()
	steps, err := g.in.MigrateSteps(action)
	if err != nil {
		return nil, err
	}
	lines := g.said()
	err = Perform(g.r, steps)
	return *lines, err
}

// snapshot is every file, link and directory the move may touch, with its
// mode and its bytes: the home without the installer's own record, the
// state directory, and the collector's unit.
func (g *moveRig) snapshot() map[string]string {
	g.t.Helper()
	out := map[string]string{collectorUnitPath: g.m.Files[collectorUnitPath]}
	for _, root := range []string{g.home, g.state} {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p == g.in.f().InstallDir {
				return filepath.SkipDir
			}
			info, _ := d.Info()
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				dest, _ := os.Readlink(p)
				out[p] = "link " + dest
			case d.IsDir():
				out[p] = "dir " + info.Mode().Perm().String()
			default:
				raw, _ := os.ReadFile(p)
				out[p] = info.Mode().Perm().String() + " " + string(raw)
			}
			return nil
		})
	}
	return out
}

func diff(a, b map[string]string) []string {
	var out []string
	for k, v := range a {
		if b[k] != v {
			out = append(out, k+": "+v+" → "+b[k])
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k+": new")
		}
	}
	slices.Sort(out)
	return out
}

func TestMigratePlanChangesNothing(t *testing.T) {
	g := newMoveRig(t)
	before := g.snapshot()
	said, err := g.migrate("plan")
	if err != nil {
		t.Fatal(err)
	}
	if d := diff(before, g.snapshot()); len(d) > 0 {
		t.Errorf("the plan changed the machine: %v", d)
	}
	text := strings.Join(said, "\n")
	for _, want := range []string{
		"host: " + g.in.short(g.from.thing(thingHost).Path) + " → " + g.in.short(g.to.thing(thingHost).Path),
		"tls: ", "lego: ", "aacpanel-agent@.service EnvironmentFile", "as root, one sudo", ".env AACP_HOSTCFG_DIR",
		"aacpanel-lego.service --path", "tls state", "restarted: ", "stays, not the panel's: " + g.in.short(g.foreignFile),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the plan does not say %q:\n%s", want, text)
		}
	}
}

func TestMigrateApplyMovesTheConfigurationAndMarksLast(t *testing.T) {
	g := newMoveRig(t)
	said, err := g.migrate("apply")
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	for _, name := range []string{thingHost, thingTLS, thingLego} {
		from, to := g.from.thing(name), g.to.thing(name)
		st, err := os.Lstat(to.Path)
		if err != nil || st.Mode()&fs.ModeSymlink != 0 || st.IsDir() != to.Dir {
			t.Errorf("%s is not at %s: %v", name, to.Path, err)
		}
		if dest, err := os.Readlink(from.Path); err != nil || dest != to.Path {
			t.Errorf("%s left no link at %s: %q, %v", name, from.Path, dest, err)
		}
	}
	for _, d := range g.to.Dirs {
		if st, err := os.Stat(d.Path); err != nil || st.Mode().Perm() != d.Mode {
			t.Errorf("%s: %v, %v", d.Path, st, err)
		}
	}
	newHost, newLego := g.to.thing(thingHost).Path, g.to.thing(thingLego).Path
	if !strings.Contains(g.read(g.in.execUnitPath()), "\nEnvironmentFile=-"+newHost+"\n") {
		t.Errorf("the executor's unit:\n%s", g.read(g.in.execUnitPath()))
	}
	if !strings.Contains(g.read(filepath.Join(g.in.userUnitDir(), tlsService)), " --path "+newLego+" ") {
		t.Error("the lego unit names the old directory")
	}
	var answers lanTLS
	if err := json.Unmarshal([]byte(g.read(g.to.thing(thingTLS).Path)), &answers); err != nil || answers.State != newLego {
		t.Errorf("the TLS answers give lego %q, %v", answers.State, err)
	}
	env := hostcfg.Parse([]byte(g.read(g.in.dotEnvPath())))
	if env[HostCfgDirEnv] != filepath.Dir(newHost) || env["AACP_TLS_DIR"] != newLego+"/certificates" || env["AACP_TLS_CERT"] != "/tls/panel.example.org.crt" {
		t.Errorf("the .env reads %v", env)
	}
	if g.m.Files[collectorUnitPath] != g.collectorMove {
		t.Errorf("the collector's unit:\n%s", g.m.Files[collectorUnitPath])
	}
	if g.read(g.to.Marker) != "1\n" || pathsFor(g.m.Env, g.home).Layout() != 1 {
		t.Error("the marker does not select layout 1")
	}
	if g.read(g.foreignFile) != "a guide of the person's own" || there(filepath.Join(g.to.Root, "config", "tls", "brief-guide.md")) {
		t.Error("a file that is not the panel's moved")
	}
	if !slices.Contains(said, "· stays, not the panel's: "+g.in.short(g.foreignFile)) {
		t.Errorf("the report does not name the file left:\n%s", strings.Join(said, "\n"))
	}
	// The marker follows every change of the move; only restarts come after.
	es, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	markerAt := slices.IndexFunc(es, func(e Entry) bool { return e.Target == g.to.Marker })
	if markerAt < 0 {
		t.Fatal("the marker is not on record")
	}
	for _, e := range es[markerAt+1:] {
		t.Errorf("%s %s recorded after the marker", e.Kind, e.Target)
	}
}

func TestMigrateApplyGoesOnAfterAStop(t *testing.T) {
	g := newMoveRig(t)
	apply := []string{"sudo", "-n", "bash", filepath.Join(g.clone, "deploy/install/root.sh"), "apply", "--user", "u", "--state", g.state, "--host-env", g.to.thing(thingHost).Path}
	effect := g.m.Effects[Command(apply[0], apply[1:]...)]
	delete(g.m.Effects, Command(apply[0], apply[1:]...))
	g.fails(apply, "sudo: a password is required")
	if _, err := g.migrate("apply"); err == nil {
		t.Fatal("a root part that failed went through")
	}
	if there(g.to.Marker) || pathsFor(g.m.Env, g.home).Layout() != 0 {
		t.Fatal("a move that stopped published the marker")
	}
	if !linked(g.from.thing(thingHost).Path, g.to.thing(thingHost).Path) {
		t.Fatal("the pieces moved before the stop are not linked")
	}
	g.says(apply, "MANIFEST\tsysunit\t"+collectorUnitPath+"\treplaced sha=moved\n")
	g.m.Effects[Command(apply[0], apply[1:]...)] = effect
	if said, err := g.migrate("apply"); err != nil {
		t.Fatalf("the second apply: %v\n%s", err, strings.Join(said, "\n"))
	}
	if said, err := g.migrate("verify"); err != nil {
		t.Fatalf("the move does not hold: %v\n%s", err, strings.Join(said, "\n"))
	}
	if n := len(g.in.migrateRecord().moved); n != 3 {
		t.Errorf("%d moves on record", n)
	}
}

func TestMigrateVerifyFindsAPieceMovedByHand(t *testing.T) {
	g := newMoveRig(t)
	if _, err := g.migrate("apply"); err != nil {
		t.Fatal(err)
	}
	if said, err := g.migrate("verify"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	host := g.to.thing(thingHost).Path
	if err := os.Rename(host, host+".aside"); err != nil {
		t.Fatal(err)
	}
	said, err := g.migrate("verify")
	if err == nil {
		t.Fatal("verify passed a description moved away")
	}
	if !slices.Contains(said, "✗ host: "+g.in.short(host)+" is there") {
		t.Errorf("verify said:\n%s", strings.Join(said, "\n"))
	}
}

// A machine without TLS has no lego to move. Every run makes the directory
// of each piece of the layout, lego's too, and an empty one at the new place
// moves nothing: verify holds, with lego not on the machine.
func TestMigrateVerifyHoldsWithoutTLS(t *testing.T) {
	g := newMoveRig(t)
	for _, p := range []string{g.from.thing(thingTLS).Path, g.from.thing(thingLego).Path, filepath.Join(g.in.userUnitDir(), tlsService)} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	g.write(g.in.dotEnvPath(), "AACP_SECRET=s3cr3t\nAACP_DB_PASSWORD=db-pass\nAACP_STATE_DIR="+g.state+"\n", 0o600)
	if said, err := g.migrate("apply"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if err := os.MkdirAll(g.to.thing(thingLego).Path, 0o700); err != nil {
		t.Fatal(err)
	}
	said, err := g.migrate("verify")
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if !slices.Contains(said, "· lego: not on this machine: nothing to move") {
		t.Errorf("verify said:\n%s", strings.Join(said, "\n"))
	}
}

func (g *moveRig) assertRollbackUnchanged(panel *mapPanel) (said []string, err error) {
	g.t.Helper()
	snapBefore := g.snapshot()
	manifestBefore, err := os.ReadFile(g.r.Manifest.Path)
	if err != nil {
		g.t.Fatal(err)
	}
	var changesBefore []string
	if panel != nil {
		changesBefore = panel.changes()
	}
	said, err = g.migrate("rollback")
	if err == nil {
		g.t.Fatalf("expected migrate rollback to refuse, got nil:\n%s", strings.Join(said, "\n"))
	}
	if d := diff(snapBefore, g.snapshot()); len(d) > 0 {
		g.t.Errorf("refused rollback changed files:\n%s", strings.Join(d, "\n"))
	}
	manifestAfter, rerr := os.ReadFile(g.r.Manifest.Path)
	if rerr != nil || !slices.Equal(manifestBefore, manifestAfter) {
		g.t.Errorf("refused rollback changed manifest: %v", rerr)
	}
	if panel != nil {
		if after := panel.changes(); !slices.Equal(changesBefore, after) {
			g.t.Errorf("refused rollback changed map: before=%v after=%v", changesBefore, after)
		}
	}
	return said, err
}

func (g *moveRig) setupClaudeWork(t *testing.T) (string, *mapPanel) {
	t.Helper()
	proc := t.TempDir()
	procRoot = proc
	t.Cleanup(func() { procRoot = "/proc" })

	claudeWork := filepath.Join(g.home, ".claude-work")
	host := g.from.thing(thingHost).Path
	g.write(host, g.read(host)+"AACP_CLAUDE_HOME=~/.claude:~/.claude-work\n", 0o644)

	w := g.in.wiring()
	settings, _, err := Wire([]byte(sharedSettings), w)
	if err != nil {
		t.Fatal(err)
	}
	server, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"aacpanel": PanelServer(w)}})
	if err != nil {
		t.Fatal(err)
	}
	g.write(filepath.Join(claudeWork, "settings.json"), string(settings), 0o600)
	g.write(filepath.Join(claudeWork, ".claude.json"), string(server), 0o600)
	g.write(filepath.Join(claudeWork, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"sk-ant-oat-test"}}`, 0o600)
	g.write(filepath.Join(claudeWork, "projects", "-home-u-site", "t.jsonl"), `{"type":"user"}`+"\n", 0o600)

	panel := &mapPanel{view: mapView{Profiles: []mapContour{
		{ID: 1, Name: "personal", ConfigDir: filepath.Join(g.home, ".claude")},
		{ID: 2, Name: "work", ConfigDir: claudeWork},
	}}}
	srv := httptest.NewServer(panel.handler())
	t.Cleanup(srv.Close)
	g.in.Local = srv.URL
	return claudeWork, panel
}

func (g *moveRig) applyContourMove(dir string) {
	g.t.Helper()
	g.in.S.Facts.Layout = 1
	g.r.Yes = true
	steps, err := g.in.ContourSteps("apply", dir)
	if err != nil {
		g.t.Fatalf("ContourSteps apply: %v", err)
	}
	lines := g.said()
	if err := Perform(g.r, steps); err != nil {
		g.t.Fatalf("contour apply: %v\n%s", err, strings.Join(*lines, "\n"))
	}
}

func (g *moveRig) rollbackContourMove(dir string) {
	g.t.Helper()
	steps, err := g.in.ContourSteps("rollback", dir)
	if err != nil {
		g.t.Fatalf("ContourSteps rollback: %v", err)
	}
	lines := g.said()
	if err := Perform(g.r, steps); err != nil {
		g.t.Fatalf("contour rollback: %v\n%s", err, strings.Join(*lines, "\n"))
	}
}

func (g *moveRig) makeUnmovedContour(contour, agent, account, relFile, body string) (contourhome.Agent, string) {
	g.t.Helper()
	a, err := contourhome.Of(g.to.Root, contour, agent)
	if err != nil {
		g.t.Fatal(err)
	}
	sharedFile := filepath.Join(a.Shared(), relFile)
	g.write(sharedFile, body, 0o600)
	if _, err := a.Make(account); err != nil {
		g.t.Fatal(err)
	}
	return a, sharedFile
}

func failureText(said []string, err error) string {
	var parts []string
	parts = append(parts, said...)
	parts = append(parts, err.Error())
	var f *Failed
	if errors.As(err, &f) {
		parts = append(parts, f.Fix...)
	}
	return strings.Join(parts, "\n")
}

func TestMigrateRollbackRefusesMovedContour(t *testing.T) {
	g := newMoveRig(t)
	claudeWork, panel := g.setupClaudeWork(t)
	before := g.snapshot()
	if said, err := g.migrate("apply"); err != nil {
		t.Fatalf("migrate apply: %v\n%s", err, strings.Join(said, "\n"))
	}
	g.applyContourMove(claudeWork)

	said, err := g.assertRollbackUnchanged(panel)
	text := failureText(said, err)
	for _, want := range []string{"contour work", "claude", "account work", "./install.sh contour rollback " + g.in.short(claudeWork)} {
		if !strings.Contains(text, want) {
			t.Errorf("refusal missing %q:\n%s", want, text)
		}
	}

	g.rollbackContourMove(claudeWork)
	if said, err := g.migrate("rollback"); err != nil {
		t.Fatalf("migrate rollback after contour rollback: %v\n%s", err, strings.Join(said, "\n"))
	}
	if d := diff(before, g.snapshot()); len(d) > 0 {
		t.Errorf("rollback left the machine changed:\n%s", strings.Join(d, "\n"))
	}
}

func TestMigrateRollbackRefusesUnmovedContours(t *testing.T) {
	cases := []struct {
		agent, contour, account, relFile, body string
	}{
		{"claude", "team", "one", filepath.Join("projects", "-home-u-app", "chat.jsonl"), `{"type":"user","text":"history"}` + "\n"},
		{"codex", "ops", "c1", filepath.Join("sessions", "2026", "12", "26", "r.jsonl"), `{"type":"session_meta"}` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.agent, func(t *testing.T) {
			g := newMoveRig(t)
			before := g.snapshot()
			if _, err := g.migrate("apply"); err != nil {
				t.Fatal(err)
			}
			a, _ := g.makeUnmovedContour(tc.contour, tc.agent, tc.account, tc.relFile, tc.body)
			base, dst := g.in.asidePath(g.to.Root, tc.contour, tc.agent)
			mvCmd := "mkdir -p " + shellQuote(base) + " && mv " + shellQuote(a.Dir) + " " + shellQuote(dst)

			// g.in.Local is testpanel.Guard(t): rollback must not touch the panel.
			said, err := g.assertRollbackUnchanged(nil)
			text := failureText(said, err)
			for _, want := range []string{
				"contour " + tc.contour, tc.agent, "account " + tc.account,
				"On the panel's Accounts screen, delete account " + tc.account + " of " + tc.agent + " in contour " + tc.contour + " if still listed.",
				"shared/", "transcripts", "absolute links in accounts/<account>", "dangle", "intact in shared/",
				g.in.short(a.Dir), mvCmd,
			} {
				if !strings.Contains(text, want) {
					t.Errorf("refusal missing %q:\n%s", want, text)
				}
			}
			if strings.Contains(text, "rm ") || strings.Contains(text, "rm -") {
				t.Errorf("refusal must not suggest rm:\n%s", text)
			}

			if err := os.MkdirAll(base, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(a.Dir, dst); err != nil {
				t.Fatal(err)
			}
			if said, err := g.migrate("rollback"); err != nil {
				t.Fatalf("migrate rollback after moving dir aside: %v\n%s", err, strings.Join(said, "\n"))
			}
			if there(g.to.Root) {
				t.Errorf("panel root remained after clean rollback: %s", g.to.Root)
			}
			if got := g.read(filepath.Join(dst, "shared", tc.relFile)); got != tc.body {
				t.Errorf("transcript in moved shared/ changed: got %q, want %q", got, tc.body)
			}
			after := g.snapshot()
			for p := range after {
				if withinRoot(base, p) {
					delete(after, p)
				}
			}
			if d := diff(before, after); len(d) > 0 {
				t.Errorf("rollback left unexpected changes:\n%s", strings.Join(d, "\n"))
			}
		})
	}
}

func TestMigrateRollbackProceedsWithoutClaudeCodexContours(t *testing.T) {
	g := newMoveRig(t)
	for _, rel := range []string{".claude/settings.json", ".codex/config.toml", ".gemini/config/mcp_config.json"} {
		g.write(filepath.Join(g.home, rel), "{}", 0o600)
	}
	before := g.snapshot()
	if _, err := g.migrate("apply"); err != nil {
		t.Fatal(err)
	}
	// g.in.Local is testpanel.Guard(t): rollback must not touch the panel.
	if said, err := g.migrate("rollback"); err != nil {
		t.Fatalf("rollback without claude/codex contours failed: %v\n%s", err, strings.Join(said, "\n"))
	}
	if d := diff(before, g.snapshot()); len(d) > 0 {
		t.Errorf("rollback left the machine changed:\n%s", strings.Join(d, "\n"))
	}
}

func TestMigrateRollbackListsAllObstaclesInOrder(t *testing.T) {
	g := newMoveRig(t)
	claudeWork, panel := g.setupClaudeWork(t)
	before := g.snapshot()
	if _, err := g.migrate("apply"); err != nil {
		t.Fatal(err)
	}
	g.applyContourMove(claudeWork)

	teamClaude, _ := g.makeUnmovedContour("team", "claude", "one", filepath.Join("projects", "-home-u-team", "t.jsonl"), "team\n")
	opsCodex, _ := g.makeUnmovedContour("ops", "codex", "c1", filepath.Join("sessions", "2026", "12", "26", "r.jsonl"), "ops\n")
	agy, err := contourhome.Of(g.to.Root, "work", "agy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agy.Make("w"); err != nil {
		t.Fatal(err)
	}
	g.write(filepath.Join(agy.Account("w"), "config", "mcp_config.json"), "{}", 0o600)

	panel.mu.Lock()
	panel.view.Profiles = append(panel.view.Profiles, mapContour{
		ID: 3, Name: "team",
		Accounts: []mapAccount{{ID: 201, Agent: "claude", Name: "one"}},
	})
	panel.view.Profiles[1].Accounts = append(panel.view.Profiles[1].Accounts, mapAccount{ID: 202, Agent: "agy", Name: "w"})
	panel.mu.Unlock()

	said, err := g.assertRollbackUnchanged(panel)
	text := failureText(said, err)
	for _, want := range []string{
		"contour work, claude, account work: moved from " + g.in.short(claudeWork),
		"contour team, claude, account one: " + g.in.short(teamClaude.Dir),
		"contour ops, codex, account c1: " + g.in.short(opsCodex.Dir),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("combined refusal missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "agy") {
		t.Errorf("combined refusal must not list agy as an obstacle:\n%s", text)
	}
	var f *Failed
	if !errors.As(err, &f) {
		t.Fatalf("expected *Failed, got %T: %v", err, err)
	}
	fixText := strings.Join(f.Fix, "\n")
	header := "In each directory below, shared/ holds conversation history and transcripts;"
	if got := strings.Count(fixText, header); got != 1 {
		t.Errorf("expected shared/ header once, got %d:\n%s", got, fixText)
	}
	idx := func(sub string) int {
		i := strings.Index(fixText, sub)
		if i < 0 {
			t.Fatalf("fix missing %q:\n%s", sub, fixText)
		}
		return i
	}
	iRollback := idx("./install.sh contour rollback " + g.in.short(claudeWork))
	iDeleteTeam := idx("On the panel's Accounts screen, delete account one of claude in contour team")
	iDeleteOps := idx("On the panel's Accounts screen, delete account c1 of codex in contour ops")
	iHeader := idx(header)
	iMoveTeam := idx("Move " + g.in.short(teamClaude.Dir))
	iMoveOps := idx("Move " + g.in.short(opsCodex.Dir))
	iRepeat := idx("Then run ./install.sh migrate rollback again.")
	if !(iRollback < iDeleteOps && iDeleteOps < iHeader &&
		iRollback < iDeleteTeam && iDeleteTeam < iHeader &&
		iHeader < iMoveOps && iHeader < iMoveTeam &&
		iMoveOps < iRepeat && iMoveTeam < iRepeat) {
		t.Errorf("fix lines out of order:\n%s", fixText)
	}
	if strings.Contains(text, "rm ") || strings.Contains(text, "rm -") {
		t.Errorf("combined refusal must not suggest rm:\n%s", text)
	}
	if !there(agy.Account("w")) {
		t.Error("refused rollback touched agy home")
	}

	g.rollbackContourMove(claudeWork)
	panel.mu.Lock()
	panel.view.Profiles[2].Accounts = nil
	panel.mu.Unlock()
	for _, item := range []struct {
		dir, contour, agent string
	}{
		{teamClaude.Dir, "team", "claude"},
		{opsCodex.Dir, "ops", "codex"},
	} {
		base, dst := g.in.asidePath(g.to.Root, item.contour, item.agent)
		if err := os.MkdirAll(base, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(item.dir, dst); err != nil {
			t.Fatal(err)
		}
	}

	if said, err := g.migrate("rollback"); err != nil {
		t.Fatalf("migrate rollback after resolving obstacles: %v\n%s", err, strings.Join(said, "\n"))
	}
	keptAgy, _ := filepath.Glob(filepath.Join(g.in.f().InstallDir, "backups", "contour-accounts", "work-agy", "*", "w"))
	if len(keptAgy) != 1 || g.read(filepath.Join(keptAgy[0], "config", "mcp_config.json")) != "{}" {
		t.Errorf("agy account was not moved into backups: %v", keptAgy)
	}
	if !slices.Contains(panel.changes(), "DELETE /api/accounts/202 ") {
		t.Errorf("agy account was not deleted from map: %v", panel.changes())
	}
	asideBase, _ := g.in.asidePath(g.to.Root, "team", "claude")
	after := g.snapshot()
	for p := range after {
		if withinRoot(asideBase, p) {
			delete(after, p)
		}
	}
	if d := diff(before, after); len(d) > 0 {
		t.Errorf("rollback left the machine changed:\n%s", strings.Join(d, "\n"))
	}
}

func TestMigrateRollbackGivesEveryByteBack(t *testing.T) {
	g := newMoveRig(t)
	before := g.snapshot()
	if _, err := g.migrate("apply"); err != nil {
		t.Fatal(err)
	}
	if said, err := g.migrate("rollback"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if d := diff(before, g.snapshot()); len(d) > 0 {
		t.Errorf("rollback left the machine changed:\n%s", strings.Join(d, "\n"))
	}
	rec := g.in.migrateRecord()
	if len(rec.moved)+len(rec.rewrote)+len(rec.dirs) != 0 || there(filepath.Join(g.in.f().InstallDir, "backups", migrateBackups)) {
		t.Errorf("rollback kept the record of the move: %+v", rec)
	}
	if _, err := g.migrate("apply"); err != nil {
		t.Fatalf("apply after a rollback: %v", err)
	}
	if pathsFor(g.m.Env, g.home).Layout() != 1 {
		t.Error("apply after a rollback did not move")
	}
}

// A rollback of the migration takes the accounts of agy out of the root
// first, as no contour rollback moves their homes. An account the panel lets
// go leaves the map, its home goes into the installer's backups, and the
// machine is as it was before the move. One the panel keeps — agy runs on
// its home — stays on the map with its home, named, and the rollback goes on
// to its end.
func TestMigrateRollbackTakesTheAccountsOfAgyOut(t *testing.T) {
	for _, keeps := range []bool{false, true} {
		t.Run(map[bool]string{false: "let go", true: "kept by the panel"}[keeps], func(t *testing.T) {
			g := newMoveRig(t)
			before := g.snapshot()
			if _, err := g.migrate("apply"); err != nil {
				t.Fatal(err)
			}
			agy, err := contourhome.Of(g.to.Root, "work", "agy")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := agy.Make("w"); err != nil {
				t.Fatal(err)
			}
			home := agy.Account("w")
			g.write(filepath.Join(home, "config", "mcp_config.json"), "{}", 0o600)
			panel := &mapPanel{view: mapView{Profiles: []mapContour{{ID: 2, Name: "work",
				Accounts: []mapAccount{{ID: 7, Agent: "agy", Name: "w"}}}}}}
			if keeps {
				panel.busy = map[int]string{7: "agy runs on its home, processes 4242"}
			}
			srv := httptest.NewServer(panel.handler())
			t.Cleanup(srv.Close)
			g.in.Local = srv.URL

			said, err := g.migrate("rollback")
			if err != nil {
				t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
			}
			if !slices.Contains(panel.changes(), "DELETE /api/accounts/7 ") {
				t.Errorf("the account of agy was not asked off the map: %v", panel.changes())
			}
			kept, _ := filepath.Glob(filepath.Join(g.in.f().InstallDir, "backups", "contour-accounts", "work-agy", "*", "w"))
			if there(g.to.Marker) || len(g.in.migrateRecord().moved) > 0 {
				t.Errorf("the rollback did not go to its end:\n%s", strings.Join(said, "\n"))
			}
			if !keeps {
				if len(kept) != 1 || g.read(filepath.Join(kept[0], "config", "mcp_config.json")) != "{}" {
					t.Fatalf("the home of agy is not in the backups: %v\n%s", kept, strings.Join(said, "\n"))
				}
				if !slices.Contains(said, "· account w of agy in contour work taken off the map, its home kept in "+g.in.f().Short(kept[0])+
					": remove it once none of it is needed") {
					t.Errorf("the rollback said\n%s", strings.Join(said, "\n"))
				}
				if d := diff(before, g.snapshot()); len(d) > 0 {
					t.Errorf("the rollback left the machine changed:\n%s", strings.Join(d, "\n"))
				}
				return
			}
			if len(kept) > 0 || g.read(filepath.Join(home, "config", "mcp_config.json")) != "{}" {
				t.Errorf("the home of an account the panel kept moved: %v", kept)
			}
			if p := panel.view.named("work"); p == nil || p.account("agy", "w") == nil {
				t.Error("the account the panel kept is off the map")
			}
			if !slices.Contains(said, "⚠ account w of agy in contour work stays on the map, its home in "+g.in.f().Short(home)+
				": the panel answered 409: agy runs on its home, processes 4242") {
				t.Errorf("the rollback said\n%s", strings.Join(said, "\n"))
			}
		})
	}
}

// An update between the move and its rollback writes the .env and the
// executor's unit again for the panel of now; rollback points what the move
// rewrote there back at the old places and keeps what the update wrote,
// where the copies of before the move would take it back.
func TestMigrateRollbackKeepsAnUpdateSinceTheMove(t *testing.T) {
	g := newMoveRig(t)
	if _, err := g.migrate("apply"); err != nil {
		t.Fatal(err)
	}
	lego, host := g.from.thing(thingLego).Path, g.from.thing(thingHost).Path
	dotEnv, unit := g.in.dotEnvPath(), g.in.execUnitPath()
	g.write(dotEnv, g.read(dotEnv)+"AACP_NEW=1\n", 0o600)
	g.write(unit, g.read(unit)+"# written by an update\n", 0o644)
	said, err := g.migrate("rollback")
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	env := hostcfg.Parse([]byte(g.read(dotEnv)))
	if env["AACP_NEW"] != "1" || env["AACP_TLS_DIR"] != lego+"/certificates" {
		t.Errorf("the .env after rollback holds AACP_NEW=%q, AACP_TLS_DIR=%q:\n%s", env["AACP_NEW"], env["AACP_TLS_DIR"], g.read(dotEnv))
	}
	if got := g.read(unit); !strings.Contains(got, "# written by an update") || !strings.Contains(got, "EnvironmentFile=-"+host+"\n") {
		t.Errorf("the executor's unit after rollback:\n%s", got)
	}
	if !slices.ContainsFunc(said, func(l string) bool { return strings.Contains(l, "keeps what changed in it since the move") }) {
		t.Errorf("rollback did not say it kept the changes:\n%s", strings.Join(said, "\n"))
	}
}

func TestMigrateFinishClosesTheRollback(t *testing.T) {
	g := newMoveRig(t)
	if _, err := g.migrate("finish"); err == nil {
		t.Error("finish went through before apply")
	}
	if _, err := g.migrate("apply"); err != nil {
		t.Fatal(err)
	}
	if said, err := g.migrate("finish"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	for _, name := range []string{thingHost, thingTLS, thingLego} {
		if there(g.from.thing(name).Path) {
			t.Errorf("%s keeps its old place", name)
		}
		if !there(g.to.thing(name).Path) {
			t.Errorf("%s went with the links", name)
		}
	}
	if _, err := g.migrate("rollback"); err == nil || !strings.Contains(err.Error(), "finished") {
		t.Errorf("rollback after finish: %v", err)
	}
	if _, err := g.migrate("finish"); err == nil {
		t.Error("finish went through twice")
	}
	if said, err := g.migrate("apply"); err != nil || !slices.Contains(said, "✓ "+errNothingToMove.Error()) {
		t.Errorf("apply after finish: %v\n%s", err, strings.Join(said, "\n"))
	}
}

func TestMigrateOnAFreshLayoutHasNothingToMove(t *testing.T) {
	g := newLayoutRig(t)
	if err := g.do(g.step("layout")); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"plan", "apply"} {
		steps, err := g.in.MigrateSteps(action)
		if err != nil {
			t.Fatal(err)
		}
		lines := g.said()
		if err := Perform(g.r, steps); err != nil || !slices.Contains(*lines, "✓ "+errNothingToMove.Error()) {
			t.Errorf("%s: %v\n%s", action, err, strings.Join(*lines, "\n"))
		}
	}
	for _, action := range []string{"verify", "rollback", "finish"} {
		if _, err := g.in.MigrateSteps(action); !errors.Is(err, errNothingToMove) {
			t.Errorf("%s: %v", action, err)
		}
	}
	g2 := newMoveRig(t)
	for _, action := range []string{"verify", "rollback", "finish"} {
		if _, err := g2.in.MigrateSteps(action); err == nil {
			t.Errorf("%s went through before apply", action)
		}
	}
}

func TestMigrateLeavesALegoOfItsOwn(t *testing.T) {
	g := newMoveRig(t)
	own := filepath.Join(g.root, "certs", "lego")
	g.write(filepath.Join(own, "certificates", "panel.example.org.crt"), "certificate", 0o600)
	if err := os.RemoveAll(g.from.thing(thingLego).Path); err != nil {
		t.Fatal(err)
	}
	tls := g.from.thing(thingTLS).Path
	raw := strings.ReplaceAll(g.read(tls), g.from.thing(thingLego).Path, own)
	g.write(tls, raw, 0o600)
	unit := filepath.Join(g.in.userUnitDir(), tlsService)
	g.write(unit, strings.ReplaceAll(g.read(unit), g.from.thing(thingLego).Path, own), 0o644)
	g.write(g.in.dotEnvPath(), strings.ReplaceAll(g.read(g.in.dotEnvPath()), g.from.thing(thingLego).Path, own), 0o600)
	before := g.read(unit)

	said, err := g.migrate("plan")
	if err != nil || !slices.ContainsFunc(said, func(l string) bool { return strings.Contains(l, "lego keeps its own directory") }) {
		t.Errorf("the plan: %v\n%s", err, strings.Join(said, "\n"))
	}
	if said, err := g.migrate("apply"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	if g.read(filepath.Join(own, "certificates", "panel.example.org.crt")) != "certificate" || there(g.to.thing(thingLego).Path+"/certificates") {
		t.Error("a lego directory of its own moved")
	}
	if g.read(unit) != before || hostcfg.Parse([]byte(g.read(g.in.dotEnvPath())))["AACP_TLS_DIR"] != own+"/certificates" {
		t.Error("what names a lego directory of its own was rewritten")
	}
	var answers lanTLS
	if err := json.Unmarshal([]byte(g.read(g.to.thing(thingTLS).Path)), &answers); err != nil || answers.State != own {
		t.Errorf("the TLS answers give lego %q, %v", answers.State, err)
	}
}

func TestMigrateCopiesAcrossFileSystems(t *testing.T) {
	g := newMoveRig(t)
	rename = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EXDEV} }
	t.Cleanup(func() { rename = os.Rename })
	if said, err := g.migrate("apply"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
	}
	lego := g.to.thing(thingLego).Path
	if st, err := os.Stat(lego); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("lego's directory lost its mode: %v, %v", st, err)
	}
	if st, err := os.Stat(filepath.Join(lego, "certificates", "panel.example.org.crt")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the certificate lost its mode: %v, %v", st, err)
	}
	if st, err := os.Stat(g.to.thing(thingHost).Path); err != nil || st.Mode().Perm() != 0o644 {
		t.Errorf("the description: %v, %v", st, err)
	}
	if there(lego + ".moving") {
		t.Error("the copy was left beside its place")
	}
}

func TestUninstallInTheMiddleOfAMoveLeavesNothing(t *testing.T) {
	g := newMoveRig(t)
	if _, err := g.migrate("apply"); err != nil {
		t.Fatal(err)
	}
	g.in.S.Facts.Layout = 1
	rm, _ := g.installed("by-installer")
	if err := rm.Choose(nil, "", false); err != nil {
		t.Fatal(err)
	}
	g.uninstall(rm, "remove", "--user", "u", "--state", g.state, "--linger")
	// The .env outlives the removal with the keys the move gave it.
	g.write(g.in.dotEnvPath(), "AACP_SECRET=s\n"+HostCfgDirEnv+"="+filepath.Dir(g.to.thing(thingHost).Path)+
		"\nAACP_TLS_DIR="+g.to.thing(thingLego).Path+"/certificates\nAACP_TLS_CERT=/tls/panel.example.org.crt\n", 0o600)
	if err := g.do(rm.LastStep()); err != nil {
		t.Fatal(err)
	}
	if there(g.to.Root) {
		t.Error("the panel's root remains")
	}
	for _, name := range []string{thingHost, thingTLS, thingLego} {
		if p := g.from.thing(name).Path; there(p) {
			t.Errorf("%s remains at %s", name, p)
		}
	}
	if g.read(g.foreignFile) != "a guide of the person's own" {
		t.Error("a file that is not the panel's went")
	}
	// A key naming the root that went would have compose mount a directory
	// docker makes again as root.
	env := hostcfg.Parse([]byte(g.read(g.in.dotEnvPath())))
	for _, k := range []string{HostCfgDirEnv, "AACP_TLS_DIR"} {
		if v, ok := env[k]; ok {
			t.Errorf("the kept .env names %s=%s", k, v)
		}
	}
	if env["AACP_TLS_CERT"] != "/tls/panel.example.org.crt" || env["AACP_SECRET"] != "s" {
		t.Errorf("a key that does not name the root went: %v", env)
	}
}

// The TLS answers the install made leave their place with the move: the
// removal neither lists nor says a file it has nothing to take away there,
// before the links go and after, and a copy of the person's, kept from before
// the install, still comes back at that place.
func TestUninstallAfterTheMoveNamesNoFileThatLeft(t *testing.T) {
	for _, c := range []struct {
		name   string
		finish bool
		meta   string
	}{{"links there", false, "created"}, {"links gone", true, "created"}, {"a copy of the person's", true, "orig="}} {
		t.Run(c.name, func(t *testing.T) {
			g := newMoveRig(t)
			tls := g.from.thing(thingTLS).Path
			meta := c.meta
			if meta == "orig=" {
				orig := filepath.Join(t.TempDir(), "lan-tls.json.orig")
				g.write(orig, "the person's answers\n", 0o600)
				meta += orig
			}
			if err := g.r.Manifest.Append(Entry{Step: "lan", Kind: string(File), Target: tls, Meta: meta}); err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"apply", "finish"}[:map[bool]int{false: 1, true: 2}[c.finish]] {
				if said, err := g.migrate(action); err != nil {
					t.Fatalf("%v\n%s", err, strings.Join(said, "\n"))
				}
			}
			g.in.S.Facts.Layout = 1
			entries, err := ReadManifest(g.r.Manifest.Path)
			if err != nil {
				t.Fatal(err)
			}
			rm := NewRemoval(g.m, g.in.f(), entries, t.TempDir())
			short := rm.short(tls)
			listed := slices.ContainsFunc(rm.Plan(), func(row PlanRow) bool { return strings.HasSuffix(row.Text, "· "+short) })
			lines := g.said()
			if err := g.do(&Step{ID: "u-files", Title: "Files", Apply: rm.files}); err != nil {
				t.Fatal(err)
			}
			named := slices.Contains(*lines, "✓ "+short)
			if c.meta == "created" {
				if listed || named {
					t.Errorf("the removal names %s, which left with the move: listed %v, said %v\n%s", short, listed, named, strings.Join(*lines, "\n"))
				}
				return
			}
			if got := g.read(tls); got != "the person's answers\n" {
				t.Errorf("the person's copy did not come back at %s: %q", short, got)
			}
		})
	}
}

func moveAsked(s *Survey) (Question, bool) {
	for _, q := range s.questions(BlockA) {
		if q.ID == "move" {
			return q, true
		}
	}
	return Question{}, false
}

// TestThePlanSaysTheMove: the answer to the move is among the values of the
// plan, with where it came from; yes puts the move into the plan after
// everything the steps do, in the lines migrate plan says, and not now puts
// none. An install in the panel's root has neither, whatever the flag says.
func TestThePlanSaysTheMove(t *testing.T) {
	g := newMoveRig(t)
	s := g.in.S
	root := g.in.short(g.to.Root)
	if plan := planText(s); !strings.Contains(plan, "move into "+root+": Not now (") || strings.Contains(plan, "After the steps") {
		t.Errorf("the plan of not now:\n%s", plan)
	}

	q, _ := moveAsked(s)
	s.Set(q, yes, s.Source(q, yes))
	rows := s.Plan()
	plan := planText(s)
	if !strings.Contains(plan, "move into "+root+": Yes, after this run") {
		t.Errorf("the values do not say yes to the move:\n%s", plan)
	}
	heading, under := rowsUnder(rows, "After the steps — the move into "+root)
	if heading == "" {
		t.Fatalf("the plan of yes has no move:\n%s", plan)
	}
	settings, move, values := -1, -1, -1
	for i, r := range rows {
		switch {
		case !r.Head:
		case strings.HasPrefix(r.Text, "In "):
			settings = i
		case r.Text == heading:
			move = i
		case r.Text == "Values":
			values = i
		}
	}
	if settings < 0 || move < settings || values < move {
		t.Errorf("the move is not after what the steps do and before the values:\n%s", plan)
	}
	said := g.in.migratePlan(g.from, g.to)
	text := strings.Join(under, "\n")
	for _, line := range said {
		if !strings.Contains(text, strings.TrimSpace(line)) {
			t.Errorf("the plan leaves out %q of migrate plan:\n%s", line, text)
		}
	}
	for _, want := range []string{
		"host: " + g.in.short(g.from.thing(thingHost).Path) + " → " + g.in.short(g.to.thing(thingHost).Path),
		"as root, one sudo", "restarted: ",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the move in the plan does not say %q:\n%s", want, text)
		}
	}

	marked := newRig(t, mode(Upgrade))
	f := marked.in.f()
	f.Layout = 1
	answers := maps.Clone(marked.in.S.run.Answers)
	answers["--move-config"] = yes
	m := NewSurvey(marked.m, Inspection{Facts: f}, &Run{Yes: true, Answers: answers}, now)
	answerAll(t, m)
	if plan := planText(m); strings.Contains(plan, "move into") || strings.Contains(plan, "After the steps") {
		t.Errorf("the plan of an install in the panel's root speaks of the move:\n%s", plan)
	}
}

// The move is the person's choice, asked once of an install at the places
// of layout 0: not now is kept, and the report of every run after says how.
func TestTheMoveIsAskedOnceOverAnOldInstall(t *testing.T) {
	g := newRig(t, mode(Upgrade))
	q, ok := moveAsked(g.in.S)
	if !ok || q.Default != "later" || q.Flag != "--move-config" {
		t.Fatalf("the question %+v, asked %v", q, ok)
	}
	if !slices.Contains(g.in.S.HostEnv(), Var{Key: moveLaterEnv, Value: "later"}) {
		t.Error("not now is not kept")
	}
	if g.in.moveReminder() == "" {
		t.Error("a run that leaves the configuration says nothing of the move")
	}
	if slices.ContainsFunc(g.in.Steps(), func(s *Step) bool { return strings.HasPrefix(s.ID, migrateStep) }) {
		t.Error("not now moves")
	}

	g.m.Files[DefaultStateDir+"/host.env"] = moveLaterEnv + "=later\n"
	if _, ok := moveAsked(NewSurvey(g.m, Inspection{Facts: g.in.f()}, &Run{Yes: true}, now)); ok {
		t.Error("the question came back after its answer")
	}

	yesRig := newRig(t, mode(Upgrade))
	yesRig.in.S.given["move"] = Given{Value: yes}
	steps := yesRig.in.Steps()
	if last := steps[len(steps)-1]; !strings.HasPrefix(last.ID, migrateStep) {
		t.Errorf("yes does not end the run with the move: %s", last.ID)
	}
	if yesRig.in.moveReminder() != "" {
		t.Error("a run that moves says to move")
	}

	fresh := newRig(t)
	if _, ok := moveAsked(fresh.in.S); ok {
		t.Error("a fresh install is asked to move")
	}
	marked := newRig(t, mode(Upgrade))
	marked.in.S.Facts.Layout = 1
	if _, ok := moveAsked(marked.in.S); ok || marked.in.moveReminder() != "" {
		t.Error("an install in the panel's root is asked to move")
	}
}
