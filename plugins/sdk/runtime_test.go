package sdk

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"aacpanel/internal/action"
)

func TestLoadContextMatchesHostContract(t *testing.T) {
	dir := t.TempDir()
	ctxFile := filepath.Join(dir, "context.json")

	pctx := action.PluginContext{
		ContourID:   7,
		ContourName: "acme",
		Projects: []action.PluginProjectInfo{
			{
				ID:   1,
				Name: "backend",
				Path: "/srv/proj/backend",
				Remotes: map[string]string{
					"origin":   "git@github.com:acme/backend.git",
					"upstream": "https://github.com/acme/shared.git",
					"mirror":   "git@gitlab.com:acme/ignored.git",
				},
			},
			{
				ID:   2,
				Name: "nested-tool",
				Path: "/srv/proj/backend/tools/cli",
				Remotes: map[string]string{
					"origin": "ssh://git@github.com/acme/cli",
				},
			},
			{
				ID:   3,
				Name: "backend-docs",
				Path: "/srv/proj/backend-docs",
			},
		},
		Sessions: []action.PluginSessionInfo{
			{Name: "be-root", CWD: "/srv/proj/backend", Branch: "feat/LMS-1234-auth", Agent: "claude"},
			{Name: "be-sub", CWD: "/srv/proj/backend/internal/auth", Branch: "feat/LMS-1234-auth", Agent: "codex"},
			{Name: "be-fix", CWD: "/srv/proj/backend/pkg", Branch: "fix/retry", Agent: "claude"},
			{Name: "cli", CWD: "/srv/proj/backend/tools/cli/cmd", Branch: "feat/cli", Agent: "agy"},
			{Name: "docs", CWD: "/srv/proj/backend-docs", Branch: "docs/main", Agent: "claude"},
			{Name: "outside", CWD: "/srv/other", Branch: "ignored/branch", Agent: "claude"},
		},
	}
	payload := struct {
		action.PluginContext
		Settings map[string]any `json:"settings"`
	}{
		PluginContext: pctx,
		Settings:      map[string]any{"repos": []string{"acme/override"}},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctxFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("AACP_PLUGIN_ID", "github")
	t.Setenv("AACP_PLUGIN_INSTANCE", "github_acme")
	t.Setenv("AACP_PLUGIN_CONTOUR", "fallback-contour")
	t.Setenv("AACP_PLUGIN_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("AACP_PLUGIN_SECRETS_DIR", filepath.Join(dir, "secrets"))
	t.Setenv("AACP_PLUGIN_CONTEXT_FILE", ctxFile)

	ctx, err := LoadContext()
	if err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	if ctx.PluginID != "github" || ctx.Instance != "github_acme" {
		t.Errorf("identity = (%q, %q), want (github, github_acme)", ctx.PluginID, ctx.Instance)
	}
	if ctx.ContourID != 7 || ctx.ContourName != "acme" {
		t.Errorf("contour = (%d, %q), want (7, acme)", ctx.ContourID, ctx.ContourName)
	}
	if got := StringSliceSetting(ctx.Settings, "repos"); !slices.Equal(got, []string{"acme/override"}) {
		t.Errorf("settings repos = %v, want [acme/override]", got)
	}
	wantRepos := []string{"acme/backend", "acme/cli", "acme/shared"}
	if got := DiscoverHostRepos(ctx, "github.com"); !slices.Equal(got, wantRepos) {
		t.Errorf("DiscoverHostRepos = %v, want %v", got, wantRepos)
	}
	if got := ctx.Projects[0].Branches; !slices.Equal(got, []string{"feat/LMS-1234-auth", "fix/retry"}) {
		t.Errorf("backend branches = %v, want [feat/LMS-1234-auth fix/retry]", got)
	}
	if got := ctx.Projects[1].Branches; !slices.Equal(got, []string{"feat/cli"}) {
		t.Errorf("nested-tool branches = %v, want [feat/cli]", got)
	}
	if got := ctx.Projects[2].Branches; !slices.Equal(got, []string{"docs/main"}) {
		t.Errorf("backend-docs branches = %v, want [docs/main]", got)
	}
}

func TestLoadContextContourEnvFallback(t *testing.T) {
	ctxFile := filepath.Join(t.TempDir(), "context.json")
	if err := os.WriteFile(ctxFile, []byte(`{"contourId":3,"contourName":"","projects":[],"sessions":[],"settings":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvContour, "acme")
	t.Setenv(EnvContextFile, ctxFile)

	ctx, err := LoadContext()
	if err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	if ctx.ContourName != "acme" {
		t.Fatalf("ContourName = %q, want acme", ctx.ContourName)
	}
}

func TestReadSecret(t *testing.T) {
	t.Setenv(EnvSecretsDir, "")
	if _, err := ReadSecret("token"); !errors.Is(err, ErrSecretMissing) {
		t.Fatalf("unset dir: expected ErrSecretMissing, got %v", err)
	}

	secretsDir := t.TempDir()
	t.Setenv(EnvSecretsDir, secretsDir)
	if _, err := ReadSecret("token"); !errors.Is(err, ErrSecretMissing) {
		t.Fatalf("missing file: expected ErrSecretMissing, got %v", err)
	}

	tokenPath := filepath.Join(secretsDir, "token")
	if err := os.WriteFile(tokenPath, []byte("\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSecret("token"); !errors.Is(err, ErrSecretMissing) {
		t.Fatalf("empty file: expected ErrSecretMissing, got %v", err)
	}

	if err := os.WriteFile(tokenPath, []byte("from-dir\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadSecret("token"); err != nil || got != "from-dir" {
		t.Fatalf("ReadSecret = %q, %v", got, err)
	}
}

func TestParseGitRemoteRepo(t *testing.T) {
	cases := []struct {
		raw   string
		host  string
		owner string
		repo  string
		ok    bool
	}{
		{"git@github.com:acme/backend.git", "github.com", "acme", "backend", true},
		{"ssh://git@github.com/acme/backend.git", "github.com", "acme", "backend", true},
		{"https://github.com/acme/backend/", "github.com", "acme", "backend", true},
		{"https://user@github.com/acme/backend.git", "github.com", "acme", "backend", true},
		{"git@gitlab.com:acme/backend.git", "github.com", "", "", false},
		{"https://github.com/only-owner", "github.com", "", "", false},
		{"git@github.com:../escape.git", "github.com", "", "", false},
	}
	for _, tc := range cases {
		owner, repo, ok := ParseGitRemoteRepo(tc.raw, tc.host)
		if ok != tc.ok || owner != tc.owner || repo != tc.repo {
			t.Errorf("ParseGitRemoteRepo(%q, %q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.raw, tc.host, owner, repo, ok, tc.owner, tc.repo, tc.ok)
		}
	}
}

func TestExtractExternalKey(t *testing.T) {
	cases := []struct {
		texts []string
		want  string
	}{
		{[]string{"Fix UTF-8 export", "feat/LMS-1234-gradebook"}, "LMS-1234"},
		{[]string{"SER-979: rotate tokens"}, "SER-979"},
		{[]string{"SHA-256 check on ISO-8601"}, ""},
		{[]string{"lowercase-12 ignored"}, ""},
	}
	for _, tc := range cases {
		if got := ExtractExternalKey(tc.texts...); got != tc.want {
			t.Errorf("ExtractExternalKey(%v) = %q, want %q", tc.texts, got, tc.want)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	if got := FormatDuration(42 * time.Second); got != "42s" {
		t.Errorf("got %q, want 42s", got)
	}
	if got := FormatDuration(4*time.Minute + 11*time.Second); got != "4m 11s" {
		t.Errorf("got %q, want 4m 11s", got)
	}
	if got := FormatDuration(2*time.Hour + 5*time.Minute); got != "2h 5m" {
		t.Errorf("got %q, want 2h 5m", got)
	}
}

func TestRuntimeSharedHelpers(t *testing.T) {
	base, host, err := NormalizeHTTPBaseURL("https://Jira.Example.net///")
	if err != nil || base != "https://Jira.Example.net" || host != "jira.example.net" {
		t.Fatalf("NormalizeHTTPBaseURL valid = (%q, %q, %v)", base, host, err)
	}
	for _, bad := range []string{"", "ftp://jira.local", "https://user:pass@jira.local", "https://bad host"} {
		if _, _, err := NormalizeHTTPBaseURL(bad); err == nil {
			t.Errorf("NormalizeHTTPBaseURL(%q) unexpectedly succeeded", bad)
		}
	}

	dir := t.TempDir()
	t.Setenv(EnvStateDir, dir)
	type sample struct {
		Name string `json:"name"`
	}
	if err := SaveStateJSON("state.json", sample{Name: "ok"}); err != nil {
		t.Fatalf("SaveStateJSON: %v", err)
	}
	var loaded sample
	if !LoadStateJSON("state.json", &loaded) || loaded.Name != "ok" {
		t.Fatalf("LoadStateJSON got %+v", loaded)
	}
	if HashSecret("a", "b") == HashSecret("ab") {
		t.Fatal("HashSecret must separate parts with NUL")
	}

	ctx := &ContourContext{
		Sessions: []SessionContext{
			{Name: "s1", Branch: "feat/LMS-1234-export"},
			{Name: "s2", Branch: "feat/LMS-12340-other"},
		},
	}
	if got := MatchSessionBranchForKey(ctx, "lms-1234"); got != "feat/LMS-1234-export" {
		t.Fatalf("MatchSessionBranchForKey = %q", got)
	}
	if got := MatchSessionBranchForKey(ctx, "LMS-123"); got != "" {
		t.Fatalf("expected no partial token match, got %q", got)
	}
}

func TestStateFileSkipsUnchangedAndWritesChanges(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvStateDir, dir)
	path := filepath.Join(dir, "state.json")

	type sample struct {
		Count int    `json:"count"`
		Note  string `json:"note,omitempty"`
	}

	sf := NewStateFile("state.json")
	if err := sf.Save(sample{Count: 1}); err != nil {
		t.Fatalf("initial Save: %v", err)
	}
	info1, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := sf.Save(sample{Count: 1}); err != nil {
		t.Fatalf("unchanged Save: %v", err)
	}
	info2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(info1, info2) {
		t.Fatal("unchanged Save must not replace state.json")
	}

	if err := sf.Save(sample{Count: 2, Note: "changed"}); err != nil {
		t.Fatalf("changed Save: %v", err)
	}
	info3, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(info2, info3) {
		t.Fatal("changed Save must atomically replace state.json")
	}

	sf2 := NewStateFile("state.json")
	var loaded sample
	if !sf2.Load(&loaded) || loaded.Count != 2 || loaded.Note != "changed" {
		t.Fatalf("Load got %+v", loaded)
	}
	if err := sf2.Save(loaded); err != nil {
		t.Fatalf("unchanged Save after Load: %v", err)
	}
	info4, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(info3, info4) {
		t.Fatal("unchanged Save after Load must not replace state.json")
	}

	// A failed rename must not record the unsaved payload as last written.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := sf2.Save(sample{Count: 3}); err == nil {
		t.Fatal("expected Save to fail when target is a directory")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := sf2.Save(sample{Count: 3}); err != nil {
		t.Fatalf("retry Save after failure: %v", err)
	}
	var retried sample
	if !NewStateFile("state.json").Load(&retried) || retried.Count != 3 {
		t.Fatalf("expected retried payload on disk, got %+v", retried)
	}
}
