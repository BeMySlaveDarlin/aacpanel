package executor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/plugin"
)

func isolatePluginEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Cleanup(func() {
		// Approved plugin copies are frozen read-only (0555/0444); restore write
		// bits so testing.T TempDir cleanup can remove them.
		_ = removeReadOnlyTree(filepath.Join(home, ".aacpanel", "plugins"))
	})
	t.Setenv("HOME", home)
	t.Setenv("AACP_ROOT", filepath.Join(home, ".aacpanel"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	return home
}

func installFakeSystemdRun(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "systemd-run")
	script := `#!/bin/sh
# Skip systemd-run options up to "--" and execute the inner command directly.
while [ "$#" -gt 0 ]; do
    if [ "$1" = "--" ]; then
        shift
        break
    fi
    shift
done
exec "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	systemctl := filepath.Join(dir, "systemctl")
	if err := os.WriteFile(systemctl, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, wrapper)
	t.Setenv(systemctlEnv, systemctl)
}

func TestPluginUnitArgsConfinement(t *testing.T) {
	args := pluginUnitArgs(
		"aacp-plugin-sample_acme-deadbeef.service",
		"sample_acme",
		"/home/u/.aacpanel/plugins/sample/abc",
		"/home/u/.local/state/aacpanel/plugins/sample_acme",
		"/home/u/.local/state/aacpanel/secrets/plugins/sample_acme",
		"/home/u/.local/state/aacpanel/plugins-ctx/sample_acme",
		"/home/u/.aacpanel/plugins/sample/abc/bin/server",
		[]string{"--stdio"},
		[]string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"},
		"8-23",
	)
	for _, want := range []string{
		"--user", "--quiet", "--pipe", "--wait", "--collect",
		"--slice=" + AgentsSlice,
		"--property=MemoryMax=256M",
		"--property=MemorySwapMax=0",
		"--property=TasksMax=64",
		"--property=CPUQuota=50%",
		"--property=RuntimeMaxSec=3600",
		"--property=TimeoutStopSec=5s",
		"--property=KillMode=control-group",
		"--property=OOMPolicy=kill",
		"--property=NoNewPrivileges=yes",
		"--property=RestrictSUIDSGID=yes",
		"--property=LockPersonality=yes",
		"--property=ProtectSystem=strict",
		"--property=ProtectHome=tmpfs",
		"--property=PrivateTmp=yes",
		"--property=PrivateDevices=yes",
		"--property=ProtectKernelTunables=yes",
		"--property=ProtectKernelModules=yes",
		"--property=ProtectKernelLogs=yes",
		"--property=ProtectControlGroups=yes",
		"--property=RestrictNamespaces=yes",
		"--property=UMask=0077",
		"--property=WorkingDirectory=/home/u/.aacpanel/plugins/sample/abc",
		"--property=BindReadOnlyPaths=/home/u/.aacpanel/plugins/sample/abc",
		"--property=BindPaths=/home/u/.local/state/aacpanel/plugins/sample_acme",
		"--property=ReadWritePaths=/home/u/.local/state/aacpanel/plugins/sample_acme",
		"--property=BindReadOnlyPaths=/home/u/.local/state/aacpanel/secrets/plugins/sample_acme",
		"--property=BindReadOnlyPaths=/home/u/.local/state/aacpanel/plugins-ctx/sample_acme",
		"--property=CPUAffinity=8-23",
		"/usr/bin/env", "-i",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("missing unit property or flag %q in %v", want, args)
		}
	}
	for _, kv := range args {
		if strings.Contains(kv, "DBUS_") || strings.Contains(kv, "XDG_RUNTIME_DIR") || strings.Contains(kv, "CLAUDE") {
			t.Errorf("forbidden host env leaked into plugin unit args: %q", kv)
		}
	}
}

func TestPluginSystemdConfinementLive(t *testing.T) {
	if os.Getenv("AACP_LIVE_PLUGIN_UNIT") != "1" {
		t.Skip("live systemd unit confinement probe requires AACP_LIVE_PLUGIN_UNIT=1")
	}
	runDir := os.Getenv("XDG_RUNTIME_DIR")
	if runDir == "" {
		t.Skip("XDG_RUNTIME_DIR is unset")
	}
	bus := filepath.Join(runDir, "bus")
	if _, err := os.Stat(bus); err != nil {
		t.Skip("systemd user manager bus is unavailable")
	}
	home := isolatePluginEnv(t)
	foreignSecret := filepath.Join(home, "foreign-secret")
	if err := os.WriteFile(foreignSecret, []byte("top-secret-other"), 0o600); err != nil {
		t.Fatal(err)
	}
	copyDir := filepath.Join(home, "copy")
	stateDir, secretsDir, contextDir, err := ensurePluginInstanceDirs("probe_acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(copyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copyDir, "code.txt"), []byte("ok"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("own-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contextDir, "context.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := strings.Join([]string{
		"set -eu",
		"echo w > " + filepath.Join(stateDir, "w.txt"),
		"if echo x > " + filepath.Join(copyDir, "nope") + " 2>/dev/null; then exit 11; fi",
		"if cat " + foreignSecret + " >/dev/null 2>&1; then exit 12; fi",
		"test \"$(cat " + filepath.Join(secretsDir, "token") + ")\" = own-secret",
		"test -r " + filepath.Join(contextDir, "context.json"),
	}, "\n")
	args := pluginUnitArgs(newPluginUnitName("probe_acme"), "probe_acme", copyDir, stateDir, secretsDir, contextDir, "/bin/sh", []string{"-c", probe}, []string{"PATH=/usr/local/bin:/usr/bin:/bin"}, "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemd-run", args...)
	cmd.Env = withBus(os.Environ(), "unix:path="+bus)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("live confinement probe failed: %v\n%s", err, out)
	}
}

func TestPluginGitRemotes(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := "[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = git@example.com:org/repo.git\n[remote \"upstream\"]\n\turl = https://example.com/up/repo.git\n"
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	remotes := readGitRemotes(dir)
	if remotes["origin"] != "git@example.com:org/repo.git" || remotes["upstream"] != "https://example.com/up/repo.git" {
		t.Fatalf("unexpected remotes: %+v", remotes)
	}
}

func TestPluginContextRemotesCarryNoCredentials(t *testing.T) {
	cases := map[string]string{
		"https://user:glpat-SECRET@gitlab.example.com/org/repo.git": "https://gitlab.example.com/org/repo.git",
		"https://ghp_SECRET@github.com/org/repo.git":                "https://github.com/org/repo.git",
		"http://oauth2:SECRET@git.example.com:8080/repo":            "http://git.example.com:8080/repo",
		"ssh://git:SECRET@example.com:2222/org/repo.git":            "ssh://git@example.com:2222/org/repo.git",
		"ssh://git@example.com/org/repo.git":                        "ssh://git@example.com/org/repo.git",
		"git@example.com:org/repo.git":                              "git@example.com:org/repo.git",
		"https://example.com/org/repo.git":                          "https://example.com/org/repo.git",
	}
	for in, want := range cases {
		if got := stripRemoteCredentials(in); got != want {
			t.Errorf("stripRemoteCredentials(%q) = %q, want %q", in, got, want)
		}
	}

	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := "[remote \"origin\"]\n\turl = https://me:glpat-SECRET@gitlab.example.com/org/repo.git\n"
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	pctx := &action.PluginContext{Projects: []action.PluginProjectInfo{
		{ID: 1, Name: "read", Path: dir},
		{ID: 2, Name: "given", Path: t.TempDir(), Remotes: map[string]string{"origin": "https://x-access-token:ghs_SECRET@github.com/org/given.git"}},
	}}
	ctxDir := t.TempDir()
	if err := writePluginContextFile(ctxDir, pctx, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(ctxDir, "context.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "SECRET") {
		t.Fatalf("plugin context keeps remote credentials: %s", raw)
	}
	for _, want := range []string{"https://gitlab.example.com/org/repo.git", "https://github.com/org/given.git"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("plugin context lacks remote %s: %s", want, raw)
		}
	}
}

func TestPluginApproveImmutableAndHashMismatch(t *testing.T) {
	isolatePluginEnv(t)
	src := filepath.Join(t.TempDir(), "sample")
	if err := plugin.Scaffold(plugin.ScaffoldOptions{Name: "sample", Dir: src, Build: false}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "bin", "server"), []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := inspectPluginDir(src)
	if err != nil {
		t.Fatal(err)
	}
	copyDir, err := approvePluginCopy("sample", info.SourcePath, info.Hash)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(copyDir, "aacpanel-plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o222 != 0 {
		t.Fatalf("approved manifest must be read-only, got %o", st.Mode().Perm())
	}
	execSt, err := os.Stat(filepath.Join(copyDir, "bin", "server"))
	if err != nil {
		t.Fatal(err)
	}
	if execSt.Mode().Perm() != 0o555 {
		t.Fatalf("approved executable must be 0555, got %o", execSt.Mode().Perm())
	}

	// Mutating source directory after inspection causes hash mismatch on approve.
	if err := os.WriteFile(filepath.Join(src, "extra.txt"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = approvePluginCopy("sample", info.SourcePath, strings.Repeat("c", 64))
	var pe *action.PluginError
	if !errors.As(err, &pe) || pe.Code != action.PluginCodeHashMismatch {
		t.Fatalf("expected hash_mismatch, got %v", err)
	}

	if err := removePluginCopies("sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copyDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected plugin copies removed, got %v", err)
	}
}

func TestPluginScaffoldRuntimeIdleCrashTimeoutAndSecrets(t *testing.T) {
	isolatePluginEnv(t)
	installFakeSystemdRun(t)

	origIdle, origCall := pluginIdleTimeout, pluginCallTimeout
	pluginIdleTimeout = 50 * time.Millisecond
	pluginCallTimeout = 120 * time.Millisecond
	t.Cleanup(func() {
		pluginIdleTimeout = origIdle
		pluginCallTimeout = origCall
	})

	// Build real scaffolded plugin binary.
	src := filepath.Join(t.TempDir(), "starter")
	if err := plugin.Scaffold(plugin.ScaffoldOptions{Name: "starter", Dir: src, Build: true}); err != nil {
		t.Fatal(err)
	}
	insp, err := inspectPluginDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approvePluginCopy("starter", insp.SourcePath, insp.Hash); err != nil {
		t.Fatal(err)
	}

	ex := New(nil, "")
	defer ex.ClosePlugins()

	// Create a project directory with a git remote to verify context delivery.
	projDir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(filepath.Join(projDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(projDir, ".git", "HEAD"), []byte("ref: refs/heads/feat/x\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://example.com/org/proj.git\n"), 0o644)

	pctx := &action.PluginContext{
		ContourID:   1,
		ContourName: "acme",
		Projects:    []action.PluginProjectInfo{{ID: 1, Name: "proj", Path: projDir}},
		Sessions:    []action.PluginSessionInfo{{Name: "lab", CWD: projDir, Branch: "feat/x"}},
	}

	// Call chip, view and action through the scaffolded server.
	viewResp, err := ex.PluginOp(context.Background(), action.PluginOpRequest{
		Op: action.PluginOpView, InstanceID: "starter_acme", PluginID: "starter", Hash: insp.Hash,
		Tool: "view_items", Context: pctx,
	})
	if err != nil {
		t.Fatal(err)
	}
	var tr plugin.ToolCallResult
	if err := json.Unmarshal(viewResp.ToolResult, &tr); err != nil {
		t.Fatal(err)
	}
	if err := plugin.ValidateView(plugin.KindList, tr.StructuredContent); err != nil {
		t.Fatalf("scaffold view_items invalid: %v", err)
	}
	p := ex.plugins().proc("starter_acme")
	p.mu.Lock()
	firstClient := p.client
	firstAlive := p.aliveLocked()
	p.mu.Unlock()
	if !firstAlive || firstClient == nil {
		t.Fatal("expected plugin process to stay alive after ensureStarted returns")
	}

	// Verify context file was enriched with git remote and session branch.
	ctxRaw, err := os.ReadFile(filepath.Join(pluginContextDir("starter_acme"), "context.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ctxRaw), "https://example.com/org/proj.git") || !strings.Contains(string(ctxRaw), "feat/x") {
		t.Fatalf("context.json missing remote or branch: %s", ctxRaw)
	}

	// Run declared action and verify it reuses the warm process.
	detail, actRes, err := ex.RunPluginAction(context.Background(), action.Request{
		ID: "a1", Kind: action.PluginAction, Target: "starter_acme",
		Plugin: &action.PluginActionRequest{
			PluginID: "starter", Hash: insp.Hash, Tool: "ack_item",
			Args: map[string]any{"id": "item-1"}, Context: pctx,
		},
	})
	if err != nil || !strings.Contains(detail, "acknowledged item-1") || actRes == nil {
		t.Fatalf("RunPluginAction failed: detail=%q res=%+v err=%v", detail, actRes, err)
	}
	p.mu.Lock()
	reused := p.client == firstClient
	p.mu.Unlock()
	if !reused {
		t.Fatal("expected subsequent call to reuse the warm plugin client")
	}

	// Wait for idle shutdown.
	waitFor(t, "plugin idle shutdown", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return !p.aliveLocked()
	})

	// Write secret, verify secret value is scrubbed on error, then remove instance.
	const secretVal = "secret-token-value-123456"
	if _, err := ex.PluginOp(context.Background(), action.PluginOpRequest{
		Op: action.PluginOpSecretPut, InstanceID: "faulty_acme", SecretID: "token", SecretValue: secretVal,
	}); err != nil {
		t.Fatal(err)
	}
	scrubbed := scrubSecrets("leaked "+secretVal+" in stderr", pluginSecretValues("faulty_acme"))
	if strings.Contains(scrubbed, secretVal) {
		t.Fatalf("secret not scrubbed: %q", scrubbed)
	}

	// Create a crashing/hanging plugin to confirm status codes and sibling isolation.
	faultyDir := filepath.Join(t.TempDir(), "faulty")
	if err := os.MkdirAll(filepath.Join(faultyDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	faultyManifest := `{"apiVersion":1,"id":"faulty","name":"Faulty","version":"0.1.0","server":{"command":["bin/server"]},"secrets":[{"id":"token","title":"Token","required":true}],"views":[{"id":"main","title":"Main","kind":"list","tool":"view_main"}]}`
	if err := os.WriteFile(filepath.Join(faultyDir, plugin.ManifestFile), []byte(faultyManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	faultyScript := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"faulty","version":"0.1.0"}}}\n' ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"view_main","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}\n' ;;
    *'"tools/call"'*)
      tok=$(cat "$AACP_PLUGIN_SECRETS_DIR/token")
      echo "oops $tok" >&2
      exec sleep 5 ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(faultyDir, "bin", "server"), []byte(faultyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	fInsp, err := inspectPluginDir(faultyDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approvePluginCopy("faulty", fInsp.SourcePath, fInsp.Hash); err != nil {
		t.Fatal(err)
	}
	_, err = ex.PluginOp(context.Background(), action.PluginOpRequest{
		Op: action.PluginOpView, InstanceID: "faulty_acme", PluginID: "faulty", Hash: fInsp.Hash, Tool: "view_main", Context: pctx,
	})
	var pe *action.PluginError
	if !errors.As(err, &pe) || pe.Code != action.PluginCodeTimeout {
		t.Fatalf("expected timeout error from hung plugin, got %v", err)
	}
	if strings.Contains(pe.Message, secretVal) {
		t.Fatalf("hung plugin error leaked secret: %q", pe.Message)
	}

	// Remove instance clears state, context and secret directories.
	if _, err := ex.PluginOp(context.Background(), action.PluginOpRequest{
		Op: action.PluginOpInstanceRemove, InstanceID: "faulty_acme",
	}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{pluginStateDir("faulty_acme"), pluginContextDir("faulty_acme"), pluginSecretsDir("faulty_acme")} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s removed, got %v", dir, err)
		}
	}
}

func TestClassifyPluginCallErrTruncatesByRunes(t *testing.T) {
	stderr := "a" + strings.Repeat(string(rune(0x0414)), 350)
	pe := classifyPluginCallErr(errors.New("failed"), stderr, nil, action.PluginCodeToolError)
	if !utf8.ValidString(pe.Message) || strings.ContainsRune(pe.Message, utf8.RuneError) {
		t.Fatalf("classifyPluginCallErr produced invalid UTF-8: %q", pe.Message)
	}
	if !strings.Contains(pe.Message, "...") {
		t.Fatalf("expected truncated stderr marker in %q", pe.Message)
	}
	got := truncateRunes("a"+strings.Repeat(string(rune(0x0414)), 200), 160)
	if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) || utf8.RuneCountInString(strings.TrimSuffix(got, "...")) != 160 {
		t.Fatalf("unexpected truncateRunes result: %q", got)
	}
}
