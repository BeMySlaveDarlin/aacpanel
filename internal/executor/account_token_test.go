package executor

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/stream"
)

// fakeToken is shaped like a token of claude setup-token and is nobody's.
const fakeToken = "fake-oat-Token_0123456789abcdefABCDEF-one"

// tokenStand is a root of the panel with the claude account night of contour
// work, the secrets and the runtime files of the host in temporary places.
func tokenStand(t *testing.T) (root string, e *Executor) {
	t.Helper()
	root, _ = panelRoot(t, "1")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	e = &Executor{}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "night"))
	return root, e
}

func tokenRequest(kind action.Kind, name, auth, token string) action.Request {
	req := accountRequest(kind, "work", "claude", name)
	req.Account.Auth = auth
	if token != "" {
		req.Secret = &action.Secret{Text: token}
	}
	return req
}

// A token is put into the mark of its account in a file only the owner reads,
// every directory on the way closed to everyone else; the answer names its
// print and never the token. What the host read under the sign-in before —
// the limits and how the last probe went — goes with the change.
func TestATokenIsKeptForTheOwnerAlone(t *testing.T) {
	root, e := tokenStand(t)
	home := filepath.Join(root, "contours", "work", "claude", "accounts", "night")
	limits := filepath.Join(home, "rate-limits.json")
	if err := os.WriteFile(limits, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	keepTokenStatus("work", "night", "", time.Now(), errors.New("an old probe"))

	detail := mustExecute(t, e, tokenRequest(action.AccountToken, "night", "", fakeToken))
	if strings.Contains(detail, fakeToken) || !strings.Contains(detail, accounttoken.Print(fakeToken)) {
		t.Errorf("the answer reads %q: the print, never the token", detail)
	}
	raw, err := os.ReadFile(accounttoken.Path("work", "night"))
	if err != nil || string(raw) != fakeToken {
		t.Fatalf("the file of the token holds the token: %v, %v", string(raw) == fakeToken, err)
	}
	if m := modeOf(t, accounttoken.Path("work", "night")); m != 0o600 {
		t.Errorf("the file of the token is %v", m)
	}
	mark := accounttoken.Mark("work", "night")
	for _, dir := range []string{mark, filepath.Dir(mark), filepath.Dir(filepath.Dir(mark)), SecretsDir()} {
		if m := modeOf(t, dir); m != 0o700 {
			t.Errorf("%s is %v: the way to the token is the owner's alone", dir, m)
		}
	}
	if _, err := os.Stat(limits); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the limits read under the sign-in of the home stay: %v", err)
	}
	if _, err := os.Stat(tokenStatusPath("work", "night")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("how the last probe went stays: %v", err)
	}

	mustExecute(t, e, tokenRequest(action.AccountToken, "night", "", fakeToken+"-two"))
	if token, on, err := accounttoken.Of("work", "night"); token != fakeToken+"-two" || !on || err != nil {
		t.Errorf("a token put again is not the one read: %v, %v", on, err)
	}

	if _, err := e.Execute(t.Context(), tokenRequest(action.AccountToken, "ghost", "", fakeToken)); err == nil ||
		!strings.Contains(err.Error(), "not found") {
		t.Errorf("a token of an account with no home gave %v", err)
	}
	if _, err := os.Stat(accounttoken.Mark("work", "ghost")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused token left a mark: %v", err)
	}
	codex := accountRequest(action.AccountToken, "work", "codex", "night")
	codex.Secret = &action.Secret{Text: fakeToken}
	if _, err := e.Execute(t.Context(), codex); err == nil {
		t.Error("a codex account took a token")
	}
}

// A token taken off leaves the account on its token, and a start on it stands
// with the code the service pushes by — new, resumed or restarted — rather
// than start on the sign-in of the home. Back on the sign-in of the home the
// mark goes too, and only a map that still says token stands then.
func TestATokenTakenOffLeavesTheAccountStanding(t *testing.T) {
	root, e := tokenStand(t)
	home := filepath.Join(root, "contours", "work", "claude", "accounts", "night")
	if err := os.MkdirAll(filepath.Dir(nativeClaude()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeClaude(), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	start := func(auth string) (*action.Project, error) {
		p := onAccount(t, "night")
		p.Account.Auth = auth
		_, err := e.StartHome(p)
		return p, err
	}
	stands := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, accounttoken.ErrMissing) || action.Failed("r", err, 0).Code != action.NoToken {
			t.Errorf("%s gave %v: it stands with the code of a missing token", what, err)
		}
	}

	mustExecute(t, e, tokenRequest(action.AccountToken, "night", "", fakeToken))
	if _, err := start(action.AuthToken); err != nil {
		t.Fatalf("a start on the token gave %v", err)
	}

	mustExecute(t, e, tokenRequest(action.AccountUntoken, "night", action.AuthToken, ""))
	if _, err := os.Stat(accounttoken.Path("work", "night")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the token stays on the host: %v", err)
	}
	if _, err := os.Stat(accounttoken.Mark("work", "night")); err != nil {
		t.Errorf("the mark went with the token: %v", err)
	}
	_, err := start(action.AuthToken)
	stands("a start of the map on the token", err)
	_, err = start("")
	stands("a start of a map that knows no token", err)
	want := &action.Project{Path: t.TempDir(), Session: "site", ConfigDir: home,
		Account: &action.AccountRef{Contour: "work", Agent: "claude", Name: "night"}}
	t.Setenv(projectRootsEnv, want.Path)
	_, err = chooseProject("site", want)
	stands("the choice of a project on the home", err)

	mustExecute(t, e, tokenRequest(action.AccountUntoken, "night", action.AuthHome, ""))
	if _, err := os.Stat(filepath.Join(filepath.Dir(accounttoken.Mark("work", "night")))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the marks of the contour stay with no account on a token: %v", err)
	}
	_, err = start(action.AuthToken)
	stands("a start of a map that still says token", err)
	if _, err := start(""); err != nil {
		t.Errorf("a start on the sign-in of the home gave %v", err)
	}
}

// An account made on a token holds none: the host keeps its mark and no
// token, not even one an earlier account of the name left, and a start on it
// stands rather than start on the sign-in of its home.
func TestAnAccountMadeOnATokenStandsUntilOneIsPut(t *testing.T) {
	_, e := tokenStand(t)
	if err := os.MkdirAll(accounttoken.Mark("work", "dawn"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(accounttoken.Path("work", "dawn"), []byte(fakeToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(nativeClaude()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeClaude(), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	mustExecute(t, e, tokenRequest(action.AccountMake, "dawn", action.AuthToken, ""))
	if token, on, err := accounttoken.Of("work", "dawn"); token != "" || !on || !errors.Is(err, accounttoken.ErrMissing) {
		t.Errorf("the account made on a token reads (on %v, %v, a token %v)", on, err, token != "")
	}
	if m := modeOf(t, accounttoken.Mark("work", "dawn")); m != 0o700 {
		t.Errorf("the mark is %v", m)
	}
	_, err := e.StartHome(onAccount(t, "dawn"))
	if !errors.Is(err, accounttoken.ErrMissing) {
		t.Errorf("a start on the account made on a token gave %v", err)
	}
	mustExecute(t, e, tokenRequest(action.AccountMake, "dusk", action.AuthToken, ""))
	if _, on, err := accounttoken.Of("work", "dusk"); !on || !errors.Is(err, accounttoken.ErrMissing) {
		t.Errorf("an account made on a token with no mark before reads (%v, %v)", on, err)
	}

	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "day"))
	if _, on, err := accounttoken.Of("work", "day"); on || err != nil {
		t.Errorf("an account made on its home reads (%v, %v)", on, err)
	}
}

// The token of a claude account the map lets go leaves the host with it: an
// account made again under the name starts on the sign-in of its home.
func TestADropOfAClaudeAccountTakesItsTokenAlong(t *testing.T) {
	_, e := tokenStand(t)
	mustExecute(t, e, tokenRequest(action.AccountToken, "night", "", fakeToken))
	keepTokenStatus("work", "night", fakeToken, time.Now(), nil)
	mustExecute(t, e, accountRequest(action.AccountDrop, "work", "claude", "night"))
	if _, err := os.Stat(accounttoken.Mark("work", "night")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the token outlived its account: %v", err)
	}
	if _, err := os.Stat(tokenStatusPath("work", "night")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the probe of the token outlived its account: %v", err)
	}
}

// The limits of an account on its token are probed on the token, through the
// binary its sessions start on, and how the probe went is kept by the print
// of the token: the sign-in of the home is never asked for them. An account
// marked on a token with none is not probed, and its status says why; the
// accounts of the sign-in of their homes are probed as before, with no token
// in their environment.
func TestTheLimitsOfAnAccountOnItsTokenAreProbedOnIt(t *testing.T) {
	root, e := tokenStand(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv(sessionsEnv, "")
	t.Setenv(registry.HomeEnv, "")
	t.Setenv(registry.RegistryEnv, "")
	for _, name := range []string{"day", "lost"} {
		mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", name))
	}
	mustExecute(t, e, tokenRequest(action.AccountToken, "night", "", fakeToken))
	if err := os.MkdirAll(accounttoken.Mark("work", "lost"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The personal contour was probed a moment ago.
	personal := filepath.Join(os.Getenv("HOME"), ".claude")
	if err := os.MkdirAll(personal, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.WriteFile(filepath.Join(personal, "rate-limits.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(personal, "rate-limits.json"), now, now); err != nil {
		t.Fatal(err)
	}

	// Both claudes say where they ran and the print of the token they were
	// given, never the token itself.
	ran := filepath.Join(t.TempDir(), "ran")
	stub := func(who string) string {
		return "#!/bin/sh\nprint=none\n" +
			`[ -n "$` + accounttoken.Env + `" ] && print=$(printf '%s' "$` + accounttoken.Env + `" | sha256sum | cut -c1-8)` + "\n" +
			"printf '%s %s %s\\n' " + who + ` "$(basename "$CLAUDE_CONFIG_DIR")" "$print" >> ` + ran + "\nread -r line\n" +
			`printf '%s\n' '{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":0.25,"resetsAt":1790527800}}}}' '{"type":"result"}'` +
			"\ncat > /dev/null\n"
	}
	if err := os.MkdirAll(filepath.Dir(nativeClaude()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeClaude(), []byte(stub("native")), 0o700); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(probe, []byte(stub("wrapper")), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(probeClaudeEnv, probe)
	t.Setenv(accounttoken.Env, "")

	failed := RenewLimits(context.Background(), now, time.Minute)
	if len(failed) != 1 || !strings.Contains(failed[0], "work/lost") {
		t.Errorf("the renewal failed on %q: the account with no token alone", failed)
	}
	raw, _ := os.ReadFile(ran)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	slices.Sort(lines)
	want := []string{"native night " + accounttoken.Print(fakeToken), "wrapper day none"}
	if !slices.Equal(lines, want) {
		t.Errorf("the probes ran as %q, want %q", lines, want)
	}
	home := filepath.Join(root, "contours", "work", "claude", "accounts")
	if snap, err := os.ReadFile(filepath.Join(home, "night", "rate-limits.json")); err != nil || !strings.Contains(string(snap), `"pct":25`) {
		t.Errorf("the home of the account on its token holds %s (%v)", snap, err)
	}

	status := func(name string) TokenStatus {
		t.Helper()
		raw, err := os.ReadFile(tokenStatusPath("work", name))
		if err != nil {
			t.Fatalf("no status of %s: %v", name, err)
		}
		if strings.Contains(string(raw), fakeToken) {
			t.Errorf("the status of %s carries the token", name)
		}
		var s TokenStatus
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := status("night"); !s.SignedIn || s.Print != accounttoken.Print(fakeToken) || s.Error != "" || s.At != now.Unix() {
		t.Errorf("the probe on the token is kept as %+v", s)
	}
	if s := status("lost"); s.SignedIn || s.Print != "" || !strings.Contains(s.Error, "put one on the Accounts screen") {
		t.Errorf("the account with no token is kept as %+v", s)
	}
	if _, err := os.Stat(tokenStatusPath("work", "day")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an account of the sign-in of its home got a status of a token: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stream.Dir(), "claude-tokens")); err != nil {
		t.Errorf("the statuses are not where the collector reads them: %v", err)
	}
}
