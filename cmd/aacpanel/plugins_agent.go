package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/contourrules"
	"aacpanel/internal/plugin"
	"aacpanel/internal/plugintools"
	"aacpanel/internal/store"
)

const pluginAgentSchemaTimeout = 3 * time.Second

func (s *Server) resolveContourForPluginAgent(ctx context.Context, profiles []store.Profile, in plugintools.LookupRequest) (*store.Profile, contourrules.SessionLookup, bool) {
	lookup := contourrules.SessionLookup{
		Conversation: in.Conversation,
		Agent:        in.Agent,
		ConfigDir:    in.ConfigDir,
		CodexHome:    in.CodexHome,
		AgyHome:      in.AgyHome,
		Profile:      in.Profile,
		CWD:          in.CWD,
	}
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
	prof, ok := s.resolveContourForSession(ctx, profiles, lookup)
	return prof, lookup, ok
}

func (s *Server) contourPluginInstances(ctx context.Context, profileID int) ([]store.PluginInstance, error) {
	dbRows, err := s.db.ListPluginInstances(ctx, profileID)
	if err != nil {
		return nil, err
	}
	out := make([]store.PluginInstance, len(dbRows))
	copy(out, dbRows)
	index := make(map[string]int, len(out))
	for i := range out {
		index[out[i].ID] = i
	}
	for _, dr := range s.devInstanceRows(ctx, profileID, dbRows) {
		if idx, exists := index[dr.row.ID]; exists {
			out[idx] = dr.row
		} else {
			index[dr.row.ID] = len(out)
			out = append(out, dr.row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Server) cachedAgentMCPTools(ctx context.Context, row store.PluginInstance) []plugin.MCPTool {
	if tools, ok := s.pluginRT().getMCPTools(row.ID, row.Hash); ok {
		return tools
	}
	if s.exec == nil {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, pluginAgentSchemaTimeout)
	defer cancel()
	pctx := s.buildPluginContext(callCtx, row.ProfileID, row.ContourName)
	resp, err := s.exec.PluginOp(callCtx, action.PluginOpRequest{
		Op:         action.PluginOpTools,
		InstanceID: row.ID,
		PluginID:   row.PluginID,
		Hash:       row.Hash,
		Settings:   row.Settings,
		Context:    pctx,
	})
	if err != nil || resp == nil || len(resp.Tools) == 0 {
		return nil
	}
	var tools []plugin.MCPTool
	if json.Unmarshal(resp.Tools, &tools) != nil {
		return nil
	}
	s.pluginRT().setMCPTools(row.ID, row.Hash, tools)
	return tools
}

func (s *Server) apiPluginAgentTools(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	var in plugintools.LookupRequest
	if !decodeProfileBody(w, r, &in) {
		return
	}
	if _, isPeer := peerNameOfConversation(in.Conversation); isPeer {
		http.Error(w, "peers cannot access plugin tools", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	profiles, err := s.db.Profiles(ctx)
	if err != nil {
		profilesError(w, err)
		return
	}
	profile, _, ok := s.resolveContourForPluginAgent(ctx, profiles, in)
	if !ok {
		writeJSON(w, plugintools.LookupResponse{Tools: []plugintools.Tool{}})
		return
	}
	rows, err := s.contourPluginInstances(ctx, profile.ID)
	if err != nil {
		profilesError(w, err)
		return
	}
	tools := []plugintools.Tool{}
	for _, row := range rows {
		if !row.ExposeToAgents || !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
			continue
		}
		m, err := parseStoredManifest(row.Manifest)
		if err != nil {
			continue
		}
		savedPolicy := map[string]string{}
		if len(row.ToolPolicy) > 0 {
			_ = json.Unmarshal(row.ToolPolicy, &savedPolicy)
		}
		policy := effectiveToolPolicy(m, savedPolicy)

		var byName map[string]plugin.MCPTool
		if in.IncludeSchema {
			mcpList := s.cachedAgentMCPTools(ctx, row)
			if len(mcpList) > 0 {
				byName = make(map[string]plugin.MCPTool, len(mcpList))
				for _, t := range mcpList {
					byName[t.Name] = t
				}
			}
		}

		for _, mt := range allManifestTools(m) {
			pol := policy[mt.Tool]
			if pol != pluginPolicyAllow && pol != pluginPolicyAsk {
				continue
			}
			desc := mt.Title
			schema := map[string]any{"type": "object", "properties": map[string]any{}}
			if live, ok := byName[mt.Tool]; ok {
				if strings.TrimSpace(live.Description) != "" {
					desc = live.Description
				}
				if live.InputSchema != nil {
					schema = live.InputSchema
				}
			}
			tools = append(tools, plugintools.Tool{
				Name:        plugintools.JoinToolName(row.ID, mt.Tool),
				InstanceID:  row.ID,
				PluginID:    row.PluginID,
				PluginName:  m.Name,
				Tool:        mt.Tool,
				Title:       mt.Title,
				Description: desc,
				InputSchema: schema,
				Policy:      pol,
				ReadOnly:    mt.Kind != "action",
				Changes:     mt.Changes,
				Danger:      mt.Danger,
			})
		}
	}
	writeJSON(w, plugintools.LookupResponse{
		ContourID: profile.ID,
		Contour:   profile.Name,
		Tools:     tools,
	})
}

func (s *Server) apiPluginAgentCall(w http.ResponseWriter, r *http.Request) {
	if !s.profilesReady(w) {
		return
	}
	if s.exec == nil {
		http.Error(w, "plugins are unavailable: the executor is not configured", http.StatusServiceUnavailable)
		return
	}
	var in plugintools.CallRequest
	if !decodeProfileBody(w, r, &in) {
		return
	}
	if _, isPeer := peerNameOfConversation(in.Conversation); isPeer {
		http.Error(w, "peers cannot call plugin tools", http.StatusForbidden)
		return
	}
	instID, toolName, ok := plugintools.SplitToolName(in.Name)
	if !ok || !action.PluginInstanceIDValid(instID) {
		http.Error(w, "invalid plugin tool name", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	profiles, err := s.db.Profiles(ctx)
	if err != nil {
		profilesError(w, err)
		return
	}
	profile, lookup, ok := s.resolveContourForPluginAgent(ctx, profiles, plugintools.LookupRequest{
		Conversation: in.Conversation,
		Agent:        in.Agent,
		ConfigDir:    in.ConfigDir,
		CodexHome:    in.CodexHome,
		AgyHome:      in.AgyHome,
		Profile:      in.Profile,
		CWD:          in.CWD,
	})
	if !ok {
		http.Error(w, "the caller does not belong to any contour", http.StatusForbidden)
		return
	}
	row, _, err := s.resolvePluginInstance(ctx, instID)
	if err != nil {
		http.Error(w, "plugin instance not found", http.StatusNotFound)
		return
	}
	if row.ProfileID != profile.ID {
		http.Error(w, "plugin instance belongs to another contour", http.StatusForbidden)
		return
	}
	if !row.ExposeToAgents {
		http.Error(w, "plugin instance is not exposed to agents", http.StatusForbidden)
		return
	}
	if !plugin.SupportsAPIVersion(row.APIVersion, plugin.CurrentAPIVersion) {
		http.Error(w, fmt.Sprintf("plugin requires apiVersion %d, panel supports %d", row.APIVersion, plugin.CurrentAPIVersion), http.StatusUnprocessableEntity)
		return
	}
	m, err := parseStoredManifest(row.Manifest)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	savedPolicy := map[string]string{}
	if len(row.ToolPolicy) > 0 {
		_ = json.Unmarshal(row.ToolPolicy, &savedPolicy)
	}
	policy := effectiveToolPolicy(m, savedPolicy)
	pol, declared := policy[toolName]
	if !declared || (pol != pluginPolicyAllow && pol != pluginPolicyAsk) {
		http.Error(w, fmt.Sprintf("plugin tool %q is disabled for agents", in.Name), http.StatusForbidden)
		return
	}
	args := in.Args
	if args == nil {
		args = map[string]any{}
	}
	pctx := s.buildPluginContext(ctx, row.ProfileID, row.ContourName)

	if m.HasAction(toolName) {
		var spec plugin.ActionSpec
		for _, a := range m.Actions {
			if a.Tool == toolName {
				spec = a
				break
			}
		}
		argKeys := make([]string, 0, len(args))
		for k := range args {
			argKeys = append(argKeys, k)
		}
		sort.Strings(argKeys)
		agentName := lookup.Agent
		if agentName == "" {
			agentName = "agent"
		}
		device := "agent:" + agentName
		if in.Session != "" {
			device += " (" + in.Session + ")"
		}
		journalParams := map[string]any{
			"plugin":  row.PluginID,
			"contour": row.ContourName,
			"tool":    toolName,
			"changes": spec.Changes,
			"danger":  spec.Danger,
			"argKeys": argKeys,
			"agent":   agentName,
		}
		if in.Session != "" {
			journalParams["session"] = in.Session
		}
		journalID, logErr := s.db.LogAttempt(ctx, store.Action{
			DeviceName: device,
			Kind:       string(action.PluginAction),
			Target:     row.ID,
			Params:     journalParams,
		})
		if logErr != nil {
			log.Printf("plugin agent action journal attempt %s/%s: %v", row.ID, toolName, logErr)
		}
		resp, err := s.exec.Do(ctx, action.Request{
			ID:     fmt.Sprintf("agent-plugin-%d", time.Now().UnixNano()),
			Kind:   action.PluginAction,
			Target: row.ID,
			Device: device,
			Plugin: &action.PluginActionRequest{
				PluginID: row.PluginID,
				Hash:     row.Hash,
				Tool:     toolName,
				Args:     args,
				Settings: row.Settings,
				Context:  pctx,
			},
		})
		if err != nil {
			s.recordPluginErrorStatus(row.ID, err)
			if journalID > 0 {
				_ = s.db.LogResult(ctx, journalID, store.ActionOutcome{Result: store.ActionFailed, Error: err.Error()})
			}
			writeJSON(w, plugintools.CallResponse{Text: err.Error(), IsError: true})
			return
		}
		if !resp.OK {
			s.recordPluginErrorStatus(row.ID, &action.PluginError{
				Code:           resp.Code,
				Message:        resp.Error,
				MissingSecrets: resp.MissingSecrets,
			})
			if journalID > 0 {
				_ = s.db.LogResult(ctx, journalID, store.ActionOutcome{Result: store.ActionFailed, Error: resp.Error})
			}
			writeJSON(w, plugintools.CallResponse{Text: resp.Error, IsError: true})
			return
		}
		if resp.PluginAction != nil && !resp.PluginAction.IsError {
			if verr := plugin.ValidateActionResult(resp.PluginAction.StructuredContent); verr != nil {
				s.recordPluginErrorStatus(row.ID, verr)
				if journalID > 0 {
					_ = s.db.LogResult(ctx, journalID, store.ActionOutcome{Result: store.ActionFailed, Error: verr.Error()})
				}
				writeJSON(w, plugintools.CallResponse{Text: verr.Error(), IsError: true})
				return
			}
		}
		if journalID > 0 {
			_ = s.db.LogResult(ctx, journalID, store.ActionOutcome{Result: store.ActionOK, Detail: resp.Detail})
		}
		now := formatTimeRFC3339(time.Now())
		s.pluginRT().setStatus(row.ID, PluginInstanceStatus{State: pluginStateOK, MissingSecrets: []string{}, CheckedAt: now})
		if resp.PluginAction != nil {
			var blocks []plugin.ToolContentBlock
			if len(resp.PluginAction.Content) > 0 {
				_ = json.Unmarshal(resp.PluginAction.Content, &blocks)
			}
			writeJSON(w, formatAgentToolResult(blocks, resp.PluginAction.StructuredContent, resp.PluginAction.IsError, resp.Detail))
			return
		}
		writeJSON(w, plugintools.CallResponse{Text: resp.Detail})
		return
	}

	resp, err := s.exec.PluginOp(ctx, action.PluginOpRequest{
		Op:         action.PluginOpView,
		InstanceID: row.ID,
		PluginID:   row.PluginID,
		Hash:       row.Hash,
		Tool:       toolName,
		Args:       args,
		Settings:   row.Settings,
		Context:    pctx,
	})
	if err != nil {
		s.recordPluginErrorStatus(row.ID, err)
		writeJSON(w, plugintools.CallResponse{Text: err.Error(), IsError: true})
		return
	}
	var tr plugin.ToolCallResult
	if err := json.Unmarshal(resp.ToolResult, &tr); err != nil {
		s.recordPluginErrorStatus(row.ID, err)
		writeJSON(w, plugintools.CallResponse{Text: err.Error(), IsError: true})
		return
	}
	now := formatTimeRFC3339(time.Now())
	s.pluginRT().setStatus(row.ID, PluginInstanceStatus{State: pluginStateOK, MissingSecrets: []string{}, CheckedAt: now})
	writeJSON(w, formatAgentToolResult(tr.Content, tr.StructuredContent, tr.IsError, ""))
}

func formatAgentToolResult(content []plugin.ToolContentBlock, structured json.RawMessage, isError bool, fallback string) plugintools.CallResponse {
	if trimmed := strings.TrimSpace(string(structured)); trimmed != "" && trimmed != "null" {
		return plugintools.CallResponse{Text: trimmed, IsError: isError}
	}
	var parts []string
	for _, b := range content {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	if len(parts) > 0 {
		return plugintools.CallResponse{Text: strings.Join(parts, "\n"), IsError: isError}
	}
	return plugintools.CallResponse{Text: fallback, IsError: isError}
}
