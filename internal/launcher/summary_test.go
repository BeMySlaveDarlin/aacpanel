package launcher

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/schema"
)

func TestSummarizeCodexIsolatesHomeWithAuthSymlink(t *testing.T) {
	root := t.TempDir()
	realHome := filepath.Join(root, "real-codex")
	if err := os.MkdirAll(realHome, 0o700); err != nil {
		t.Fatal(err)
	}
	realAuth := filepath.Join(realHome, "auth.json")
	if err := os.WriteFile(realAuth, []byte(`{"token":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realHome, "AGENTS.md"), []byte("huge rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realHome, "config.toml"), []byte("noise = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	logFile := filepath.Join(root, "codex.log")
	marker := filepath.Join(root, "codex.called")
	fakeCodex := filepath.Join(root, "fake-codex")
	script := `#!/bin/sh
set -eu
echo called >> '` + marker + `'
{
  echo "CODEX_HOME=$CODEX_HOME"
  if [ -e "$CODEX_HOME/AGENTS.md" ]; then echo "AGENTS=present"; else echo "AGENTS=absent"; fi
  if [ -e "$CODEX_HOME/config.toml" ]; then echo "CONFIG=present"; else echo "CONFIG=absent"; fi
  echo "AUTH_LINK=$(readlink "$CODEX_HOME/auth.json" || true)"
} > '` + logFile + `'
printf '{"token":"refreshed"}' > "$CODEX_HOME/auth.json"
out=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "-o" ]; then out="$2"; shift 2; continue; fi
  shift
done
printf '{"questions":[],"action":"","what":""}\n' > "$out"
`
	if err := os.WriteFile(fakeCodex, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	rep, err := Summarize(context.Background(), SummarySpec{
		Agent:        schema.AgentCodex,
		Dir:          root,
		CodexBin:     fakeCodex,
		CodexHome:    realHome,
		Prompt:       `{"assistant_message":"Done."}`,
		SystemPrompt: "SYSTEM_PROMPT_TEST",
		Model:        "gpt-6-luna",
		Effort:       "low",
	})
	if err != nil {
		t.Fatalf("Summarize codex failed: %v", err)
	}
	if rep.Text == "" {
		t.Fatal("empty codex summary reply")
	}

	logRaw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logRaw)
	var tempHome string
	for _, line := range strings.Split(strings.TrimSpace(logText), "\n") {
		if v, ok := strings.CutPrefix(line, "CODEX_HOME="); ok {
			tempHome = v
		}
	}
	if tempHome == "" || tempHome == realHome {
		t.Fatalf("CODEX_HOME was not isolated: %q\n%s", tempHome, logText)
	}
	if _, err := os.Stat(tempHome); !os.IsNotExist(err) {
		t.Fatalf("temporary CODEX_HOME %s was not removed", tempHome)
	}
	for _, want := range []string{"AGENTS=absent", "CONFIG=absent", "AUTH_LINK=" + realAuth} {
		if !strings.Contains(logText, want) {
			t.Fatalf("codex isolation log missing %q:\n%s", want, logText)
		}
	}
	authRaw, err := os.ReadFile(realAuth)
	if err != nil {
		t.Fatalf("real auth.json disappeared or unreadable: %v", err)
	}
	if string(authRaw) != `{"token":"refreshed"}` {
		t.Fatalf("in-place refresh did not reach real auth.json: %q", string(authRaw))
	}

	// Missing auth.json fails clearly without invoking the binary.
	emptyHome := filepath.Join(root, "empty-codex")
	if err := os.MkdirAll(emptyHome, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(marker)
	_, err = Summarize(context.Background(), SummarySpec{
		Agent:     schema.AgentCodex,
		Dir:       root,
		CodexBin:  fakeCodex,
		CodexHome: emptyHome,
		Prompt:    "hi",
		Model:     "gpt-6-luna",
	})
	if err == nil || !strings.Contains(err.Error(), "auth.json") {
		t.Fatalf("missing auth.json error = %v, want error naming auth.json", err)
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatal("missing auth.json still invoked codex")
	}
}

func TestSummarizeAgyPromptHelper(t *testing.T) {
	if os.Getenv("AACP_FAKE_AGY_PROMPT_CHECK") != "1" {
		return
	}
	logPath := os.Getenv("AACP_FAKE_AGY_PROMPT_LOG")
	agentText := ""
	for _, arg := range os.Args[1:] {
		if dir, ok := strings.CutPrefix(arg, "--gemini_dir="); ok {
			if raw, err := os.ReadFile(filepath.Join(dir, "config", "agents", "summary.md")); err == nil {
				agentText = string(raw)
			}
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
	enc := json.NewEncoder(os.Stdout)
	promptText := ""
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			} `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"protocolVersion": 1, "agentInfo": map[string]any{"name": "agy", "version": "1.6.0"},
			}})
		case "session/new":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"sessionId": "p1",
				"configOptions": []map[string]any{
					{"id": "mode", "currentValue": "default"},
					{"id": "model", "currentValue": "gemini-4-hydrogen"},
					{"id": "thought_level", "currentValue": "low"},
				},
			}})
		case "session/set_config_option":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"configOptions": []map[string]any{
					{"id": "mode", "currentValue": "plan"},
					{"id": "model", "currentValue": "gemini-4-hydrogen"},
					{"id": "thought_level", "currentValue": "low"},
				},
			}})
		case "session/prompt":
			if len(msg.Params.Prompt) > 0 {
				promptText = msg.Params.Prompt[0].Text
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "p1",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": `{"questions":[],"action":"","what":""}`},
				},
			}})
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		case "session/close":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		}
	}
	raw, _ := json.Marshal(map[string]string{"agent": agentText, "prompt": promptText})
	_ = os.WriteFile(logPath, raw, 0o600)
	os.Exit(0)
}

func TestSummarizeAgySendsSystemPromptOnlyInAgentFile(t *testing.T) {
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "agy-prompt.json")
	agyBin := filepath.Join(root, "fake-agy")
	script := "#!/bin/sh\nAACP_FAKE_AGY_PROMPT_CHECK=1 AACP_FAKE_AGY_PROMPT_LOG='" + logPath + "' exec '" + exe + "' -test.run='^TestSummarizeAgyPromptHelper$' -- \"$@\"\n"
	if err := os.WriteFile(agyBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	const sysPrompt = "UNIQUE_SYSTEM_PROMPT_MARKER"
	const userData = `{"assistant_message":"All checks passed."}`
	if _, err := Summarize(context.Background(), SummarySpec{
		Agent:        schema.AgentAgy,
		Dir:          root,
		AgyBin:       agyBin,
		Prompt:       userData,
		SystemPrompt: sysPrompt,
		Model:        "gemini-4-hydrogen",
		Effort:       "low",
	}); err != nil {
		t.Fatalf("Summarize agy failed: %v", err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Agent  string `json:"agent"`
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Agent, sysPrompt) {
		t.Fatalf("summary.md did not contain system prompt:\n%s", got.Agent)
	}
	if got.Prompt != userData || strings.Contains(got.Prompt, sysPrompt) {
		t.Fatalf("session/prompt must contain only data, got %q", got.Prompt)
	}
}

// The collector skips the one-shot runs of agy by the name of their temporary
// directory. A name out of step brings each run back into the list of sessions
// for the seconds it lives.
func TestTheOneShotAgyDirectoryIsTheCollectors(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "agent", "ctx.py"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `AGY_ONE_SHOT = "` + agySummaryDir + `"`; !strings.Contains(string(body), "\n"+want+"\n") {
		t.Errorf("agent/ctx.py has no line %s", want)
	}
}
