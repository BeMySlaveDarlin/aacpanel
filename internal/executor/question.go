package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/contourhome"
	registry "aacpanel/internal/contours"
	formquestion "aacpanel/internal/question"
	"aacpanel/internal/request"
	"aacpanel/internal/stream"
)

// Question takes the contour from the live session, never a path supplied by
// the service, and asks claude -p as probeOf runs it.
func (e *Executor) Question(ctx context.Context, target, conversation, text, human string, alreadyAsked []string) (formquestion.Verdict, error) {
	probe, err := probeOfConversation(target, conversation)
	if err != nil {
		return formquestion.Verdict{}, err
	}
	return stream.ClassifyQuestion(ctx, probe, text, human, alreadyAsked)
}

// DraftCard asks for the card of a step in the contour Question asks in.
func (e *Executor) DraftCard(ctx context.Context, target, conversation, text, human string, in request.DraftInput) (request.Draft, error) {
	probe, err := probeOfConversation(target, conversation)
	if err != nil {
		return request.Draft{}, err
	}
	return stream.DraftCard(ctx, probe, text, human, in)
}

func probeOfConversation(target, conversation string) (stream.Probe, error) {
	s, err := findOneLiveSession(target)
	if err != nil {
		return stream.Probe{}, err
	}
	if s.SessionID != conversation {
		return stream.Probe{}, errors.New("the session runs another conversation")
	}
	return probeOf(s)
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
		if err != nil {
			return stream.Probe{}, err
		}
		return homeProbe(bin, dir, home)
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

// homeProbe is a claude -p on the home of a claude account, spending what the
// sessions on the home spend: the sign-in of the home through bin, or the
// token of an account on its token through the binary a session on the home
// starts on, which no wrapper of a contour signs in otherwise. An account on
// its token whose token is not there is not probed at all: the sign-in of its
// home is another account's.
func homeProbe(bin, dir, home string) (stream.Probe, error) {
	token, on, err := accounttoken.OfHome(home)
	if err != nil {
		return stream.Probe{}, err
	}
	if !on {
		return stream.Probe{Bin: bin, Dir: dir, ConfigDir: home}, nil
	}
	native, err := backgroundClaude()
	if err != nil {
		return stream.Probe{}, fmt.Errorf("a probe on the token of an account runs on the binary its sessions start on: %w", err)
	}
	return stream.Probe{Bin: native, Dir: dir, ConfigDir: home, Token: token}, nil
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
