package check

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evanw/esbuild/pkg/api"

	"aacpanel/internal/webbuild"
)

func TestCloseOffersSavingByDefaultAndImmediateInTheSameSheet(t *testing.T) {
	var got struct {
		Prepared []struct {
			Choices []struct {
				Text   string
				Picked bool
			}
			Sent []struct {
				Kind, Target string
				Params       map[string]any
			}
		}
	}
	runFixture(t, "closesheet.html", &got)
	if len(got.Prepared) != 2 {
		t.Fatalf("prepared closes: %+v", got.Prepared)
	}
	for i, c := range got.Prepared {
		if len(c.Choices) != 2 || !c.Choices[0].Picked || c.Choices[1].Picked || !strings.HasPrefix(c.Choices[0].Text, "Save and close") || !strings.HasPrefix(c.Choices[1].Text, "Close immediately") {
			t.Fatalf("choices: %+v", c.Choices)
		}
		if len(c.Sent) != 1 || c.Sent[0].Kind != "session.close" || c.Sent[0].Target != "prepared" || c.Sent[0].Params["prepare"] != (i == 0) || c.Sent[0].Params["conversation"] != "c2" {
			t.Fatalf("close: %+v", c.Sent)
		}
	}
}

func TestWrapUpUsesThePanelCycleFromItsCommandsRow(t *testing.T) {
	var got struct {
		WrapUpConfirm string
		WrapUpSent    []struct {
			Kind, Target string
			Params       map[string]any
		}
		Error string
	}
	runFixture(t, "commandsheet.html", &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if got.WrapUpConfirm != "Wrap up helios?" || len(got.WrapUpSent) != 1 || got.WrapUpSent[0].Kind != "session.finalize" || len(got.WrapUpSent[0].Params) != 0 {
		t.Fatalf("wrap up: %+v", got)
	}
}

func TestWrapUpIsAPanelActionAndNoLongerASlashCommand(t *testing.T) {
	groups := runModuleJS(t, "src/screens/chat/commands.js", "panelCommands", [][]any{{map[string]any{"stream": true}}})
	found := false
	for _, group := range groups[0].([]any) {
		for _, raw := range group.(map[string]any)["rows"].([]any) {
			row := raw.(map[string]any)
			if row["line"] != "Wrap up" {
				continue
			}
			found = true
			if row["kind"] != "finalize" || row["action"] != "session.finalize" {
				t.Fatalf("wrap up sends a slash command: %+v", row)
			}
		}
	}
	if !found {
		t.Fatal("the commands list lost Wrap up")
	}
	for _, value := range runModuleJS(t, "src/actions/registry.js", "parseCommand", [][]any{{"/finalize", true}, {"/finalize", false}}) {
		row, _ := value.(map[string]any)
		if row["ready"] != false || row["refused"] != true {
			t.Fatalf("/finalize can still be sent: %+v", value)
		}
	}
}

func TestFinalizeWhyAndThreadRowsForCodexAndGemini(t *testing.T) {
	exec := map[string]any{"available": true, "kinds": []any{"session.finalize"}}
	noFinalize := map[string]any{"available": true, "kinds": []any{"session.send"}}
	got := runModuleJS(t, "src/screens/sessions/prepare.js", "finalizeWhy", [][]any{
		{map[string]any{"agent": "codex", "transport": "stream", "prepareAvailable": true}, exec},
		{map[string]any{"agent": "agy", "transport": "stream", "prepareAvailable": true}, exec},
		{map[string]any{"agent": "codex", "transport": "tmux"}, exec},
		{map[string]any{"agent": "agy", "transport": "tmux"}, exec},
		{map[string]any{"agent": "codex", "outside": true}, exec},
		{map[string]any{"agent": "claude", "transport": "stream"}, exec},
		{map[string]any{"agent": "codex", "transport": "stream", "prepareAvailable": true}, noFinalize},
	})
	wants := []string{"", "", "tmux", "tmux", "did not start this session", "mapped session with panel tools", ""}
	for i, raw := range got {
		msg, _ := raw.(string)
		if strings.Contains(msg, "mapped Claude session") {
			t.Fatalf("case %d still mentions mapped Claude session: %q", i, msg)
		}
		switch i {
		case 0, 1:
			if msg != "" {
				t.Fatalf("case %d unexpectedly refused: %q", i, msg)
			}
		case 6:
			if msg == "" {
				t.Fatalf("case %d allowed finalize without session.finalize kind", i)
			}
		default:
			if !strings.Contains(msg, wants[i]) {
				t.Fatalf("case %d: got %q, want substring %q", i, msg, wants[i])
			}
		}
	}
	rows := runModuleJS(t, "src/screens/chat/codexthread.js", "threadRows", [][]any{
		{map[string]any{"agent": "codex", "transport": "stream", "prepareAvailable": true, "status": "idle"}, 35, exec},
		{map[string]any{"agent": "codex", "transport": "tmux", "status": "idle"}, 35, exec},
	})
	first := rows[0].([]any)
	wrapOn := first[len(first)-1].(map[string]any)
	if wrapOn["kind"] != "finalize" || wrapOn["name"] != "Wrap up" || wrapOn["off"] != false {
		t.Fatalf("codex daemon Wrap up row: %+v", wrapOn)
	}
	second := rows[1].([]any)
	wrapOff := second[len(second)-1].(map[string]any)
	if wrapOff["kind"] != "finalize" || wrapOff["off"] != true || !strings.Contains(wrapOff["desc"].(string), "tmux") {
		t.Fatalf("codex tmux Wrap up row: %+v", wrapOff)
	}
}

func TestCloseChoiceForCodexDaemonAndNonPreparedSessions(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := filepath.Abs(webPath("src/actions/registry.js"))
	if err != nil {
		t.Fatal(err)
	}
	built := api.Build(api.BuildOptions{
		EntryPoints: []string{entry},
		Bundle:      true,
		Format:      api.FormatESModule,
		Platform:    api.PlatformNeutral,
		Alias:       alias,
		Write:       false,
	})
	if len(built.Errors) > 0 {
		t.Fatalf("esbuild: %v", built.Errors[0].Text)
	}
	dir := t.TempDir()
	mod := filepath.Join(dir, "registry.mjs")
	if err := os.WriteFile(mod, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
import { setLiveSessions, ACTIONS } from "./registry.mjs";
setLiveSessions([
  { session: "cx-stream", sessionId: "c-1", agent: "codex", transport: "stream", prepareAvailable: true },
  { session: "cx-tmux", sessionId: "c-2", agent: "codex", transport: "tmux" },
  { session: "ag-stream", sessionId: "a-1", agent: "agy", transport: "stream", prepareAvailable: true },
  { session: "ag-tmux", sessionId: "a-2", agent: "agy", transport: "tmux" },
  { session: "cx-out", sessionId: "c-3", agent: "codex", transport: "stream", prepareAvailable: true, outside: true },
]);
const close = ACTIONS["session.close"];
const out = ["cx-stream", "cx-tmux", "ag-stream", "ag-tmux", "cx-out"].map((name) => {
  const ch = close.choice(name, {});
  return {
    name,
    hasChoice: Boolean(ch),
    first: ch ? ch.options[0].label : "",
    effect: close.effect({}, name),
    escalate: close.escalate(name, {}),
  };
});
console.log(JSON.stringify(out));
`
	if err := os.WriteFile(filepath.Join(dir, "run.mjs"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "run.mjs")
	cmd.Dir = dir
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, raw)
	}
	var got []struct {
		Name      string  `json:"name"`
		HasChoice bool    `json:"hasChoice"`
		First     string  `json:"first"`
		Effect    string  `json:"effect"`
		Escalate  *string `json:"escalate"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("parse %s: %v", raw, err)
	}
	for _, row := range got {
		switch row.Name {
		case "cx-stream":
			if !row.HasChoice || row.First != "Save and close" || !strings.Contains(row.Effect, "Choose whether the session saves") || row.Escalate != nil {
				t.Fatalf("cx-stream: %+v", row)
			}
		case "ag-stream":
			if !row.HasChoice || row.First != "Save and close" || !strings.Contains(row.Effect, "Choose whether the session saves") {
				t.Fatalf("ag-stream: %+v", row)
			}
		case "cx-tmux", "ag-tmux", "cx-out":
			if row.HasChoice {
				t.Fatalf("%s unexpectedly offered Save and close: %+v", row.Name, row)
			}
		}
	}
}

func TestFinalizedIsTheQuietSessionState(t *testing.T) {
	calls := [][]any{}
	for _, extra := range []map[string]any{
		{}, {"checklist": map[string]any{"items": []any{map[string]any{"text": "Save", "status": "done"}}}},
		{"status": "busy"}, {"ask": map[string]any{"header": "Next task"}}, {"work": map[string]any{"tasks": 1}},
	} {
		row := map[string]any{"status": "idle", "finalizedAt": "2026-01-01T00:00:00Z"}
		for k, v := range extra {
			row[k] = v
		}
		calls = append(calls, []any{row})
	}
	got := runModuleJS(t, "src/screens/sessions/state.js", "stateOf", calls)
	for i, value := range got {
		row := value.(map[string]any)
		if (row["word"] == "finalized") != (i < 2) {
			t.Fatalf("case %d: %+v", i, row)
		}
	}
}
