package hostpaths_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"aacpanel/internal/guards"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/install"
	"aacpanel/internal/observer"
	"aacpanel/internal/sessionfile"
	"aacpanel/internal/stream"
)

func isolate(t *testing.T) string {
	t.Helper()
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if strings.HasPrefix(key, "AACP_") || strings.HasPrefix(key, "XDG_") {
			t.Setenv(key, "")
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

// here is the resolver of the process environment, as the installer takes it.
func here() hostpaths.Paths { return hostpaths.New(os.Getenv) }

func resolved() map[string]string {
	return map[string]string{
		"root": here().Root(), "host": hostpaths.HostState(),
		"host_env": hostpaths.HostEnv(), "tls_answers": here().TLSAnswers(),
		"lego": here().Lego(), "state": hostpaths.State(),
		"stream": hostpaths.Stream(), "files": hostpaths.Files(),
		"cache": hostpaths.Cache(), "install": here().Install(),
		"install_cache": here().InstallCache(), "executor": here().Executor(),
	}
}

func TestLayouts(t *testing.T) {
	raw, err := os.ReadFile("testdata/layouts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string
		Env    map[string]string
		Marker *string
		Layout int
		Want   map[string]string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			home := isolate(t)
			expand := func(s string) string { return strings.ReplaceAll(s, "${home}", home) }
			for key, value := range c.Env {
				t.Setenv(key, expand(value))
			}
			if c.Marker != nil {
				if err := os.MkdirAll(here().Root(), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(here().Root(), "layout"), []byte(*c.Marker), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want := map[string]string{}
			for key, value := range c.Want {
				want[key] = expand(value)
			}
			if got := here().Layout(); got != c.Layout {
				t.Errorf("layout = %d, want %d", got, c.Layout)
			}
			if got := resolved(); !reflect.DeepEqual(got, want) {
				for key, value := range want {
					if got[key] != value {
						t.Errorf("%s = %q, want %q", key, got[key], value)
					}
				}
			}
			consumers := map[string]string{
				"guards": guards.Home(), "roles": sessionfile.Dir("roles"),
				"observer": observer.Dir(), "stream": stream.NamedPath("thread"),
				"hostcfg":      hostcfg.LoadFrom(filepath.Join(home, "missing.env")).StateDir,
				"hostcfg_path": hostcfg.Path(), "install": install.StateDir(os.Getenv),
				"install_cache": install.CacheDir(os.Getenv),
			}
			for key, value := range map[string]string{
				"guards": want["state"], "roles": filepath.Join(want["state"], "roles"),
				"observer": filepath.Join(want["state"], "observers"),
				"stream":   filepath.Join(want["stream"], "named", "thread.json"),
				"hostcfg":  want["host"], "hostcfg_path": want["host_env"],
				"install": want["install"], "install_cache": want["install_cache"],
			} {
				if consumers[key] != value {
					t.Errorf("consumer %s = %q, want %q", key, consumers[key], value)
				}
			}
		})
	}
}

func TestMarkerMustBeAReadableFile(t *testing.T) {
	isolate(t)
	if err := os.MkdirAll(filepath.Join(here().Root(), "layout"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := here().Layout(); got != 0 {
		t.Fatalf("a directory selected layout %d", got)
	}
	if got := hostpaths.PluginDev(); got != filepath.Join(hostpaths.State(), "plugins-dev") {
		t.Fatalf("PluginDev() = %q, want under State()/plugins-dev", got)
	}
}

func TestResolverDoesNotCreateItsPaths(t *testing.T) {
	home := isolate(t)
	resolved()
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("resolving paths changed the home: %v, %v", entries, err)
	}
}

func TestExplicitHomeAndOwnerDescription(t *testing.T) {
	home := isolate(t)
	p := hostpaths.New(func(key string) string {
		return map[string]string{"HOME": "/wrong", "AACP_HOST_HOME": "/srv/owner"}[key]
	}).WithHome(home)
	if got := p.Executor(); got != filepath.Join(home, "bin", "aacpanel-exec") {
		t.Fatal(got)
	}
	if got := p.OwnerHome("u"); got != "/srv/owner" {
		t.Fatal(got)
	}
	if got := hostpaths.New(func(string) string { return "" }).OwnerHome("u"); got != "/home/u" {
		t.Fatal(got)
	}
	if got := p.Plugins(); got != filepath.Join(home, ".aacpanel", "plugins") {
		t.Fatalf("plugins = %q", got)
	}
	if got := p.PluginState(); got != filepath.Join(home, ".local", "state", "aacpanel", "plugins") {
		t.Fatalf("plugin state = %q", got)
	}
	if got := p.PluginContext(); got != filepath.Join(home, ".local", "state", "aacpanel", "plugins-ctx") {
		t.Fatalf("plugin context = %q", got)
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("plugin path resolution created directories: %v, %v", entries, err)
	}
}

func TestPersistentPathsAreNotHardcodedOutsideResolvers(t *testing.T) {
	root := filepath.Join("..", "..")
	forbidden := []string{".local/state/aacpanel", ".local/share/aacpanel", ".config/aacpanel", "/var/lib/aacpanel", "bin/aacpanel-exec"}
	for _, dir := range []string{"internal", "cmd", "agent"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "__pycache__" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			if rel == "agent/paths.py" || strings.HasPrefix(rel, "internal/hostpaths/") ||
				strings.HasSuffix(path, "_test.go") || strings.HasPrefix(d.Name(), "test_") ||
				(filepath.Ext(path) != ".go" && filepath.Ext(path) != ".py" && filepath.Ext(path) != ".sh") {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, literal := range forbidden {
				if strings.Contains(string(raw), literal) {
					t.Errorf("%s hardcodes %q", rel, literal)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
