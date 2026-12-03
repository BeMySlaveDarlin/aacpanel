package executor

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"aacpanel/internal/contourhome"
	registry "aacpanel/internal/contours"
	formquestion "aacpanel/internal/question"
	"aacpanel/internal/stream"
)

// Question takes the contour from the live session, never a path supplied by
// the service, and asks claude -p as probeOf runs it.
func (e *Executor) Question(ctx context.Context, target, conversation, text, human string, alreadyAsked []string) (formquestion.Verdict, error) {
	s, err := findOneLiveSession(target)
	if err != nil {
		return formquestion.Verdict{}, err
	}
	if s.SessionID != conversation {
		return formquestion.Verdict{}, errors.New("the session runs another conversation")
	}
	probe, err := probeOf(s)
	if err != nil {
		return formquestion.Verdict{}, err
	}
	return stream.ClassifyQuestion(ctx, probe, text, human, alreadyAsked)
}

// probeOf is how the executor runs claude -p for a live session — the review
// of its checklist, the reading of its question — on the account the session
// spends. A session on the home of an account of a working contour runs it on
// that home, named as the config directory over any wrapper, the way the
// session itself started; the home is told by the names read off the path and
// built again under this host's root, never taken as given. Any other session
// runs it in the root of the contour the registry lists for its config
// directory, where the wrapper of the contours picks the account by the
// directory, as for the probe of the limits.
func probeOf(s liveSession) (stream.Probe, error) {
	bin := os.Getenv(probeClaudeEnv)
	if bin == "" {
		bin = "claude"
	}
	if home, ok := claudeAccountHome(s.Config); ok {
		dir, err := probeDir("")
		return stream.Probe{Bin: bin, Dir: dir, ConfigDir: home}, err
	}
	for _, c := range registry.Load() {
		if c.Config != s.Config {
			continue
		}
		dir, err := probeDir(c.Prefix)
		return stream.Probe{Bin: bin, Dir: dir}, err
	}
	return stream.Probe{}, errors.New("the session's contour is not registered")
}

// claudeAccountHome is the home of a claude account of a working contour a
// config directory is, as this host builds it from the names on the path.
func claudeAccountHome(config string) (string, bool) {
	contour, agent, name, ok := contourhome.Parse(config)
	if !ok || agent != "claude" {
		return "", false
	}
	of, err := agentOf(contour, agent)
	if err != nil || of.Account(name) != filepath.Clean(config) {
		return "", false
	}
	return of.Account(name), true
}
