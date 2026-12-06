package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/stream"
)

// fakeToken is shaped like a token of claude setup-token and is nobody's;
// inherited is one the launcher finds in its own environment.
const (
	fakeToken = "fake-oat-Token_0123456789abcdefABCDEF-one"
	inherited = "fake-oat-Token_inherited-0123456789abcdef"
)

// accountHomes are the homes of claude accounts of contour work: night on its
// token, lost marked on a token with none, day on the sign-in of its home.
// The launcher's own environment holds a token of somebody else's.
func accountHomes(t *testing.T) (home func(string) string) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(accounttoken.Env, inherited)
	root := t.TempDir()
	home = func(name string) string { return filepath.Join(root, "contours", "work", "claude", "accounts", name) }
	for _, name := range []string{"night", "lost", "day"} {
		if err := os.MkdirAll(home(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"night", "lost"} {
		if err := os.MkdirAll(accounttoken.Mark("work", name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(accounttoken.Path("work", "night"), []byte(fakeToken), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// A stream session on the home of an account runs on what the account runs
// on: its token, over any the launcher inherited, and with Remote Control
// off, which a token has no bridge for; on the sign-in of its home with no
// token at all. An account on a token with none does not start.
func TestAStreamSessionOnAnAccountRunsOnWhatTheAccountRunsOn(t *testing.T) {
	for _, c := range []struct {
		name, account, token string
		bridge               bool
	}{
		{"on its token", "night", fakeToken, false},
		{"on the sign-in of its home", "day", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := accountHomes(t)
			shortRuntime(t)
			proc := fakeProc(t)
			specPath := fakeHolder(t, "sleep 5")
			machineClaude(t)
			playHolder(t, proc, specPath)

			rep, err := Run(context.Background(), Spec{Dir: t.TempDir(), Session: "demo", ConfigDir: home(c.account),
				ConfigOverride: true, Launch: json.RawMessage(`{"transport":"stream","remoteControl":true}`)})
			if err != nil {
				t.Fatal(err)
			}
			var spec stream.Spec
			if err := json.Unmarshal(readFile(t, specPath), &spec); err != nil {
				t.Fatal(err)
			}
			if got := envValue(spec.Env, accounttoken.Env); got != c.token {
				t.Errorf("the session signs in with a token of print %q, meant %q", printOf(got), printOf(c.token))
			}
			if envValue(spec.Env, "CLAUDE_CONFIG_DIR") != home(c.account) {
				t.Errorf("the session runs on %q", envValue(spec.Env, "CLAUDE_CONFIG_DIR"))
			}
			if spec.RemoteControl != c.bridge {
				t.Errorf("Remote Control reached the holder as %v", spec.RemoteControl)
			}
			said := strings.Join(rep.Warnings, "\n")
			if strings.Contains(said, "no bridge to claude.ai") == c.bridge {
				t.Errorf("the start warns %q", rep.Warnings)
			}
			if strings.Contains(said, fakeToken) || strings.Contains(string(rep.Conversation), fakeToken) {
				t.Error("the report of the start carries the token")
			}
		})
	}

	t.Run("on a token that is not there", func(t *testing.T) {
		home := accountHomes(t)
		shortRuntime(t)
		fakeProc(t)
		specPath := fakeHolder(t, "sleep 5")
		machineClaude(t)
		_, err := Run(context.Background(), Spec{Dir: t.TempDir(), Session: "demo", ConfigDir: home("lost"),
			ConfigOverride: true, Launch: json.RawMessage(`{"transport":"stream"}`)})
		if !errors.Is(err, accounttoken.ErrMissing) {
			t.Errorf("the start gave %v", err)
		}
		if _, err := os.Stat(specPath); err == nil {
			t.Error("a holder was started on the sign-in of the home")
		}
	})
}

// A tmux session on the token gets it through the file of its environment,
// never in the arguments of tmux, and the window opened to it — a terminal
// showing the session, signing nothing in — gets no token at all.
func TestATmuxSessionGetsTheTokenAndItsWindowDoesNot(t *testing.T) {
	home := accountHomes(t)
	proc := fakeProc(t,
		fproc{pid: 10, comm: "plasmashell", env: []string{"DISPLAY=:10", "KDE_FULL_SESSION=true", "DBUS_SESSION_BUS_ADDRESS=" + liveBus(t)}},
		fproc{pid: 100, comm: "konsole", args: []string{"konsole"}},
	)
	tmuxLog := fakeTmuxLauncher(t, proc, "aacpanel", 200, 4242)
	window, _ := fakeWindow(t)
	machineClaude(t)
	t.Setenv("DISPLAY", ":10")

	if _, err := Run(context.Background(), Spec{Dir: t.TempDir(), Session: "aacpanel", ConfigDir: home("night"),
		ConfigOverride: true}); err != nil {
		t.Fatal(err)
	}
	if env := string(readFile(t, envLog(tmuxLog))); !strings.Contains(env, "'"+accounttoken.Env+"="+fakeToken+"'") ||
		strings.Contains(env, inherited) {
		t.Error("the environment of the session does not carry the account's token alone")
	}
	if args := string(readFile(t, tmuxLog)); strings.Contains(args, fakeToken) {
		t.Error("the token went into the arguments of tmux")
	}
	if shown := waitFile(t, window); strings.Contains(shown, accounttoken.Env+"=") {
		t.Error("the window got a token")
	}
}

// A summary on the home of an account runs on what the account runs on, as a
// session there does.
func TestASummaryOnAnAccountRunsOnItsToken(t *testing.T) {
	home := accountHomes(t)
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\ncat > /dev/null\nprint=none\n" +
		`[ -n "$` + accounttoken.Env + `" ] && print=$(printf '%s' "$` + accounttoken.Env + `" | sha256sum | cut -c1-8)` + "\n" +
		`printf 'signed with %s\n' "$print"` + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for account, want := range map[string]string{"night": accounttoken.Print(fakeToken), "day": "none"} {
		got, err := Summarize(context.Background(), SummarySpec{Dir: t.TempDir(), ClaudeBin: bin, ConfigDir: home(account),
			ConfigOverride: true, Prompt: "records", Model: "haiku"})
		if err != nil || got.Text != "signed with "+want {
			t.Errorf("the summary on %s reads %q, %v; meant signed with %s", account, got.Text, err, want)
		}
	}
	if _, err := Summarize(context.Background(), SummarySpec{Dir: t.TempDir(), ClaudeBin: bin, ConfigDir: home("lost"),
		ConfigOverride: true, Prompt: "records", Model: "haiku"}); !errors.Is(err, accounttoken.ErrMissing) {
		t.Errorf("a summary on an account with no token gave %v", err)
	}
}

func printOf(token string) string {
	if token == "" {
		return ""
	}
	return accounttoken.Print(token)
}
