package sdk

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestLoadContextAndDiscoverRepos(t *testing.T) {
	dir := t.TempDir()
	ctxFile := filepath.Join(dir, "context.json")
	settingsFile := filepath.Join(dir, "settings.json")

	ctxJSON := `{
		"contour": "acme",
		"instance": "github_acme",
		"settings": { "repos": ["old/repo"] },
		"projects": [
			{
				"name": "backend",
				"path": "/srv/proj/backend",
				"remotes": [
					{ "name": "origin", "url": "git@github.com:acme/backend.git" },
					"https://github.com/acme/shared.git",
					"git@gitlab.com:acme/ignored.git"
				]
			},
			{
				"name": "web",
				"path": "/srv/proj/web",
				"remote": "ssh://git@github.com/acme/web"
			}
		]
	}`
	if err := os.WriteFile(ctxFile, []byte(ctxJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsFile, []byte(`{"repos":["acme/override"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvContextFile, ctxFile)
	t.Setenv(EnvSettingsFile, settingsFile)

	ctx, err := LoadContext()
	if err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	if got := StringSliceSetting(ctx.Settings, "repos"); !slices.Equal(got, []string{"acme/override"}) {
		t.Errorf("settings repos = %v, want [acme/override]", got)
	}
	wantRepos := []string{"acme/backend", "acme/shared", "acme/web"}
	if got := DiscoverHostRepos(ctx, "github.com"); !slices.Equal(got, wantRepos) {
		t.Errorf("DiscoverHostRepos = %v, want %v", got, wantRepos)
	}
}

func TestReadSecretPrecedenceAndMissing(t *testing.T) {
	t.Setenv("AACP_PLUGIN_SECRET_TOKEN_FILE", "")
	t.Setenv(EnvSecretsDir, "")
	t.Setenv("CREDENTIALS_DIRECTORY", "")

	if _, err := ReadSecret("token"); !errors.Is(err, ErrSecretMissing) {
		t.Fatalf("expected ErrSecretMissing, got %v", err)
	}

	credDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(credDir, "token"), []byte("from-cred\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CREDENTIALS_DIRECTORY", credDir)
	if got, err := ReadSecret("token"); err != nil || got != "from-cred" {
		t.Fatalf("CREDENTIALS_DIRECTORY read = %q, %v", got, err)
	}

	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("from-dir\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvSecretsDir, secretsDir)
	if got, err := ReadSecret("token"); err != nil || got != "from-dir" {
		t.Fatalf("EnvSecretsDir read = %q, %v", got, err)
	}

	explicit := filepath.Join(t.TempDir(), "custom-token")
	if err := os.WriteFile(explicit, []byte("from-explicit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_PLUGIN_SECRET_TOKEN_FILE", explicit)
	if got, err := ReadSecret("token"); err != nil || got != "from-explicit" {
		t.Fatalf("explicit file read = %q, %v", got, err)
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
