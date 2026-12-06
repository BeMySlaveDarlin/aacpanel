package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/contourhome"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/stream"
)

// LimitsEvery is how old the snapshot of a contour's limits may grow before a
// probe renews it: a minute, so the shares on the screens trail claude's by no
// more than that. Its price is a claude start and a word on haiku a contour
// every minute, out of the very limit it reads. A terminal's status line
// writes the snapshot too, and spares a probe only under a longer interval.
const LimitsEvery = time.Minute

// limitsEveryEnv overrides it, in Go duration form: how often a probe is worth
// its price is the host's.
const limitsEveryEnv = "AACP_LIMITS_EVERY"

// LimitsLook is how often the executor looks for a snapshot to renew. A
// snapshot that would age past its interval before the next look is renewed
// at this one: otherwise an interval of a minute renews at every second look.
const LimitsLook = time.Minute

// probeClaudeEnv names the claude the probe starts: the wrapper of the
// contours, the same one the sessions are started with.
const probeClaudeEnv = "AACP_CLAUDE"

// LimitsInterval is the age past which a contour's snapshot is renewed.
func LimitsInterval() time.Duration {
	if d, err := time.ParseDuration(os.Getenv(limitsEveryEnv)); err == nil && d >= time.Minute {
		return d
	}
	return LimitsEvery
}

// AccountLimitsIdle is how old the snapshot of the limits of an account no
// live session runs on may grow before a probe renews it. Nothing spends such
// an account but the probe itself: a probe a minute would take a claude start
// and a word out of every idle account's limit for a share that barely moves.
const AccountLimitsIdle = 15 * time.Minute

// RenewLimits probes every contour whose snapshot of the limits is older than
// every, and every home of a claude account of a working contour whose
// snapshot is older than every while a live session runs on the account, or
// than AccountLimitsIdle while none does; it writes the snapshot where the
// collector reads it. It returns what went wrong, one line a contour or an
// account.
func RenewLimits(ctx context.Context, now time.Time, every time.Duration) []string {
	bin := os.Getenv(probeClaudeEnv)
	if bin == "" {
		bin = "claude"
	}
	var failed []string
	renew := func(name, config string, probe stream.Probe, err error) error {
		if err == nil {
			var snap []byte
			if snap, err = stream.ProbeLimits(ctx, probe, now); err == nil {
				err = stream.WriteSnapshot(filepath.Join(config, "rate-limits.json"), snap)
			}
		}
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", name, err))
		}
		return err
	}
	for _, c := range registry.Load() {
		// A home moved into a working contour that the registry names still,
		// at its old place or at the home of an account, is the home of an
		// account and is probed as one below. Probed here too, through the
		// wrapper, it would renew the account's snapshot first, the account
		// would wait as fresh, and the status of its token with it.
		if _, moved := registry.WorkingOf(c.Config); c.Config == "" || moved || fresh(c.Config, now, every) {
			continue
		}
		dir, err := probeDir(c.Prefix)
		renew(c.Profile, c.Config, stream.Probe{Bin: bin, Dir: dir}, err)
	}
	homes := registry.AccountHomes("claude")
	if len(homes) == 0 {
		return failed
	}
	live := liveConfigs()
	for _, h := range homes {
		interval := max(every, AccountLimitsIdle)
		if live[h.Dir] {
			interval = every
		}
		if fresh(h.Dir, now, interval) {
			continue
		}
		// No route of the registry knows the home: it goes to claude as the
		// config directory, over any wrapper, as a session on it starts.
		dir, err := probeDir("")
		var probe stream.Probe
		if err == nil {
			probe, err = homeProbe(bin, dir, h.Dir)
		}
		err = renew(h.Contour+"/"+h.Account, h.Dir, probe, err)
		if _, on, missing := accounttoken.Of(h.Contour, h.Account); on {
			keepTokenStatus(h.Contour, h.Account, probe.Token, now, errors.Join(missing, err))
		}
	}
	return failed
}

// TokenStatus is how the last probe of the limits went on the token of an
// account, for the collector to read: whether claude took the token, by the
// print of the token it was given, and why not. A probe that did not reach
// claude — no token on the host, a binary missing — took nothing either.
type TokenStatus struct {
	At       int64  `json:"at"`
	Print    string `json:"print,omitempty"`
	SignedIn bool   `json:"signedIn"`
	Error    string `json:"error,omitempty"`
}

// tokenStatusPath is where the status of the token of an account lies,
// beside the quota of agy's sign-in.
func tokenStatusPath(contour, account string) string {
	return filepath.Join(stream.Dir(), "claude-tokens", contour, account+".json")
}

// keepTokenStatus writes how the probe on the token of an account went. A
// status that was not written leaves the last one: the screens say the token
// worked a while ago rather than nothing.
func keepTokenStatus(contour, account, token string, now time.Time, err error) {
	status := TokenStatus{At: now.Unix(), SignedIn: err == nil}
	if token != "" {
		status.Print = accounttoken.Print(token)
	}
	if err != nil {
		status.Error = shortenLines(err.Error())
	}
	raw, _ := json.Marshal(status)
	path := tokenStatusPath(contour, account)
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = stream.WriteSnapshot(path, append(raw, '\n'))
	}
}

// fresh says the snapshot of the limits in a config directory will not age
// past interval before the next look.
func fresh(config string, now time.Time, interval time.Duration) bool {
	st, err := os.Stat(filepath.Join(config, "rate-limits.json"))
	return err == nil && now.Sub(st.ModTime())+LimitsLook <= interval
}

// liveConfigs are the config directories the live sessions run with, each
// session's own: the accounts of a working contour share one directory of
// live sessions, and a session there runs on the account its own
// CLAUDE_CONFIG_DIR names. A session a wrapper starts at the old place of a
// moved home runs on the account the link there leads to. A list that cannot
// be read has none live.
func liveConfigs() map[string]bool {
	sessions, _ := allLiveSessions()
	out := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		out[filepath.Clean(s.Config)] = true
		if home, ok := contourhome.HomeOf(s.Config); ok {
			out[home] = true
		}
	}
	return out
}

// probeDir is where a probe of a contour starts: the root of the contour, where
// the wrapper of the contours picks its account; the contour of everything
// else starts in a directory of the executor's own.
func probeDir(prefix string) (string, error) {
	if prefix != "" && prefix != "*" {
		if st, err := os.Stat(prefix); err == nil && st.IsDir() {
			return prefix, nil
		}
		return "", fmt.Errorf("the root of the contour %s is not a directory", prefix)
	}
	dir := filepath.Join(hostpaths.Cache(), "limits-probe")
	return dir, os.MkdirAll(dir, 0o700)
}
