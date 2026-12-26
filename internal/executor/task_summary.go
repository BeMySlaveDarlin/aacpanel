package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/launcher"
	"aacpanel/internal/schema"
)

func (e *Executor) runOneShot(ctx context.Context, what string, spec launcher.SummarySpec) (launcher.Summary, error) {
	bin, err := launcherPath()
	if err != nil {
		return launcher.Summary{}, err
	}
	limit := spec.Timeout
	if limit <= 0 {
		limit = launcher.SummaryTimeout
	}
	if deadline, ok := ctx.Deadline(); ok {
		if left := time.Until(deadline); left > 0 && left < limit {
			limit = left
		}
	}
	spec.Timeout = limit
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var report launcher.Summary
	if err := e.runUnit(ctx, bin, summaryFlag, what, e.memory.Session, spec, &report); err != nil {
		return launcher.Summary{}, err
	}
	if strings.TrimSpace(report.Text) == "" || len(report.Text) > 64<<10 || report.Model == "" {
		return launcher.Summary{}, fmt.Errorf("the launcher returned an invalid summary")
	}
	if spec.Model != "" && report.Model != spec.Model {
		return launcher.Summary{}, fmt.Errorf("the launcher returned model %q instead of %q", report.Model, spec.Model)
	}
	return report, nil
}

func (e *Executor) taskSummary(ctx context.Context, req action.Request) (string, error) {
	if req.Project == nil || req.Contour == "" || strings.TrimSpace(req.Text) == "" || len(req.Text) > 256<<10 {
		return "", fmt.Errorf("a summary needs a mapped contour project and a bounded prompt")
	}
	agent := schema.AgentClaude
	model, effort := "", ""
	if req.Summary != nil {
		if req.Summary.Agent != "" {
			agent = req.Summary.Agent
		}
		model = req.Summary.Model
		effort = req.Summary.Effort
	}
	if err := served(agent); err != nil {
		return "", err
	}
	spec := launcher.SummarySpec{
		Agent:  agent,
		Prompt: req.Text,
		Model:  model,
		Effort: effort,
	}
	switch agent {
	case schema.AgentClaude:
		p, err := chooseProject(req.Target, req.Project)
		if err != nil {
			return "", err
		}
		if err := claudeHomed(p); err != nil {
			return "", err
		}
		if spec.Model == "" {
			spec.Model = os.Getenv("AACP_TASK_SUMMARY_MODEL")
			if spec.Model == "" {
				spec.Model = "sonnet"
			}
		}
		spec.Dir = p.Path
		spec.ClaudeBin = p.ClaudeBin
		spec.ConfigDir = p.ConfigDir
		spec.ConfigOverride = p.ConfigOverride
	case schema.AgentCodex:
		p, err := chooseProject(req.Target, req.Project)
		if err != nil {
			return "", err
		}
		home, err := resolveCodexHome(p)
		if err != nil {
			return "", err
		}
		program, err := codexBin()
		if err != nil {
			return "", err
		}
		spec.Dir = p.Path
		spec.CodexBin = program
		spec.CodexHome = home.Dir
	case schema.AgentAgy:
		program, found := launcher.AgyProgram()
		if !found {
			return "", fmt.Errorf("agy is not installed on this host")
		}
		spec.Dir = req.Project.Path
		spec.AgyBin = program
	default:
		return "", fmt.Errorf("unknown summary agent %q", agent)
	}

	report, err := e.runOneShot(ctx, "summarizing tasks", spec)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(report)
	return string(raw), err
}
