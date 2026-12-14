package main

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/contourrules"
	"aacpanel/internal/contours"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

func (s *Server) apiCreateContourRule(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	var body store.ContourRuleEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	rule, err := s.db.CreateContourRule(r.Context(), id, body)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"rule": rule})
}

func (s *Server) apiUpdateContourRule(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "contour rule")
	if !ok {
		return
	}
	var body store.ContourRuleEdit
	if !decodeProfileBody(w, r, &body) {
		return
	}
	rule, err := s.db.UpdateContourRule(r.Context(), id, body, 0)
	if err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, map[string]any{"rule": rule})
}

func (s *Server) apiDeleteContourRule(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "contour rule")
	if !ok {
		return
	}
	if _, err := s.db.DeleteContourRule(r.Context(), id, 0); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

func (s *Server) apiReorderContourRules(w http.ResponseWriter, r *http.Request) {
	id, ok := s.profileID(w, r, "profile")
	if !ok {
		return
	}
	var body orderBody
	if !decodeProfileBody(w, r, &body) {
		return
	}
	if err := s.db.ReorderContourRules(r.Context(), id, body.IDs); err != nil {
		profilesError(w, err)
		return
	}
	s.writeProfiles(w, r, nil)
}

func (s *Server) apiContourRulesSession(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	var in contourrules.SessionLookup
	if !decodeProfileBody(w, r, &in) {
		return
	}
	if _, isPeer := peerNameOfConversation(in.Conversation); isPeer {
		http.Error(w, "peers cannot read contour rules", http.StatusForbidden)
		return
	}
	profiles, err := s.db.Profiles(r.Context())
	if err != nil {
		profilesError(w, err)
		return
	}
	lookup := in
	if in.Conversation != "" && s.host != nil {
		if live, ok := s.host.LiveSessionOf(in.Conversation); ok {
			if live.Agent != "" {
				lookup.Agent = live.Agent
			}
			if live.CWD != "" {
				lookup.CWD = live.CWD
			}
			if live.ConfigDir != "" {
				lookup.ConfigDir = live.ConfigDir
			}
			if live.CodexHome != "" {
				lookup.CodexHome = live.CodexHome
			}
			if live.AgyHome != "" {
				lookup.AgyHome = live.AgyHome
			}
			if live.Profile != "" {
				lookup.Profile = live.Profile
			}
		}
	}
	profile, ok := s.resolveContourForSession(r.Context(), profiles, lookup)
	if !ok {
		writeJSON(w, contourrules.ActiveSet{Rules: []string{}})
		return
	}
	rules, err := s.db.ActiveContourRules(r.Context(), profile.ID)
	if err != nil {
		profilesError(w, err)
		return
	}
	texts := make([]string, 0, len(rules))
	for _, rule := range rules {
		texts = append(texts, rule.Text)
	}
	writeJSON(w, contourrules.ActiveSet{
		ContourID: profile.ID,
		Contour:   profile.Name,
		Hash:      contourrules.Hash(texts),
		Rules:     texts,
	})
}

func (s *Server) apiContourRulesTool(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	var in contourrules.ToolRequest
	if !decodeProfileBody(w, r, &in) {
		return
	}
	if in.Conversation == "" {
		http.Error(w, "the caller conversation is required", http.StatusBadRequest)
		return
	}
	if _, isPeer := peerNameOfConversation(in.Conversation); isPeer {
		http.Error(w, "peers cannot modify contour rules", http.StatusForbidden)
		return
	}
	if s.host == nil {
		http.Error(w, "the caller needs a live session snapshot", http.StatusServiceUnavailable)
		return
	}
	live, ok := s.host.LiveSessionOf(in.Conversation)
	if !ok || live.Name == "" {
		http.Error(w, "the caller has no named live session", http.StatusConflict)
		return
	}
	profiles, err := s.db.Profiles(r.Context())
	if err != nil {
		profilesError(w, err)
		return
	}
	caller, ok := s.resolveContourForSession(r.Context(), profiles, contourrules.SessionLookup{
		Conversation: live.SessionID,
		Agent:        live.Agent,
		ConfigDir:    live.ConfigDir,
		CodexHome:    live.CodexHome,
		AgyHome:      live.AgyHome,
		Profile:      live.Profile,
		CWD:          live.CWD,
	})
	if !ok {
		http.Error(w, "the caller does not belong to any contour", http.StatusNotFound)
		return
	}

	ctx := store.WithActor(r.Context(), live.Name)
	var touched *contourrules.Rule
	switch in.Action {
	case "list":
	case "add":
		created, err := s.db.CreateContourRule(ctx, caller.ID, store.ContourRuleEdit{
			Text:     in.Text,
			Enabled:  in.Enabled,
			Position: in.Position,
		})
		if err != nil {
			profilesError(w, err)
			return
		}
		touched = &created
	case "update":
		if in.ID <= 0 {
			http.Error(w, "a positive rule id is required", http.StatusBadRequest)
			return
		}
		updated, err := s.db.UpdateContourRule(ctx, in.ID, store.ContourRuleEdit{
			Text:    in.Text,
			Enabled: in.Enabled,
		}, caller.ID)
		if err != nil {
			profilesError(w, err)
			return
		}
		touched = &updated
	case "delete":
		if in.ID <= 0 {
			http.Error(w, "a positive rule id is required", http.StatusBadRequest)
			return
		}
		deleted, err := s.db.DeleteContourRule(ctx, in.ID, caller.ID)
		if err != nil {
			profilesError(w, err)
			return
		}
		touched = &deleted
	case "move":
		if in.ID <= 0 || in.Position == nil {
			http.Error(w, "rule id and position are required", http.StatusBadRequest)
			return
		}
		reordered, err := s.db.MoveContourRule(ctx, in.ID, *in.Position, caller.ID)
		if err != nil {
			profilesError(w, err)
			return
		}
		for i := range reordered {
			if reordered[i].ID == in.ID {
				r := reordered[i]
				touched = &r
				break
			}
		}
	default:
		http.Error(w, "unknown contour_rules action "+in.Action, http.StatusBadRequest)
		return
	}

	rules, err := s.db.ContourRules(ctx, caller.ID)
	if err != nil {
		profilesError(w, err)
		return
	}
	writeJSON(w, contourrules.ToolResponse{
		Contour: caller.Name,
		Rule:    touched,
		Rules:   rules,
	})
}

func (s *Server) resolveContourForSession(ctx context.Context, profiles []store.Profile, in contourrules.SessionLookup) (*store.Profile, bool) {
	if len(profiles) == 0 {
		return nil, false
	}
	byID := make(map[int]*store.Profile, len(profiles))
	byName := make(map[string]*store.Profile, len(profiles))
	for i := range profiles {
		byID[profiles[i].ID] = &profiles[i]
		byName[profiles[i].Name] = &profiles[i]
	}
	ids := contourIDsOf(profiles)
	states := s.contourStates()

	agent := in.Agent
	if agent == "" {
		switch {
		case in.CodexHome != "":
			agent = schema.AgentCodex
		case in.AgyHome != "":
			agent = schema.AgentAgy
		default:
			agent = schema.AgentClaude
		}
	}

	switch agent {
	case schema.AgentCodex:
		if home := cleanDir(in.CodexHome); home != "" {
			if contour, homeAgent, _, ok := contourhome.Parse(home); ok {
				if homeAgent != schema.AgentCodex {
					return nil, false
				}
				p := byName[contour]
				return p, p != nil
			}
			for i := range profiles {
				if want := cleanDir(states.codexOf(profiles[i])); want != "" && want == home {
					return &profiles[i], true
				}
			}
			base := filepath.Base(home)
			if base == ".codex" {
				p := byName[contours.Personal]
				return p, p != nil
			}
			for i := range profiles {
				if profiles[i].Name == base {
					return &profiles[i], true
				}
				if dir := cleanDir(profiles[i].ConfigDir); dir != "" {
					if strings.TrimLeft(filepath.Base(dir), ".") == base || contours.SuggestedName(dir, "") == base {
						return &profiles[i], true
					}
				}
			}
			return nil, false
		}
	case schema.AgentAgy:
		if home := cleanDir(in.AgyHome); home != "" {
			if contour, homeAgent, _, ok := contourhome.Parse(home); ok {
				if homeAgent != schema.AgentAgy {
					return nil, false
				}
				p := byName[contour]
				return p, p != nil
			}
			if filepath.Base(home) == ".gemini" {
				if in.Profile != "" {
					p := byName[in.Profile]
					return p, p != nil
				}
				p := byName[contours.Personal]
				return p, p != nil
			}
			if in.Profile != "" {
				p := byName[in.Profile]
				return p, p != nil
			}
			base := strings.TrimLeft(filepath.Base(home), ".")
			for i := range profiles {
				if profiles[i].Name == base {
					return &profiles[i], true
				}
				if dir := cleanDir(profiles[i].ConfigDir); dir != "" {
					if strings.TrimLeft(filepath.Base(dir), ".") == base || contours.SuggestedName(dir, "") == base {
						return &profiles[i], true
					}
				}
			}
			return nil, false
		}
	default:
		if dir := cleanDir(in.ConfigDir); dir != "" {
			if id := ids.of(dir); id != 0 {
				p := byID[id]
				return p, p != nil
			}
			if _, _, _, ok := contourhome.Parse(dir); ok {
				return nil, false
			}
			if filepath.Base(dir) == ".claude" {
				p := byName[contours.Personal]
				return p, p != nil
			}
			return nil, false
		}
	}

	if in.Profile != "" {
		p := byName[in.Profile]
		return p, p != nil
	}
	if cwd := cleanDir(in.CWD); cwd != "" {
		worktrees := s.worktreesFor(ctx, profiles, cwd, s.worktrees())
		if found, ok := projectAt(profiles, cwd, worktrees, s.db.ProjectRoots()); ok {
			p := byID[found.profile.ID]
			return p, p != nil
		}
		var best *store.Profile
		bestLen := 0
		for i := range profiles {
			prefix := cleanDir(profiles[i].Prefix)
			if prefix == "" || prefix == "*" || !filepath.IsAbs(prefix) {
				continue
			}
			if cwd == prefix || strings.HasPrefix(cwd, strings.TrimRight(prefix, "/")+"/") {
				if len(prefix) > bestLen {
					bestLen = len(prefix)
					best = &profiles[i]
				}
			}
		}
		if best != nil {
			return best, true
		}
	}
	return nil, false
}
