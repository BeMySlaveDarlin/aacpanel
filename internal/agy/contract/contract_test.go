package contract

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("AGY_CONTRACT_FAKE") == "1" {
		os.Exit(fakeAgyACP())
	}
	os.Exit(m.Run())
}

func fakeAgyACP() int {
	send := func(obj any) {
		b, _ := json.Marshal(obj)
		fmt.Println(string(b))
	}
	ref, err := Reference()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	mode := os.Getenv("AGY_CONTRACT_FAKE_MODE")
	const sid = "11111111-2222-4333-8444-555555555555"

	r := bufio.NewReaderSize(os.Stdin, 1<<16)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &msg) == nil && msg.Method != "" {
				switch msg.Method {
				case "initialize":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": ref.Initialize})
				case "session/new":
					res := map[string]any{
						"sessionId":     sid,
						"models":        ref.SessionNew["models"],
						"modes":         ref.SessionNew["modes"],
						"configOptions": ref.SessionNew["configOptions"],
						"_meta":         map[string]any{"antigravity": map[string]any{"tier": map[string]any{"name": "Private"}}},
					}
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": res})
				case "session/set_config_option":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"configOptions": ref.SessionNew["configOptions"]}})
				case "session/prompt":
					if mode == "ask-perm" {
						send(map[string]any{
							"jsonrpc": "2.0", "id": "perm-1", "method": "session/request_permission",
							"params": map[string]any{
								"sessionId": sid,
								"toolCall":  map[string]any{"toolCallId": "tc-1", "name": "run_command"},
								"options":   []map[string]any{{"optionId": "deny", "kind": "reject_once"}},
							},
						})
					}
					if mode != "no-msg" {
						send(map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{
								"sessionId": sid,
								"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "OK"}},
							},
						})
					}
					if mode != "no-usage" {
						send(map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{
								"sessionId": sid,
								"update":    map[string]any{"sessionUpdate": "usage_update", "used": 100, "size": 1048576},
							},
						})
					}
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				case "session/resume":
					if mode == "bad-resume" {
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32000, "message": "resume unsupported"}})
						continue
					}
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": sid}})
				case "session/close":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				}
			}
		}
		if err != nil {
			return 0
		}
	}
}

func panel(t *testing.T) *Contract {
	t.Helper()
	c, err := Panel()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func reference(t *testing.T) *Snapshot {
	t.Helper()
	s, err := Reference()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mutated(t *testing.T, change func(s *Snapshot)) *Snapshot {
	t.Helper()
	s, err := Load(referenceJSON)
	if err != nil {
		t.Fatal(err)
	}
	change(s)
	return s
}

func find(list []Finding, place string) (Finding, bool) {
	i := slices.IndexFunc(list, func(f Finding) bool { return f.Place == place })
	if i < 0 {
		return Finding{}, false
	}
	return list[i], true
}

func TestTheReferenceHoldsEverythingThePanelUses(t *testing.T) {
	r := Check(reference(t), reference(t), panel(t))
	if len(r.Gone)+len(r.Changed)+len(r.New) > 0 {
		t.Fatalf("the reference against itself is not an empty report:\n%s", r.Text())
	}
	if r.Reference == "" {
		t.Fatal("the reference does not name an agy release")
	}
}

func TestTheReferenceIsCutToWhatTheContractReads(t *testing.T) {
	ref := reference(t)
	again, err := Prune(ref, panel(t), ref.Release())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, referenceJSON) {
		t.Fatalf("the reference cut to what the contract reads differs from reference.json:\ngot:\n%s\nwant:\n%s", again, referenceJSON)
	}
}

func TestPruneStripsSessionIDTierAndNonGeminiModels(t *testing.T) {
	cur := mutated(t, func(s *Snapshot) {
		s.SessionNew["sessionId"] = "secret-session-uuid"
		s.SessionNew["_meta"] = map[string]any{"antigravity": map[string]any{"tier": "Private"}}
		models := s.SessionNew["models"].(map[string]any)
		avail := models["availableModels"].([]any)
		models["availableModels"] = append(avail, map[string]any{"modelId": "claude-opus-5-5-high", "name": "Claude"})
	})
	raw, err := Prune(cur, panel(t), "1.5.25")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, forbidden := range []string{"secret-session-uuid", "Private", "claude-opus-5-5-high"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("pruned snapshot kept %q:\n%s", forbidden, text)
		}
	}
}

func TestAFieldThePanelReadsGoneIsRed(t *testing.T) {
	cur := mutated(t, func(s *Snapshot) {
		delete(s.Initialize["agentCapabilities"].(map[string]any), "sessionCapabilities")
	})
	r := Check(cur, reference(t), panel(t))
	if !r.Red() {
		t.Fatalf("missing sessionCapabilities was not red:\n%s", r.Text())
	}
	if f, ok := find(r.Gone, "initialize result agentCapabilities.sessionCapabilities.resume"); !ok || !f.Red {
		t.Fatalf("missing resume capability not reported red:\n%s", r.Text())
	}
}

func TestAFieldOfAnotherKindIsRed(t *testing.T) {
	cur := mutated(t, func(s *Snapshot) {
		s.Initialize["protocolVersion"] = "1"
	})
	r := Check(cur, reference(t), panel(t))
	f, ok := find(r.Changed, "initialize result protocolVersion")
	if !ok || !f.Red || f.Detail != "string, was number; the panel reads it" {
		t.Fatalf("protocolVersion type change was not red:\n%s", r.Text())
	}
}

func TestARequiredModeOrOptionGoneIsRed(t *testing.T) {
	cur := mutated(t, func(s *Snapshot) {
		modes := s.SessionNew["modes"].(map[string]any)
		modes["availableModes"] = slices.DeleteFunc(modes["availableModes"].([]any), func(v any) bool {
			return v.(map[string]any)["id"] == "accept-edits"
		})
	})
	r := Check(cur, reference(t), panel(t))
	f, ok := find(r.Gone, "session/new result modes.availableModes[].id")
	if !ok || !f.Red || f.Detail != `"accept-edits", which the panel reads` {
		t.Fatalf("removed required mode was not red:\n%s", r.Text())
	}
}

func TestAllGeminiModelsGoneIsRed(t *testing.T) {
	cur := mutated(t, func(s *Snapshot) {
		models := s.SessionNew["models"].(map[string]any)
		models["availableModels"] = []any{map[string]any{"modelId": "claude-opus-5-5-high", "name": "Claude"}}
	})
	r := Check(cur, reference(t), panel(t))
	if !r.Red() {
		t.Fatalf("zero Gemini models was not red:\n%s", r.Text())
	}
	f, ok := find(r.Gone, "session/new result models.availableModels[].modelId")
	if !ok || !f.Red || !strings.Contains(f.Detail, "no Gemini models") {
		t.Fatalf("missing Gemini models finding:\n%s", r.Text())
	}
}

func TestANewOrRetiredGeminiModelIsAWarning(t *testing.T) {
	cur := mutated(t, func(s *Snapshot) {
		models := s.SessionNew["models"].(map[string]any)
		avail := slices.DeleteFunc(models["availableModels"].([]any), func(v any) bool {
			return v.(map[string]any)["modelId"] == "gemini-4-hydrogen-low"
		})
		avail = append(avail, map[string]any{"modelId": "gemini-5-nova-low", "name": "Gemini 5 Nova (Low)"})
		models["availableModels"] = avail
	})
	r := Check(cur, reference(t), panel(t))
	if r.Red() {
		t.Fatalf("adding/retiring a Gemini model should warn, not fail red:\n%s", r.Text())
	}
	if f, ok := find(r.Gone, "session/new result models.availableModels[].modelId"); !ok || f.Detail != `"gemini-4-hydrogen-low"` {
		t.Fatalf("retired model not listed in gone:\n%s", r.Text())
	}
	if f, ok := find(r.New, "session/new result models.availableModels[].modelId"); !ok || f.Detail != `"gemini-5-nova-low"` {
		t.Fatalf("new model not listed in new:\n%s", r.Text())
	}
}

func TestTheContractRefusesMalformedUsesText(t *testing.T) {
	for _, tc := range []struct{ text, says string }{
		{"  read protocolVersion\n", "a place under no message"},
		{"call initialize\n  write protocolVersion\n", `"write" is no place`},
		{"hear session/update\n  send sessionId\n", "only read"},
		{"tell session/cancel\n  read sessionId\n", "only sent"},
		{"call initialize\n  read agentInfo..version\n", "names no field"},
		{"call initialize\n  read models[x]\n", "is no step"},
		{"call initialize\ncall initialize\n", "written twice"},
		{"listen initialize\n", "is no message"},
	} {
		_, err := Parse(tc.text)
		if err == nil || !strings.Contains(err.Error(), tc.says) || !strings.HasPrefix(err.Error(), "uses.txt:") {
			t.Errorf("%q: %v, want %q with line prefix", tc.text, err, tc.says)
		}
	}
}

func fakeAgyBin(t *testing.T, mode string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "agy")
	script := fmt.Sprintf("#!/bin/sh\nAGY_CONTRACT_FAKE=1 AGY_CONTRACT_FAKE_MODE=%q exec %q \"$@\"\n", mode, self)
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestProbeFastAndProbeLiveAgainstFakeACPServer(t *testing.T) {
	bin := fakeAgyBin(t, "")
	snap, err := ProbeFast(context.Background(), bin, filepath.Join(t.TempDir(), "gemini"), t.TempDir())
	if err != nil {
		t.Fatalf("ProbeFast: %v", err)
	}
	r := Check(snap, reference(t), panel(t))
	if r.Red() || len(r.Gone)+len(r.Changed)+len(r.New) != 0 {
		t.Fatalf("ProbeFast against reference was not clean:\n%s", r.Text())
	}

	// ProbeLive passes on healthy server and rejects permission requests safely.
	findings, err := ProbeLive(context.Background(), fakeAgyBin(t, "ask-perm"), filepath.Join(t.TempDir(), "gemini"), t.TempDir(), DefaultLiveModel)
	if err != nil {
		t.Fatalf("ProbeLive: %v", err)
	}
	rep := Report{Agy: "1.5.25", Reference: "1.5.25", Live: findings}
	if rep.Red() {
		t.Fatalf("healthy ProbeLive reported red:\n%s", rep.Text())
	}
	if _, ok := find(findings, "session/request_permission"); !ok {
		t.Fatalf("expected permission finding in %+v", findings)
	}

	// ProbeLive catches missing chunks, missing usage_update, and broken session/resume.
	for _, tc := range []struct{ mode, place string }{
		{"no-msg", "session/update (agent_message_chunk)"},
		{"no-usage", "session/update (usage_update)"},
		{"bad-resume", "session/resume"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			findings, err := ProbeLive(context.Background(), fakeAgyBin(t, tc.mode), filepath.Join(t.TempDir(), "gemini"), t.TempDir(), "")
			if err != nil {
				t.Fatalf("ProbeLive(%s): %v", tc.mode, err)
			}
			f, ok := find(findings, tc.place)
			if !ok || !f.Red {
				t.Fatalf("mode %s did not flag %s red: %+v", tc.mode, tc.place, findings)
			}
		})
	}
}
