package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
	"aacpanel/internal/schema"
)

// The fake unit executes the launcher's real print path in a fresh process,
// with a script in place of Claude. No test starts a model or a live unit.
func TestTaskSummaryLauncherHelper(t *testing.T) {
	if os.Getenv("AACP_SUMMARY_HELPER") != "1" {
		return
	}
	var spec launcher.SummarySpec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	report, err := launcher.Summarize(context.Background(), spec)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func summaryScene(t *testing.T) (action.Request, string, string) {
	t.Helper()
	root, dir := launchDir(t, "summary-project")
	for _, key := range []string{"HOME", "XDG_RUNTIME_DIR", "XDG_STATE_HOME", procEnv} {
		place := filepath.Join(root, key)
		if err := os.MkdirAll(place, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, place)
	}
	t.Setenv(hostcfg.PathEnv, filepath.Join(root, "no-host.env"))
	t.Setenv("AACP_SUMMARY_HELPER", "1")
	t.Setenv("CLAUDECODE", "must-not-leak")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "wrong-account"))
	t.Setenv("INVOCATION_ID", "must-not-leak")
	log := filepath.Join(root, "claude")
	bin := filepath.Join(root, "claude-wrapper")
	body := `#!/bin/sh
umask 077
printf '%s\n' "$@" > '` + log + `.args'
pwd > '` + log + `.cwd'
env > '` + log + `.env'
cat > '` + log + `.prompt'
printf 'A connected summary.\n'
`
	if err := os.WriteFile(bin, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(root, "launcher")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexec '"+exe+"' -test.run='^TestTaskSummaryLauncherHelper$'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(launcherEnv, helper)
	unitLog := fakeSystemdRun(t)
	request := action.Request{ID: "summary", Kind: action.TaskSummary, Target: "7", Contour: "7", Text: "Registry facts only",
		Project: &action.Project{Path: dir, Session: "summary-project", ClaudeBin: bin, ConfigDir: filepath.Join(root, "account")}}
	return request, log, unitLog
}

func TestTaskSummaryRunsTheContourLauncherWithoutAConversation(t *testing.T) {
	for _, model := range []string{"", "haiku"} {
		t.Run("model-"+model, func(t *testing.T) {
			request, log, unitLog := summaryScene(t)
			t.Setenv("AACP_TASK_SUMMARY_MODEL", model)
			if err := request.Validate(); err != nil {
				t.Fatal(err)
			}
			result, err := New(nil, "").Execute(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			var got launcher.Summary
			if err := json.Unmarshal([]byte(result), &got); err != nil {
				t.Fatal(err)
			}
			if model == "" {
				model = "sonnet"
			}
			if got.Text != "A connected summary." || got.Model != model {
				t.Fatalf("summary: %+v", got)
			}
			read := func(path string) string {
				t.Helper()
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return string(raw)
			}
			args := strings.Split(strings.TrimSuffix(read(log+".args"), "\n"), "\n")
			for _, flag := range []string{"-p", "--no-session-persistence", "--strict-mcp-config", "--disable-slash-commands", "--no-chrome"} {
				if !slices.Contains(args, flag) {
					t.Errorf("missing required flag %s", flag)
				}
			}
			for flag, value := range map[string]string{"--model": model, "--tools": "", "--mcp-config": `{"mcpServers":{}}`, "--max-turns": "1", "--settings": `{"disableAllHooks":true}`} {
				i := slices.Index(args, flag)
				if i < 0 || i+1 >= len(args) || args[i+1] != value {
					t.Errorf("%s did not carry %q", flag, value)
				}
			}
			if strings.TrimSpace(read(log+".cwd")) != request.Project.Path || read(log+".prompt") != request.Text {
				t.Error("the contour directory or the prompt did not reach Claude")
			}
			env := read(log + ".env")
			if strings.Contains(env, "must-not-leak") || strings.Contains(env, "CLAUDE_CONFIG_DIR=") || !strings.Contains(env, "CLAUDE_CODE_MAX_OUTPUT_TOKENS=4096\n") {
				t.Error("the print run did not use the launcher's clean environment and output limit")
			}
			unit := read(unitLog)
			for _, want := range []string{"--property=RuntimeMaxSec=120s", "--property=LogLevelMax=notice", "--property=KillMode=control-group", "--setenv=XDG_RUNTIME_DIR=", "-summary"} {
				if !strings.Contains(unit, want) {
					t.Errorf("unit is missing %s", want)
				}
			}
		})
	}
}

func TestTaskSummaryStopsAHungLauncher(t *testing.T) {
	request, _, _ := summaryScene(t)
	if err := os.WriteFile(os.Getenv(launcherEnv), []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := New(nil, "").Execute(ctx, request); err == nil {
		t.Fatal("the hung launcher returned success")
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("cancelling a hung launcher did not bound its lifetime")
	}
}

func TestTaskSummaryUsesContourConfigurationWithoutAWrapper(t *testing.T) {
	request, log, _ := summaryScene(t)
	t.Setenv("AACP_CLAUDE", request.Project.ClaudeBin)
	request.Project.ClaudeBin = ""
	if err := os.MkdirAll(request.Project.ConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(nil, "").Execute(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log + ".env")
	if err != nil || !strings.Contains(string(raw), "CLAUDE_CONFIG_DIR="+request.Project.ConfigDir+"\n") {
		t.Fatal("the map's contour configuration did not reach the print run")
	}
}

func TestTaskSummaryBoundsThePrintRun(t *testing.T) {
	request, _, _ := summaryScene(t)
	if err := os.WriteFile(request.Project.ClaudeBin, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := launcher.Summarize(ctx, launcher.SummarySpec{Dir: request.Project.Path, ClaudeBin: request.Project.ClaudeBin, Prompt: request.Text, Model: "sonnet"})
	if err == nil || !strings.Contains(err.Error(), "timed out or was cancelled") {
		t.Fatalf("the hung print process escaped its deadline: %v", err)
	}
}

func TestTaskSummaryRejectsEmptyAndOversizedReplies(t *testing.T) {
	for name, script := range map[string]string{"empty": "printf '  '\n", "oversized": "head -c 65537 /dev/zero | tr '\\000' x\n"} {
		t.Run(name, func(t *testing.T) {
			request, _, _ := summaryScene(t)
			if err := os.WriteFile(request.Project.ClaudeBin, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := launcher.Summarize(t.Context(), launcher.SummarySpec{Dir: request.Project.Path, ClaudeBin: request.Project.ClaudeBin, Prompt: request.Text, Model: "sonnet"}); err == nil {
				t.Fatal("an unusable model reply was accepted")
			}
		})
	}
}

func TestTaskSummaryPassesClaudeModelAndEffort(t *testing.T) {
	request, log, _ := summaryScene(t)
	request.Summary = &action.TaskSummaryOptions{Agent: schema.AgentClaude, Model: "opus", Effort: "high"}
	if err := request.Validate(); err != nil {
		t.Fatal(err)
	}
	res, err := New(nil, "").Execute(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var got launcher.Summary
	if err := json.Unmarshal([]byte(res), &got); err != nil || got.Agent != "claude" || got.Model != "opus" || got.Effort != "high" {
		t.Fatalf("claude summary result: %+v %v", got, err)
	}
	rawArgs, err := os.ReadFile(log + ".args")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSuffix(string(rawArgs), "\n"), "\n")
	for flag, want := range map[string]string{"--model": "opus", "--effort": "high"} {
		i := slices.Index(args, flag)
		if i < 0 || i+1 >= len(args) || args[i+1] != want {
			t.Errorf("%s did not carry %q in %v", flag, want, args)
		}
	}
}

func TestTaskSummaryRunsCodexEphemeralWithModelAndEffort(t *testing.T) {
	request, log, _ := summaryScene(t)
	root := filepath.Dir(log)
	codexHome := filepath.Join(root, "codex-home")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	realAuth := filepath.Join(codexHome, "auth.json")
	if err := os.WriteFile(realAuth, []byte(`{"token":"ok"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "AGENTS.md"), []byte("rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.CodexHomesEnv, codexHome)
	codexScript := filepath.Join(root, "fake-codex")
	body := `#!/bin/sh
umask 077
printf '%s\n' "$@" > '` + log + `.codex.args'
{
  env
  if [ -e "$CODEX_HOME/AGENTS.md" ]; then echo "TEST_AGENTS=present"; else echo "TEST_AGENTS=absent"; fi
  if [ -e "$CODEX_HOME/config.toml" ]; then echo "TEST_CONFIG=present"; else echo "TEST_CONFIG=absent"; fi
  echo "TEST_AUTH_LINK=$(readlink "$CODEX_HOME/auth.json" || true)"
} > '` + log + `.codex.env'
cat > '` + log + `.codex.prompt'
out=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "-o" ]; then out="$2"; shift 2; continue; fi
  shift
done
printf '{"items":[{"project":"shop","status":"done","text":"Verified stock.","refs":["t1"]}]}\n' > "$out"
`
	if err := os.WriteFile(codexScript, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(codexEnv, codexScript)
	request.Project.ConfigDir = ""
	request.Project.Contour = "codex-home"
	request.Summary = &action.TaskSummaryOptions{Agent: schema.AgentCodex, Model: "gpt-6-luna", Effort: "medium"}
	if err := request.Validate(); err != nil {
		t.Fatal(err)
	}
	res, err := New(nil, "").Execute(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var got launcher.Summary
	if err := json.Unmarshal([]byte(res), &got); err != nil || got.Agent != "codex" || got.Model != "gpt-6-luna" || got.Effort != "medium" || !strings.Contains(got.Text, "Verified stock.") {
		t.Fatalf("codex summary: %+v %v", got, err)
	}
	rawArgs, err := os.ReadFile(log + ".codex.args")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSuffix(string(rawArgs), "\n"), "\n")
	for _, want := range []string{
		"exec", "--ephemeral", "--ignore-user-config", "--ignore-rules",
		"--skip-git-repo-check", "read-only", "gpt-6-luna",
		"model_reasoning_effort=medium", `web_search="disabled"`, `mcp_servers={}`, `approval_policy="never"`,
	} {
		if !slices.Contains(args, want) {
			t.Errorf("codex args missing %q: %v", want, args)
		}
	}
	hasPair := func(flag, val string) bool {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == flag && args[i+1] == val {
				return true
			}
		}
		return false
	}
	for _, feat := range []string{
		"shell_tool", "unified_exec", "unified_exec_tty", "shell_snapshot",
		"apps", "browser_use", "browser_use_external", "browser_use_full_cdp_access",
		"browser_annotation_api", "in_app_browser", "computer_use",
		"code_mode_host", "hooks", "plugins", "remote_plugin",
		"image_generation", "view_image", "sleep_tool", "goals",
	} {
		if !hasPair("--disable", feat) {
			t.Errorf("codex args missing --disable %s: %v", feat, args)
		}
	}
	for _, cfg := range []string{`web_search="disabled"`, `mcp_servers={}`, `approval_policy="never"`} {
		if !hasPair("-c", cfg) {
			t.Errorf("codex args missing -c %s: %v", cfg, args)
		}
	}
	rawEnv, err := os.ReadFile(log + ".codex.env")
	if err != nil {
		t.Fatal(err)
	}
	envText := string(rawEnv)
	if strings.Contains(envText, "CODEX_HOME="+codexHome+"\n") || strings.Contains(envText, "CLAUDECODE=") ||
		!strings.Contains(envText, "TEST_AGENTS=absent\n") || !strings.Contains(envText, "TEST_CONFIG=absent\n") ||
		!strings.Contains(envText, "TEST_AUTH_LINK="+realAuth+"\n") {
		t.Errorf("codex env did not isolate CODEX_HOME: %s", rawEnv)
	}
	if _, err := os.Stat(realAuth); err != nil {
		t.Errorf("real auth.json missing after codex summary: %v", err)
	}
}

// TestTaskSummaryFakeAgyACPHelper plays a minimal ACP server for Gemini summary tests.
func TestTaskSummaryFakeAgyACPHelper(t *testing.T) {
	if os.Getenv("AACP_FAKE_AGY_SUMMARY") != "1" {
		return
	}
	recordPath := os.Getenv("AACP_FAKE_AGY_LOG")
	var record []string
	geminiDir := ""
	for _, arg := range os.Args[1:] {
		record = append(record, "ARG:"+arg)
		if dir, ok := strings.CutPrefix(arg, "--gemini_dir="); ok {
			geminiDir = dir
		}
	}
	if geminiDir != "" {
		for label, rel := range map[string]string{
			"AGENT_MD":      filepath.Join("config", "agents", "summary.md"),
			"SETTINGS_JSON": filepath.Join("antigravity-cli", "settings.json"),
			"HOOKS_JSON":    filepath.Join("config", "hooks.json"),
		} {
			if raw, err := os.ReadFile(filepath.Join(geminiDir, rel)); err == nil {
				record = append(record, label+":"+strings.ReplaceAll(string(raw), "\n", " "))
			}
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		record = append(record, msg.Method+":"+string(msg.Params))
		switch msg.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"protocolVersion": 1, "agentInfo": map[string]any{"name": "agy", "version": "1.6.0"},
			}})
		case "session/new":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"sessionId": "sum-1",
				"models":    map[string]any{"currentModelId": "gemini-4-neon-high"},
				"configOptions": []map[string]any{
					{"id": "mode", "currentValue": "default", "options": []map[string]any{{"value": "plan", "name": "Plan"}}},
					{"id": "model", "currentValue": "gemini-4-neon", "options": []map[string]any{{"value": "gemini-4-neon", "name": "Gemini 4 Neon"}}},
					{"id": "thought_level", "currentValue": "high", "options": []map[string]any{{"value": "medium", "name": "Medium"}}},
				},
			}})
		case "session/set_config_option":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"configOptions": []map[string]any{
					{"id": "mode", "currentValue": "plan"},
					{"id": "model", "currentValue": "gemini-4-neon"},
					{"id": "thought_level", "currentValue": "medium"},
				},
			}})
		case "session/prompt":
			// Emit a permission request first to prove the summary client rejects tools.
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 99, "method": "session/request_permission", "params": map[string]any{
				"sessionId": "sum-1",
				"toolCall":  map[string]any{"toolCallId": "tc1", "name": "bash"},
				"options":   []map[string]any{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "deny", "kind": "reject_once"}},
			}})
			if sc.Scan() {
				record = append(record, "PERM_REPLY:"+sc.Text())
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "sum-1",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": `{"items":[{"project":"shop","status":"done","text":"Gemini summary ready.","refs":["t1"]}]}`},
				},
			}})
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		case "session/close":
			_ = os.WriteFile(recordPath, []byte(strings.Join(record, "\n")), 0o600)
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		}
	}
	_ = os.WriteFile(recordPath, []byte(strings.Join(record, "\n")), 0o600)
	os.Exit(0)
}

func TestTaskSummaryRunsAgyACPWithModelEffortAndRejectsTools(t *testing.T) {
	request, log, _ := summaryScene(t)
	root := filepath.Dir(log)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agyLog := filepath.Join(root, "agy.log")
	agyBin := filepath.Join(root, "fake-agy")
	script := "#!/bin/sh\nAACP_FAKE_AGY_SUMMARY=1 AACP_FAKE_AGY_LOG='" + agyLog + "' exec '" + exe + "' -test.run='^TestTaskSummaryFakeAgyACPHelper$' -- \"$@\"\n"
	if err := os.WriteFile(agyBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_AGY", agyBin)
	request.Summary = &action.TaskSummaryOptions{Agent: schema.AgentAgy, Model: "gemini-4-neon", Effort: "medium"}
	if err := request.Validate(); err != nil {
		t.Fatal(err)
	}
	res, err := New(nil, "").Execute(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var got launcher.Summary
	if err := json.Unmarshal([]byte(res), &got); err != nil || got.Agent != "agy" || got.Model != "gemini-4-neon" || got.Effort != "medium" || !strings.Contains(got.Text, "Gemini summary ready.") {
		t.Fatalf("agy summary: %+v %v", got, err)
	}
	raw, err := os.ReadFile(agyLog)
	if err != nil {
		t.Fatal(err)
	}
	trace := string(raw)
	for _, want := range []string{
		"ARG:acp", "ARG:--agent", "ARG:summary", "ARG:--include-default-customizations=false",
		`AGENT_MD:`, `tools: []`, `excludeDefaultComponents: true`, `inheritCustomizations: false`, `inheritMcp: false`,
		`SETTINGS_JSON:`, `"read_file(*)"`, `"read_file(/)"`, `"write_file(*)"`, `"command(*)"`, `"mcp(*)"`, `"read_url(*)"`, `"execute_url(*)"`,
		`HOOKS_JSON:`, `"PreToolUse"`, `"matcher": "*"`, `\"decision\":\"deny\"`,
		`"disableBuiltInTools":true`,
		`"configId":"mode"`, `"value":"plan"`, `"configId":"model"`, `"value":"gemini-4-neon"`, `"configId":"thought_level"`, `"value":"medium"`,
		`PERM_REPLY:`, `"optionId":"deny"`, "session/close:",
	} {
		if !strings.Contains(trace, want) {
			t.Errorf("agy ACP trace missing %q:\n%s", want, trace)
		}
	}
	// Verify the temporary --gemini_dir was cleaned up after completion.
	for _, line := range strings.Split(trace, "\n") {
		if dir, ok := strings.CutPrefix(line, "ARG:--gemini_dir="); ok {
			if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
				t.Errorf("temporary agy dir %s was not cleaned up", dir)
			}
		}
	}
}

func TestTaskSummaryRefusesUnservedAgent(t *testing.T) {
	request, _, _ := summaryScene(t)
	t.Setenv(registry.AgentsEnv, "claude")
	request.Summary = &action.TaskSummaryOptions{Agent: schema.AgentAgy, Model: "gemini-4-neon"}
	if _, err := New(nil, "").Execute(t.Context(), request); err == nil || !strings.Contains(err.Error(), "agy") {
		t.Fatalf("unserved agent was allowed: %v", err)
	}
}
