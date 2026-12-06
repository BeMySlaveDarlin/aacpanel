package stream

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"time"

	"aacpanel/internal/accounttoken"
)

// The subscription limits of a contour are known to claude alone: a terminal
// hands them to its status line, which writes the contour's snapshot, and
// claude -p runs no status line. So a contour whose snapshot has aged is
// asked by a probe of its own: a claude -p on haiku, started in the contour,
// says one word and tells the limits of the account with the answer. It keeps
// no session and no transcript, loads no MCP server and no tool, and leaves
// the sessions of the contour alone.

// ProbeArgs are what the probe starts claude with, after the binary.
var ProbeArgs = []string{
	"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
	"--model", "haiku", "--no-session-persistence", "--strict-mcp-config", "--setting-sources", "project",
	"--max-turns", "1", "--tools", "", "--system-prompt", "Reply with one word.",
}

// probeWait is how long a probe may take: a claude starts in a second or
// two, and the answer to one word is shorter still.
const probeWait = 60 * time.Second

type limitWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    *int64   `json:"resetsAt"`
}

func (w *limitWindow) told() bool { return w != nil && w.Utilization != nil }

// ProbeLimits starts a probe as p says and returns the snapshot of the
// limits of the account it runs on, in the form the status line writes.
func ProbeLimits(ctx context.Context, p Probe, now time.Time) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	cmd := p.command(ctx, ProbeArgs...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("the probe did not start: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	send := func(obj any) error {
		line, _ := json.Marshal(obj)
		_, err := stdin.Write(append(line, '\n'))
		return err
	}
	if err := send(map[string]any{"type": "control_request", "request_id": "limits-1",
		"request": map[string]any{"subtype": "initialize"}}); err != nil {
		return nil, err
	}
	var five, seven *limitWindow
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<16), 1<<22)
	for sc.Scan() {
		var ev struct {
			Type     string `json:"type"`
			IsError  bool   `json:"is_error"`
			Result   string `json:"result"`
			Response struct {
				RequestID string `json:"request_id"`
			} `json:"response"`
			Info struct {
				Windows struct {
					Five  *limitWindow `json:"five_hour"`
					Seven *limitWindow `json:"seven_day"`
				} `json:"unifiedWindows"`
			} `json:"rate_limit_info"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "control_response":
			if ev.Response.RequestID == "limits-1" {
				if err := send(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "ok"}}); err != nil {
					return nil, err
				}
			}
		case "rate_limit_event":
			// An account with no five-hour window open is told the week alone.
			if w := ev.Info.Windows; w.Five != nil || w.Seven != nil {
				five, seven = w.Five, w.Seven
			}
		case "result":
			if five.told() || seven.told() {
				return snapshotOf(five, seven, now), nil
			}
			// A token claude refuses ends the turn in an error of claude's
			// own, and that error is what the card of the account says of it.
			if msg := strings.TrimSpace(ev.Result); ev.IsError && msg != "" {
				return nil, fmt.Errorf("%.300s", msg)
			}
			return nil, errors.New("claude answered and said nothing of the limits")
		}
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("the probe did not answer in %s", probeWait)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("the probe's answer was not read: %w", err)
	}
	if tail := strings.TrimSpace(stderr.String()); tail != "" {
		line, _, _ := strings.Cut(tail, "\n")
		return nil, fmt.Errorf("the probe ended before it answered: %.300s", line)
	}
	return nil, errors.New("the probe ended before it answered")
}

// Probe is how a claude -p of the panel runs: the program, the directory it
// starts in, and the config directory it runs with — the home of an account,
// the one a session beside runs on or the one whose limits are read, over any
// wrapper — or none, for the wrapper of the contours to pick the account by
// the directory.
type Probe struct {
	Bin, Dir, ConfigDir string
	// Token is the token of the account of ConfigDir where the account runs
	// on its token, empty where it runs on the sign-in of its home.
	Token string
}

func (p Probe) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, p.Bin, args...)
	cmd.Dir, cmd.Env = p.Dir, probeEnv(os.Environ())
	if p.ConfigDir != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+p.ConfigDir)
	}
	if p.Token != "" {
		cmd.Env = append(cmd.Env, accounttoken.Env+"="+p.Token)
	}
	return cmd
}

// probeEnv is the environment of the probe: the wrapper of the contours picks
// the account and the directory by where it starts, so nothing of the session
// the executor runs beside is passed on.
func probeEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "CLAUDE_CODE_") || name == "CLAUDECODE" || name == "CLAUDE_CONFIG_DIR" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// snapshotOf writes the windows as the status line does: the share spent in
// percent and when the window resets, in seconds. A window claude did not
// tell is left out rather than written as nothing spent.
func snapshotOf(five, seven *limitWindow, now time.Time) []byte {
	out := map[string]any{"at": now.Unix()}
	for key, w := range map[string]*limitWindow{"fiveHour": five, "sevenDay": seven} {
		if !w.told() {
			continue
		}
		part := map[string]any{"pct": math.Round(*w.Utilization*1000) / 10, "resetsAt": nil}
		if w.ResetsAt != nil {
			part["resetsAt"] = *w.ResetsAt
		}
		out[key] = part
	}
	snap, _ := json.Marshal(out)
	return append(snap, '\n')
}

// WriteSnapshot puts a snapshot where the collector reads it, in one rename.
func WriteSnapshot(path string, data []byte) error {
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
