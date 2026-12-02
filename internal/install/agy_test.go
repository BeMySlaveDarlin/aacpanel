package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/toolset"
)

// agyRig is the rig of a run that chooses the agents of the answers, with
// agy where Google's install script puts it, off PATH.
func agyRig(t *testing.T, opts ...rigOption) *rig {
	t.Helper()
	g := newRig(t, opts...)
	g.write(NativeAgy(g.home), "#!/bin/sh\n", 0o755)
	g.in.S = NewSurvey(g.m, Inspection{Facts: g.in.S.Facts}, g.in.S.run, now)
	answerAll(t, g.in.S)
	return g
}

// jsonOf is a file of JSON as Go reads it.
func jsonOf(t *testing.T, raw string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("%v:\n%s", err, raw)
	}
	return v
}

// TestAgyIsInstalledByItsScript: agy chosen on a machine without it is
// installed by Google's script, fetched by the installer and run as the
// user with bash, before the executor is built; uninstall names it and
// leaves it.
func TestAgyIsInstalledByItsScript(t *testing.T) {
	g := newRig(t, answer("--agents", "agy"))
	if v, _ := g.in.S.Value("pkg:agy"); v.Value != yes {
		t.Fatalf("agy chosen is not installed: %+v", v)
	}
	if v, _ := g.in.S.Value("agy"); v.Value != NativeAgy(g.home) || !slices.Contains(g.in.S.HostEnv(), Var{Key: "AACP_AGY", Value: NativeAgy(g.home)}) {
		t.Errorf("what starts agy is %+v, and host.env holds %v", v, g.in.S.HostEnv())
	}
	steps := stepIDs(g.in)
	if !after(steps, "usermgr", "agy-install") || !after(steps, "agy-install", "envfile") {
		t.Errorf("the steps are %q", steps)
	}
	if plan := planText(g.in.S); !strings.Contains(plan, "agy, with Google's install script") {
		t.Errorf("the plan:\n%s", plan)
	}

	version := []string{NativeAgy(g.home), "--version"}
	g.fails(version, "sh: agy: not found")
	g.m.Pages = map[string]string{AgyInstaller: "#!/bin/bash\necho installing\n"}
	script := filepath.Join(g.in.f().InstallDir, "agy-install.sh")
	run := []string{"bash", script}
	g.says(run, "✓ Download complete and checksum verified.\n")
	g.m.Effects[Command(run[0], run[1:]...)] = func(Cmd) error {
		g.says(version, "1.5.14\n")
		return nil
	}
	lines := g.said()
	if err := g.do(g.step("agy-install")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"pkg agy by-installer native"}; !slices.Equal(g.lines(), want) {
		t.Errorf("the manifest holds %q", g.lines())
	}
	if ran := g.ran(true); !slices.Contains(ran, Command(run[0], run[1:]...)) || slices.ContainsFunc(ran, func(c string) bool { return strings.HasPrefix(c, "sudo") }) {
		t.Errorf("the install ran %q", ran)
	}
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Error("the script stays")
	}
	if !slices.Contains(*lines, "✓ agy 1.5.14 · ~/.local/bin/agy") {
		t.Errorf("the step said %q", *lines)
	}
	es, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	left := strings.Join(NewRemoval(g.m, g.in.f(), es, "").Left(), "\n")
	if !strings.Contains(left, "agy, installed with Google's install script: rm -f ~/.local/bin/agy") {
		t.Errorf("uninstall does not name how agy goes:\n%s", left)
	}
}

// TestAgyGetsTheServerAndTheRules: an mcp_config.json agy made empty gets
// the panel's server, a settings.json that is not there is made for the
// user alone with the allow rules of the panel's tools on the panel's
// server, and the directory it needs is on record. A second run changes
// nothing; uninstall gives the empty file back and takes away what it made.
func TestAgyGetsTheServerAndTheRules(t *testing.T) {
	g := agyRig(t, answer("--agents", "agy"), homeFile(".gemini/config/mcp_config.json", ""))
	mcpFile, settings := agyMCPFile(g.home), agySettingsFile(g.home)
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	server := jsonOf(t, g.read(mcpFile))["mcpServers"].(map[string]any)["aacpanel"]
	want := map[string]any{"command": g.in.execPath(), "args": []any{"-mcp"}, "env": map[string]any{"AACP_STATE_DIR": g.state}}
	if !reflect.DeepEqual(server, want) {
		t.Errorf("the server is %v, want %v", server, want)
	}
	var rules []any
	for _, tool := range toolset.CodexAllowed() {
		rules = append(rules, "mcp(aacpanel/"+tool+")")
	}
	if got := jsonOf(t, g.read(settings))["permissions"]; len(rules) == 0 || !reflect.DeepEqual(got, map[string]any{"allow": rules}) {
		t.Errorf("the permissions are %v, want %v", got, rules)
	}
	if st, err := os.Stat(settings); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("settings.json is %v, %v: agy keeps it for its user alone", st.Mode(), err)
	}
	backup := filepath.Join(g.in.f().InstallDir, "backups", strings.ReplaceAll(strings.TrimPrefix(mcpFile, "/"), "/", "_")+".orig")
	if want := []string{"agymcp " + mcpFile + " orig=" + backup, "dir " + filepath.Dir(settings) + " created", "agyallow " + settings + " created"}; !slices.Equal(g.lines(), want) {
		t.Errorf("the manifest holds %q, want %q", g.lines(), want)
	}

	wired := []string{g.read(mcpFile), g.read(settings)}
	if !g.already(g.step("agy")) || len(g.lines()) != 3 || g.read(mcpFile) != wired[0] || g.read(settings) != wired[1] {
		t.Errorf("a second run changed the wiring: %q", g.lines())
	}

	es, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.do(NewRemoval(g.m, g.in.f(), es, "").Steps()[0]); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(mcpFile); err != nil || len(raw) != 0 {
		t.Errorf("mcp_config.json is %q, %v after uninstall, want empty as agy made it", raw, err)
	}
	if _, err := os.Stat(filepath.Dir(settings)); !os.IsNotExist(err) {
		t.Errorf("what the installer made stays: %v", err)
	}
}

// The person's settings of agy, in agy's own layout: a rule, a deny and a
// key of theirs, and a server of their own.
const (
	theirSettings = "{\n    \"colorScheme\": \"tokyo night\",\n    \"permissions\": {\n        \"allow\": [\"command(git status)\"],\n        \"deny\": [\"command(sudo)\"]\n    }\n}"
	theirServers  = "{\"mcpServers\": {\"sqlite\": {\"command\": \"node\", \"args\": [\"/srv/sqlite.js\"], \"env\": {\"DB\": \"/var/data/app.db\"}, \"disabled\": true}}}"
)

// TestAgyKeepsWhatIsThere: the person's keys, servers and rules stay as
// they were, the panel's rules come after theirs, and the file agy keeps
// for its user alone stays so. Taking agy off gives both files back byte
// for byte; a run after it has nothing to take off.
func TestAgyKeepsWhatIsThere(t *testing.T) {
	g := agyRig(t, answer("--agents", "claude,agy"),
		homeFile(".gemini/config/mcp_config.json", theirServers), homeFile(".gemini/antigravity-cli/settings.json", theirSettings))
	mcpFile, settings := agyMCPFile(g.home), agySettingsFile(g.home)
	if err := os.Chmod(settings, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	servers := jsonOf(t, g.read(mcpFile))["mcpServers"].(map[string]any)
	if theirs := jsonOf(t, theirServers)["mcpServers"].(map[string]any)["sqlite"]; !reflect.DeepEqual(servers["sqlite"], theirs) || len(servers) != 2 {
		t.Errorf("the servers are %v: the person's is not as it was", servers)
	}
	set := jsonOf(t, g.read(settings))
	allow := set["permissions"].(map[string]any)["allow"].([]any)
	if set["colorScheme"] != "tokyo night" || !reflect.DeepEqual(set["permissions"].(map[string]any)["deny"], []any{"command(sudo)"}) ||
		allow[0] != "command(git status)" || len(allow) != 1+len(toolset.CodexAllowed()) {
		t.Errorf("the settings are %v", set)
	}
	if st, err := os.Stat(settings); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("settings.json is %v, %v", st.Mode(), err)
	}

	g.in.S.Set(find(t, g.in.S, BlockG, "agents"), "claude", "you")
	steps := stepIDs(g.in)
	if !after(steps, "claude", "agy-off") || slices.Contains(steps, "agy") {
		t.Fatalf("the steps are %q", steps)
	}
	if err := g.do(g.step("agy-off")); err != nil {
		t.Fatal(err)
	}
	if g.read(mcpFile) != theirServers || g.read(settings) != theirSettings {
		t.Errorf("taken off, agy's files are\n%s\n%s", g.read(mcpFile), g.read(settings))
	}
	if len(g.lines()) != 0 || slices.Contains(stepIDs(g.in), "agy-off") {
		t.Errorf("agy is still on record: %q", g.lines())
	}
}

// TestAgyChangedSinceLosesOnlyThePanel: agy laid its files out anew and the
// person added a rule after the wiring; uninstall takes out only the panel's
// server and rules.
func TestAgyChangedSinceLosesOnlyThePanel(t *testing.T) {
	g := agyRig(t, answer("--agents", "agy"),
		homeFile(".gemini/config/mcp_config.json", theirServers), homeFile(".gemini/antigravity-cli/settings.json", theirSettings))
	mcpFile, settings := agyMCPFile(g.home), agySettingsFile(g.home)
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	set := jsonOf(t, g.read(settings))
	perms := set["permissions"].(map[string]any)
	perms["allow"] = append(perms["allow"].([]any), "read_url(github.com)")
	again, _ := json.Marshal(set)
	g.write(settings, string(again), 0o600)

	es, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.do(NewRemoval(g.m, g.in.f(), es, "").Steps()[0]); err != nil {
		t.Fatal(err)
	}
	if raw := g.read(settings); strings.Contains(raw, "aacpanel") || !strings.Contains(raw, "read_url(github.com)") || !strings.Contains(raw, "tokyo night") {
		t.Errorf("settings.json after uninstall:\n%s", raw)
	}
	if g.read(mcpFile) != theirServers {
		t.Errorf("mcp_config.json after uninstall:\n%s", g.read(mcpFile))
	}
}

// TestAgyLeavesAFileItCannotReadAlone: settings.json with its permissions in
// a shape the wiring does not edit stops the step, and neither file is
// written.
func TestAgyLeavesAFileItCannotReadAlone(t *testing.T) {
	g := agyRig(t, answer("--agents", "agy"), homeFile(".gemini/config/mcp_config.json", ""),
		homeFile(".gemini/antigravity-cli/settings.json", `{"permissions": ["mcp(*)"]}`))
	failedWith(t, g.do(g.step("agy")), "permissions is not an object")
	if g.read(agyMCPFile(g.home)) != "" || g.read(agySettingsFile(g.home)) != `{"permissions": ["mcp(*)"]}` || len(g.lines()) != 0 {
		t.Errorf("a refused wiring wrote: %q", g.lines())
	}
}

// TestAgyNotChosenIsLeftAlone: agy on the machine, only claude chosen —
// nothing of agy is asked, planned, minded or wired.
func TestAgyNotChosenIsLeftAlone(t *testing.T) {
	g := agyRig(t, answer("--agents", "claude"), homeFile(".gemini/config/mcp_config.json", ""))
	if qs := g.in.S.Questions(BlockY); len(qs) > 0 {
		t.Errorf("agy not chosen asks %v", ids(qs))
	}
	for _, id := range stepIDs(g.in) {
		if strings.HasPrefix(id, "agy") {
			t.Errorf("agy not chosen has the step %s", id)
		}
	}
	if plan := planText(g.in.S); strings.Contains(plan, "agy") || strings.Contains(plan, ".gemini") {
		t.Errorf("agy not chosen is in the plan:\n%s", plan)
	}
	if slices.ContainsFunc(g.in.S.Mind(), func(l string) bool { return strings.Contains(l, "agy") }) {
		t.Errorf("agy not chosen is minded: %q", g.in.S.Mind())
	}
}

// TestAgyIsThePersonalContourAndALinkOfTheCheck: agy's one home is the
// personal contour, one with ~/.claude; the check holds its server and
// rules, and the plan minds the sign-in nothing can check.
func TestAgyIsThePersonalContourAndALinkOfTheCheck(t *testing.T) {
	g := agyRig(t, answer("--agents", "agy"))
	if c := g.in.S.mapContours(); len(c) != 1 || c[0].Name != "personal" || c[0].Dir != filepath.Join(g.home, ".gemini") || c[0].ConfigDir != "" {
		t.Errorf("the contours of agy alone are %+v", c)
	}
	both := agyRig(t, answer("--agents", "claude,agy"))
	if c := both.in.S.mapContours(); len(c) != 1 || c[0].ConfigDir != filepath.Join(both.home, ".claude") {
		t.Errorf("the contours of claude and agy are %+v", c)
	}
	if mind := g.in.S.Mind(); !slices.Contains(mind, "agy signs in on its first start: ~/.local/bin/agy") {
		t.Errorf("the plan minds %q", mind)
	}
	g.m.Path = map[string]string{"agy": NativeAgy(g.home)}
	if mind := g.in.S.Mind(); !slices.Contains(mind, "agy signs in on its first start: agy") {
		t.Errorf("with agy on PATH the plan minds %q", mind)
	}

	if links := (agyAgent{}).links(g.in, g.r); len(links) != 1 || links[0].mark != Stop {
		t.Errorf("an unwired home holds the check: %+v", links)
	}
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	links := (agyAgent{}).links(g.in, g.r)
	if want := "agy tools in ~/.gemini: the server aacpanel listed, " + count(len(toolset.CodexAllowed()), "tool") + " allowed"; len(links) != 1 || links[0].mark != Pass || links[0].text != want {
		t.Errorf("the check says %+v, want %q", links, want)
	}
	if traces := g.in.traces(g.r); !slices.Contains(traces, trace{AgyMCP, agyMCPFile(g.home), ""}) || !slices.Contains(traces, trace{AgyAllow, agySettingsFile(g.home), ""}) {
		t.Errorf("an install by hand of agy is not taken over: %v", traces)
	}
}

// TestAServerOfTheNameIsTheAgyServer: a server named aacpanel is the
// panel's — its command, arguments and environment are put in place where
// it stands, the rest of its entry and the order of the file stay.
func TestAServerOfTheNameIsTheAgyServer(t *testing.T) {
	was := `{"mcpServers": {"aacpanel": {"command": "/old/aacpanel-exec", "args": ["-mcp"], "disabled": false, "env": {"AACP_STATE_DIR": "/old"}}, "other": {"command": "x"}}}`
	out, changed, err := WireAgyServer([]byte(was), mcpServer{Command: "/new/aacpanel-exec", Args: []string{"-mcp"}})
	if err != nil || !changed {
		t.Fatalf("%v, changed %v", err, changed)
	}
	want := "{\n  \"mcpServers\": {\n    \"aacpanel\": {\n      \"command\": \"/new/aacpanel-exec\",\n      \"args\": [\n        \"-mcp\"\n      ],\n      \"disabled\": false\n    },\n    \"other\": {\n      \"command\": \"x\"\n    }\n  }\n}\n"
	if string(out) != want {
		t.Errorf("the file is\n%s\nwant\n%s", out, want)
	}
	if again, changed, err := WireAgyServer(out, mcpServer{Command: "/new/aacpanel-exec", Args: []string{"-mcp"}}); err != nil || changed || string(again) != string(out) {
		t.Errorf("a file in place changed: %v, %v", changed, err)
	}
}

// TestAWrapperOfAgyStays: what an earlier install wrote for agy into
// host.env is suggested ahead of the program the machine has.
func TestAWrapperOfAgyStays(t *testing.T) {
	g := agyRig(t, answer("--agents", "agy"))
	g.in.S.was.host = map[string]string{"AACP_AGY": "/opt/bin/agy-wrapper"}
	q := find(t, g.in.S, BlockY, "agy")
	if len(q.Options) != 1 || q.Options[0].Value != "/opt/bin/agy-wrapper" || q.Options[0].Source != "current setting" {
		t.Errorf("what starts agy is offered as %+v", q.Options)
	}
}
