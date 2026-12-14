package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/contourrules"
	"aacpanel/internal/hook"
	"aacpanel/internal/host"
	"aacpanel/internal/mcp"
	"aacpanel/internal/store"
	"aacpanel/internal/toolset"
)

func TestContourRulesAPIAndToolIsolationPG(t *testing.T) {
	strp := func(v string) *string { return &v }
	intp := func(v int) *int { return &v }
	srv, root := profilesServer(t)
	ctx := t.Context()

	personalDir := filepath.Join(root, "homes", ".claude")
	workDir := filepath.Join(root, "homes", ".claude-work")
	personalProj := filepath.Join(root, "aacpanel")
	workProj := filepath.Join(root, "work-repo")
	worktreeDir := filepath.Join(root, "work-repo-wt")
	for _, dir := range []string{personalDir, workDir, workProj, worktreeDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	personal, err := srv.db.CreateProfile(ctx, store.ProfileEdit{
		Name: strp("personal"), ConfigDir: strp(personalDir), Sort: intp(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	work, err := srv.db.CreateProfile(ctx, store.ProfileEdit{
		Name: strp("work"), ConfigDir: strp(workDir), Sort: intp(1),
	})
	if err != nil {
		t.Fatal(err)
	}
	wg, err := srv.db.CreateGroup(ctx, work.ID, store.GroupEdit{Name: strp("team")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.CreateProject(ctx, wg.ID, store.ProjectEdit{
		Name: strp("work-repo"), Path: strp(workProj),
	}); err != nil {
		t.Fatal(err)
	}

	const (
		claudeWorkConv = "11111111-1111-4111-8111-111111111111"
		codexPersConv  = "22222222-2222-4222-8222-222222222222"
		agyWorkConv    = "33333333-3333-4333-8333-333333333333"
	)
	workCodexHome := filepath.Join(root, "panel", "contours", "work", "codex", "accounts", "w1")
	workAgyHome := filepath.Join(root, "panel", "contours", "work", "agy", "accounts", "g1")
	snap, _ := json.Marshal(map[string]any{
		"at": 1788813000,
		"profiles": []map[string]any{
			{"name": "personal", "configDir": personalDir, "codexHome": filepath.Join(root, "homes", ".codex")},
			{"name": "work", "configDir": workDir, "codexHome": filepath.Join(root, "homes", ".codex-profiles", "work")},
		},
		"sessions": []map[string]any{
			{"session": "work-claude", "sessionId": claudeWorkConv, "cwd": workProj, "configDir": workDir},
			{"session": "pers-codex", "sessionId": codexPersConv, "agent": "codex", "cwd": personalProj, "codexHome": filepath.Join(root, "homes", ".codex")},
			{"session": "work-agy", "sessionId": agyWorkConv, "agent": "agy", "cwd": workProj, "agyHome": workAgyHome},
		},
		"projects": map[string]any{
			"dirs": []map[string]any{
				{"path": worktreeDir, "worktreeOf": workProj},
			},
		},
	})
	srv.host = host.NewReader(snapshotWith(t, string(snap)))
	mux := srv.routes(srv.localGate())

	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	// UI endpoints create, update, reorder, and delete with actor recorded.
	res := call(http.MethodPost, fmt.Sprintf("/api/profiles/%d/rules", personal.ID), `{"text":"Personal rule A"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("create personal rule A: %d %s", res.Code, res.Body.String())
	}
	var createOut struct {
		Rule     contourrules.Rule `json:"rule"`
		Profiles []store.Profile   `json:"profiles"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &createOut); err != nil {
		t.Fatal(err)
	}
	pRule1 := createOut.Rule.ID

	res = call(http.MethodPost, fmt.Sprintf("/api/profiles/%d/rules", personal.ID), `{"text":"Personal rule B","enabled":false}`)
	if res.Code != http.StatusOK {
		t.Fatalf("create personal rule B: %d %s", res.Code, res.Body.String())
	}
	var bOut struct {
		Rule contourrules.Rule `json:"rule"`
	}
	_ = json.Unmarshal(res.Body.Bytes(), &bOut)
	pRule2 := bOut.Rule.ID

	if res := call(http.MethodPut, fmt.Sprintf("/api/profiles/%d/rules/order", personal.ID), fmt.Sprintf(`{"ids":[%d,%d]}`, pRule2, pRule1)); res.Code != http.StatusOK {
		t.Fatalf("reorder personal rules: %d %s", res.Code, res.Body.String())
	}
	if res := call(http.MethodPatch, fmt.Sprintf("/api/contour-rules/%d", pRule1), `{"text":"Personal rule A edited"}`); res.Code != http.StatusOK {
		t.Fatalf("patch personal rule A: %d %s", res.Code, res.Body.String())
	}

	// MCP tool adds, updates, moves, and lists strictly inside caller's contour (work).
	res = call(http.MethodPost, "/api/contour-rules/tool", fmt.Sprintf(`{"conversation":%q,"action":"add","text":"Work rule 1"}`, claudeWorkConv))
	if res.Code != http.StatusOK {
		t.Fatalf("tool add on work: %d %s", res.Code, res.Body.String())
	}
	var toolOut contourrules.ToolResponse
	if err := json.Unmarshal(res.Body.Bytes(), &toolOut); err != nil || toolOut.Contour != "work" || toolOut.Rule == nil || toolOut.Rule.Author != "work-claude" {
		t.Fatalf("unexpected tool add response: %s (%v)", res.Body.String(), err)
	}
	wRule1 := toolOut.Rule.ID

	res = call(http.MethodPost, "/api/contour-rules/tool", fmt.Sprintf(`{"conversation":%q,"action":"add","text":"Work rule 2"}`, agyWorkConv))
	if res.Code != http.StatusOK {
		t.Fatalf("agy tool add: %d %s", res.Code, res.Body.String())
	}
	_ = json.Unmarshal(res.Body.Bytes(), &toolOut)
	if toolOut.Rule == nil || toolOut.Rule.Author != "work-agy" || len(toolOut.Rules) != 2 {
		t.Fatalf("unexpected agy add response: %+v", toolOut)
	}
	wRule2 := toolOut.Rule.ID

	if res := call(http.MethodPost, "/api/contour-rules/tool", fmt.Sprintf(`{"conversation":%q,"action":"move","id":%d,"position":1}`, claudeWorkConv, wRule2)); res.Code != http.StatusOK {
		t.Fatalf("tool move: %d %s", res.Code, res.Body.String())
	}

	// Cross-contour edits via tool are rejected with 403 Forbidden.
	for _, op := range []string{"update", "delete", "move"} {
		body := fmt.Sprintf(`{"conversation":%q,"action":%q,"id":%d`, claudeWorkConv, op, pRule1)
		switch op {
		case "update":
			body += `,"text":"hijack"}`
		case "move":
			body += `,"position":1}`
		default:
			body += `}`
		}
		if res := call(http.MethodPost, "/api/contour-rules/tool", body); res.Code != http.StatusForbidden {
			t.Errorf("cross-contour %s gave %d %s, want 403", op, res.Code, res.Body.String())
		}
	}

	// Peer callers and unknown conversations are rejected.
	if res := call(http.MethodPost, "/api/contour-rules/tool", `{"conversation":"peer:bot","action":"list"}`); res.Code != http.StatusForbidden {
		t.Errorf("peer tool call gave %d, want 403", res.Code)
	}
	if res := call(http.MethodPost, "/api/contour-rules/tool", `{"conversation":"unknown-conv","action":"list"}`); res.Code != http.StatusConflict {
		t.Errorf("unknown conversation tool call gave %d, want 409", res.Code)
	}
	if res := call(http.MethodPost, "/api/contour-rules/session", `{"conversation":"peer:bot"}`); res.Code != http.StatusForbidden {
		t.Errorf("peer session lookup gave %d, want 403", res.Code)
	}

	// Peer listener exposes neither contour-rules route.
	peerDir := makeShortTempDir(t)
	if err := os.Chmod(peerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokPath := filepath.Join(peerDir, "token")
	writePeerTokenFile(t, peerDir, peerTestToken1)
	peerHandler := srv.peerHandler(&peerEntry{Name: "bot", TokenPath: tokPath})
	for _, path := range []string{"/contour-rules/tool", "/contour-rules/session", "/api/contour-rules/tool"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+peerTestToken1)
		w := httptest.NewRecorder()
		peerHandler.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("peer handler %s gave %d, want 404", path, w.Code)
		}
	}

	// Session lookup checks across all 3 vendors + isolation + worktree fallback.
	lookup := func(in contourrules.SessionLookup) contourrules.ActiveSet {
		t.Helper()
		raw, _ := json.Marshal(in)
		res := call(http.MethodPost, "/api/contour-rules/session", string(raw))
		if res.Code != http.StatusOK {
			t.Fatalf("session lookup %+v: %d %s", in, res.Code, res.Body.String())
		}
		var out contourrules.ActiveSet
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Claude personal: disabled rule excluded, edited active rule returned.
	gotPers := lookup(contourrules.SessionLookup{Agent: "claude", ConfigDir: personalDir, CWD: personalProj})
	if gotPers.Contour != "personal" || !slices.Equal(gotPers.Rules, []string{"Personal rule A edited"}) {
		t.Errorf("claude personal rules = %+v", gotPers)
	}
	// Codex personal (by live conversation & by codexHome).
	gotCodexPers := lookup(contourrules.SessionLookup{Conversation: codexPersConv, Agent: "codex"})
	if gotCodexPers.Contour != "personal" || !slices.Equal(gotCodexPers.Rules, []string{"Personal rule A edited"}) {
		t.Errorf("codex personal rules = %+v", gotCodexPers)
	}
	// Agy personal (~/.gemini).
	gotAgyPers := lookup(contourrules.SessionLookup{Agent: "agy", AgyHome: filepath.Join(root, "homes", ".gemini"), CWD: personalProj})
	if gotAgyPers.Contour != "personal" || !slices.Equal(gotAgyPers.Rules, []string{"Personal rule A edited"}) {
		t.Errorf("agy personal rules = %+v", gotAgyPers)
	}

	// Work rules across Claude, Codex (working contour & host-paired), Agy, and worktree CWD fallback.
	wantWork := []string{"Work rule 2", "Work rule 1"}
	for name, in := range map[string]contourrules.SessionLookup{
		"claude work":        {Agent: "claude", ConfigDir: workDir},
		"codex working home": {Agent: "codex", CodexHome: workCodexHome},
		"codex host home":    {Agent: "codex", CodexHome: filepath.Join(root, "homes", ".codex-profiles", "work")},
		"agy working home":   {Agent: "agy", AgyHome: workAgyHome},
		"worktree cwd":       {CWD: worktreeDir},
	} {
		got := lookup(in)
		if got.Contour != "work" || !slices.Equal(got.Rules, wantWork) {
			t.Errorf("%s rules = %+v, want %v", name, got, wantWork)
		}
	}

	// Unmapped explicit non-default homes never fall back to personal rules.
	for name, in := range map[string]contourrules.SessionLookup{
		"unmapped claude working home": {Agent: "claude", ConfigDir: filepath.Join(root, "panel", "contours", "ghost", "claude", "accounts", "a"), CWD: personalProj},
		"unmapped claude configDir":    {Agent: "claude", ConfigDir: filepath.Join(root, "homes", ".claude-ghost"), CWD: personalProj},
		"unmapped codex home":          {Agent: "codex", CodexHome: filepath.Join(root, "panel", "contours", "ghost", "codex", "accounts", "a"), CWD: personalProj},
		"unmapped agy home":            {Agent: "agy", AgyHome: filepath.Join(root, "panel", "contours", "ghost", "agy", "accounts", "a"), CWD: personalProj},
	} {
		got := lookup(in)
		if len(got.Rules) != 0 || got.Contour != "" {
			t.Errorf("%s leaked rules %+v", name, got)
		}
	}

	// Delete a rule via UI and via tool.
	if res := call(http.MethodPost, "/api/contour-rules/tool", fmt.Sprintf(`{"conversation":%q,"action":"delete","id":%d}`, claudeWorkConv, wRule1)); res.Code != http.StatusOK {
		t.Fatalf("tool delete: %d %s", res.Code, res.Body.String())
	}
	if res := call(http.MethodDelete, fmt.Sprintf("/api/contour-rules/%d", pRule1), `{}`); res.Code != http.StatusOK {
		t.Fatalf("ui delete: %d %s", res.Code, res.Body.String())
	}
}

func TestEndToEndContourRulesDeliveryAllVendorsPG(t *testing.T) {
	srv, root := profilesServer(t)
	ctx := t.Context()

	personalDir := filepath.Join(root, "homes", ".claude")
	workDir := filepath.Join(root, "homes", ".claude-work")
	workCodexHome := filepath.Join(root, "panel", "contours", "work", "codex", "accounts", "w1")
	workAgyHome := filepath.Join(root, "panel", "contours", "work", "agy", "accounts", "g1")
	workProj := filepath.Join(root, "work-repo")
	for _, dir := range []string{personalDir, workDir, workCodexHome, workAgyHome, workProj} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	personal, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: newString("personal"), ConfigDir: newString(personalDir)})
	if err != nil {
		t.Fatal(err)
	}
	work, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: newString("work"), ConfigDir: newString(workDir)})
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	enabled := true
	if _, err := srv.db.CreateContourRule(ctx, personal.ID, store.ContourRuleEdit{Text: newString("PERSONAL ONLY RULE"), Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.CreateContourRule(ctx, work.ID, store.ContourRuleEdit{Text: newString("WORK ENABLED RULE"), Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.CreateContourRule(ctx, work.ID, store.ContourRuleEdit{Text: newString("WORK DISABLED RULE"), Enabled: &disabled}); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(srv.routes(srv.localGate()))
	t.Cleanup(ts.Close)

	stateDir := t.TempDir()
	t.Setenv("AACP_PANEL_URL", ts.URL)
	t.Setenv("AACP_STATE_DIR", stateDir)
	t.Setenv("AACP_HOSTCFG", filepath.Join(t.TempDir(), "host.env"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_CLAUDE_HOME", "")
	t.Setenv("AACP_CLAUDE_REGISTRY", "")
	t.Setenv("AACP_CODEX_HOMES", "")
	t.Setenv("AACP_AGY_HOMES", "")

	checkText := func(vendor, got string) {
		t.Helper()
		if !strings.Contains(got, "## Contour rules (work)") || !strings.Contains(got, "1. WORK ENABLED RULE") {
			t.Errorf("%s missed active contour rule:\n%s", vendor, got)
		}
		if strings.Contains(got, "WORK DISABLED RULE") {
			t.Errorf("%s leaked disabled rule:\n%s", vendor, got)
		}
		if strings.Contains(got, "PERSONAL ONLY RULE") {
			t.Errorf("%s leaked rule from another contour:\n%s", vendor, got)
		}
	}

	// 1. Claude (SessionStart task-context)
	t.Setenv("CLAUDE_CONFIG_DIR", workDir)
	t.Setenv(hook.CodexHomeEnv, "")
	t.Setenv(hook.AgyEnv, "")
	var out, errs bytes.Buffer
	if code := hook.RunWithGuide([]string{"task-context"}, strings.NewReader(`{"cwd":"`+workProj+`","session_id":"11111111-1111-4111-8111-111111111111"}`), &out, &errs, toolset.GuideFor); code != 0 {
		t.Fatalf("claude hook failed: %d %s", code, errs.String())
	}
	var claudeReply struct {
		Out struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &claudeReply); err != nil {
		t.Fatalf("decode claude reply: %v (%s)", err, out.String())
	}
	checkText("claude", claudeReply.Out.Context)

	// 2. Gemini / agy (SessionStart task-context under AACP_HOOK_AGY=1)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv(hook.AgyEnv, "1")
	out.Reset()
	errs.Reset()
	const agyID = "22222222-2222-4222-8222-222222222222"
	agyStart := fmt.Sprintf(`{"hookEventName":"SessionStart","cwd":%q,"conversationId":%q,"artifactDirectoryPath":%q}`,
		workProj, agyID, filepath.Join(workAgyHome, "antigravity-cli", "brain", agyID))
	if code := hook.RunWithGuide([]string{"task-context"}, strings.NewReader(agyStart), &out, &errs, toolset.GuideFor); code != 0 {
		t.Fatalf("agy hook failed: %d %s", code, errs.String())
	}
	var agyReply struct {
		InjectSteps []struct {
			SystemMessage struct {
				Text string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out.Bytes(), &agyReply); err != nil || len(agyReply.InjectSteps) == 0 {
		t.Fatalf("decode agy reply: %v (%s)", err, out.String())
	}
	checkText("agy", agyReply.InjectSteps[0].SystemMessage.Text)

	// 3. Codex (MCP initialize handshake)
	t.Setenv(hook.AgyEnv, "")
	codexSrv := toolset.CodexServer(func(json.RawMessage) (mcp.Binding, error) { return mcp.Binding{}, nil })
	codexSrv.ExtraInstructions = toolset.CodexContourRules(ts.URL, stateDir, workCodexHome, workProj)
	var mcpOut strings.Builder
	if err := codexSrv.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`+"\n"), &mcpOut); err != nil {
		t.Fatal(err)
	}
	var codexReply struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(mcpOut.String()), &codexReply); err != nil {
		t.Fatalf("decode codex reply: %v (%s)", err, mcpOut.String())
	}
	checkText("codex", codexReply.Result.Instructions)
}

func newString(s string) *string { return &s }
