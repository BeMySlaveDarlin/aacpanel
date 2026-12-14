package hook

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/contourrules"
	"aacpanel/internal/hostcfg"
)

const (
	contourRulesWait = 500 * time.Millisecond
	codexHookBudget  = 2500
	codexMCPFresh    = 10 * time.Minute
)

func contourRulesStatePath(dir, id string) string {
	if dir == "" || id == "" || notSession.MatchString(id) {
		return ""
	}
	return filepath.Join(dir, "contour-rules-"+id+".state")
}

func writeContourRuleMark(path, mark string) {
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	tmp := path + ".tmp"
	if os.WriteFile(tmp, []byte(mark), 0o666) == nil {
		_ = os.Rename(tmp, path)
	}
}

func lookupContourRules(state, fields map[string]any, id string, timeout time.Duration) (contourrules.ActiveSet, bool) {
	req := contourrules.SessionLookup{
		Conversation: id,
		CWD:          where(fields),
	}
	sess := sessionOf(state, id)
	switch {
	case fromAgy():
		req.Agent = "agy"
		home, _ := sess["agyHome"].(string)
		if home == "" {
			artifact, _ := fields["agy_artifact_dir"].(string)
			home = agyHomeFromArtifact(artifact)
		}
		if home != "" {
			if resolved, ok := contourhome.HomeOf(home); ok {
				home = resolved
			}
			req.AgyHome = filepath.Clean(home)
		}
		req.Profile, _ = sess["profile"].(string)
	default:
		if home, isCodex := codexHome(state, fields); isCodex {
			req.Agent = "codex"
			if resolved, ok := contourhome.HomeOf(home); ok {
				home = resolved
			}
			req.CodexHome = filepath.Clean(home)
		} else {
			req.Agent = "claude"
			dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
			if dir == "" {
				dir, _ = sess["configDir"].(string)
			}
			if dir != "" {
				if resolved, ok := contourhome.HomeOf(dir); ok {
					dir = resolved
				}
				req.ConfigDir = filepath.Clean(dir)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	set, err := contourrules.Lookup(ctx, hostcfg.PanelURL(), req)
	if err != nil {
		return contourrules.ActiveSet{}, false
	}
	return set, true
}

func startContourRules(dir string, state, fields map[string]any) string {
	id, _ := fields["session_id"].(string)
	set, ok := lookupContourRules(state, fields, id, taskContextTimeout)
	if !ok || len(set.Rules) == 0 {
		return ""
	}
	if agent, _ := fields["agent_id"].(string); agent == "" {
		if path := contourRulesStatePath(dir, id); path != "" {
			compacts, _ := number(sessionOf(state, id)["compacts"])
			writeContourRuleMark(path, set.Hash+":"+whole(compacts))
		}
	}
	return contourrules.Format(set.Contour, set.Rules)
}

func stampContourRules(dir string, state, fields map[string]any, id string, isCodex bool, codexHomeDir string, now time.Time, usedRunes int) string {
	if agent, _ := fields["agent_id"].(string); agent != "" {
		return ""
	}
	path := contourRulesStatePath(dir, id)
	if path == "" {
		return ""
	}
	set, ok := lookupContourRules(state, fields, id, contourRulesWait)
	if !ok {
		return ""
	}
	said, err := os.ReadFile(path)
	told := err == nil

	if !told && isCodex {
		mcpPath := contourrules.CodexMCPPath(dir, codexHomeDir, where(fields))
		if mcpPath != "" {
			if info, err := os.Stat(mcpPath); err == nil && now.Sub(info.ModTime()) <= codexMCPFresh {
				if raw, err := os.ReadFile(mcpPath); err == nil && string(raw) == set.Hash {
					if set.Hash != "" {
						writeContourRuleMark(path, set.Hash+":0")
					}
					return ""
				}
			}
		}
	}

	if len(set.Rules) == 0 {
		if !told {
			return ""
		}
		_ = os.Remove(path)
		return contourrules.ClearedNotice
	}

	compacts, _ := number(sessionOf(state, id)["compacts"])
	mark := set.Hash + ":" + whole(compacts)
	if told && string(said) == mark {
		return ""
	}
	writeContourRuleMark(path, mark)
	if isCodex {
		budget := codexHookBudget - usedRunes - 2
		if budget < 120 {
			budget = 120
		}
		return contourrules.FormatBounded(set.Contour, set.Rules, budget)
	}
	return contourrules.Format(set.Contour, set.Rules)
}
