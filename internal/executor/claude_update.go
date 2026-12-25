package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/stream/contract"
)

var (
	claudeReleaseTimeout = 15 * time.Second
	claudeReleaseTTL     = time.Hour
	claudeReleaseRetry   = 5 * time.Minute
)

const claudeReleaseLimit = 4 << 10

func claudeProgram() (path string, native bool) {
	home, _ := os.UserHomeDir()
	// Check the installer's fixed location before AACP_CLAUDE or PATH so a
	// contour wrapper never hides the native installation.
	if nativePath := nativeClaude(); executableFile(nativePath) {
		return nativePath, isNativeClaude(home, nativePath)
	}
	if p := os.Getenv(probeClaudeEnv); p != "" && executableFile(p) {
		return p, false
	}
	if p, err := exec.LookPath("claude"); err == nil && executableFile(p) {
		return p, false
	}
	return "", false
}

// isNativeClaude accepts only binaries whose real path lies inside Claude's
// native versions root: ~/.local/share/claude or $XDG_DATA_HOME/claude.
func isNativeClaude(home, path string) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	var roots []string
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		roots = append(roots, filepath.Join(xdg, "claude"))
	}
	if home != "" {
		roots = append(roots, filepath.Join(home, ".local", "share", "claude"))
	}
	for _, root := range roots {
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		if rel, err := filepath.Rel(root, real); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func claudeReleaseChannel() string {
	home, _ := os.UserHomeDir()
	if home == "" {
		return "latest"
	}
	raw, err := os.ReadFile(filepath.Join(registry.DefaultConfig(home), "settings.json"))
	if err != nil {
		return "latest"
	}
	var cfg struct {
		Channel string `json:"autoUpdatesChannel"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return "latest"
	}
	// Restrict to the two public channel names so settings cannot steer the request path.
	if strings.TrimSpace(cfg.Channel) == "stable" {
		return "stable"
	}
	return "latest"
}

func needClaudeRelease(now time.Time) (string, bool) {
	if _, native := claudeProgram(); !native {
		return "", false
	}
	state := readProgram("claude")
	if state.Version == "" || state.NonNative {
		return "", false
	}
	channel := claudeReleaseChannel()
	ttl := claudeReleaseTTL
	if state.LatestError != "" {
		ttl = claudeReleaseRetry
	}
	if state.Channel == channel && state.LatestAt > 0 {
		age := now.Sub(time.Unix(state.LatestAt, 0))
		if age >= 0 && age < ttl {
			return "", false
		}
	}
	return channel, true
}

func fetchClaudeRelease(ctx context.Context, channel string) (string, error) {
	if channel != "latest" && channel != "stable" {
		return "", fmt.Errorf("unsupported claude release channel %q", channel)
	}
	reqCtx, cancel := context.WithTimeout(ctx, claudeReleaseTimeout)
	defer cancel()
	url := strings.TrimRight(claudeSource.releases, "/") + "/" + channel
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() == nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded)) {
			return "", errors.New("release check timed out")
		}
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release channel answered %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, claudeReleaseLimit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > claudeReleaseLimit {
		return "", errors.New("release channel exceeded its size limit")
	}
	version := strings.TrimSpace(string(data))
	if !releaseNumber.MatchString(version) {
		return "", fmt.Errorf("claude %s channel did not name a release", channel)
	}
	return version, nil
}

func recordClaudeRelease(channel, latest string, fetchErr error, now time.Time) error {
	state := readProgram("claude")
	if state.NonNative || state.Version == "" {
		return nil
	}
	if state.Channel != channel {
		state.Latest = ""
	}
	state.Channel = channel
	state.LatestAt = now.Unix()
	if fetchErr != nil {
		state.LatestError = fetchErr.Error()
	} else {
		state.Latest = latest
		state.LatestError = ""
	}
	return saveProgram("claude", state)
}

const ClaudeContractFlag = "-check-claude"

// CheckClaude runs in its own unit: the feed check reads only the transcripts
// of its temporary project, while the executor cannot read transcripts at all.
func CheckClaude(out io.Writer) error {
	report, _ := contract.Run(contract.Options{Claude: nativeClaude(), Model: "haiku"}, func(s string) {
		fmt.Fprintln(os.Stderr, s)
	})
	return json.NewEncoder(out).Encode(report)
}

func (e *Executor) checkClaude(ctx context.Context) (string, error) {
	version, err := programVersion(ctx, nativeClaude())
	if err != nil {
		return "", err
	}
	bin, err := launcherPath()
	if err != nil {
		return "", err
	}
	env := cleanEnv(os.Environ())
	cmd := exec.CommandContext(ctx, systemdRunPath(), checkArgs(env, bin, e.cores, e.memory.Session, e.tasks)...)
	cmd.Env = env
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err = cmd.Run()
	state := readProgram("claude")
	state.Version, state.CheckedVersion = version, version
	state.Verdict = "failed"
	if err != nil {
		state.Detail = fmt.Sprintf("Claude feed check: %v: %s", err, shortenLines(errs.String()))
	} else {
		var report contract.Report
		if err = json.Unmarshal(out.Bytes(), &report); err != nil {
			state.Detail = "Claude feed check returned an invalid report: " + err.Error()
		} else {
			state.Detail = report.Text()
			if len(report) > 0 && report.ExitCode() == 0 {
				state.Verdict = "passed"
			}
		}
	}
	err = saveProgram("claude", state)
	if state.Verdict == "failed" {
		err = errors.Join(err, fmt.Errorf("Claude %s failed the feed check: %s", version, state.Detail))
	}
	return state.Detail, err
}

// checkArgs start the feed check as a session is started: in the agents'
// slice, and held to the ceilings of one session, for it runs one claude.
// Killing systemd-run does not stop its unit, so the check and all its
// children are bounded even when the update's client or executor goes away.
func checkArgs(env []string, bin, cores string, held hostcfg.Ceilings, tasks string) []string {
	args := launchArgs(env, bin, ClaudeContractFlag, cores, held, tasks)
	return append(args[:len(args)-3], "--property=KillMode=control-group", "--property=RuntimeMaxSec=12min",
		"--", bin, ClaudeContractFlag)
}
