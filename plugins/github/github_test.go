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

func recentRFC3339(ago time.Duration) string {
	return time.Now().UTC().Add(-ago).Format(time.RFC3339)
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
		var reqBody []byte
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			reqBody, _ = io.ReadAll(r.Body)
			if r.URL.Path != "/graphql" {
				fg.mu.Lock()
				fg.calls = append(fg.calls, recordedCall{
					Method: r.Method,
					Path:   r.URL.Path,
					Body:   string(reqBody),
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

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/pulls/423":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":              423,
				"title":               "SER-979: webhook retry backoff",
				"body":                "Adds tenant-scoped backoff.",
				"state":               "open",
				"html_url":            "https://github.com/acme/backend/pull/423",
				"updated_at":          "2026-12-19T10:20:00Z",
				"additions":           45,
				"deletions":           10,
				"changed_files":       2,
				"user":                map[string]any{"login": "teammate"},
				"head":                map[string]any{"ref": "feat/webhook-backoff", "sha": "3a91e042222"},
				"base":                map[string]any{"ref": "main", "sha": "c02d78b1111"},
				"requested_reviewers": []map[string]any{{"login": "dev"}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/issues/423/comments",
			r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/pulls/423/comments",
			r.Method == http.MethodGet && r.URL.Path == "/repos/acme/backend/pulls/423/reviews":
			_ = json.NewEncoder(w).Encode([]map[string]any{})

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
			if strings.Contains(string(reqBody), "search(") {
				allPRs := []map[string]any{
					{
						"number":      418,
						"title":       "LMS-1234: OAuth PKCE refresh family",
						"isDraft":     false,
						"url":         "https://github.com/acme/backend/pull/418",
						"updatedAt":   "2026-12-19T10:15:00Z",
						"headRefName": "feat/LMS-1234-pkce",
						"baseRefName": "main",
						"author":      map[string]any{"login": "dev"},
						"repository":  map[string]any{"nameWithOwner": "acme/backend"},
						"reviewRequests": map[string]any{
							"nodes": []map[string]any{
								{"requestedReviewer": map[string]any{"login": "reviewer"}},
							},
						},
						"commits": map[string]any{
							"nodes": []map[string]any{
								{
									"commit": map[string]any{
										"committedDate": recentRFC3339(15 * time.Minute),
										"statusCheckRollup": map[string]any{
											"state": "FAILURE",
											"contexts": map[string]any{
												"nodes": []map[string]any{
													{
														"__typename":  "CheckRun",
														"name":        "unit",
														"status":      "COMPLETED",
														"conclusion":  "FAILURE",
														"completedAt": recentRFC3339(15 * time.Minute),
														"checkSuite": map[string]any{
															"workflowRun": map[string]any{
																"databaseId": 9821,
																"workflow":   map[string]any{"databaseId": 10, "name": "CI"},
															},
														},
													},
												},
											},
										},
									},
								},
							},
						},
					},
					{
						"number":      423,
						"title":       "SER-979: webhook retry backoff",
						"isDraft":     false,
						"url":         "https://github.com/acme/backend/pull/423",
						"updatedAt":   "2026-12-19T10:20:00Z",
						"headRefName": "feat/webhook-backoff",
						"baseRefName": "main",
						"author":      map[string]any{"login": "teammate"},
						"repository":  map[string]any{"nameWithOwner": "acme/backend"},
						"reviewRequests": map[string]any{
							"nodes": []map[string]any{
								{"requestedReviewer": map[string]any{"login": "dev"}},
							},
						},
					},
				}
				data := map[string]any{
					"viewer": map[string]any{"login": "dev"},
					"r0": map[string]any{
						"nameWithOwner": "acme/backend",
						"defaultBranchRef": map[string]any{
							"name": "main",
							"target": map[string]any{
								"committedDate":     "2026-12-19T09:00:00Z",
								"author":            map[string]any{"user": map[string]any{"login": "other"}},
								"statusCheckRollup": map[string]any{"state": "SUCCESS", "contexts": map[string]any{"nodes": []map[string]any{}}},
							},
						},
					},
				}
				for k, v := range evalGraphQLSearchFields(reqBody, "dev", allPRs) {
					data[k] = v
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
				return
			}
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

		case r.Method == http.MethodPatch && (r.URL.Path == "/repos/acme/backend/pulls/418" || r.URL.Path == "/repos/acme/backend/pulls/423"):
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "closed"})

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fg.server.Close)
	return fg
}

var (
	sharedBinOnce sync.Once
	sharedBinDir  string
	sharedBinPath string
	sharedBinErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedBinDir != "" {
		_ = os.RemoveAll(sharedBinDir)
	}
	os.Exit(code)
}

func sharedServerBin(t *testing.T) string {
	t.Helper()
	sharedBinOnce.Do(func() {
		sharedBinDir, sharedBinErr = os.MkdirTemp("", "aacp-github-bin-")
		if sharedBinErr != nil {
			return
		}
		sharedBinPath = filepath.Join(sharedBinDir, "server")
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", sharedBinPath, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if combined, err := cmd.CombinedOutput(); err != nil {
			sharedBinErr = fmt.Errorf("build plugin server: %v: %s", err, string(combined))
		}
	})
	if sharedBinErr != nil {
		t.Fatal(sharedBinErr)
	}
	return sharedBinPath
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
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)

	manifest, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if manifest.Version != "0.5.0" {
		t.Fatalf("manifest.Version = %q, want 0.5.0", manifest.Version)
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
	var closeAction *plugin.ActionSpec
	for i := range manifest.Actions {
		if manifest.Actions[i].Tool == "close_pr" {
			closeAction = &manifest.Actions[i]
			break
		}
	}
	if closeAction == nil || !closeAction.Changes || !closeAction.Danger {
		t.Fatalf("manifest must declare close_pr with changes=true and danger=true, got %+v", closeAction)
	}
	foundCloseTool := false
	for _, tool := range tools {
		if tool.Name == "close_pr" {
			foundCloseTool = true
			if tool.Annotations == nil || tool.Annotations.ReadOnlyHint == nil || *tool.Annotations.ReadOnlyHint {
				t.Fatalf("close_pr must set readOnlyHint=false, got %+v", tool.Annotations)
			}
			if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Fatalf("close_pr must set destructiveHint=true, got %+v", tool.Annotations)
			}
		}
	}
	if !foundCloseTool {
		t.Fatal("server tools/list did not advertise close_pr")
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
			Title     string `json:"title"`
			Subtitle  string `json:"subtitle"`
			Group     string `json:"group"`
			Relations struct {
				Branch      string `json:"branch"`
				Repo        string `json:"repo"`
				ExternalKey string `json:"externalKey"`
			} `json:"relations"`
			Actions []struct {
				Tool  string `json:"tool"`
				Title string `json:"title"`
				Group string `json:"group"`
			} `json:"actions"`
		} `json:"items"`
	}
	if err := json.Unmarshal(prsRes.StructuredContent, &prs); err != nil {
		t.Fatal(err)
	}
	if len(prs.Items) != 2 {
		t.Fatalf("got %d PRs, want 2", len(prs.Items))
	}
	foundPR418 := false
	foundPR423 := false
	for _, it := range prs.Items {
		for _, act := range it.Actions {
			if act.Group == "" {
				t.Errorf("PR %s row action %s missing group", it.ID, act.Tool)
			}
		}
		if it.ID == "acme/backend#418" {
			foundPR418 = true
			if it.Title != "LMS-1234: OAuth PKCE refresh family" {
				t.Errorf("PR 418 title = %q, want title without #418 prefix", it.Title)
			}
			if it.Subtitle != "feat/LMS-1234-pkce → main · @dev" {
				t.Errorf("PR 418 subtitle = %q, want branch → base · @author without repo", it.Subtitle)
			}
			if it.Group != "Mine" {
				t.Errorf("PR 418 group = %q, want Mine", it.Group)
			}
			if it.Relations.ExternalKey != "LMS-1234" || it.Relations.Branch != "feat/LMS-1234-pkce" || it.Relations.Repo != "acme/backend" {
				t.Errorf("unexpected PR 418 relations: %+v", it.Relations)
			}
			for _, act := range it.Actions {
				if act.Group == "review" || act.Tool == "review_pr" {
					t.Errorf("own PR 418 list row must not offer review action, got %+v", it.Actions)
				}
			}
		}
		if it.ID == "acme/backend#423" {
			foundPR423 = true
			if it.Title != "SER-979: webhook retry backoff" {
				t.Errorf("PR 423 title = %q, want title without #423 prefix", it.Title)
			}
			if it.Subtitle != "feat/webhook-backoff → main · @teammate" {
				t.Errorf("PR 423 subtitle = %q, want branch → base · @author without repo", it.Subtitle)
			}
			if it.Group != "Review requested" {
				t.Errorf("PR 423 group = %q, want Review requested", it.Group)
			}
			if len(it.Actions) != 1 || it.Actions[0].Tool != "review_pr" || it.Actions[0].Group != "review" {
				t.Errorf("foreign PR 423 list row actions = %+v, want review_pr in group review", it.Actions)
			}
		}
	}
	if !foundPR418 {
		t.Fatalf("PR 418 missing: %+v", prs.Items)
	}
	if !foundPR423 {
		t.Fatalf("PR 423 missing: %+v", prs.Items)
	}

	// view_runs (filtered by branch and unfiltered)
	runsRes, err := c.CallTool(ctx, "view_runs", nil)
	if err != nil || runsRes.IsError {
		t.Fatalf("view_runs: res=%+v err=%v", runsRes, err)
	}
	if err := plugin.ValidateView(plugin.KindList, runsRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView runs: %v", err)
	}
	var runsList struct {
		Items []struct {
			ID       string `json:"id"`
			Subtitle string `json:"subtitle"`
			Actions  []struct {
				Tool  string `json:"tool"`
				Group string `json:"group"`
			} `json:"actions"`
		} `json:"items"`
	}
	if err := json.Unmarshal(runsRes.StructuredContent, &runsList); err != nil {
		t.Fatal(err)
	}
	for _, it := range runsList.Items {
		if it.ID == "acme/backend#9821" {
			if it.Subtitle != "feat/LMS-1234-pkce · 8f3c21a" {
				t.Errorf("run 9821 subtitle = %q, want branch · sha without repo", it.Subtitle)
			}
			if len(it.Actions) != 1 || it.Actions[0].Tool != "rerun_ci" || it.Actions[0].Group != "ci" {
				t.Errorf("failed run 9821 actions = %+v, want rerun_ci in group ci", it.Actions)
			}
		}
		for _, act := range it.Actions {
			if act.Group != "ci" {
				t.Errorf("view_runs action %s group = %q, want ci", act.Tool, act.Group)
			}
		}
	}
	branchRunsRes, err := c.CallTool(ctx, "view_runs", map[string]any{"repo": "acme/backend", "branch": "feat/LMS-1234-pkce"})
	if err != nil || branchRunsRes.IsError {
		t.Fatalf("view_runs branch filter: res=%+v err=%v", branchRunsRes, err)
	}
	if err := plugin.ValidateView(plugin.KindList, branchRunsRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView branch runs: %v", err)
	}

	// view_pr (own PR #418)
	prRes, err := c.CallTool(ctx, "view_pr", map[string]any{"repo": "acme/backend", "number": 418})
	if err != nil || prRes.IsError {
		t.Fatalf("view_pr: res=%+v err=%v", prRes, err)
	}
	if err := plugin.ValidateViewForManifest(manifest, plugin.KindCard, prRes.StructuredContent); err != nil {
		t.Fatalf("ValidateViewForManifest pr card 418: %v", err)
	}
	type cardAction struct {
		Tool    string `json:"tool"`
		Title   string `json:"title"`
		Group   string `json:"group"`
		Primary bool   `json:"primary"`
		Tone    string `json:"tone"`
	}
	var card struct {
		Title   string       `json:"title"`
		Actions []cardAction `json:"actions"`
		Links   []struct {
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
	if card.Title != "LMS-1234: OAuth PKCE refresh family" {
		t.Errorf("own PR 418 card title = %q, want title without #418 prefix", card.Title)
	}
	ownByTool := map[string]cardAction{}
	for _, act := range card.Actions {
		if act.Group == "" {
			t.Errorf("own PR 418 action %s missing group", act.Tool)
		}
		if act.Group == "review" || act.Tool == "review_pr" {
			t.Errorf("own PR 418 card must not offer review action, got %+v", card.Actions)
		}
		ownByTool[act.Tool] = act
	}
	if ownByTool["comment_pr"].Group != "conversation" {
		t.Errorf("own PR comment_pr = %+v, want group conversation", ownByTool["comment_pr"])
	}
	if ownByTool["rerun_ci"].Group != "ci" {
		t.Errorf("own PR rerun_ci = %+v, want group ci", ownByTool["rerun_ci"])
	}
	if ownByTool["merge_pr"].Group != "lifecycle" || !ownByTool["merge_pr"].Primary {
		t.Errorf("own PR merge_pr = %+v, want group lifecycle primary=true", ownByTool["merge_pr"])
	}
	if ownByTool["close_pr"].Group != "lifecycle" || ownByTool["close_pr"].Tone != "bad" {
		t.Errorf("own PR close_pr = %+v, want group lifecycle tone=bad", ownByTool["close_pr"])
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

	// view_pr (foreign PR #423)
	prForeignRes, err := c.CallTool(ctx, "view_pr", map[string]any{"repo": "acme/backend", "number": 423})
	if err != nil || prForeignRes.IsError {
		t.Fatalf("view_pr 423: res=%+v err=%v", prForeignRes, err)
	}
	if err := plugin.ValidateViewForManifest(manifest, plugin.KindCard, prForeignRes.StructuredContent); err != nil {
		t.Fatalf("ValidateViewForManifest pr card 423: %v", err)
	}
	var foreignCard struct {
		Title   string       `json:"title"`
		Actions []cardAction `json:"actions"`
	}
	if err := json.Unmarshal(prForeignRes.StructuredContent, &foreignCard); err != nil {
		t.Fatal(err)
	}
	if foreignCard.Title != "SER-979: webhook retry backoff" {
		t.Errorf("foreign PR 423 card title = %q, want title without #423 prefix", foreignCard.Title)
	}
	foreignReview := 0
	foreignByTool := map[string]cardAction{}
	for _, act := range foreignCard.Actions {
		if act.Group == "" {
			t.Errorf("foreign PR 423 action %s missing group", act.Tool)
		}
		if act.Group == "review" && act.Tool == "review_pr" {
			foreignReview++
		}
		foreignByTool[act.Tool] = act
	}
	if foreignReview != 2 {
		t.Errorf("foreign PR 423 review actions = %d, want 2 (Approve, Request changes): %+v", foreignReview, foreignCard.Actions)
	}
	if foreignByTool["comment_pr"].Group != "conversation" || foreignByTool["merge_pr"].Group != "lifecycle" || foreignByTool["close_pr"].Group != "lifecycle" {
		t.Errorf("foreign PR 423 unexpected action groups: %+v", foreignCard.Actions)
	}

	// view_run
	runRes, err := c.CallTool(ctx, "view_run", map[string]any{"repo": "acme/backend", "run_id": 9821})
	if err != nil || runRes.IsError {
		t.Fatalf("view_run: res=%+v err=%v", runRes, err)
	}
	if err := plugin.ValidateViewForManifest(manifest, plugin.KindPipeline, runRes.StructuredContent); err != nil {
		t.Fatalf("ValidateViewForManifest run pipeline: %v", err)
	}
	var pipe struct {
		Subtitle string       `json:"subtitle"`
		Status   string       `json:"status"`
		Duration string       `json:"duration"`
		Actions  []cardAction `json:"actions"`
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
	if pipe.Subtitle != "feat/LMS-1234-pkce · 8f3c21a" {
		t.Errorf("view_run 9821 subtitle = %q, want branch · sha without repo", pipe.Subtitle)
	}
	for _, act := range pipe.Actions {
		if act.Group != "ci" {
			t.Errorf("view_run action %s group = %q, want ci", act.Tool, act.Group)
		}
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
		{"close_pr", map[string]any{"repo": "acme/backend", "number": 418}, "PATCH /repos/acme/backend/pulls/418"},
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
	var closeBody string
	for i, call := range fg.calls {
		gotPaths[i] = call.Method + " " + call.Path
		if call.Method == http.MethodPatch && call.Path == "/repos/acme/backend/pulls/418" {
			closeBody = call.Body
		}
	}
	for _, ac := range actionCalls {
		if !slices.Contains(gotPaths, ac.want) {
			t.Errorf("missing HTTP call %q in %v", ac.want, gotPaths)
		}
	}
	var closePayload struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(closeBody), &closePayload); err != nil || closePayload.State != "closed" {
		t.Fatalf("close_pr body = %q, want {\"state\":\"closed\"}", closeBody)
	}
}

func TestGitHubPluginClosePRCacheInvalidation(t *testing.T) {
	var gqlHits atomic.Int64
	var patchBody atomic.Value
	var patchPath atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			gqlHits.Add(1)
			reqBody, _ := io.ReadAll(r.Body)
			prs := []map[string]any{
				{
					"number":      418,
					"title":       "Close target",
					"isDraft":     false,
					"url":         "https://github.com/acme/backend/pull/418",
					"updatedAt":   "2026-12-19T10:15:00Z",
					"headRefName": "feat/close",
					"baseRefName": "main",
					"author":      map[string]any{"login": "dev"},
					"repository":  map[string]any{"nameWithOwner": "acme/backend"},
				},
			}
			data := map[string]any{
				"viewer": map[string]any{"login": "dev"},
				"r0": map[string]any{
					"nameWithOwner":    "acme/backend",
					"defaultBranchRef": map[string]any{"name": "main", "target": map[string]any{"committedDate": "2026-12-19T09:00:00Z"}},
				},
			}
			for k, v := range evalGraphQLSearchFields(reqBody, "dev", prs) {
				data[k] = v
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/acme/backend/pulls/418":
			raw, _ := io.ReadAll(r.Body)
			patchPath.Store(r.URL.Path)
			patchBody.Store(string(raw))
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "closed"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	c := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
		{ID: 1, Name: "backend", Path: "/srv/proj/backend", Remotes: map[string]string{"origin": "git@github.com:acme/backend.git"}},
	})
	ctx := context.Background()

	if res, err := c.CallTool(ctx, "view_chip", nil); err != nil || res.IsError {
		t.Fatalf("cold view_chip failed: res=%+v err=%v", res, err)
	}
	if res, err := c.CallTool(ctx, "view_prs", nil); err != nil || res.IsError {
		t.Fatalf("warm view_prs failed: res=%+v err=%v", res, err)
	}
	if got := gqlHits.Load(); got != 1 {
		t.Fatalf("expected 1 GraphQL call after cold view_chip + warm view_prs, got %d", got)
	}
	if res, err := c.CallTool(ctx, "view_prs", nil); err != nil || res.IsError {
		t.Fatalf("cached view_prs failed: res=%+v err=%v", res, err)
	}
	if got := gqlHits.Load(); got != 1 {
		t.Fatalf("cached view_prs hit network: got %d calls, want 1", got)
	}

	if res, err := c.CallTool(ctx, "close_pr", map[string]any{"repo": "acme/backend", "number": 418}); err != nil || res.IsError {
		t.Fatalf("close_pr failed: res=%+v err=%v", res, err)
	}
	gotPath, _ := patchPath.Load().(string)
	gotBody, _ := patchBody.Load().(string)
	var body struct {
		State string `json:"state"`
	}
	if gotPath != "/repos/acme/backend/pulls/418" || json.Unmarshal([]byte(gotBody), &body) != nil || body.State != "closed" {
		t.Fatalf("unexpected close_pr request: path=%q body=%q", gotPath, gotBody)
	}

	if res, err := c.CallTool(ctx, "view_chip", nil); err != nil || res.IsError {
		t.Fatalf("post-close view_chip failed: res=%+v err=%v", res, err)
	}
	if got := gqlHits.Load(); got != 2 {
		t.Fatalf("expected view_chip after close_pr to re-fetch network (2 total), got %d", got)
	}
	if res, err := c.CallTool(ctx, "view_prs", nil); err != nil || res.IsError {
		t.Fatalf("post-close view_prs failed: res=%+v err=%v", res, err)
	}
	if got := gqlHits.Load(); got != 2 {
		t.Fatalf("expected view_prs to share fresh snapshot after close_pr (2 total), got %d", got)
	}
}

func TestGitHubPluginMissingSecret(t *testing.T) {
	bin := sharedServerBin(t)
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
	var reqCount atomic.Int64
	var runsMu sync.Mutex
	var runsRepos []string
	var badPerPage atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := peakInFlight.Load()
			if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}

		for _, banned := range []string{"/jobs", "/contents/", "/comments", "/reviews"} {
			if strings.Contains(r.URL.Path, banned) {
				detailHit.Store(true)
			}
		}

		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-timer.C:
		case <-r.Context().Done():
			timer.Stop()
			return
		}

		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/graphql" {
			reqBody, _ := io.ReadAll(r.Body)
			prNodes := make([]map[string]any, 0, 7)
			data := map[string]any{
				"viewer": map[string]any{"login": "dev"},
			}
			var errs []map[string]any
			for i := 1; i <= 7; i++ {
				repo := fmt.Sprintf("acme/repo-%d", i)
				prNodes = append(prNodes, map[string]any{
					"number":      1,
					"title":       "PR in " + repo,
					"isDraft":     false,
					"url":         "https://github.com/" + repo + "/pull/1",
					"updatedAt":   "2026-12-19T10:00:00Z",
					"headRefName": "feat/one",
					"baseRefName": "main",
					"author":      map[string]any{"login": "dev"},
					"repository":  map[string]any{"nameWithOwner": repo},
					"commits": map[string]any{
						"nodes": []map[string]any{
							{
								"commit": map[string]any{
									"committedDate": recentRFC3339(20 * time.Minute),
									"statusCheckRollup": map[string]any{
										"state": "FAILURE",
										"contexts": map[string]any{
											"nodes": []map[string]any{
												{
													"__typename":  "CheckRun",
													"name":        "CI",
													"status":      "COMPLETED",
													"conclusion":  "FAILURE",
													"completedAt": recentRFC3339(20 * time.Minute),
													"checkSuite": map[string]any{
														"workflowRun": map[string]any{
															"databaseId": int64(100 + i),
															"workflow":   map[string]any{"databaseId": 10, "name": "CI"},
														},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				})
				data[fmt.Sprintf("r%d", i-1)] = map[string]any{
					"nameWithOwner": repo,
					"defaultBranchRef": map[string]any{
						"name": "main",
						"target": map[string]any{
							"committedDate":     "2026-12-19T09:00:00Z",
							"author":            map[string]any{"user": map[string]any{"login": "other"}},
							"statusCheckRollup": map[string]any{"state": "SUCCESS", "contexts": map[string]any{"nodes": []map[string]any{}}},
						},
					},
				}
			}
			for k, v := range evalGraphQLSearchFields(reqBody, "dev", prNodes) {
				data[k] = v
			}
			data["r7"] = nil
			errs = append(errs, map[string]any{"message": "Could not resolve to a Repository", "path": []any{"r7"}})
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "errors": errs})
			return
		}
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/rerun") {
			_ = json.NewEncoder(w).Encode(map[string]any{})
			return
		}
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
		case parts[2] == "actions":
			if r.URL.Query().Get("per_page") != "10" {
				badPerPage.Store(true)
			}
			runsMu.Lock()
			runsRepos = append(runsRepos, repo)
			runsMu.Unlock()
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

	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	ctx := context.Background()

	callTimed := func(c *plugin.Client, tool, kind string, budget time.Duration) *plugin.ToolCallResult {
		t.Helper()
		start := time.Now()
		res, err := c.CallTool(ctx, tool, nil)
		elapsed := time.Since(start)
		t.Logf("%s took %v (reqs=%d peakInFlight=%d)", tool, elapsed.Round(time.Millisecond), reqCount.Load(), peakInFlight.Load())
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
		if elapsed >= budget {
			t.Fatalf("%s took %v, want < %v", tool, elapsed, budget)
		}
		return res
	}

	checkListClean := func(name string, raw json.RawMessage) {
		t.Helper()
		var body struct {
			Items []struct {
				ID    string `json:"id"`
				Group string `json:"group"`
			} `json:"items"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 7 {
			t.Fatalf("%s got %d items (want 7 healthy, no inaccessible rows): %+v", name, len(body.Items), body.Items)
		}
		for _, it := range body.Items {
			if strings.HasPrefix(it.ID, "error:") || it.Group == "No access" || it.Group == "Unavailable" {
				t.Fatalf("%s unexpectedly included unavailable row %+v", name, it)
			}
		}
	}

	// Cold view_prs must use exactly 1 GraphQL request (depth 1 -> 350ms budget); repeat hits TTL cache.
	cPRs := startWithContext(t, pluginDir, srv.URL, projects)
	before := reqCount.Load()
	checkListClean("view_prs (cold)", callTimed(cPRs, "view_prs", plugin.KindList, 350*time.Millisecond).StructuredContent)
	if got := reqCount.Load() - before; got != 1 {
		t.Fatalf("cold view_prs made %d HTTP requests, want 1", got)
	}
	before = reqCount.Load()
	checkListClean("view_prs (cached)", callTimed(cPRs, "view_prs", plugin.KindList, 250*time.Millisecond).StructuredContent)
	if got := reqCount.Load() - before; got != 0 {
		t.Fatalf("cached view_prs made %d HTTP requests, want 0", got)
	}

	// Cold view_chip must use exactly 1 GraphQL request (depth 1 -> 350ms budget); repeat hits TTL cache.
	c := startWithContext(t, pluginDir, srv.URL, projects)
	before = reqCount.Load()
	chipRes := callTimed(c, "view_chip", plugin.KindChip, 350*time.Millisecond)
	if got := reqCount.Load() - before; got != 1 {
		t.Fatalf("cold view_chip made %d HTTP requests, want 1", got)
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
	if len(chip.Segments) != 2 {
		t.Fatalf("expected 2 chip segments without unavailable !N badge, got %+v", chip)
	}
	if chip.Segments[0].Value != "7" || chip.Segments[1].Value != "7" || chip.Segments[1].Tone != "bad" {
		t.Fatalf("expected counts from 7 healthy repos with bad CI tone, got %+v", chip)
	}
	before = reqCount.Load()
	callTimed(c, "view_chip", plugin.KindChip, 250*time.Millisecond)
	if got := reqCount.Load() - before; got != 0 {
		t.Fatalf("cached view_chip made %d HTTP requests, want 0", got)
	}

	// Warm view_prs reuses snapshot from view_chip with 0 HTTP requests.
	before = reqCount.Load()
	checkListClean("view_prs (shared snapshot)", callTimed(c, "view_prs", plugin.KindList, 250*time.Millisecond).StructuredContent)
	if got := reqCount.Load() - before; got != 0 {
		t.Fatalf("view_prs after view_chip made %d HTTP requests, want 0", got)
	}

	// view_runs on 8 repos: per_page=10 (depth 2 -> 350ms budget), cached repeat 0 requests.
	checkListClean("view_runs (cold)", callTimed(c, "view_runs", plugin.KindList, 350*time.Millisecond).StructuredContent)
	if badPerPage.Load() {
		t.Fatal("view_runs did not use per_page=10")
	}
	before = reqCount.Load()
	checkListClean("view_runs (cached)", callTimed(c, "view_runs", plugin.KindList, 250*time.Millisecond).StructuredContent)
	if got := reqCount.Load() - before; got != 0 {
		t.Fatalf("cached view_runs made %d HTTP requests, want 0", got)
	}

	// Mutating action invalidates only the affected repo's runs cache and aggregate views.
	runsMu.Lock()
	runsRepos = nil
	runsMu.Unlock()
	if res, err := c.CallTool(ctx, "rerun_ci", map[string]any{"repo": "acme/repo-1", "run_id": 100}); err != nil || res.IsError {
		t.Fatalf("rerun_ci failed: res=%+v err=%v", res, err)
	}
	checkListClean("view_runs (after rerun_ci)", callTimed(c, "view_runs", plugin.KindList, 350*time.Millisecond).StructuredContent)
	runsMu.Lock()
	gotInvalidated := slices.Clone(runsRepos)
	runsMu.Unlock()
	if !slices.Contains(gotInvalidated, "acme/repo-1") || slices.Contains(gotInvalidated, "acme/repo-2") {
		t.Fatalf("expected rerun_ci on acme/repo-1 to re-fetch repo-1 while keeping repo-2 cached, got %v", gotInvalidated)
	}

	evRes := callTimed(c, "poll_events", plugin.KindEvents, 550*time.Millisecond)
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
		if r.URL.Path == "/graphql" {
			if st := int(userStatus.Load()); st != http.StatusOK {
				http.Error(w, `{"message":"Bad credentials"}`, st)
				return
			}
			reqBody, _ := io.ReadAll(r.Body)
			var body struct {
				Variables map[string]string `json:"variables"`
			}
			_ = json.Unmarshal(reqBody, &body)
			data := map[string]any{
				"viewer": map[string]any{"login": "dev"},
			}
			for k, v := range evalGraphQLSearchFields(reqBody, "dev", nil) {
				data[k] = v
			}
			var errs []map[string]any
			for i := 0; i < 4; i++ {
				owner, ok := body.Variables[fmt.Sprintf("o%d", i)]
				if !ok {
					break
				}
				name := body.Variables[fmt.Sprintf("n%d", i)]
				alias := fmt.Sprintf("r%d", i)
				if name == "ok" {
					data[alias] = map[string]any{
						"nameWithOwner": owner + "/" + name,
						"defaultBranchRef": map[string]any{
							"name":   "main",
							"target": map[string]any{"committedDate": "2026-12-19T09:00:00Z"},
						},
					}
					continue
				}
				data[alias] = nil
				errs = append(errs, map[string]any{"message": "unavailable", "path": []any{alias}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "errors": errs})
			return
		}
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

	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)

	ctx := context.Background()
	tools := []string{"view_chip", "view_prs", "view_runs", "poll_events"}

	// /user or /graphql 401 fails every view and poll.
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

	// Mixed 200 / 403 / 502 keeps healthy repo and silently skips failing repos in chip, lists, and poll.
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
	chipRes, err := cMixed.CallTool(ctx, "view_chip", nil)
	if err != nil {
		t.Fatal(err)
	}
	var chipBody struct {
		Tone     string `json:"tone"`
		Segments []struct {
			Icon  string `json:"icon"`
			Value string `json:"value"`
			Tone  string `json:"tone"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(chipRes.StructuredContent, &chipBody); err != nil {
		t.Fatal(err)
	}
	if len(chipBody.Segments) != 2 || chipBody.Segments[0].Value != "0" || chipBody.Segments[1].Value != "0" || chipBody.Tone != "idle" {
		t.Fatalf("expected clean 2-segment idle chip for mixed repos, got %+v", chipBody)
	}
	for _, listTool := range []string{"view_prs", "view_runs"} {
		res, err := cMixed.CallTool(ctx, listTool, nil)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Items []struct {
				ID    string `json:"id"`
				Group string `json:"group"`
			} `json:"items"`
		}
		if err := json.Unmarshal(res.StructuredContent, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 0 {
			t.Fatalf("mixed %s: expected 0 items (no error rows), got %+v", listTool, body.Items)
		}
	}
}

func TestGitHubPluginChipCISegment(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)

	runServer := func(t *testing.T, runs []map[string]any) *plugin.Client {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/graphql":
				reqBody, _ := io.ReadAll(r.Body)
				var prs []map[string]any
				seenBranch := map[string][]map[string]any{}
				for _, run := range runs {
					branch := run["head_branch"].(string)
					status := strings.ToUpper(run["status"].(string))
					concl := strings.ToUpper(run["conclusion"].(string))
					node := map[string]any{
						"__typename":  "CheckRun",
						"name":        run["name"],
						"status":      status,
						"conclusion":  concl,
						"completedAt": run["created_at"],
						"checkSuite": map[string]any{
							"workflowRun": map[string]any{
								"databaseId": run["id"],
								"workflow":   map[string]any{"databaseId": run["workflow_id"], "name": run["name"]},
							},
						},
					}
					seenBranch[branch] = append(seenBranch[branch], node)
				}
				prNum := 1
				for branch, nodes := range seenBranch {
					prs = append(prs, map[string]any{
						"number":      prNum,
						"title":       "PR " + branch,
						"url":         "https://github.com/acme/app/pull/1",
						"updatedAt":   "2026-12-19T12:00:00Z",
						"headRefName": branch,
						"baseRefName": "main",
						"author":      map[string]any{"login": "dev"},
						"repository":  map[string]any{"nameWithOwner": "acme/app"},
						"commits": map[string]any{
							"nodes": []map[string]any{
								{
									"commit": map[string]any{
										"committedDate": "2026-12-19T12:00:00Z",
										"statusCheckRollup": map[string]any{
											"contexts": map[string]any{"nodes": nodes},
										},
									},
								},
							},
						},
					})
					prNum++
				}
				data := map[string]any{
					"viewer": map[string]any{"login": "dev"},
					"r0": map[string]any{
						"nameWithOwner":    "acme/app",
						"defaultBranchRef": map[string]any{"name": "main", "target": map[string]any{"committedDate": "2026-12-19T09:00:00Z"}},
					},
				}
				for k, v := range evalGraphQLSearchFields(reqBody, "dev", prs) {
					data[k] = v
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			case r.URL.Path == "/repos/acme/app/actions/runs":
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs})
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
			{ID: 1, Name: "app", Path: "/srv/proj/app", Remotes: map[string]string{"origin": "git@github.com:acme/app.git"}},
		})
	}

	callChip := func(t *testing.T, c *plugin.Client) (value, tone, view string) {
		t.Helper()
		res, err := c.CallTool(context.Background(), "view_chip", nil)
		if err != nil || res.IsError {
			t.Fatalf("view_chip: res=%+v err=%v", res, err)
		}
		if err := plugin.ValidateView(plugin.KindChip, res.StructuredContent); err != nil {
			t.Fatalf("ValidateView chip: %v", err)
		}
		var chip struct {
			Segments []struct {
				Icon  string `json:"icon"`
				Value string `json:"value"`
				Tone  string `json:"tone"`
				View  string `json:"view"`
			} `json:"segments"`
		}
		if err := json.Unmarshal(res.StructuredContent, &chip); err != nil {
			t.Fatal(err)
		}
		if len(chip.Segments) != 2 || chip.Segments[1].Icon != "ci" {
			t.Fatalf("unexpected chip segments: %+v", chip.Segments)
		}
		return chip.Segments[1].Value, chip.Segments[1].Tone, chip.Segments[1].View
	}

	makeRun := func(id, wfID int64, wfName, branch, status, conclusion, createdAt string) map[string]any {
		return map[string]any{
			"id":          id,
			"workflow_id": wfID,
			"name":        wfName,
			"head_branch": branch,
			"head_sha":    "abcdef123456",
			"status":      status,
			"conclusion":  conclusion,
			"created_at":  createdAt,
			"updated_at":  createdAt,
			"actor":       map[string]any{"login": "dev"},
		}
	}

	t.Run("failed then green yields 0 idle and keeps runs history", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makeRun(2, 10, "CI", "main", "completed", "success", recentRFC3339(1*time.Hour)),
			makeRun(1, 10, "CI", "main", "completed", "failure", recentRFC3339(2*time.Hour)),
		})
		val, tone, view := callChip(t, c)
		if val != "0" || tone != "idle" || view != "runs" {
			t.Fatalf("got CI segment (%q, %q, %q), want (0, idle, runs)", val, tone, view)
		}
		runsRes, err := c.CallTool(context.Background(), "view_runs", nil)
		if err != nil || runsRes.IsError {
			t.Fatalf("view_runs: res=%+v err=%v", runsRes, err)
		}
		var body struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(runsRes.StructuredContent, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 2 {
			t.Fatalf("view_runs lost historical runs: got %d, want 2", len(body.Items))
		}
	})

	t.Run("latest failed counts per workflow-branch with bad tone", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makeRun(101, 10, "CI", "main", "completed", "failure", recentRFC3339(1*time.Hour)),
			makeRun(100, 10, "CI", "main", "completed", "failure", recentRFC3339(2*time.Hour)),
			makeRun(102, 20, "Deploy", "main", "completed", "failure", recentRFC3339(90*time.Minute)),
			makeRun(104, 10, "CI", "feat/a", "completed", "success", recentRFC3339(50*time.Minute)),
			makeRun(103, 10, "CI", "feat/a", "completed", "failure", recentRFC3339(3*time.Hour)),
		})
		val, tone, view := callChip(t, c)
		if val != "2" || tone != "bad" || view != "runs" {
			t.Fatalf("got CI segment (%q, %q, %q), want (2, bad, runs)", val, tone, view)
		}
	})

	t.Run("active runs without current failures use idle tone", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makeRun(202, 10, "CI", "main", "completed", "success", recentRFC3339(1*time.Hour)),
			makeRun(201, 10, "CI", "main", "completed", "failure", recentRFC3339(2*time.Hour)),
			makeRun(203, 10, "CI", "feat/live", "in_progress", "", recentRFC3339(55*time.Minute)),
			makeRun(204, 20, "Deploy", "feat/queue", "queued", "", recentRFC3339(54*time.Minute)),
		})
		val, tone, view := callChip(t, c)
		if val != "2" || tone != "idle" || view != "runs" {
			t.Fatalf("got CI segment (%q, %q, %q), want (2, idle, runs)", val, tone, view)
		}
	})

	t.Run("latest failed plus active combines count with bad tone", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makeRun(301, 10, "CI", "main", "completed", "failure", recentRFC3339(1*time.Hour)),
			makeRun(302, 20, "Deploy", "feat/live", "in_progress", "", recentRFC3339(55*time.Minute)),
			makeRun(303, 30, "Lint", "feat/retry", "in_progress", "", recentRFC3339(50*time.Minute)),
			makeRun(300, 30, "Lint", "feat/retry", "completed", "failure", recentRFC3339(2*time.Hour)),
		})
		val, tone, view := callChip(t, c)
		if val != "3" || tone != "bad" || view != "runs" {
			t.Fatalf("got CI segment (%q, %q, %q), want (3, bad, runs)", val, tone, view)
		}
	})

	t.Run("stale failure older than 7 days yields 0 idle and keeps runs history", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makeRun(401, 10, "CI", "main", "completed", "failure", recentRFC3339(8*24*time.Hour)),
		})
		val, tone, view := callChip(t, c)
		if val != "0" || tone != "idle" || view != "runs" {
			t.Fatalf("got CI segment (%q, %q, %q), want (0, idle, runs)", val, tone, view)
		}
		runsRes, err := c.CallTool(context.Background(), "view_runs", nil)
		if err != nil || runsRes.IsError {
			t.Fatalf("view_runs: res=%+v err=%v", runsRes, err)
		}
		var body struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(runsRes.StructuredContent, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 1 {
			t.Fatalf("view_runs lost stale historical run: got %d, want 1", len(body.Items))
		}
	})
}

func TestGitHubClientETag304(t *testing.T) {
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvSecretsDir, secretsDir)

	var hits, notModified atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"v1"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"workflow_runs": []map[string]any{{"id": 42, "name": "CI", "head_branch": "main", "status": "completed", "conclusion": "success"}},
		})
	}))
	defer srv.Close()
	t.Setenv(envAPIBase, srv.URL)

	cli := newGHClient()
	ctx := context.Background()
	r1, err := cli.ListWorkflowRuns(ctx, "acme", "app", runQuery{}, 10)
	if err != nil || len(r1) != 1 || r1[0].ID != 42 {
		t.Fatalf("first fetch failed: %+v err=%v", r1, err)
	}
	r2, err := cli.ListWorkflowRuns(ctx, "acme", "app", runQuery{}, 10)
	if err != nil || len(r2) != 1 || r2[0].ID != 42 {
		t.Fatalf("304 fetch failed: %+v err=%v", r2, err)
	}
	if notModified.Load() != 1 {
		t.Fatalf("expected 1 conditional 304 response, got %d", notModified.Load())
	}
	cli.InvalidateRepo("acme/app")
	if _, err := cli.ListWorkflowRuns(ctx, "acme", "app", runQuery{}, 10); err != nil {
		t.Fatal(err)
	}
	if notModified.Load() != 1 || hits.Load() != 3 {
		t.Fatalf("expected ETag cleared after InvalidateRepo (hits=3, notModified=1), got hits=%d notModified=%d", hits.Load(), notModified.Load())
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

	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)

	t.Run("two pages redirect canonical name own and foreign 404", func(t *testing.T) {
		var pages []string
		var authMissing atomic.Bool
		var mu sync.Mutex
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer test-token" {
				authMissing.Store(true)
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/user":
				_ = json.NewEncoder(w).Encode(map[string]any{"login": "acme"})
			case "/user/repos":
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
						{"full_name": "acme/new-blog", "private": true, "owner": map[string]any{"login": "acme"}},
					})
				default:
					_ = json.NewEncoder(w).Encode([]map[string]any{})
				}
			case "/repos/acme/old-blog":
				http.Redirect(w, r, "/repos/acme/new-blog", http.StatusMovedPermanently)
			case "/repos/acme/new-blog":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"full_name": "acme/new-blog",
					"private":   true,
					"owner":     map[string]any{"login": "acme"},
				})
			case "/repos/acme/moved-direct":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"full_name": "acme/moved-canon",
					"private":   false,
					"owner":     map[string]any{"login": "acme"},
				})
			case "/repos/acme/missing-own", "/repos/other-org/no-access":
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
			{ID: 1, Name: "backend", Path: "/srv/proj/backend", Remotes: map[string]string{"origin": "git@github.com:acme/backend.git"}},
			{ID: 2, Name: "blog", Path: "/srv/proj/blog", Remotes: map[string]string{"origin": "git@github.com:acme/old-blog.git"}},
			{ID: 3, Name: "moved", Path: "/srv/proj/moved", Remotes: map[string]string{"origin": "git@github.com:acme/moved-direct.git"}},
			{ID: 4, Name: "deleted", Path: "/srv/proj/deleted", Remotes: map[string]string{"origin": "git@github.com:acme/missing-own.git"}},
			{ID: 5, Name: "external", Path: "/srv/proj/external", Remotes: map[string]string{"origin": "git@github.com:other-org/no-access.git"}},
		})
		res, err := c.CallTool(context.Background(), "list_repos", nil)
		if err != nil || res.IsError {
			t.Fatalf("list_repos: res=%+v err=%v", res, err)
		}
		if authMissing.Load() {
			t.Fatal("fake GitHub received request (or redirect target) without valid Bearer token")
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
		if len(body.Options) != 7 {
			t.Fatalf("got %d options (want 4 unique token repos + 1 resolved extra + 2 unavailable): %+v", len(body.Options), body.Options)
		}
		be := byVal["acme/backend"]
		if !be.Suggested || be.Unavailable || be.Group != "acme" || !strings.Contains(be.Hint, "private") || !strings.Contains(be.Hint, "project backend") {
			t.Fatalf("unexpected acme/backend option: %+v", be)
		}
		if _, hasOld := byVal["acme/old-blog"]; hasOld {
			t.Fatalf("redirected remote acme/old-blog should merge into acme/new-blog, got %+v", body.Options)
		}
		nb := byVal["acme/new-blog"]
		if !nb.Suggested || nb.Unavailable || !strings.Contains(nb.Hint, "project blog") || !strings.Contains(nb.Hint, "renamed from acme/old-blog") {
			t.Fatalf("unexpected redirected acme/new-blog option: %+v", nb)
		}
		mv := byVal["acme/moved-canon"]
		if !mv.Suggested || mv.Unavailable || !strings.Contains(mv.Hint, "project moved") || !strings.Contains(mv.Hint, "renamed from acme/moved-direct") {
			t.Fatalf("unexpected direct-200 canonical option: %+v", mv)
		}
		ownMissing := byVal["acme/missing-own"]
		if !ownMissing.Unavailable || !ownMissing.Suggested || ownMissing.Hint != "not found — renamed or deleted" {
			t.Fatalf("unexpected own 404 option: %+v", ownMissing)
		}
		un := byVal["other-org/no-access"]
		if !un.Unavailable || !un.Suggested || un.Group != "other-org" || !strings.Contains(un.Hint, "token has no access") {
			t.Fatalf("unexpected foreign 404 option: %+v", un)
		}
		if !strings.Contains(body.Note, "4 repositories visible") {
			t.Fatalf("unexpected note: %q", body.Note)
		}
	})

	t.Run("missing remote probes run concurrently capped at 4", func(t *testing.T) {
		var inFlight, peakInFlight atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/user" {
				_ = json.NewEncoder(w).Encode(map[string]any{"login": "acme"})
				return
			}
			if r.URL.Path == "/user/repos" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			if strings.HasPrefix(r.URL.Path, "/repos/") {
				cur := inFlight.Add(1)
				defer inFlight.Add(-1)
				for {
					prev := peakInFlight.Load()
					if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(150 * time.Millisecond)
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		projects := make([]action.PluginProjectInfo, 0, 6)
		for i := 1; i <= 6; i++ {
			name := fmt.Sprintf("miss-%d", i)
			projects = append(projects, action.PluginProjectInfo{
				ID:      i,
				Name:    name,
				Path:    "/srv/proj/" + name,
				Remotes: map[string]string{"origin": "git@github.com:other-org/" + name + ".git"},
			})
		}
		c := startWithContext(t, pluginDir, srv.URL, projects)
		start := time.Now()
		res, err := c.CallTool(context.Background(), "list_repos", nil)
		elapsed := time.Since(start)
		if err != nil || res.IsError {
			t.Fatalf("list_repos probes: res=%+v err=%v", res, err)
		}
		validateOptionsSchema(t, optSchema, res.StructuredContent)
		if peak := peakInFlight.Load(); peak < 2 || peak > 4 {
			t.Fatalf("probe peakInFlight = %d, want between 2 and 4", peak)
		}
		if elapsed >= 1300*time.Millisecond {
			t.Fatalf("6 missing remote probes took %v, want < 1.3s", elapsed)
		}
	})

	t.Run("cap at 1000 unique options", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/user" {
				_ = json.NewEncoder(w).Encode(map[string]any{"login": "acme"})
				return
			}
			if r.URL.Path == "/repos/other-org/no-access" {
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
				return
			}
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
				Hint        string `json:"hint"`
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
			if opt.Value == "other-org/no-access" && opt.Unavailable && strings.Contains(opt.Hint, "token has no access") {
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

// evalLegacyPRSearch mirrors GitHub legacy search(type: ISSUE): OR and
// parentheses return 0 nodes, multiple repo: qualifiers form a union, and
// author:/review-requested: match the viewer when given @me.
func evalLegacyPRSearch(query, viewer string, prs []map[string]any) []map[string]any {
	empty := []map[string]any{}
	if strings.TrimSpace(query) == "" || strings.ContainsAny(query, "()") {
		return empty
	}
	wantAuthor := ""
	wantReviewer := ""
	repos := make(map[string]bool)
	for _, tok := range strings.Fields(query) {
		if strings.EqualFold(tok, "OR") {
			return empty
		}
		switch {
		case tok == "is:pr", tok == "is:open":
		case tok == "author:@me":
			wantAuthor = viewer
		case strings.HasPrefix(tok, "author:"):
			wantAuthor = strings.TrimPrefix(tok, "author:")
		case tok == "review-requested:@me":
			wantReviewer = viewer
		case strings.HasPrefix(tok, "review-requested:"):
			wantReviewer = strings.TrimPrefix(tok, "review-requested:")
		case strings.HasPrefix(tok, "repo:"):
			repo := strings.ToLower(strings.TrimPrefix(tok, "repo:"))
			if repo == "" {
				return empty
			}
			repos[repo] = true
		default:
			return empty
		}
	}
	out := make([]map[string]any, 0, len(prs))
	for _, pr := range prs {
		if len(repos) > 0 {
			repoMap, _ := pr["repository"].(map[string]any)
			repoName, _ := repoMap["nameWithOwner"].(string)
			if !repos[strings.ToLower(repoName)] {
				continue
			}
		}
		if wantAuthor != "" {
			authorMap, _ := pr["author"].(map[string]any)
			login, _ := authorMap["login"].(string)
			if !strings.EqualFold(login, wantAuthor) {
				continue
			}
		}
		if wantReviewer != "" {
			rrMap, _ := pr["reviewRequests"].(map[string]any)
			nodes, _ := rrMap["nodes"].([]map[string]any)
			matched := false
			for _, n := range nodes {
				revMap, _ := n["requestedReviewer"].(map[string]any)
				login, _ := revMap["login"].(string)
				if strings.EqualFold(login, wantReviewer) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, pr)
	}
	return out
}

func evalGraphQLSearchFields(reqBody []byte, viewer string, prs []map[string]any) map[string]any {
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.Unmarshal(reqBody, &req)
	fields := make(map[string]any)
	if strings.Contains(req.Query, "mine:") {
		if q, ok := req.Variables["qMine"].(string); ok {
			fields["mine"] = map[string]any{"nodes": evalLegacyPRSearch(q, viewer, prs)}
		}
	}
	if strings.Contains(req.Query, "review:") {
		if q, ok := req.Variables["qReview"].(string); ok {
			fields["review"] = map[string]any{"nodes": evalLegacyPRSearch(q, viewer, prs)}
		}
	}
	if q, ok := req.Variables["q"].(string); ok {
		fields["search"] = map[string]any{"nodes": evalLegacyPRSearch(q, viewer, prs)}
	}
	return fields
}

func TestGitHubPluginDualAliasPRSearch(t *testing.T) {
	makePR := func(repo string, num int, title, author string, reviewers ...string) map[string]any {
		rrNodes := make([]map[string]any, 0, len(reviewers))
		for _, rev := range reviewers {
			rrNodes = append(rrNodes, map[string]any{
				"requestedReviewer": map[string]any{"login": rev},
			})
		}
		return map[string]any{
			"number":         num,
			"title":          title,
			"isDraft":        false,
			"url":            fmt.Sprintf("https://github.com/%s/pull/%d", repo, num),
			"updatedAt":      "2026-12-19T12:00:00Z",
			"headRefName":    fmt.Sprintf("feat/pr-%d", num),
			"baseRefName":    "main",
			"author":         map[string]any{"login": author},
			"repository":     map[string]any{"nameWithOwner": repo},
			"reviewRequests": map[string]any{"nodes": rrNodes},
		}
	}

	fixtures := []map[string]any{
		makePR("acme/alpha", 10, "Authored only", "dev"),
		makePR("acme/beta", 20, "Review requested only", "teammate", "dev"),
		makePR("acme/alpha", 30, "Authored and review requested", "dev", "dev"),
		makePR("acme/alpha", 40, "Unrelated PR", "other", "other"),
		makePR("other/untracked", 50, "Outside contour repos", "dev"),
	}

	t.Run("view_prs merges mine and review aliases in one request", func(t *testing.T) {
		var mu sync.Mutex
		var reqCount int
		var gotQuery string
		var gotVars map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method != http.MethodPost || r.URL.Path != "/graphql" {
				http.NotFound(w, r)
				return
			}
			reqBody, _ := io.ReadAll(r.Body)
			var req struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			_ = json.Unmarshal(reqBody, &req)
			mu.Lock()
			reqCount++
			gotQuery = req.Query
			gotVars = req.Variables
			mu.Unlock()

			data := map[string]any{
				"viewer": map[string]any{"login": "dev"},
				"r0": map[string]any{
					"nameWithOwner":    "acme/alpha",
					"defaultBranchRef": map[string]any{"name": "main", "target": map[string]any{"committedDate": "2026-12-19T09:00:00Z"}},
				},
				"r1": map[string]any{
					"nameWithOwner":    "acme/beta",
					"defaultBranchRef": map[string]any{"name": "main", "target": map[string]any{"committedDate": "2026-12-19T09:00:00Z"}},
				},
			}
			for k, v := range evalGraphQLSearchFields(reqBody, "dev", fixtures) {
				data[k] = v
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}))
		defer srv.Close()

		bin := sharedServerBin(t)
		pluginDir := copyPluginDir(t, bin)

		c := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
			{ID: 1, Name: "alpha", Path: "/srv/proj/alpha", Remotes: map[string]string{"origin": "git@github.com:acme/alpha.git"}},
			{ID: 2, Name: "beta", Path: "/srv/proj/beta", Remotes: map[string]string{"origin": "git@github.com:acme/beta.git"}},
		})
		res, err := c.CallTool(context.Background(), "view_prs", nil)
		if err != nil || res.IsError {
			t.Fatalf("view_prs: res=%+v err=%v", res, err)
		}
		if err := plugin.ValidateView(plugin.KindList, res.StructuredContent); err != nil {
			t.Fatalf("ValidateView prs: %v", err)
		}

		var body struct {
			Items []struct {
				ID    string `json:"id"`
				Group string `json:"group"`
			} `json:"items"`
		}
		if err := json.Unmarshal(res.StructuredContent, &body); err != nil {
			t.Fatal(err)
		}
		gotGroups := make(map[string]string, len(body.Items))
		for _, it := range body.Items {
			if _, dup := gotGroups[it.ID]; dup {
				t.Fatalf("duplicate PR item %q in %+v", it.ID, body.Items)
			}
			gotGroups[it.ID] = it.Group
		}
		wantGroups := map[string]string{
			"acme/alpha#10": "Mine",
			"acme/beta#20":  "Review requested",
			"acme/alpha#30": "Mine",
		}
		if len(body.Items) != len(wantGroups) {
			t.Fatalf("got %d items %+v, want %d (%+v)", len(body.Items), body.Items, len(wantGroups), wantGroups)
		}
		for id, wantGroup := range wantGroups {
			if gotGroups[id] != wantGroup {
				t.Errorf("PR %s group = %q, want %q", id, gotGroups[id], wantGroup)
			}
		}

		mu.Lock()
		count := reqCount
		qText := gotQuery
		vars := gotVars
		mu.Unlock()
		if count != 1 {
			t.Fatalf("view_prs sent %d HTTP requests, want 1", count)
		}
		if !strings.Contains(qText, "mine:") || !strings.Contains(qText, "review:") || !strings.Contains(qText, "fragment ") {
			t.Fatalf("expected dual search aliases with shared fragment, got query:\n%s", qText)
		}
		for _, varName := range []string{"qMine", "qReview"} {
			val, ok := vars[varName].(string)
			if !ok || val == "" {
				t.Fatalf("missing GraphQL variable %s in %+v", varName, vars)
			}
			if strings.ContainsAny(val, "()") {
				t.Fatalf("variable %s must not contain parentheses: %q", varName, val)
			}
			for _, tok := range strings.Fields(val) {
				if strings.EqualFold(tok, "OR") {
					t.Fatalf("variable %s must not contain OR: %q", varName, val)
				}
			}
		}
	})

	t.Run("legacy search parser rejects OR and parens", func(t *testing.T) {
		for _, bad := range []string{
			"is:pr is:open (author:@me OR review-requested:@me) repo:acme/alpha",
			"is:pr is:open author:@me OR review-requested:@me",
		} {
			if got := evalLegacyPRSearch(bad, "dev", fixtures); len(got) != 0 {
				t.Fatalf("evalLegacyPRSearch(%q) returned %d nodes, want 0", bad, len(got))
			}
		}
		matched := evalLegacyPRSearch("is:pr is:open author:@me repo:acme/alpha repo:acme/beta", "dev", fixtures)
		if len(matched) != 2 {
			t.Fatalf("repo union matched %d PRs, want 2 (alpha#10, alpha#30)", len(matched))
		}
	})

	t.Run("256-char fallback applies independently to mine and review", func(t *testing.T) {
		longRepo := "org/" + strings.Repeat("a", 218)
		repos := []string{longRepo}
		mine, _, _ := buildPRSearchQuery("author:@me", nil, repos, "")
		review, _, _ := buildPRSearchQuery("review-requested:@me", nil, repos, "")
		wantMine := "is:pr is:open author:@me repo:" + longRepo
		wantReview := "is:pr is:open review-requested:@me"
		if len(wantMine) > 256 || len(wantReview+" repo:"+longRepo) <= 256 {
			t.Fatalf("test fixture lengths out of bracket: mine=%d reviewWithRepo=%d", len(wantMine), len(wantReview+" repo:"+longRepo))
		}
		if mine != wantMine {
			t.Fatalf("mine query = %q (len %d), want %q", mine, len(mine), wantMine)
		}
		if review != wantReview {
			t.Fatalf("review query = %q, want fallback %q", review, wantReview)
		}
	})
}

func TestGitHubPluginCIActionsAndFormatting(t *testing.T) {
	type runFixture struct {
		id         int64
		prNumber   int
		prTitle    string
		branch     string
		sha        string
		status     string
		conclusion string
	}
	fixtures := []runFixture{
		{id: 1, prNumber: 11, prTitle: "Green PR", branch: "feat/green", sha: "1111111abcdef", status: "completed", conclusion: "success"},
		{id: 2, prNumber: 12, prTitle: "Running PR", branch: "feat/running", sha: "2222222abcdef", status: "in_progress", conclusion: ""},
		{id: 3, prNumber: 13, prTitle: "Cancelled PR", branch: "feat/cancelled", sha: "3333333abcdef", status: "completed", conclusion: "cancelled"},
		{id: 4, prNumber: 14, prTitle: "Timed out PR", branch: "feat/timeout", sha: "4444444abcdef", status: "completed", conclusion: "timed_out"},
	}
	byID := map[int64]runFixture{}
	byBranch := map[string]runFixture{}
	byPR := map[int]runFixture{}
	for _, f := range fixtures {
		byID[f.id] = f
		byBranch[f.branch] = f
		byPR[f.prNumber] = f
	}

	makeRunJSON := func(f runFixture) map[string]any {
		return map[string]any{
			"id":            f.id,
			"name":          "CI",
			"display_title": f.prTitle + " run",
			"head_branch":   f.branch,
			"head_sha":      f.sha,
			"path":          ".github/workflows/ci.yml",
			"status":        f.status,
			"conclusion":    f.conclusion,
			"run_attempt":   1,
			"html_url":      fmt.Sprintf("https://github.com/acme/app/actions/runs/%d", f.id),
			"updated_at":    fmt.Sprintf("2026-12-20T10:%02d:00Z", f.id),
			"actor":         map[string]any{"login": "dev"},
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"login": "dev"})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			reqBody, _ := io.ReadAll(r.Body)
			if strings.Contains(string(reqBody), "reviewThreads") {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
				return
			}
			prs := make([]map[string]any, 0, len(fixtures))
			for _, f := range fixtures {
				prs = append(prs, map[string]any{
					"number":      f.prNumber,
					"title":       f.prTitle,
					"isDraft":     false,
					"url":         fmt.Sprintf("https://github.com/acme/app/pull/%d", f.prNumber),
					"updatedAt":   fmt.Sprintf("2026-12-20T10:%02d:00Z", f.prNumber),
					"headRefName": f.branch,
					"baseRefName": "main",
					"author":      map[string]any{"login": "dev"},
					"repository":  map[string]any{"nameWithOwner": "acme/app"},
				})
			}
			data := map[string]any{
				"viewer": map[string]any{"login": "dev"},
				"r0": map[string]any{
					"nameWithOwner":    "acme/app",
					"defaultBranchRef": map[string]any{"name": "main", "target": map[string]any{"committedDate": "2026-12-20T09:00:00Z"}},
				},
			}
			for k, v := range evalGraphQLSearchFields(reqBody, "dev", prs) {
				data[k] = v
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/actions/runs":
			branch := r.URL.Query().Get("branch")
			if branch != "" {
				if f, ok := byBranch[branch]; ok {
					_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{makeRunJSON(f)}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []map[string]any{}})
				return
			}
			out := make([]map[string]any, 0, len(fixtures))
			for _, f := range fixtures {
				out = append(out, makeRunJSON(f))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": out})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/acme/app/actions/runs/") && strings.HasSuffix(r.URL.Path, "/jobs"):
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []map[string]any{}})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/acme/app/actions/runs/"):
			var id int64
			_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/repos/acme/app/actions/runs/"), "%d", &id)
			if f, ok := byID[id]; ok {
				_ = json.NewEncoder(w).Encode(makeRunJSON(f))
				return
			}
			http.NotFound(w, r)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/acme/app/pulls/"):
			rest := strings.TrimPrefix(r.URL.Path, "/repos/acme/app/pulls/")
			if strings.Contains(rest, "/") {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			var num int
			_, _ = fmt.Sscanf(rest, "%d", &num)
			if f, ok := byPR[num]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"number": f.prNumber, "title": f.prTitle, "state": "open",
					"html_url": fmt.Sprintf("https://github.com/acme/app/pull/%d", f.prNumber),
					"user":     map[string]any{"login": "dev"},
					"head":     map[string]any{"ref": f.branch, "sha": f.sha},
					"base":     map[string]any{"ref": "main", "sha": "0000000"},
				})
				return
			}
			http.NotFound(w, r)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/acme/app/issues/"):
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	c := startWithContext(t, pluginDir, srv.URL, []action.PluginProjectInfo{
		{ID: 1, Name: "app", Path: "/srv/proj/app", Remotes: map[string]string{"origin": "git@github.com:acme/app.git"}},
	})
	ctx := context.Background()

	type actJSON struct {
		Tool  string         `json:"tool"`
		Title string         `json:"title"`
		Group string         `json:"group"`
		Args  map[string]any `json:"args"`
	}

	// view_prs titles and subtitles
	prsRes, err := c.CallTool(ctx, "view_prs", nil)
	if err != nil || prsRes.IsError {
		t.Fatalf("view_prs: res=%+v err=%v", prsRes, err)
	}
	if err := plugin.ValidateView(plugin.KindList, prsRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView prs: %v", err)
	}
	var prsBody struct {
		Items []struct {
			ID       string `json:"id"`
			Title    string `json:"title"`
			Subtitle string `json:"subtitle"`
		} `json:"items"`
	}
	if err := json.Unmarshal(prsRes.StructuredContent, &prsBody); err != nil {
		t.Fatal(err)
	}
	for _, it := range prsBody.Items {
		if strings.HasPrefix(it.Title, "#") {
			t.Errorf("PR %s title kept number prefix: %q", it.ID, it.Title)
		}
		if strings.Contains(it.Subtitle, "acme/app") {
			t.Errorf("PR %s subtitle repeated repo: %q", it.ID, it.Subtitle)
		}
	}

	// view_runs CI actions and subtitles
	runsRes, err := c.CallTool(ctx, "view_runs", nil)
	if err != nil || runsRes.IsError {
		t.Fatalf("view_runs: res=%+v err=%v", runsRes, err)
	}
	if err := plugin.ValidateView(plugin.KindList, runsRes.StructuredContent); err != nil {
		t.Fatalf("ValidateView runs: %v", err)
	}
	var runsBody struct {
		Items []struct {
			ID       string    `json:"id"`
			Subtitle string    `json:"subtitle"`
			Actions  []actJSON `json:"actions"`
		} `json:"items"`
	}
	if err := json.Unmarshal(runsRes.StructuredContent, &runsBody); err != nil {
		t.Fatal(err)
	}
	for _, it := range runsBody.Items {
		var id int64
		_, _ = fmt.Sscanf(strings.TrimPrefix(it.ID, "acme/app#"), "%d", &id)
		f := byID[id]
		wantSub := fmt.Sprintf("%s · %s", f.branch, f.sha[:7])
		if it.Subtitle != wantSub {
			t.Errorf("run %d subtitle = %q, want %q", id, it.Subtitle, wantSub)
		}
		switch f.conclusion {
		case "success", "":
			if len(it.Actions) != 0 {
				t.Errorf("run %d (%s/%s) must not offer CI action in list, got %+v", id, f.status, f.conclusion, it.Actions)
			}
		case "cancelled":
			if len(it.Actions) != 1 || it.Actions[0].Group != "ci" || it.Actions[0].Args["failed_only"] != false {
				t.Errorf("cancelled run %d list actions = %+v, want rerun_ci failed_only=false", id, it.Actions)
			}
		case "timed_out":
			if len(it.Actions) != 1 || it.Actions[0].Group != "ci" || it.Actions[0].Args["failed_only"] != true {
				t.Errorf("timed_out run %d list actions = %+v, want rerun_ci failed_only=true", id, it.Actions)
			}
		}
	}

	// view_pr and view_run per fixture
	for _, f := range fixtures {
		prRes, err := c.CallTool(ctx, "view_pr", map[string]any{"repo": "acme/app", "number": f.prNumber})
		if err != nil || prRes.IsError {
			t.Fatalf("view_pr %d: res=%+v err=%v", f.prNumber, prRes, err)
		}
		if err := plugin.ValidateView(plugin.KindCard, prRes.StructuredContent); err != nil {
			t.Fatalf("ValidateView card %d: %v", f.prNumber, err)
		}
		var prCard struct {
			Title   string    `json:"title"`
			Actions []actJSON `json:"actions"`
		}
		if err := json.Unmarshal(prRes.StructuredContent, &prCard); err != nil {
			t.Fatal(err)
		}
		if prCard.Title != f.prTitle {
			t.Errorf("PR %d card title = %q, want %q", f.prNumber, prCard.Title, f.prTitle)
		}
		var ciActs []actJSON
		for _, a := range prCard.Actions {
			if a.Group == "ci" || a.Tool == "rerun_ci" {
				ciActs = append(ciActs, a)
			}
		}
		switch f.conclusion {
		case "success", "":
			if len(ciActs) != 0 {
				t.Errorf("PR %d (%s/%s) card must not offer CI actions, got %+v", f.prNumber, f.status, f.conclusion, ciActs)
			}
		case "cancelled":
			if len(ciActs) != 1 || ciActs[0].Args["failed_only"] != false {
				t.Errorf("cancelled PR %d card CI actions = %+v, want failed_only=false", f.prNumber, ciActs)
			}
		case "timed_out":
			if len(ciActs) != 1 || ciActs[0].Args["failed_only"] != true {
				t.Errorf("timed_out PR %d card CI actions = %+v, want failed_only=true", f.prNumber, ciActs)
			}
		}

		runRes, err := c.CallTool(ctx, "view_run", map[string]any{"repo": "acme/app", "run_id": f.id})
		if err != nil || runRes.IsError {
			t.Fatalf("view_run %d: res=%+v err=%v", f.id, runRes, err)
		}
		if err := plugin.ValidateView(plugin.KindPipeline, runRes.StructuredContent); err != nil {
			t.Fatalf("ValidateView pipeline %d: %v", f.id, err)
		}
		var pipe struct {
			Subtitle string    `json:"subtitle"`
			Actions  []actJSON `json:"actions"`
		}
		if err := json.Unmarshal(runRes.StructuredContent, &pipe); err != nil {
			t.Fatal(err)
		}
		wantSub := fmt.Sprintf("%s · %s", f.branch, f.sha[:7])
		if pipe.Subtitle != wantSub {
			t.Errorf("view_run %d subtitle = %q, want %q", f.id, pipe.Subtitle, wantSub)
		}
		switch f.conclusion {
		case "success", "":
			if len(pipe.Actions) != 0 {
				t.Errorf("view_run %d (%s/%s) must not offer CI actions, got %+v", f.id, f.status, f.conclusion, pipe.Actions)
			}
		case "cancelled":
			if len(pipe.Actions) != 1 || pipe.Actions[0].Title != "Rerun all jobs" || pipe.Actions[0].Group != "ci" || pipe.Actions[0].Args["failed_only"] != false {
				t.Errorf("cancelled view_run %d actions = %+v, want only Rerun all jobs", f.id, pipe.Actions)
			}
		case "timed_out":
			if len(pipe.Actions) != 2 || pipe.Actions[0].Title != "Rerun failed jobs" || pipe.Actions[1].Title != "Rerun all jobs" {
				t.Errorf("timed_out view_run %d actions = %+v, want Rerun failed jobs and Rerun all jobs", f.id, pipe.Actions)
			}
		}
	}
}

func TestGitHubClientFormatsHTMLErrorsAndJSONErrors(t *testing.T) {
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Access denied</title></head><body><h1>Access denied</h1><p>Blocked by edge</p></body></html>`))
		case 1:
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`<html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1><p>proxy</p></body></html>`))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Resource not accessible"}`))
		}
	}))
	t.Cleanup(srv.Close)

	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(envAPIBase, srv.URL)
	c := newGHClient()

	_, err := c.ViewerLogin(context.Background())
	if err == nil || strings.Contains(err.Error(), "<") || !strings.Contains(err.Error(), "Access denied: Blocked by edge") || !strings.Contains(err.Error(), "VPN") {
		t.Fatalf("unexpected 403 HTML error: %v", err)
	}

	mode.Store(1)
	_, err = c.ViewerLogin(context.Background())
	if err == nil || !strings.Contains(err.Error(), "502 Bad Gateway: proxy") || strings.Contains(err.Error(), "<") {
		t.Fatalf("unexpected 502 HTML error: %v", err)
	}

	mode.Store(2)
	_, err = c.ViewerLogin(context.Background())
	if err == nil || !strings.Contains(err.Error(), "returned 403: Resource not accessible") || strings.Contains(err.Error(), "VPN") {
		t.Fatalf("unexpected 403 JSON error: %v", err)
	}
}
