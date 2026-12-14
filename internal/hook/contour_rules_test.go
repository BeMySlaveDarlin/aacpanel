package hook

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"aacpanel/internal/contourrules"
	"aacpanel/internal/hostcfg"
)

func TestContourRulesDeliveryClaude(t *testing.T) {
	home := t.TempDir()
	state := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude-work"))
	t.Setenv(CodexHomeEnv, "")
	t.Setenv(AgyEnv, "")

	var active []string
	var fail atomic.Bool
	var lastReq contourrules.SessionLookup
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"files"}}`))
		case "/api/contour-rules/session":
			if fail.Load() {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&lastReq)
			_ = json.NewEncoder(w).Encode(contourrules.ActiveSet{
				ContourID: 2,
				Contour:   "work",
				Hash:      contourrules.Hash(active),
				Rules:     append([]string{}, active...),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv(hostcfg.PanelEnv, panel.URL)

	const conv = "11111111-1111-4111-8111-111111111111"
	active = []string{"Always run targeted tests.", "Never skip review."}

	// 1. SessionStart delivers rules before first word.
	startGot := taskContextOutput(t, `{"cwd":"/srv/work/app","source":"startup","session_id":"`+conv+`"}`)
	if !strings.Contains(startGot, "## Contour rules (work)") ||
		!strings.Contains(startGot, "1. Always run targeted tests.") ||
		!strings.Contains(startGot, "2. Never skip review.") {
		t.Fatalf("Claude SessionStart missed contour rules:\n%s", startGot)
	}
	if lastReq.Agent != "claude" || lastReq.ConfigDir != filepath.Join(home, ".claude-work") {
		t.Fatalf("unexpected lookup request: %+v", lastReq)
	}

	now := time.Unix(1700000000, 0)
	compacts := 0
	writeState := func() {
		writeJSON(t, filepath.Join(state, "state.json"), map[string]any{
			"at": now.Unix(),
			"sessions": []any{
				map[string]any{
					"sessionId": conv,
					"configDir": filepath.Join(home, ".claude-work"),
					"compacts":  compacts,
				},
			},
		})
	}
	writeState()

	// 2. First prompt with unchanged rules does not duplicate.
	p1 := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if strings.Contains(p1, "Contour rules") {
		t.Fatalf("unchanged prompt duplicated contour rules:\n%s", p1)
	}

	// 3. Transient panel failure does not clear existing mark or emit cleared notice.
	fail.Store(true)
	pFail := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if strings.Contains(pFail, "Contour rules") {
		t.Fatalf("panel outage emitted false cleared notice:\n%s", pFail)
	}
	fail.Store(false)

	// 4. Subagent must neither consume nor overwrite main conversation's rule mark.
	active = []string{"Always run targeted tests.", "Updated second rule."}
	pSub := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","agent_id":"sub-1","cwd":"/srv/work/app"}`), now).Context
	if strings.Contains(pSub, "Contour rules") {
		t.Fatalf("subagent received contour rules update:\n%s", pSub)
	}

	// 5. Main conversation receives live change once.
	pUpdate := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if !strings.Contains(pUpdate, "2. Updated second rule.") {
		t.Fatalf("main prompt missed live contour rules update:\n%s", pUpdate)
	}
	pRepeat := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if strings.Contains(pRepeat, "Contour rules") {
		t.Fatalf("unchanged rule repeated on next prompt:\n%s", pRepeat)
	}

	// 6. Compaction increments state compacts -> re-delivers active rules.
	compacts = 1
	writeState()
	pCompact := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if !strings.Contains(pCompact, "2. Updated second rule.") {
		t.Fatalf("compaction did not re-deliver active rules:\n%s", pCompact)
	}

	// 7. Disabling/removing all rules sends cleared notice once.
	active = nil
	pClear1 := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if !strings.Contains(pClear1, contourrules.ClearedNotice) {
		t.Fatalf("clearing rules missed notice:\n%s", pClear1)
	}
	pClear2 := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if strings.Contains(pClear2, "Contour rules") {
		t.Fatalf("cleared notice repeated:\n%s", pClear2)
	}
}

func TestContourRulesDeliveryAgy(t *testing.T) {
	home := t.TempDir()
	state := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv(CodexHomeEnv, "")

	const (
		conv    = "ec33ebf9-0cba-4100-8142-c61503f6c587"
		subConv = "bbbbbbbb-2222-4222-8222-222222222222"
	)
	workAgyHome := filepath.Join(home, "contours", "work", "agy", "accounts", "g1")
	artDir := filepath.Join(workAgyHome, "antigravity-cli", "brain", conv)

	var active []string
	var seen []contourrules.SessionLookup
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"files"}}`))
		case "/api/contour-rules/session":
			var req contourrules.SessionLookup
			_ = json.NewDecoder(r.Body).Decode(&req)
			seen = append(seen, req)
			_ = json.NewEncoder(w).Encode(contourrules.ActiveSet{
				ContourID: 2,
				Contour:   "work",
				Hash:      contourrules.Hash(active),
				Rules:     append([]string{}, active...),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv(hostcfg.PanelEnv, panel.URL)

	active = []string{"Stay inside the worktree."}
	startPayload := fmt.Sprintf(`{"hookEventName":"SessionStart","cwd":"/srv/work/repo","conversationId":%q,"artifactDirectoryPath":%q}`, conv, artDir)
	startReply := agyAnswer(t, "task-context", startPayload, time.Now())
	startMsg, ok := systemMessage(startReply)
	if !ok || !strings.Contains(startMsg, "## Contour rules (work)") || !strings.Contains(startMsg, "1. Stay inside the worktree.") {
		t.Fatalf("agy SessionStart missed contour rules: %v", startReply)
	}
	if len(seen) == 0 || seen[0].Agent != "agy" || seen[0].AgyHome != workAgyHome {
		t.Fatalf("agy start lookup = %+v, want agyHome=%s", seen, workAgyHome)
	}

	now := time.Unix(1700000000, 0)
	prePayload := func(cid, rootCID, input string) string {
		return fmt.Sprintf(`{"invocationNum":1,"hookEventName":"PreInvocation","cwd":"/srv/work/repo","conversationId":%q,"rootConversationId":%q,"artifactDirectoryPath":%q,"lastUserInput":%q}`,
			cid, rootCID, artDir, input)
	}

	// First prompt with unchanged rules does not duplicate.
	msg1, ok := systemMessage(agyAnswer(t, "prompt-stamp", prePayload(conv, conv, "hello"), now))
	if !ok || strings.Contains(msg1, "Contour rules") {
		t.Fatalf("agy first prompt duplicated rules (%v):\n%s", ok, msg1)
	}
	// Second PreInvocation of same input stays completely silent.
	if v := agyAnswer(t, "prompt-stamp", prePayload(conv, conv, "hello"), now); len(v) != 0 {
		t.Fatalf("repeated PreInvocation was not silent: %v", v)
	}

	// Subagent prompt is ignored for main contour rules updates.
	active = []string{"Stay inside the worktree.", "Never alter migrations."}
	subMsg, ok := systemMessage(agyAnswer(t, "prompt-stamp", prePayload(subConv, conv, "subtask"), now))
	if !ok || strings.Contains(subMsg, "Never alter migrations") {
		t.Fatalf("agy subagent received main contour rules update: %s", subMsg)
	}

	// Main conversation receives live change on next new user input.
	msg2, ok := systemMessage(agyAnswer(t, "prompt-stamp", prePayload(conv, conv, "next step"), now))
	if !ok || !strings.Contains(msg2, "2. Never alter migrations.") {
		t.Fatalf("agy PreInvocation missed live change: %s", msg2)
	}

	// Clearing all rules delivers ClearedNotice once.
	active = nil
	msgClear, ok := systemMessage(agyAnswer(t, "prompt-stamp", prePayload(conv, conv, "last step"), now))
	if !ok || !strings.Contains(msgClear, contourrules.ClearedNotice) {
		t.Fatalf("agy missed cleared notice: %s", msgClear)
	}
}

func TestContourRulesDeliveryCodexHookAndBudget(t *testing.T) {
	state := t.TempDir()
	home := filepath.Join(t.TempDir(), ".codex")
	cwd := "/srv/work/codex-proj"
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv(CodexHomeEnv, home)
	t.Setenv(AgyEnv, "")

	const threadID = "019a1f00-0000-7000-8000-00000000abcd"
	var active []string
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"files"}}`))
		case "/api/contour-rules/session":
			_ = json.NewEncoder(w).Encode(contourrules.ActiveSet{
				ContourID: 2,
				Contour:   "work",
				Hash:      contourrules.Hash(active),
				Rules:     append([]string{}, active...),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv(hostcfg.PanelEnv, panel.URL)

	active = []string{"Keep commits atomic.", "Verify before reporting."}

	// 1. task-context must NOT inject contour rules into Codex SessionStart (2500-char limit).
	if got := taskContextOutput(t, `{"cwd":"`+cwd+`","session_id":"`+threadID+`"}`); got != "" {
		t.Fatalf("Codex SessionStart received contour rules or guide: %q", got)
	}

	// 2. When MCP initialize already delivered matching hash, first prompt skips duplication and seeds mark.
	if err := contourrules.RecordCodexMCPDelivery(state, home, cwd, contourrules.Hash(active)); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	writeJSON(t, filepath.Join(state, "state.json"), map[string]any{
		"at":       now.Unix(),
		"host":     map[string]any{"cpuPct": 5, "mem": map[string]any{"pct": 25}},
		"sessions": []any{map[string]any{"agent": "codex", "sessionId": threadID, "codexHome": home}},
	})
	payload, _ := json.Marshal(map[string]any{"session_id": threadID, "cwd": cwd, "turn_id": "t1"})
	first := stampPrompt("UserPromptSubmit", payload, now).Context
	if strings.Contains(first, "Contour rules") {
		t.Fatalf("first Codex prompt duplicated rules already delivered via MCP:\n%s", first)
	}
	if _, err := os.Stat(contourRulesStatePath(state, threadID)); err != nil {
		t.Fatalf("thread state mark was not seeded from MCP delivery: %v", err)
	}

	// 3. Fallback when panelTools=false (no MCP mark and no prior thread mark): prompt #1 delivers directly.
	_ = os.Remove(contourRulesStatePath(state, threadID))
	_ = os.Remove(contourrules.CodexMCPPath(state, home, cwd))
	fallback := stampPrompt("UserPromptSubmit", payload, now).Context
	if !strings.Contains(fallback, "1. Keep commits atomic.") {
		t.Fatalf("Codex fallback when MCP disabled did not deliver rules:\n%s", fallback)
	}

	// 4. Live change exceeding Codex 2500-rune hook limit uses FormatBounded with list hint.
	active = nil
	for i := 0; i < 8; i++ {
		active = append(active, fmt.Sprintf("Rule-%02d: %s", i+1, strings.Repeat("a", 350)))
	}
	big := stampPrompt("UserPromptSubmit", payload, now).Context
	if n := utf8.RuneCountInString(big); n > codexHookBudget {
		t.Fatalf("Codex stamp exceeded 2500-rune cap: %d > %d:\n%s", n, codexHookBudget, big)
	}
	if !strings.Contains(big, `contour_rules(action="list")`) {
		t.Fatalf("bounded Codex rules update omitted list pointer:\n%s", big)
	}
}

func TestContourRulesSweepStamps(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1700000000, 0)
	stale := []string{
		filepath.Join(dir, "contour-rules-old.state"),
		filepath.Join(dir, "contour-rules-mcp-deadbeef.state"),
		filepath.Join(dir, "contour-rules-old.state.tmp"),
	}
	fresh := filepath.Join(dir, "contour-rules-live.state")
	for _, p := range stale {
		writeFile(t, p, "abc")
		old := now.Add(-(stampKeep + 10) * time.Second)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, fresh, "xyz")
	sweepStamps(dir, float64(now.Unix()-stampKeep))
	for _, p := range stale {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("stale mark %s was not swept", p)
		}
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh mark %s was swept unexpectedly: %v", fresh, err)
	}
}
