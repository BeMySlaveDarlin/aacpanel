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
	"aacpanel/internal/launcher"
	formquestion "aacpanel/internal/question"
	"aacpanel/internal/request"
	"aacpanel/internal/schema"
	"aacpanel/internal/stream"
)

// checkTarget finds whether target names a live Codex or Gemini session and
// returns its identity and working directory without touching external binaries.
func (e *Executor) checkTarget(target, conversation string) (agent, home, dir string, matched bool, err error) {
	if th, err := e.codexSession(target); err != nil {
		return "", "", "", false, err
	} else if th != nil {
		if th.ID != conversation {
			return "", "", "", false, errors.New("the session runs another conversation")
		}
		return schema.AgentCodex, th.Link.Home(), th.Link.Directory(th.ID), true, nil
	}
	if sum, err := e.agySession(target); err != nil {
		return "", "", "", false, err
	} else if sum != nil {
		if sum.SessionID != conversation {
			return "", "", "", false, errors.New("the session runs another conversation")
		}
		return schema.AgentAgy, "", sum.CWD, true, nil
	}
	if ts, err := e.agyTmuxSession(target); err != nil {
		return "", "", "", false, err
	} else if ts != nil {
		if ts.SessionID != conversation {
			return "", "", "", false, errors.New("the session runs another conversation")
		}
		return schema.AgentAgy, "", ts.CWD, true, nil
	}
	return "", "", "", false, nil
}

func checkSpec(agent, home, dir, prompt, sysPrompt string, isChecklist bool) (launcher.SummarySpec, error) {
	if dir == "" {
		dir = os.TempDir()
	}
	model, effort := formquestion.CheckModel(agent, isChecklist)
	spec := launcher.SummarySpec{
		Agent:        agent,
		Dir:          dir,
		Prompt:       prompt,
		SystemPrompt: sysPrompt,
		Model:        model,
		Effort:       effort,
		Timeout:      formquestion.CheckTimeout,
	}
	switch agent {
	case schema.AgentCodex:
		bin, err := codexBin()
		if err != nil {
			return launcher.SummarySpec{}, err
		}
		spec.CodexBin = bin
		spec.CodexHome = home
	case schema.AgentAgy:
		prog, found := launcher.AgyProgram()
		if !found {
			return launcher.SummarySpec{}, errors.New("agy is not installed on this host")
		}
		spec.AgyBin = prog
	default:
		return launcher.SummarySpec{}, fmt.Errorf("unsupported check agent %q", agent)
	}
	return spec, nil
}

// Question takes the contour from the live session, never a path supplied by
// the service, and asks the session's agent model (claude -p for Claude, or a
// one-off summary run for Codex and Gemini when enabled).
func (e *Executor) Question(ctx context.Context, target, conversation, text, human string, alreadyAsked []string) (formquestion.Verdict, error) {
	agent, home, dir, matched, err := e.checkTarget(target, conversation)
	if err != nil {
		return formquestion.Verdict{}, err
	}
	if matched {
		if !formquestion.QuestionCheckEnabled(agent) {
			return formquestion.Verdict{}, fmt.Errorf("%s turn question check is disabled", agent)
		}
		body, err := stream.QuestionPayload(text, human, alreadyAsked)
		if err != nil {
			return formquestion.Verdict{}, err
		}
		spec, err := checkSpec(agent, home, dir, string(body), stream.QuestionPrompt, false)
		if err != nil {
			return formquestion.Verdict{}, err
		}
		rep, err := e.runOneShot(ctx, "classifying turn question", spec)
		if err != nil {
			return formquestion.Verdict{}, err
		}
		return stream.ParseQuestionReply(rep.Text)
	}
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
