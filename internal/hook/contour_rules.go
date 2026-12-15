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

func startContourRules(state, fields map[string]any) string {
	id, _ := fields["session_id"].(string)
	set, ok := lookupContourRules(state, fields, id, taskContextTimeout)
	if !ok || len(set.Rules) == 0 {
		return ""
	}
	return contourrules.Format(set.Contour, set.Rules)
}
