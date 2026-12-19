package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/plugin"
	"aacpanel/plugins/sdk"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

type recordedCall struct {
	Method string
	Path   string
	Body   string
}

type fakeGitHub struct {
	server *httptest.Server
	mu     sync.Mutex
	calls  []recordedCall
	authOK bool
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	fg := &fakeGitHub{authOK: true}
	workflowYAML := `name: CI
jobs:
  checkout:
    name: checkout
  unit:
    name: unit
    needs: checkout
  test-auth:
    name: test-auth
    needs: checkout
  deploy:
    name: deploy
    needs: [unit, test-auth]
`
	wfEncoded := base64.StdEncoding.EncodeToString([]byte(workflowYAML))

	fg.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			fg.mu.Lock()
			fg.authOK = false
			fg.mu.Unlock()
			http.Error(w, `{"message":"bad credentials"}`, http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			if r.URL.Path != "/graphql" {
				fg.mu.Lock()
				fg.calls = append(fg.calls, recordedCall{
					Method: r.Method,
					Path:   r.URL.Path,
					Body:   string(body),
				})
				fg.mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"login": "dev"})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/pulls":
			state := r.URL.Query().Get("state")
			if state == "closed" {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"number":     410,
						"title":      "LMS-1200: add audit index",
						"state":      "closed",
						"html_url":   "https://github.com/acme/backend/pull/410",
						"updated_at": "2026-12-19T08:00:00Z",
						"merged_at":  "2026-12-19T08:00:00Z",
						"user":       map[string]any{"login": "dev"},
						"head":       map[string]any{"ref": "feat/LMS-1200-audit", "sha": "1111111aaaa"},
						"base":       map[string]any{"ref": "main", "sha": "0000000bbbb"},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"number":              418,
					"title":               "LMS-1234: OAuth PKCE refresh family",
					"body":                "Validates PKCE verifier against monotonic clock.",
					"state":               "open",
					"html_url":            "https://github.com/acme/backend/pull/418",
					"updated_at":          "2026-12-19T10:15:00Z",
					"additions":           120,
					"deletions":           34,
					"changed_files":       5,
					"user":                map[string]any{"login": "dev"},
					"head":                map[string]any{"ref": "feat/LMS-1234-pkce", "sha": "8f3c21a9999"},
					"base":                map[string]any{"ref": "main", "sha": "c02d78b1111"},
					"requested_reviewers": []map[string]any{{"login": "reviewer"}},
				},
				{
					"number":              423,
					"title":               "SER-979: webhook retry backoff",
					"body":                "Adds tenant-scoped backoff.",
					"state":               "open",
					"html_url":            "https://github.com/acme/backend/pull/423",
					"updated_at":          "2026-12-19T10:20:00Z",
					"user":                map[string]any{"login": "teammate"},
					"head":                map[string]any{"ref": "feat/webhook-backoff", "sha": "3a91e042222"},
					"base":                map[string]any{"ref": "main", "sha": "c02d78b1111"},
					"requested_reviewers": []map[string]any{{"login": "dev"}},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/pulls/418":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":              418,
				"title":               "LMS-1234: OAuth PKCE refresh family",
				"body":                "Validates PKCE verifier against monotonic clock.",
				"state":               "open",
				"html_url":            "https://github.com/acme/backend/pull/418",
				"updated_at":          "2026-12-19T10:15:00Z",
				"additions":           120,
				"deletions":           34,
				"changed_files":       5,
				"user":                map[string]any{"login": "dev"},
				"head":                map[string]any{"ref": "feat/LMS-1234-pkce", "sha": "8f3c21a9999"},
				"base":                map[string]any{"ref": "main", "sha": "c02d78b1111"},
				"requested_reviewers": []map[string]any{{"login": "reviewer"}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/issues/418/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":         900,
					"body":       "Ready for second look after CI rerun.",
					"user":       map[string]any{"login": "dev"},
					"created_at": "2026-12-19T10:05:00Z",
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/pulls/418/comments":
			root1 := int64(501)
			line118 := 118
			line42 := 42
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":         501,
					"body":       "Use monotonic delta in test too.",
					"user":       map[string]any{"login": "reviewer"},
					"created_at": "2026-12-19T09:50:00Z",
					"path":       "internal/auth/pkce.go",
					"line":       line118,
					"diff_hunk":  "@@ -116,3 +116,4 @@ func Exchange()\n delta := clock.Since(t)\n-if skew < 1 { return nil }\n+if reused && delta > grace { return err }",
				},
				{
					"id":             502,
					"in_reply_to_id": root1,
					"body":           "Pinned test clock to monotonic delta.",
					"user":           map[string]any{"login": "dev"},
					"created_at":     "2026-12-19T10:00:00Z",
					"path":           "internal/auth/pkce.go",
					"line":           line118,
				},
				{
					"id":         503,
					"body":       "Use constant-time digest compare.",
					"user":       map[string]any{"login": "reviewer"},
					"created_at": "2026-12-19T09:10:00Z",
					"path":       "internal/auth/refresh.go",
					"line":       line42,
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/pulls/418/reviews":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 1, "user": map[string]any{"login": "reviewer"}, "state": "CHANGES_REQUESTED"},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"reviewThreads": map[string]any{
								"nodes": []map[string]any{
									{"isResolved": false, "comments": map[string]any{"nodes": []map[string]any{{"databaseId": 501}}}},
									{"isResolved": true, "comments": map[string]any{"nodes": []map[string]any{{"databaseId": 503}}}},
								},
							},
						},
					},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/actions/runs":
			branch := r.URL.Query().Get("branch")
			runs := []map[string]any{
				{
					"id":             9821,
					"name":           "CI",
					"display_title":  "LMS-1234: OAuth PKCE refresh family",
					"head_branch":    "feat/LMS-1234-pkce",
					"head_sha":       "8f3c21a9999",
					"path":           ".github/workflows/ci.yml",
					"status":         "completed",
					"conclusion":     "failure",
					"run_attempt":    1,
					"html_url":       "https://github.com/acme/backend/actions/runs/9821",
					"updated_at":     "2026-12-19T10:12:00Z",
					"run_started_at": "2026-12-19T10:08:00Z",
					"actor":          map[string]any{"login": "dev"},
					"pull_requests":  []map[string]any{{"number": 418}},
				},
				{
					"id":            9820,
					"name":          "CI",
					"display_title": "Main build",
					"head_branch":   "main",
					"head_sha":      "c02d78b1111",
					"path":          ".github/workflows/ci.yml",
					"status":        "completed",
					"conclusion":    "success",
					"run_attempt":   1,
					"html_url":      "https://github.com/acme/backend/actions/runs/9820",
					"updated_at":    "2026-12-19T09:00:00Z",
					"actor":         map[string]any{"login": "other"},
				},
			}
			if branch != "" {
				var filtered []map[string]any
				for _, run := range runs {
					if run["head_branch"] == branch {
						filtered = append(filtered, run)
					}
				}
				runs = filtered
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/actions/runs/9821":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":             9821,
				"name":           "CI",
				"display_title":  "LMS-1234: OAuth PKCE refresh family",
				"head_branch":    "feat/LMS-1234-pkce",
				"head_sha":       "8f3c21a9999",
				"path":           ".github/workflows/ci.yml",
				"status":         "completed",
				"conclusion":     "failure",
				"run_attempt":    1,
				"html_url":       "https://github.com/acme/backend/actions/runs/9821",
				"run_started_at": "2026-12-19T10:08:00Z",
				"actor":          map[string]any{"login": "dev"},
				"pull_requests":  []map[string]any{{"number": 418}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/actions/runs/9821/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []map[string]any{
					{
						"id":           101,
						"name":         "checkout",
						"status":       "completed",
						"conclusion":   "success",
						"html_url":     "https://github.com/acme/backend/actions/runs/9821/job/101",
						"started_at":   "2026-12-19T10:08:00Z",
						"completed_at": "2026-12-19T10:08:12Z",
						"steps": []map[string]any{
							{"name": "Checkout", "status": "completed", "conclusion": "success", "started_at": "2026-12-19T10:08:00Z", "completed_at": "2026-12-19T10:08:12Z"},
						},
					},
					{
						"id":           102,
						"name":         "unit",
						"status":       "completed",
						"conclusion":   "success",
						"html_url":     "https://github.com/acme/backend/actions/runs/9821/job/102",
						"started_at":   "2026-12-19T10:08:12Z",
						"completed_at": "2026-12-19T10:09:16Z",
						"steps": []map[string]any{
							{"name": "go test", "status": "completed", "conclusion": "success", "started_at": "2026-12-19T10:08:12Z", "completed_at": "2026-12-19T10:09:16Z"},
						},
					},
					{
						"id":           103,
						"name":         "test-auth",
						"status":       "completed",
						"conclusion":   "failure",
						"html_url":     "https://github.com/acme/backend/actions/runs/9821/job/103",
						"started_at":   "2026-12-19T10:08:12Z",
						"completed_at": "2026-12-19T10:10:26Z",
						"steps": []map[string]any{
							{"name": "go test auth", "status": "completed", "conclusion": "failure", "started_at": "2026-12-19T10:08:12Z", "completed_at": "2026-12-19T10:10:26Z"},
						},
					},
					{
						"id":           104,
						"name":         "deploy",
						"status":       "completed",
						"conclusion":   "skipped",
						"html_url":     "https://github.com/acme/backend/actions/runs/9821/job/104",
						"started_at":   "2026-12-19T10:10:26Z",
						"completed_at": "2026-12-19T10:10:26Z",
						"steps":        []map[string]any{},
					},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/contents/.github/workflows/ci.yml":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"encoding": "base64",
				"content":  wfEncoded,
			})

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reviews"),
			r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues/418/comments"),
			r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments/501/replies"),
			r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rerun"),
			r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rerun-failed-jobs"):
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})

		case r.Method == http.MethodPut && r.URL.Path == "/repos/acme/backend/pulls/418/merge":
			_ = json.NewEncoder(w).Encode(map[string]any{"merged": true})

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fg.server.Close)
	return fg
}

func buildReproducible(t *testing.T, out string) string {
	t.Helper()
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", out, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if combined, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build plugin server: %v: %s", err, string(combined))
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func copyPluginDir(t *testing.T, binPath string) string {
	t.Helper()
	dst := t.TempDir()
	for _, rel := range []string{"aacpanel-plugin.json", "icon.svg", "icons/pr.svg", "icons/ci.svg"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binData, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	binDst := filepath.Join(dst, "bin", "server")
	if err := os.MkdirAll(filepath.Dir(binDst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binDst, binData, 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestGitHubPluginReproducibleBuild(t *testing.T) {
	tmp := t.TempDir()
	bin1 := filepath.Join(tmp, "server1")
	bin2 := filepath.Join(tmp, "server2")
	sum1 := buildReproducible(t, bin1)
	sum2 := buildReproducible(t, bin2)
	if sum1 != sum2 {
		t.Fatalf("reproducible build mismatch: %s != %s", sum1, sum2)
	}
	dir1 := copyPluginDir(t, bin1)
	dir2 := copyPluginDir(t, bin2)
	hash1, err := plugin.HashDir(dir1)
	if err != nil {
		t.Fatal(err)
	}
	hash2, err := plugin.HashDir(dir2)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 != hash2 {
		t.Fatalf("directory hash mismatch: %s != %s", hash1, hash2)
	}
}

func TestGitHubPluginEndToEnd(t *testing.T) {
	fg := newFakeGitHub(t)
	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)

	manifest, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	stateDir := t.TempDir()
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctxFile := filepath.Join(t.TempDir(), "context.json")
	ctxPayload := struct {
		action.PluginContext
		Settings map[string]any `json:"settings"`
	}{
		PluginContext: action.PluginContext{
			ContourID:   1,
			ContourName: "acme",
			Projects: []action.PluginProjectInfo{
				{
					ID:      10,
					Name:    "backend",
					Path:    "/srv/proj/backend",
					Remotes: map[string]string{"origin": "git@github.com:acme/backend.git"},
				},
			},
			Sessions: []action.PluginSessionInfo{
				{Name: "backend", CWD: "/srv/proj/backend", Branch: "feat/LMS-1234-pkce", Agent: "claude"},
			},
		},
		Settings: map[string]any{"repos": []string{}},
	}
	rawCtx, err := json.Marshal(ctxPayload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctxFile, rawCtx, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	c, err := plugin.Start(ctx, plugin.ClientOptions{
		Dir:            pluginDir,
		Command:        manifest.Server.Command,
		RequestTimeout: 5 * time.Second,
		ExtraEnv: []string{
			"AACP_PLUGIN_ID=github",
			"AACP_PLUGIN_INSTANCE=github_acme",
			"AACP_PLUGIN_CONTOUR=acme",
			"AACP_PLUGIN_STATE_DIR=" + stateDir,
			"AACP_PLUGIN_SECRETS_DIR=" + secretsDir,
			"AACP_PLUGIN_CONTEXT_FILE=" + ctxFile,
			envAPIBase + "=" + fg.server.URL,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer c.Close()

	if _, err := c.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	xOptTools := manifestOptionsTools(t, manifest)
	if !xOptTools["list_repos"] {
		t.Fatalf("manifest settings.properties.repos must declare x-options.tool=list_repos")
	}
	if manifest.HasAction("list_repos") {
		t.Fatal("list_repos must not be declared in actions")
	}
	nonOptionsTools := make([]plugin.MCPTool, 0, len(tools))
	foundListRepos := false
	for _, tool := range tools {
		if xOptTools[tool.Name] {
			if tool.Name == "list_repos" {
				foundListRepos = true
			}
			if tool.Annotations == nil || tool.Annotations.ReadOnlyHint == nil || !*tool.Annotations.ReadOnlyHint {
				t.Fatalf("x-options tool %q must set readOnlyHint=true", tool.Name)
			}
			if req := plugin.ToolRequiredArgs(tool); len(req) != 0 {
				t.Fatalf("x-options tool %q must take no required args, got %v", tool.Name, req)
			}
			continue
		}
		nonOptionsTools = append(nonOptionsTools, tool)
	}
	if !foundListRepos {
		t.Fatal("server tools/list did not advertise list_repos")
	}
	if err := plugin.ReconcileTools(manifest, tools); err != nil {
		// internal/plugin/reconcile.go does not yet recognize x-options tools;
		// ensure the only reported mismatch is a declared x-options tool.
		re, ok := err.(*plugin.ReconcileError)
		if !ok {
			t.Fatalf("ReconcileTools: %v", err)
		}
		for _, prob := range re.Problems {
			allowed := false
			for name := range xOptTools {
				if prob == fmt.Sprintf("server tool %q is not declared in manifest", name) {
					allowed = true
					break
				}
			}
			if !allowed {
				t.Fatalf("unexpected ReconcileTools problem: %s", prob)
			}
		}
		if err := plugin.ReconcileTools(manifest, nonOptionsTools); err != nil {
			t.Fatalf("ReconcileTools (without x-options tools): %v", err)
		}
	}

	// view_chip
	chipRes, err := c.CallTool(ctx, "view_chip", nil)
	if err != nil || chipRes.IsError {
		t.Fatalf("view_chip: res=%+v err=%v", chipRes, err)
	}
	if err := plugin.ValidateView(plugin.KindChip, chipRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView chip: %v", err)
	}
	var chip struct {
		Tone     string `json:"tone"`
		Segments []struct {
			Icon  string `json:"icon"`
			Value string `json:"value"`
			Tone  string `json:"tone"`
			View  string `json:"view"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(chipRes.StructuredContent, &chip); err != nil {
		t.Fatal(err)
	}
	if len(chip.Segments) != 2 || chip.Segments[0].Value != "2" || chip.Segments[1].Value != "1" || chip.Segments[1].Tone != "bad" {
		t.Fatalf("unexpected chip: %+v", chip)
	}

	// view_prs
	prsRes, err := c.CallTool(ctx, "view_prs", nil)
	if err != nil || prsRes.IsError {
		t.Fatalf("view_prs: res=%+v err=%v", prsRes, err)
	}
	if err := plugin.ValidateView(plugin.KindList, prsRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView prs: %v", err)
	}
	var prs struct {
		Items []struct {
			ID        string `json:"id"`
			Group     string `json:"group"`
			Relations struct {
				Branch      string `json:"branch"`
				Repo        string `json:"repo"`
				ExternalKey string `json:"externalKey"`
			} `json:"relations"`
		} `json:"items"`
	}
	if err := json.Unmarshal(prsRes.StructuredContent, &prs); err != nil {
		t.Fatal(err)
	}
	if len(prs.Items) != 2 {
		t.Fatalf("got %d PRs, want 2", len(prs.Items))
	}
	foundPR418 := false
	for _, it := range prs.Items {
		if it.ID == "acme/backend#418" {
			foundPR418 = true
			if it.Relations.ExternalKey != "LMS-1234" || it.Relations.Branch != "feat/LMS-1234-pkce" || it.Relations.Repo != "acme/backend" {
				t.Errorf("unexpected PR 418 relations: %+v", it.Relations)
			}
		}
	}
	if !foundPR418 {
		t.Fatalf("PR 418 missing: %+v", prs.Items)
	}

	// view_runs (filtered by branch and unfiltered)
	runsRes, err := c.CallTool(ctx, "view_runs", nil)
	if err != nil || runsRes.IsError {
		t.Fatalf("view_runs: res=%+v err=%v", runsRes, err)
	}
	if err := plugin.ValidateView(plugin.KindList, runsRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView runs: %v", err)
	}
	branchRunsRes, err := c.CallTool(ctx, "view_runs", map[string]any{"repo": "acme/backend", "branch": "feat/LMS-1234-pkce"})
	if err != nil || branchRunsRes.IsError {
		t.Fatalf("view_runs branch filter: res=%+v err=%v", branchRunsRes, err)
	}
	if err := plugin.ValidateView(plugin.KindList, branchRunsRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView branch runs: %v", err)
	}

	// view_pr
	prRes, err := c.CallTool(ctx, "view_pr", map[string]any{"repo": "acme/backend", "number": 418})
	if err != nil || prRes.IsError {
		t.Fatalf("view_pr: res=%+v err=%v", prRes, err)
	}
	if err := plugin.ValidateView(plugin.KindCard, prRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView pr card: %v", err)
	}
	var card struct {
		Links []struct {
			Title string `json:"title"`
			View  string `json:"view"`
		} `json:"links"`
		Threads []struct {
			ID       string `json:"id"`
			File     string `json:"file"`
			Line     int    `json:"line"`
			Resolved *bool  `json:"resolved"`
			Snippet  []any  `json:"snippet"`
			Replies  []any  `json:"replies"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(prRes.StructuredContent, &card); err != nil {
		t.Fatal(err)
	}
	if len(card.Threads) != 3 {
		t.Fatalf("got %d threads (want 2 code + 1 general): %+v", len(card.Threads), card.Threads)
	}
	if card.Threads[0].File != "internal/auth/pkce.go" || card.Threads[0].Line != 118 || len(card.Threads[0].Snippet) != 3 || len(card.Threads[0].Replies) != 1 {
		t.Errorf("unexpected code thread 0: %+v", card.Threads[0])
	}
	if card.Threads[0].Resolved == nil || *card.Threads[0].Resolved {
		t.Errorf("expected thread 0 unresolved, got %+v", card.Threads[0].Resolved)
	}
	if card.Threads[1].Resolved == nil || !*card.Threads[1].Resolved {
		t.Errorf("expected thread 1 resolved, got %+v", card.Threads[1].Resolved)
	}

	// view_run
	runRes, err := c.CallTool(ctx, "view_run", map[string]any{"repo": "acme/backend", "run_id": 9821})
	if err != nil || runRes.IsError {
		t.Fatalf("view_run: res=%+v err=%v", runRes, err)
	}
	if err := plugin.ValidateView(plugin.KindPipeline, runRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView run pipeline: %v", err)
	}
	var pipe struct {
		Status   string `json:"status"`
		Duration string `json:"duration"`
		Jobs     []struct {
			ID    string   `json:"id"`
			Name  string   `json:"name"`
			Needs []string `json:"needs"`
			Steps []any    `json:"steps"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(runRes.StructuredContent, &pipe); err != nil {
		t.Fatal(err)
	}
	if pipe.Status != "bad" || len(pipe.Jobs) != 4 {
		t.Fatalf("unexpected pipeline: %+v", pipe)
	}
	var deployNeeds []string
	for _, j := range pipe.Jobs {
		if j.Name == "deploy" {
			deployNeeds = j.Needs
		}
	}
	if !slices.Equal(deployNeeds, []string{"102", "103"}) {
		t.Fatalf("deploy needs = %v, want [102 103]", deployNeeds)
	}

	// poll_events twice to assert stable event keys
	ev1Res, err := c.CallTool(ctx, "poll_events", nil)
	if err != nil || ev1Res.IsError {
		t.Fatalf("poll_events 1: res=%+v err=%v", ev1Res, err)
	}
	if err := plugin.ValidateEvents(ev1Res.StructuredContent); err != nil {
		t.Fatalf("ValidateEvents: %v", err)
	}
	ev2Res, err := c.CallTool(ctx, "poll_events", nil)
	if err != nil || ev2Res.IsError {
		t.Fatalf("poll_events 2: res=%+v err=%v", ev2Res, err)
	}
	decodeEvents := func(raw json.RawMessage) map[string]string {
		var body struct {
			Events []struct {
				Event string `json:"event"`
				Key   string `json:"key"`
			} `json:"events"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		out := make(map[string]string, len(body.Events))
		for _, e := range body.Events {
			out[e.Event] = e.Key
		}
		return out
	}
	keys1 := decodeEvents(ev1Res.StructuredContent)
	keys2 := decodeEvents(ev2Res.StructuredContent)
	for _, evName := range []string{"ci_failed", "review_requested", "pr_merged"} {
		if keys1[evName] == "" {
			t.Fatalf("missing event %q in %v", evName, keys1)
		}
		if keys1[evName] != keys2[evName] {
			t.Fatalf("event %q key changed between polls: %q != %q", evName, keys1[evName], keys2[evName])
		}
	}

	// ui://github/insights
	page, err := c.ReadResource(ctx, "ui://github/insights")
	if err != nil {
		t.Fatalf("ReadResource insights: %v", err)
	}
	if len(page.Contents) != 1 || !strings.Contains(page.Contents[0].Text, "postMessage") {
		t.Fatalf("unexpected insights page: %+v", page)
	}
	html := page.Contents[0].Text
	if strings.Contains(html, "<script src=") || strings.Contains(html, "innerHTML") {
		t.Fatal("insights page must not load external scripts or use innerHTML")
	}

	// Mutating actions
	actionCalls := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"review_pr", map[string]any{"repo": "acme/backend", "number": 418, "event": "APPROVE"}, "POST /repos/acme/backend/pulls/418/reviews"},
		{"comment_pr", map[string]any{"repo": "acme/backend", "number": 418, "body": "Looks good"}, "POST /repos/acme/backend/issues/418/comments"},
		{"reply_thread", map[string]any{"repo": "acme/backend", "number": 418, "comment_id": 501, "body": "Fixed"}, "POST /repos/acme/backend/pulls/418/comments/501/replies"},
		{"rerun_ci", map[string]any{"repo": "acme/backend", "run_id": 9821, "failed_only": true}, "POST /repos/acme/backend/actions/runs/9821/rerun-failed-jobs"},
		{"rerun_ci", map[string]any{"repo": "acme/backend", "run_id": 9821, "failed_only": false}, "POST /repos/acme/backend/actions/runs/9821/rerun"},
		{"merge_pr", map[string]any{"repo": "acme/backend", "number": 418, "method": "squash"}, "PUT /repos/acme/backend/pulls/418/merge"},
	}
	for _, ac := range actionCalls {
		res, err := c.CallTool(ctx, ac.tool, ac.args)
		if err != nil || res.IsError {
			t.Fatalf("action %s failed: res=%+v err=%v", ac.tool, res, err)
		}
	}

	fg.mu.Lock()
	defer fg.mu.Unlock()
	if !fg.authOK {
		t.Fatal("fake GitHub received request without valid Bearer token")
	}
	gotPaths := make([]string, len(fg.calls))
	for i, call := range fg.calls {
		gotPaths[i] = call.Method + " " + call.Path
	}
	for _, ac := range actionCalls {
		if !slices.Contains(gotPaths, ac.want) {
			t.Errorf("missing HTTP call %q in %v", ac.want, gotPaths)
		}
	}
}

func TestGitHubPluginMissingSecret(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)

	stateDir := t.TempDir()
	secretsDir := t.TempDir()
	ctxFile := filepath.Join(t.TempDir(), "context.json")
	ctxPayload := struct {
		action.PluginContext
		Settings map[string]any `json:"settings"`
	}{
		PluginContext: action.PluginContext{
			ContourID:   1,
			ContourName: "acme",
			Projects:    []action.PluginProjectInfo{},
			Sessions:    []action.PluginSessionInfo{},
		},
		Settings: map[string]any{"repos": []string{"acme/backend"}},
	}
	rawCtx, err := json.Marshal(ctxPayload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctxFile, rawCtx, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, err := plugin.Start(ctx, plugin.ClientOptions{
		Dir:            pluginDir,
		Command:        []string{"bin/server"},
		RequestTimeout: 5 * time.Second,
		ExtraEnv: []string{
			sdk.EnvPluginID + "=github",
			sdk.EnvInstance + "=github_acme",
			sdk.EnvContour + "=acme",
			sdk.EnvStateDir + "=" + stateDir,
			sdk.EnvSecretsDir + "=" + secretsDir,
			sdk.EnvContextFile + "=" + ctxFile,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer c.Close()

	if _, err := c.Initialize(ctx); err != nil {
		t.Fatalf("Initialize must succeed without token: %v", err)
	}
	if _, err := c.ListTools(ctx); err != nil {
		t.Fatalf("ListTools must succeed without token: %v", err)
	}
	if _, err := c.ReadResource(ctx, "ui://github/insights"); err != nil {
		t.Fatalf("ReadResource must succeed without token: %v", err)
	}
	res, err := c.CallTool(ctx, "view_chip", nil)
	if err != nil {
		t.Fatalf("CallTool view_chip RPC err: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].Text, "token") {
		t.Fatalf("expected missing token tool error, got %+v", res)
	}
}

func startWithContext(t *testing.T, pluginDir, apiBase string, projects []action.PluginProjectInfo) *plugin.Client {
	t.Helper()
	stateDir := t.TempDir()
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctxFile := filepath.Join(t.TempDir(), "context.json")
	payload := struct {
		action.PluginContext
		Settings map[string]any `json:"settings"`
	}{
		PluginContext: action.PluginContext{
			ContourID:   1,
			ContourName: "acme",
			Projects:    projects,
			Sessions:    []action.PluginSessionInfo{},
		},
		Settings: map[string]any{"repos": []string{}},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctxFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := plugin.Start(context.Background(), plugin.ClientOptions{
		Dir:            pluginDir,
		Command:        []string{"bin/server"},
		RequestTimeout: 10 * time.Second,
		ExtraEnv: []string{
			"AACP_PLUGIN_ID=github",
			"AACP_PLUGIN_INSTANCE=github_acme",
			"AACP_PLUGIN_CONTOUR=acme",
			"AACP_PLUGIN_STATE_DIR=" + stateDir,
			"AACP_PLUGIN_SECRETS_DIR=" + secretsDir,
			"AACP_PLUGIN_CONTEXT_FILE=" + ctxFile,
			envAPIBase + "=" + apiBase,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.Initialize(context.Background()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	return c
}

func TestGitHubPluginMultiRepoFaultIsolationAndLatency(t *testing.T) {
	var inFlight, peakInFlight atomic.Int64
	var detailHit atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := peakInFlight.Load()
			if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}

		for _, banned := range []string{"/jobs", "/contents/", "/comments", "/reviews", "/graphql"} {
			if strings.Contains(r.URL.Path, banned) {
				detailHit.Store(true)
			}
		}

		timer := time.NewTimer(300 * time.Millisecond)
		select {
		case <-timer.C:
		case <-r.Context().Done():
			timer.Stop()
			return
		}

		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/user" {
			_ = json.NewEncoder(w).Encode(map[string]any{"login": "dev"})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/repos/other-org/no-access/") {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/repos/"), "/")
		if len(parts) < 3 {
			http.NotFound(w, r)
			return
		}
		repo := parts[0] + "/" + parts[1]
		switch {
		case parts[2] == "pulls" && r.URL.Query().Get("state") == "closed":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case parts[2] == "pulls":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"number":     1,
					"title":      "PR in " + repo,
					"state":      "open",
					"html_url":   "https://github.com/" + repo + "/pull/1",
					"updated_at": "2026-12-19T10:00:00Z",
					"user":       map[string]any{"login": "dev"},
					"head":       map[string]any{"ref": "feat/one", "sha": "abcdef123456"},
					"base":       map[string]any{"ref": "main", "sha": "0123456789ab"},
				},
			})
		case parts[2] == "actions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{
					{
						"id":            100,
						"name":          "CI",
						"display_title": "CI " + repo,
						"head_branch":   "feat/one",
						"head_sha":      "abcdef123456",
						"status":        "completed",
						"conclusion":    "failure",
						"run_attempt":   1,
						"html_url":      "https://github.com/" + repo + "/actions/runs/100",
						"updated_at":    "2026-12-19T10:05:00Z",
						"actor":         map[string]any{"login": "dev"},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	projects := make([]action.PluginProjectInfo, 0, 8)
	for i := 1; i <= 7; i++ {
		name := fmt.Sprintf("repo-%d", i)
		projects = append(projects, action.PluginProjectInfo{
			ID:      i,
			Name:    name,
			Path:    "/srv/proj/" + name,
			Remotes: map[string]string{"origin": "git@github.com:acme/" + name + ".git"},
		})
	}
	projects = append(projects, action.PluginProjectInfo{
		ID:      8,
		Name:    "no-access",
		Path:    "/srv/proj/no-access",
		Remotes: map[string]string{"origin": "git@github.com:other-org/no-access.git"},
	})

	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)
	c := startWithContext(t, pluginDir, srv.URL, projects)

	ctx := context.Background()
	callTimed := func(tool, kind string) *plugin.ToolCallResult {
		t.Helper()
		start := time.Now()
		res, err := c.CallTool(ctx, tool, nil)
		elapsed := time.Since(start)
		t.Logf("%s took %v (peakInFlight=%d)", tool, elapsed.Round(time.Millisecond), peakInFlight.Load())
		if err != nil {
			t.Fatalf("%s RPC error: %v", tool, err)
		}
		if res.IsError {
			t.Fatalf("%s returned tool error: %+v", tool, res.Content)
		}
		if kind == plugin.KindEvents {
			if err := plugin.ValidateEvents(res.StructuredContent); err != nil {
				t.Fatalf("%s schema invalid: %v", tool, err)
			}
		} else {
			if err := plugin.ValidateView(kind, res.StructuredContent); err != nil {
				t.Fatalf("%s schema invalid: %v", tool, err)
			}
		}
		if elapsed >= 3*time.Second {
			t.Fatalf("%s took %v, want < 3s", tool, elapsed)
		}
		return res
	}

	chipRes := callTimed("view_chip", plugin.KindChip)
	var chip struct {
		Tone     string `json:"tone"`
		Segments []struct {
			Value string `json:"value"`
			Tone  string `json:"tone"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(chipRes.StructuredContent, &chip); err != nil {
		t.Fatal(err)
	}
	if len(chip.Segments) != 3 || chip.Segments[2].Value != "!1" || chip.Segments[2].Tone != "warn" {
		t.Fatalf("expected warning segment !1 for inaccessible repo, got %+v", chip)
	}
	if chip.Segments[0].Value != "7" || chip.Segments[1].Value != "7" {
		t.Fatalf("expected counts from 7 healthy repos, got %+v", chip)
	}

	checkListNotice := func(name string, raw json.RawMessage) {
		t.Helper()
		var body struct {
			Items []struct {
				ID       string `json:"id"`
				Title    string `json:"title"`
				Subtitle string `json:"subtitle"`
				Group    string `json:"group"`
			} `json:"items"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 8 {
			t.Fatalf("%s got %d items (want 7 healthy + 1 notice)", name, len(body.Items))
		}
		found := false
		for _, it := range body.Items {
			if it.ID == "error:other-org/no-access" && it.Group == "No access" && strings.Contains(it.Subtitle, "token") {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing No access row for other-org/no-access: %+v", name, body.Items)
		}
	}

	checkListNotice("view_prs", callTimed("view_prs", plugin.KindList).StructuredContent)
	checkListNotice("view_runs", callTimed("view_runs", plugin.KindList).StructuredContent)

	evRes := callTimed("poll_events", plugin.KindEvents)
	var evBody struct {
		Events []struct {
			Event string `json:"event"`
			Key   string `json:"key"`
		} `json:"events"`
	}
	if err := json.Unmarshal(evRes.StructuredContent, &evBody); err != nil {
		t.Fatal(err)
	}
	if len(evBody.Events) != 7 {
		t.Fatalf("poll_events got %d events, want 7 from healthy repos", len(evBody.Events))
	}

	if detailHit.Load() {
		t.Fatal("list/chip/poll called N+1 detail endpoints")
	}
	if peak := peakInFlight.Load(); peak < 2 || peak > 4 {
		t.Fatalf("peakInFlight = %d, want between 2 and 4", peak)
	}
}

func TestGitHubPluginWholeViewErrors(t *testing.T) {
	var userStatus atomic.Int64
	var repoStatus atomic.Int64
	userStatus.Store(http.StatusUnauthorized)
	repoStatus.Store(http.StatusNotFound)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/user" {
			st := int(userStatus.Load())
			if st != http.StatusOK {
				http.Error(w, `{"message":"Bad credentials"}`, st)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"login": "dev"})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/repos/acme/ok/") {
			if strings.Contains(r.URL.Path, "/actions/") {
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{}})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/repos/acme/forbidden/") {
			http.Error(w, `{"message":"Resource not accessible"}`, http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/repos/acme/down/") {
			http.Error(w, `{"message":"Bad gateway"}`, http.StatusBadGateway)
			return
		}
		http.Error(w, `{"message":"Not Found"}`, int(repoStatus.Load()))
	}))
	defer srv.Close()

	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)

	ctx := context.Background()
	tools := []string{"view_chip", "view_prs", "view_runs", "poll_events"}

	// /user 401 fails every view and poll.
	cBadToken := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
		{ID: 1, Name: "ok", Path: "/srv/proj/ok", Remotes: map[string]string{"origin": "git@github.com:acme/ok.git"}},
	})
	for _, tool := range tools {
		res, err := cBadToken.CallTool(ctx, tool, nil)
		if err != nil || !res.IsError {
			t.Fatalf("bad token %s: expected isError=true, got res=%+v err=%v", tool, res, err)
		}
	}

	// All repositories failing fails every view and poll.
	userStatus.Store(http.StatusOK)
	cAllFail := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
		{ID: 1, Name: "a", Path: "/srv/proj/a", Remotes: map[string]string{"origin": "git@github.com:acme/a.git"}},
		{ID: 2, Name: "b", Path: "/srv/proj/b", Remotes: map[string]string{"origin": "git@github.com:acme/b.git"}},
	})
	for _, tool := range tools {
		res, err := cAllFail.CallTool(ctx, tool, nil)
		if err != nil || !res.IsError {
			t.Fatalf("all repos failing %s: expected isError=true, got res=%+v err=%v", tool, res, err)
		}
	}

	// Mixed 200 / 403 / 502 keeps healthy repo and distinguishes No access vs Unavailable.
	cMixed := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
		{ID: 1, Name: "ok", Path: "/srv/proj/ok", Remotes: map[string]string{"origin": "git@github.com:acme/ok.git"}},
		{ID: 2, Name: "forbidden", Path: "/srv/proj/forbidden", Remotes: map[string]string{"origin": "git@github.com:acme/forbidden.git"}},
		{ID: 3, Name: "down", Path: "/srv/proj/down", Remotes: map[string]string{"origin": "git@github.com:acme/down.git"}},
	})
	for _, tool := range tools {
		res, err := cMixed.CallTool(ctx, tool, nil)
		if err != nil || res.IsError {
			t.Fatalf("mixed %s: expected success, got res=%+v err=%v", tool, res, err)
		}
	}
	prsRes, err := cMixed.CallTool(ctx, "view_prs", nil)
	if err != nil {
		t.Fatal(err)
	}
	var prsBody struct {
		Items []struct {
			ID    string `json:"id"`
			Group string `json:"group"`
		} `json:"items"`
	}
	if err := json.Unmarshal(prsRes.StructuredContent, &prsBody); err != nil {
		t.Fatal(err)
	}
	groups := map[string]string{}
	for _, it := range prsBody.Items {
		groups[it.ID] = it.Group
	}
	if groups["error:acme/forbidden"] != "No access" || groups["error:acme/down"] != "Unavailable" {
		t.Fatalf("unexpected mixed error groups: %+v", groups)
	}
}

func manifestOptionsTools(t *testing.T, m *plugin.Manifest) map[string]bool {
	t.Helper()
	out := make(map[string]bool)
	props, _ := m.Settings["properties"].(map[string]any)
	for _, rawField := range props {
		field, ok := rawField.(map[string]any)
		if !ok {
			continue
		}
		xopt, ok := field["x-options"].(map[string]any)
		if !ok {
			continue
		}
		if tool, _ := xopt["tool"].(string); tool != "" {
			out[tool] = true
		}
	}
	return out
}

func loadOptionsSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	// The host's own schema, so the plugin cannot drift from what the host checks.
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "plugin", "schema", "options.schema.json"))
	if err != nil {
		t.Fatalf("read options.schema.json: %v", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("parse options.schema.json: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	const id = "https://aacpanel.dev/schema/v1/options.schema.json"
	if err := compiler.AddResource(id, doc); err != nil {
		t.Fatalf("register options.schema.json: %v", err)
	}
	s, err := compiler.Compile(id)
	if err != nil {
		t.Fatalf("compile options.schema.json: %v", err)
	}
	return s
}

func validateOptionsSchema(t *testing.T, s *jsonschema.Schema, raw json.RawMessage) {
	t.Helper()
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("unmarshal options response for schema check: %v", err)
	}
	if err := s.Validate(inst); err != nil {
		t.Fatalf("options response failed options.schema.json: %v", err)
	}
}

func TestGitHubPluginListRepos(t *testing.T) {
	optSchema := loadOptionsSchema(t)
	badInst, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(`{"options":[{"value":"acme/a","label":"acme/a","extra":1}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	if err := optSchema.Validate(badInst); err == nil {
		t.Fatal("options.schema.json must reject unknown option fields")
	}

	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)

	t.Run("two pages deduplication suggested and unavailable remote", func(t *testing.T) {
		var pages []string
		var mu sync.Mutex
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path != "/user/repos" {
				http.NotFound(w, r)
				return
			}
			page := r.URL.Query().Get("page")
			mu.Lock()
			pages = append(pages, page)
			mu.Unlock()
			switch page {
			case "1":
				w.Header().Set("Link", fmt.Sprintf(`<%s/user/repos?page=2>; rel="next"`, srv.URL))
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"full_name": "acme/backend", "private": true, "owner": map[string]any{"login": "acme"}},
					{"full_name": "acme/dup", "private": false, "owner": map[string]any{"login": "acme"}},
				})
			case "2":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"full_name": "acme/dup", "private": false, "owner": map[string]any{"login": "acme"}},
					{"full_name": "acme/docs", "private": false, "archived": true, "owner": map[string]any{"login": "acme"}},
				})
			default:
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			}
		}))
		defer srv.Close()

		c := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
			{ID: 1, Name: "backend", Path: "/srv/proj/backend", Remotes: map[string]string{"origin": "git@github.com:acme/backend.git"}},
			{ID: 2, Name: "external", Path: "/srv/proj/external", Remotes: map[string]string{"origin": "git@github.com:other-org/no-access.git"}},
		})
		res, err := c.CallTool(context.Background(), "list_repos", nil)
		if err != nil || res.IsError {
			t.Fatalf("list_repos: res=%+v err=%v", res, err)
		}
		validateOptionsSchema(t, optSchema, res.StructuredContent)
		var body struct {
			Note    string `json:"note"`
			Options []struct {
				Value       string `json:"value"`
				Label       string `json:"label"`
				Group       string `json:"group"`
				Hint        string `json:"hint"`
				Suggested   bool   `json:"suggested"`
				Unavailable bool   `json:"unavailable"`
			} `json:"options"`
		}
		if err := json.Unmarshal(res.StructuredContent, &body); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		gotPages := slices.Clone(pages)
		mu.Unlock()
		if !slices.Equal(gotPages, []string{"1", "2"}) {
			t.Fatalf("fetched pages = %v, want [1 2]", gotPages)
		}
		seen := map[string]bool{}
		byVal := map[string]struct {
			Group, Hint            string
			Suggested, Unavailable bool
		}{}
		for _, opt := range body.Options {
			if seen[opt.Value] {
				t.Fatalf("duplicate option value %q", opt.Value)
			}
			seen[opt.Value] = true
			byVal[opt.Value] = struct {
				Group, Hint            string
				Suggested, Unavailable bool
			}{opt.Group, opt.Hint, opt.Suggested, opt.Unavailable}
		}
		if len(body.Options) != 4 {
			t.Fatalf("got %d options (want 3 unique token repos + 1 unavailable remote): %+v", len(body.Options), body.Options)
		}
		be := byVal["acme/backend"]
		if !be.Suggested || be.Unavailable || be.Group != "acme" || !strings.Contains(be.Hint, "private") || !strings.Contains(be.Hint, "project backend") {
			t.Fatalf("unexpected acme/backend option: %+v", be)
		}
		un := byVal["other-org/no-access"]
		if !un.Unavailable || !un.Suggested || un.Group != "other-org" || !strings.Contains(un.Hint, "token has no access") {
			t.Fatalf("unexpected unavailable option: %+v", un)
		}
		if !strings.Contains(body.Note, "3 repositories visible") {
			t.Fatalf("unexpected note: %q", body.Note)
		}
	})

	t.Run("cap at 1000 unique options", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path != "/user/repos" {
				http.NotFound(w, r)
				return
			}
			var page int
			_, _ = fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
			if page < 1 || page > 11 {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			if page < 11 {
				w.Header().Set("Link", fmt.Sprintf(`<%s/user/repos?page=%d>; rel="next"`, srv.URL, page+1))
			}
			batch := make([]map[string]any, 0, 100)
			for i := 0; i < 100; i++ {
				idx := (page-1)*100 + i + 1
				batch = append(batch, map[string]any{
					"full_name": fmt.Sprintf("acme/r-%04d", idx),
					"private":   false,
					"owner":     map[string]any{"login": "acme"},
				})
			}
			_ = json.NewEncoder(w).Encode(batch)
		}))
		defer srv.Close()

		c := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
			{ID: 1, Name: "external", Path: "/srv/proj/external", Remotes: map[string]string{"origin": "git@github.com:other-org/no-access.git"}},
		})
		res, err := c.CallTool(context.Background(), "list_repos", nil)
		if err != nil || res.IsError {
			t.Fatalf("list_repos cap: res=%+v err=%v", res, err)
		}
		validateOptionsSchema(t, optSchema, res.StructuredContent)
		var body struct {
			Note    string `json:"note"`
			Options []struct {
				Value       string `json:"value"`
				Unavailable bool   `json:"unavailable"`
			} `json:"options"`
		}
		if err := json.Unmarshal(res.StructuredContent, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Options) != 1000 {
			t.Fatalf("got %d options, want 1000", len(body.Options))
		}
		seen := map[string]bool{}
		foundUnavail := false
		for _, opt := range body.Options {
			if seen[opt.Value] {
				t.Fatalf("duplicate option value %q", opt.Value)
			}
			seen[opt.Value] = true
			if opt.Value == "other-org/no-access" && opt.Unavailable {
				foundUnavail = true
			}
		}
		if !foundUnavail {
			t.Fatal("unavailable contour remote must remain present within 1000-option cap")
		}
		if !strings.Contains(body.Note, "1000") {
			t.Fatalf("unexpected cap note: %q", body.Note)
		}
	})
}
