package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/checklist"
	formquestion "aacpanel/internal/question"
)

func TestCheckAgyHelper(t *testing.T) {
	if os.Getenv("AACP_FAKE_AGY_CHECK") != "1" {
		return
	}
	dirLog := os.Getenv("AACP_FAKE_AGY_DIR_LOG")
	optLog := os.Getenv("AACP_FAKE_AGY_OPT_LOG")
	promptLog := os.Getenv("AACP_FAKE_AGY_PROMPT_LOG")
	for _, arg := range os.Args[1:] {
		if d, ok := strings.CutPrefix(arg, "--gemini_dir="); ok && dirLog != "" {
			_ = os.WriteFile(dirLog, []byte(d), 0o600)
		}
	}
	var setOpts []string
	mode := os.Getenv("AACP_FAKE_AGY_MODE")
	reply := os.Getenv("AACP_FAKE_AGY_REPLY")
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
	enc := json.NewEncoder(os.Stdout)
	currentModel := "gemini-4-hydrogen"
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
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
				"sessionId": "chk-1",
				"models":    map[string]any{"currentModelId": "gemini-4-hydrogen-low"},
				"configOptions": []map[string]any{
					{"id": "mode", "currentValue": "default"},
					{"id": "model", "currentValue": "gemini-4-hydrogen"},
					{"id": "thought_level", "currentValue": "low"},
				},
			}})
		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if optLog != "" {
				setOpts = append(setOpts, p.ConfigID+"="+p.Value)
				_ = os.WriteFile(optLog, []byte(strings.Join(setOpts, "\n")), 0o600)
			}
			if p.ConfigID == "model" {
				if mode == "wrong-model" {
					currentModel = "gemini-4-other"
				} else {
					currentModel = p.Value
				}
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"configOptions": []map[string]any{
					{"id": "mode", "currentValue": "plan"},
					{"id": "model", "currentValue": currentModel},
					{"id": "thought_level", "currentValue": "low"},
				},
			}})
		case "session/prompt":
			if promptLog != "" {
				var pp struct {
					Prompt []struct {
						Text string `json:"text"`
					} `json:"prompt"`
				}
				_ = json.Unmarshal(msg.Params, &pp)
				if len(pp.Prompt) > 0 {
					_ = os.WriteFile(promptLog, []byte(pp.Prompt[0].Text), 0o600)
				}
			}
			if mode == "hang" {
				time.Sleep(30 * time.Second)
				return
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "chk-1",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": reply},
				},
			}})
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		case "session/close":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		}
	}
	os.Exit(0)
}

func checkLauncherSetup(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("AACP_SUMMARY_HELPER", "1")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(root, "launcher")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexec '"+exe+"' -test.run='^TestTaskSummaryLauncherHelper$'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(launcherEnv, helper)
	fakeSystemdRun(t)
	return root
}

func TestCodexChecksRunOneShotWithHome(t *testing.T) {
	if !formquestion.CodexQuestionEnabled || formquestion.CodexChecklistEnabled || !formquestion.AgyQuestionEnabled || !formquestion.AgyChecklistEnabled {
		t.Fatalf("unexpected default switches: codexQ=%v codexC=%v agyQ=%v agyC=%v",
			formquestion.CodexQuestionEnabled, formquestion.CodexChecklistEnabled,
			formquestion.AgyQuestionEnabled, formquestion.AgyChecklistEnabled)
	}
	srv, e := onCodex(t, nil)
	realAuth := filepath.Join(srv.Home, "auth.json")
	if err := os.WriteFile(realAuth, []byte(`{"token":"orig"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srv.Home, "AGENTS.md"), []byte("rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srv.Home, "config.toml"), []byte("noise = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := checkLauncherSetup(t)
	marker := filepath.Join(root, "codex.called")
	argsLog := filepath.Join(root, "codex.args")
	envLog := filepath.Join(root, "codex.env")
	modeFile := filepath.Join(root, "codex.mode")
	replyFile := filepath.Join(root, "codex.reply")
	codexScript := filepath.Join(root, "fake-codex")
	body := `#!/bin/sh
echo called >> '` + marker + `'
printf '%s\n' "$@" > '` + argsLog + `'
{
  env
  if [ -e "$CODEX_HOME/AGENTS.md" ]; then echo "TEST_AGENTS=present"; else echo "TEST_AGENTS=absent"; fi
  if [ -e "$CODEX_HOME/config.toml" ]; then echo "TEST_CONFIG=present"; else echo "TEST_CONFIG=absent"; fi
  echo "TEST_AUTH_LINK=$(readlink "$CODEX_HOME/auth.json" || true)"
} > '` + envLog + `'
printf '{"token":"refreshed"}' > "$CODEX_HOME/auth.json"
mode=$(cat '` + modeFile + `' 2>/dev/null)
if [ "$mode" = "hang" ]; then sleep 30; exit 0; fi
out=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "-o" ]; then out="$2"; shift 2; continue; fi
  shift
done
cat '` + replyFile + `' > "$out"
`
	if err := os.WriteFile(codexScript, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(codexEnv, codexScript)
	ctx := t.Context()

	prevQ, prevC := formquestion.CheckCodexQuestion, formquestion.CheckCodexChecklist
	t.Cleanup(func() { formquestion.CheckCodexQuestion, formquestion.CheckCodexChecklist = prevQ, prevC })

	// Disabled switches do not call codex.
	formquestion.CheckCodexQuestion, formquestion.CheckCodexChecklist = false, false
	if _, err := e.Question(ctx, codexName, codexThread, "Deploy?", "", nil); err == nil {
		t.Fatal("disabled codex question check succeeded")
	}
	in := action.ChecklistInput{
		Checklist: action.ChecklistState{Items: []checklist.Item{{Text: "Fix", Status: checklist.Active}}},
		Log:       "CALL Edit: main.go",
	}
	if v, err := e.ChecklistCurrent(ctx, codexName, codexThread, in); err != nil || v.Current || v.Confidence != 1 {
		t.Fatalf("disabled codex checklist = %+v, %v", v, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("disabled codex check invoked the binary")
	}

	formquestion.CheckCodexQuestion, formquestion.CheckCodexChecklist = true, true

	// Prose question verdict holds (including fenced JSON).
	_ = os.WriteFile(replyFile, []byte("```json\n"+`{"questions":[{"question":"Deploy?","header":"Ship","options":[],"multi":false}],"action":"","what":"Deploy?"}`+"\n```\n"), 0o600)
	v, err := e.Question(ctx, codexName, codexThread, "Deploy?", "", nil)
	if err != nil || len(v.Questions) != 1 || v.What != "Deploy?" {
		t.Fatalf("codex question verdict = %+v, %v", v, err)
	}
	envRaw, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	envText := string(envRaw)
	if strings.Contains(envText, "CODEX_HOME="+srv.Home+"\n") ||
		!strings.Contains(envText, "TEST_AGENTS=absent\n") || !strings.Contains(envText, "TEST_CONFIG=absent\n") ||
		!strings.Contains(envText, "TEST_AUTH_LINK="+realAuth+"\n") {
		t.Fatalf("codex check did not isolate CODEX_HOME: %s", envRaw)
	}
	if authRaw, err := os.ReadFile(realAuth); err != nil || string(authRaw) != `{"token":"refreshed"}` {
		t.Fatalf("real auth.json after codex check = %q (%v)", authRaw, err)
	}
	argsRaw, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--ephemeral", "-m\ngpt-6-luna\n", "model_reasoning_effort=low"} {
		if !strings.Contains(string(argsRaw), want) {
			t.Fatalf("codex args missing %q:\n%s", want, argsRaw)
		}
	}

	// Report verdict releases.
	_ = os.WriteFile(replyFile, []byte(`{"questions":[],"action":"","what":""}`), 0o600)
	if v, err := e.Question(ctx, codexName, codexThread, "All tests pass.", "", nil); err != nil || len(v.Questions) != 0 {
		t.Fatalf("codex report verdict = %+v, %v", v, err)
	}

	// Garbage reply returns error.
	_ = os.WriteFile(replyFile, []byte("not json at all"), 0o600)
	if _, err := e.Question(ctx, codexName, codexThread, "Deploy?", "", nil); err == nil {
		t.Fatal("garbage codex question reply succeeded")
	}

	// Checklist current and stale.
	_ = os.WriteFile(replyFile, []byte(`{"current":true,"confidence":0.9}`), 0o600)
	if cv, err := e.ChecklistCurrent(ctx, codexName, codexThread, in); err != nil || !cv.Current || cv.Confidence != 0.9 {
		t.Fatalf("codex current checklist = %+v, %v", cv, err)
	}
	_ = os.WriteFile(replyFile, []byte(`{"current":false,"confidence":0.95}`), 0o600)
	if cv, err := e.ChecklistCurrent(ctx, codexName, codexThread, in); err != nil || cv.Current {
		t.Fatalf("codex stale checklist = %+v, %v", cv, err)
	}

	// Timeout returns error quickly.
	_ = os.WriteFile(modeFile, []byte("hang"), 0o600)
	tCtx, tCancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer tCancel()
	if _, err := e.Question(tCtx, codexName, codexThread, "Deploy?", "", nil); err == nil {
		t.Fatal("hung codex check returned success")
	}
}

func TestAgyChecksRunOneShotAndCleanDir(t *testing.T) {
	rt, err := os.MkdirTemp("/tmp", "ag")
	if err != nil {
		rt, err = os.MkdirTemp("", "g")
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	root := t.TempDir()
	proc := t.TempDir()
	t.Setenv("AACP_PROC", proc)
	t.Setenv("AACP_SUMMARY_HELPER", "1")
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_FILES", t.TempDir())
	t.Setenv(seenDirEnv, t.TempDir())
	addFakeAgyHolder(t, proc, t.TempDir(), root, testAgySID, "gem-chk", 4201)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(root, "launcher")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexec '"+exe+"' -test.run='^TestTaskSummaryLauncherHelper$'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(launcherEnv, helper)
	fakeSystemdRun(t)

	dirLog := filepath.Join(root, "agy.dir")
	optLog := filepath.Join(root, "agy.opts")
	promptLog := filepath.Join(root, "agy.prompt")
	marker := filepath.Join(root, "agy.called")
	agyBin := filepath.Join(root, "fake-agy")
	script := "#!/bin/sh\necho called >> '" + marker + "'\nAACP_FAKE_AGY_CHECK=1 AACP_FAKE_AGY_DIR_LOG='" + dirLog + "' AACP_FAKE_AGY_OPT_LOG='" + optLog + "' AACP_FAKE_AGY_PROMPT_LOG='" + promptLog + "' exec '" + exe + "' -test.run='^TestCheckAgyHelper$' -- \"$@\"\n"
	if err := os.WriteFile(agyBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_AGY", agyBin)
	e := New(nil, "")
	in := action.ChecklistInput{
		Checklist: action.ChecklistState{Items: []checklist.Item{{Text: "Fix", Status: checklist.Active}}},
		Log:       "CALL Edit: main.go",
	}

	prevQ, prevC := formquestion.CheckAgyQuestion, formquestion.CheckAgyChecklist
	t.Cleanup(func() { formquestion.CheckAgyQuestion, formquestion.CheckAgyChecklist = prevQ, prevC })

	// Disabled switches do not call agy.
	formquestion.CheckAgyQuestion, formquestion.CheckAgyChecklist = false, false
	if _, err := e.Question(t.Context(), "gem-chk", testAgySID, "Deploy?", "", nil); err == nil {
		t.Fatal("disabled agy question check succeeded")
	}
	if cv, err := e.ChecklistCurrent(t.Context(), "gem-chk", testAgySID, in); err != nil || cv.Current || cv.Confidence != 1 {
		t.Fatalf("disabled agy checklist = %+v, %v", cv, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("disabled agy check invoked the binary")
	}

	formquestion.CheckAgyQuestion, formquestion.CheckAgyChecklist = true, true

	// Prose question holds and cleans temp --gemini_dir.
	t.Setenv("AACP_FAKE_AGY_REPLY", `{"questions":[{"question":"Deploy?","header":"Ship","options":[],"multi":false}],"action":"","what":"Deploy?"}`)
	v, err := e.Question(t.Context(), "gem-chk", testAgySID, "Deploy?", "", nil)
	if err != nil || len(v.Questions) != 1 || v.What != "Deploy?" {
		t.Fatalf("agy question verdict = %+v, %v", v, err)
	}
	promptRaw, err := os.ReadFile(promptLog)
	if err != nil {
		t.Fatal(err)
	}
	if string(promptRaw) != `{"assistant_message":"Deploy?"}` {
		t.Fatalf("agy session/prompt must carry only data, got %q", string(promptRaw))
	}
	tmpHome, err := os.ReadFile(dirLog)
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(string(tmpHome)); !os.IsNotExist(statErr) {
		t.Fatalf("temporary agy dir %s was not removed", tmpHome)
	}
	optRaw, err := os.ReadFile(optLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"model=gemini-4-hydrogen", "thought_level=low"} {
		if !strings.Contains(string(optRaw), want) {
			t.Fatalf("agy options missing %q:\n%s", want, optRaw)
		}
	}

	// Wrong model reported by agy is rejected.
	t.Setenv("AACP_FAKE_AGY_MODE", "wrong-model")
	if _, err := e.Question(t.Context(), "gem-chk", testAgySID, "Deploy?", "", nil); err == nil {
		t.Fatal("mismatched agy model was accepted")
	}
	t.Setenv("AACP_FAKE_AGY_MODE", "")

	// Garbage reply and checklist verdicts.
	t.Setenv("AACP_FAKE_AGY_REPLY", "garbage")
	if _, err := e.ChecklistCurrent(t.Context(), "gem-chk", testAgySID, in); err == nil {
		t.Fatal("garbage agy checklist reply succeeded")
	}
	t.Setenv("AACP_FAKE_AGY_REPLY", `{"current":true,"confidence":0.85}`)
	if cv, err := e.ChecklistCurrent(t.Context(), "gem-chk", testAgySID, in); err != nil || !cv.Current {
		t.Fatalf("agy current checklist = %+v, %v", cv, err)
	}

	// Timeout returns error.
	t.Setenv("AACP_FAKE_AGY_MODE", "hang")
	tCtx, tCancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer tCancel()
	if _, err := e.Question(tCtx, "gem-chk", testAgySID, "Deploy?", "", nil); err == nil {
		t.Fatal("hung agy check returned success")
	}
}
