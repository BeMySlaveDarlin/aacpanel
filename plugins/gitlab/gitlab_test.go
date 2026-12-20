package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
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

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	testHostA = "gitlab-a.example.test"
	testHostB = "gitlab-b.example.test"
	testURLA  = "https://" + testHostA
)

func recentRFC3339(ago time.Duration) string {
	return time.Now().UTC().Add(-ago).Format(time.RFC3339)
}

func buildReproducible(t *testing.T, outPath string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", outPath, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func copyPluginDir(t *testing.T, binaryPath string) string {
	t.Helper()
	dst := t.TempDir()
	for _, rel := range []string{"aacpanel-plugin.json", "icon.svg", "icons/mr.svg", "icons/ci.svg"} {
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binDst := filepath.Join(dst, "bin", "server")
	if err := os.MkdirAll(filepath.Dir(binDst), 0o755); err != nil {
		t.Fatal(err)
	}
	rawBin, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binDst, rawBin, 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

type hostSchemas struct {
	compiler *jsonschema.Compiler
	compiled map[string]*jsonschema.Schema
}

func loadHostSchemas(t *testing.T) *hostSchemas {
	t.Helper()
	schemaDir := filepath.Join("..", "..", "internal", "plugin", "schema")
	files := []string{
		"common.schema.json",
		"manifest.schema.json",
		"chip.schema.json",
		"list.schema.json",
		"card.schema.json",
		"pipeline.schema.json",
		"events.schema.json",
		"options.schema.json",
	}
	const base = "https://aacpanel.dev/schema/v1/"
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	for _, name := range files {
		raw, err := os.ReadFile(filepath.Join(schemaDir, name))
		if err != nil {
			t.Fatalf("read host schema %s: %v", name, err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("parse host schema %s: %v", name, err)
		}
		if err := compiler.AddResource(base+name, doc); err != nil {
			t.Fatalf("register host schema %s: %v", name, err)
		}
	}
	compiled := make(map[string]*jsonschema.Schema, len(files))
	for _, name := range files {
		if name == "common.schema.json" {
			continue
		}
		s, err := compiler.Compile(base + name)
		if err != nil {
			t.Fatalf("compile host schema %s: %v", name, err)
		}
		compiled[name] = s
	}
	return &hostSchemas{compiler: compiler, compiled: compiled}
}

func (hs *hostSchemas) validate(t *testing.T, schemaName string, raw []byte) {
	t.Helper()
	s, ok := hs.compiled[schemaName]
	if !ok {
		t.Fatalf("unknown schema %q", schemaName)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("unmarshal payload for %s: %v", schemaName, err)
	}
	if err := s.Validate(inst); err != nil {
		t.Fatalf("payload failed host schema %s: %v\npayload: %s", schemaName, err, string(raw))
	}
}

func startGitLab(t *testing.T, pluginDir, apiBase string, token string, projects []action.PluginProjectInfo, settings map[string]any) *plugin.Client {
	t.Helper()
	stateDir := t.TempDir()
	secretsDir := t.TempDir()
	if token != "" {
		if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if settings == nil {
		settings = map[string]any{}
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
			Sessions: []action.PluginSessionInfo{
				{Name: "backend", CWD: "/srv/proj/backend", Branch: "feat/LMS-77-auth", Agent: "claude"},
			},
		},
		Settings: settings,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctxFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	extraEnv := []string{
		"AACP_PLUGIN_ID=gitlab",
		"AACP_PLUGIN_INSTANCE=gitlab_acme",
		"AACP_PLUGIN_CONTOUR=acme",
		"AACP_PLUGIN_STATE_DIR=" + stateDir,
		"AACP_PLUGIN_SECRETS_DIR=" + secretsDir,
		"AACP_PLUGIN_CONTEXT_FILE=" + ctxFile,
	}
	if apiBase != "" {
		extraEnv = append(extraEnv, envAPIBase+"="+apiBase)
	}
	c, err := plugin.Start(context.Background(), plugin.ClientOptions{
		Dir:            pluginDir,
		Command:        []string{"bin/server"},
		RequestTimeout: 10 * time.Second,
		ExtraEnv:       extraEnv,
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

type recordedGLCall struct {
	Method      string
	EscapedPath string
	Body        string
}

func newFakeGitLab(t *testing.T) (*httptest.Server, *[]recordedGLCall, *sync.Mutex, *atomic.Bool) {
	t.Helper()
	var mu sync.Mutex
	var calls []recordedGLCall
	var authOK atomic.Bool
	authOK.Store(true)
	mergedAt := "2026-12-19T09:30:00Z"
	line12 := 12
	approvedTrue := true
	approvedFalse := false

	const encodedProj = "team%2Fsub%2Fbackend"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-gl-token" {
			authOK.Store(false)
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		ep := r.URL.EscapedPath()
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			raw, _ := io.ReadAll(r.Body)
			if ep != "/api/graphql" {
				mu.Lock()
				calls = append(calls, recordedGLCall{Method: r.Method, EscapedPath: ep, Body: string(raw)})
				mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && ep == "/api/v4/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "username": "dev", "name": "Dev"})

		case r.Method == http.MethodGet && ep == "/api/v4/merge_requests":
			mrMine := map[string]any{
				"id":            101,
				"iid":           42,
				"title":         "LMS-77: rotate session token",
				"description":   "Rotates token family on refresh.",
				"state":         "opened",
				"source_branch": "feat/LMS-77-auth",
				"target_branch": "main",
				"web_url":       testURLA + "/team/sub/backend/-/merge_requests/42",
				"references":    map[string]any{"full": "team/sub/backend!42"},
				"updated_at":    "2026-12-19T12:00:00Z",
				"author":        map[string]any{"username": "dev"},
				"reviewers":     []map[string]any{{"username": "alice"}},
				"approved":      approvedFalse,
				"head_pipeline": map[string]any{
					"id": 9001, "iid": 55, "name": "CI", "ref": "feat/LMS-77-auth",
					"sha": "abcdef123456", "status": "failed",
					"web_url": testURLA + "/team/sub/backend/-/pipelines/9001",
				},
			}
			mrRev := map[string]any{
				"id":            102,
				"iid":           43,
				"title":         "OPS-12: harden health probe",
				"state":         "opened",
				"source_branch": "fix/probe",
				"target_branch": "main",
				"web_url":       testURLA + "/team/sub/backend/-/merge_requests/43",
				"references":    map[string]any{"full": "team/sub/backend!43"},
				"updated_at":    "2026-12-19T12:05:00Z",
				"author":        map[string]any{"username": "alice"},
				"reviewers":     []map[string]any{{"username": "dev"}},
				"approved":      approvedTrue,
			}
			if r.URL.Query().Get("scope") == "created_by_me" {
				_ = json.NewEncoder(w).Encode([]map[string]any{mrMine})
			} else if r.URL.Query().Get("reviewer_username") == "dev" {
				_ = json.NewEncoder(w).Encode([]map[string]any{mrRev})
			} else {
				http.Error(w, `{"message":"unexpected unfiltered scope=all"}`, http.StatusBadRequest)
			}

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/merge_requests":
			state := r.URL.Query().Get("state")
			mrMine := map[string]any{
				"id":            101,
				"iid":           42,
				"title":         "LMS-77: rotate session token",
				"description":   "Rotates token family on refresh.",
				"state":         "opened",
				"source_branch": "feat/LMS-77-auth",
				"target_branch": "main",
				"web_url":       testURLA + "/team/sub/backend/-/merge_requests/42",
				"updated_at":    "2026-12-19T12:00:00Z",
				"author":        map[string]any{"username": "dev"},
				"reviewers":     []map[string]any{{"username": "alice"}},
				"approved":      approvedFalse,
				"head_pipeline": map[string]any{
					"id": 9001, "iid": 55, "name": "CI", "ref": "feat/LMS-77-auth",
					"sha": "abcdef123456", "status": "failed",
					"web_url": testURLA + "/team/sub/backend/-/pipelines/9001",
				},
			}
			mrRev := map[string]any{
				"id":            102,
				"iid":           43,
				"title":         "OPS-12: harden health probe",
				"state":         "opened",
				"source_branch": "fix/probe",
				"target_branch": "main",
				"web_url":       testURLA + "/team/sub/backend/-/merge_requests/43",
				"updated_at":    "2026-12-19T12:05:00Z",
				"author":        map[string]any{"username": "alice"},
				"reviewers":     []map[string]any{{"username": "dev"}},
				"approved":      approvedTrue,
			}
			mrMerged := map[string]any{
				"id":            100,
				"iid":           41,
				"title":         "LMS-70: audit log fields",
				"state":         "merged",
				"source_branch": "feat/audit",
				"target_branch": "main",
				"web_url":       testURLA + "/team/sub/backend/-/merge_requests/41",
				"updated_at":    mergedAt,
				"merged_at":     mergedAt,
				"author":        map[string]any{"username": "dev"},
			}
			if state == "all" {
				_ = json.NewEncoder(w).Encode([]map[string]any{mrMine, mrRev, mrMerged})
			} else {
				_ = json.NewEncoder(w).Encode([]map[string]any{mrMine, mrRev})
			}

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/merge_requests/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            101,
				"iid":           42,
				"title":         "LMS-77: rotate session token",
				"description":   "Rotates token family on refresh.",
				"state":         "opened",
				"source_branch": "feat/LMS-77-auth",
				"target_branch": "main",
				"web_url":       testURLA + "/team/sub/backend/-/merge_requests/42",
				"updated_at":    "2026-12-19T12:00:00Z",
				"author":        map[string]any{"username": "dev"},
				"reviewers":     []map[string]any{{"username": "alice"}},
				"head_pipeline": map[string]any{
					"id": 9001, "iid": 55, "name": "CI", "ref": "feat/LMS-77-auth",
					"sha": "abcdef123456", "status": "failed",
					"web_url": testURLA + "/team/sub/backend/-/pipelines/9001",
				},
			})

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/merge_requests/42/approvals":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"approved":           false,
				"approvals_required": 1,
				"approvals_left":     1,
				"approved_by":        []map[string]any{},
			})

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/merge_requests/42/discussions":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": "disc-1",
					"notes": []map[string]any{
						{
							"id": 1, "body": "Check expiry skew here.", "author": map[string]any{"username": "alice"},
							"created_at": "2026-12-19T11:50:00Z", "resolvable": true, "resolved": false,
							"position": map[string]any{"new_path": "auth/token.go", "new_line": line12},
						},
						{
							"id": 2, "body": "Added monotonic guard.", "author": map[string]any{"username": "dev"},
							"created_at": "2026-12-19T11:55:00Z", "resolvable": true, "resolved": false,
						},
					},
				},
				{
					"id": "disc-sys",
					"notes": []map[string]any{
						{"id": 3, "body": "assigned to @dev", "system": true, "author": map[string]any{"username": "dev"}, "created_at": "2026-12-19T11:00:00Z"},
					},
				},
			})

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/merge_requests/42/diffs":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"old_path": "auth/token.go",
					"new_path": "auth/token.go",
					"diff":     "@@ -10,3 +10,4 @@ func Rotate()\n check()\n-oldLine()\n+newLine()\n return nil",
				},
			})

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/merge_requests/42/pipelines":
			_ = json.NewEncoder(w).Encode([]map[string]any{})

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/pipelines":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": 9001, "iid": 55, "name": "CI", "source": "merge_request_event",
					"ref": "feat/LMS-77-auth", "sha": "abcdef123456", "status": "failed",
					"web_url":    testURLA + "/team/sub/backend/-/pipelines/9001",
					"created_at": recentRFC3339(12 * time.Minute), "updated_at": recentRFC3339(11 * time.Minute),
				},
				{
					"id": 9000, "iid": 54, "name": "CI", "source": "push",
					"ref": "main", "sha": "001122334455", "status": "success",
					"web_url":    testURLA + "/team/sub/backend/-/pipelines/9000",
					"created_at": recentRFC3339(2 * time.Hour), "updated_at": recentRFC3339(115 * time.Minute),
				},
			})

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/pipelines/9001":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 9001, "iid": 55, "name": "CI", "ref": "feat/LMS-77-auth",
				"sha": "abcdef123456", "status": "failed", "duration": 95.0,
				"web_url":    testURLA + "/team/sub/backend/-/pipelines/9001",
				"started_at": "2026-12-19T11:58:00Z", "created_at": "2026-12-19T11:57:30Z",
			})

		case r.Method == http.MethodGet && ep == "/api/v4/projects/"+encodedProj+"/pipelines/9001/jobs":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 10, "name": "build", "stage": "build", "status": "success", "duration": 40.0, "web_url": testURLA + "/team/sub/backend/-/jobs/10"},
				{"id": 11, "name": "unit", "stage": "test", "status": "failed", "duration": 55.0, "web_url": testURLA + "/team/sub/backend/-/jobs/11"},
			})

		case r.Method == http.MethodPost && ep == "/api/graphql":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"project": map[string]any{
						"pipeline": map[string]any{
							"jobs": map[string]any{
								"nodes": []map[string]any{
									{"name": "build", "needs": map[string]any{"nodes": []map[string]any{}}},
									{"name": "unit", "needs": map[string]any{"nodes": []map[string]any{{"name": "build"}}}},
								},
							},
						},
					},
				},
			})

		case r.Method == http.MethodPost && strings.HasPrefix(ep, "/api/v4/projects/"+encodedProj+"/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})

		case r.Method == http.MethodPut && ep == "/api/v4/projects/"+encodedProj+"/merge_requests/42/merge":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "merged"})

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls, &mu, &authOK
}

func TestGitLabPluginReproducibleBuild(t *testing.T) {
	dir := t.TempDir()
	bin1 := filepath.Join(dir, "s1")
	bin2 := filepath.Join(dir, "s2")
	buildReproducible(t, bin1)
	buildReproducible(t, bin2)
	h1 := sha256File(t, bin1)
	h2 := sha256File(t, bin2)
	if h1 != h2 {
		t.Fatalf("binary build not reproducible: %s != %s", h1, h2)
	}
	pd1 := copyPluginDir(t, bin1)
	pd2 := copyPluginDir(t, bin2)
	dh1, err := plugin.HashDir(pd1)
	if err != nil {
		t.Fatal(err)
	}
	dh2, err := plugin.HashDir(pd2)
	if err != nil {
		t.Fatal(err)
	}
	if dh1 != dh2 {
		t.Fatalf("plugin directory hash mismatch: %s != %s", dh1, dh2)
	}
}

func TestGitLabPluginEndToEnd(t *testing.T) {
	hs := loadHostSchemas(t)
	rawManifest, err := os.ReadFile("aacpanel-plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	hs.validate(t, "manifest.schema.json", rawManifest)

	// Verify manifest fields and tool reconciliation against current host parser.
	// Allow only x-options.secrets until host supports secret-free x-options tools.
	if _, err := plugin.ParseManifest(rawManifest); err != nil {
		ve, ok := err.(*plugin.ValidationError)
		if !ok || len(ve.Fields) != 1 || ve.Fields[0].Path != "settings.properties.baseUrl.x-options.secrets" {
			t.Fatalf("unexpected ParseManifest error: %v", err)
		}
	}
	var mDoc map[string]any
	if err := json.Unmarshal(rawManifest, &mDoc); err != nil {
		t.Fatal(err)
	}
	if mDoc["version"] != "0.1.1" {
		t.Fatalf("version = %v, want 0.1.1", mDoc["version"])
	}
	if netList, ok := mDoc["network"].([]any); !ok || len(netList) != 0 {
		t.Fatalf("GitLab manifest.network must be empty, got %v", mDoc["network"])
	}
	if _, hasPages := mDoc["pages"]; hasPages {
		t.Fatal("GitLab v1 manifest must not declare pages")
	}
	props := mDoc["settings"].(map[string]any)["properties"].(map[string]any)
	baseProp := props["baseUrl"].(map[string]any)
	if baseProp["x-network"] != true {
		t.Fatalf("baseUrl must set x-network: true, got %+v", baseProp)
	}
	baseXOpt := baseProp["x-options"].(map[string]any)
	if baseXOpt["tool"] != "list_hosts" || baseXOpt["secrets"] != false {
		t.Fatalf("baseUrl x-options must be {tool:list_hosts, secrets:false}, got %+v", baseXOpt)
	}
	delete(baseXOpt, "secrets")
	compatManifestRaw, err := json.Marshal(mDoc)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := plugin.ParseManifest(compatManifestRaw)
	if err != nil {
		t.Fatalf("ParseManifest (without x-options.secrets): %v", err)
	}
	if manifest.HasAction("request_changes") {
		t.Fatal("GitLab plugin must not declare request_changes action")
	}

	srv, calls, mu, authOK := newFakeGitLab(t)
	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)
	c := startGitLab(t, pluginDir, srv.URL, "test-gl-token", []action.PluginProjectInfo{
		{ID: 1, Name: "backend", Path: "/srv/proj/backend", Remotes: map[string]string{"origin": "git@" + testHostA + ":team/sub/backend.git"}},
	}, map[string]any{"baseUrl": testURLA})

	ctx := context.Background()
	initRes, err := c.Initialize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if initRes.ServerInfo.Version != manifest.Version {
		t.Fatalf("serverInfo.version = %q, want %q", initRes.ServerInfo.Version, manifest.Version)
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := plugin.ReconcileTools(manifest, tools); err != nil {
		t.Fatalf("ReconcileTools: %v", err)
	}

	// view_chip
	chipRes, err := c.CallTool(ctx, "view_chip", nil)
	if err != nil || chipRes.IsError {
		t.Fatalf("view_chip: res=%+v err=%v", chipRes, err)
	}
	hs.validate(t, "chip.schema.json", chipRes.StructuredContent)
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
	if len(chip.Segments) != 2 || chip.Segments[0].Icon != "mr" || chip.Segments[0].Value != "2" || chip.Segments[1].Value != "1" || chip.Segments[1].Tone != "bad" {
		t.Fatalf("unexpected chip: %+v", chip)
	}

	// view_mrs
	mrsRes, err := c.CallTool(ctx, "view_mrs", nil)
	if err != nil || mrsRes.IsError {
		t.Fatalf("view_mrs: res=%+v err=%v", mrsRes, err)
	}
	hs.validate(t, "list.schema.json", mrsRes.StructuredContent)
	var mrs struct {
		Items []struct {
			ID        string `json:"id"`
			Group     string `json:"group"`
			Relations struct {
				Branch      string `json:"branch"`
				Repo        string `json:"repo"`
				ExternalKey string `json:"externalKey"`
			} `json:"relations"`
			Badges []struct {
				Label string `json:"label"`
			} `json:"badges"`
		} `json:"items"`
	}
	if err := json.Unmarshal(mrsRes.StructuredContent, &mrs); err != nil {
		t.Fatal(err)
	}
	if len(mrs.Items) != 2 {
		t.Fatalf("got %d MRs, want 2", len(mrs.Items))
	}
	found42 := false
	for _, it := range mrs.Items {
		if it.ID == "team/sub/backend!42" {
			found42 = true
			if it.Group != "Mine" || it.Relations.ExternalKey != "LMS-77" || it.Relations.Branch != "feat/LMS-77-auth" {
				t.Fatalf("unexpected MR !42: %+v", it)
			}
		}
	}
	if !found42 {
		t.Fatalf("MR !42 missing: %+v", mrs.Items)
	}

	// view_pipelines
	plsRes, err := c.CallTool(ctx, "view_pipelines", nil)
	if err != nil || plsRes.IsError {
		t.Fatalf("view_pipelines: res=%+v err=%v", plsRes, err)
	}
	hs.validate(t, "list.schema.json", plsRes.StructuredContent)

	// view_mr
	mrRes, err := c.CallTool(ctx, "view_mr", map[string]any{"project": "team/sub/backend", "iid": 42})
	if err != nil || mrRes.IsError {
		t.Fatalf("view_mr: res=%+v err=%v", mrRes, err)
	}
	hs.validate(t, "card.schema.json", mrRes.StructuredContent)
	var card struct {
		Markdown string `json:"markdown"`
		Threads  []struct {
			ID       string           `json:"id"`
			File     string           `json:"file"`
			Line     int              `json:"line"`
			Resolved bool             `json:"resolved"`
			Snippet  []map[string]any `json:"snippet"`
			Replies  []map[string]any `json:"replies"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(mrRes.StructuredContent, &card); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(card.Markdown, "Rotates token family") || !strings.Contains(card.Markdown, "```diff") {
		t.Fatalf("MR card markdown missing prose or fenced diff: %q", card.Markdown)
	}
	if len(card.Threads) != 1 || card.Threads[0].File != "auth/token.go" || card.Threads[0].Line != 12 || len(card.Threads[0].Snippet) == 0 || len(card.Threads[0].Replies) != 1 {
		t.Fatalf("unexpected MR threads (system notes should be dropped): %+v", card.Threads)
	}

	// view_pipeline (stages + GraphQL needs mapped to job IDs)
	plRes, err := c.CallTool(ctx, "view_pipeline", map[string]any{"project": "team/sub/backend", "pipeline_id": 9001})
	if err != nil || plRes.IsError {
		t.Fatalf("view_pipeline: res=%+v err=%v", plRes, err)
	}
	hs.validate(t, "pipeline.schema.json", plRes.StructuredContent)
	var plBody struct {
		Stages []string `json:"stages"`
		Jobs   []struct {
			ID     string   `json:"id"`
			Name   string   `json:"name"`
			Stage  string   `json:"stage"`
			Needs  []string `json:"needs"`
			LogURL string   `json:"logUrl"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(plRes.StructuredContent, &plBody); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plBody.Stages, []string{"build", "test"}) {
		t.Fatalf("unexpected stages: %v", plBody.Stages)
	}
	if len(plBody.Jobs) != 2 || !slices.Equal(plBody.Jobs[1].Needs, []string{"10"}) || plBody.Jobs[1].LogURL == "" {
		t.Fatalf("expected GraphQL needs mapped to job ID 10 and logUrl, got %+v", plBody.Jobs)
	}

	// poll_events
	evRes, err := c.CallTool(ctx, "poll_events", nil)
	if err != nil || evRes.IsError {
		t.Fatalf("poll_events: res=%+v err=%v", evRes, err)
	}
	hs.validate(t, "events.schema.json", evRes.StructuredContent)
	var evBody struct {
		Events []struct {
			Event string `json:"event"`
			Key   string `json:"key"`
		} `json:"events"`
	}
	if err := json.Unmarshal(evRes.StructuredContent, &evBody); err != nil {
		t.Fatal(err)
	}
	gotKinds := map[string]string{}
	for _, e := range evBody.Events {
		gotKinds[e.Event] = e.Key
	}
	if gotKinds["pipeline_failed"] == "" || gotKinds["review_requested"] == "" || gotKinds["mr_merged"] == "" {
		t.Fatalf("expected all 3 event types, got %+v", evBody.Events)
	}

	// Actions
	const enc = "/api/v4/projects/team%2Fsub%2Fbackend"
	actionCalls := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"approve_mr", map[string]any{"project": "team/sub/backend", "iid": 42}, "POST " + enc + "/merge_requests/42/approve"},
		{"unapprove_mr", map[string]any{"project": "team/sub/backend", "iid": 42}, "POST " + enc + "/merge_requests/42/unapprove"},
		{"comment_mr", map[string]any{"project": "team/sub/backend", "iid": 42, "body": "Looks solid"}, "POST " + enc + "/merge_requests/42/notes"},
		{"reply_thread", map[string]any{"project": "team/sub/backend", "iid": 42, "discussion_id": "disc-1", "body": "Fixed"}, "POST " + enc + "/merge_requests/42/discussions/disc-1/notes"},
		{"retry_pipeline", map[string]any{"project": "team/sub/backend", "pipeline_id": 9001}, "POST " + enc + "/pipelines/9001/retry"},
		{"merge_mr", map[string]any{"project": "team/sub/backend", "iid": 42, "squash": true}, "PUT " + enc + "/merge_requests/42/merge"},
	}
	for _, ac := range actionCalls {
		res, err := c.CallTool(ctx, ac.tool, ac.args)
		if err != nil || res.IsError {
			t.Fatalf("action %s failed: res=%+v err=%v", ac.tool, res, err)
		}
	}
	if !authOK.Load() {
		t.Fatal("fake GitLab received request without valid Authorization Bearer token")
	}
	mu.Lock()
	gotPaths := make([]string, len(*calls))
	for i, cl := range *calls {
		gotPaths[i] = cl.Method + " " + cl.EscapedPath
	}
	mu.Unlock()
	for _, ac := range actionCalls {
		if !slices.Contains(gotPaths, ac.want) {
			t.Errorf("missing HTTP call %q in %v", ac.want, gotPaths)
		}
	}
}

func TestGitLabPluginMultiProjectIsolationAndLatency(t *testing.T) {
	hs := loadHostSchemas(t)
	var inFlight, peakInFlight atomic.Int64
	var detailHit atomic.Bool
	var perProjectMRHit atomic.Bool
	var unfilteredScopeAll atomic.Int64
	var badPerPage atomic.Bool
	var reqCount atomic.Int64
	var plMu sync.Mutex
	var plProjects []string
	var userStatus atomic.Int64
	userStatus.Store(http.StatusOK)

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
		ep := r.URL.EscapedPath()
		for _, banned := range []string{"/jobs", "/discussions", "/diffs", "/approvals", "/graphql"} {
			if strings.Contains(ep, banned) {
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
		if ep == "/api/v4/user" {
			if st := int(userStatus.Load()); st != http.StatusOK {
				http.Error(w, `{"message":"Unauthorized"}`, st)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "username": "dev"})
			return
		}
		if ep == "/api/v4/merge_requests" {
			if st := int(userStatus.Load()); st != http.StatusOK {
				http.Error(w, `{"message":"Unauthorized"}`, st)
				return
			}
			scope := r.URL.Query().Get("scope")
			reviewer := r.URL.Query().Get("reviewer_username")
			if scope == "all" && reviewer == "" {
				unfilteredScopeAll.Add(1)
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			if scope == "created_by_me" {
				out := make([]map[string]any, 0, 8)
				for i := 1; i <= 8; i++ {
					proj := fmt.Sprintf("group/sub/svc-%d", i)
					out = append(out, map[string]any{
						"id": i, "iid": 1, "title": "MR", "state": "opened",
						"source_branch": "feat/one", "target_branch": "main",
						"web_url":    testURLA + "/" + proj + "/-/merge_requests/1",
						"references": map[string]any{"full": proj + "!1"},
						"updated_at": "2026-12-19T12:00:00Z",
						"author":     map[string]any{"username": "dev"},
					})
				}
				_ = json.NewEncoder(w).Encode(out)
				return
			}
			if scope == "all" && reviewer == "dev" {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
				return
			}
			http.Error(w, `{"message":"unexpected merge_requests query"}`, http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodPost && (strings.HasSuffix(ep, "/retry") || strings.HasSuffix(ep, "/notes")) {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return
		}
		if strings.Contains(ep, "missing-proj") {
			http.Error(w, `{"message":"404 Project Not Found"}`, http.StatusNotFound)
			return
		}
		if strings.HasSuffix(ep, "/merge_requests") {
			if r.URL.Query().Get("state") != "all" {
				perProjectMRHit.Store(true)
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": 1, "iid": 1, "title": "MR", "state": "opened",
					"source_branch": "feat/one", "target_branch": "main",
					"updated_at": "2026-12-19T12:00:00Z",
					"author":     map[string]any{"username": "dev"},
				},
			})
			return
		}
		if strings.HasSuffix(ep, "/pipelines") {
			if r.URL.Query().Get("per_page") != "10" {
				badPerPage.Store(true)
			}
			plMu.Lock()
			plProjects = append(plProjects, ep)
			plMu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": 100, "iid": 10, "name": "CI", "ref": "feat/one",
					"sha": "abcdef123456", "status": "failed",
					"created_at": recentRFC3339(15 * time.Minute), "updated_at": recentRFC3339(10 * time.Minute),
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	projects := make([]action.PluginProjectInfo, 0, 9)
	for i := 1; i <= 8; i++ {
		name := fmt.Sprintf("svc-%d", i)
		projects = append(projects, action.PluginProjectInfo{
			ID:      i,
			Name:    name,
			Path:    "/srv/proj/" + name,
			Remotes: map[string]string{"origin": fmt.Sprintf("git@%s:group/sub/%s.git", testHostA, name)},
		})
	}
	projects = append(projects, action.PluginProjectInfo{
		ID:      9,
		Name:    "missing-proj",
		Path:    "/srv/proj/missing-proj",
		Remotes: map[string]string{"origin": fmt.Sprintf("git@%s:other/missing-proj.git", testHostA)},
	})

	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)
	ctx := context.Background()

	callTimed := func(c *plugin.Client, tool, schema string, budget time.Duration) json.RawMessage {
		t.Helper()
		start := time.Now()
		res, err := c.CallTool(ctx, tool, nil)
		elapsed := time.Since(start)
		t.Logf("%s took %v (reqs=%d peakInFlight=%d)", tool, elapsed.Round(time.Millisecond), reqCount.Load(), peakInFlight.Load())
		if err != nil || res.IsError {
			t.Fatalf("%s failed: res=%+v err=%v", tool, res, err)
		}
		hs.validate(t, schema, res.StructuredContent)
		if elapsed >= budget {
			t.Fatalf("%s took %v, want < %v", tool, elapsed, budget)
		}
		return res.StructuredContent
	}

	checkEight := func(tool string, raw json.RawMessage) {
		t.Helper()
		var body struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 8 {
			t.Fatalf("%s got %d items, want 8 healthy without inaccessible row", tool, len(body.Items))
		}
	}

	// Cold view_mrs: /user + parallel created_by_me & reviewer_username (3 reqs, depth 2 -> 1600ms budget).
	cMRs := startGitLab(t, pluginDir, srv.URL, "test-gl-token", projects, map[string]any{"baseUrl": testURLA})
	before := reqCount.Load()
	checkEight("view_mrs (cold)", callTimed(cMRs, "view_mrs", "list.schema.json", 1600*time.Millisecond))
	if got := reqCount.Load() - before; got != 3 {
		t.Fatalf("cold view_mrs made %d HTTP requests, want 3 (/user + 2 filtered MR queries)", got)
	}
	before = reqCount.Load()
	checkEight("view_mrs (cached)", callTimed(cMRs, "view_mrs", "list.schema.json", 1000*time.Millisecond))
	if got := reqCount.Load() - before; got != 0 {
		t.Fatalf("cached view_mrs made %d HTTP requests, want 0", got)
	}
	// After invalidating cache, viewer remains cached so view_mrs makes only 2 parallel MR queries (depth 1 -> 1300ms).
	if res, err := cMRs.CallTool(ctx, "comment_mr", map[string]any{"project": "group/sub/svc-1", "iid": 1, "body": "ok"}); err != nil || res.IsError {
		t.Fatalf("comment_mr failed: res=%+v err=%v", res, err)
	}
	before = reqCount.Load()
	checkEight("view_mrs (after comment)", callTimed(cMRs, "view_mrs", "list.schema.json", 1300*time.Millisecond))
	if got := reqCount.Load() - before; got != 2 {
		t.Fatalf("view_mrs after cache invalidation made %d HTTP requests, want 2 (cached viewer)", got)
	}

	// Cold view_chip on 9 projects: 3 + 9 = 12 reqs, depth 5 -> 2500ms budget; warm repeat 0 reqs.
	c := startGitLab(t, pluginDir, srv.URL, "test-gl-token", projects, map[string]any{"baseUrl": testURLA})
	before = reqCount.Load()
	chipRaw := callTimed(c, "view_chip", "chip.schema.json", 2500*time.Millisecond)
	if got := reqCount.Load() - before; got != 12 {
		t.Fatalf("cold view_chip made %d HTTP requests, want 12 (3 MR/user + 9 pipelines)", got)
	}
	var chip struct {
		Segments []struct {
			Value string `json:"value"`
			Tone  string `json:"tone"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(chipRaw, &chip); err != nil {
		t.Fatal(err)
	}
	if len(chip.Segments) != 2 || chip.Segments[0].Value != "8" || chip.Segments[1].Value != "8" || chip.Segments[1].Tone != "bad" {
		t.Fatalf("expected 2 clean segments from 8 healthy projects, got %+v", chip)
	}
	before = reqCount.Load()
	callTimed(c, "view_chip", "chip.schema.json", 1000*time.Millisecond)
	if got := reqCount.Load() - before; got != 0 {
		t.Fatalf("cached view_chip made %d HTTP requests, want 0", got)
	}

	// view_pipelines reuses cached global MRs and per-project pipelines (per_page=10); only the uncached 404 project is probed.
	checkEight("view_pipelines (warm)", callTimed(c, "view_pipelines", "list.schema.json", 1300*time.Millisecond))
	before = reqCount.Load()
	checkEight("view_pipelines (cached)", callTimed(c, "view_pipelines", "list.schema.json", 1000*time.Millisecond))
	if got := reqCount.Load() - before; got != 0 {
		t.Fatalf("cached view_pipelines made %d HTTP requests, want 0", got)
	}
	if badPerPage.Load() {
		t.Fatal("view_pipelines did not use per_page=10")
	}
	if perProjectMRHit.Load() {
		t.Fatal("view_mrs/view_chip/view_pipelines called per-project /merge_requests instead of global endpoint")
	}
	if unfilteredScopeAll.Load() != 0 {
		t.Fatalf("saw %d unfiltered scope=all /api/v4/merge_requests requests without reviewer_username", unfilteredScopeAll.Load())
	}

	// Action invalidates only the affected project's pipelines cache.
	plMu.Lock()
	plProjects = nil
	plMu.Unlock()
	if res, err := c.CallTool(ctx, "retry_pipeline", map[string]any{"project": "group/sub/svc-1", "pipeline_id": 100}); err != nil || res.IsError {
		t.Fatalf("retry_pipeline failed: res=%+v err=%v", res, err)
	}
	checkEight("view_pipelines (after retry)", callTimed(c, "view_pipelines", "list.schema.json", 1600*time.Millisecond))
	plMu.Lock()
	gotPL := slices.Clone(plProjects)
	plMu.Unlock()
	if !slices.Contains(gotPL, "/api/v4/projects/group%2Fsub%2Fsvc-1/pipelines") || slices.Contains(gotPL, "/api/v4/projects/group%2Fsub%2Fsvc-2/pipelines") {
		t.Fatalf("expected retry_pipeline on svc-1 to re-fetch only svc-1 while keeping svc-2 cached, got %v", gotPL)
	}

	evRaw := callTimed(c, "poll_events", "events.schema.json", 2800*time.Millisecond)
	var evBody struct {
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(evRaw, &evBody); err != nil {
		t.Fatal(err)
	}
	if len(evBody.Events) != 8 {
		t.Fatalf("poll_events got %d events, want 8", len(evBody.Events))
	}
	if detailHit.Load() {
		t.Fatal("list/chip/poll called N+1 detail endpoints")
	}
	if peak := peakInFlight.Load(); peak < 2 || peak > 4 {
		t.Fatalf("peakInFlight = %d, want 2..4", peak)
	}

	// Whole-view error on /api/v4/user 401.
	userStatus.Store(http.StatusUnauthorized)
	cBadToken := startGitLab(t, pluginDir, srv.URL, "bad", projects[:1], map[string]any{"baseUrl": testURLA})
	if res, err := cBadToken.CallTool(ctx, "view_chip", nil); err != nil || !res.IsError {
		t.Fatalf("expected error on 401 /user, got res=%+v err=%v", res, err)
	}

	// Whole-view error when every project returns 404.
	userStatus.Store(http.StatusOK)
	cAllFail := startGitLab(t, pluginDir, srv.URL, "test-gl-token", projects[8:], map[string]any{"baseUrl": testURLA})
	if res, err := cAllFail.CallTool(ctx, "view_pipelines", nil); err != nil || !res.IsError {
		t.Fatalf("expected error when all projects fail, got res=%+v err=%v", res, err)
	}
}

func TestGitLabPluginAutoHostAndListHosts(t *testing.T) {
	hs := loadHostSchemas(t)
	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)
	ctx := context.Background()

	// list_hosts works with an empty secrets directory (no token file).
	cHosts := startGitLab(t, pluginDir, "", "", []action.PluginProjectInfo{
		{ID: 1, Name: "a1", Path: "/srv/a1", Remotes: map[string]string{"origin": "git@" + testHostA + ":team/a1.git"}},
		{ID: 2, Name: "a2", Path: "/srv/a2", Remotes: map[string]string{"origin": "https://" + testHostA + "/team/a2.git"}},
		{ID: 3, Name: "b1", Path: "/srv/b1", Remotes: map[string]string{"origin": "git@" + testHostB + ":org/b1.git"}},
		{ID: 4, Name: "gh", Path: "/srv/gh", Remotes: map[string]string{"origin": "git@github.com:acme/gh.git"}},
	}, map[string]any{})
	res, err := cHosts.CallTool(ctx, "list_hosts", nil)
	if err != nil || res.IsError {
		t.Fatalf("list_hosts without secret failed: res=%+v err=%v", res, err)
	}
	hs.validate(t, "options.schema.json", res.StructuredContent)
	var body struct {
		Options []struct {
			Value     string `json:"value"`
			Hint      string `json:"hint"`
			Suggested bool   `json:"suggested"`
		} `json:"options"`
	}
	if err := json.Unmarshal(res.StructuredContent, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Options) != 2 {
		t.Fatalf("expected 2 GitLab hosts (github.com excluded), got %+v", body.Options)
	}
	if body.Options[0].Value != "https://"+testHostA || !body.Options[0].Suggested || !strings.Contains(body.Options[0].Hint, "2 projects") {
		t.Fatalf("unexpected first host option: %+v", body.Options[0])
	}

	// Empty baseUrl with single GitLab remote auto-selects it and succeeds.
	srv, _, _, _ := newFakeGitLab(t)
	cSingle := startGitLab(t, pluginDir, srv.URL, "test-gl-token", []action.PluginProjectInfo{
		{ID: 1, Name: "backend", Path: "/srv/proj/backend", Remotes: map[string]string{"origin": "git@" + testHostA + ":team/sub/backend.git"}},
	}, map[string]any{})
	chipRes, err := cSingle.CallTool(ctx, "view_chip", nil)
	if err != nil || chipRes.IsError {
		t.Fatalf("single auto-host failed: res=%+v err=%v", chipRes, err)
	}
	hs.validate(t, "chip.schema.json", chipRes.StructuredContent)

	// Empty baseUrl with multiple GitLab hosts returns a clear error.
	cMulti := startGitLab(t, pluginDir, srv.URL, "test-gl-token", []action.PluginProjectInfo{
		{ID: 1, Name: "a1", Path: "/srv/a1", Remotes: map[string]string{"origin": "git@" + testHostA + ":team/a1.git"}},
		{ID: 2, Name: "b1", Path: "/srv/b1", Remotes: map[string]string{"origin": "git@" + testHostB + ":org/b1.git"}},
	}, map[string]any{})
	multiRes, err := cMulti.CallTool(ctx, "view_chip", nil)
	if err != nil || !multiRes.IsError || !strings.Contains(multiRes.Content[0].Text, "choose GitLab URL in settings") {
		t.Fatalf("expected multiple-host error, got res=%+v err=%v", multiRes, err)
	}

	// Empty baseUrl with zero GitLab hosts returns a clear error.
	cNone := startGitLab(t, pluginDir, srv.URL, "test-gl-token", []action.PluginProjectInfo{
		{ID: 1, Name: "gh", Path: "/srv/gh", Remotes: map[string]string{"origin": "git@github.com:acme/gh.git"}},
	}, map[string]any{})
	noneRes, err := cNone.CallTool(ctx, "view_chip", nil)
	if err != nil || !noneRes.IsError || !strings.Contains(noneRes.Content[0].Text, "no GitLab host") {
		t.Fatalf("expected zero-host error, got res=%+v err=%v", noneRes, err)
	}
}

func TestGitLabPluginListProjects(t *testing.T) {
	hs := loadHostSchemas(t)
	var pages []string
	var mu sync.Mutex
	var authOK atomic.Bool
	authOK.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-gl-token" {
			authOK.Store(false)
			http.Error(w, `{"message":"Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		ep := r.URL.EscapedPath()
		switch ep {
		case "/api/v4/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "username": "dev"})
		case "/api/v4/projects":
			page := r.URL.Query().Get("page")
			mu.Lock()
			pages = append(pages, page)
			mu.Unlock()
			switch page {
			case "1":
				w.Header().Set("X-Next-Page", "2")
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 1, "path_with_namespace": "team/sub/api", "visibility": "private", "namespace": map[string]any{"full_path": "team/sub"}},
					{"id": 2, "path_with_namespace": "team/dup", "visibility": "internal", "namespace": map[string]any{"full_path": "team"}},
				})
			case "2":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 2, "path_with_namespace": "team/dup", "visibility": "internal", "namespace": map[string]any{"full_path": "team"}},
					{"id": 3, "path_with_namespace": "team/sub/new-web", "visibility": "private", "namespace": map[string]any{"full_path": "team/sub"}},
				})
			default:
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			}
		case "/api/v4/projects/team%2Fsub%2Fold-web":
			http.Redirect(w, r, "/api/v4/projects/team%2Fsub%2Fnew-web", http.StatusMovedPermanently)
		case "/api/v4/projects/team%2Fsub%2Fnew-web":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 3, "path_with_namespace": "team/sub/new-web", "visibility": "private",
				"namespace": map[string]any{"full_path": "team/sub"},
			})
		case "/api/v4/projects/dev%2Fdeleted":
			http.Error(w, `{"message":"404 Project Not Found"}`, http.StatusNotFound)
		case "/api/v4/projects/other%2Fhidden":
			http.Error(w, `{"message":"404 Project Not Found"}`, http.StatusNotFound)
		case "/api/v4/projects/other%2Fdenied":
			http.Error(w, `{"message":"403 Forbidden"}`, http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)
	c := startGitLab(t, pluginDir, srv.URL, "test-gl-token", []action.PluginProjectInfo{
		{ID: 1, Name: "api", Path: "/srv/api", Remotes: map[string]string{"origin": "git@" + testHostA + ":team/sub/api.git"}},
		{ID: 2, Name: "web", Path: "/srv/web", Remotes: map[string]string{"origin": "git@" + testHostA + ":team/sub/old-web.git"}},
		{ID: 3, Name: "deleted", Path: "/srv/deleted", Remotes: map[string]string{"origin": "git@" + testHostA + ":dev/deleted.git"}},
		{ID: 4, Name: "hidden", Path: "/srv/hidden", Remotes: map[string]string{"origin": "git@" + testHostA + ":other/hidden.git"}},
		{ID: 5, Name: "denied", Path: "/srv/denied", Remotes: map[string]string{"origin": "git@" + testHostA + ":other/denied.git"}},
	}, map[string]any{"baseUrl": testURLA})

	res, err := c.CallTool(context.Background(), "list_projects", nil)
	if err != nil || res.IsError {
		t.Fatalf("list_projects: res=%+v err=%v", res, err)
	}
	if !authOK.Load() {
		t.Fatal("Authorization Bearer token missing on request or redirect")
	}
	hs.validate(t, "options.schema.json", res.StructuredContent)
	mu.Lock()
	gotPages := slices.Clone(pages)
	mu.Unlock()
	if !slices.Equal(gotPages, []string{"1", "2"}) {
		t.Fatalf("pages = %v, want [1 2]", gotPages)
	}
	var body struct {
		Options []struct {
			Value       string `json:"value"`
			Group       string `json:"group"`
			Hint        string `json:"hint"`
			Suggested   bool   `json:"suggested"`
			Unavailable bool   `json:"unavailable"`
		} `json:"options"`
	}
	if err := json.Unmarshal(res.StructuredContent, &body); err != nil {
		t.Fatal(err)
	}
	byVal := map[string]struct {
		Group, Hint            string
		Suggested, Unavailable bool
	}{}
	for _, opt := range body.Options {
		if _, dup := byVal[opt.Value]; dup {
			t.Fatalf("duplicate option value %q", opt.Value)
		}
		byVal[opt.Value] = struct {
			Group, Hint            string
			Suggested, Unavailable bool
		}{opt.Group, opt.Hint, opt.Suggested, opt.Unavailable}
	}
	if len(byVal) != 6 {
		t.Fatalf("got %d options, want 6: %+v", len(byVal), body.Options)
	}
	if !byVal["team/sub/api"].Suggested || byVal["team/sub/api"].Group != "team/sub" {
		t.Fatalf("unexpected subgroup option: %+v", byVal["team/sub/api"])
	}
	if _, hasOld := byVal["team/sub/old-web"]; hasOld {
		t.Fatalf("redirected old-web must merge into new-web: %+v", body.Options)
	}
	nw := byVal["team/sub/new-web"]
	if !nw.Suggested || nw.Unavailable || !strings.Contains(nw.Hint, "renamed from team/sub/old-web") {
		t.Fatalf("unexpected redirected option: %+v", nw)
	}
	if !byVal["dev/deleted"].Unavailable || byVal["dev/deleted"].Hint != ownNotFoundProjectHint {
		t.Fatalf("unexpected own 404 option: %+v", byVal["dev/deleted"])
	}
	if !byVal["other/hidden"].Unavailable || byVal["other/hidden"].Hint != foreignNotFoundProjectHint {
		t.Fatalf("unexpected foreign 404 option: %+v", byVal["other/hidden"])
	}
	if !byVal["other/denied"].Unavailable || byVal["other/denied"].Hint != noAccessProjectHint {
		t.Fatalf("unexpected 403 option: %+v", byVal["other/denied"])
	}
}

func TestGitLabPluginChipCISegment(t *testing.T) {
	hs := loadHostSchemas(t)
	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)

	runServer := func(t *testing.T, pipelines []map[string]any) *plugin.Client {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.EscapedPath() {
			case "/api/v4/user":
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "username": "dev"})
			case "/api/v4/merge_requests":
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			case "/api/v4/projects/team%2Fapp/merge_requests":
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			case "/api/v4/projects/team%2Fapp/pipelines":
				_ = json.NewEncoder(w).Encode(pipelines)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return startGitLab(t, pluginDir, srv.URL, "test-gl-token", []action.PluginProjectInfo{
			{ID: 1, Name: "app", Path: "/srv/app", Remotes: map[string]string{"origin": "git@" + testHostA + ":team/app.git"}},
		}, map[string]any{"baseUrl": testURLA})
	}

	callChip := func(t *testing.T, c *plugin.Client) (val, tone, view string) {
		t.Helper()
		res, err := c.CallTool(context.Background(), "view_chip", nil)
		if err != nil || res.IsError {
			t.Fatalf("view_chip: res=%+v err=%v", res, err)
		}
		hs.validate(t, "chip.schema.json", res.StructuredContent)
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
		return chip.Segments[1].Value, chip.Segments[1].Tone, chip.Segments[1].View
	}

	makePL := func(id int64, name, ref, status, createdAt string) map[string]any {
		return map[string]any{
			"id": id, "iid": id, "name": name, "ref": ref, "status": status,
			"created_at": createdAt, "updated_at": createdAt, "sha": "abcdef123456",
		}
	}

	t.Run("failed then green yields 0 idle and preserves history", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makePL(2, "CI", "main", "success", recentRFC3339(1*time.Hour)),
			makePL(1, "CI", "main", "failed", recentRFC3339(2*time.Hour)),
		})
		v, tone, view := callChip(t, c)
		if v != "0" || tone != "idle" || view != "pipelines" {
			t.Fatalf("got (%q, %q, %q), want (0, idle, pipelines)", v, tone, view)
		}
		plRes, err := c.CallTool(context.Background(), "view_pipelines", nil)
		if err != nil || plRes.IsError {
			t.Fatalf("view_pipelines: res=%+v err=%v", plRes, err)
		}
		var body struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(plRes.StructuredContent, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 2 {
			t.Fatalf("expected 2 historical pipelines, got %d", len(body.Items))
		}
	})

	t.Run("latest failed per pair gives bad tone", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makePL(11, "CI", "main", "failed", recentRFC3339(1*time.Hour)),
			makePL(10, "CI", "main", "failed", recentRFC3339(2*time.Hour)),
			makePL(12, "Deploy", "main", "failed", recentRFC3339(90*time.Minute)),
			makePL(14, "CI", "feat/ok", "success", recentRFC3339(50*time.Minute)),
			makePL(13, "CI", "feat/ok", "failed", recentRFC3339(3*time.Hour)),
		})
		v, tone, _ := callChip(t, c)
		if v != "2" || tone != "bad" {
			t.Fatalf("got (%q, %q), want (2, bad)", v, tone)
		}
	})

	t.Run("active without current failure stays idle", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makePL(21, "CI", "main", "success", recentRFC3339(1*time.Hour)),
			makePL(20, "CI", "main", "failed", recentRFC3339(2*time.Hour)),
			makePL(22, "CI", "feat/run", "running", recentRFC3339(55*time.Minute)),
			makePL(23, "Deploy", "feat/q", "pending", recentRFC3339(54*time.Minute)),
		})
		v, tone, _ := callChip(t, c)
		if v != "2" || tone != "idle" {
			t.Fatalf("got (%q, %q), want (2, idle)", v, tone)
		}
	})

	t.Run("current failure plus active gives sum and bad tone", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makePL(31, "CI", "main", "failed", recentRFC3339(1*time.Hour)),
			makePL(32, "Deploy", "feat/live", "running", recentRFC3339(55*time.Minute)),
			makePL(33, "Lint", "feat/retry", "running", recentRFC3339(50*time.Minute)),
			makePL(30, "Lint", "feat/retry", "failed", recentRFC3339(2*time.Hour)),
		})
		v, tone, _ := callChip(t, c)
		if v != "3" || tone != "bad" {
			t.Fatalf("got (%q, %q), want (3, bad)", v, tone)
		}
	})

	t.Run("stale failure older than 7 days yields 0 idle and preserves history", func(t *testing.T) {
		c := runServer(t, []map[string]any{
			makePL(40, "CI", "main", "failed", recentRFC3339(8*24*time.Hour)),
		})
		v, tone, view := callChip(t, c)
		if v != "0" || tone != "idle" || view != "pipelines" {
			t.Fatalf("got (%q, %q, %q), want (0, idle, pipelines)", v, tone, view)
		}
		plRes, err := c.CallTool(context.Background(), "view_pipelines", nil)
		if err != nil || plRes.IsError {
			t.Fatalf("view_pipelines: res=%+v err=%v", plRes, err)
		}
		var body struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(plRes.StructuredContent, &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 1 {
			t.Fatalf("expected 1 stale historical pipeline, got %d", len(body.Items))
		}
	})
}

func TestGitLabClientETag304(t *testing.T) {
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_PLUGIN_SECRETS_DIR", secretsDir)

	var hits, notModified atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"gl-v1"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"gl-v1"`)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 7, "name": "CI", "ref": "main", "status": "success"}})
	}))
	defer srv.Close()
	t.Setenv(envAPIBase, srv.URL)

	cli := newGLClient()
	ctx := context.Background()
	p1, err := cli.ListPipelines(ctx, testURLA, "team/sub/app", "", 10)
	if err != nil || len(p1) != 1 || p1[0].ID != 7 {
		t.Fatalf("first fetch failed: %+v err=%v", p1, err)
	}
	p2, err := cli.ListPipelines(ctx, testURLA, "team/sub/app", "", 10)
	if err != nil || len(p2) != 1 || p2[0].ID != 7 {
		t.Fatalf("304 fetch failed: %+v err=%v", p2, err)
	}
	if notModified.Load() != 1 {
		t.Fatalf("expected 1 conditional 304 response, got %d", notModified.Load())
	}
	cli.InvalidateProject("team/sub/app")
	if _, err := cli.ListPipelines(ctx, testURLA, "team/sub/app", "", 10); err != nil {
		t.Fatal(err)
	}
	if notModified.Load() != 1 || hits.Load() != 3 {
		t.Fatalf("expected ETag cleared after InvalidateProject (hits=3, notModified=1), got hits=%d notModified=%d", hits.Load(), notModified.Load())
	}
}

func TestGitLabClientCrossHostRedirectStripsToken(t *testing.T) {
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("secret1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_PLUGIN_SECRETS_DIR", secretsDir)

	var ssoHit atomic.Bool
	var leakedAuth, leakedPrivate atomic.Value
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("listen localhost: %v", err)
	}
	ssoSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ssoHit.Store(true)
		leakedAuth.Store(r.Header.Get("Authorization"))
		leakedPrivate.Store(r.Header.Get("PRIVATE-TOKEN"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1,"username":"dev"}`))
	}))
	ssoSrv.Listener = ln
	ssoSrv.Start()
	defer ssoSrv.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	redirectTarget := fmt.Sprintf("http://localhost:%d/login", port)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret1" && r.Header.Get("PRIVATE-TOKEN") != "secret1" {
			http.Error(w, `{"message":"expected token on API host"}`, http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, redirectTarget, http.StatusFound)
	}))
	defer apiSrv.Close()
	t.Setenv(envAPIBase, apiSrv.URL)

	cli := newGLClient()
	if _, err := cli.Viewer(context.Background(), testURLA); err != nil {
		t.Fatalf("Viewer across redirect: %v", err)
	}
	if !ssoHit.Load() {
		t.Fatal("redirect target was not called")
	}
	if got, _ := leakedAuth.Load().(string); got != "" {
		t.Fatalf("Authorization header leaked to cross-host redirect target: %q", got)
	}
	if got, _ := leakedPrivate.Load().(string); got != "" {
		t.Fatalf("PRIVATE-TOKEN header leaked to cross-host redirect target: %q", got)
	}
}
