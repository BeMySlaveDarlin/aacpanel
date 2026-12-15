package toolset

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"aacpanel/internal/contourrules"
)

func TestCodexMCPInitializeDeliversContourRules(t *testing.T) {
	codexHome := "/home/u/.codex-profiles/work"
	cwd := "/srv/work/repo"

	// > 2500 runes total to prove Codex MCP handshake is not subject to the hook limit.
	longRules := []string{
		strings.Repeat("R", 500),
		strings.Repeat("S", 500),
		strings.Repeat("T", 500),
		strings.Repeat("U", 500),
		strings.Repeat("V", 500),
		strings.Repeat("W", 300),
	}
	var fail atomic.Bool
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"files"}}`))
		case "/api/contour-rules/session":
			if fail.Load() {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			var in contourrules.SessionLookup
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if in.Agent != "codex" || in.CodexHome != codexHome || in.CWD != cwd {
				t.Errorf("unexpected Codex lookup: %+v", in)
			}
			_ = json.NewEncoder(w).Encode(contourrules.ActiveSet{
				ContourID: 2,
				Contour:   "work",
				Rules:     longRules,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv("AACP_PANEL_URL", panel.URL)

	srv := CodexServer(codexCaller)
	srv.ExtraInstructions = CodexContourRules(panel.URL, codexHome, cwd)
	replies := exchange(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	hello, _ := replies[1]["result"].(map[string]any)
	said, _ := hello["instructions"].(string)
	if !strings.Contains(said, "## Contour rules (work)") || !strings.Contains(said, longRules[5]) {
		t.Fatalf("Codex initialize missed full contour rules:\n%s", said)
	}

	// Outage fails open cleanly with standard lead instructions intact.
	fail.Store(true)
	repliesFail := exchange(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	helloFail, _ := repliesFail[1]["result"].(map[string]any)
	saidFail, _ := helloFail["instructions"].(string)
	if !strings.HasPrefix(saidFail, codexLead) || strings.Contains(saidFail, "Contour rules") {
		t.Fatalf("panel failure broke Codex initialize instructions:\n%s", saidFail)
	}
}
