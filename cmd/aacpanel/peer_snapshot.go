package main

import (
	"encoding/json"
	"log"
	"net/http"
)

const peerLimitsFreshSec = 900

type peerSnapshot struct {
	BootID         string              `json:"bootId,omitempty"`
	At             int64               `json:"at"`
	AtMs           int64               `json:"atMs,omitempty"`
	AgeSec         int64               `json:"ageSec"`
	SessionsAt     int64               `json:"sessionsAt,omitempty"`
	SessionsAgeSec int64               `json:"sessionsAgeSec,omitempty"`
	HostName       string              `json:"hostName,omitempty"`
	Agents         []string            `json:"agents,omitempty"`
	Sessions       []map[string]any    `json:"sessions"`
	SessionNotes   []string            `json:"sessionNotes,omitempty"`
	ProfileMap     []peerProfileNode   `json:"profileMap,omitempty"`
	Limits         []peerContourLimits `json:"limits,omitempty"`
}

type peerProjectNode struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Comment string `json:"comment,omitempty"`
	Session string `json:"session"`
	Agent   string `json:"agent"`
}

type peerGroupNode struct {
	Name     string            `json:"name"`
	Projects []peerProjectNode `json:"projects"`
}

type peerProfileNode struct {
	ID      int             `json:"id"`
	Profile string          `json:"profile"`
	Default bool            `json:"default,omitempty"`
	Groups  []peerGroupNode `json:"groups"`
}

type peerLimitWindow struct {
	Pct      float64 `json:"pct"`
	ResetsAt *int64  `json:"resetsAt,omitempty"`
}

type peerAgentLimits struct {
	Agent    string           `json:"agent"`
	Fresh    bool             `json:"fresh"`
	At       *float64         `json:"at,omitempty"`
	AgeSec   *int             `json:"ageSec,omitempty"`
	FiveHour *peerLimitWindow `json:"fiveHour,omitempty"`
	SevenDay *peerLimitWindow `json:"sevenDay,omitempty"`
	Day      *peerLimitWindow `json:"day,omitempty"`
	Reached  string           `json:"reached,omitempty"`
}

type peerContourLimits struct {
	Contour int               `json:"contour,omitempty"`
	Profile string            `json:"profile"`
	Agents  []peerAgentLimits `json:"agents"`
}

var peerSessionFields = []string{
	"session", "title", "sessionId", "agent", "profile", "contour", "branch",
	"role", "home", "pinnedAt", "transport", "outside", "holderProtocol",
	"status", "statusUpdatedAt", "startedAt", "lastRequestAt", "lastTurnAt",
	"turnOver", "noRequests", "compacting", "compacts", "queued", "ask",
	"permission", "waitingFor", "waiting", "parentQuestion", "called",
	"seenAt", "finalizedAt", "claims", "work", "nextAlarm", "pauseAlarm",
	"sleeping", "restarting", "restartPhase", "limitHit", "checklist",
	"model", "effort", "mode", "pct", "tokens", "window", "cap",
	"autoRestart", "remote", "remoteControl",
}

func (s *Server) apiPeerHost(w http.ResponseWriter, r *http.Request) {
	if s.host == nil {
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the host snapshot is not configured"})
		return
	}
	s.notePeerViewing(r)
	payload, err := s.hostSnapshot(r.Context())
	if err != nil {
		log.Printf("peer host state: %v", err)
		writeStatusJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
		return
	}
	trimmed, err := trimPeerSnapshot(payload)
	if err != nil {
		log.Printf("peer host snapshot trim: %v", err)
		writeStatusJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not prepare session snapshot"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(trimmed)
}

func trimPeerSnapshot(payload []byte) ([]byte, error) {
	var raw struct {
		BootID         string `json:"bootId"`
		At             int64  `json:"at"`
		AtMs           int64  `json:"atMs"`
		AgeSec         int64  `json:"ageSec"`
		SessionsAt     int64  `json:"sessionsAt"`
		SessionsAgeSec int64  `json:"sessionsAgeSec"`
		HostName       string `json:"hostName"`
		Host           struct {
			Agents []string `json:"agents"`
		} `json:"host"`
		Sessions     []map[string]json.RawMessage `json:"sessions"`
		SessionNotes []string                     `json:"sessionNotes"`
		ProfileMap   []struct {
			ID      int    `json:"id"`
			Profile string `json:"profile"`
			Default bool   `json:"default"`
			Groups  []struct {
				Name     string `json:"name"`
				Projects []struct {
					ID      int    `json:"id"`
					Name    string `json:"name"`
					Comment string `json:"comment"`
					Session string `json:"session"`
					Agent   string `json:"agent"`
				} `json:"projects"`
			} `json:"groups"`
		} `json:"profileMap"`
		Limits json.RawMessage `json:"limits"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, err
	}

	out := peerSnapshot{
		BootID:         raw.BootID,
		At:             raw.At,
		AtMs:           raw.AtMs,
		AgeSec:         raw.AgeSec,
		SessionsAt:     raw.SessionsAt,
		SessionsAgeSec: raw.SessionsAgeSec,
		HostName:       raw.HostName,
		Agents:         raw.Host.Agents,
		Sessions:       make([]map[string]any, 0, len(raw.Sessions)),
		Limits:         trimPeerLimits(raw.Limits),
	}

	for _, note := range raw.SessionNotes {
		if note == "" {
			continue
		}
		out.SessionNotes = append(out.SessionNotes, note)
	}

	for _, row := range raw.Sessions {
		item := make(map[string]any, len(peerSessionFields)+2)
		for _, key := range peerSessionFields {
			if val, ok := row[key]; ok {
				item[key] = val
			}
		}
		if rawParent, ok := row["parent"]; ok {
			var p struct {
				Session string `json:"session"`
			}
			if json.Unmarshal(rawParent, &p) == nil && p.Session != "" {
				item["parent"] = p
			}
		}
		if rawProject, ok := row["project"]; ok && string(rawProject) != "null" {
			var p struct {
				ID      int    `json:"id"`
				Name    string `json:"name"`
				Session string `json:"session"`
				Group   string `json:"group"`
			}
			if json.Unmarshal(rawProject, &p) == nil && p.ID != 0 {
				item["project"] = map[string]any{
					"id":      p.ID,
					"name":    p.Name,
					"session": p.Session,
					"group":   p.Group,
				}
			}
		}
		out.Sessions = append(out.Sessions, item)
	}

	if len(raw.ProfileMap) > 0 {
		out.ProfileMap = make([]peerProfileNode, 0, len(raw.ProfileMap))
		for _, p := range raw.ProfileMap {
			groups := make([]peerGroupNode, 0, len(p.Groups))
			for _, g := range p.Groups {
				projects := make([]peerProjectNode, 0, len(g.Projects))
				for _, pr := range g.Projects {
					projects = append(projects, peerProjectNode{
						ID:      pr.ID,
						Name:    pr.Name,
						Comment: pr.Comment,
						Session: pr.Session,
						Agent:   pr.Agent,
					})
				}
				groups = append(groups, peerGroupNode{Name: g.Name, Projects: projects})
			}
			out.ProfileMap = append(out.ProfileMap, peerProfileNode{
				ID:      p.ID,
				Profile: p.Profile,
				Default: p.Default,
				Groups:  groups,
			})
		}
	}

	return json.Marshal(out)
}

type rawLimitWindow struct {
	Pct      *float64 `json:"pct"`
	ResetsAt *float64 `json:"resetsAt"`
}

type rawLimitRow struct {
	Contour  int             `json:"contour"`
	Profile  string          `json:"profile"`
	Agent    string          `json:"agent"`
	At       *float64        `json:"at"`
	AgeSec   *int            `json:"ageSec"`
	FiveHour *rawLimitWindow `json:"fiveHour"`
	SevenDay *rawLimitWindow `json:"sevenDay"`
	Day      *rawLimitWindow `json:"day"`
	Reached  string          `json:"reached"`
	Codex    *rawLimitRow    `json:"codex"`
	Gemini   *rawLimitRow    `json:"gemini"`
}

func trimPeerLimits(raw json.RawMessage) []peerContourLimits {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var head struct {
		rawLimitRow
		Contours []rawLimitRow `json:"contours"`
		Accounts []rawLimitRow `json:"accounts"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return nil
	}

	type contourKey struct {
		contour int
		profile string
	}
	order := make([]contourKey, 0)
	byContour := map[contourKey]map[string]peerAgentLimits{}
	agentOrder := map[contourKey][]string{}

	merge := func(contour int, profile string, candidate peerAgentLimits) {
		if candidate.FiveHour == nil && candidate.SevenDay == nil && candidate.Day == nil {
			return
		}
		k := contourKey{contour: contour, profile: profile}
		agents, ok := byContour[k]
		if !ok {
			agents = map[string]peerAgentLimits{}
			byContour[k] = agents
			order = append(order, k)
		}
		prev, exists := agents[candidate.Agent]
		if !exists {
			agents[candidate.Agent] = candidate
			agentOrder[k] = append(agentOrder[k], candidate.Agent)
			return
		}
		if peerLimitBetter(candidate, prev) {
			agents[candidate.Agent] = candidate
		}
	}

	contours := head.Contours
	if len(contours) == 0 && (head.Profile != "" || head.Contour != 0 || head.FiveHour != nil || head.SevenDay != nil || head.Day != nil || head.Codex != nil || head.Gemini != nil) {
		contours = []rawLimitRow{head.rawLimitRow}
	}
	for _, row := range contours {
		merge(row.Contour, row.Profile, toPeerAgentLimits("claude", row))
		if row.Codex != nil {
			merge(row.Contour, row.Profile, toPeerAgentLimits("codex", *row.Codex))
		}
		if row.Gemini != nil {
			merge(row.Contour, row.Profile, toPeerAgentLimits("agy", *row.Gemini))
		}
	}
	for _, row := range head.Accounts {
		agent := row.Agent
		if agent == "gemini" {
			agent = "agy"
		}
		if agent != "claude" && agent != "codex" && agent != "agy" {
			continue
		}
		merge(row.Contour, row.Profile, toPeerAgentLimits(agent, row))
	}

	if len(order) == 0 {
		return nil
	}
	out := make([]peerContourLimits, 0, len(order))
	for _, k := range order {
		entry := peerContourLimits{
			Contour: k.contour,
			Profile: k.profile,
			Agents:  make([]peerAgentLimits, 0, len(agentOrder[k])),
		}
		for _, a := range agentOrder[k] {
			entry.Agents = append(entry.Agents, byContour[k][a])
		}
		out = append(out, entry)
	}
	return out
}

func toPeerAgentLimits(agent string, row rawLimitRow) peerAgentLimits {
	out := peerAgentLimits{
		Agent:    agent,
		Fresh:    row.AgeSec != nil && *row.AgeSec >= 0 && *row.AgeSec < peerLimitsFreshSec,
		At:       row.At,
		AgeSec:   row.AgeSec,
		FiveHour: toPeerLimitWindow(row.FiveHour),
		SevenDay: toPeerLimitWindow(row.SevenDay),
		Day:      toPeerLimitWindow(row.Day),
		Reached:  row.Reached,
	}
	return out
}

func toPeerLimitWindow(w *rawLimitWindow) *peerLimitWindow {
	if w == nil || w.Pct == nil {
		return nil
	}
	out := &peerLimitWindow{Pct: *w.Pct}
	if w.ResetsAt != nil {
		sec := int64(*w.ResetsAt)
		out.ResetsAt = &sec
	}
	return out
}

func peerLimitBetter(a, b peerAgentLimits) bool {
	if a.Fresh != b.Fresh {
		return a.Fresh
	}
	if a.AgeSec != nil && b.AgeSec != nil && *a.AgeSec != *b.AgeSec {
		return *a.AgeSec < *b.AgeSec
	}
	return peerLimitPeak(a) > peerLimitPeak(b)
}

func peerLimitPeak(a peerAgentLimits) float64 {
	peak := -1.0
	for _, w := range []*peerLimitWindow{a.FiveHour, a.SevenDay, a.Day} {
		if w != nil && w.Pct > peak {
			peak = w.Pct
		}
	}
	return peak
}
