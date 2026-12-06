package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
)

// A contour whose snapshot is fresh — a terminal's status line keeps it so —
// is not probed; one past its interval is, and a probe that cannot start says
// which contour it failed.
func TestLimitsAreProbedOnlyWhereTheSnapshotHasAged(t *testing.T) {
	home := t.TempDir()
	fresh, stale := filepath.Join(home, "fresh"), filepath.Join(home, "stale")
	for _, d := range []string{fresh, stale} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(fresh, "rate-limits.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(stale, "rate-limits.json")
	if err := os.WriteFile(old, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(home, "registry.conf")
	if err := os.WriteFile(reg, []byte("fresh | "+home+" | "+fresh+"\nstale | "+home+" | "+stale+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_CLAUDE_REGISTRY", reg)
	t.Setenv("AACP_ROOT", home)
	t.Setenv(probeClaudeEnv, filepath.Join(home, "no-claude-here"))

	failed := RenewLimits(context.Background(), time.Now(), 10*time.Minute)
	if len(failed) != 1 || !strings.HasPrefix(failed[0], "stale:") {
		t.Errorf("the renewal reports %q: only the aged contour is probed", failed)
	}
}

// The executor looks once a minute: a snapshot that would age past its
// interval before the next look is renewed at this one, so an interval of a
// minute renews at every look and not at every second.
func TestASnapshotAgingPastItsIntervalByTheNextLookIsRenewedNow(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, "minute")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(config, "rate-limits.json")
	if err := os.WriteFile(snap, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	last := time.Now().Add(-50 * time.Second)
	if err := os.Chtimes(snap, last, last); err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(home, "registry.conf")
	if err := os.WriteFile(reg, []byte("minute | "+home+" | "+config+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_CLAUDE_REGISTRY", reg)
	t.Setenv("AACP_ROOT", home)
	t.Setenv(probeClaudeEnv, filepath.Join(home, "no-claude-here"))

	if failed := RenewLimits(context.Background(), time.Now(), time.Minute); len(failed) != 1 {
		t.Errorf("a snapshot 50 s old under an interval of a minute is not probed (%q): it renews at every second look", failed)
	}
}

// The home of a claude account of a working contour is probed beside the
// contours: as its config directory, over any wrapper, from a directory of the
// executor's own, and the snapshot goes into the home. An account a live
// session runs on is kept to the interval of the contours, one nobody runs on
// to a quarter of an hour, and an account whose home is not on the disk is
// not probed at all.
func TestTheLimitsOfAnAccountAreProbedOnItsHome(t *testing.T) {
	root, _ := panelRoot(t, "1")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(registry.HomeEnv, "")
	t.Setenv(registry.RegistryEnv, "")
	t.Setenv(sessionsEnv, "")
	agent := filepath.Join(root, "contours", "work", "claude")
	if err := os.MkdirAll(filepath.Join(agent, "shared", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := &Executor{}
	for _, name := range []string{"live", "idle", "stale", "gone"} {
		mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", name))
	}
	at := func(name string) string { return filepath.Join(agent, "accounts", name) }
	if err := os.RemoveAll(at("gone")); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	snapshot := func(config string, age time.Duration) {
		t.Helper()
		if err := os.MkdirAll(config, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(config, "rate-limits.json")
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	snapshot(filepath.Join(home, ".claude"), 0)
	snapshot(at("live"), 2*time.Minute)
	snapshot(at("idle"), 2*time.Minute)
	snapshot(at("stale"), 20*time.Minute)
	procFS(t, fakeProc{pid: 4242, comm: "claude", start: "77", env: []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + at("live")}})
	sessionFilesIn(t, filepath.Join(agent, "shared", "sessions"), fakeSession{pid: 4242, name: "site", start: "77", sid: senderSID})
	ran := filepath.Join(t.TempDir(), "ran")
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s %s\\n' \"$CLAUDE_CONFIG_DIR\" \"$PWD\" >> "+ran+"\nread -r line\n"+
		`printf '%s\n' '{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":0.25,"resetsAt":1790527800}}}}' '{"type":"result"}'`+
		"\ncat > /dev/null\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(probeClaudeEnv, bin)
	away, err := probeDir("")
	if err != nil {
		t.Fatal(err)
	}

	if failed := RenewLimits(context.Background(), now, time.Minute); len(failed) != 0 {
		t.Fatalf("the renewal failed: %q", failed)
	}
	raw, _ := os.ReadFile(ran)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	slices.Sort(lines)
	if want := []string{at("live") + " " + away, at("stale") + " " + away}; !slices.Equal(lines, want) {
		t.Errorf("the probes ran as\n%s\nwant the live account and the stale one, on their homes in %s", raw, away)
	}
	if snap, err := os.ReadFile(filepath.Join(at("live"), "rate-limits.json")); err != nil || !strings.Contains(string(snap), `"pct":25`) {
		t.Errorf("the home of the live account holds %s (%v)", snap, err)
	}
	if snap, _ := os.ReadFile(filepath.Join(at("idle"), "rate-limits.json")); string(snap) != "{}" {
		t.Errorf("the idle account was probed within its quarter of an hour: %s", snap)
	}
	if _, err := os.Stat(at("gone")); !os.IsNotExist(err) {
		t.Errorf("the home that is not on the disk was made by the probe: %v", err)
	}
}

// A home moved into a working contour that the wrapper's registry names still
// — at its old place, a link to the home of the first account, or at that
// home — is probed once, as the home of its account: probed over the wrapper
// first, it would renew the account's snapshot and leave the account's own
// probe, and the status of its token, waiting as fresh. A session a wrapper
// started at the old place keeps the account to the interval of the contours.
func TestAMovedHomeTheRegistryNamesIsProbedAsItsAccount(t *testing.T) {
	root, _ := panelRoot(t, "1")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv(registry.HomeEnv, "")
	t.Setenv(sessionsEnv, "")
	agent := filepath.Join(root, "contours", "Office", "claude")
	if err := os.MkdirAll(filepath.Join(agent, "shared", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	mustExecute(t, &Executor{}, accountRequest(action.AccountMake, "Office", "claude", "office"))
	account := filepath.Join(agent, "accounts", "office")
	old := filepath.Join(home, ".claude-office")
	if err := os.Symlink(account, old); err != nil {
		t.Fatal(err)
	}
	procFS(t, fakeProc{pid: 4242, comm: "claude", start: "77", env: []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + old}})
	sessionFilesIn(t, filepath.Join(agent, "shared", "sessions"), fakeSession{pid: 4242, name: "site", start: "77", sid: senderSID})
	ran := filepath.Join(t.TempDir(), "ran")
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s %s\\n' \"$CLAUDE_CONFIG_DIR\" \"$PWD\" >> "+ran+"\nread -r line\n"+
		`printf '%s\n' '{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":0.25,"resetsAt":1790527800}}}}' '{"type":"result"}'`+
		"\ncat > /dev/null\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(probeClaudeEnv, bin)
	away, err := probeDir("")
	if err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(home, "registry.conf")
	t.Setenv(registry.RegistryEnv, reg)
	now := time.Now()
	for _, listed := range []string{old, account} {
		if err := os.WriteFile(reg, []byte("office | "+home+" | "+listed+" | -\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		snap := filepath.Join(account, "rate-limits.json")
		if err := os.WriteFile(snap, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(snap, now.Add(-5*time.Minute), now.Add(-5*time.Minute)); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(ran)
		if failed := RenewLimits(context.Background(), now, time.Minute); len(failed) != 0 {
			t.Fatalf("the renewal under a registry naming %s failed: %q", listed, failed)
		}
		raw, _ := os.ReadFile(ran)
		if got, want := strings.TrimSpace(string(raw)), account+" "+away; got != want {
			t.Errorf("under a registry naming %s the probes ran as\n%s\nwant one, on the home of the account in %s", listed, got, away)
		}
	}
}

func TestTheIntervalOfTheProbeIsTheHosts(t *testing.T) {
	t.Setenv(limitsEveryEnv, "")
	if LimitsInterval() != time.Minute {
		t.Errorf("no setting gives %s, expected a minute", LimitsInterval())
	}
	t.Setenv(limitsEveryEnv, "2m")
	if LimitsInterval() != 2*time.Minute {
		t.Errorf("a setting of 2m gives %s", LimitsInterval())
	}
	t.Setenv(limitsEveryEnv, "5s")
	if LimitsInterval() != LimitsEvery {
		t.Errorf("an interval under a minute is taken: %s", LimitsInterval())
	}
}

func TestQuestionClassifierRunsInTheSessionsContour(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "account")
	t.Setenv(sessionsEnv, "")
	t.Setenv("AACP_CLAUDE_HOME", "")
	reg := filepath.Join(root, "registry")
	if err := os.WriteFile(reg, []byte("work|"+root+"|"+config+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registryEnv, reg)
	procFS(t, fakeProc{pid: 7001, comm: "claude", args: []string{"claude"}, start: "71"})
	sessionFilesIn(t, filepath.Join(config, "sessions"), fakeSession{pid: 7001, name: "demo", start: "71", sid: senderSID})
	bin := filepath.Join(root, "claude")
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
cat > candidate.json
printf '%s' '{"result":"{\"questions\":[{\"question\":\"Publish?\",\"options\":[{\"label\":\"Publish\"},{\"label\":\"Wait\"}]}],\"what\":\"Publish?\",\"action\":\"\"}"}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(probeClaudeEnv, bin)
	e, _ := newTest(t, "")
	verdict, err := e.Question(t.Context(), "demo", senderSID, "Publish?", "", []string{"Restart it?"})
	if err != nil || verdict.What != "Publish?" || len(verdict.Questions) != 1 || len(verdict.Questions[0].Options) != 2 || verdict.Questions[0].Options[0].Label != "Publish" {
		t.Fatalf("classification: %v %v", verdict, err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "candidate.json"))
	if err != nil || !strings.Contains(string(raw), "Publish?") {
		t.Fatalf("wrong contour: %s %v", raw, err)
	}
	var input struct {
		Message      string   `json:"assistant_message"`
		AlreadyAsked []string `json:"already_asked"`
	}
	if err := json.Unmarshal(raw, &input); err != nil || input.Message != "Publish?" || !reflect.DeepEqual(input.AlreadyAsked, []string{"Restart it?"}) {
		t.Fatalf("classifier input: %s %v", raw, err)
	}
	if _, err := e.Question(t.Context(), "demo", streamSID, "Publish?", "", nil); err == nil {
		t.Fatal("a replacement conversation spent a call")
	}
}
