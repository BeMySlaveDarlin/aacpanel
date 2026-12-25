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
	"strconv"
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

const (
	claudeReleaseLimit  = 4 << 10
	claudeAutoUpdateEnv = "AACP_CLAUDE_AUTOUPDATE"
)

func claudeAutoUpdateEnabled() bool {
	return strings.TrimSpace(os.Getenv(claudeAutoUpdateEnv)) == "1"
}

func parseRelease(s string) ([3]int, bool) {
	var out [3]int
	core, _, _ := strings.Cut(strings.TrimSpace(s), "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		if part == "" {
			return out, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func compareRelease(a, b string) (int, bool) {
	pa, okA := parseRelease(a)
	pb, okB := parseRelease(b)
	if !okA || !okB {
		return 0, false
	}
	for i := range 3 {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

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

type checkOutcome int

const (
	checkPassed checkOutcome = iota
	checkFailed
	checkNotRun
)

func (e *Executor) checkClaude(ctx context.Context) (string, checkOutcome) {
	bin, err := launcherPath()
	if err != nil {
		return "Claude feed check: " + err.Error(), checkNotRun
	}
	env := cleanEnv(os.Environ())
	cmd := exec.CommandContext(ctx, systemdRunPath(), checkArgs(env, bin, e.cores, e.memory.Session, e.tasks)...)
	cmd.Env = env
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err = cmd.Run(); err != nil {
		return fmt.Sprintf("Claude feed check: %v: %s", err, shortenLines(errs.String())), checkNotRun
	}
	var report contract.Report
	if err = json.Unmarshal(out.Bytes(), &report); err != nil {
		return "Claude feed check returned an invalid report: " + err.Error(), checkNotRun
	}
	if len(report) == 0 {
		return "Claude feed check returned an empty report", checkNotRun
	}
	detail := report.Text()
	if report.ExitCode() == 0 {
		return detail, checkPassed
	}
	if report.Blocked() {
		return detail, checkNotRun
	}
	return detail, checkFailed
}

func (e *Executor) updateClaude(ctx context.Context, scheduled bool) (string, error) {
	linkPath := nativeClaude()
	if scheduled {
		program, native := claudeProgram()
		if !native {
			return "Claude is not a native installation; skipping scheduled update.", nil
		}
		beforeVersion, err := programVersion(ctx, program)
		if err != nil {
			return "", err
		}
		channel := claudeReleaseChannel()
		latest, err := fetchClaudeRelease(ctx, channel)
		if saveErr := recordClaudeRelease(channel, latest, err, time.Now()); saveErr != nil {
			err = errors.Join(err, saveErr)
		}
		if err != nil {
			return "", err
		}
		if c, ok := compareRelease(latest, beforeVersion); !ok || c <= 0 {
			return fmt.Sprintf("Claude %s is current on the %s channel.", beforeVersion, channel), nil
		}
		if state := readProgram("claude"); state.Rejected != "" {
			if c, ok := compareRelease(latest, state.Rejected); ok && c <= 0 {
				return fmt.Sprintf("Claude %s was rejected by the feed check; staying on %s.", state.Rejected, beforeVersion), nil
			}
		}
	}

	prevLink, _ := os.Readlink(linkPath)
	prevFile := prevLink
	if prevFile != "" && !filepath.IsAbs(prevFile) {
		prevFile = filepath.Join(filepath.Dir(linkPath), prevFile)
	}
	prevVersion, _ := programVersion(ctx, linkPath)

	// PATH can hold a contour wrapper; updates belong to the native installation.
	cmd := exec.CommandContext(ctx, linkPath, "update")
	cmd.Env = cleanEnv(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("claude update: %w: %s", err, shortenLines(string(out)))
	}
	afterLink, _ := os.Readlink(linkPath)
	afterVersion, err := programVersion(ctx, linkPath)
	if err != nil {
		return "", err
	}
	switched := prevLink != "" && afterLink != "" && afterLink != prevLink
	if scheduled && !switched && afterVersion == prevVersion {
		return fmt.Sprintf("Claude stayed on %s; skipping feed check.", afterVersion), nil
	}

	detail, outcome := e.checkClaude(ctx)
	state := readProgram("claude")
	state.CheckedVersion = afterVersion
	state.Detail = detail
	if outcome == checkPassed {
		state.Version = afterVersion
		state.Verdict = "passed"
		state.Rejected = ""
		return detail, saveProgram("claude", state)
	}

	state.Verdict = "failed"
	state.Version = afterVersion
	if outcome == checkFailed && switched {
		state.Rejected = afterVersion
	}
	rollbackNote := ""
	if switched {
		if _, statErr := os.Stat(prevFile); statErr != nil {
			rollbackNote = fmt.Sprintf("could not roll back to %s: previous binary %s is missing", prevVersion, prevFile)
			state.Detail = strings.TrimSpace(state.Detail + "\n" + rollbackNote)
		} else if restoreErr := restoreCurrent(linkPath, prevLink); restoreErr != nil {
			rollbackNote = fmt.Sprintf("rollback to %s failed: %v", prevVersion, restoreErr)
			state.Detail = strings.TrimSpace(state.Detail + "\n" + rollbackNote)
		} else {
			state.Version = prevVersion
			rollbackNote = fmt.Sprintf("restored %s", prevVersion)
		}
	}
	saveErr := saveProgram("claude", state)
	headline := fmt.Sprintf("Claude %s failed the feed check", afterVersion)
	if outcome == checkNotRun {
		headline = fmt.Sprintf("Claude %s feed check could not run", afterVersion)
	}
	if rollbackNote != "" {
		headline += "; " + rollbackNote
	}
	return "", errors.Join(saveErr, fmt.Errorf("%s: %s", headline, state.Detail))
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
