package stream

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The file of the menu is the one the collector reads (agent/test_models.py
// reads the same sample): named by the hash of the config directory, holding
// what claude takes, the model it stands for and how claude names it, and
// nothing of what a model takes — that is the traits'.
func TestTheMenuIsKeptWhereTheCollectorReadsIt(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	raw, err := os.ReadFile("testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var sample struct {
		ConfigDir  string          `json:"configDir"`
		Path       string          `json:"path"`
		At         int64           `json:"at"`
		Initialize json.RawMessage `json:"initialize"`
		File       Catalog         `json:"file"`
	}
	if err := json.Unmarshal(raw, &sample); err != nil {
		t.Fatal(err)
	}
	if err := keepCatalog(sample.ConfigDir, sample.Initialize, time.Unix(sample.At, 0)); err != nil {
		t.Fatal(err)
	}
	path := CatalogPath(sample.ConfigDir)
	if rel, _ := filepath.Rel(keptDir(), path); rel != sample.Path {
		t.Fatalf("the menu is kept at %s, the collector reads %s", rel, sample.Path)
	}
	if got := readCatalog(t, sample.ConfigDir); !reflect.DeepEqual(got, sample.File) {
		t.Errorf("the menu kept is %+v, the collector reads %+v", got, sample.File)
	}
}

// A handshake keeps the menu claude gave in the file of the account the
// session runs on — the one the wrapper of the contours picked, not the one
// the holder started claude with — and the next handshake of that account
// replaces it whole: a model the account no longer offers leaves the list.
// Another account keeps a file of its own.
func TestTheHandshakeKeepsTheMenuOfItsAccount(t *testing.T) {
	state, work, home := t.TempDir(), t.TempDir(), t.TempDir()
	handshake := func(env []string, menu string) {
		t.Helper()
		r := start(t, func(spec *Spec) {
			t.Setenv("XDG_STATE_HOME", state)
			spec.Intent = "the menu is kept"
			spec.Env = append(append(environWithout("CLAUDE_CONFIG_DIR", "HOME"), env...), "FAKE_MODELS="+menu)
		})
		// The opening message goes once the menu is written.
		r.eventually("the menu is kept")
		r.stop()
	}

	handshake([]string{"HOME=" + home, "FAKE_WRAPPER_ACCOUNT=" + work}, `[
		{"value":"opus","resolvedModel":"claude-opus-5-5","displayName":"Opus 5.5","description":"Most capable"},
		{"value":"claude-fable-5-1","resolvedModel":"claude-fable-5-1","displayName":"Fable 5.1"},
		{"value":"haiku","resolvedModel":"claude-haiku-4-5-20251001","displayName":"Haiku 4.5"}]`)
	if got := values(readCatalog(t, work)); got != "opus>claude-opus-5-5 claude-fable-5-1>claude-fable-5-1 haiku>claude-haiku-4-5-20251001" {
		t.Fatalf("the menu of the account the wrapper picked reads %q", got)
	}
	if _, err := os.Stat(CatalogPath(filepath.Join(home, ".claude"))); err == nil {
		t.Error("the menu was kept for the account claude was started with, not the one it runs on")
	}
	if raw, _ := os.ReadFile(CatalogPath(work)); strings.Contains(string(raw), work) {
		t.Errorf("the menu names the home of its account: %s", raw)
	}

	handshake([]string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + work}, `[
		{"value":"sonnet","resolvedModel":"claude-sonnet-5","displayName":"Sonnet 5"}]`)
	if got := values(readCatalog(t, work)); got != "sonnet>claude-sonnet-5" {
		t.Fatalf("the second handshake of the account left %q: the menu was not replaced", got)
	}

	handshake([]string{"HOME=" + home}, `[
		{"value":"opus[1m]","resolvedModel":"claude-opus-5-5[1m]","displayName":"Opus (1M context)"}]`)
	if got := values(readCatalog(t, filepath.Join(home, ".claude"))); got != "opus[1m]>claude-opus-5-5[1m]" {
		t.Errorf("the default account under HOME keeps %q", got)
	}
	if got := values(readCatalog(t, work)); got != "sonnet>claude-sonnet-5" {
		t.Errorf("another account's handshake changed the menu of this one to %q", got)
	}
}

// A session started on a link to the home of its account keeps the menu
// under the home itself, where the collector looks for it: the registry of
// the contours names the home, and the link is another way to it.
func TestTheMenuOfAHomeReachedThroughALinkIsKeptUnderTheHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "evirma")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	if err := keepCatalog(link, json.RawMessage(`{"models":[{"value":"opus","resolvedModel":"claude-opus-5-5"}]}`), time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(home))
	want := filepath.Join(keptDir(), "catalogs", hex.EncodeToString(sum[:16])+".json")
	if _, err := os.Stat(want); err != nil {
		t.Errorf("the menu of a session started on a link is not under its home, where the collector reads it: %v", err)
	}
}

// A handshake that names no models, or a session whose account is not known,
// leaves the menu as it was.
func TestAHandshakeWithoutModelsKeepsTheMenu(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	if err := keepCatalog(dir, json.RawMessage(`{"models":[{"value":"haiku","resolvedModel":"claude-haiku-4-5-20251001"}]}`), time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	for _, init := range []string{`{"models":[]}`, `{}`, `not json`, ``} {
		if err := keepCatalog(dir, json.RawMessage(init), time.Unix(200, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if got := readCatalog(t, dir); got.At != 100 || values(got) != "haiku>claude-haiku-4-5-20251001" {
		t.Errorf("a handshake without models changed the menu to %+v", got)
	}
	if err := keepCatalog("", json.RawMessage(`{"models":[{"value":"opus"}]}`), time.Unix(300, 0)); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(CatalogPath(dir))); len(entries) != 1 {
		t.Errorf("a session of no known account kept a menu: %d files", len(entries))
	}
}

func TestTheConfigDirOfClaudeIsItsOwnOrTheDefault(t *testing.T) {
	for _, c := range []struct {
		env  []string
		want string
	}{
		{[]string{"HOME=/h", "CLAUDE_CONFIG_DIR=/acct"}, "/acct"},
		{[]string{"HOME=/h"}, "/h/.claude"},
		{[]string{"HOME=/h", "CLAUDE_CONFIG_DIR="}, "/h/.claude"},
		{[]string{"HOME=/h", "CLAUDE_CONFIG_DIR=acct"}, ""},
		{nil, ""},
	} {
		if got := configDirOf(c.env); got != c.want {
			t.Errorf("configDirOf(%q) = %q, want %q", c.env, got, c.want)
		}
	}
}

func readCatalog(t *testing.T, configDir string) Catalog {
	t.Helper()
	raw, err := os.ReadFile(CatalogPath(configDir))
	if err != nil {
		t.Fatalf("no menu for %s: %v", configDir, err)
	}
	var got Catalog
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("the menu is not JSON: %v", err)
	}
	return got
}

func values(c Catalog) string {
	var out []string
	for _, m := range c.Models {
		out = append(out, m.Value+">"+m.ID)
	}
	return strings.Join(out, " ")
}

// environWithout is the environment of the test with the variables named
// left out: a session the panel started carries an account of its own.
func environWithout(names ...string) []string {
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, n := range names {
			drop = drop || name == n
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}
