package launcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/hostcfg"
)

// agy keeps its sign-in in the Secret Service of the desktop's session bus,
// and the executor has only the bus of the user's manager, where agy finds
// none: so the executor reads agy's quota through a run of its own binary
// outside its sandbox, which finds the desktop's bus as a session start does.

// AgyUsageTimeout is how long agy may take to tell the quota: it answers
// with no turn of a model, in a second or two.
const AgyUsageTimeout = 60 * time.Second

// agyProgramEnv names the agy the installer chose.
const agyProgramEnv = "AACP_AGY"

// AgyUsageSpec is the poll the executor asks for: the data directory agy is
// pointed at, the panel's own, or the person's where the sign-in is a file of it.
type AgyUsageSpec struct {
	Dir string `json:"dir"`
}

// AgyUsageReport is what agy said: its output as it was, for the executor to
// read, and an error only where agy did not run to its end.
type AgyUsageReport struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr,omitempty"`
	Exit   int    `json:"exit"`
	Error  string `json:"error,omitempty"`
}

// AgyUsageArgs are what agy is started with to tell the quota.
func AgyUsageArgs(dir string) []string {
	return []string{"--gemini_dir=" + dir, "usage", "--json"}
}

// AgyUsage runs agy once for the quota of the sign-in of the host.
func AgyUsage(ctx context.Context, spec AgyUsageSpec) AgyUsageReport {
	if !filepath.IsAbs(spec.Dir) {
		return AgyUsageReport{Error: "agy's data directory is not an absolute path: " + spec.Dir}
	}
	if err := os.MkdirAll(spec.Dir, 0o700); err != nil {
		return AgyUsageReport{Error: fmt.Sprintf("agy's data directory was not made: %v", err)}
	}
	ctx, cancel := context.WithTimeout(ctx, AgyUsageTimeout)
	defer cancel()
	program, _ := AgyProgram()
	cmd := exec.CommandContext(ctx, program, AgyUsageArgs(spec.Dir)...)
	// Started in its data directory, agy reads the settings of no project.
	// Its input stays /dev/null: a question asked would hang the poll.
	cmd.Dir, cmd.Env = spec.Dir, agyEnv(os.Environ(), hostcfg.Load().Display)
	out, errs := summaryOutput{max: 64 << 10}, summaryOutput{max: 8 << 10}
	cmd.Stdout, cmd.Stderr = &out, &errs
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	rep := AgyUsageReport{Stdout: out.String(), Stderr: strings.TrimSpace(errs.String())}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		rep.Error = fmt.Sprintf("agy did not tell the quota in %s", AgyUsageTimeout)
	case errors.As(err, &exit):
		rep.Exit = exit.ExitCode()
	case err != nil:
		rep.Error = fmt.Sprintf("agy did not start: %v", err)
	case out.full:
		rep.Error = "agy's answer exceeds the response limit"
	}
	return rep
}

// AgyProgram is the agy a poll runs, looked for as the installer looks for
// it: the one the installer chose, else the one PATH finds, else where
// Google's install script puts it. found says whether it is there to run:
// the executor asks before it starts a unit for a poll, so a host without
// agy starts none.
func AgyProgram() (program string, found bool) {
	if p := strings.TrimSpace(os.Getenv(agyProgramEnv)); p != "" {
		_, err := exec.LookPath(p)
		return p, err == nil
	}
	if path, err := exec.LookPath("agy"); err == nil {
		return path, true
	}
	if home, err := os.UserHomeDir(); err == nil {
		native := filepath.Join(home, ".local", "bin", "agy")
		if _, err := exec.LookPath(native); err == nil {
			return native, true
		}
	}
	return "agy", false
}

// agyEnv is the environment of the poll: the one it inherited with nothing
// of a desktop in it but the desktop's bus. agy that finds no sign-in opens
// a browser on the person's screen through xdg-open, and a poll every minute
// would open one a minute; with no display, and BROWSER a program that does
// nothing, it opens none. Its updater stays off: a poll is no time to replace
// the program a session runs. The bus is the desktop's, where the sign-in
// is, and the inherited one where no desktop is found or its socket is gone.
func agyEnv(own []string, display string) []string {
	bus := ""
	out := make([]string, 0, len(own)+3)
	for _, kv := range own {
		name, value, _ := strings.Cut(kv, "=")
		if name == "DBUS_SESSION_BUS_ADDRESS" {
			bus = value
		}
		if slices.Contains(graphicalVars, name) || name == "BROWSER" || name == "AGY_CLI_DISABLE_AUTO_UPDATE" {
			continue
		}
		out = append(out, kv)
	}
	if desk, ok := graphicalEnv(display); ok {
		if addr := desk["DBUS_SESSION_BUS_ADDRESS"]; addr != "" && checkBus(addr) == "" {
			bus = addr
		}
	}
	if bus != "" {
		out = append(out, "DBUS_SESSION_BUS_ADDRESS="+bus)
	}
	// Only "true" turns the updater off; agy reads no other word for it.
	return append(out, "BROWSER=true", "AGY_CLI_DISABLE_AUTO_UPDATE=true")
}
