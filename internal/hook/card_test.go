package hook

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/hostcfg"
)

func TestATurnWhoseAskBecameACardEndsAndIsToldOnce(t *testing.T) {
	dir, proc, config := inPlace(t)
	state := t.TempDir()
	t.Setenv(hostcfg.StateDirEnv, state)
	t.Setenv(CodexHomeEnv, "")
	t.Setenv(PIDEnv, "42")
	fakeProcess(t, proc, 42, 1, "71", []string{"claude", "--name", "work"})
	writeJSON(t, filepath.Join(config, "sessions", "42.json"), map[string]any{"pid": 42, "procStart": "71", "sessionId": "conversation", "name": "work"})
	path := filepath.Join(dir, "transcript.jsonl")
	writeFile(t, path, `{"type":"assistant","uuid":"last","message":{"content":[{"type":"text","text":"Please run this command"}]}}`+"\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"question":"","action":"","block":false,"card":{"id":"0123456789abcdef0123456789abcdef","title":"Merge\n PR 7"}}`))
	}))
	defer srv.Close()
	t.Setenv("AACP_PANEL_URL", srv.URL)
	payload := mustJSON(t, map[string]any{"session_id": "conversation", "transcript_path": path, "hook_event_name": "Stop"})
	if got := turn("", payload, time.Now()); got.Block != "" {
		t.Fatalf("a turn whose ask is a card was held: %q", got.Block)
	}
	prompt := func(extra map[string]any) string {
		in := map[string]any{"session_id": "conversation", "hook_event_name": "UserPromptSubmit"}
		for k, v := range extra {
			in[k] = v
		}
		return stampPrompt("", mustJSON(t, in), time.Now()).Context
	}
	const said = "“Merge PR 7” (0123456789abcdef0123456789abcdef): do not post it again"
	if got := prompt(map[string]any{"agent_id": "helper"}); strings.Contains(got, said) {
		t.Fatal("a subagent took the word meant for its session")
	}
	if got := prompt(nil); strings.Count(got, said) != 1 {
		t.Fatalf("the session was not told of its card: %s", got)
	}
	if got := prompt(nil); strings.Contains(got, said) {
		t.Fatal("the session was told of its card twice")
	}
	left, _ := os.ReadDir(state)
	for _, e := range left {
		if strings.HasPrefix(e.Name(), cardPrefix) {
			t.Fatalf("the word stayed on disk: %s", e.Name())
		}
	}
}
