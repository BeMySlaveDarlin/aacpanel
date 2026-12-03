package executor

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/launcher"
)

// signInStand is a host whose panel's root lies in the home, with the real
// programs of claude and codex where the executor finds them and a wrapper of
// each first in PATH.
func signInStand(t *testing.T) (root, wrappers string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root = filepath.Join(home, ".aacpanel")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "layout"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_ROOT", root)
	t.Setenv(codexEnv, "")
	wrappers = t.TempDir()
	for _, path := range []string{nativeClaude(), filepath.Join(standaloneCodex(), "current", "bin", "codex"),
		filepath.Join(wrappers, "claude"), filepath.Join(wrappers, "codex")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", wrappers+string(os.PathListSeparator)+os.Getenv("PATH"))
	return root, wrappers
}

func loginRequest(agent, name string) action.Request {
	r := accountRequest(action.AccountLogin, "work", agent, name)
	r.Terminal = "t-1234abcd"
	return r
}

// A sign-in opens a terminal of the panel in the home of the account, where
// the real program of its agent signs it in with the home as its
// configuration directory — never a wrapper from PATH, which may pick
// another account — and the person drives it: claude waits for the code of
// its page, codex signs in by a code from another device.
func TestASignInOpensATerminalOfThePanelOnTheHome(t *testing.T) {
	root, wrappers := signInStand(t)
	e := &Executor{}
	for _, c := range []struct{ agent, program, command string }{
		{"claude", nativeClaude(), "CLAUDE_CONFIG_DIR='%s' '%s' auth login"},
		{"codex", filepath.Join(standaloneCodex(), "current", "bin", "codex"), "CODEX_HOME='%s' '%s' login --device-auth"},
	} {
		t.Run(c.agent, func(t *testing.T) {
			mustExecute(t, e, accountRequest(action.AccountMake, "work", c.agent, "one"))
			log := fakeLauncher(t, launcher.Report{Session: "t-1234abcd"})
			fakeWindowTmux(t, nil, nil, "")
			detail, err := e.Execute(t.Context(), loginRequest(c.agent, "one"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(detail, "t-1234abcd") {
				t.Errorf("the answer %q does not name the terminal", detail)
			}
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(root, "contours", "work", c.agent, "accounts", "one")
			var spec launcher.TermSpec
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "{") {
					if err := json.Unmarshal([]byte(line), &spec); err != nil {
						t.Fatalf("the task %q does not parse: %v", line, err)
					}
				}
			}
			want := "exec env " + strings.Replace(strings.Replace(c.command, "%s", home, 1), "%s", c.program, 1)
			if spec.Session != "t-1234abcd" || spec.Dir != home || !spec.Interactive || spec.Command != want {
				t.Errorf("the terminal is %+v, want one in %s running %q driven by a person", spec, home, want)
			}
			if strings.Contains(string(raw), wrappers) {
				t.Errorf("the sign-in runs the wrapper from PATH: %s", raw)
			}
		})
	}
}

// A sign-in makes no home: one not there is refused before a terminal
// opens, as is a home that is a link out of the root and a host whose panel
// has no root of its own; a name that is no plain entry never reaches the
// host.
func TestASignInNeedsTheHomeOfItsAccount(t *testing.T) {
	root, _ := signInStand(t)
	e := &Executor{}
	log := fakeLauncher(t, launcher.Report{Session: "t-1234abcd"})
	fakeWindowTmux(t, nil, nil, "")
	if _, err := e.Execute(t.Context(), loginRequest("claude", "two")); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("a sign-in of an account with no home gave %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "contours", "work", "claude", "accounts", "two")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a sign-in made the home: %v", err)
	}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
	away := filepath.Join(root, "contours", "work", "claude", "accounts", "away")
	if err := os.Symlink(t.TempDir(), away); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Execute(t.Context(), loginRequest("claude", "away")); err == nil {
		t.Error("a sign-in opened in a home linked out of the root")
	}
	if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a terminal was started for a refused sign-in: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "layout")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Execute(t.Context(), loginRequest("claude", "one")); !errors.Is(err, action.ErrNoLayout) {
		t.Errorf("a sign-in on a host without the root gave %v", err)
	}
	for name, r := range map[string]action.Request{
		"no terminal": accountRequest(action.AccountLogin, "work", "claude", "one"),
		"up":          loginRequest("claude", ".."),
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("a sign-in with %s is taken", name)
		}
	}
}

// agy runs every home on the host's sign-in: a sign-in of an agy account
// opens no terminal, and says where agy signs in.
func TestASignInOfAnAgyAccountIsTheHosts(t *testing.T) {
	signInStand(t)
	e := &Executor{}
	log := fakeLauncher(t, launcher.Report{Session: "t-1234abcd"})
	fakeWindowTmux(t, nil, nil, "")
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "agy", "one"))
	_, err := e.Execute(t.Context(), loginRequest("agy", "one"))
	if err == nil || !strings.Contains(err.Error(), "host's sign-in") || !strings.Contains(err.Error(), "start agy on the desktop") {
		t.Errorf("a sign-in of an agy account gave %v", err)
	}
	if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a terminal was started for a sign-in of agy: %v", err)
	}
}

// A home of agy says the host's sign-in, as the last poll of agy's quota
// found it: none before the first poll, and whatever the home holds.
func TestAHomeOfAgySaysTheSignInOfTheHost(t *testing.T) {
	panelRoot(t, "1")
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	e := &Executor{}
	if home := homeOf(t, mustExecute(t, e, accountRequest(action.AccountMake, "work", "agy", "one"))); home.SignedIn {
		t.Error("a home of agy is signed in before any poll")
	}
	for _, signed := range []bool{true, false} {
		path := AgyLimitsPath(AgyHostSignIn)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{"at": 1, "signedIn": signed})
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, kind := range []action.Kind{action.AccountDrop, action.AccountGuard, action.AccountMake} {
			if got := homeOf(t, mustExecute(t, e, accountRequest(kind, "work", "agy", "one"))); got.SignedIn != signed || got.Who != "" {
				t.Errorf("%s of a home of agy on a host signed in %v says %v as %q", kind, signed, got.SignedIn, got.Who)
			}
		}
	}
}

// A look at a home says whether it is signed in, and who where the agent
// keeps it beside the sign-in, and carries nothing of the sign-in itself.
func TestALookSaysTheSignInAndNoSecret(t *testing.T) {
	panelRoot(t, "1")
	e := &Executor{}
	secrets := []string{"sk-ant-oat-secret-access", "sk-ant-ort-secret-refresh", "codex-secret-access", "codex-secret-refresh"}
	for _, c := range []struct {
		agent string
		files map[string]string
		who   string
	}{
		{"claude", map[string]string{
			".credentials.json": `{"claudeAiOauth":{"accessToken":"sk-ant-oat-secret-access","refreshToken":"sk-ant-ort-secret-refresh"}}`,
			".claude.json":      `{"oauthAccount":{"emailAddress":"someone@example.invalid"}}`,
		}, "someone@example.invalid"},
		{"codex", map[string]string{
			"auth.json": `{"tokens":{"access_token":"codex-secret-access","refresh_token":"codex-secret-refresh"}}`,
		}, ""},
	} {
		home := homeOf(t, mustExecute(t, e, accountRequest(action.AccountMake, "work", c.agent, "one")))
		if home.SignedIn || home.Who != "" {
			t.Errorf("a %s home made just now is signed in as %q", c.agent, home.Who)
		}
		for name, body := range c.files {
			if err := os.WriteFile(filepath.Join(home.Dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, kind := range []action.Kind{action.AccountDrop, action.AccountGuard, action.AccountMake} {
			detail := mustExecute(t, e, accountRequest(kind, "work", c.agent, "one"))
			if got := homeOf(t, detail); !got.SignedIn || got.Who != c.who {
				t.Errorf("%s of a signed-in %s home says %v as %q, want %q", kind, c.agent, got.SignedIn, got.Who, c.who)
			}
			for _, s := range secrets {
				if strings.Contains(detail, s) {
					t.Errorf("%s of a %s home carries a secret of its sign-in: %s", kind, c.agent, detail)
				}
			}
		}
	}
}
