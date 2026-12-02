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
	if want := []string{"agymcp " + mcpFile + " orig=" + backup, "dir " + filepath.Dir(settings) + " created", "agyallow " + settings + " created",
		"agyhooks " + agyHooksFile(g.home) + " created"}; !slices.Equal(g.lines(), want) {
		t.Errorf("the manifest holds %q, want %q", g.lines(), want)
	}

	wired := []string{g.read(mcpFile), g.read(settings)}
	if !g.already(g.step("agy")) || len(g.lines()) != 4 || g.read(mcpFile) != wired[0] || g.read(settings) != wired[1] {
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
	for _, made := range []string{filepath.Dir(settings), agyHooksFile(g.home)} {
		if _, err := os.Stat(made); !os.IsNotExist(err) {
			t.Errorf("what the installer made stays: %v", err)
		}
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

	if links := (agyAgent{}).links(g.in, g.r); len(links) != 2 || links[0].mark != Stop || links[1].mark != Stop {
		t.Errorf("an unwired home holds the check: %+v", links)
	}
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	links := (agyAgent{}).links(g.in, g.r)
	want := []chainLink{pass("agy tools in ~/.gemini: the server aacpanel listed, %s allowed", count(len(toolset.CodexAllowed()), "tool")),
		pass("agy hooks in ~/.gemini/config/hooks.json: %s of the kit", count(len(agyHooks(g.in.wiring().has)), "hook"))}
	if len(agyHooks(g.in.wiring().has)) == 0 || !reflect.DeepEqual(links, want) {
		t.Errorf("the check says %+v, want %+v", links, want)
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

// The person's hooks of agy, in agy's documented layout.
const theirHooks = "{\n    \"my-linter-hook\": {\n        \"PostToolUse\": [{\"matcher\": \"run_command\", \"hooks\": [{\"type\": \"command\", \"command\": \"./scripts/lint.sh\", \"timeout\": 10}]}]\n    }\n}"

// TestAgyHooksGoIntoTheirOwnGroup: the hooks of the kit agy runs go into the
// panel's group of hooks.json, each on agy's event — the stamp before every
// call of the model, the gate on run_command — and its command marked for
// the executor to read agy's protocol; the checklist nudge, which agy cannot
// serve, is not among them. The person's group stays as it was, a second run
// changes nothing, and taking agy off gives the file back byte for byte.
func TestAgyHooksGoIntoTheirOwnGroup(t *testing.T) {
	g := agyRig(t, answer("--agents", "claude,agy"), answer("--kit", "+stamp,+background,+heavy,+nudge"),
		homeFile(".gemini/config/hooks.json", theirHooks))
	file := agyHooksFile(g.home)
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	all := jsonOf(t, g.read(file))
	if theirs := jsonOf(t, theirHooks)["my-linter-hook"]; !reflect.DeepEqual(all["my-linter-hook"], theirs) || len(all) != 2 {
		t.Errorf("the groups are %v: the person's is not as it was", all)
	}
	group := all["aacpanel"].(map[string]any)
	command := func(event string, matched bool) string {
		entry := group[event].([]any)[0].(map[string]any)
		if matched {
			if entry["matcher"] != "run_command" {
				t.Errorf("%s matches %v", event, entry["matcher"])
			}
			entry = entry["hooks"].([]any)[0].(map[string]any)
		}
		c, _ := entry["command"].(string)
		return c
	}
	for event, h := range map[string]string{"PreInvocation": "prompt-stamp", "Stop": "background-reminder", "PreToolUse": "heavy-gate", "SessionStart": "task-context"} {
		c := command(event, event == "PreToolUse")
		if !strings.HasPrefix(c, "AACP_HOOK_AGY=1 ") || !strings.HasSuffix(c, g.in.execPath()+" hook "+h) {
			t.Errorf("%s runs %q, want %s marked for agy", event, c, h)
		}
	}
	if len(group) != 4 || strings.Contains(g.read(file), "checklist-reminder") {
		t.Errorf("the panel's group is %v", group)
	}
	wired := g.read(file)
	if !g.already(g.step("agy")) || g.read(file) != wired {
		t.Error("a second run changed the hooks")
	}

	g.in.S.Set(find(t, g.in.S, BlockG, "agents"), "claude", "you")
	if err := g.do(g.step("agy-off")); err != nil {
		t.Fatal(err)
	}
	if g.read(file) != theirHooks {
		t.Errorf("taken off, hooks.json is\n%s", g.read(file))
	}
}

// TestAgyHooksFollowTheKit: a part of the kit left out takes its hook out of
// the panel's group, the person's word on whether the group is enabled
// stays, and a kit of no hook agy runs takes the group out.
func TestAgyHooksFollowTheKit(t *testing.T) {
	w := Wiring{Exec: "/home/u/bin/aacpanel-exec", Kit: []string{"tools", "stamp", "heavy", "background"}}
	full, changed, err := WireAgyHooks(nil, w)
	if err != nil || !changed {
		t.Fatalf("%v, changed %v", err, changed)
	}
	o, _ := parseSettings(full)
	o.child(agyGroup).set("enabled", false)
	off := encodeSettings(o)

	w.Kit = []string{"tools"}
	out, changed, err := WireAgyHooks(off, w)
	group := jsonOf(t, string(out))["aacpanel"].(map[string]any)
	if err != nil || !changed || len(group) != 2 || group["enabled"] != false || group["SessionStart"] == nil {
		t.Errorf("the group of tools alone is %v (%v)", group, err)
	}
	w.Kit = nil
	if out, changed, err := WireAgyHooks(out, w); err != nil || !changed || strings.TrimSpace(string(out)) != "{}" {
		t.Errorf("a kit of no hook agy runs leaves %q (%v)", out, err)
	}
	if out, changed, err := WireAgyHooks([]byte(`{"aacpanel": []}`), w); err == nil || changed || out != nil {
		t.Error("a group of another shape is edited")
	}
}

// rowsUnder are the texts of the plan under the heading that starts with
// head, up to the next heading.
func rowsUnder(rows []PlanRow, head string) (heading string, under []string) {
	for i, r := range rows {
		if !r.Head || !strings.HasPrefix(r.Text, head) {
			continue
		}
		for _, u := range rows[i+1:] {
			if u.Head {
				break
			}
			under = append(under, u.Text)
		}
		return r.Text, under
	}
	return "", nil
}

// TestThePlanNamesAgysOwnDirectory: the plan names agy's settings by agy's
// own directory of each profile, and the answer of the profiles reads agy's
// own as its .gemini rather than the whole home; the panel's tools agy runs
// without asking are said in the words codex's are.
func TestThePlanNamesAgysOwnDirectory(t *testing.T) {
	g := agyRig(t, answer("--agents", "codex,agy"), homeFile(".codex/config.toml", ""))
	rows := g.in.S.Plan()
	approved := count(len(toolset.CodexAllowed()), "tool") + " approved"
	heading, agy := rowsUnder(rows, "In agy settings")
	if heading != "In agy settings — ~/.gemini" {
		t.Errorf("the heading of agy's settings is %q", heading)
	}
	_, codex := rowsUnder(rows, "In codex settings")
	for name, under := range map[string][]string{"agy": agy, "codex": codex} {
		if text := strings.Join(under, "\n"); !strings.Contains(text, approved) || strings.Contains(text, "allow rule") {
			t.Errorf("the plan of %s does not say %q:\n%s", name, approved, text)
		}
	}
	if values := planText(g.in.S); !strings.Contains(values, "profiles ~/.gemini (") {
		t.Errorf("the values do not name agy's own profile by its .gemini:\n%s", values)
	}

	two := agyRig(t, answer("--agents", "agy"), answer("--agy-home", "~,~/.gemini-profiles/work"))
	if heading, _ := rowsUnder(two.in.S.Plan(), "In agy settings"); heading != "In agy settings — ~/.gemini, ~/.gemini-profiles/work/.gemini" {
		t.Errorf("the heading of two profiles is %q", heading)
	}
	if values := planText(two.in.S); !strings.Contains(values, "profiles ~/.gemini, ~/.gemini-profiles/work (") {
		t.Errorf("the values do not name a profile by its directory:\n%s", values)
	}
}

// TestAgyProfilesAreAskedAndWritten: the profiles of agy are asked with agy
// — the home itself and every profile ~/.gemini-profiles holds, or the ones
// host.env lists — and the answer goes into host.env, joined by colons.
func TestAgyProfilesAreAskedAndWritten(t *testing.T) {
	g := agyRig(t, answer("--agents", "agy"), homeFile(".gemini-profiles/work/.gemini/config/mcp_config.json", ""))
	work := filepath.Join(g.home, ".gemini-profiles", "work")
	if v, _ := g.in.S.Value("agyhomes"); v.Value != g.home+","+work {
		t.Errorf("the profiles are %q, want the home and %s", v.Value, work)
	}
	if want := (Var{Key: "AACP_AGY_HOMES", Value: g.home + ":" + work}); !slices.Contains(g.in.S.HostEnv(), want) {
		t.Errorf("host.env does not carry %v: %v", want, g.in.S.HostEnv())
	}
	g.in.S.was.host = map[string]string{"AACP_AGY_HOMES": "~:/srv/agy-lab"}
	if q := find(t, g.in.S, BlockY, "agyhomes"); q.Default != g.home+",/srv/agy-lab" || q.Flag != "--agy-home" {
		t.Errorf("over an earlier install the profiles suggested are %q", q.Default)
	}

	flagged := agyRig(t, answer("--agents", "agy"), answer("--agy-home", "~/.gemini-profiles/lab"))
	lab := filepath.Join(flagged.home, ".gemini-profiles", "lab")
	if v, _ := flagged.in.S.Value("agyhomes"); v.Value != lab || !slices.Equal(flagged.in.S.agyHomes(), []string{lab}) {
		t.Errorf("the profiles of the flag are %q", v.Value)
	}
	if plan := planText(flagged.in.S); !strings.Contains(plan, "the profile ~/.gemini-profiles/lab, a shadow of your home") {
		t.Errorf("the plan does not say the profile is made:\n%s", plan)
	}
}

// profileRig is a run serving codex and agy, each with a home of its own
// and one of the contour work; the profile of work is not there yet.
func profileRig(t *testing.T) (*rig, string) {
	t.Helper()
	g := agyRig(t, answer("--agents", "codex,agy"), answer("--codex", "/usr/bin/codex"),
		answer("--codex-home", "~/.codex,~/.codex-profiles/work"), answer("--agy-home", "~,~/.gemini-profiles/work"),
		homeFile(".codex/config.toml", ""), homeFile(".gitconfig", "[user]\n"), homeFile(".config/antigravity/credential-user-scope", "scope"),
		homeFile(".gemini/config/mcp_config.json", ""))
	return g, filepath.Join(g.home, ".gemini-profiles", "work")
}

// wiredIn tells which of agy's files of a profile hold the panel's part.
func wiredIn(g *rig, profile string) []string {
	var out []string
	for _, tr := range agyTraces(g.m, profile) {
		out = append(out, string(tr.kind))
	}
	return out
}

// TestAgyWiresEveryProfile: a profile that is not there is made a shadow of
// the home — links to the home's entries, the sign-in mark in ~/.config
// reached through them, a .gemini of its own — and on record; the panel's
// server, rules and hooks go into the profile and into the home alike. Each
// profile is the contour of its name, one with the codex home of that name,
// and a link of the check. A second run changes nothing.
func TestAgyWiresEveryProfile(t *testing.T) {
	g, work := profileRig(t)
	if want := (Var{Key: "AACP_AGY_HOMES", Value: g.home + ":" + work}); !slices.Contains(g.in.S.HostEnv(), want) {
		t.Errorf("host.env does not carry %v", want)
	}
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	all := []string{"agymcp", "agyallow", "agyhooks"}
	for _, p := range []string{g.home, work} {
		if got := wiredIn(g, p); !slices.Equal(got, all) {
			t.Errorf("%s holds %q of the panel", p, got)
		}
	}
	if !slices.Contains(g.lines(), "agyprofile "+work+" created") {
		t.Errorf("the profile made is not on record: %q", g.lines())
	}
	if to, err := os.Readlink(filepath.Join(work, ".gitconfig")); err != nil || to != filepath.Join(g.home, ".gitconfig") {
		t.Errorf("the profile's .gitconfig leads to %q (%v)", to, err)
	}
	if g.read(filepath.Join(work, ".config", "antigravity", "credential-user-scope")) != "scope" {
		t.Error("agy in the profile does not see its sign-in mark")
	}
	if st, err := os.Lstat(agyHome(work)); err != nil || !st.IsDir() {
		t.Errorf("the profile's .gemini is %v (%v), want a directory of its own", st.Mode(), err)
	}
	if _, err := os.Lstat(filepath.Join(work, ".gemini-profiles")); !os.IsNotExist(err) {
		t.Errorf("the profile links to the profiles: %v", err)
	}

	c := g.in.S.mapContours()
	if len(c) != 2 || c[0].Name != "personal" || c[1].Name != "work" || c[1].Dir != filepath.Join(g.home, ".codex-profiles", "work") {
		t.Errorf("the contours of codex and agy are %+v", c)
	}
	alone := (agyAgent{}).contours(g.in.S)
	if len(alone) != 2 || alone[0] != (contour{Dir: agyHome(g.home), Name: "personal"}) || alone[1] != (contour{Dir: agyHome(work), Name: "work"}) {
		t.Errorf("the contours of agy's profiles are %+v", alone)
	}

	links := (agyAgent{}).links(g.in, g.r)
	if len(links) != 5 || links[2] != pass("agy profile ~/.gemini-profiles/work: a shadow of the home") ||
		slices.ContainsFunc(links, func(l chainLink) bool { return l.mark != Pass }) {
		t.Errorf("the check of two profiles says %+v", links)
	}

	lines := len(g.lines())
	if !g.already(g.step("agy")) || len(g.lines()) != lines {
		t.Errorf("a second run changed the profiles: %q", g.lines())
	}
}

// TestAgyTidiesAProfileTheHomeMovedFrom: an entry gone from the home leaves
// a link to nothing in the profile; the check says so, and the next run
// takes the link out and links what is new.
func TestAgyTidiesAProfileTheHomeMovedFrom(t *testing.T) {
	g, work := profileRig(t)
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(g.home, ".gitconfig")); err != nil {
		t.Fatal(err)
	}
	g.write(filepath.Join(g.home, ".bashrc"), "export X=1\n", 0o644)
	links := (agyAgent{}).links(g.in, g.r)
	if want := "agy profile ~/.gemini-profiles/work links to what left the home: .gitconfig"; !slices.ContainsFunc(links, func(l chainLink) bool {
		return l.mark == Stop && l.text == want
	}) {
		t.Errorf("the check says %+v, want %q", links, want)
	}
	if g.already(g.step("agy")) {
		t.Fatal("a profile out of line with the home is done")
	}
	if _, err := os.Lstat(filepath.Join(work, ".gitconfig")); !os.IsNotExist(err) {
		t.Errorf("the link to what left the home stays: %v", err)
	}
	if to, err := os.Readlink(filepath.Join(work, ".bashrc")); err != nil || to != filepath.Join(g.home, ".bashrc") {
		t.Errorf("what is new in the home is not linked: %q (%v)", to, err)
	}
}

// TestUninstallLeavesTheAgyProfiles: uninstall takes the panel out of every
// profile and leaves the profile it made whole — its links and its .gemini
// with the conversations agy keeps there — naming it with the command that
// deletes it; the home is no profile to name.
func TestUninstallLeavesTheAgyProfiles(t *testing.T) {
	g, work := profileRig(t)
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	talk := filepath.Join(agyHome(work), "antigravity-cli", "conversations", "c1.pb")
	g.write(talk, "conversation", 0o600)
	es, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	rm := NewRemoval(g.m, g.in.f(), es, "")
	if err := g.do(rm.Steps()[0]); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{g.home, work} {
		if got := wiredIn(g, p); len(got) > 0 {
			t.Errorf("after uninstall %s holds %q of the panel", p, got)
		}
	}
	if g.read(talk) != "conversation" {
		t.Error("the profile's conversation went")
	}
	if _, err := os.Readlink(filepath.Join(work, ".gitconfig")); err != nil {
		t.Errorf("the profile's links went: %v", err)
	}
	want := "the agy profile ~/.gemini-profiles/work, its conversations in .gemini with it: rm -r ~/.gemini-profiles/work"
	left := rm.Left()
	if !slices.Contains(left, want) || slices.ContainsFunc(left, func(l string) bool { return strings.Contains(l, "the agy profile ~,") }) {
		t.Errorf("uninstall leaves\n%s\nwant %q", strings.Join(left, "\n"), want)
	}
	if plan := strings.Join(planTexts(rm.Plan()), "\n"); !strings.Contains(plan, want) {
		t.Errorf("the plan of uninstall does not name the profile:\n%s", plan)
	}
}

// TestAgyTakenOffLeavesItsProfiles: taking agy off takes the panel out of
// every profile, leaves the profile it made as uninstall does, and says so
// at the end of the run.
func TestAgyTakenOffLeavesItsProfiles(t *testing.T) {
	g, work := profileRig(t)
	if err := g.do(g.step("agy")); err != nil {
		t.Fatal(err)
	}
	g.in.S.Set(find(t, g.in.S, BlockG, "agents"), "codex", "you")
	if err := g.do(g.step("agy-off")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{g.home, work} {
		if got := wiredIn(g, p); len(got) > 0 {
			t.Errorf("taken off, %s holds %q of the panel", p, got)
		}
	}
	if st, err := os.Lstat(agyHome(work)); err != nil || !st.IsDir() {
		t.Errorf("taken off, the profile's .gemini is %v", err)
	}
	if want := "the agy profile ~/.gemini-profiles/work, its conversations in .gemini with it: rm -r ~/.gemini-profiles/work"; !slices.Contains(g.r.Reminders(), want) {
		t.Errorf("the run ends with %q, want %q", g.r.Reminders(), want)
	}
	if slices.ContainsFunc(g.lines(), func(l string) bool { return strings.HasPrefix(l, "agy") }) {
		t.Errorf("agy is still on record: %q", g.lines())
	}
}
