package hook

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	var hits atomic.Int32
	var lastReq contourrules.SessionLookup
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"files"}}`))
		case "/api/contour-rules/session":
			hits.Add(1)
			_ = json.NewDecoder(r.Body).Decode(&lastReq)
			_ = json.NewEncoder(w).Encode(contourrules.ActiveSet{
				ContourID: 2,
				Contour:   "work",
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
	writeJSON(t, filepath.Join(state, "state.json"), map[string]any{
		"at": now.Unix(),
		"sessions": []any{
			map[string]any{
				"sessionId": conv,
				"configDir": filepath.Join(home, ".claude-work"),
			},
		},
	})

	// 2. Live rule edits and deletions never reach running conversations via UserPromptSubmit.
	hitsBeforePrompt := hits.Load()
	active = []string{"Always run targeted tests.", "Updated second rule."}
	pChanged := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if strings.Contains(pChanged, "Contour rules") || strings.Contains(pChanged, "Updated second rule.") {
		t.Fatalf("prompt-stamp leaked rule edit into live conversation:\n%s", pChanged)
	}
	active = nil
	pCleared := stampPrompt("UserPromptSubmit", []byte(`{"session_id":"`+conv+`","cwd":"/srv/work/app"}`), now).Context
	if strings.Contains(pCleared, "Contour rules") {
		t.Fatalf("prompt-stamp emitted contour rules after clear:\n%s", pCleared)
	}
	if hits.Load() != hitsBeforePrompt {
		t.Fatalf("prompt-stamp queried /api/contour-rules/session %d times", hits.Load()-hitsBeforePrompt)
	}
	if matches, _ := filepath.Glob(filepath.Join(state, "contour-rules-*.state")); len(matches) != 0 {
		t.Fatalf("unexpected contour-rules marker files created: %v", matches)
	}

	// 3. SessionStart on resume or compact rebuilds context with current active rules.
	active = []string{"Updated second rule."}
	compactGot := taskContextOutput(t, `{"cwd":"/srv/work/app","source":"compact","session_id":"`+conv+`"}`)
	if !strings.Contains(compactGot, "1. Updated second rule.") {
		t.Fatalf("Claude SessionStart on compact missed updated rules:\n%s", compactGot)
	}
}

func TestContourRulesDeliveryAgy(t *testing.T) {
	home := t.TempDir()
	state := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv(CodexHomeEnv, "")

	const conv = "ec33ebf9-0cba-4100-8142-c61503f6c587"
	workAgyHome := filepath.Join(home, "contours", "work", "agy", "accounts", "g1")
	artDir := filepath.Join(workAgyHome, "antigravity-cli", "brain", conv)

	var active []string
	var hits atomic.Int32
	var seen []contourrules.SessionLookup
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"files"}}`))
		case "/api/contour-rules/session":
			hits.Add(1)
			var req contourrules.SessionLookup
			_ = json.NewDecoder(r.Body).Decode(&req)
			seen = append(seen, req)
			_ = json.NewEncoder(w).Encode(contourrules.ActiveSet{
				ContourID: 2,
				Contour:   "work",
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

	// PreInvocation (prompt-stamp) never queries or injects rules when active set changes.
	hitsBeforePre := hits.Load()
	active = []string{"Stay inside the worktree.", "Never alter migrations."}
	prePayload := fmt.Sprintf(`{"invocationNum":1,"hookEventName":"PreInvocation","cwd":"/srv/work/repo","conversationId":%q,"rootConversationId":%q,"artifactDirectoryPath":%q,"lastUserInput":"next step"}`,
		conv, conv, artDir)
	preMsg, ok := systemMessage(agyAnswer(t, "prompt-stamp", prePayload, time.Unix(1700000000, 0)))
	if !ok || strings.Contains(preMsg, "Contour rules") || strings.Contains(preMsg, "Never alter migrations.") {
		t.Fatalf("agy PreInvocation injected contour rules into live session: %s", preMsg)
	}
	if hits.Load() != hitsBeforePre {
		t.Fatalf("agy PreInvocation queried /api/contour-rules/session %d times", hits.Load()-hitsBeforePre)
	}
}

func TestContourRulesCodexSkipsHooks(t *testing.T) {
	state := t.TempDir()
	home := filepath.Join(t.TempDir(), ".codex")
	cwd := "/srv/work/codex-proj"
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv(CodexHomeEnv, home)
	t.Setenv(AgyEnv, "")

	var hits atomic.Int32
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"files"}}`))
		case "/api/contour-rules/session":
			hits.Add(1)
			_ = json.NewEncoder(w).Encode(contourrules.ActiveSet{
				ContourID: 2,
				Contour:   "work",
				Rules:     []string{"Keep commits atomic."},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv(hostcfg.PanelEnv, panel.URL)

	const threadID = "019a1f00-0000-7000-8000-00000000abcd"
	if got := taskContextOutput(t, `{"cwd":"`+cwd+`","session_id":"`+threadID+`"}`); got != "" {
		t.Fatalf("Codex SessionStart received contour rules or guide: %q", got)
	}

	now := time.Unix(1700000000, 0)
	writeJSON(t, filepath.Join(state, "state.json"), map[string]any{
		"at":       now.Unix(),
		"host":     map[string]any{"cpuPct": 5, "mem": map[string]any{"pct": 25}},
		"sessions": []any{map[string]any{"agent": "codex", "sessionId": threadID, "codexHome": home}},
	})
	payload, _ := json.Marshal(map[string]any{"session_id": threadID, "cwd": cwd, "turn_id": "t1"})
	got := stampPrompt("UserPromptSubmit", payload, now).Context
	if strings.Contains(got, "Contour rules") || strings.Contains(got, "Keep commits atomic.") {
		t.Fatalf("Codex UserPromptSubmit emitted contour rules:\n%s", got)
	}
	if hits.Load() != 0 {
		t.Fatalf("Codex hooks queried /api/contour-rules/session %d times, want 0", hits.Load())
	}
}
