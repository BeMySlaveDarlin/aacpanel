package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"aacpanel/internal/action"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

type moveWay struct {
	Name         string
	Conversation string
	Caller       string
	Project      *action.Project
	ProjectID    int
	FromDir      string
	Intent       string
	Anyway       bool
}

// checkMoveCaller verifies child ownership on the host before pauseMu is taken,
// mirroring prepareConvert so a caller can move only a child opened by its own
// conversation through session_open.
func (s *Server) checkMoveCaller(ctx context.Context, target string, params map[string]any) (caller, childConv string, status int, err error) {
	rawCaller, hasCaller := params["caller"]
	if !hasCaller {
		return "", "", 0, nil
	}
	var ok bool
	caller, ok = rawCaller.(string)
	if !ok || caller == "" || target == "" {
		return "", "", http.StatusBadRequest, errors.New("a child move needs a caller conversation and a target name")
	}
	if conv, _ := params["conversation"].(string); conv != "" && conv != caller {
		return "", "", http.StatusBadRequest, errors.New("a child move cannot name a different conversation than its caller")
	}
	if err := (action.Request{Ask: action.AskChild, Target: target, Caller: caller}).Validate(); err != nil {
		return "", "", http.StatusBadRequest, err
	}
	checked, err := s.exec.CheckChild(ctx, target, caller)
	if err != nil {
		st := http.StatusForbidden
		if errors.Is(err, action.ErrUnavailable) {
			st = http.StatusServiceUnavailable
		}
		return "", "", st, err
	}
	if checked == caller {
		return "", "", http.StatusForbidden, errors.New("a child move cannot target the calling session itself")
	}
	return caller, checked, 0, nil
}

// movePlan resolves the live Gemini (agy) ACP session and verifies that the
// target directory belongs to the same mapped project (or one of its worktrees)
// and differs from the session's current directory.
func (s *Server) movePlan(ctx context.Context, target string, params map[string]any, caller, childConv string) (moveWay, int, error) {
	var options struct {
		Dir          string `json:"dir"`
		Conversation string `json:"conversation"`
		Caller       string `json:"caller"`
		Intent       string `json:"intent"`
		Anyway       bool   `json:"anyway"`
	}
	raw, err := json.Marshal(params)
	if err == nil {
		err = json.Unmarshal(raw, &options)
	}
	if err != nil {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("invalid move options: %w", err)
	}
	if strings.TrimSpace(options.Dir) == "" {
		return moveWay{}, http.StatusBadRequest, errors.New("moving a session needs a target directory (dir)")
	}
	if !filepath.IsAbs(options.Dir) {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("target directory %q is not absolute", options.Dir)
	}
	if caller == "" && strings.TrimSpace(options.Intent) == "" {
		return moveWay{}, http.StatusBadRequest, errors.New("moving this session needs a continuation message (intent)")
	}
	if options.Intent != "" {
		if err := action.RestartIntent(options.Intent); err != nil {
			return moveWay{}, http.StatusBadRequest, err
		}
	}

	var (
		live host.LiveSession
		ok   bool
	)
	if childConv != "" {
		live, ok = s.host.LiveSessionOf(childConv)
		if !ok {
			return moveWay{}, http.StatusConflict, fmt.Errorf("no live session runs conversation %s", childConv)
		}
	} else if options.Conversation != "" {
		live, ok = s.host.LiveSessionOf(options.Conversation)
		if !ok {
			return moveWay{}, http.StatusConflict, fmt.Errorf("no live session runs conversation %s", options.Conversation)
		}
		if target != "" && target != live.Name {
			return moveWay{}, http.StatusBadRequest, fmt.Errorf("conversation %s runs in session %s, not in %s", options.Conversation, live.Name, target)
		}
	} else if target != "" {
		live, ok = s.host.LiveSession(target)
		if !ok {
			return moveWay{}, http.StatusConflict, fmt.Errorf("session %s is not live", target)
		}
	} else {
		return moveWay{}, http.StatusBadRequest, errors.New("moving a session needs its conversation or target name")
	}

	if why := s.agentOutOfReach(live.Name); why != "" {
		return moveWay{}, http.StatusConflict, errors.New(why)
	}
	if live.Transport == "bg" {
		return moveWay{}, http.StatusConflict, errors.New("Claude Code background sessions cannot be moved with session_move")
	}
	switch currentAgent(live) {
	case schema.AgentClaude:
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("session %s runs Claude Code: use EnterWorktree to move a Claude session to another worktree instead of session_move", live.Name)
	case schema.AgentCodex:
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("session %s runs Codex: only Gemini (agy) sessions on the ACP holder can be moved to another directory", live.Name)
	}
	if live.Outside || live.SessionID == "" || live.CWD == "" {
		return moveWay{}, http.StatusConflict, errors.New("moving a session needs a managed live Gemini session with a known conversation and directory")
	}
	if live.Transport != action.SwitchStream {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("session %s runs Gemini in %s: moving to another directory requires the ACP holder", live.Name, live.Transport)
	}
	if err := s.serves(schema.AgentAgy); err != nil {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("session %s cannot be moved: %w", live.Name, err)
	}

	curWant, curFound, err := s.launchProject(ctx, nil, live.CWD, "")
	if err != nil {
		return moveWay{}, http.StatusBadRequest, err
	}
	if curWant == nil {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("session %s cannot be moved: its current directory %s is not in a project of the map", live.Name, live.CWD)
	}

	want, targetFound, err := s.projectIn(ctx, options.Dir)
	if err != nil {
		return moveWay{}, http.StatusBadRequest, err
	}
	if targetFound.project.ID != curFound.project.ID {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("directory %s belongs to project %q, while session %s runs in project %q: move only within the same project or its worktrees",
			want.Path, targetFound.project.Name, live.Name, curFound.project.Name)
	}
	if cleanDir(want.Path) == cleanDir(live.CWD) {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("session %s is already working in %s: name a different directory in the same project", live.Name, live.CWD)
	}

	if err := s.asAgy(ctx, want, targetFound); err != nil {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("session %s cannot be moved: %w", live.Name, err)
	}
	if live.AgyHome != "" {
		// Moving forks from the live conversation's SQLite database, so it must
		// stay in the account home that holds it.
		if c, a, n, parsed := contourhome.Parse(live.AgyHome); parsed && a == schema.AgentAgy && c == targetFound.profile.Name {
			if acc, exists := findAgyAccount([]store.Profile{targetFound.profile}, c, n); exists {
				want.Account, want.ConfigDir, want.Contour = startRef(c, acc), "", ""
			}
		}
	}
	if err := homeless(want, targetFound); err != nil {
		return moveWay{}, http.StatusBadRequest, fmt.Errorf("session %s cannot be moved: %w", live.Name, err)
	}
	want.Session = live.Name
	want.Parent = live.OpenedBy()

	return moveWay{
		Name:         live.Name,
		Conversation: live.SessionID,
		Caller:       caller,
		Project:      want,
		ProjectID:    targetFound.project.ID,
		FromDir:      live.CWD,
		Intent:       options.Intent,
		Anyway:       options.Anyway,
	}, 0, nil
}
