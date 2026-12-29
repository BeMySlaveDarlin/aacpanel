package launcher

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/mcp"
	"aacpanel/internal/schema"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

// The agy launch reads its part of the schema whole: every key of agy and
// every common one lands in what agy starts with, and none of claude's or
// codex's — so a key added to the agy tab without a launch behind it fails
// here.
func TestTheAgyLaunchTakesEveryKeyOfAgy(t *testing.T) {
	for _, p := range schema.Params() {
		if p.Host {
			continue
		}
		raw, err := json.Marshal(map[string]any{p.Key: sample(t, p)})
		if err != nil {
			t.Fatal(err)
		}
		got, warns := ParseAgy(raw)
		if len(warns) != 0 {
			t.Errorf("%s: the agy launch complained about a value the schema accepts: %v", p.Key, warns)
		}
		took := !reflect.DeepEqual(got, AgyParams{Transport: TransportStream})
		if p.Key == keyAgyTransport {
			took = got.Transport == TransportTmux
		}
		switch mine := p.Agent == schema.AgentAgy || p.Agent == ""; {
		case mine && !took:
			t.Errorf("%s: the agy launch read the key and kept nothing of it", p.Key)
		case !mine && took:
			t.Errorf("%s is not agy's, and the agy launch took it: %+v", p.Key, got)
		}
	}
	got, warns := ParseAgy(json.RawMessage(`{"agent":"agy","agyPermissionMode":"yolo","agyModel":"claude-opus-4-7"}`))
	if got.Agent != schema.AgentAgy || got.PermissionMode != "" || got.Model != "" || len(warns) != 2 {
		t.Errorf("values the schema refuses read as %+v with %v", got, warns)
	}
	off, warns := ParseAgy(json.RawMessage(`{"agent":"agy","panelTools":false}`))
	if len(warns) != 0 || off.PanelTools == nil || *off.PanelTools {
		t.Errorf("panelTools=false read as %+v with %v", off, warns)
	}
	// Unified permission stops map through the single table to ACP modes.
	for stop, want := range map[string]string{
		"plan":        agy.ModePlan,
		"ask":         agy.ModeDefault,
		"acceptEdits": agy.ModeAcceptEdits,
		"auto":        agy.ModeAuto,
	} {
		parsed, warns := ParseAgy(json.RawMessage(`{"agyPermissionMode":"` + stop + `"}`))
		if len(warns) != 0 || parsed.ACPMode() != want {
			t.Errorf("agyPermissionMode=%q -> ACPMode=%q (warns %v), want %q", stop, parsed.ACPMode(), warns, want)
		}
		if back := agy.PermissionFromACP(want); back != stop {
			t.Errorf("PermissionFromACP(%q) = %q, want %q", want, back, stop)
		}
	}
}

// A host with no desktop is warned about the Secret Service it lacks, unless
// it was told to keep agy's sign-in in a file.
func TestAgySessionEnvWarnsOfNoDesktopOnlyWhenTheSignInNeedsOne(t *testing.T) {
	t.Setenv(procEnv, t.TempDir())
	own := []string{"PATH=/usr/bin"}
	if _, warns := AgySessionEnv(own, ":0", "", "", true); len(warns) != 1 || !strings.Contains(warns[0], "Secret Service") {
		t.Errorf("a host without a desktop is warned with %q", warns)
	}
	env, warns := AgySessionEnv(append(own, agyFileSignInEnv+"=1"), ":0", "", "", true)
	if len(warns) != 0 {
		t.Errorf("a sign-in kept in a file is warned about: %q", warns)
	}
	if envValue(env, agyFileSignInEnv) != "1" {
		t.Error("agy is not told to keep its sign-in in a file")
	}
}

func TestAgySessionEnvUsesDesktopBusAndDropsDesktopGUI(t *testing.T) {
	// Open a real Unix socket so checkBus accepts the desktop bus address.
	sockDir, err := os.MkdirTemp("/tmp", "agybus")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	busSock := filepath.Join(sockDir, "bus")
	ln, err := net.Listen("unix", busSock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	desktopBus := "unix:path=" + busSock

	fakeProc(t, fproc{
		pid:  42,
		comm: "plasmashell",
		env: []string{
			"DISPLAY=:0",
			"WAYLAND_DISPLAY=wayland-0",
			"KDE_FULL_SESSION=true",
			"XDG_CURRENT_DESKTOP=KDE",
			"DBUS_SESSION_BUS_ADDRESS=" + desktopBus,
		},
	})

	own := []string{
		"HOME=/home/u",
		"PATH=/usr/bin",
		"DISPLAY=:0",
		"WAYLAND_DISPLAY=wayland-0",
		"KDE_FULL_SESSION=true",
		"XDG_CURRENT_DESKTOP=KDE",
		"CLAUDE_CONFIG_DIR=/home/u/.claude",
		"INVOCATION_ID=unit-1",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
		"BROWSER=firefox",
		"AGY_CLI_DISABLE_AUTO_UPDATE=false",
	}

	env, warns := AgySessionEnv(own, ":0", "en_US.UTF-8", "lead", true)
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings with live desktop bus: %v", warns)
	}
	if got := envValue(env, "DBUS_SESSION_BUS_ADDRESS"); got != desktopBus {
		t.Errorf("DBUS_SESSION_BUS_ADDRESS = %q, want desktop bus %q", got, desktopBus)
	}
	if got := envValue(env, "BROWSER"); got != "true" {
		t.Errorf("BROWSER = %q, want true", got)
	}
	if got := envValue(env, "AGY_CLI_DISABLE_AUTO_UPDATE"); got != "true" {
		t.Errorf("AGY_CLI_DISABLE_AUTO_UPDATE = %q, want true", got)
	}
	if got := envValue(env, ParentEnv); got != "lead" {
		t.Errorf("%s = %q, want lead", ParentEnv, got)
	}
	if got := envValue(env, agy.MCPOffEnv); got != "" {
		t.Errorf("%s should be unset when panelTools is on, got %q", agy.MCPOffEnv, got)
	}
	for _, banned := range []string{
		"DISPLAY", "WAYLAND_DISPLAY", "KDE_FULL_SESSION", "XDG_CURRENT_DESKTOP",
		"CLAUDE_CONFIG_DIR", "INVOCATION_ID",
	} {
		if envValue(env, banned) != "" {
			t.Errorf("variable %s leaked into agy environment", banned)
		}
	}

	// agy summarizes only at the end of the window, unless the host says when.
	if got := envValue(env, AgyAutoCompactEnv); got != "99%" {
		t.Errorf("%s = %q, want 99%%", AgyAutoCompactEnv, got)
	}
	hostEnv, _ := AgySessionEnv(append(slices.Clone(own), AgyAutoCompactEnv+"=80%"), ":0", "en_US.UTF-8", "", true)
	if got := envValue(hostEnv, AgyAutoCompactEnv); got != "80%" {
		t.Errorf("%s = %q, want the threshold of the host", AgyAutoCompactEnv, got)
	}

	offEnv, _ := AgySessionEnv(own, ":0", "en_US.UTF-8", "", false)
	if got := envValue(offEnv, agy.MCPOffEnv); got != "1" {
		t.Errorf("panelTools=false must set %s=1, got %q", agy.MCPOffEnv, got)
	}
}

func fakeAgyHolder(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.json")
	bin := filepath.Join(dir, "hold-agy")
	body := "#!/bin/sh\ncat > " + specPath + "\n" + script + "\n"
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	was := agyHolderCommand
	agyHolderCommand = func() (string, []string, error) { return bin, nil, nil }
	t.Cleanup(func() { agyHolderCommand = was })
	return specPath
}

func fakeExecutable(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func playAgyHolder(t *testing.T, specPath, sid string, pid int) {
	t.Helper()
	go func() {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
			raw, err := os.ReadFile(specPath)
			if err != nil || len(raw) == 0 {
				continue
			}
			var s agy.Spec
			if json.Unmarshal(raw, &s) != nil || s.ReadyPath == "" {
				continue
			}
			body, _ := json.Marshal(agy.Ready{SessionID: sid, PID: pid, Holder: os.Getpid()})
			_ = os.WriteFile(s.ReadyPath, body, 0o600)
			return
		}
	}()
}

func TestRunAgyStartsHolderWithAllowedToolsAndFallbackMCP(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)

	const wantSID = "44444444-4444-4444-8444-444444444444"
	agyExe := fakeExecutable(t, "agy", "exit 0")
	proj := t.TempDir()

	// Case 1: unwired home -> fallback MCPServers + AllowedTools from toolset.AllowedFor.
	home1 := t.TempDir()
	specPath1 := fakeAgyHolder(t, "sleep 5")
	playAgyHolder(t, specPath1, wantSID, 701)

	rep, err := Run(context.Background(), Spec{
		Dir:     proj,
		Session: "gem",
		Parent:  "lead",
		Agy: &AgySpec{
			Home:    home1,
			Contour: "personal",
			Bin:     agyExe,
			Model:   "gemini-4-neon",
			Effort:  "low",
			Mode:    agy.ModeAuto,
			Intent:  "hello",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Transport != TransportStream || rep.Agent != 701 || rep.Conversation != wantSID || rep.Session != "gem" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	var got1 agy.Spec
	if err := json.Unmarshal(readFile(t, specPath1), &got1); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got1.Argv, []string{agyExe, "acp", "--gemini_dir=" + home1}) {
		t.Errorf("argv = %v", got1.Argv)
	}
	if len(got1.MCPServers) != 1 || got1.MCPServers[0].Name != mcp.ServerName {
		t.Errorf("unwired home did not pass fallback panel MCP server: %+v", got1.MCPServers)
	}
	if !slices.Contains(got1.AllowedTools, "checklist") {
		t.Errorf("AllowedTools lacks checklist: %v", got1.AllowedTools)
	}
	if slices.Contains(got1.AllowedTools, "session_open") {
		t.Errorf("AllowedTools must not auto-approve session_open: %v", got1.AllowedTools)
	}

	// Case 2: wired home (config/mcp_config.json defines aacpanel) -> no duplicate MCPServers,
	// AllowedTools still passed so the holder auto-approves call_mcp_tool.
	home2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home2, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home2, "config", "mcp_config.json"),
		[]byte(`{"mcpServers":{"aacpanel":{"command":"/bin/aacpanel-exec","args":["-mcp"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	specPath2 := fakeAgyHolder(t, "sleep 5")
	playAgyHolder(t, specPath2, wantSID, 702)
	if _, err := Run(context.Background(), Spec{
		Dir: proj, Session: "gem-wired", Agy: &AgySpec{Home: home2, Bin: agyExe},
	}); err != nil {
		t.Fatal(err)
	}
	var got2 agy.Spec
	if err := json.Unmarshal(readFile(t, specPath2), &got2); err != nil {
		t.Fatal(err)
	}
	if len(got2.MCPServers) != 0 {
		t.Errorf("wired home should not duplicate MCPServers: %+v", got2.MCPServers)
	}
	if !slices.Contains(got2.AllowedTools, "checklist") {
		t.Errorf("wired home lost AllowedTools: %v", got2.AllowedTools)
	}

	// Case 3: panelTools=false -> no MCPServers, no AllowedTools, AACP_MCP_OFF=1.
	off := false
	specPath3 := fakeAgyHolder(t, "sleep 5")
	playAgyHolder(t, specPath3, wantSID, 703)
	if _, err := Run(context.Background(), Spec{
		Dir: proj, Session: "gem-off", Agy: &AgySpec{Home: home1, Bin: agyExe, PanelTools: &off},
	}); err != nil {
		t.Fatal(err)
	}
	var got3 agy.Spec
	if err := json.Unmarshal(readFile(t, specPath3), &got3); err != nil {
		t.Fatal(err)
	}
	if len(got3.MCPServers) != 0 || len(got3.AllowedTools) != 0 || envValue(got3.Env, agy.MCPOffEnv) != "1" {
		t.Errorf("panelTools=false spec = mcp:%v allowed:%v off:%q", got3.MCPServers, got3.AllowedTools, envValue(got3.Env, agy.MCPOffEnv))
	}

	// Refusals: missing home and non-Gemini model.
	if _, err := Run(context.Background(), Spec{Dir: proj, Session: "bad", Agy: &AgySpec{Home: "/nonexistent/agy/home", Bin: agyExe}}); err == nil {
		t.Error("missing agy home was not refused")
	}
	if _, err := Run(context.Background(), Spec{Dir: proj, Session: "bad", Agy: &AgySpec{Home: home1, Bin: agyExe, Model: "claude-opus-5-5"}}); err == nil {
		t.Error("non-Gemini model was not refused")
	}
}

func TestRunAgyFailsImmediatelyWhenHolderExits(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)
	agyExe := fakeExecutable(t, "agy", "exit 0")
	fakeAgyHolder(t, "echo 'Authentication required' >&2; exit 1")

	started := time.Now()
	_, err := Run(context.Background(), Spec{
		Dir:     t.TempDir(),
		Session: "gem",
		Agy:     &AgySpec{Home: t.TempDir(), Bin: agyExe},
	})
	if err == nil || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("expected immediate holder failure, got %v", err)
	}
	if time.Since(started) > agyStartWait/2 {
		t.Errorf("waited too long for dead agy holder")
	}
}

func TestTakenNamesReservesLiveAgySessions(t *testing.T) {
	shortRuntime(t)
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	const sid = "55555555-5555-4555-8555-555555555555"
	sum := agy.Summary{
		Summary: stream.Summary{
			Protocol:  agy.Protocol,
			Name:      "gem",
			SessionID: sid,
			PID:       os.Getpid(),
			Holder:    os.Getpid(),
		},
		Agent: agy.Agent,
	}
	body, _ := json.Marshal(sum)
	if err := os.WriteFile(stream.StatePath(sid), body, 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := FreeName("gem")
	if err != nil {
		t.Fatal(err)
	}
	if name != "gem-2" {
		t.Errorf("FreeName(gem) = %q, want gem-2 while live agy session holds gem", name)
	}
}

func TestRunAgyResumeHelperInParentsProjectTakesFreeName(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)

	const helperSID = "77777777-7777-4777-8777-777777777777"
	agyExe := fakeExecutable(t, "agy", "exit 0")
	proj := t.TempDir()
	home := t.TempDir()

	// Even when the parent has no live process in takenNames (e.g. sleeping
	// parent), a resumed helper targeting the parent's project name must take
	// a free suffix rather than standing under its own name.
	specPath := fakeAgyHolder(t, "sleep 5")
	playAgyHolder(t, specPath, helperSID, 710)
	rep, err := Run(context.Background(), Spec{
		Dir:     proj,
		Session: "lead",
		Resume:  helperSID,
		Parent:  "lead",
		Agy:     &AgySpec{Home: home, Contour: "personal", Bin: agyExe},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Session != "lead-2" {
		t.Fatalf("resumed helper session = %q, want lead-2 (must not take parent's name)", rep.Session)
	}
	var got agy.Spec
	if err := json.Unmarshal(readFile(t, specPath), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "lead-2" || got.Parent != "lead" || !got.Resumed || got.SessionID != helperSID {
		t.Fatalf("holder spec = %+v, want name=lead-2 parent=lead resumed=%s", got, helperSID)
	}
}

func TestAgyCallerMatchesMetaAndHome(t *testing.T) {
	shortRuntime(t)
	home := t.TempDir()
	const sid = "66666666-6666-4666-8666-666666666666"
	fakeProc(t, fproc{
		pid:  808,
		comm: "agy",
		args: []string{"/home/u/.local/bin/agy", "acp", "--gemini_dir=" + home},
	})
	if !IsAgy(808) {
		t.Fatal("IsAgy(808) = false, want true")
	}
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	sum := agy.Summary{
		Summary: stream.Summary{Protocol: agy.Protocol, Name: "gem-live", SessionID: sid, PID: 808, Holder: os.Getpid()},
		Agent:   agy.Agent,
		CWD:     "/srv/proj",
		AgyHome: home,
	}
	raw, _ := json.Marshal(sum)
	if err := os.WriteFile(stream.StatePath(sid), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	meta, _ := json.Marshal(map[string]string{
		"antigravity.google/conversation_id": sid,
		"antigravity.google/artifacts_dir":   filepath.Join(home, "antigravity-cli", "brain", sid),
	})
	b, err := AgyCaller(808, meta)
	if err != nil {
		t.Fatal(err)
	}
	if b.Place.ConfigDir != home || b.Place.Dir != "/srv/proj" || b.Name != "gem-live" || b.SessionID != sid || b.PID != 808 {
		t.Errorf("binding = %+v", b)
	}

	// Forged artifacts_dir pointing to another home must be rejected.
	forged, _ := json.Marshal(map[string]string{
		"antigravity.google/conversation_id": sid,
		"antigravity.google/artifacts_dir":   "/srv/other/antigravity-cli/brain/" + sid,
	})
	if _, err := AgyCaller(808, forged); err == nil {
		t.Error("forged artifacts_dir was accepted")
	}
	if _, err := AgyCaller(808, nil); err == nil {
		t.Error("empty _meta was accepted")
	}
}

func TestAgyModelsFiltersNonGemini(t *testing.T) {
	fakeProc(t)
	script := `printf '\rFetching...\rgemini-4-neon-high  Gemini 4 Neon (High)\ngemini-4-neon-low  Gemini 4 Neon (Low)\nclaude-opus-5-5-high  Claude Opus 5.5 (High)\n'`
	exe := fakeExecutable(t, "agy", script)
	t.Setenv(agyProgramEnv, exe)

	rep := AgyModels(context.Background(), AgyModelsSpec{Dir: t.TempDir()})
	if rep.Error != "" {
		t.Fatalf("AgyModels error = %q", rep.Error)
	}
	if len(rep.Models) != 1 || rep.Models[0].Model != "gemini-4-neon" || !slices.Equal(rep.Models[0].Efforts, []string{"low", "high"}) {
		t.Fatalf("AgyModels = %+v", rep.Models)
	}
}

func TestRunAgyForkForwardsAndClearsLaunched(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)
	const (
		oldSID = "11111111-1111-4111-8111-111111111111"
		newSID = "22222222-2222-4222-8222-222222222222"
	)
	agyExe := fakeExecutable(t, "agy", "exit 0")
	home := t.TempDir()
	proj := t.TempDir()

	specPath := fakeAgyHolder(t, "sleep 5")
	playAgyHolder(t, specPath, newSID, 709)

	rep, err := Run(context.Background(), Spec{
		Dir:     proj,
		Session: "gem-moved",
		Resume:  oldSID,
		Agy: &AgySpec{
			Home:         home,
			Contour:      "personal",
			Bin:          agyExe,
			Fork:         true,
			SwitchedFrom: oldSID,
			Intent:       "Continue in worktree",
		},
	})
	if err != nil {
		t.Fatalf("Run fork failed: %v", err)
	}
	if rep.Conversation != newSID || rep.Session != "gem-moved" {
		t.Fatalf("report = %+v", rep)
	}
	var got agy.Spec
	if err := json.Unmarshal(readFile(t, specPath), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Resumed || !got.Fork || got.SessionID != oldSID || got.SwitchedFrom != oldSID {
		t.Fatalf("holder spec did not forward fork fields: %+v", got)
	}
	var saved Spec
	if err := json.Unmarshal(got.Launched, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Agy == nil || saved.Agy.Fork || saved.Agy.SwitchedFrom != "" {
		t.Fatalf("saved Launched kept transient fork fields: %+v", saved.Agy)
	}
	// Tmux transport refuses fork.
	if _, err := Run(context.Background(), Spec{
		Dir: proj, Session: "gem-tmux", Resume: oldSID,
		Agy: &AgySpec{Home: home, Bin: agyExe, Transport: TransportTmux, Fork: true},
	}); err == nil || !strings.Contains(err.Error(), "ACP holder") {
		t.Errorf("tmux fork err = %v, want ACP holder refusal", err)
	}
}

func TestRunAgyPendingFromForwardsAndClearsLaunched(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)
	const (
		oldSID = "11111111-1111-4111-8111-111111111111"
		newSID = "22222222-2222-4222-8222-222222222222"
	)
	agyExe := fakeExecutable(t, "agy", "exit 0")
	home := t.TempDir()
	proj := t.TempDir()

	specPath := fakeAgyHolder(t, "sleep 5")
	playAgyHolder(t, specPath, newSID, 710)

	rep, err := Run(context.Background(), Spec{
		Dir:     proj,
		Session: "gem-fresh",
		Agy: &AgySpec{
			Home:        home,
			Contour:     "personal",
			Bin:         agyExe,
			PendingFrom: oldSID,
			Intent:      "pick up",
		},
	})
	if err != nil {
		t.Fatalf("Run fresh restart failed: %v", err)
	}
	if rep.Conversation != newSID || rep.Session != "gem-fresh" {
		t.Fatalf("report = %+v", rep)
	}
	var got agy.Spec
	if err := json.Unmarshal(readFile(t, specPath), &got); err != nil {
		t.Fatal(err)
	}
	if got.Resumed || got.Fork || got.PendingFrom != oldSID {
		t.Fatalf("holder spec did not forward PendingFrom: %+v", got)
	}
	var saved Spec
	if err := json.Unmarshal(got.Launched, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Agy == nil || saved.Agy.PendingFrom != "" {
		t.Fatalf("saved Launched kept transient PendingFrom: %+v", saved.Agy)
	}
}

func TestRunAgyPanelContinuationIsNotDoubleWrappedAndClearedFromLaunched(t *testing.T) {
	shortRuntime(t)
	fakeProc(t)
	const sid = "33333333-3333-4333-8333-333333333333"
	agyExe := fakeExecutable(t, "agy", "exit 0")
	home := t.TempDir()
	proj := t.TempDir()

	specPath := fakeAgyHolder(t, "sleep 5")
	playAgyHolder(t, specPath, sid, 711)

	panelMsg := action.ContinuationMessage(action.Interruption{
		Cause: action.InterruptRestart,
		Busy:  true,
	})
	if _, err := Run(context.Background(), Spec{
		Dir:       proj,
		Session:   "gem-cont",
		Resume:    sid,
		IntentKey: sessionintent.Restart,
		Agy: &AgySpec{
			Home:    home,
			Contour: "personal",
			Bin:     agyExe,
			Intent:  panelMsg,
		},
	}); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	var got agy.Spec
	if err := json.Unmarshal(readFile(t, specPath), &got); err != nil {
		t.Fatal(err)
	}
	if got.Intent != panelMsg {
		t.Errorf("holder received %q, want verbatim %q", got.Intent, panelMsg)
	}
	var saved Spec
	if err := json.Unmarshal(got.Launched, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Agy == nil || saved.Agy.Intent != "" {
		t.Fatalf("saved Launched kept transient panel continuation intent: %+v", saved.Agy)
	}
}
